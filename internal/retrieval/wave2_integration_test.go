package retrieval_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/pgvector/pgvector-go"
	goredis "github.com/redis/go-redis/v9"
	"github.com/xuri/excelize/v2"

	"github.com/chenpeng/knopilot/internal/chunker"
	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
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
)

type testAPI struct {
	server *httptest.Server
	token  string
}

func TestWave2Integration(t *testing.T) {
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := config.Load()
	must(t, err)
	for _, key := range []string{"OPENAI_API_KEY", "EMBEDDING_API_KEY", "RERANK_API_KEY", "VLM_API_URL"} {
		t.Setenv(key, "")
	}
	pool := integrationPool(t, ctx, cfg.DatabaseURL)
	cache := &redis.Client{Client: goredis.NewClient(&goredis.Options{Addr: cfg.RedisAddr, DB: 15})}
	t.Cleanup(func() { must(t, cache.Close()) })
	must(t, cache.Ping(ctx).Err())
	objects, err := storage.Open(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	must(t, err)

	kbs := repository.NewKnowledgeBaseRepository(pool)
	docs := repository.NewDocumentRepository(pool)
	chunks := repository.NewChunkRepository(pool)
	parsers := parser.NewRegistry()
	providers := llm.NewProviderResolver(repository.NewTenantRepository(pool), cfg.EmbeddingDim)
	queue := worker.NewIngestQueue(cache)
	ingest := worker.NewIngestWorker(queue, docs, kbs, objects, parsers, providers)
	engine := retrieval.NewEngine(chunks, docs, kbs, providers)
	docService := service.NewDocumentService(docs, chunks, kbs, objects, queue, providers, engine)
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	gin.SetMode(gin.TestMode)
	server := httptest.NewServer(handler.NewRouter(pool, cache, jwt, service.NewAuthService(pool, jwt),
		service.NewKnowledgeBaseService(kbs, objects), docService))
	t.Cleanup(server.Close)
	owner := register(t, server, "owner", "wave2")
	member := register(t, server, "member", "wave2")
	other := register(t, server, "owner", "wave2-other")

	settings := model.DefaultKnowledgeBaseSettings()
	settings.Name = "原文知识库"
	settings.ParentChunkSize, settings.ChunkSize, settings.ChunkOverlap = 100, 50, 8
	kb := request[model.KnowledgeBase](t, owner, http.MethodPost, "/kbs", settings, 201)
	kbPath := "/kbs/" + kb.ID
	suite := fixtures(t)
	t.Run("formats_and_rune_offsets", func(t *testing.T) {
		for _, fixture := range suite {
			t.Run(fixture.name, func(t *testing.T) {
				parsed, err := parsers.Parse(ctx, fixture.name, fixture.data, nil)
				must(t, err)
				if parsed.PageCount != fixture.pages || !strings.Contains(parsed.Text(), fixture.marker) ||
					!slices.ContainsFunc(parsed.Sections, func(s parser.ParsedSection) bool { return s.HeadingPath == fixture.heading }) {
					t.Fatalf("解析结果不符合格式要求 %s %+v", fixture.name, parsed)
				}
				if fixture.name == "book.html" && strings.Contains(parsed.Text(), "导航排除") {
					t.Fatal("HTML 正文包含导航或脚本")
				}
				source := []rune(parsed.Text())
				split, err := (chunker.ParentChildChunker{}).Split(parsed, settings)
				must(t, err)
				if len(split.Parents) == 0 || len(split.Children) == 0 || split.Summary == "" {
					t.Fatalf("分片或摘要为空 %+v", split)
				}
				for _, section := range parsed.Sections {
					if string(source[section.StartOffset:section.EndOffset]) != section.Content {
						t.Fatalf("章节偏移错误 %+v", section)
					}
				}
				for _, child := range split.Children {
					parent := split.Parents[child.ParentTempID-1]
					if child.StartOffset < parent.StartOffset || child.EndOffset > parent.EndOffset ||
						string(source[child.StartOffset:child.EndOffset]) != child.Content || child.TokenCount == 0 ||
						child.EndOffset-child.StartOffset > settings.ChunkSize || child.HeadingPath != parent.HeadingPath {
						t.Fatalf("子分片范围或元数据错误 %+v", child)
					}
				}
			})
		}
	})

	listen, err := pool.Acquire(ctx)
	must(t, err)
	defer listen.Release()
	_, err = pool.Exec(ctx, `
  CREATE FUNCTION notify_wave2_document() RETURNS trigger LANGUAGE plpgsql AS $$
  BEGIN
   PERFORM pg_notify('wave2_ingest', NEW.id || ':' || NEW.status);
   RETURN NEW;
  END
  $$;
  CREATE TRIGGER wave2_status AFTER INSERT OR UPDATE OF status ON documents
  FOR EACH ROW EXECUTE FUNCTION notify_wave2_document()
 `)
	must(t, err)
	_, err = listen.Exec(ctx, "LISTEN wave2_ingest")
	must(t, err)

	var document model.Document
	var saved []model.DocumentChunk
	var uploadedID string
	t.Cleanup(func() {
		if uploadedID != "" {
			request[any](t, owner, http.MethodDelete, "/documents/"+uploadedID, nil, 200)
		}
	})
	source := "# 查询章节\n\n海底光缆维护 submarine ops。链路告警排查。\n\n## 路由切换\n\n海底光缆维护 submarine ops。路由切换演练。"
	if !t.Run("async_ingest_dedup_overwrite_and_retry", func(t *testing.T) {
		initial := upload(t, owner, kbPath, "manual.md", []byte(source), false, 202)
		document = initial.Document
		uploadedID = initial.ID
		if document.Status != "pending" || initial.Deduplicated || document.Version != 1 || len(document.FileHash) != 64 {
			t.Fatalf("上传结果错误 %+v", initial)
		}
		duplicate := upload(t, owner, kbPath, "duplicate.md", []byte(source), false, 200)
		if duplicate.ID != document.ID || !duplicate.Deduplicated || duplicate.StorageKey != document.StorageKey {
			t.Fatalf("重复上传结果错误 %+v", duplicate)
		}

		workCtx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); ingest.Run(workCtx, 4) }()
		t.Cleanup(func() { stop(); <-done })
		assertStates(t, ctx, listen.Conn(), document.ID, "pending", "parsing", "chunking", "embedding", "ready")
		detail := "/documents/" + document.ID
		document = request[model.Document](t, owner, http.MethodGet, detail, nil, 200)
		if document.ChildChunkCount != 2 || document.ParentChunkCount != 2 || document.Summary == "" {
			t.Fatalf("文档入库结果错误 %+v", document)
		}
		original := request[[]model.DocumentChunk](t, owner, http.MethodGet, detail+"/chunks", nil, 200)
		oldObject := document.StorageKey
		replacement := upload(t, owner, kbPath, "renamed.md", []byte(source), true, 202)
		if replacement.ID != document.ID || replacement.Version != 2 || replacement.StorageKey == oldObject ||
			replacement.ChildChunkCount != 0 || replacement.Deduplicated {
			t.Fatalf("文档覆盖结果错误 %+v", replacement)
		}
		assertStates(t, ctx, listen.Conn(), document.ID, "pending", "parsing", "chunking", "embedding", "ready")
		document = request[model.Document](t, owner, http.MethodGet, detail, nil, 200)
		saved = request[[]model.DocumentChunk](t, owner, http.MethodGet, detail+"/chunks", nil, 200)
		if len(saved) != len(original) || slices.ContainsFunc(saved, func(chunk model.DocumentChunk) bool {
			return slices.ContainsFunc(original, func(old model.DocumentChunk) bool { return old.ID == chunk.ID })
		}) {
			t.Fatal("覆盖重传后仍存在原版本分片")
		}
		_, err := objects.Download(ctx, oldObject)
		if minio.ToErrorResponse(err).Code != "NoSuchKey" {
			t.Fatalf("旧对象仍可读取或清理失败 %v", err)
		}

		// 暂停消费者，删除真实对象以验证 Worker 失败和 API 重试。
		stop()
		<-done
		lost := upload(t, owner, kbPath, "recovery.txt", []byte("故障后重新生成索引"), false, 202)
		defer request[any](t, owner, http.MethodDelete, "/documents/"+lost.ID, nil, 200)
		must(t, objects.Delete(ctx, lost.StorageKey))
		retryCtx, stopRetry := context.WithCancel(context.Background())
		retryDone := make(chan struct{})
		go func() { defer close(retryDone); ingest.Run(retryCtx, 4) }()
		t.Cleanup(func() { stopRetry(); <-retryDone })
		assertStates(t, ctx, listen.Conn(), lost.ID, "pending", "parsing", "failed")
		failed := request[model.Document](t, owner, http.MethodGet, "/documents/"+lost.ID, nil, 200)
		if failed.ErrorMessage == "" {
			t.Fatal("失败文档缺少错误说明")
		}
		data := "故障后重新生成索引"
		must(t, objects.Upload(ctx, lost.StorageKey, strings.NewReader(data), int64(len(data)), "text/plain"))
		pending := request[model.Document](t, owner, http.MethodPost, "/documents/"+lost.ID+"/retry", nil, 202)
		if pending.Status != "pending" || pending.ErrorMessage != "" {
			t.Fatalf("重试未清空失败信息 %+v", pending)
		}
		assertStates(t, ctx, listen.Conn(), lost.ID, "pending", "parsing", "chunking", "embedding", "ready")
		listed := request[[]model.Document](t, owner, http.MethodGet, kbPath+"/documents", nil, 200)
		if len(listed) != 2 {
			t.Fatalf("文档列表长度为 %d", len(listed))
		}
	}) {
		return
	}
	workCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); ingest.Run(workCtx, worker.DefaultConcurrency) }()
	t.Cleanup(func() { stop(); <-done })

	t.Run("hybrid_rrf_rerank_and_citations", func(t *testing.T) {
		result := request[retrieval.Result](t, owner, http.MethodPost, kbPath+"/search", retrieval.SearchRequest{
			Query: "海底光缆维护 submarine ops", Mode: retrieval.Hybrid, TopK: 10,
		}, 200)
		trace := result.Trace
		if len(trace.VectorHits) != 2 || len(trace.KeywordHits) != 2 || len(trace.RRFHits) != 2 || len(trace.RerankChanges) != 2 {
			t.Fatalf("检索追踪缺少召回或重排名次 %+v", trace)
		}
		for _, hit := range trace.RRFHits {
			var expected float64
			for _, score := range trace.VectorHits {
				if hit.ChunkID == score.ChunkID {
					expected += settings.VectorWeight / float64(60+score.Rank)
				}
			}
			for _, score := range trace.KeywordHits {
				if hit.ChunkID == score.ChunkID {
					expected += settings.KeywordWeight / float64(60+score.Rank)
				}
			}
			if math.Abs(expected-hit.Score) > 1e-12 {
				t.Fatalf("RRF 得分 %f，期望 %f", hit.Score, expected)
			}
		}
		if len(result.Contexts) != 1 || len(result.Citations) != 1 {
			t.Fatalf("相邻父分片应合并至一个引用 %+v", result)
		}
		citation := result.Citations[0]
		parsed, err := parsers.Parse(ctx, "manual.md", []byte(source), nil)
		must(t, err)
		if citation.Index != 1 || citation.StartOffset != 0 || citation.EndOffset != len([]rune(parsed.Text())) ||
			citation.DocName != "renamed.md" || citation.KBName != kb.Name || citation.HeadingPath != "查询章节" ||
			result.Contexts[0].Content != parsed.Text() {
			t.Fatalf("合并正文或来源错误 %+v", result.Contexts[0])
		}
	})

	t.Run("online_edit_and_incremental_indexes", func(t *testing.T) {
		child := saved[slices.IndexFunc(saved, func(c model.DocumentChunk) bool { return c.ChunkType == "child" })]
		var original pgvector.Vector
		must(t, pool.QueryRow(ctx, "SELECT embedding FROM document_chunks WHERE id=$1", child.ID).Scan(&original))
		content := "量子冷却载荷 cryogenic payload"
		editPath := "/chunks/" + child.ID
		request[any](t, member, http.MethodPut, editPath, map[string]string{"content": content}, 403)
		edited := request[model.DocumentChunk](t, owner, http.MethodPut, editPath, map[string]string{"content": content}, 200)
		if edited.StartOffset != child.StartOffset || edited.EndOffset != child.EndOffset || edited.Content != content {
			t.Fatalf("在线修正改动了原文范围 %+v", edited)
		}
		var vector pgvector.Vector
		var matches bool
		must(t, pool.QueryRow(ctx, `SELECT embedding, tsv @@ plainto_tsquery('simple','冷 却 冷却 cryogenic')
   FROM document_chunks WHERE id=$1`, child.ID).Scan(&vector, &matches))
		if !matches || len(vector.Slice()) != 384 || slices.Equal(original.Slice(), vector.Slice()) {
			t.Fatal("在线修正未更新向量和全文索引")
		}
		for _, mode := range []retrieval.Mode{retrieval.Hybrid, retrieval.Semantic, retrieval.Keyword} {
			result := request[retrieval.Result](t, member, http.MethodPost, kbPath+"/search", retrieval.SearchRequest{
				Query: "量子冷却载荷 cryogenic", Mode: mode, TopK: 1,
			}, 200)
			if len(result.Contexts) != 1 || !strings.Contains(result.Contexts[0].Content, content) {
				t.Fatalf("%s 未检索到新正文 %+v", mode, result)
			}
			if mode == retrieval.Keyword && len(result.Trace.VectorHits) != 0 ||
				mode == retrieval.Semantic && len(result.Trace.KeywordHits) != 0 {
				t.Fatalf("召回模式未限制召回类型 %+v", result.Trace)
			}
		}
	})

	t.Run("parent_edit_reindexes_children", func(t *testing.T) {
		parent := saved[slices.IndexFunc(saved, func(c model.DocumentChunk) bool { return c.ChunkType == "parent" && c.StartOffset > 0 })]
		content := "液氮制冷管道 fluorine manifold。\n从控制面板读取供气压力，并检查低温隔离阀的维护标签。"
		updated := request[model.DocumentChunk](t, owner, http.MethodPut, "/chunks/"+parent.ID,
			map[string]string{"content": content}, 200)
		if updated.Content != content || updated.StartOffset != parent.StartOffset || updated.EndOffset != parent.EndOffset {
			t.Fatalf("父分片修订或原文范围错误 %+v", updated)
		}
		result := request[retrieval.Result](t, member, http.MethodPost, kbPath+"/search", retrieval.SearchRequest{
			Query: "液氮制冷管道 fluorine manifold", Mode: retrieval.Hybrid, TopK: 1,
		}, 200)
		if len(result.Trace.KeywordHits) == 0 || len(result.Trace.VectorHits) == 0 ||
			len(result.Contexts) != 1 || result.Contexts[0].Content != content || result.Citations[0].ChunkID != parent.ID {
			t.Fatalf("父分片修订后未召回新正文 %+v", result)
		}
		listPath := "/documents/" + document.ID
		children := request[[]model.DocumentChunk](t, owner, http.MethodGet, listPath+"/chunks?chunk_type=child", nil, 200)
		detail := request[model.Document](t, owner, http.MethodGet, listPath, nil, 200)
		if detail.ChildChunkCount != len(children) || detail.ChildChunkCount <= document.ChildChunkCount {
			t.Fatalf("父分片修订后的子分片数量错误 %+v", detail)
		}
		newChild := result.Trace.KeywordHits[0].ChunkID
		childEdit := "联锁巡检 interlock"
		request[model.DocumentChunk](t, owner, http.MethodPut, "/chunks/"+newChild, map[string]string{"content": childEdit}, 200)
		result = request[retrieval.Result](t, member, http.MethodPost, kbPath+"/search", retrieval.SearchRequest{
			Query: childEdit, Mode: retrieval.Keyword, TopK: 1,
		}, 200)
		if len(result.Contexts) != 1 || !strings.Contains(result.Contexts[0].Content, childEdit) {
			t.Fatalf("重建后的子分片修订未进入检索正文 %+v", result)
		}
	})

	t.Run("tenant_and_private_scopes", func(t *testing.T) {
		settings.Name, settings.Visibility = "私有资料", model.VisibilityPrivate
		private := request[model.KnowledgeBase](t, owner, http.MethodPost, "/kbs", settings, 201)
		privatePath := "/kbs/" + private.ID
		hidden := upload(t, owner, privatePath, "secret.txt", []byte("量子冷却载荷 cryogenic private quantum"), false, 202)
		t.Cleanup(func() { request[any](t, owner, http.MethodDelete, "/documents/"+hidden.ID, nil, 200) })
		assertStates(t, ctx, listen.Conn(), hidden.ID, "pending", "parsing", "chunking", "embedding", "ready")
		query := retrieval.SearchRequest{Query: "量子冷却载荷 cryogenic", Mode: retrieval.Hybrid}
		request[retrieval.Result](t, member, http.MethodPost, privatePath+"/search", query, 404)
		request[retrieval.Result](t, other, http.MethodPost, kbPath+"/search", query, 404)
		request[any](t, member, http.MethodGet, "/documents/"+hidden.ID+"/chunks", nil, 404)
		result, err := engine.Search(ctx, kb.TenantID, member.tokenUser(t, jwt), []string{kb.ID, private.ID}, query)
		must(t, err)
		if len(result.Citations) == 0 || slices.ContainsFunc(result.Citations, func(c model.Citation) bool { return c.KBID == private.ID }) {
			t.Fatalf("批量检索可见范围错误 %+v", result.Citations)
		}
		// 直接查询两路召回 SQL，验证即使传入私有库和跨租户库 ID 也不会返回数据。
		hits, err := chunks.KeywordSearch(ctx, kb.TenantID, []string{private.ID}, member.tokenUser(t, jwt), "cryogenic", 10)
		must(t, err)
		if len(hits) != 0 {
			t.Fatal("私有全文召回返回了数据")
		}
		vectors, err := (llm.LocalHashEmbedder{}).Embed(ctx, []string{query.Query})
		must(t, err)
		for _, scope := range []struct{ tenant, user string }{{kb.TenantID, member.tokenUser(t, jwt)}, {"wave2-other", other.tokenUser(t, jwt)}} {
			hits, err := chunks.VectorSearch(ctx, scope.tenant, []string{private.ID}, scope.user, pgvector.NewVector(vectors[0]), 10)
			must(t, err)
			if len(hits) != 0 {
				t.Fatal("向量召回返回了无权访问的数据")
			}
		}
	})
}

func (a testAPI) tokenUser(t *testing.T, jwt *auth.JWT) string {
	t.Helper()
	user, err := jwt.Parse(a.token)
	must(t, err)
	return user.UserID
}

func assertStates(t *testing.T, ctx context.Context, conn *pgx.Conn, docID string, states ...string) {
	t.Helper()
	timeout, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, state := range states {
		for {
			notification, err := conn.WaitForNotification(timeout)
			if err != nil {
				t.Fatalf("文档 %s 等待状态 %s: %v", docID, state, err)
			}
			id, received, _ := strings.Cut(notification.Payload, ":")
			if id != docID {
				continue
			}
			if received != state {
				t.Fatalf("文档 %s 状态 %s，期望 %s", docID, received, state)
			}
			break
		}
	}
}

func integrationPool(t *testing.T, ctx context.Context, rawURL string) *pgxpool.Pool {
	t.Helper()
	admin, err := pgx.Connect(ctx, rawURL)
	must(t, err)
	t.Cleanup(func() { must(t, admin.Close(context.Background())) })
	parsed, err := url.Parse(rawURL)
	must(t, err)
	name := "knopilot_wave2_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{name}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+identifier)
	must(t, err)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := admin.Exec(cleanup, "DROP DATABASE "+identifier)
		must(t, err)
	})
	parsed.Path, parsed.RawPath = "/"+name, ""
	pool, err := db.Open(ctx, parsed.String())
	must(t, err)
	t.Cleanup(pool.Close)
	return pool
}

func register(t *testing.T, server *httptest.Server, username, tenant string) testAPI {
	t.Helper()
	api := testAPI{server: server}
	auth := request[service.AuthResult](t, api, http.MethodPost, "/auth/register",
		service.RegisterInput{Username: username, Password: "pw", TenantID: tenant, TenantName: tenant}, 201)
	api.token = auth.Token
	return api
}

func request[T any](t *testing.T, api testAPI, method, path string, input any, status int) T {
	t.Helper()
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		must(t, err)
		body = bytes.NewReader(data)
	}
	return send[T](t, api, method, path, "application/json", body, status)
}

func upload(t *testing.T, api testAPI, path, filename string, data []byte, overwrite bool, status int) service.UploadResult {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", filename)
	must(t, err)
	_, err = file.Write(data)
	must(t, err)
	must(t, form.WriteField("overwrite", strconv.FormatBool(overwrite)))
	must(t, form.Close())
	return send[service.UploadResult](t, api, http.MethodPost, path+"/documents/upload", form.FormDataContentType(), &body, status)
}

func send[T any](t *testing.T, api testAPI, method, path, contentType string, body io.Reader, status int) T {
	t.Helper()
	req, err := http.NewRequest(method, api.server.URL+"/api/v1"+path, body)
	must(t, err)
	req.Header.Set("Content-Type", contentType)
	if api.token != "" {
		req.Header.Set("Authorization", "Bearer "+api.token)
	}
	resp, err := api.server.Client().Do(req)
	must(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != status {
		t.Fatalf("%s %s 返回 %d，期望 %d，响应 %s", method, path, resp.StatusCode, status, raw)
	}
	var envelope struct {
		Data T `json:"data"`
	}
	must(t, json.Unmarshal(raw, &envelope))
	return envelope.Data
}

type formatFixture struct {
	name, heading, marker string
	pages                 int
	data                  []byte
}

func fixtures(t *testing.T) []formatFixture {
	t.Helper()
	book := excelize.NewFile()
	defer book.Close()
	_, err := book.NewSheet("采购")
	must(t, err)
	for _, sheet := range book.GetSheetList() {
		must(t, book.SetSheetRow(sheet, "A1", &[]string{"品名", "库存"}))
		must(t, book.SetSheetRow(sheet, "A2", &[]string{"温控阀", "5"}))
	}
	xlsx, err := book.WriteToBuffer()
	must(t, err)

	var docx bytes.Buffer
	archive := zip.NewWriter(&docx)
	for name, content := range map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>设备</w:t></w:r></w:p><w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>巡检</w:t></w:r></w:p><w:p><w:r><w:t>检查联锁</w:t></w:r></w:p></w:body></w:document>`,
	} {
		entry, err := archive.Create(name)
		must(t, err)
		_, err = io.Copy(entry, strings.NewReader(content))
		must(t, err)
	}
	must(t, archive.Close())
	return []formatFixture{
		{"book.md", "设备 > 巡检", "检查联锁", 1, []byte("# 设备\n\n## 巡检\n\n检查**联锁**")},
		{"book.html", "设备 > 巡检", "检查联锁", 1, []byte("<title>设备</title><nav>导航排除</nav><h1>设备</h1><h2>巡检</h2><p>检查联锁</p><script>导航排除</script>")},
		{"book.txt", "第一章 设备 > Section 2 巡检", "检查联锁", 2, []byte("第一章 设备\n\n设备清单\fSection 2 巡检\n\n检查联锁")},
		{"book.csv", "", "品名: 温控阀", 1, []byte("品名,库存\n温控阀,5")},
		{"book.xlsx", "采购", "品名: 温控阀", 2, xlsx.Bytes()},
		{"book.docx", "设备 > 巡检", "检查联锁", 1, docx.Bytes()},
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(fmt.Errorf("集成测试失败: %w", err))
	}
}
