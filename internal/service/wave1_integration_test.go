package service_test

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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/pgvector/pgvector-go"

	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/service"
)

type integrationAPI struct {
	url    string
	client *http.Client
}

func TestWave1Integration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	t.Chdir("../..")
	cfg, err := config.Load()
	requireNoError(t, err)
	for _, key := range []string{
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_CHAT_MODEL", "EMBEDDING_API_KEY", "EMBEDDING_API_URL", "EMBEDDING_MODEL",
		"RERANK_API_KEY", "RERANK_API_URL", "VLM_API_KEY", "VLM_API_URL", "WEB_SEARCH_API_KEY",
	} {
		t.Setenv(key, "")
	}

	pool := openIntegrationDatabase(t, ctx, cfg.DatabaseURL)
	cache, err := redis.Open(ctx, cfg.RedisAddr)
	requireNoError(t, err)
	t.Cleanup(func() { requireNoError(t, cache.Close()) })

	objects, err := storage.Open(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	requireNoError(t, err)

	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	knowledge := service.NewKnowledgeBaseService(repository.NewKnowledgeBaseRepository(pool), objects)
	gin.SetMode(gin.TestMode)
	server := httptest.NewServer(handler.NewRouter(pool, cache, jwt, accounts, knowledge))
	t.Cleanup(server.Close)
	api := integrationAPI{server.URL, server.Client()}

	t.Run("migration", func(t *testing.T) {
		verifyMigration(t, ctx, pool)
	})
	t.Run("health_and_redis", func(t *testing.T) {
		call[map[string]string](t, api, http.MethodGet, "/healthz", "", nil, http.StatusOK)
		queue := uuid.NewString()
		requireNoError(t, cache.Push(ctx, queue, "first"))
		requireNoError(t, cache.Push(ctx, queue, "second"))
		for _, want := range []string{"first", "second"} {
			got, err := cache.BlockingPop(ctx, queue, time.Second)
			requireNoError(t, err)
			if got != want {
				t.Fatalf("Redis 队列得到 %q，期望 %q", got, want)
			}
		}

		limitKey := uuid.NewString()
		limitWindow := 24 * time.Hour
		for _, want := range []bool{true, true, false} {
			allowed, remaining, err := cache.Allow(ctx, limitKey, 2, limitWindow)
			requireNoError(t, err)
			if allowed != want || remaining <= 0 || remaining > limitWindow {
				t.Fatalf("Redis 限流得到 %t，重试等待 %s，期望 %t", allowed, remaining, want)
			}
		}
	})

	var admin, member, otherTenant service.AuthResult
	if !t.Run("authentication", func(t *testing.T) {
		requireNoError(t, accounts.SeedDefaultAdmin(ctx))
		requireNoError(t, accounts.SeedDefaultAdmin(ctx))
		apiLogin := func(username, password string) service.AuthResult {
			return call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/login", "",
				service.LoginInput{Username: username, Password: password}, http.StatusOK)
		}
		admin = apiLogin("admin", "admin")
		if admin.Tenant.ID != model.DefaultTenantID || admin.Tenant.Name != "默认工作空间" || admin.User.Role != model.RoleAdmin {
			t.Fatalf("默认管理员和工作空间身份异常: %+v", admin.Account)
		}
		me := call[service.Account](t, api, http.MethodGet, "/api/v1/auth/me", admin.Token, nil, http.StatusOK)
		if me.User.ID != admin.User.ID || me.Tenant.ID != admin.Tenant.ID || me.User.PasswordHash != "" {
			t.Fatalf("当前身份响应异常: %+v", me)
		}
		call[any](t, api, http.MethodGet, "/api/v1/auth/me", "", nil, http.StatusUnauthorized)
		call[any](t, api, http.MethodPost, "/api/v1/auth/register", "",
			service.RegisterInput{Username: " \t", Password: "a"}, http.StatusBadRequest)

		registered := call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/register", "",
			service.RegisterInput{Username: "a", Password: "a"}, http.StatusCreated)
		member = apiLogin("a", "a")
		if member.User.ID != registered.User.ID || member.User.Role != model.RoleMember || member.Tenant.ID != admin.Tenant.ID {
			t.Fatalf("单字符账号响应异常: %+v", member.Account)
		}
		call[any](t, api, http.MethodPost, "/api/v1/auth/register", "",
			service.RegisterInput{Username: "a", Password: "a"}, http.StatusConflict)

		password := strings.Repeat("密码", 20) + "a"
		call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/register", "",
			service.RegisterInput{Username: "符号 !", Password: password}, http.StatusCreated)
		apiLogin("符号 !", password)
		call[any](t, api, http.MethodPost, "/api/v1/auth/login", "",
			service.LoginInput{Username: "符号 !", Password: password + "b"}, http.StatusUnauthorized)

		otherTenant = call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/register", "",
			service.RegisterInput{Username: "a", Password: "a", TenantName: "独立工作空间"}, http.StatusCreated)
		if otherTenant.Tenant.ID == admin.Tenant.ID || otherTenant.User.ID == member.User.ID || otherTenant.User.Role != model.RoleAdmin {
			t.Fatalf("独立工作空间身份异常: %+v", otherTenant.Account)
		}
		resolved := call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/login", "",
			service.LoginInput{Username: "a", Password: "a", TenantID: otherTenant.Tenant.ID}, http.StatusOK)
		if resolved.User.ID != otherTenant.User.ID {
			t.Fatalf("指定工作空间登录返回了其他用户 %q", resolved.User.ID)
		}
	}) {
		return
	}

	t.Run("tenant_settings", func(t *testing.T) {
		path := "/api/v1/tenant/settings"
		secret := uuid.NewString()
		config := model.ModelConfig{
			"openai_api_key": secret, "web_search_api_key": secret,
			"openai_chat_model": "chat-model", "embedding_api_url": "https://embedding.example.invalid",
		}
		saved := call[model.ModelConfig](t, api, http.MethodPut, path, admin.Token, config, http.StatusOK)
		if saved["openai_api_key"] != model.APIKeyMask || saved["web_search_api_key"] != model.APIKeyMask ||
			saved["openai_chat_model"] != config["openai_chat_model"] {
			t.Fatal("模型配置更新响应未正确返回脱敏值")
		}
		got := call[model.ModelConfig](t, api, http.MethodGet, path, admin.Token, nil, http.StatusOK)
		if !reflect.DeepEqual(saved, got) {
			t.Fatal("模型配置读取响应与更新响应不一致")
		}
		call[any](t, api, http.MethodPut, path, member.Token, config, http.StatusForbidden)
		config = model.ModelConfig{
			"openai_api_key": "", "web_search_api_key": model.APIKeyMask, "openai_chat_model": "updated-model",
		}
		updated := call[model.ModelConfig](t, api, http.MethodPut, path, admin.Token, config, http.StatusOK)
		if updated["openai_api_key"] != model.APIKeyMask || updated["web_search_api_key"] != model.APIKeyMask ||
			updated["openai_chat_model"] != config["openai_chat_model"] {
			t.Fatal("模型配置更新未保留脱敏密钥")
		}
		tenant, err := repository.NewTenantRepository(pool).Get(ctx, admin.Tenant.ID)
		requireNoError(t, err)
		if tenant.ModelConfig["openai_api_key"] != secret || tenant.ModelConfig["web_search_api_key"] != secret {
			t.Fatal("空值或脱敏掩码覆盖了数据库中的密钥")
		}
		isolated := call[model.ModelConfig](t, api, http.MethodGet, path, otherTenant.Token, nil, http.StatusOK)
		if len(isolated) != 0 {
			t.Fatal("其他工作空间读取到了模型配置")
		}
	})

	t.Run("tenant_runtime_status", func(t *testing.T) {
		const path = "/api/v1/tenant/runtime-status"
		const envKey = "deployment-credential-test"
		const tenantKey = "tenant-credential-test"
		check := func(api integrationAPI, token string, want llm.RuntimeStatus) {
			t.Helper()
			raw := call[json.RawMessage](t, api, http.MethodGet, path, token, nil, http.StatusOK)
			for _, secret := range []string{"api_key", envKey, tenantKey} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("运行时状态响应包含凭据")
				}
			}
			var got llm.RuntimeStatus
			requireNoError(t, json.Unmarshal(raw, &got))
			if got != want {
				t.Fatalf("运行时状态为 %+v，期望 %+v", got, want)
			}
		}
		call[any](t, api, http.MethodGet, path, "", nil, http.StatusUnauthorized)
		check(api, otherTenant.Token, llm.RuntimeStatus{
			ChatSource: "local", EmbeddingMode: "local", EmbeddingModel: "local-hash-384", RerankSource: "local",
		})

		for key, value := range map[string]string{
			"OPENAI_API_KEY": envKey, "OPENAI_CHAT_MODEL": "deployment-chat",
			"OPENAI_BASE_URL":   "https://account:" + envKey + "@chat.example.invalid/v1?token=" + envKey + "#" + envKey,
			"EMBEDDING_API_KEY": envKey, "EMBEDDING_API_URL": "https://embed.example.invalid/v1", "EMBEDDING_MODEL": "deployment-embed",
			"RERANK_API_KEY": envKey, "RERANK_API_URL": "https://rerank.example.invalid/v1",
			"VLM_API_URL": "https://vlm.example.invalid/parse", "VLM_API_KEY": envKey, "WEB_SEARCH_API_KEY": envKey,
		} {
			t.Setenv(key, value)
		}
		resolver := llm.NewProviderResolver(repository.NewTenantRepository(pool), cfg.EmbeddingDim)
		server := httptest.NewServer(handler.NewRouter(pool, cache, jwt, service.NewAuthService(pool, jwt, resolver), knowledge))
		t.Cleanup(server.Close)
		envAPI := integrationAPI{server.URL, server.Client()}
		envStatus := llm.RuntimeStatus{
			ChatConfigured: true, ChatSource: "env", ChatModel: "deployment-chat", ChatBaseURL: "https://chat.example.invalid/v1",
			EmbeddingMode: "remote", EmbeddingModel: "deployment-embed", RerankConfigured: true, RerankSource: "env",
			VLMConfigured: true, WebSearchConfigured: true,
		}
		check(envAPI, otherTenant.Token, envStatus)

		call[model.ModelConfig](t, envAPI, http.MethodPut, "/api/v1/tenant/settings", otherTenant.Token, model.ModelConfig{
			"openai_api_key": tenantKey, "openai_base_url": "https://tenant.example.invalid/v1", "openai_chat_model": "tenant-chat",
			"embedding_api_key": tenantKey, "embedding_api_url": "https://tenant.example.invalid/v1", "embedding_model": "tenant-embed",
			"rerank_api_key": tenantKey, "rerank_api_url": "https://tenant.example.invalid/rerank", "web_search_api_key": tenantKey,
		}, http.StatusOK)
		check(envAPI, otherTenant.Token, llm.RuntimeStatus{
			ChatConfigured: true, ChatSource: "tenant", ChatModel: "tenant-chat", ChatBaseURL: "https://tenant.example.invalid/v1",
			EmbeddingMode: "remote", EmbeddingModel: "tenant-embed", RerankConfigured: true, RerankSource: "tenant",
			VLMConfigured: true, WebSearchConfigured: true,
		})
		check(api, member.Token, llm.RuntimeStatus{
			ChatConfigured: true, ChatSource: "tenant", ChatModel: "updated-model", ChatBaseURL: "https://api.openai.com/v1",
			EmbeddingMode: "local", EmbeddingModel: "local-hash-384", RerankSource: "local", WebSearchConfigured: true,
		})
	})

	t.Run("knowledge_base_crud_and_isolation", func(t *testing.T) {
		verifyKnowledgeBases(t, ctx, api, pool, objects, admin, member, otherTenant)
	})
}

func openIntegrationDatabase(t *testing.T, ctx context.Context, rawURL string) *pgxpool.Pool {
	t.Helper()
	conn, err := pgx.Connect(ctx, rawURL)
	requireNoError(t, err)
	t.Cleanup(func() { requireNoError(t, conn.Close(context.Background())) })

	databaseURL, err := url.Parse(rawURL)
	requireNoError(t, err)
	dbName := "knopilot_wave1_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	databaseURL.Path = "/" + dbName
	databaseURL.RawPath = ""
	databaseIdentifier := pgx.Identifier{dbName}.Sanitize()
	_, err = conn.Exec(ctx, "CREATE DATABASE "+databaseIdentifier)
	requireNoError(t, err)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := conn.Exec(cleanup, "DROP DATABASE "+databaseIdentifier)
		requireNoError(t, err)
	})

	pool, err := db.Open(ctx, databaseURL.String())
	requireNoError(t, err)
	t.Cleanup(pool.Close)
	requireNoError(t, db.Migrate(ctx, databaseURL.String()))
	return pool
}

func verifyMigration(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	tables := []string{
		"agent_approvals", "agent_collab_messages", "agent_collab_runs", "agent_trace_spans", "agent_traces",
		"chat_messages", "chat_sessions", "document_chunks", "documents", "eval_datasets", "eval_runs",
		"knowledge_bases", "mcp_endpoints", "sandbox_executions", "tenants", "user_memories", "users",
		"wiki_issues", "wiki_pages", "wiki_revisions",
	}
	rows, err := pool.Query(ctx, `
        SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind = 'r' ORDER BY relname`)
	requireNoError(t, err)
	actual, err := pgx.CollectRows(rows, pgx.RowTo[string])
	requireNoError(t, err)
	if !reflect.DeepEqual(actual, tables) {
		t.Fatalf("数据库业务表为 %v，期望 %v", actual, tables)
	}

	var count int
	requireNoError(t, pool.QueryRow(ctx, `
        SELECT count(*) FROM pg_constraint WHERE connamespace = 'public'::regnamespace AND contype = 'f'`).Scan(&count))
	if count != 0 {
		t.Fatalf("数据库含有 %d 个物理外键", count)
	}

	requireNoError(t, pool.QueryRow(ctx, `
        SELECT count(*) FROM pg_class
        WHERE relnamespace = 'public'::regnamespace AND relkind = 'r'
          AND (obj_description(oid, 'pg_class') IS NULL OR EXISTS (
              SELECT 1 FROM pg_attribute WHERE attrelid = pg_class.oid AND attnum > 0
                  AND NOT attisdropped AND col_description(attrelid, attnum) IS NULL
          ))`).Scan(&count))
	if count != 0 {
		t.Fatalf("有 %d 张表或其字段缺少业务注释", count)
	}

	indexDefinitions := map[string]string{
		"idx_users_tenant_username":    "UNIQUE INDEX idx_users_tenant_username ON public.users USING btree (tenant_id, username)",
		"idx_documents_tenant_kb_hash": "UNIQUE INDEX idx_documents_tenant_kb_hash ON public.documents USING btree (tenant_id, kb_id, file_hash)",
		"idx_chunks_scope":             "USING btree (tenant_id, kb_id, chunk_type)",
		"idx_chunks_doc":               "USING btree (doc_id, chunk_type, chunk_index)",
		"idx_chunks_tsv":               "USING gin (tsv)",
		"idx_chunks_embedding":         "USING hnsw (embedding vector_cosine_ops)",
		"idx_memories_scope":           "USING btree (tenant_id, user_id)",
		"idx_memories_tsv":             "USING gin (tsv)",
		"idx_memories_embedding":       "USING hnsw (embedding vector_cosine_ops)",
	}
	for name, expected := range indexDefinitions {
		var definition string
		requireNoError(t, pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1`, name).Scan(&definition))
		if !strings.Contains(definition, expected) {
			t.Fatalf("索引 %s 定义为 %q，期望包含 %q", name, definition, expected)
		}
	}
}

func verifyKnowledgeBases(t *testing.T, ctx context.Context, api integrationAPI, pool *pgxpool.Pool, objects *storage.Client, admin, member, otherTenant service.AuthResult) {
	t.Helper()
	path := "/api/v1/kbs"
	private := call[model.KnowledgeBase](t, api, http.MethodPost, path, admin.Token,
		map[string]string{"name": "私有文档", "visibility": model.VisibilityPrivate}, http.StatusCreated)
	shared := call[model.KnowledgeBase](t, api, http.MethodPost, path, admin.Token,
		map[string]string{"name": "工作空间文档"}, http.StatusCreated)
	if private.OwnerUserID != admin.User.ID || shared.Visibility != model.VisibilityTenant || shared.ChunkSize != 400 {
		t.Fatal("知识库所有者、可见范围或分片默认配置异常")
	}

	privatePath := path + "/" + private.ID
	sharedPath := path + "/" + shared.ID
	call[model.KnowledgeBase](t, api, http.MethodGet, privatePath, admin.Token, nil, http.StatusOK)
	call[any](t, api, http.MethodGet, privatePath, member.Token, nil, http.StatusNotFound)
	call[any](t, api, http.MethodGet, privatePath, otherTenant.Token, nil, http.StatusNotFound)
	call[any](t, api, http.MethodGet, sharedPath, otherTenant.Token, nil, http.StatusNotFound)
	call[model.KnowledgeBase](t, api, http.MethodGet, sharedPath, member.Token, nil, http.StatusOK)
	call[any](t, api, http.MethodPut, sharedPath, member.Token, map[string]string{"name": "改名"}, http.StatusForbidden)
	call[any](t, api, http.MethodDelete, sharedPath, otherTenant.Token, nil, http.StatusNotFound)
	call[any](t, api, http.MethodDelete, sharedPath, member.Token, nil, http.StatusForbidden)

	visible := call[[]model.KnowledgeBaseSummary](t, api, http.MethodGet, path, member.Token, nil, http.StatusOK)
	outside := call[[]model.KnowledgeBaseSummary](t, api, http.MethodGet, path, otherTenant.Token, nil, http.StatusOK)
	if len(visible) != 1 || visible[0].ID != shared.ID || outside == nil || len(outside) != 0 {
		t.Fatal("知识库列表返回了当前身份不可见的知识库")
	}

	content := "用于集成测试的文档"
	objectKey := "wave1-test/" + private.ID + "/document.txt"
	requireNoError(t, objects.Upload(ctx, objectKey, strings.NewReader(content), int64(len(content)), "text/plain"))
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		requireNoError(t, objects.Delete(cleanup, objectKey))
	})
	stream, err := objects.Download(ctx, objectKey)
	requireNoError(t, err)
	downloaded, err := io.ReadAll(stream)
	requireNoError(t, err)
	requireNoError(t, stream.Close())
	if string(downloaded) != content {
		t.Fatal("MinIO 下载内容与上传内容不一致")
	}

	hash := sha256.Sum256([]byte(content))
	documentID := uuid.NewString()
	_, err = pool.Exec(ctx, `
        INSERT INTO documents (id, tenant_id, kb_id, uploader_user_id, filename, file_ext, file_hash, storage_key)
        VALUES ($1, $2, $3, $4, 'document.txt', '.txt', $5, $6)`,
		documentID, private.TenantID, private.ID, admin.User.ID, hex.EncodeToString(hash[:]), objectKey)
	requireNoError(t, err)
	embedding := make([]float32, 384)
	embedding[0] = 1
	_, err = pool.Exec(ctx, `
        INSERT INTO document_chunks (id, tenant_id, kb_id, doc_id, chunk_type, chunk_index, content, visibility, owner_user_id, metadata, embedding)
        VALUES ($1, $2, $3, $4, 'child', 0, $5, 'private', $6, '{"visibility":"private"}', $7)`,
		uuid.NewString(), private.TenantID, private.ID, documentID, content, admin.User.ID, pgvector.NewVector(embedding))
	requireNoError(t, err)

	updated := call[model.KnowledgeBase](t, api, http.MethodPut, privatePath, admin.Token,
		map[string]string{"visibility": model.VisibilityTenant, "description": "允许当前工作空间查看"}, http.StatusOK)
	if updated.Visibility != model.VisibilityTenant || updated.Name != private.Name {
		t.Fatal("更新知识库未正确保留原有配置")
	}

	var visibility, metadataVisibility string
	var storedEmbedding pgvector.Vector
	requireNoError(t, pool.QueryRow(ctx, `
        SELECT visibility, metadata->>'visibility', embedding FROM document_chunks WHERE doc_id = $1`, documentID).
		Scan(&visibility, &metadataVisibility, &storedEmbedding))
	if visibility != updated.Visibility || metadataVisibility != updated.Visibility || !reflect.DeepEqual(embedding, storedEmbedding.Slice()) {
		t.Fatal("分片可见范围或向量未正确写入数据库")
	}

	visible = call[[]model.KnowledgeBaseSummary](t, api, http.MethodGet, path, member.Token, nil, http.StatusOK)
	if len(visible) != 2 {
		t.Fatal("同一工作空间成员未看到可见范围更新")
	}
	var found bool
	for _, kb := range visible {
		if kb.ID != private.ID {
			continue
		}
		found = true
		if kb.DocumentCount != 1 || kb.ChunkCount != 1 {
			t.Fatalf("文档数量为 %d，分片数量为 %d，均应为 1", kb.DocumentCount, kb.ChunkCount)
		}
	}
	if !found {
		t.Fatal("可见列表缺少更新后的知识库")
	}

	call[model.KnowledgeBase](t, api, http.MethodPut, privatePath, admin.Token,
		map[string]string{"visibility": model.VisibilityPrivate}, http.StatusOK)
	call[any](t, api, http.MethodGet, privatePath, member.Token, nil, http.StatusNotFound)
	requireNoError(t, pool.QueryRow(ctx, `
		SELECT visibility, metadata->>'visibility' FROM document_chunks WHERE doc_id = $1`, documentID).
		Scan(&visibility, &metadataVisibility))
	if visibility != model.VisibilityPrivate || metadataVisibility != model.VisibilityPrivate {
		t.Fatal("收回可见范围后，分片检索权限未同步")
	}

	call[any](t, api, http.MethodDelete, privatePath, admin.Token, nil, http.StatusOK)
	call[any](t, api, http.MethodGet, privatePath, admin.Token, nil, http.StatusNotFound)
	for _, query := range []string{
		"SELECT COUNT(*) FROM documents WHERE id = $1",
		"SELECT COUNT(*) FROM document_chunks WHERE doc_id = $1",
	} {
		var count int
		requireNoError(t, pool.QueryRow(ctx, query, documentID).Scan(&count))
		if count != 0 {
			t.Fatal("知识库删除后仍存在关联记录")
		}
	}
	if result, err := objects.Download(ctx, objectKey); minio.ToErrorResponse(err).Code != "NoSuchKey" {
		if result != nil {
			result.Close()
		}
		t.Fatalf("知识库删除后对象状态异常: %v", err)
	}
}

func call[T any](t *testing.T, api integrationAPI, method, path, token string, body any, status int) T {
	t.Helper()
	data, err := json.Marshal(body)
	requireNoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), method, api.url+path, bytes.NewReader(data))
	requireNoError(t, err)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := api.client.Do(request)
	requireNoError(t, err)
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	requireNoError(t, err)
	if response.StatusCode != status {
		t.Fatalf("%s %s 返回 %d，期望 %d，响应 %s", method, path, response.StatusCode, status, raw)
	}

	var envelope struct {
		Data  T      `json:"data"`
		Error string `json:"error"`
	}
	requireNoError(t, json.Unmarshal(raw, &envelope))
	if status >= 400 && envelope.Error == "" {
		t.Fatalf("%s %s 缺少错误信息", method, path)
	}
	return envelope.Data
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
