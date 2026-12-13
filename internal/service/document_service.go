package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/chenpeng/knopilot/internal/chunker"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/worker"
)

var ErrDocumentConflict = errors.New("文档状态已变更，当前操作无法执行")

type UploadDocument struct {
	Filename  string
	MIMEType  string
	Content   []byte
	Overwrite bool
}

type UploadResult struct {
	model.Document
	Deduplicated bool `json:"deduplicated"`
}

type DocumentService struct {
	documents *repository.DocumentRepository
	chunks    *repository.ChunkRepository
	knowledge *repository.KnowledgeBaseRepository
	objects   *storage.Client
	queue     *worker.IngestQueue
	providers *llm.ProviderResolver
	retrieval *retrieval.Engine
}

func NewDocumentService(documents *repository.DocumentRepository, chunks *repository.ChunkRepository,
	knowledge *repository.KnowledgeBaseRepository, objects *storage.Client, queue *worker.IngestQueue,
	providers *llm.ProviderResolver, engine *retrieval.Engine) *DocumentService {
	return &DocumentService{documents: documents, chunks: chunks, knowledge: knowledge, objects: objects,
		queue: queue, providers: providers, retrieval: engine}
}

func (s *DocumentService) Upload(ctx context.Context, tenantID, userID, kbID string, input UploadDocument) (UploadResult, error) {
	kb, err := s.knowledge.GetVisible(ctx, tenantID, userID, kbID)
	if err != nil {
		return UploadResult{}, documentError(err)
	}

	// 在上传对象前按原始字节查找同一知识库中的重复文档。
	hash := sha256.Sum256(input.Content)
	hashString := hex.EncodeToString(hash[:])
	previous, err := s.documents.GetByHash(ctx, tenantID, kbID, hashString)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return UploadResult{}, err
	}
	if exists && !input.Overwrite {
		return UploadResult{Document: previous, Deduplicated: true}, nil
	}
	if exists && kb.OwnerUserID != userID && previous.UploaderUserID != userID {
		return UploadResult{}, ErrForbidden
	}

	id := uuid.NewString()
	replacement := model.Document{
		ID: id, TenantID: tenantID, KBID: kbID, Filename: input.Filename, FileExt: strings.ToLower(path.Ext(input.Filename)),
		MIMEType: input.MIMEType, FileSize: int64(len(input.Content)), FileHash: hashString,
		StorageKey: path.Join("documents", id),
	}
	if err := s.objects.Upload(ctx, replacement.StorageKey, bytes.NewReader(input.Content), replacement.FileSize, replacement.MIMEType); err != nil {
		return UploadResult{}, err
	}

	var saved model.Document
	if exists {
		saved, err = s.documents.Overwrite(ctx, previous, replacement)
	} else {
		saved, err = s.documents.Insert(ctx, replacement, userID)
	}
	if err != nil {
		// 竞争上传失败时删除本次对象，并返回已保存的文档。
		s.removeOldObject(ctx, replacement.StorageKey)
		if errors.Is(err, pgx.ErrNoRows) && !exists {
			current, lookupErr := s.documents.GetByHash(ctx, tenantID, kbID, hashString)
			if lookupErr != nil {
				return UploadResult{}, documentError(lookupErr)
			}
			if !input.Overwrite {
				return UploadResult{Document: current, Deduplicated: true}, nil
			}
			return UploadResult{}, ErrDocumentConflict
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return UploadResult{}, ErrDocumentConflict
		}
		return UploadResult{}, err
	}
	if exists {
		// 文档切换到新对象键后清理旧版本对象。
		s.removeOldObject(ctx, previous.StorageKey)
	}

	// 只有数据库已记录新版本后才投递入库任务。
	return UploadResult{Document: saved}, s.enqueue(ctx, saved)
}

func (s *DocumentService) List(ctx context.Context, tenantID, userID, kbID string) ([]model.Document, error) {
	if _, err := s.knowledge.GetVisible(ctx, tenantID, userID, kbID); err != nil {
		return nil, documentError(err)
	}
	return s.documents.List(ctx, tenantID, kbID)
}

func (s *DocumentService) Get(ctx context.Context, tenantID, userID, docID string) (model.Document, error) {
	// 通过文档所属知识库校验当前用户的查看权限。
	doc, _, err := s.visibleDocument(ctx, tenantID, userID, docID)
	return doc, err
}

func (s *DocumentService) Retry(ctx context.Context, tenantID, userID, docID string) (model.Document, error) {
	// 只允许知识库所有者或文档上传者重试。
	doc, kb, err := s.visibleDocument(ctx, tenantID, userID, docID)
	if err != nil {
		return model.Document{}, err
	}
	if kb.OwnerUserID != userID && doc.UploaderUserID != userID {
		return model.Document{}, ErrForbidden
	}
	pending, err := s.documents.Retry(ctx, doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Document{}, ErrDocumentConflict
	}
	if err != nil {
		return model.Document{}, err
	}
	// 状态重置和旧分片清理完成后，再投递重试任务。
	return pending, s.enqueue(ctx, pending)
}

func (s *DocumentService) Delete(ctx context.Context, tenantID, userID, docID string) error {
	// 只允许知识库所有者或文档上传者删除。
	doc, kb, err := s.visibleDocument(ctx, tenantID, userID, docID)
	if err != nil {
		return err
	}
	if kb.OwnerUserID != userID && doc.UploaderUserID != userID {
		return ErrForbidden
	}
	dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.documents.Delete(dispatch, doc); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDocumentConflict
		}
		return err
	}
	// 数据库解除对象引用后再清理 MinIO 对象。
	return s.objects.Delete(dispatch, doc.StorageKey)
}

func (s *DocumentService) ListChunks(ctx context.Context, tenantID, userID, docID, chunkType string) ([]model.DocumentChunk, error) {
	// 继承源文档所属知识库的读取权限。
	if _, _, err := s.visibleDocument(ctx, tenantID, userID, docID); err != nil {
		return nil, err
	}
	return s.chunks.List(ctx, tenantID, docID, chunkType)
}

func (s *DocumentService) UpdateChunk(ctx context.Context, tenantID, userID, chunkID, content string) (model.DocumentChunk, error) {
	chunk, err := s.chunks.GetVisible(ctx, tenantID, userID, chunkID)
	if err != nil {
		return model.DocumentChunk{}, documentError(err)
	}
	// 检查分片对应文档的修改权限，并沿用知识库的向量模型。
	doc, kb, err := s.visibleDocument(ctx, tenantID, userID, chunk.DocID)
	if err != nil {
		return model.DocumentChunk{}, err
	}
	if kb.OwnerUserID != userID && doc.UploaderUserID != userID {
		return model.DocumentChunk{}, ErrForbidden
	}
	providers, err := s.providers.Resolve(ctx, tenantID, kb.EmbeddingModel)
	if err != nil {
		return model.DocumentChunk{}, err
	}
	if chunk.ChunkType == "parent" {
		// 修订父分片后重建其子分片，使新正文可通过两路检索召回。
		return s.updateParent(ctx, userID, doc, kb, chunk, content, providers.Embedding)
	}
	vectors, err := providers.Embedding.Embed(ctx, []string{content})
	if err != nil {
		return model.DocumentChunk{}, err
	}
	updated, err := s.chunks.UpdateContent(ctx, tenantID, userID, chunkID, content, pgvector.NewVector(vectors[0]))
	return updated, documentError(err)
}

func (s *DocumentService) updateParent(ctx context.Context, userID string, doc model.Document, kb model.KnowledgeBase,
	parent model.DocumentChunk, content string, embed llm.EmbeddingProvider) (model.DocumentChunk, error) {
	split := (chunker.ParentChildChunker{}).Children(chunker.Chunk{
		Content: content, HeadingPath: parent.HeadingPath, PageNum: parent.PageNum,
	}, kb.KnowledgeBaseSettings)
	texts := make([]string, 1, len(split)+1)
	texts[0] = content
	for _, child := range split {
		texts = append(texts, child.Content)
	}
	vectors, err := llm.EmbedBatches(ctx, embed, texts)
	if err != nil {
		return model.DocumentChunk{}, err
	}
	children := make([]model.DocumentChunk, 0, len(split))
	sameLength := utf8.RuneCountInString(content) == parent.EndOffset-parent.StartOffset
	for i, child := range split {
		start, end := parent.StartOffset, parent.EndOffset
		if sameLength {
			start, end = start+child.StartOffset, start+child.EndOffset
		}
		// 修订正文里的位置与原文范围分别保存，便于引用原文及展示后续子分片修订。
		metadata, err := json.Marshal(struct {
			Start int `json:"edited_start"`
			End   int `json:"edited_end"`
		}{child.StartOffset, child.EndOffset})
		if err != nil {
			return model.DocumentChunk{}, err
		}
		vector := pgvector.NewVector(vectors[i+1])
		children = append(children, model.DocumentChunk{
			ID: uuid.NewString(), TenantID: doc.TenantID, KBID: doc.KBID, DocID: doc.ID,
			ParentChunkID: parent.ID, ChunkType: "child", ChunkIndex: parent.ChunkIndex + i,
			Content: child.Content, HeadingPath: child.HeadingPath, PageNum: child.PageNum,
			StartOffset: start, EndOffset: end, TokenCount: child.TokenCount, Metadata: metadata, Embedding: &vector,
		})
	}
	updated, err := s.chunks.UpdateParent(ctx, doc, parent, userID, content, pgvector.NewVector(vectors[0]), children)
	return updated, documentError(err)
}

func (s *DocumentService) Search(ctx context.Context, tenantID, userID, kbID string, request retrieval.SearchRequest) (retrieval.Result, error) {
	result, err := s.retrieval.Search(ctx, tenantID, userID, []string{kbID}, request)
	return result, documentError(err)
}

func (s *DocumentService) visibleDocument(ctx context.Context, tenantID, userID, docID string) (model.Document, model.KnowledgeBase, error) {
	doc, err := s.documents.Get(ctx, tenantID, docID)
	if err != nil {
		return model.Document{}, model.KnowledgeBase{}, documentError(err)
	}
	kb, err := s.knowledge.GetVisible(ctx, tenantID, userID, doc.KBID)
	return doc, kb, documentError(err)
}

func (s *DocumentService) enqueue(ctx context.Context, doc model.Document) error {
	dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.queue.Enqueue(dispatch, doc); err != nil {
		failure, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, updateErr := s.documents.Transition(failure, doc.TenantID, doc.ID, doc.Version, "pending", "failed", "投递入库任务失败")
		if errors.Is(updateErr, pgx.ErrNoRows) {
			updateErr = nil
		}
		return errors.Join(err, updateErr)
	}
	return nil
}

func (s *DocumentService) removeOldObject(ctx context.Context, key string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.objects.Delete(cleanup, key); err != nil {
		slog.Error("清理文档对象失败", "storage_key", key, "error", err)
	}
}

func documentError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
