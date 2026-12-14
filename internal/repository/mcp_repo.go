package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/model"
)

const mcpEndpointColumns = `id, tenant_id, owner_user_id, name, api_key_hash, api_key_prefix,
 allowed_kb_ids, allowed_tools, rate_limit_per_minute, enabled, last_used_at, created_at, updated_at`

const MCPUsageUpdateInterval = time.Minute

type MCPEndpointRepository struct {
	pool *pgxpool.Pool
}

type MCPEndpointUpdate struct {
	Name               *string
	AllowedKBIDs       []string
	AllowedTools       []string
	RateLimitPerMinute *int
	Enabled            *bool
}

func NewMCPEndpointRepository(pool *pgxpool.Pool) *MCPEndpointRepository {
	return &MCPEndpointRepository{pool: pool}
}

func (r *MCPEndpointRepository) Create(ctx context.Context, endpoint model.MCPEndpoint) (model.MCPEndpoint, error) {
	return r.endpoint(ctx, `INSERT INTO mcp_endpoints
 (id, tenant_id, owner_user_id, name, api_key_hash, api_key_prefix, allowed_kb_ids, allowed_tools, rate_limit_per_minute, enabled)
 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+mcpEndpointColumns,
		endpoint.ID, endpoint.TenantID, endpoint.OwnerUserID, endpoint.Name, endpoint.APIKeyHash, endpoint.APIKeyPrefix,
		endpoint.AllowedKBIDs, endpoint.AllowedTools, endpoint.RateLimitPerMinute, endpoint.Enabled)
}

func (r *MCPEndpointRepository) GetByID(ctx context.Context, id string) (model.MCPEndpoint, error) {
	return r.endpoint(ctx, `SELECT `+mcpEndpointColumns+` FROM mcp_endpoints WHERE id = $1`, id)
}

func (r *MCPEndpointRepository) List(ctx context.Context, tenantID string) ([]model.MCPEndpoint, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+mcpEndpointColumns+` FROM mcp_endpoints
 WHERE tenant_id = $1 ORDER BY created_at DESC, id`, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.MCPEndpoint])
}

func (r *MCPEndpointRepository) Update(ctx context.Context, tenantID, userID, id string, update MCPEndpointUpdate) (model.MCPEndpoint, error) {
	return r.endpoint(ctx, `UPDATE mcp_endpoints SET name = COALESCE($4, name),
 allowed_kb_ids = COALESCE($5, allowed_kb_ids), allowed_tools = COALESCE($6, allowed_tools),
 rate_limit_per_minute = COALESCE($7, rate_limit_per_minute), enabled = COALESCE($8, enabled), updated_at = NOW()
 WHERE tenant_id = $1 AND owner_user_id = $2 AND id = $3 RETURNING `+mcpEndpointColumns,
		tenantID, userID, id, update.Name, update.AllowedKBIDs, update.AllowedTools, update.RateLimitPerMinute, update.Enabled)
}

func (r *MCPEndpointRepository) Delete(ctx context.Context, tenantID, userID, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM mcp_endpoints WHERE tenant_id = $1 AND owner_user_id = $2 AND id = $3`, tenantID, userID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func (r *MCPEndpointRepository) TouchLastUsed(ctx context.Context, id string) error {
	// 并发请求共用同一更新时间窗口。
	_, err := r.pool.Exec(ctx, `UPDATE mcp_endpoints SET last_used_at = statement_timestamp()
 WHERE id = $1 AND enabled AND (last_used_at IS NULL OR last_used_at <= statement_timestamp() - make_interval(secs => $2))`,
		id, MCPUsageUpdateInterval.Seconds())
	return err
}

func (r *MCPEndpointRepository) endpoint(ctx context.Context, query string, args ...any) (model.MCPEndpoint, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return model.MCPEndpoint{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.MCPEndpoint])
}
