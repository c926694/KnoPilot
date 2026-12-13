package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
)

type KnowledgeBaseService struct {
	repo    *repository.KnowledgeBaseRepository
	storage *storage.Client
}

func NewKnowledgeBaseService(repo *repository.KnowledgeBaseRepository, storage *storage.Client) *KnowledgeBaseService {
	return &KnowledgeBaseService{repo: repo, storage: storage}
}

func (s *KnowledgeBaseService) Create(ctx context.Context, tenantID, userID string, settings model.KnowledgeBaseSettings) (model.KnowledgeBase, error) {
	return s.repo.Create(ctx, model.KnowledgeBase{
		ID:                    uuid.NewString(),
		TenantID:              tenantID,
		OwnerUserID:           userID,
		KnowledgeBaseSettings: settings,
	})
}

func (s *KnowledgeBaseService) List(ctx context.Context, tenantID, userID string) ([]model.KnowledgeBaseSummary, error) {
	kbs, err := s.repo.ListVisible(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	summaries := make([]model.KnowledgeBaseSummary, 0, len(kbs))
	if len(kbs) == 0 {
		return summaries, nil
	}

	ids := make([]string, len(kbs))
	for i, kb := range kbs {
		ids[i] = kb.ID
	}

	// 仅统计当前用户可见的知识库，再按标识合并文档与分片数量。
	documents, chunks, err := s.repo.Counts(ctx, tenantID, ids)
	if err != nil {
		return nil, err
	}
	for _, kb := range kbs {
		summaries = append(summaries, model.KnowledgeBaseSummary{
			KnowledgeBase: kb,
			DocumentCount: documents[kb.ID],
			ChunkCount:    chunks[kb.ID],
		})
	}
	return summaries, nil
}

func (s *KnowledgeBaseService) Get(ctx context.Context, tenantID, userID, id string) (model.KnowledgeBase, error) {
	kb, err := s.repo.GetVisible(ctx, tenantID, userID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.KnowledgeBase{}, ErrNotFound
	}
	return kb, err
}

func (s *KnowledgeBaseService) Update(ctx context.Context, tenantID, userID, id string, settings model.KnowledgeBaseSettings) (model.KnowledgeBase, error) {
	kb, err := s.repo.Update(ctx, model.KnowledgeBase{
		ID:                    id,
		TenantID:              tenantID,
		OwnerUserID:           userID,
		KnowledgeBaseSettings: settings,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return model.KnowledgeBase{}, ErrNotFound
	}
	return kb, err
}

func (s *KnowledgeBaseService) Delete(ctx context.Context, tenantID, userID, id string) error {
	// 验证知识库可见范围与所有权后才能删除关联对象。
	kb, err := s.Get(ctx, tenantID, userID, id)
	if err != nil {
		return err
	}
	if kb.OwnerUserID != userID {
		return ErrForbidden
	}

	keys, err := s.repo.ListStorageKeys(ctx, tenantID, id)
	if err != nil {
		return err
	}

	// 保留数据库中的对象键，MinIO 请求失败时可以重试删除。
	for _, key := range keys {
		if err := s.storage.Delete(ctx, key); err != nil {
			return fmt.Errorf("删除文档对象 %s: %w", key, err)
		}
	}

	err = s.repo.Delete(ctx, tenantID, userID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
