package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type Service struct {
	repo      *repository.EvalRepository
	knowledge *repository.KnowledgeBaseRepository
	retrieval *retrieval.Engine
}

func NewService(repo *repository.EvalRepository, knowledge *repository.KnowledgeBaseRepository, engine *retrieval.Engine) *Service {
	return &Service{repo: repo, knowledge: knowledge, retrieval: engine}
}

func (s *Service) CreateDataset(ctx context.Context, tenantID, userID string, dataset model.EvalDataset) (model.EvalDataset, error) {
	if _, err := s.knowledge.GetVisible(ctx, tenantID, userID, dataset.KBID); err != nil {
		return model.EvalDataset{}, evalNotFound(err)
	}
	dataset.ID, dataset.TenantID, dataset.CreatedBy = uuid.NewString(), tenantID, userID
	for i := range dataset.Cases {
		if dataset.Cases[i].ID == "" {
			dataset.Cases[i].ID = uuid.NewString()
		}
	}
	return s.repo.CreateDataset(ctx, dataset)
}

func (s *Service) ListDatasets(ctx context.Context, tenantID, userID string) ([]model.EvalDataset, error) {
	// 使用当前可见的知识库 ID 查询评测集。
	ids, err := s.visibleKBIDs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListDatasets(ctx, tenantID, ids)
}

func (s *Service) GetDataset(ctx context.Context, tenantID, userID, datasetID string) (model.EvalDataset, error) {
	// 读取评测集时检查目标知识库当前的可见范围。
	dataset, _, err := s.loadDataset(ctx, tenantID, userID, datasetID)
	return dataset, err
}

func (s *Service) DeleteDataset(ctx context.Context, tenantID, userID, datasetID string) error {
	// 删除前检查目标知识库当前的可见范围。
	if _, err := s.GetDataset(ctx, tenantID, userID, datasetID); err != nil {
		return err
	}
	return evalNotFound(s.repo.DeleteDataset(ctx, tenantID, datasetID))
}

func (s *Service) ListRuns(ctx context.Context, tenantID, userID string) ([]model.EvalRun, error) {
	// 使用当前可见的知识库 ID 查询评测记录。
	ids, err := s.visibleKBIDs(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListRuns(ctx, tenantID, ids)
}

func (s *Service) GetRun(ctx context.Context, tenantID, userID, runID string) (model.EvalRun, error) {
	run, err := s.repo.GetRun(ctx, tenantID, runID)
	if err != nil {
		return model.EvalRun{}, evalNotFound(err)
	}
	if _, err := s.knowledge.GetVisible(ctx, tenantID, userID, run.KBID); err != nil {
		return model.EvalRun{}, evalNotFound(err)
	}
	return run, nil
}

type caseResult struct {
	CaseID       string         `json:"case_id"`
	Query        string         `json:"query"`
	VectorOnly   strategyResult `json:"vector_only"`
	HybridRerank strategyResult `json:"hybrid_rerank"`
}

type strategyResult struct {
	model.EvalMetrics
	Hits []evaluatedHit `json:"hits"`
}

type evaluatedHit struct {
	retrieval.RankedHit
	Relevant bool `json:"relevant"`
}

func (s *Service) RunDataset(ctx context.Context, tenantID, userID, datasetID string, topK int) (model.EvalRun, error) {
	// 获取目标知识库及其检索分数阈值。
	dataset, kb, err := s.loadDataset(ctx, tenantID, userID, datasetID)
	if err != nil {
		return model.EvalRun{}, err
	}
	started := time.Now()
	cases := make([]caseResult, 0, len(dataset.Cases))
	for _, item := range dataset.Cases {
		// 对同一问题分别运行纯向量检索和混合检索重排。
		vector, err := s.evaluate(ctx, kb, userID, item, topK, retrieval.Semantic, false)
		if err != nil {
			return model.EvalRun{}, fmt.Errorf("评测用例 %s 的纯向量检索失败: %w", item.ID, evalNotFound(err))
		}
		hybrid, err := s.evaluate(ctx, kb, userID, item, topK, retrieval.Hybrid, true)
		if err != nil {
			return model.EvalRun{}, fmt.Errorf("评测用例 %s 的混合检索失败: %w", item.ID, evalNotFound(err))
		}
		cases = append(cases, caseResult{CaseID: item.ID, Query: item.Query, VectorOnly: vector, HybridRerank: hybrid})
	}
	caseJSON, err := json.Marshal(cases)
	if err != nil {
		return model.EvalRun{}, err
	}
	// 对两种策略分别计算用例指标的算术平均值。
	vector, hybrid := averageMetrics(cases)
	completed := time.Now()
	return s.repo.CreateRun(ctx, model.EvalRun{
		ID: uuid.NewString(), TenantID: tenantID, DatasetID: dataset.ID, KBID: dataset.KBID, TopK: topK,
		Status: "completed", VectorMetrics: vector, HybridMetrics: hybrid, CaseResults: caseJSON,
		CreatedBy: userID, CreatedAt: started, CompletedAt: &completed,
	})
}

func (s *Service) loadDataset(ctx context.Context, tenantID, userID, id string) (model.EvalDataset, model.KnowledgeBase, error) {
	dataset, err := s.repo.GetDataset(ctx, tenantID, id)
	if err != nil {
		return model.EvalDataset{}, model.KnowledgeBase{}, evalNotFound(err)
	}
	kb, err := s.knowledge.GetVisible(ctx, tenantID, userID, dataset.KBID)
	if err != nil {
		return model.EvalDataset{}, model.KnowledgeBase{}, evalNotFound(err)
	}
	return dataset, kb, nil
}

func (s *Service) visibleKBIDs(ctx context.Context, tenantID, userID string) ([]string, error) {
	kbs, err := s.knowledge.ListVisible(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(kbs))
	for _, kb := range kbs {
		ids = append(ids, kb.ID)
	}
	return ids, nil
}

func (s *Service) evaluate(ctx context.Context, kb model.KnowledgeBase, userID string, item model.EvalCase,
	topK int, mode retrieval.Mode, rerank bool) (strategyResult, error) {
	started := time.Now()
	result, err := s.retrieval.Search(ctx, kb.TenantID, userID, []string{kb.ID},
		retrieval.SearchRequest{Query: item.Query, Mode: mode, Rerank: &rerank, TopK: topK})
	elapsed := time.Since(started)
	if err != nil {
		return strategyResult{}, err
	}
	// 使用父分片合并前的子分片排名，保留评测用例期望的分片 ID。
	hits := result.Trace.VectorHits
	if rerank {
		byID := make(map[string]retrieval.RankedHit, len(result.Trace.RRFHits))
		for _, hit := range result.Trace.RRFHits {
			byID[hit.ChunkID] = hit
		}
		hits = make([]retrieval.RankedHit, 0, len(result.Trace.RerankChanges))
		for _, change := range result.Trace.RerankChanges {
			hit := byID[change.ChunkID]
			hit.Score = change.Score
			hits = append(hits, hit)
		}
	}
	// 按知识库阈值筛选结果，再以用例的期望集合计算指标。
	return scoreCase(item, hits, topK, kb.ScoreThreshold, rerank, elapsed), nil
}

func scoreCase(item model.EvalCase, hits []retrieval.RankedHit, topK int, threshold float64, rerank bool, elapsed time.Duration) strategyResult {
	byChunk := len(item.ExpectedChunkIDs) > 0
	expected := item.ExpectedChunkIDs
	if !byChunk {
		expected = item.ExpectedDocIDs
	}
	relevant := make(map[string]bool, len(expected))
	for _, id := range expected {
		relevant[id] = true
	}
	result := strategyResult{Hits: make([]evaluatedHit, 0, min(topK, len(hits)))}
	result.AvgLatencyMS = float64(elapsed) / float64(time.Millisecond)
	var dcg, idcg float64
	hitCount := 0
	for _, hit := range hits {
		if !rerank {
			hit.Score = max(0, hit.Score)
		}
		if hit.Score < threshold {
			continue
		}
		hit.Rank = len(result.Hits) + 1
		id := hit.DocID
		if byChunk {
			id = hit.ChunkID
		}
		matched := relevant[id]
		if matched {
			// 同一相关 ID 只在首次出现的名次计分。
			relevant[id] = false
			hitCount++
			if hitCount == 1 {
				result.MRR = 1 / float64(hit.Rank)
			}
			dcg += 1 / math.Log2(float64(hit.Rank+1))
		}
		result.Hits = append(result.Hits, evaluatedHit{RankedHit: hit, Relevant: matched})
		if hit.Rank == topK {
			break
		}
	}
	if len(relevant) > 0 {
		result.RecallAtK = float64(hitCount) / float64(len(relevant))
		for i := range min(topK, len(relevant)) {
			idcg += 1 / math.Log2(float64(i+2))
		}
		result.NDCG = dcg / idcg
	}
	return result
}

func averageMetrics(cases []caseResult) (vector, hybrid model.EvalMetrics) {
	for _, item := range cases {
		vector.RecallAtK += item.VectorOnly.RecallAtK
		vector.MRR += item.VectorOnly.MRR
		vector.NDCG += item.VectorOnly.NDCG
		vector.AvgLatencyMS += item.VectorOnly.AvgLatencyMS
		hybrid.RecallAtK += item.HybridRerank.RecallAtK
		hybrid.MRR += item.HybridRerank.MRR
		hybrid.NDCG += item.HybridRerank.NDCG
		hybrid.AvgLatencyMS += item.HybridRerank.AvgLatencyMS
	}
	if count := float64(len(cases)); count > 0 {
		vector.RecallAtK, hybrid.RecallAtK = vector.RecallAtK/count, hybrid.RecallAtK/count
		vector.MRR, hybrid.MRR = vector.MRR/count, hybrid.MRR/count
		vector.NDCG, hybrid.NDCG = vector.NDCG/count, hybrid.NDCG/count
		vector.AvgLatencyMS, hybrid.AvgLatencyMS = vector.AvgLatencyMS/count, hybrid.AvgLatencyMS/count
	}
	return vector, hybrid
}

func evalNotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return service.ErrNotFound
	}
	return err
}
