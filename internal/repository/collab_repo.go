package repository

import (
	"context"
	"slices"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type CollabRepository struct{ db *pgxpool.Pool }

func NewCollabRepository(db *pgxpool.Pool) *CollabRepository { return &CollabRepository{db} }

func (r *CollabRepository) CreateRun(ctx context.Context, v model.CollabRun) (model.CollabRun, error) {
	return collabRun(ctx, r.db, `INSERT INTO agent_collab_runs
 (id,tenant_id,user_id,parent_session_id,parent_trace_id,group_id,task_name,role,prompt,kb_ids,status)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING *`, v.ID, v.TenantID, v.UserID, v.ParentSessionID, v.ParentTraceID, v.GroupID, v.TaskName, v.Role, v.Prompt, v.KBIDs, v.Status)
}

type collabQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// collabRun 读取包含 JSONB 授权范围的运行记录。
func collabRun(ctx context.Context, q collabQuerier, sql string, args ...any) (model.CollabRun, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return model.CollabRun{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.CollabRun])
}

func (r *CollabRepository) UpdateRun(ctx context.Context, v model.CollabRun) (model.CollabRun, error) {
	return updateCollabRun(ctx, r.db, v)
}

// updateCollabRun 保留任务身份和初始指令，累计每轮执行用量。
func updateCollabRun(ctx context.Context, q collabQuerier, v model.CollabRun) (model.CollabRun, error) {
	return collabRun(ctx, q, `UPDATE agent_collab_runs SET status=$3,result_summary=$4,error_message=$5,iterations=$6,
 prompt_tokens=$7,completion_tokens=$8,duration_ms=$9,updated_at=NOW(),kb_ids=$10 WHERE tenant_id=$1 AND id=$2 RETURNING *`,
		v.TenantID, v.ID, v.Status, v.ResultSummary, v.ErrorMessage, v.Iterations, v.PromptTokens, v.CompletionTokens, v.DurationMS, v.KBIDs)
}

func (r *CollabRepository) GetRun(ctx context.Context, tenantID, id string) (model.CollabRun, error) {
	return collabRun(ctx, r.db, `SELECT * FROM agent_collab_runs WHERE tenant_id=$1 AND id=$2`, tenantID, id)
}

func (r *CollabRepository) ListRunsBySession(ctx context.Context, tenantID, sessionID string) ([]model.CollabRun, error) {
	return r.runs(ctx, `SELECT * FROM agent_collab_runs WHERE tenant_id=$1 AND parent_session_id=$2 ORDER BY created_at,id`, tenantID, sessionID)
}

func (r *CollabRepository) ListRunsByGroup(ctx context.Context, tenantID, groupID string) ([]model.CollabRun, error) {
	return r.runs(ctx, `SELECT * FROM agent_collab_runs WHERE tenant_id=$1 AND group_id=$2 ORDER BY created_at,id`, tenantID, groupID)
}

func (r *CollabRepository) runs(ctx context.Context, sql, tenantID, id string) ([]model.CollabRun, error) {
	rows, err := r.db.Query(ctx, sql, tenantID, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.CollabRun])
}

// QueueFollowup 将已投递的追问与对应的排队状态同时保存。
func (r *CollabRepository) QueueFollowup(ctx context.Context, v model.CollabRun, m model.CollabMessage) (model.CollabRun, model.CollabMessage, error) {
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var err error
		m, err = insertCollabMessage(ctx, tx, m)
		if err != nil {
			return err
		}
		v, err = updateCollabRun(ctx, tx, v)
		return err
	})
	return v, m, err
}

func (r *CollabRepository) CreateMessage(ctx context.Context, m model.CollabMessage) (model.CollabMessage, error) {
	return insertCollabMessage(ctx, r.db, m)
}

func insertCollabMessage(ctx context.Context, q collabQuerier, m model.CollabMessage) (model.CollabMessage, error) {
	rows, err := q.Query(ctx, `INSERT INTO agent_collab_messages (id,tenant_id,parent_session_id,group_id,from_member,to_member,content,consumed)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *`, m.ID, m.TenantID, m.ParentSessionID, m.GroupID, m.FromMember, m.ToMember, m.Content, m.Consumed)
	if err != nil {
		return model.CollabMessage{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.CollabMessage])
}

func (r *CollabRepository) ListMessagesByGroup(ctx context.Context, tenantID, groupID string) ([]model.CollabMessage, error) {
	return r.messages(ctx, `SELECT * FROM agent_collab_messages WHERE tenant_id=$1 AND group_id=$2 ORDER BY created_at,id`, tenantID, groupID)
}

func (r *CollabRepository) ListMessagesBySession(ctx context.Context, tenantID, sessionID string) ([]model.CollabMessage, error) {
	return r.messages(ctx, `SELECT * FROM agent_collab_messages WHERE tenant_id=$1 AND parent_session_id=$2 ORDER BY created_at,id`, tenantID, sessionID)
}

// ConsumeMessages 原子领取未读消息，按投递时间返回。
func (r *CollabRepository) ConsumeMessages(ctx context.Context, tenantID, groupID, toMember string) ([]model.CollabMessage, error) {
	msgs, err := r.messages(ctx, `UPDATE agent_collab_messages SET consumed=true WHERE tenant_id=$1 AND group_id=$2 AND to_member=$3 AND NOT consumed RETURNING *`, tenantID, groupID, toMember)
	slices.SortFunc(msgs, func(a, b model.CollabMessage) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return msgs, err
}

func (r *CollabRepository) messages(ctx context.Context, sql string, args ...any) ([]model.CollabMessage, error) {
	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.CollabMessage])
}
