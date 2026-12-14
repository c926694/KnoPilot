package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/sandbox"
	"github.com/chenpeng/knopilot/internal/wiki"
)

type Scope struct {
	TenantID, UserID, SessionID string
	Knowledge                   []model.KnowledgeBase
	EnableWebSearch             bool
	EnableSandbox               bool
	EnableCollaboration         bool
	IsChild                     bool
	ChildName                   string
	CollabScope                 collaboration.Scope
	ChildExecutor               collaboration.ChildExecutor
}

type ChunkEditor interface {
	UpdateChunk(ctx context.Context, tenantID, userID, chunkID, content string) (model.DocumentChunk, error)
}

type Dependencies struct {
	Search    *retrieval.Engine
	Documents *repository.DocumentRepository
	Chunks    *repository.ChunkRepository
	Objects   *storage.Client
	Editor    ChunkEditor
	Memory    *memory.Service
	Web       *WebSearch
	Sandbox   *sandbox.Manager
	Wiki      *wiki.Service
	Collab    *collaboration.Runtime
}

type scopedTools struct {
	scope   Scope
	deps    Dependencies
	kbNames map[string]string
	kbIDs   []string
}

type callable struct {
	BaseTool
	execute func(context.Context, json.RawMessage) (*ToolResult, error)
}

func (t callable) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	return t.execute(ctx, args)
}

func (d Dependencies) Registry(scope Scope) *ToolRegistry {
	t := scopedTools{scope: scope, deps: d, kbNames: make(map[string]string), kbIDs: []string{}}
	for _, kb := range scope.Knowledge {
		t.kbNames[kb.ID] = kb.Name
		t.kbIDs = append(t.kbIDs, kb.ID)
	}
	registry := NewToolRegistry()
	registry.RegisterTool(callable{NewBaseTool("search_knowledge", "在授权知识库检索内容，返回带引用的证据", json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"mode":{"type":"string","enum":["hybrid","semantic","keyword"]},"kb_ids":{"type":"array","items":{"type":"string"}},"top_k":{"type":"integer","minimum":1,"maximum":30}},"required":["query"]}`)), t.search})
	registry.RegisterTool(callable{NewBaseTool("list_documents", "列出授权知识库中可读取的文档，可按文件名筛选", json.RawMessage(`{"type":"object","properties":{"keyword":{"type":"string"},"kb_ids":{"type":"array","items":{"type":"string"}}}}`)), t.list})
	registry.RegisterTool(callable{NewBaseTool("read_document", "按文档标识和可选页码区间读取连续原文", json.RawMessage(`{"type":"object","properties":{"doc_id":{"type":"string"},"start_page":{"type":"integer","minimum":1},"end_page":{"type":"integer","minimum":1}},"required":["doc_id"]}`)), t.read})
	registry.RegisterTool(callable{NewBaseTool("analyze_table", "查看表格字段（SQL 表名固定为 dataset）或使用只读 SQL 查询表 dataset", json.RawMessage(`{"type":"object","properties":{"doc_id":{"type":"string"},"action":{"type":"string","enum":["schema","query"]},"sql":{"type":"string","description":"针对表 dataset 的单条只读 SELECT 或 WITH ... SELECT 查询"}},"required":["doc_id","action"]}`)), t.analyze})
	if scope.EnableWebSearch && d.Web != nil {
		registry.RegisterTool(callable{NewBaseTool("web_search", "搜索公开网页并返回标题、链接及摘要", json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"top_k":{"type":"integer","minimum":1,"maximum":10}},"required":["query"]}`)), t.webSearch})
	}
	registry.RegisterTool(callable{NewBaseTool("memory_search", "在当前用户的跨会话记忆中检索偏好、事实和习惯", json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"top_k":{"type":"integer","minimum":1,"maximum":20}},"required":["query"]}`)), t.memorySearch})
	update := NewBaseTool("update_chunk_content", "经用户批准后修正文档分片并更新索引", json.RawMessage(`{"type":"object","properties":{"chunk_id":{"type":"string"},"content":{"type":"string","minLength":1}},"required":["chunk_id","content"]}`))
	save := NewBaseTool("save_memory", "经用户批准后保存长期记忆", json.RawMessage(`{"type":"object","properties":{"content":{"type":"string","minLength":1},"category":{"type":"string","enum":["preference","fact","profile","habit"]},"topic":{"type":"string"}},"required":["content"]}`))
	update.Concurrent, update.Approval = false, true
	save.Concurrent, save.Approval = false, true
	registry.RegisterTool(callable{update, t.update})
	registry.RegisterTool(callable{save, t.saveMemory})
	if d.Wiki != nil && len(t.kbIDs) > 0 {
		RegisterWikiTools(registry, d.Wiki, scope.TenantID, scope.UserID, t.kbIDs)
	}
	if d.Sandbox != nil && scope.EnableSandbox {
		RegisterSandboxTools(registry, d.Sandbox, scope.TenantID, scope.UserID, scope.SessionID)
	}
	if d.Collab != nil && scope.EnableCollaboration {
		RegisterCollaborationTools(registry, d.Collab, scope.CollabScope, scope.ChildExecutor, scope.IsChild, scope.ChildName)
	}
	return registry
}

func (t scopedTools) restrict(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return t.kbIDs, nil
	}
	for _, id := range requested {
		if _, ok := t.kbNames[id]; !ok {
			return nil, fmt.Errorf("知识库不在本次请求的授权范围内")
		}
	}
	return requested, nil
}

type retrievalHit struct {
	ChunkID      string   `json:"chunk_id"`
	DocID        string   `json:"doc_id"`
	DocName      string   `json:"doc_name"`
	VectorScore  *float64 `json:"vector_score"`
	KeywordScore *float64 `json:"keyword_score"`
	RRFScore     float64  `json:"rrf_score"`
	RerankScore  *float64 `json:"rerank_score"`
	RankBefore   int      `json:"rank_before"`
	RankAfter    int      `json:"rank_after"`
}

func (t scopedTools) search(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		retrieval.SearchRequest
		KBIDs []string `json:"kb_ids"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Mode == "" {
		input.Mode = retrieval.Hybrid
	}
	ids, err := t.restrict(input.KBIDs)
	if err != nil {
		return nil, err
	}
	result, err := t.deps.Search.Search(ctx, t.scope.TenantID, t.scope.UserID, ids, input.SearchRequest)
	if err != nil {
		return nil, err
	}

	var body strings.Builder
	var best float64
	for _, block := range result.Contexts {
		best = max(best, block.Score)
		fmt.Fprintf(&body, "[%d] %s | %s | 第 %d 页 | %s\n%s\n\n", block.Index, block.KBName, block.DocName, block.PageNum,
			block.HeadingPath, textutil.TruncateRunes(block.Content, 1800))
	}
	retry := len(result.Citations) == 0 || best < 0.25
	if retry {
		body.WriteString("未检索到可靠证据。请改写查询词或放宽检索条件，发起二次检索。")
	}
	hits, err := t.searchDetails(ctx, result.Trace)
	if err != nil {
		return nil, err
	}
	return &ToolResult{Success: true, Output: strings.TrimSpace(body.String()), Data: map[string]any{
		"citations": result.Citations, "retry_recommended": retry,
		"retrieval_trace": map[string]any{"results": hits, "vector_hits": result.Trace.VectorHits,
			"keyword_hits": result.Trace.KeywordHits, "rrf_hits": result.Trace.RRFHits, "rerank_changes": result.Trace.RerankChanges},
	}}, nil
}

func (t scopedTools) searchDetails(ctx context.Context, trace retrieval.RetrievalTrace) ([]retrievalHit, error) {
	vector := make(map[string]float64)
	keyword := make(map[string]float64)
	reranked := make(map[string]retrieval.RerankChange)
	for _, hit := range trace.VectorHits {
		vector[hit.ChunkID] = hit.Score
	}
	for _, hit := range trace.KeywordHits {
		keyword[hit.ChunkID] = hit.Score
	}
	for _, change := range trace.RerankChanges {
		reranked[change.ChunkID] = change
	}
	docIDs := make([]string, 0, len(trace.RRFHits))
	for _, hit := range trace.RRFHits {
		docIDs = append(docIDs, hit.DocID)
	}
	names := make(map[string]string)
	if len(docIDs) != 0 {
		docs, err := t.deps.Documents.ListByIDs(ctx, t.scope.TenantID, docIDs)
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			names[doc.ID] = doc.Filename
		}
	}
	hits := make([]retrievalHit, 0, len(trace.RRFHits))
	for _, hit := range trace.RRFHits {
		item := retrievalHit{ChunkID: hit.ChunkID, DocID: hit.DocID, DocName: names[hit.DocID],
			RRFScore: hit.Score, RankBefore: hit.Rank, RankAfter: hit.Rank}
		if score, ok := vector[hit.ChunkID]; ok {
			item.VectorScore = &score
		}
		if score, ok := keyword[hit.ChunkID]; ok {
			item.KeywordScore = &score
		}
		if change, ok := reranked[hit.ChunkID]; ok {
			item.RankAfter = change.Rank
			item.RerankScore = &change.Score
		}
		hits = append(hits, item)
	}
	slices.SortFunc(hits, func(a, b retrievalHit) int { return a.RankAfter - b.RankAfter })
	return hits, nil
}

type documentItem struct {
	ID        string `json:"doc_id"`
	KBID      string `json:"kb_id"`
	Filename  string `json:"filename"`
	FileExt   string `json:"file_ext"`
	PageCount int    `json:"page_count"`
	Summary   string `json:"summary"`
	Status    string `json:"status"`
}

func (t scopedTools) list(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		Keyword string   `json:"keyword"`
		KBIDs   []string `json:"kb_ids"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	ids, err := t.restrict(input.KBIDs)
	if err != nil {
		return nil, err
	}
	docs, err := t.deps.Documents.ListReady(ctx, t.scope.TenantID, ids, strings.TrimSpace(input.Keyword))
	if err != nil {
		return nil, err
	}
	directory := make([]documentItem, 0, len(docs))
	var body strings.Builder
	for _, doc := range docs {
		directory = append(directory, documentItem{doc.ID, doc.KBID, doc.Filename, doc.FileExt, doc.PageCount, doc.Summary, doc.Status})
		fmt.Fprintf(&body, "%s | doc_id=%s | %s | %d 页 | %s\n", doc.Filename, doc.ID, doc.FileExt, doc.PageCount,
			textutil.TruncateRunes(doc.Summary, 200))
	}
	if len(docs) == 0 {
		body.WriteString("授权范围内没有符合条件且可读取的文档。")
	}
	return &ToolResult{Success: true, Output: strings.TrimSpace(body.String()), Data: map[string]any{"documents": directory}}, nil
}

func (t scopedTools) document(ctx context.Context, id string) (model.Document, error) {
	doc, err := t.deps.Documents.Get(ctx, t.scope.TenantID, id)
	if err != nil {
		return doc, err
	}
	if _, ok := t.kbNames[doc.KBID]; !ok || doc.Status != "ready" {
		return model.Document{}, pgx.ErrNoRows
	}
	return doc, nil
}

func (t scopedTools) read(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		DocID string `json:"doc_id"`
		Start int    `json:"start_page"`
		End   int    `json:"end_page"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	doc, err := t.document(ctx, input.DocID)
	if err != nil {
		return nil, err
	}
	start, end := max(input.Start, 1), input.End
	if end == 0 {
		end = doc.PageCount
	}
	if start > end || end > doc.PageCount {
		return nil, fmt.Errorf("页码区间超出文档范围")
	}
	parents, err := t.deps.Chunks.ParentPages(ctx, t.scope.TenantID, doc.ID, start, end)
	if err != nil {
		return nil, err
	}
	if len(parents) == 0 {
		return &ToolResult{Success: true, Output: "所选页码没有正文。"}, nil
	}
	var body strings.Builder
	var sources []model.Citation
	for _, parent := range parents {
		if len(sources) == 0 || sources[len(sources)-1].PageNum != parent.PageNum {
			source := model.Citation{Index: len(sources) + 1, KBID: doc.KBID, KBName: t.kbNames[doc.KBID], DocID: doc.ID,
				DocName: doc.Filename, ChunkID: parent.ID, PageNum: parent.PageNum, HeadingPath: parent.HeadingPath,
				StartOffset: parent.StartOffset, EndOffset: parent.EndOffset, Snippet: textutil.TruncateRunes(parent.Content, 320), Score: 1}
			sources = append(sources, source)
			fmt.Fprintf(&body, "\n[%d] %s | 第 %d 页\n", source.Index, doc.Filename, parent.PageNum)
		} else {
			sources[len(sources)-1].EndOffset = max(sources[len(sources)-1].EndOffset, parent.EndOffset)
		}
		if parent.HeadingPath != "" {
			fmt.Fprintf(&body, "%s\n", parent.HeadingPath)
		}
		fmt.Fprintf(&body, "%s\n", parent.Content)
	}
	return &ToolResult{Success: true, Output: strings.TrimSpace(body.String()), Data: map[string]any{"citations": sources}}, nil
}

func (t scopedTools) update(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		ChunkID string `json:"chunk_id"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	chunk, err := t.deps.Chunks.GetVisible(ctx, t.scope.TenantID, t.scope.UserID, input.ChunkID)
	if err != nil {
		return nil, err
	}
	if _, ok := t.kbNames[chunk.KBID]; !ok {
		return nil, pgx.ErrNoRows
	}
	chunk, err = t.deps.Editor.UpdateChunk(ctx, t.scope.TenantID, t.scope.UserID, input.ChunkID, input.Content)
	if err != nil {
		return nil, err
	}
	return &ToolResult{Success: true, Output: "已修正文档分片并更新索引。", Data: map[string]any{"chunk_id": chunk.ID}}, nil
}

func (t scopedTools) memorySearch(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		Query string `json:"query"`
		TopK  int    `json:"top_k"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.TopK == 0 {
		input.TopK = 5
	}
	memories, err := t.deps.Memory.Search(ctx, t.scope.TenantID, t.scope.UserID, input.Query, input.TopK)
	if err != nil {
		return nil, err
	}
	var body strings.Builder
	for _, item := range memories {
		fmt.Fprintf(&body, "%s %s %s\n", item.Category, item.Topic, item.Content)
	}
	if len(memories) == 0 {
		body.WriteString("未找到相关的已确认记忆。")
	}
	return &ToolResult{Success: true, Output: strings.TrimSpace(body.String()), Data: map[string]any{"memories": memories}}, nil
}

func (t scopedTools) saveMemory(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input memory.Input
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	input.Confirmed = nil
	item, err := t.deps.Memory.Create(ctx, t.scope.TenantID, t.scope.UserID, t.scope.SessionID, input)
	if err != nil {
		return nil, err
	}
	return &ToolResult{Success: true, Output: "已保存长期记忆。", Data: map[string]any{"memory": item}}, nil
}
