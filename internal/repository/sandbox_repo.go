package repository

import (
	"context"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SandboxRepository struct{ db *pgxpool.Pool }

func NewSandboxRepository(db *pgxpool.Pool) *SandboxRepository { return &SandboxRepository{db: db} }

const sandboxColumns = `id, tenant_id, user_id, session_id, tool_name, command, work_dir, target_path, exit_code, stdout_preview, stderr_preview, duration_ms, status, error_message`

func (r *SandboxRepository) Create(ctx context.Context, e model.SandboxExecution) error {
	_, err := r.db.Exec(ctx, `INSERT INTO sandbox_executions (`+sandboxColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, e.ID, e.TenantID, e.UserID, e.SessionID, e.ToolName, e.Command, e.WorkDir, e.TargetPath, e.ExitCode, e.StdoutPreview, e.StderrPreview, e.DurationMS, e.Status, e.ErrorMessage)
	return err
}
func (r *SandboxRepository) ListBySession(ctx context.Context, tenantID, sessionID string, limit int) ([]model.SandboxExecution, error) {
	rows, err := r.db.Query(ctx, `SELECT `+sandboxColumns+`, created_at FROM sandbox_executions WHERE tenant_id=$1 AND session_id=$2 ORDER BY created_at DESC, id LIMIT $3`, tenantID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.SandboxExecution])
}
func (r *SandboxRepository) DeleteBySession(ctx context.Context, tenantID, sessionID string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM sandbox_executions WHERE tenant_id=$1 AND session_id=$2`, tenantID, sessionID)
	return err
}
