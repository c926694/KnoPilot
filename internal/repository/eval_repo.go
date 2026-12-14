package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/model"
)

const evalDatasetColumns = `id, tenant_id, kb_id, name, description, cases, created_by, created_at, updated_at`
const evalRunColumns = `id, tenant_id, dataset_id, kb_id, top_k, status, vector_metrics, hybrid_metrics,
 case_results, created_by, created_at, completed_at`

type EvalRepository struct {
	pool *pgxpool.Pool
}

func NewEvalRepository(pool *pgxpool.Pool) *EvalRepository {
	return &EvalRepository{pool: pool}
}

func (r *EvalRepository) CreateDataset(ctx context.Context, dataset model.EvalDataset) (model.EvalDataset, error) {
	return evalOne[model.EvalDataset](ctx, r.pool, `INSERT INTO eval_datasets
 (id, tenant_id, kb_id, name, description, cases, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7)
 RETURNING `+evalDatasetColumns,
		dataset.ID, dataset.TenantID, dataset.KBID, dataset.Name, dataset.Description, dataset.Cases, dataset.CreatedBy)
}

func (r *EvalRepository) GetDataset(ctx context.Context, tenantID, id string) (model.EvalDataset, error) {
	return evalOne[model.EvalDataset](ctx, r.pool, `SELECT `+evalDatasetColumns+` FROM eval_datasets WHERE tenant_id = $1 AND id = $2`, tenantID, id)
}

func (r *EvalRepository) ListDatasets(ctx context.Context, tenantID string, kbIDs []string) ([]model.EvalDataset, error) {
	return evalRows[model.EvalDataset](ctx, r.pool, `SELECT `+evalDatasetColumns+` FROM eval_datasets
 WHERE tenant_id = $1 AND kb_id = ANY($2) ORDER BY created_at DESC, id`, tenantID, kbIDs)
}

func (r *EvalRepository) UpdateDataset(ctx context.Context, dataset model.EvalDataset) (model.EvalDataset, error) {
	return evalOne[model.EvalDataset](ctx, r.pool, `UPDATE eval_datasets SET name = $3, description = $4, cases = $5,
 updated_at = NOW() WHERE tenant_id = $1 AND id = $2 RETURNING `+evalDatasetColumns,
		dataset.TenantID, dataset.ID, dataset.Name, dataset.Description, dataset.Cases)
}

func (r *EvalRepository) DeleteDataset(ctx context.Context, tenantID, id string) error {
	return deleteEvalRecord(ctx, r.pool, `DELETE FROM eval_datasets WHERE tenant_id = $1 AND id = $2`, tenantID, id)
}

func (r *EvalRepository) CreateRun(ctx context.Context, run model.EvalRun) (model.EvalRun, error) {
	return evalOne[model.EvalRun](ctx, r.pool, `INSERT INTO eval_runs
 (id, tenant_id, dataset_id, kb_id, top_k, status, vector_metrics, hybrid_metrics, case_results, created_by, created_at, completed_at)
 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+evalRunColumns,
		run.ID, run.TenantID, run.DatasetID, run.KBID, run.TopK, run.Status, run.VectorMetrics, run.HybridMetrics,
		run.CaseResults, run.CreatedBy, run.CreatedAt, run.CompletedAt)
}

func (r *EvalRepository) GetRun(ctx context.Context, tenantID, id string) (model.EvalRun, error) {
	return evalOne[model.EvalRun](ctx, r.pool, `SELECT `+evalRunColumns+` FROM eval_runs WHERE tenant_id = $1 AND id = $2`, tenantID, id)
}

func (r *EvalRepository) ListRuns(ctx context.Context, tenantID string, kbIDs []string) ([]model.EvalRun, error) {
	return evalRows[model.EvalRun](ctx, r.pool, `SELECT `+evalRunColumns+` FROM eval_runs
 WHERE tenant_id = $1 AND kb_id = ANY($2) ORDER BY created_at DESC, id`, tenantID, kbIDs)
}

func (r *EvalRepository) UpdateRun(ctx context.Context, run model.EvalRun) (model.EvalRun, error) {
	return evalOne[model.EvalRun](ctx, r.pool, `UPDATE eval_runs SET status = $3, vector_metrics = $4,
 hybrid_metrics = $5, case_results = $6, completed_at = $7 WHERE tenant_id = $1 AND id = $2 RETURNING `+evalRunColumns,
		run.TenantID, run.ID, run.Status, run.VectorMetrics, run.HybridMetrics, run.CaseResults, run.CompletedAt)
}

func (r *EvalRepository) DeleteRun(ctx context.Context, tenantID, id string) error {
	return deleteEvalRecord(ctx, r.pool, `DELETE FROM eval_runs WHERE tenant_id = $1 AND id = $2`, tenantID, id)
}

func evalRows[T any](ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[T])
}

func evalOne[T any](ctx context.Context, pool *pgxpool.Pool, query string, args ...any) (T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		var zero T
		return zero, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
}

func deleteEvalRecord(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) error {
	tag, err := pool.Exec(ctx, query, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}
