package retrieval

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
	"github.com/chenpeng/knopilot/internal/repository"
)

type Mode string

const (
	Hybrid   Mode = "hybrid"
	Semantic Mode = "semantic"
	Keyword  Mode = "keyword"
)

type SearchRequest struct {
	Query  string `json:"query"`
	Mode   Mode   `json:"mode"`
	TopK   int    `json:"top_k"`
	Rerank *bool  `json:"rerank"`
}

type RankedHit struct {
	ChunkID string  `json:"chunk_id"`
	KBID    string  `json:"kb_id"`
	DocID   string  `json:"doc_id"`
	Rank    int     `json:"rank"`
	Score   float64 `json:"score"`
}

type RerankChange struct {
	ChunkID      string  `json:"chunk_id"`
	PreviousRank int     `json:"previous_rank"`
	Rank         int     `json:"rank"`
	Score        float64 `json:"score"`
}

type RetrievalTrace struct {
	VectorHits    []RankedHit    `json:"vector_hits"`
	KeywordHits   []RankedHit    `json:"keyword_hits"`
	RRFHits       []RankedHit    `json:"rrf_hits"`
	RerankChanges []RerankChange `json:"rerank_changes"`
}

type ContextBlock struct {
	model.Citation
	Content string `json:"content"`
}

type Result struct {
	Contexts  []ContextBlock   `json:"contexts"`
	Citations []model.Citation `json:"citations"`
	Trace     RetrievalTrace   `json:"trace"`
}

type Engine struct {
	chunks    *repository.ChunkRepository
	documents *repository.DocumentRepository
	knowledge *repository.KnowledgeBaseRepository
	providers *llm.ProviderResolver
}

func NewEngine(chunks *repository.ChunkRepository, documents *repository.DocumentRepository,
	knowledge *repository.KnowledgeBaseRepository, providers *llm.ProviderResolver) *Engine {
	return &Engine{chunks: chunks, documents: documents, knowledge: knowledge, providers: providers}
}

func (e *Engine) Search(ctx context.Context, tenantID, userID string, kbIDs []string, request SearchRequest) (Result, error) {
	result := Result{
		Contexts: []ContextBlock{}, Citations: []model.Citation{},
		Trace: RetrievalTrace{VectorHits: []RankedHit{}, KeywordHits: []RankedHit{}, RRFHits: []RankedHit{}, RerankChanges: []RerankChange{}},
	}
	if len(kbIDs) == 0 {
		return result, nil
	}
	visible, err := e.knowledge.ListVisibleByIDs(ctx, tenantID, userID, kbIDs)
	if err != nil {
		return result, err
	}
	if len(visible) == 0 {
		return result, pgx.ErrNoRows
	}

	knowledge := make(map[string]model.KnowledgeBase, len(visible))
	models := make(map[string][]string)
	for _, kb := range visible {
		knowledge[kb.ID] = kb
		models[kb.EmbeddingModel] = append(models[kb.EmbeddingModel], kb.ID)
	}
	sortedIDs := make([]string, 0, len(visible))
	for _, kb := range visible {
		sortedIDs = append(sortedIDs, kb.ID)
	}
	topK := request.TopK
	if topK == 0 {
		for _, kb := range visible {
			topK = max(topK, kb.RerankTopK)
		}
	}
	limit := max(30, topK*4)
	vectors, keywords, err := e.recall(ctx, tenantID, userID, sortedIDs, models, request, limit)
	if err != nil {
		return result, err
	}
	result.Trace.VectorHits = rankTrace(vectors)
	result.Trace.KeywordHits = rankTrace(keywords)

	candidates := fuse(vectors, keywords, knowledge, request.Mode)
	result.Trace.RRFHits = make([]RankedHit, 0, len(candidates))
	for rank, hit := range candidates {
		result.Trace.RRFHits = append(result.Trace.RRFHits, traceHit(hit.ChunkHit, rank, hit.fused))
	}

	changes, err := e.rerank(ctx, tenantID, request, knowledge, candidates)
	if err != nil {
		return result, err
	}
	result.Trace.RerankChanges = changes
	selected := make([]candidate, 0, min(topK, len(candidates)))
	for _, hit := range candidates {
		if hit.final < knowledge[hit.KBID].ScoreThreshold {
			continue
		}
		selected = append(selected, hit)
		if len(selected) >= topK {
			break
		}
	}

	result.Contexts, err = e.expand(ctx, tenantID, userID, sortedIDs, selected)
	if err != nil {
		return result, err
	}
	for _, block := range result.Contexts {
		result.Citations = append(result.Citations, block.Citation)
	}
	return result, nil
}

func (e *Engine) recall(ctx context.Context, tenantID, userID string, kbIDs []string,
	models map[string][]string, request SearchRequest, limit int) ([]repository.ChunkHit, []repository.ChunkHit, error) {
	group, work := errgroup.WithContext(ctx)
	var vectors, keywords []repository.ChunkHit
	if request.Mode != Keyword {
		group.Go(func() error {
			for name, ids := range models {
				providers, err := e.providers.Resolve(work, tenantID, name)
				if err != nil {
					return err
				}
				vecs, err := providers.Embedding.Embed(work, []string{request.Query})
				if err != nil {
					return err
				}
				hits, err := e.chunks.VectorSearch(work, tenantID, ids, userID, pgvector.NewVector(vecs[0]), limit)
				if err != nil {
					return err
				}
				vectors = append(vectors, hits...)
			}
			slices.SortFunc(vectors, func(a, b repository.ChunkHit) int {
				return compareRank(a.Score, b.Score, a.ID, b.ID)
			})
			vectors = vectors[:min(limit, len(vectors))]
			return nil
		})
	}
	if request.Mode != Semantic {
		group.Go(func() error {
			var err error
			keywords, err = e.chunks.KeywordSearch(work, tenantID, kbIDs, userID, textutil.SearchText(request.Query), limit)
			return err
		})
	}
	err := group.Wait()
	return vectors, keywords, err
}

type candidate struct {
	repository.ChunkHit
	fused float64
	final float64
}

func fuse(vectors, keywords []repository.ChunkHit, knowledge map[string]model.KnowledgeBase, mode Mode) []candidate {
	byID := make(map[string]candidate, len(vectors)+len(keywords))
	for i, hit := range vectors {
		weight := knowledge[hit.KBID].VectorWeight
		if mode == Semantic {
			weight = 1
		}
		byID[hit.ID] = candidate{ChunkHit: hit, fused: weight / float64(61+i), final: max(0, hit.Score)}
	}
	for i, hit := range keywords {
		current, found := byID[hit.ID]
		if !found {
			current.ChunkHit = hit
		}
		weight := knowledge[hit.KBID].KeywordWeight
		if mode == Keyword {
			weight = 1
		}
		current.fused += weight / float64(61+i)
		current.final = min(1, max(current.final, hit.Score))
		byID[hit.ID] = current
	}
	result := make([]candidate, 0, len(byID))
	for _, hit := range byID {
		result = append(result, hit)
	}
	slices.SortFunc(result, func(a, b candidate) int {
		return compareRank(a.fused, b.fused, a.ID, b.ID)
	})
	return result
}

func (e *Engine) rerank(ctx context.Context, tenantID string, request SearchRequest, knowledge map[string]model.KnowledgeBase,
	hits []candidate) ([]RerankChange, error) {
	texts := make([]string, 0, len(hits))
	indexes := make([]int, 0, len(hits))
	prior := make(map[string]int, len(hits))
	changes := make([]RerankChange, 0, len(hits))
	for i, hit := range hits {
		prior[hit.ID] = i + 1
		enabled := knowledge[hit.KBID].RerankEnabled
		if request.Rerank != nil {
			enabled = *request.Rerank
		}
		if enabled {
			texts = append(texts, hit.Content)
			indexes = append(indexes, i)
		}
	}
	if len(texts) == 0 {
		return changes, nil
	}
	providers, err := e.providers.Resolve(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	scores, err := providers.Rerank.Rerank(ctx, request.Query, texts)
	if err != nil {
		return nil, err
	}
	if len(scores) != len(texts) {
		return nil, errors.New("重排分数数量与候选数量不一致")
	}
	for _, score := range scores {
		hits[indexes[score.Index]].final = score.Score
	}
	slices.SortStableFunc(hits, func(a, b candidate) int { return cmp.Compare(b.final, a.final) })
	for i, hit := range hits {
		changes = append(changes, RerankChange{ChunkID: hit.ID, PreviousRank: prior[hit.ID], Rank: i + 1, Score: hit.final})
	}
	return changes, nil
}

func compareRank(aScore, bScore float64, aID, bID string) int {
	if result := cmp.Compare(bScore, aScore); result != 0 {
		return result
	}
	return cmp.Compare(aID, bID)
}

func rankTrace(hits []repository.ChunkHit) []RankedHit {
	trace := make([]RankedHit, 0, len(hits))
	for i, hit := range hits {
		trace = append(trace, traceHit(hit, i, hit.Score))
	}
	return trace
}

func traceHit(hit repository.ChunkHit, index int, score float64) RankedHit {
	return RankedHit{ChunkID: hit.ID, KBID: hit.KBID, DocID: hit.DocID, Rank: index + 1, Score: score}
}
