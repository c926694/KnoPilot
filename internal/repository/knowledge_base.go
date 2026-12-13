package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/model"
)

const kbColumns = `id, tenant_id, owner_user_id, name, description, visibility,
    parent_chunk_size, chunk_size, chunk_overlap, embedding_model, vector_weight, keyword_weight,
    rerank_enabled, rerank_top_k, score_threshold, created_at, updated_at`

type KnowledgeBaseRepository struct {
	pool *pgxpool.Pool
}

func NewKnowledgeBaseRepository(pool *pgxpool.Pool) *KnowledgeBaseRepository {
	return &KnowledgeBaseRepository{pool: pool}
}

func (r *KnowledgeBaseRepository) Create(ctx context.Context, kb model.KnowledgeBase) (model.KnowledgeBase, error) {
	rows, err := r.pool.Query(ctx, `
        INSERT INTO knowledge_bases (id, tenant_id, owner_user_id, name, description, visibility,
            parent_chunk_size, chunk_size, chunk_overlap, embedding_model, vector_weight, keyword_weight,
            rerank_enabled, rerank_top_k, score_threshold)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
        RETURNING `+kbColumns,
		kb.ID, kb.TenantID, kb.OwnerUserID, kb.Name, kb.Description, kb.Visibility, kb.ParentChunkSize,
		kb.ChunkSize, kb.ChunkOverlap, kb.EmbeddingModel, kb.VectorWeight, kb.KeywordWeight,
		kb.RerankEnabled, kb.RerankTopK, kb.ScoreThreshold)
	if err != nil {
		return model.KnowledgeBase{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.KnowledgeBase])
}

func (r *KnowledgeBaseRepository) ListVisible(ctx context.Context, tenantID, userID string) ([]model.KnowledgeBase, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+kbColumns+` FROM knowledge_bases
        WHERE tenant_id = $1 AND (visibility = 'tenant' OR owner_user_id = $2)
        ORDER BY created_at DESC, id`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.KnowledgeBase])
}

func (r *KnowledgeBaseRepository) GetVisible(ctx context.Context, tenantID, userID, id string) (model.KnowledgeBase, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+kbColumns+` FROM knowledge_bases
        WHERE tenant_id = $1 AND id = $2 AND (visibility = 'tenant' OR owner_user_id = $3)`, tenantID, id, userID)
	if err != nil {
		return model.KnowledgeBase{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.KnowledgeBase])
}

func (r *KnowledgeBaseRepository) Get(ctx context.Context, tenantID, id string) (model.KnowledgeBase, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+kbColumns+` FROM knowledge_bases WHERE tenant_id=$1 AND id=$2`, tenantID, id)
	if err != nil {
		return model.KnowledgeBase{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.KnowledgeBase])
}

func (r *KnowledgeBaseRepository) ListVisibleByIDs(ctx context.Context, tenantID, userID string, ids []string) ([]model.KnowledgeBase, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+kbColumns+` FROM knowledge_bases WHERE id=ANY($1)
		AND tenant_id=$2 AND (visibility='tenant' OR owner_user_id=$3) ORDER BY id`, ids, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.KnowledgeBase])
}

func (r *KnowledgeBaseRepository) Update(ctx context.Context, kb model.KnowledgeBase) (model.KnowledgeBase, error) {
	var updated model.KnowledgeBase
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
            UPDATE knowledge_bases SET name = $4, description = $5, visibility = $6, parent_chunk_size = $7,
                chunk_size = $8, chunk_overlap = $9, embedding_model = $10, vector_weight = $11,
                keyword_weight = $12, rerank_enabled = $13, rerank_top_k = $14, score_threshold = $15, updated_at = NOW()
            WHERE id = $1 AND tenant_id = $2 AND owner_user_id = $3
            RETURNING `+kbColumns,
			kb.ID, kb.TenantID, kb.OwnerUserID, kb.Name, kb.Description, kb.Visibility, kb.ParentChunkSize,
			kb.ChunkSize, kb.ChunkOverlap, kb.EmbeddingModel, kb.VectorWeight, kb.KeywordWeight,
			kb.RerankEnabled, kb.RerankTopK, kb.ScoreThreshold)
		if err != nil {
			return err
		}
		updated, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.KnowledgeBase])
		if err != nil {
			return err
		}

		// 可见范围变更时同步更新检索使用的字段和元数据。
		_, err = tx.Exec(ctx, `
            UPDATE document_chunks SET visibility = $3,
                metadata = metadata || jsonb_build_object('visibility', $3::text), updated_at = NOW()
            WHERE tenant_id = $1 AND kb_id = $2 AND visibility IS DISTINCT FROM $3`, kb.TenantID, kb.ID, kb.Visibility)
		return err
	})
	return updated, err
}

func (r *KnowledgeBaseRepository) ListStorageKeys(ctx context.Context, tenantID, kbID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT DISTINCT storage_key FROM documents WHERE tenant_id = $1 AND kb_id = $2`, tenantID, kbID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *KnowledgeBaseRepository) Delete(ctx context.Context, tenantID, userID, id string) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		deleted, err := tx.Exec(ctx, `DELETE FROM knowledge_bases WHERE tenant_id = $1 AND id = $2 AND owner_user_id = $3`, tenantID, id, userID)
		if err != nil {
			return err
		}
		if deleted.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		if _, err := tx.Exec(ctx, `DELETE FROM document_chunks WHERE tenant_id = $1 AND kb_id = $2`, tenantID, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM documents WHERE tenant_id = $1 AND kb_id = $2`, tenantID, id)
		return err
	})
}

func (r *KnowledgeBaseRepository) Counts(ctx context.Context, tenantID string, kbIDs []string) (map[string]int64, map[string]int64, error) {
	group, ctx := errgroup.WithContext(ctx)
	var documents, chunks map[string]int64
	group.Go(func() error {
		var err error
		documents, err = r.countByKB(ctx, `
            SELECT kb_id, COUNT(*) FROM documents WHERE tenant_id = $1 AND kb_id = ANY($2) GROUP BY kb_id`, tenantID, kbIDs)
		return err
	})
	group.Go(func() error {
		var err error
		chunks, err = r.countByKB(ctx, `
            SELECT kb_id, COUNT(*) FROM document_chunks WHERE tenant_id = $1 AND kb_id = ANY($2) GROUP BY kb_id`, tenantID, kbIDs)
		return err
	})
	err := group.Wait()
	return documents, chunks, err
}

func (r *KnowledgeBaseRepository) countByKB(ctx context.Context, query, tenantID string, kbIDs []string) (map[string]int64, error) {
	rows, err := r.pool.Query(ctx, query, tenantID, kbIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int64)
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
	}
	return counts, rows.Err()
}
