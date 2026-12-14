package eval_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/eval"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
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
	"github.com/chenpeng/knopilot/testdata"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"
)

func TestEnterpriseBenchmark(t *testing.T) {
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, err := config.Load()
	must(t, err)
	admin, err := pgx.Connect(ctx, cfg.DatabaseURL)
	must(t, err)
	t.Cleanup(func() { must(t, admin.Close(context.Background())) })
	name := "knopilot_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{name}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+identifier)
	must(t, err)
	t.Cleanup(func() { _, err := admin.Exec(context.Background(), "DROP DATABASE "+identifier); must(t, err) })
	u, err := url.Parse(cfg.DatabaseURL)
	must(t, err)
	u.Path, u.RawPath = "/"+name, ""
	pool, err := db.Open(ctx, u.String())
	must(t, err)
	t.Cleanup(pool.Close)
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	owner, err := accounts.Register(ctx, service.RegisterInput{Username: "owner", Password: "a", TenantID: "owner", TenantName: "工作组"})
	must(t, err)

	for _, key := range []string{"OPENAI_API_KEY", "EMBEDDING_API_KEY", "RERANK_API_KEY", "VLM_API_URL"} {
		t.Setenv(key, "")
	}
	cache := &redis.Client{Client: goredis.NewClient(&goredis.Options{Addr: cfg.RedisAddr, DB: 11})}
	must(t, cache.Ping(ctx).Err())
	t.Cleanup(func() { must(t, cache.Close()) })
	objects, err := storage.Open(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	must(t, err)
	knowledge := repository.NewKnowledgeBaseRepository(pool)
	docs := repository.NewDocumentRepository(pool)
	chunks := repository.NewChunkRepository(pool)
	providers := llm.NewProviderResolver(repository.NewTenantRepository(pool), cfg.EmbeddingDim)
	engine := retrieval.NewEngine(chunks, docs, knowledge, providers)
	queue := worker.NewIngestQueue(cache)
	parsers := parser.NewRegistry()
	ingest := worker.NewIngestWorker(queue, docs, knowledge, objects, parsers, providers)
	done := make(chan struct{})
	go func() { defer close(done); ingest.Run(ctx, 2) }()
	defer func() { cancel(); <-done }()
	documents := service.NewDocumentService(docs, chunks, knowledge, objects, queue, providers, engine)
	svc := eval.NewService(repository.NewEvalRepository(pool), knowledge, engine)
	seed := eval.NewBenchmarkService(service.NewKnowledgeBaseService(knowledge, objects), documents, svc, docs)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := router.Group("/api/v1", middleware.Authenticate(jwt))
	handler.RegisterEvalRoutes(api, svc)
	handler.RegisterBenchmarkRoute(api, seed)
	server := httptest.NewServer(router)
	defer server.Close()
	url := server.URL + "/api/v1/eval/datasets/"
	result := evalRequest[eval.BenchmarkResult](t, ctx, server.Client(), http.MethodPost, url+"seed-benchmark", owner.Token, nil, http.StatusCreated)
	ids := map[string]string{}
	for _, d := range result.Documents {
		t.Cleanup(func() { must(t, objects.Delete(context.Background(), d.StorageKey)) })
		if d.Status != "ready" || d.KBID != result.KB.ID || d.ID == "" || d.ChildChunkCount == 0 {
			t.Fatalf("文档入库异常：%+v", d)
		}
		ids[d.Filename] = d.ID
	}
	if len(ids) != 4 || len(result.Dataset.Cases) != 12 || result.Dataset.KBID != result.KB.ID {
		t.Fatalf("基准集内容异常：%+v", result)
	}
	data, err := testdata.FS.ReadFile("eval/enterprise_benchmark.json")
	must(t, err)
	var source struct {
		Cases []struct {
			ID    string   `json:"id"`
			Names []string `json:"expected_doc_names"`
		} `json:"cases"`
	}
	must(t, json.Unmarshal(data, &source))
	for i, c := range result.Dataset.Cases {
		ref := source.Cases[i]
		if c.ID != ref.ID || len(c.ExpectedDocIDs) != len(ref.Names) || len(ref.Names) == 0 {
			t.Fatalf("用例异常：%+v", c)
		}
		for j, name := range ref.Names {
			if ids[name] == "" || c.ExpectedDocIDs[j] != ids[name] {
				t.Fatalf("%s 文档映射错误：%s", c.ID, name)
			}
		}
	}
	run := evalRequest[model.EvalRun](t, ctx, server.Client(), http.MethodPost, url+result.Dataset.ID+"/run", owner.Token, map[string]int{"top_k": 5}, http.StatusOK)
	var reports []caseReport
	must(t, json.Unmarshal(run.CaseResults, &reports))
	if run.Status != "completed" || run.TopK != 5 || len(reports) != 12 {
		t.Fatalf("评测运行异常：%+v", run)
	}
	for name, m := range map[string]model.EvalMetrics{"vector_only": run.VectorMetrics, "hybrid_rerank": run.HybridMetrics} {
		t.Logf("%s Recall@5=%.4f MRR=%.4f NDCG=%.4f", name, m.RecallAtK, m.MRR, m.NDCG)
		for _, v := range []float64{m.RecallAtK, m.MRR, m.NDCG} {
			if math.IsNaN(v) || v <= 0 || v > 1 {
				t.Errorf("%s 指标超出范围：%+v", name, m)
			}
		}
		if m.RecallAtK <= 0.5 {
			t.Errorf("%s 召回率未达标", name)
		}
	}
	reused := evalRequest[eval.BenchmarkResult](t, ctx, server.Client(), http.MethodPost, url+"seed-benchmark", owner.Token, map[string]string{"kb_id": result.KB.ID}, http.StatusCreated)
	if reused.KB.ID != result.KB.ID || len(reused.Documents) != 4 {
		t.Fatal("指定知识库导入失败")
	}
	for _, doc := range reused.Documents {
		if ids[doc.Filename] != doc.ID {
			t.Fatal("重复导入未复用文档")
		}
	}
	for _, name := range []string{"sample.md", "sample.html", "sample.txt", "sales_metrics.csv"} {
		data, err := testdata.FS.ReadFile("formats/" + name)
		must(t, err)
		parsed, err := parsers.Parse(ctx, name, data, nil)
		must(t, err)
		if strings.TrimSpace(parsed.Text()) == "" {
			t.Errorf("%s 解析内容为空", name)
		}
	}
}
