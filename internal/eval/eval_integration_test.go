package eval_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"
)

func TestEvalDatasetAndRun(t *testing.T) {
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
	database := "knopilot_eval_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	cache := &redis.Client{Client: goredis.NewClient(&goredis.Options{Addr: cfg.RedisAddr, DB: 13})}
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
	ingest := worker.NewIngestWorker(queue, docs, knowledge, objects, parser.NewRegistry(), providers)
	documents := service.NewDocumentService(docs, chunks, knowledge, objects, queue, providers, engine)
	work, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); ingest.Run(work, 1) }()
	t.Cleanup(func() { stop(); <-done })
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	owner, err := accounts.Register(ctx, service.RegisterInput{Username: "owner", Password: "a", TenantID: "eval", TenantName: "Eval"})
	must(t, err)
	member, err := accounts.Register(ctx, service.RegisterInput{Username: "member", Password: "a", TenantID: "eval"})
	must(t, err)
	settings := model.DefaultKnowledgeBaseSettings()
	settings.Name, settings.Visibility, settings.ScoreThreshold = "校准知识库", model.VisibilityPrivate, 0
	kbService := service.NewKnowledgeBaseService(knowledge, objects)
	kb, err := kbService.Create(ctx, owner.User.TenantID, owner.User.ID, settings)
	must(t, err)

	const query = "calcium isotope calibration"
	first := ingestEvalDocument(t, ctx, documents, docs, objects, kb, "protocol.txt", query)
	second := ingestEvalDocument(t, ctx, documents, docs, objects, kb, "reference.txt", "The lab uses calcium isotope calibration to validate all measurement instruments.")
	ingestEvalDocument(t, ctx, documents, docs, objects, kb, "unrelated.txt", "Maintenance instructions for offline satellites.")
	secondChunks, err := chunks.List(ctx, kb.TenantID, second.ID, "child")
	must(t, err)
	if len(secondChunks) != 1 {
		t.Fatalf("期望参考文档有一个子分片，实际为 %d", len(secondChunks))
	}
	secondChunkID := secondChunks[0].ID
	missing := uuid.NewString()
	cases := []model.EvalCase{
		{ID: "chunk-priority", Query: query, ExpectedAnswer: "同位素测量仪器的校准方法",
			ExpectedDocIDs: []string{first.ID}, ExpectedChunkIDs: []string{secondChunkID, missing, secondChunkID}},
		{ID: "document-recall", Query: query, ExpectedDocIDs: []string{first.ID, second.ID, missing}},
		{Query: query, ExpectedDocIDs: []string{missing}},
	}
	repo := repository.NewEvalRepository(pool)
	svc := eval.NewService(repo, knowledge, engine)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler.RegisterEvalRoutes(router.Group("/api/v1", middleware.Authenticate(jwt)), svc)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	const basePath = "/api/v1/eval"
	base := server.URL + basePath
	input := map[string]any{"kb_id": kb.ID, "name": "校准检索", "description": "评测检索排名", "cases": cases}
	evalRequest[any](t, ctx, server.Client(), http.MethodPost, base+"/datasets", member.Token, input, http.StatusNotFound)
	dataset := evalRequest[model.EvalDataset](t, ctx, server.Client(), http.MethodPost, base+"/datasets", owner.Token, input, http.StatusCreated)
	if len(dataset.Cases) != 3 || dataset.Cases[0].ExpectedAnswer != cases[0].ExpectedAnswer || dataset.Cases[2].ID == "" {
		t.Fatalf("评测集导入错误 %+v", dataset)
	}
	persistedDataset, err := svc.GetDataset(ctx, kb.TenantID, owner.User.ID, dataset.ID)
	must(t, err)
	if !reflect.DeepEqual(persistedDataset.Cases, dataset.Cases) {
		t.Fatal("持久化用例与导入结果不同")
	}
	listed := evalRequest[[]model.EvalDataset](t, ctx, server.Client(), http.MethodGet, base+"/datasets", owner.Token, nil, http.StatusOK)
	if len(listed) != 1 || listed[0].ID != dataset.ID {
		t.Fatalf("评测集列表错误 %+v", listed)
	}
	hidden := evalRequest[[]model.EvalDataset](t, ctx, server.Client(), http.MethodGet, base+"/datasets", member.Token, nil, http.StatusOK)
	if hidden == nil || len(hidden) != 0 {
		t.Fatalf("评测集列表未隔离私有知识库 %+v", hidden)
	}
	datasetURL := base + "/datasets/" + dataset.ID
	evalRequest[any](t, ctx, server.Client(), http.MethodPost, datasetURL+"/run", member.Token, nil, http.StatusNotFound)
	evalRequest[any](t, ctx, server.Client(), http.MethodDelete, datasetURL, member.Token, nil, http.StatusNotFound)
	evalRequest[any](t, ctx, server.Client(), http.MethodPost, datasetURL+"/run", owner.Token, map[string]int{"top_k": 0}, http.StatusBadRequest)
	run := evalRequest[model.EvalRun](t, ctx, server.Client(), http.MethodPost, datasetURL+"/run", owner.Token, map[string]int{"top_k": 2}, http.StatusOK)
	if run.Status != "completed" || run.TopK != 2 || run.DatasetID != dataset.ID || run.CompletedAt == nil {
		t.Fatalf("评测运行记录错误 %+v", run)
	}
	var results []caseReport
	must(t, json.Unmarshal(run.CaseResults, &results))
	if len(results) != len(cases) {
		t.Fatalf("用例结果数量错误 %d", len(results))
	}
	for i, result := range results {
		if result.CaseID != dataset.Cases[i].ID || result.Query != query {
			t.Fatalf("用例标识或查询错误 %+v", result)
		}
		for _, strategy := range []strategyReport{result.VectorOnly, result.HybridRerank} {
			if len(strategy.Hits) != 2 || strategy.Hits[0].DocID != first.ID || strategy.Hits[1].ChunkID != secondChunkID ||
				strategy.Hits[0].Rank != 1 || strategy.Hits[1].Rank != 2 || strategy.AvgLatencyMS <= 0 {
				t.Fatalf("用例检索截断、顺序、分片 ID 或耗时错误 %+v", strategy)
			}
			if strategy.Hits[0].Relevant != (i == 1) || strategy.Hits[1].Relevant != (i != 2) {
				t.Fatalf("用例相关性标注错误 %+v", strategy.Hits)
			}
		}
		if result.VectorOnly.Hits[1].Score == result.HybridRerank.Hits[1].Score {
			t.Fatal("两种策略没有返回各自的检索得分")
		}
	}
	// 用例的相关结果依次位于第二名、前两名和零个名次。
	dcgRankTwo := 1 / math.Log2(3)
	ndcgSecond := dcgRankTwo / (1 + dcgRankTwo)
	for _, runs := range []struct {
		first, second, third strategyReport
		summary              model.EvalMetrics
	}{
		{results[0].VectorOnly, results[1].VectorOnly, results[2].VectorOnly, run.VectorMetrics},
		{results[0].HybridRerank, results[1].HybridRerank, results[2].HybridRerank, run.HybridMetrics},
	} {
		assertMetrics(t, runs.first.EvalMetrics, 0.5, 0.5, ndcgSecond, runs.first.AvgLatencyMS)
		assertMetrics(t, runs.second.EvalMetrics, 2.0/3, 1, 1, runs.second.AvgLatencyMS)
		assertMetrics(t, runs.third.EvalMetrics, 0, 0, 0, runs.third.AvgLatencyMS)
		latency := (runs.first.AvgLatencyMS + runs.second.AvgLatencyMS + runs.third.AvgLatencyMS) / 3
		assertMetrics(t, runs.summary, 7.0/18, 0.5, (1+ndcgSecond)/3, latency)
	}
	if sum := 3 * (run.VectorMetrics.AvgLatencyMS + run.HybridMetrics.AvgLatencyMS); sum > float64(run.CompletedAt.Sub(run.CreatedAt))/float64(time.Millisecond)+0.01 {
		t.Fatal("检索耗时之和超出评测的总耗时")
	}
	persistedRun, err := repo.GetRun(ctx, kb.TenantID, run.ID)
	must(t, err)
	detail := base + "/runs/" + run.ID
	loaded := evalRequest[model.EvalRun](t, ctx, server.Client(), http.MethodGet, detail, owner.Token, nil, http.StatusOK)
	var persistedCases []caseReport
	must(t, json.Unmarshal(persistedRun.CaseResults, &persistedCases))
	if !reflect.DeepEqual(run, loaded) || !reflect.DeepEqual(persistedCases, results) ||
		persistedRun.ID != run.ID || persistedRun.VectorMetrics != run.VectorMetrics || persistedRun.HybridMetrics != run.HybridMetrics ||
		!persistedRun.CreatedAt.Equal(run.CreatedAt) || persistedRun.CompletedAt == nil || !persistedRun.CompletedAt.Equal(*run.CompletedAt) {
		t.Fatal("评测查询结果与已持久化记录不同")
	}
	evalRequest[any](t, ctx, server.Client(), http.MethodGet, detail, member.Token, nil, http.StatusNotFound)
	defaultRun := evalRequest[model.EvalRun](t, ctx, server.Client(), http.MethodPost, datasetURL+"/run", owner.Token, nil, http.StatusOK)
	if defaultRun.TopK != 5 || defaultRun.Status != "completed" {
		t.Fatalf("空请求体未使用默认参数 %+v", defaultRun)
	}
	runs := evalRequest[[]model.EvalRun](t, ctx, server.Client(), http.MethodGet, base+"/runs", owner.Token, nil, http.StatusOK)
	if len(runs) != 2 || runs[0].ID != defaultRun.ID || runs[1].ID != run.ID {
		t.Fatalf("评测运行列表错误 %+v", runs)
	}
	privateRuns := evalRequest[[]model.EvalRun](t, ctx, server.Client(), http.MethodGet, base+"/runs", member.Token, nil, http.StatusOK)
	if privateRuns == nil || len(privateRuns) != 0 {
		t.Fatalf("评测运行列表未隔离私有知识库 %+v", privateRuns)
	}
	evalRequest[any](t, ctx, server.Client(), http.MethodDelete, datasetURL, owner.Token, nil, http.StatusNoContent)
	evalRequest[any](t, ctx, server.Client(), http.MethodPost, datasetURL+"/run", owner.Token, nil, http.StatusNotFound)
	evalRequest[model.EvalRun](t, ctx, server.Client(), http.MethodGet, detail, owner.Token, nil, http.StatusOK)
}

type caseReport struct {
	CaseID       string         `json:"case_id"`
	Query        string         `json:"query"`
	VectorOnly   strategyReport `json:"vector_only"`
	HybridRerank strategyReport `json:"hybrid_rerank"`
}

type strategyReport struct {
	model.EvalMetrics
	Hits []struct {
		retrieval.RankedHit
		Relevant bool `json:"relevant"`
	} `json:"hits"`
}

func assertMetrics(t *testing.T, got model.EvalMetrics, recall, mrr, ndcg, latency float64) {
	t.Helper()
	const tolerance = 1e-12
	if math.Abs(got.RecallAtK-recall) > tolerance || math.Abs(got.MRR-mrr) > tolerance ||
		math.Abs(got.NDCG-ndcg) > tolerance || math.Abs(got.AvgLatencyMS-latency) > tolerance {
		t.Fatalf("评测指标错误 %+v，期望 recall=%g mrr=%g ndcg=%g latency=%g", got, recall, mrr, ndcg, latency)
	}
}

func evalRequest[T any](t *testing.T, ctx context.Context, client *http.Client, method, url, token string, input any, status int) T {
	t.Helper()
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		must(t, err)
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	must(t, err)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	must(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	must(t, err)
	if response.StatusCode != status {
		t.Fatalf("%s %s 返回 %d，期望 %d：%s", method, url, response.StatusCode, status, data)
	}
	var result struct {
		Data T `json:"data"`
	}
	if status != http.StatusNoContent && status < 400 {
		must(t, json.Unmarshal(data, &result))
	}
	return result.Data
}

func ingestEvalDocument(t *testing.T, ctx context.Context, svc *service.DocumentService, docs *repository.DocumentRepository,
	objects *storage.Client, kb model.KnowledgeBase, name, content string) model.Document {
	t.Helper()
	result, err := svc.Upload(ctx, kb.TenantID, kb.OwnerUserID, kb.ID,
		service.UploadDocument{Filename: name, MIMEType: "text/plain", Content: []byte(content)})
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
