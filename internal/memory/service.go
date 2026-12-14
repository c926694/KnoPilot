package memory

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/pgvector/pgvector-go"
	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
)

var ErrInvalidMemory = errors.New("记忆正文不能为空且分类必须为 preference、fact、profile 或 habit")

type Input struct {
	Category  string  `json:"category"`
	Topic     *string `json:"topic"`
	Content   string  `json:"content"`
	Confirmed *bool   `json:"confirmed"`
}

func ValidCategory(category string) bool {
	return category == "preference" || category == "fact" || category == "profile" || category == "habit"
}

type Service struct {
	repo      *repository.MemoryRepository
	providers *llm.ProviderResolver
}

func NewService(repo *repository.MemoryRepository, providers *llm.ProviderResolver) *Service {
	return &Service{repo: repo, providers: providers}
}

func (s *Service) Create(ctx context.Context, tenantID, userID, sessionID string, input Input) (model.UserMemory, error) {
	// 整理记忆字段并生成供语义检索使用的向量。
	m, err := s.prepare(ctx, model.UserMemory{ID: uuid.NewString(), TenantID: tenantID, UserID: userID,
		Category: "fact", SourceSessionID: sessionID, Confirmed: true}, input)
	if err != nil {
		return m, err
	}
	return s.repo.Create(ctx, m)
}

func (s *Service) Update(ctx context.Context, tenantID, userID, id string, input Input) (model.UserMemory, error) {
	m, err := s.repo.Get(ctx, tenantID, userID, id)
	if err != nil {
		return m, err
	}
	// 保留未编辑的字段，并为更新后的主题和正文生成向量。
	m, err = s.prepare(ctx, m, input)
	if err != nil {
		return m, err
	}
	return s.repo.Update(ctx, m)
}

func (s *Service) Delete(ctx context.Context, tenantID, userID, id string) error {
	return s.repo.Delete(ctx, tenantID, userID, id)
}

func (s *Service) List(ctx context.Context, tenantID, userID, category, query string) ([]model.UserMemory, error) {
	return s.repo.List(ctx, tenantID, userID, category, query)
}

func (s *Service) Search(ctx context.Context, tenantID, userID, query string, topK int) ([]model.UserMemory, error) {
	var semantic, keyword []model.UserMemory
	group, search := errgroup.WithContext(ctx)
	group.Go(func() error {
		// 查询和记忆正文使用同一向量服务。
		vector, err := s.embed(search, tenantID, query)
		if err != nil {
			return err
		}
		semantic, err = s.repo.VectorSearch(search, tenantID, userID, *vector, topK*3)
		return err
	})
	group.Go(func() error {
		var err error
		keyword, err = s.repo.KeywordSearch(search, tenantID, userID, query, topK*3)
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	type rankedMemory struct {
		memory model.UserMemory
		score  float64
	}
	fused := make(map[string]rankedMemory)
	for _, hits := range [][]model.UserMemory{semantic, keyword} {
		for rank, item := range hits {
			match := fused[item.ID]
			match.memory = item
			match.score += 1 / float64(61+rank)
			fused[item.ID] = match
		}
	}
	ranked := make([]rankedMemory, 0, len(fused))
	for _, match := range fused {
		ranked = append(ranked, match)
	}
	slices.SortFunc(ranked, func(a, b rankedMemory) int {
		if score := cmp.Compare(b.score, a.score); score != 0 {
			return score
		}
		return cmp.Compare(a.memory.ID, b.memory.ID)
	})
	result := make([]model.UserMemory, 0, min(topK, len(ranked)))
	for _, match := range ranked[:cap(result)] {
		result = append(result, match.memory)
	}
	return result, nil
}

func (s *Service) prepare(ctx context.Context, m model.UserMemory, input Input) (model.UserMemory, error) {
	if input.Content != "" {
		m.Content = strings.TrimSpace(input.Content)
	}
	if input.Category != "" {
		m.Category = input.Category
	}
	if input.Topic != nil {
		m.Topic = strings.TrimSpace(*input.Topic)
	}
	if input.Confirmed != nil {
		m.Confirmed = *input.Confirmed
	}
	if m.Content == "" || !ValidCategory(m.Category) {
		return m, ErrInvalidMemory
	}
	// 向量文本与全文索引使用相同的主题和正文。
	v, err := s.embed(ctx, m.TenantID, strings.TrimSpace(m.Topic+" "+m.Content))
	m.Embedding = v
	return m, err
}

func (s *Service) embed(ctx context.Context, tenantID, text string) (*pgvector.Vector, error) {
	providers, err := s.providers.Resolve(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	vectors, err := providers.Embedding.Embed(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	vector := pgvector.NewVector(vectors[0])
	return &vector, nil
}
