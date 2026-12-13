package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/chenpeng/knopilot/internal/model"
)

type DBTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type TenantRepository struct {
	db DBTX
}

func NewTenantRepository(db DBTX) *TenantRepository {
	return &TenantRepository{db: db}
}

func (r *TenantRepository) CreateIfAbsent(ctx context.Context, id, name string) (bool, error) {
	result, err := r.db.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, id, name)
	return result.RowsAffected() == 1, err
}

func (r *TenantRepository) Get(ctx context.Context, id string) (model.Tenant, error) {
	rows, err := r.db.Query(ctx, `SELECT id, name, model_config, created_at, updated_at FROM tenants WHERE id = $1`, id)
	if err != nil {
		return model.Tenant{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.Tenant])
}

func (r *TenantRepository) UpdateModelConfig(ctx context.Context, id string, config model.ModelConfig) (model.ModelConfig, error) {
	var result model.ModelConfig
	err := r.db.QueryRow(ctx, `
        UPDATE tenants SET model_config = model_config || $2::jsonb, updated_at = NOW()
        WHERE id = $1 RETURNING model_config`, id, config).Scan(&result)
	return result, err
}
