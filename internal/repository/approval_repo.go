package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/model"
)

var ErrApprovalResolved = errors.New("审批单已经处理")

const approvalColumns = `id, tenant_id, user_id, session_id, trace_id, tool_name, tool_args,
 reason, status, decision_note, resolved_by, resolved_at, created_at`

type ApprovalRepository struct{ db DBTX }

func NewApprovalRepository(db DBTX) *ApprovalRepository { return &ApprovalRepository{db: db} }

func (r *ApprovalRepository) Create(ctx context.Context, a model.AgentApproval) error {
	_, err := r.db.Exec(ctx, `INSERT INTO agent_approvals
 (id, tenant_id, user_id, session_id, trace_id, tool_name, tool_args, reason, created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, a.ID, a.TenantID, a.UserID, a.SessionID,
		a.TraceID, a.ToolName, a.ToolArgs, a.Reason, a.CreatedAt)
	return err
}

func (r *ApprovalRepository) Get(ctx context.Context, tenantID, userID, id string) (model.AgentApproval, error) {
	rows, err := r.db.Query(ctx, `SELECT `+approvalColumns+` FROM agent_approvals
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
	if err != nil {
		return model.AgentApproval{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByName[model.AgentApproval])
}

func (r *ApprovalRepository) List(ctx context.Context, tenantID, userID, status string) ([]model.AgentApproval, error) {
	rows, err := r.db.Query(ctx, `SELECT `+approvalColumns+` FROM agent_approvals
 WHERE tenant_id=$1 AND user_id=$2 AND ($3='' OR status=$3) ORDER BY created_at DESC, id`,
		tenantID, userID, status)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.AgentApproval])
}

func (r *ApprovalRepository) Resolve(ctx context.Context, tenantID, userID, id, status, note string) (model.AgentApproval, error) {
	rows, err := r.db.Query(ctx, `UPDATE agent_approvals
 SET status=$4, decision_note=$5, resolved_by=CASE WHEN $4='expired' THEN '' ELSE $2 END, resolved_at=NOW()
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND status='pending' RETURNING `+approvalColumns,
		tenantID, userID, id, status, note)
	if err != nil {
		return model.AgentApproval{}, err
	}
	approval, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[model.AgentApproval])
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err = r.Get(ctx, tenantID, userID, id); err == nil {
			err = ErrApprovalResolved
		}
	}
	return approval, err
}
