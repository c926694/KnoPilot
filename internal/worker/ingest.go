package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
	goredis "github.com/redis/go-redis/v9"

	"github.com/chenpeng/knopilot/internal/chunker"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
	"github.com/chenpeng/knopilot/internal/repository"
)

const DefaultConcurrency = 4
const queueName = "ingest"
const MaxDocumentBytes = 32 << 20

type ingestTask struct {
	TenantID string `json:"tenant_id"`
	DocID    string `json:"doc_id"`
	Version  int    `json:"version"`
}

type IngestQueue struct{ cache *redis.Client }

func NewIngestQueue(cache *redis.Client) *IngestQueue {
	return &IngestQueue{cache: cache}
}

func (q *IngestQueue) Enqueue(ctx context.Context, doc model.Document) error {
	task, err := json.Marshal(ingestTask{TenantID: doc.TenantID, DocID: doc.ID, Version: doc.Version})
	if err != nil {
		return err
	}
	return q.cache.Push(ctx, queueName, string(task))
}

type IngestWorker struct {
	queue     *IngestQueue
	documents *repository.DocumentRepository
	knowledge *repository.KnowledgeBaseRepository
	objects   *storage.Client
	parsers   *parser.Registry
	providers *llm.ProviderResolver
}

func NewIngestWorker(queue *IngestQueue, documents *repository.DocumentRepository, knowledge *repository.KnowledgeBaseRepository,
	objects *storage.Client, parsers *parser.Registry, providers *llm.ProviderResolver) *IngestWorker {
	return &IngestWorker{queue: queue, documents: documents, knowledge: knowledge, objects: objects, parsers: parsers, providers: providers}
}

func (w *IngestWorker) Run(ctx context.Context, concurrency int) {
	var group sync.WaitGroup
	for range concurrency {
		group.Go(func() { w.consume(ctx) })
	}
	group.Wait()
}

func (w *IngestWorker) consume(ctx context.Context) {
	for ctx.Err() == nil {
		message, err := w.queue.cache.BlockingPop(ctx, queueName, time.Second)
		if errors.Is(err, goredis.Nil) {
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("读取入库队列失败", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}

		var task ingestTask
		if err := json.Unmarshal([]byte(message), &task); err != nil {
			slog.Error("解析入库任务失败", "error", err)
			continue
		}
		w.process(ctx, task)
	}
}

func (w *IngestWorker) process(ctx context.Context, task ingestTask) {
	doc, err := w.documents.Transition(ctx, task.TenantID, task.DocID, task.Version, "pending", "parsing", "")
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		if enqueueErr := w.returnTask(ctx, task); enqueueErr != nil {
			slog.Error("重新投递入库任务失败", "document_id", task.DocID, "error", enqueueErr)
		}
		slog.Error("领取入库任务失败", "document_id", task.DocID, "error", err)
		return
	}

	stage, err := w.ingest(ctx, doc)
	if err == nil || errors.Is(err, pgx.ErrNoRows) && stage == "" {
		return
	}
	slog.Warn("文档入库失败", "document_id", doc.ID, "status", stage, "error", err)
	failure, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, updateErr := w.documents.Transition(failure, doc.TenantID, doc.ID, doc.Version, stage, "failed",
		textutil.TruncateRunes(err.Error(), 2000))
	if updateErr != nil && !errors.Is(updateErr, pgx.ErrNoRows) {
		slog.Error("记录文档入库失败状态时发生错误", "document_id", doc.ID, "error", updateErr)
	}
}

func (w *IngestWorker) returnTask(ctx context.Context, task ingestTask) error {
	retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return w.queue.Enqueue(retry, model.Document{TenantID: task.TenantID, ID: task.DocID, Version: task.Version})
}

func (w *IngestWorker) ingest(ctx context.Context, doc model.Document) (string, error) {
	kb, err := w.knowledge.Get(ctx, doc.TenantID, doc.KBID)
	if err != nil {
		return "parsing", err
	}
	providers, err := w.providers.Resolve(ctx, doc.TenantID, kb.EmbeddingModel)
	if err != nil {
		return "parsing", err
	}
	data, err := w.download(ctx, doc)
	if err != nil {
		return "parsing", err
	}
	parsed, err := w.parsers.Parse(ctx, doc.Filename, data, providers.VLM)
	if err != nil {
		return "parsing", err
	}
	if _, err := w.documents.Transition(ctx, doc.TenantID, doc.ID, doc.Version, "parsing", "chunking", ""); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		return "parsing", err
	}
	split, err := (chunker.ParentChildChunker{}).Split(parsed, kb.KnowledgeBaseSettings)
	if err != nil {
		return "chunking", err
	}
	if _, err := w.documents.Transition(ctx, doc.TenantID, doc.ID, doc.Version, "chunking", "embedding", ""); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		return "chunking", err
	}

	chunks, err := buildChunks(ctx, doc, split, providers.Embedding)
	if err != nil {
		return "embedding", err
	}
	doc.PageCount, doc.Summary = parsed.PageCount, split.Summary
	doc.ParentChunkCount, doc.ChildChunkCount = len(split.Parents), len(split.Children)
	return "embedding", w.documents.Publish(ctx, doc, chunks)
}

func (w *IngestWorker) download(ctx context.Context, doc model.Document) ([]byte, error) {
	file, err := w.objects.Download(ctx, doc.StorageKey)
	if err != nil {
		return nil, fmt.Errorf("读取原始文档: %w", err)
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, MaxDocumentBytes+1))
	if len(content) > MaxDocumentBytes {
		return nil, errors.New("原始文档超过 32 MiB")
	}
	return content, err
}

func buildChunks(ctx context.Context, doc model.Document, split chunker.Result, embedding llm.EmbeddingProvider) ([]model.DocumentChunk, error) {
	chunks := make([]model.DocumentChunk, 0, len(split.Parents)+len(split.Children))
	ids := make(map[int]string, len(split.Parents))
	for _, parent := range split.Parents {
		chunk := toModel(doc, parent, "parent")
		ids[parent.TempID] = chunk.ID
		chunks = append(chunks, chunk)
	}
	texts := make([]string, 0, len(split.Children))
	for _, child := range split.Children {
		texts = append(texts, child.Content)
	}
	vectors, err := llm.EmbedBatches(ctx, embedding, texts)
	if err != nil {
		return nil, fmt.Errorf("生成文档分片向量: %w", err)
	}
	for i, child := range split.Children {
		chunk := toModel(doc, child, "child")
		chunk.ParentChunkID = ids[child.ParentTempID]
		vector := pgvector.NewVector(vectors[i])
		chunk.Embedding = &vector
		chunks = append(chunks, chunk)
	}
	return chunks, nil
}

func toModel(doc model.Document, chunk chunker.Chunk, chunkType string) model.DocumentChunk {
	return model.DocumentChunk{
		ID: uuid.NewString(), TenantID: doc.TenantID, KBID: doc.KBID, DocID: doc.ID, ChunkType: chunkType,
		ChunkIndex: chunk.TempID - 1, Content: chunk.Content, HeadingPath: chunk.HeadingPath, PageNum: chunk.PageNum,
		StartOffset: chunk.StartOffset, EndOffset: chunk.EndOffset, TokenCount: chunk.TokenCount,
	}
}
