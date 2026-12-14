package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
)

const (
	searchKnowledgeTool = "search_knowledge"
	listDocumentsTool   = "list_documents"
	readDocumentTool    = "read_document"
)

func DefaultTools() []string {
	return []string{searchKnowledgeTool, listDocumentsTool, readDocumentTool}
}

type Server struct {
	endpoints *repository.MCPEndpointRepository
	knowledge *repository.KnowledgeBaseRepository
	documents *repository.DocumentRepository
	chunks    *repository.ChunkRepository
	retrieval *retrieval.Engine
	cache     *redis.Client
	handler   http.Handler
}

type endpointContextKey struct{}
type callContextKey struct{}

type callArguments struct {
	KBIDs     []string       `json:"kb_ids"`
	Query     string         `json:"query"`
	Mode      retrieval.Mode `json:"mode"`
	TopK      *int           `json:"top_k"`
	DocID     string         `json:"doc_id"`
	StartPage *int           `json:"start_page"`
	EndPage   *int           `json:"end_page"`
}

func NewServer(endpoints *repository.MCPEndpointRepository, knowledge *repository.KnowledgeBaseRepository,
	documents *repository.DocumentRepository, chunks *repository.ChunkRepository,
	engine *retrieval.Engine, cache *redis.Client) *Server {
	s := &Server{endpoints: endpoints, knowledge: knowledge, documents: documents, chunks: chunks, retrieval: engine, cache: cache}
	protocol := server.NewMCPServer("KnoPilot", "1.0.0",
		server.WithToolCapabilities(false), server.WithToolFilter(filterTools), server.WithToolHandlerMiddleware(s.authorizeCall))
	allowedKBIDs := mcp.WithArray("kb_ids", mcp.WithStringItems(), mcp.Description("知识库 ID，省略时使用端点授权范围"))
	protocol.AddTool(mcp.NewTool(searchKnowledgeTool, mcp.WithDescription("搜索知识库正文并返回来源引用"),
		allowedKBIDs, mcp.WithString("query", mcp.Required()),
		mcp.WithString("mode", mcp.Enum(string(retrieval.Hybrid), string(retrieval.Semantic), string(retrieval.Keyword))),
		mcp.WithInteger("top_k", mcp.Min(1), mcp.Max(100))), s.searchKnowledge)
	protocol.AddTool(mcp.NewTool(listDocumentsTool, mcp.WithDescription("列出知识库文档及摘要"),
		allowedKBIDs, mcp.WithString("query", mcp.Description("文件名关键词"))), s.listDocuments)
	protocol.AddTool(mcp.NewTool(readDocumentTool, mcp.WithDescription("按页码读取文档正文"),
		allowedKBIDs, mcp.WithString("doc_id", mcp.Required()), mcp.WithInteger("start_page", mcp.Min(1)),
		mcp.WithInteger("end_page", mcp.Min(1))), s.readDocument)
	s.handler = server.NewStreamableHTTPServer(protocol, server.WithStateLess(true), server.WithDisableStreaming(true))
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if authorization := r.Header.Get("Authorization"); authorization != "" {
			parts := strings.Fields(authorization)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				http.Error(w, "MCP API Key 无效", http.StatusUnauthorized)
				return
			}
			key = parts[1]
		}
		if key == "" {
			http.Error(w, "需要 MCP API Key", http.StatusUnauthorized)
			return
		}

		endpoint, err := s.endpoints.GetByID(r.Context(), r.PathValue("endpointId"))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.ErrorContext(r.Context(), "读取 MCP 端点失败", "error", err)
			http.Error(w, "读取 MCP 端点失败", http.StatusInternalServerError)
			return
		}
		hash := sha256.Sum256([]byte(key))
		if !endpoint.Enabled || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(hash[:])), []byte(endpoint.APIKeyHash)) != 1 {
			http.Error(w, "MCP API Key 无效或端点未启用", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), endpointContextKey{}, endpoint)))
	})
}

func filterTools(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	endpoint, _ := ctx.Value(endpointContextKey{}).(model.MCPEndpoint)
	visible := make([]mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		if slices.Contains(endpoint.AllowedTools, tool.Name) {
			visible = append(visible, tool)
		}
	}
	return visible
}

func (s *Server) authorizeCall(next server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		endpoint, _ := ctx.Value(endpointContextKey{}).(model.MCPEndpoint)
		if !slices.Contains(endpoint.AllowedTools, request.Params.Name) {
			return mcp.NewToolResultError("无权限调用该工具"), nil
		}
		var args callArguments
		if err := request.BindArguments(&args); err != nil {
			return mcp.NewToolResultError("工具参数格式无效"), nil
		}
		// 结合端点白名单与知识库当前可见范围，校验本次调用的访问范围。
		kbIDs, err := s.authorizedKBIDs(ctx, endpoint, args.KBIDs)
		if err != nil {
			return nil, err
		}
		if kbIDs == nil {
			return mcp.NewToolResultError("无权限访问请求中的知识库"), nil
		}
		args.KBIDs = kbIDs

		allowed, _, err := s.cache.Allow(ctx, "mcp:"+endpoint.ID, int64(endpoint.RateLimitPerMinute), time.Minute)
		if err != nil {
			return mcpFailure(ctx, "检查 MCP 端点限流失败", err)
		}
		if !allowed {
			return mcp.NewToolResultError("MCP 端点已超过每分钟调用次数上限"), nil
		}
		if endpoint.LastUsedAt == nil || time.Since(*endpoint.LastUsedAt) >= repository.MCPUsageUpdateInterval {
			if err := s.endpoints.TouchLastUsed(ctx, endpoint.ID); err != nil {
				return mcpFailure(ctx, "更新 MCP 端点调用时间失败", err)
			}
		}
		return next(context.WithValue(ctx, callContextKey{}, args), request)
	}
}

func (s *Server) authorizedKBIDs(ctx context.Context, endpoint model.MCPEndpoint, requested []string) ([]string, error) {
	ids := requested
	if ids == nil {
		ids = endpoint.AllowedKBIDs
	}
	if len(ids) == 0 {
		return []string{}, nil
	}
	for _, id := range ids {
		if !slices.Contains(endpoint.AllowedKBIDs, id) {
			return nil, nil
		}
	}
	visible, err := s.knowledge.ListVisibleByIDs(ctx, endpoint.TenantID, endpoint.OwnerUserID, ids)
	if err != nil {
		slog.ErrorContext(ctx, "查询 MCP 知识库授权失败", "error", err)
		return nil, errors.New("查询 MCP 知识库授权失败")
	}
	visibleIDs := make([]string, 0, len(visible))
	for _, kb := range visible {
		visibleIDs = append(visibleIDs, kb.ID)
	}
	for _, id := range requested {
		if !slices.Contains(visibleIDs, id) {
			return nil, nil
		}
	}
	return visibleIDs, nil
}

func (s *Server) searchKnowledge(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	endpoint := ctx.Value(endpointContextKey{}).(model.MCPEndpoint)
	args := ctx.Value(callContextKey{}).(callArguments)
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return mcp.NewToolResultError("query 不能为空"), nil
	}
	if args.Mode == "" {
		args.Mode = retrieval.Hybrid
	}
	if args.Mode != retrieval.Hybrid && args.Mode != retrieval.Semantic && args.Mode != retrieval.Keyword {
		return mcp.NewToolResultError("mode 必须为 hybrid、semantic 或 keyword"), nil
	}
	var topK int
	if args.TopK != nil {
		topK = *args.TopK
		if topK < 1 || topK > 100 {
			return mcp.NewToolResultError("top_k 必须介于 1 和 100 之间"), nil
		}
	}
	result, err := s.retrieval.Search(ctx, endpoint.TenantID, endpoint.OwnerUserID, args.KBIDs,
		retrieval.SearchRequest{Query: query, Mode: args.Mode, TopK: topK})
	if err != nil {
		return mcpFailure(ctx, "搜索知识库失败", err)
	}
	return mcp.NewToolResultJSON(map[string]any{"contexts": result.Contexts, "citations": result.Citations})
}

type documentInfo struct {
	ID        string `json:"id"`
	KBID      string `json:"kb_id"`
	Filename  string `json:"filename"`
	FileExt   string `json:"file_ext"`
	Status    string `json:"status"`
	PageCount int    `json:"page_count"`
	Summary   string `json:"summary"`
}

func (s *Server) listDocuments(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	endpoint := ctx.Value(endpointContextKey{}).(model.MCPEndpoint)
	args := ctx.Value(callContextKey{}).(callArguments)
	query := strings.ToLower(strings.TrimSpace(args.Query))
	result := []documentInfo{}
	for _, kbID := range args.KBIDs {
		documents, err := s.documents.List(ctx, endpoint.TenantID, kbID)
		if err != nil {
			return mcpFailure(ctx, "查询知识库文档失败", err)
		}
		for _, doc := range documents {
			if strings.Contains(strings.ToLower(doc.Filename), query) {
				result = append(result, documentInfo{ID: doc.ID, KBID: doc.KBID, Filename: doc.Filename,
					FileExt: doc.FileExt, Status: doc.Status, PageCount: doc.PageCount, Summary: doc.Summary})
			}
		}
	}
	return mcp.NewToolResultJSON(map[string]any{"documents": result})
}

type documentSection struct {
	ChunkID     string `json:"chunk_id"`
	PageNum     int    `json:"page_num"`
	HeadingPath string `json:"heading_path"`
	Content     string `json:"content"`
}

func (s *Server) readDocument(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	endpoint := ctx.Value(endpointContextKey{}).(model.MCPEndpoint)
	args := ctx.Value(callContextKey{}).(callArguments)
	if strings.TrimSpace(args.DocID) == "" {
		return mcp.NewToolResultError("doc_id 不能为空"), nil
	}
	startPage := 1
	if args.StartPage != nil {
		startPage = *args.StartPage
	}
	if startPage < 1 || args.EndPage != nil && *args.EndPage < startPage {
		return mcp.NewToolResultError("页码必须为正整数，结束页码必须大于或等于开始页码"), nil
	}
	// 文档按所属知识库授权，避免直接传入其他知识库的文档 ID 读取正文。
	doc, err := s.documents.Get(ctx, endpoint.TenantID, args.DocID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !slices.Contains(args.KBIDs, doc.KBID) {
		return mcp.NewToolResultError("文档不存在或无权限读取"), nil
	}
	if err != nil {
		return mcpFailure(ctx, "读取文档失败", err)
	}
	if doc.Status != "ready" {
		return mcp.NewToolResultError("文档尚未完成入库"), nil
	}
	chunks, err := s.chunks.List(ctx, endpoint.TenantID, doc.ID, "parent")
	if err != nil {
		return mcpFailure(ctx, "读取文档分片失败", err)
	}
	sections := []documentSection{}
	for _, chunk := range chunks {
		if chunk.PageNum >= startPage && (args.EndPage == nil || chunk.PageNum <= *args.EndPage) {
			sections = append(sections, documentSection{ChunkID: chunk.ID, PageNum: chunk.PageNum,
				HeadingPath: chunk.HeadingPath, Content: chunk.Content})
		}
	}
	return mcp.NewToolResultJSON(map[string]any{"doc_id": doc.ID, "kb_id": doc.KBID, "filename": doc.Filename, "sections": sections})
}

func mcpFailure(ctx context.Context, message string, err error) (*mcp.CallToolResult, error) {
	slog.ErrorContext(ctx, message, "error", err)
	return nil, errors.New(message)
}
