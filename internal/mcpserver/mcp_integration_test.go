package mcpserver_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/mcpserver"
	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/internal/worker"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"
)

func TestMCPStreamableHTTP(t *testing.T) {
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cfg, err := config.Load()
	must(t, err)
	for _, key := range []string{"OPENAI_API_KEY", "EMBEDDING_API_KEY", "RERANK_API_KEY", "VLM_API_URL"} {
		t.Setenv(key, "")
	}
	admin, err := pgx.Connect(ctx, cfg.DatabaseURL)
	must(t, err)
	t.Cleanup(func() { must(t, admin.Close(context.Background())) })
	database := "knopilot_mcp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{database}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+identifier)
	must(t, err)
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+identifier)
		must(t, err)
	})
	databaseURL, err := url.Parse(cfg.DatabaseURL)
	must(t, err)
	databaseURL.Path, databaseURL.RawPath = "/"+database, ""
	pool, err := db.Open(ctx, databaseURL.String())
	must(t, err)
	t.Cleanup(pool.Close)
	cache := &redis.Client{Client: goredis.NewClient(&goredis.Options{Addr: cfg.RedisAddr, DB: 12})}
	must(t, cache.Ping(ctx).Err())
	t.Cleanup(func() { must(t, cache.Close()) })
	objects, err := storage.Open(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	must(t, err)

	knowledge := repository.NewKnowledgeBaseRepository(pool)
	docs := repository.NewDocumentRepository(pool)
	chunks := repository.NewChunkRepository(pool)
	endpoints := repository.NewMCPEndpointRepository(pool)
	providers := llm.NewProviderResolver(repository.NewTenantRepository(pool), cfg.EmbeddingDim)
	engine := retrieval.NewEngine(chunks, docs, knowledge, providers)
	queue := worker.NewIngestQueue(cache)
	ingest := worker.NewIngestWorker(queue, docs, knowledge, objects, parser.NewRegistry(), providers)
	documents := service.NewDocumentService(docs, chunks, knowledge, objects, queue, providers, engine)
	work, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); ingest.Run(work, 1) }()
	t.Cleanup(func() { stop(); <-done })
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	owner, err := accounts.Register(ctx, service.RegisterInput{Username: "owner", Password: "a", TenantID: "mcp", TenantName: "MCP"})
	must(t, err)
	member, err := accounts.Register(ctx, service.RegisterInput{Username: "member", Password: "a", TenantID: "mcp"})
	must(t, err)
	other, err := accounts.Register(ctx, service.RegisterInput{Username: "owner", Password: "a", TenantID: "mcp-other", TenantName: "Other"})
	must(t, err)

	settings := model.DefaultKnowledgeBaseSettings()
	settings.Name = "维护知识库"
	kbService := service.NewKnowledgeBaseService(knowledge, objects)
	allowed, err := kbService.Create(ctx, owner.User.TenantID, owner.User.ID, settings)
	must(t, err)
	settings.Name = "私有维护知识库"
	settings.Visibility = model.VisibilityPrivate
	denied, err := kbService.Create(ctx, owner.User.TenantID, owner.User.ID, settings)
	must(t, err)
	publicDoc := ingestMCPDocument(t, ctx, documents, docs, objects, allowed, "maintenance.md", "# 维护\n\n海底光缆维护 submarine maintenance 校验流程。")
	privateDoc := ingestMCPDocument(t, ctx, documents, docs, objects, denied, "private.md", "# 内部记录\n\n机房保密巡检记录。")

	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler.RegisterMCPRoutes(router, router.Group("/api/v1", middleware.Authenticate(jwt)), endpoints,
		mcpserver.NewServer(endpoints, knowledge, docs, chunks, engine, cache))
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	client := server.Client()
	const management = "/api/v1/mcp/endpoints"
	create := mcpRequest(t, ctx, client, http.MethodPost, server.URL+management, "Authorization", "Bearer "+owner.Token,
		map[string]any{"name": "维护查询", "allowed_kb_ids": []string{allowed.ID}}, http.StatusCreated)
	var created struct {
		Data struct {
			model.MCPEndpoint
			APIKey string `json:"api_key"`
		} `json:"data"`
	}
	must(t, json.Unmarshal(create.body, &created))
	apiKey := created.Data.APIKey
	if raw, err := hex.DecodeString(strings.TrimPrefix(apiKey, "kp_mcp_")); err != nil ||
		!strings.HasPrefix(apiKey, "kp_mcp_") || len(raw) != 32 ||
		bytes.Count(create.body, []byte(apiKey)) != 1 || create.header.Get("Cache-Control") != "no-store" {
		t.Fatal("创建响应未返回符合格式的一次性 API Key")
	}
	endpoint, err := endpoints.GetByID(ctx, created.Data.ID)
	must(t, err)
	hash := sha256.Sum256([]byte(apiKey))
	if endpoint.APIKeyHash != hex.EncodeToString(hash[:]) || endpoint.APIKeyPrefix != apiKey[:15] || !endpoint.Enabled {
		t.Fatal("端点持久化哈希、前缀或默认启用状态错误")
	}
	url := server.URL + "/mcp/" + endpoint.ID
	init := mcpRequest(t, ctx, client, http.MethodPost, url, "Authorization", "Bearer "+apiKey,
		rpcRequest("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "KnoPilot integration", "version": "1"}}), http.StatusOK)
	if init.header.Get("Mcp-Session-Id") != "" || !bytes.Contains(init.body, []byte(`"protocolVersion":"2025-06-18"`)) {
		t.Fatalf("无状态初始化响应错误 %s", init.body)
	}
	mcpRequest(t, ctx, client, http.MethodPost, url, "X-API-Key", "invalid", rpcRequest("tools/list", nil), http.StatusUnauthorized)
	tools := mcpRequest(t, ctx, client, http.MethodPost, url, "X-API-Key", apiKey, rpcRequest("tools/list", nil), http.StatusOK)
	var listing struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	must(t, json.Unmarshal(tools.body, &listing))
	names := make([]string, 0, len(listing.Result.Tools))
	for _, tool := range listing.Result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"list_documents", "read_document", "search_knowledge"}) {
		t.Fatalf("工具列表错误 %s", tools.body)
	}
	call := func(key, path, name string, args map[string]any) rpcResult {
		t.Helper()
		res := mcpRequest(t, ctx, client, http.MethodPost, path, "X-API-Key", key,
			rpcRequest("tools/call", map[string]any{"name": name, "arguments": args}), http.StatusOK)
		var result rpcResult
		must(t, json.Unmarshal(res.body, &result))
		return result
	}
	listed := call(apiKey, url, "list_documents", nil)
	if listed.Result.IsError || !bytes.Contains(listed.Result.Structured, []byte(publicDoc.ID)) || bytes.Contains(listed.Result.Structured, []byte(privateDoc.ID)) {
		t.Fatalf("默认文档访问范围错误 %+v", listed)
	}
	used, err := endpoints.GetByID(ctx, endpoint.ID)
	must(t, err)
	if used.LastUsedAt == nil || used.LastUsedAt.Before(endpoint.CreatedAt) || !used.UpdatedAt.Equal(endpoint.UpdatedAt) {
		t.Fatalf("最近使用时间错误 %+v", used)
	}
	search := call(apiKey, url, "search_knowledge", map[string]any{"query": "海底光缆维护 submarine maintenance", "top_k": 1})
	if search.Result.IsError || !bytes.Contains(search.Result.Structured, []byte(publicDoc.ID)) || !bytes.Contains(search.Result.Structured, []byte("citations")) {
		t.Fatalf("检索正文或引用错误 %+v", search)
	}
	read := call(apiKey, url, "read_document", map[string]any{"doc_id": publicDoc.ID, "start_page": 1, "end_page": 1})
	if read.Result.IsError || !bytes.Contains(read.Result.Structured, []byte("submarine maintenance")) {
		t.Fatalf("读取正文错误 %+v", read)
	}
	unchanged, err := endpoints.GetByID(ctx, endpoint.ID)
	must(t, err)
	if unchanged.LastUsedAt == nil || !unchanged.LastUsedAt.Equal(*used.LastUsedAt) {
		t.Fatal("短时间内重复更新了最近使用时间")
	}
	for _, forbidden := range []rpcResult{
		call(apiKey, url, "list_documents", map[string]any{"kb_ids": []string{allowed.ID, denied.ID}}),
		call(apiKey, url, "read_document", map[string]any{"doc_id": privateDoc.ID}),
	} {
		if !forbidden.Result.IsError || !strings.Contains(forbidden.Result.message(), "无权限") {
			t.Fatalf("越权调用未被拒绝 %+v", forbidden)
		}
	}
	explicitEmpty := call(apiKey, url, "list_documents", map[string]any{"kb_ids": []string{}})
	if string(explicitEmpty.Result.Structured) != `{"documents":[]}` {
		t.Fatalf("显式空范围错误 %s", explicitEmpty.Result.Structured)
	}

	list := mcpRequest(t, ctx, client, http.MethodGet, server.URL+management, "Authorization", "Bearer "+owner.Token, nil, http.StatusOK)
	if !bytes.Contains(list.body, []byte(endpoint.ID)) || bytes.Contains(list.body, []byte(apiKey)) || bytes.Contains(list.body, []byte(endpoint.APIKeyHash)) {
		t.Fatal("端点列表缺少端点信息或包含密钥")
	}
	otherList := mcpRequest(t, ctx, client, http.MethodGet, server.URL+management, "Authorization", "Bearer "+other.Token, nil, http.StatusOK)
	if !bytes.Contains(otherList.body, []byte(`"data":[]`)) {
		t.Fatalf("端点列表未按租户隔离 %s", otherList.body)
	}
	manage := server.URL + management + "/" + endpoint.ID
	mcpRequest(t, ctx, client, http.MethodPut, manage, "Authorization", "Bearer "+member.Token, map[string]any{"enabled": false}, http.StatusNotFound)
	mcpRequest(t, ctx, client, http.MethodPut, manage, "Authorization", "Bearer "+owner.Token,
		map[string]any{"allowed_tools": []string{"list_documents"}, "rate_limit_per_minute": 1}, http.StatusOK)
	tools = mcpRequest(t, ctx, client, http.MethodPost, url, "X-API-Key", apiKey, rpcRequest("tools/list", nil), http.StatusOK)
	if !bytes.Contains(tools.body, []byte(`"name":"list_documents"`)) || bytes.Contains(tools.body, []byte(`"name":"search_knowledge"`)) {
		t.Fatalf("白名单未过滤工具 %s", tools.body)
	}
	blocked := call(apiKey, url, "search_knowledge", map[string]any{"query": "维护"})
	if len(blocked.Error) == 0 && !blocked.Result.IsError {
		t.Fatal("工具白名单未拒绝直接调用")
	}
	updated, err := endpoints.GetByID(ctx, endpoint.ID)
	must(t, err)
	if !slices.Equal(updated.AllowedKBIDs, []string{allowed.ID}) || updated.RateLimitPerMinute != 1 {
		t.Fatalf("更新后的授权范围或限流配置错误 %+v", updated)
	}
	var limited rpcResult
	for range 3 {
		limited = call(apiKey, url, "list_documents", nil)
		if limited.Result.IsError {
			break
		}
	}
	if !limited.Result.IsError || !strings.Contains(limited.Result.message(), "超过每分钟调用次数上限") {
		t.Fatalf("超过阈值后仍可调用工具 %+v", limited)
	}
	mcpRequest(t, ctx, client, http.MethodPut, manage, "Authorization", "Bearer "+owner.Token, map[string]any{"enabled": false}, http.StatusOK)
	mcpRequest(t, ctx, client, http.MethodPost, url, "X-API-Key", apiKey, rpcRequest("tools/list", nil), http.StatusUnauthorized)
	mcpRequest(t, ctx, client, http.MethodDelete, manage, "Authorization", "Bearer "+owner.Token, nil, http.StatusNoContent)
	mcpRequest(t, ctx, client, http.MethodPost, url, "X-API-Key", apiKey, rpcRequest("tools/list", nil), http.StatusUnauthorized)
}

type rpcResult struct {
	Error  json.RawMessage `json:"error"`
	Result toolResult      `json:"result"`
}

type toolResult struct {
	IsError    bool                    `json:"isError"`
	Structured json.RawMessage         `json:"structuredContent"`
	Content    []struct{ Text string } `json:"content"`
}

func (r toolResult) message() string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

func rpcRequest(method string, params map[string]any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
}

type httpResult struct {
	body   []byte
	header http.Header
}

func mcpRequest(t *testing.T, ctx context.Context, client *http.Client, method, url, header, value string, input any, status int) httpResult {
	t.Helper()
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		must(t, err)
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	must(t, err)
	request.Header.Set(header, value)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	response, err := client.Do(request)
	must(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	must(t, err)
	if response.StatusCode != status {
		t.Fatalf("%s %s 返回 %d，期望 %d：%s", method, url, response.StatusCode, status, data)
	}
	return httpResult{body: data, header: response.Header}
}

func ingestMCPDocument(t *testing.T, ctx context.Context, svc *service.DocumentService, docs *repository.DocumentRepository,
	objects *storage.Client, kb model.KnowledgeBase, name, content string) model.Document {
	t.Helper()
	result, err := svc.Upload(ctx, kb.TenantID, kb.OwnerUserID, kb.ID,
		service.UploadDocument{Filename: name, MIMEType: "text/markdown", Content: []byte(content)})
	must(t, err)
	t.Cleanup(func() { must(t, objects.Delete(context.Background(), result.StorageKey)) })
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		doc, err := docs.Get(deadline, kb.TenantID, result.ID)
		must(t, err)
		switch doc.Status {
		case "ready":
			return doc
		case "failed":
			t.Fatalf("文档入库失败 %s", doc.ErrorMessage)
		}
		select {
		case <-deadline.Done():
			t.Fatal(deadline.Err())
		case <-ticker.C:
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
