package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/model"
)

const userColumns = `id, tenant_id, username, password_hash, role, created_at, updated_at`

type UserRepository struct {
	db DBTX
}

func NewUserRepository(db DBTX) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) Create(ctx context.Context, user model.User) (model.User, error) {
	rows, err := r.db.Query(ctx, `
        INSERT INTO users (id, tenant_id, username, password_hash, role)
        VALUES ($1, $2, $3, $4, $5) ON CONFLICT (tenant_id, username) DO NOTHING
        RETURNING `+userColumns, user.ID, user.TenantID, user.Username, user.PasswordHash, user.Role)
	if err != nil {
		return model.User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.User])
}

func (r *UserRepository) GetByUsername(ctx context.Context, tenantID, username string) (model.User, error) {
	rows, err := r.db.Query(ctx, `SELECT `+userColumns+` FROM users WHERE tenant_id = $1 AND username = $2`, tenantID, username)
	if err != nil {
		return model.User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.User])
}

func (r *UserRepository) Get(ctx context.Context, tenantID, userID string) (model.User, error) {
	rows, err := r.db.Query(ctx, `SELECT `+userColumns+` FROM users WHERE tenant_id = $1 AND id = $2`, tenantID, userID)
	if err != nil {
		return model.User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.User])
}
