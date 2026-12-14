package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/model"
)

const traceColumns = `id, tenant_id, user_id, session_id, message_id, query, final_answer, status, error_message,
 step_count, prompt_tokens, completion_tokens, total_tokens, duration_ms, created_at`
const spanColumns = `id, tenant_id, trace_id, session_id, seq, iteration, span_type, name, input_data, output_data,
 prompt_tokens, completion_tokens, duration_ms, status, error_message, created_at`

type TraceRepository struct{ db DBTX }

func NewTraceRepository(db DBTX) *TraceRepository { return &TraceRepository{db: db} }

func (r *TraceRepository) Create(ctx context.Context, a model.AgentTrace) error {
	_, err := r.db.Exec(ctx, `INSERT INTO agent_traces (id, tenant_id, user_id, session_id, query, created_at)
 VALUES ($1,$2,$3,$4,$5,$6)`, a.ID, a.TenantID, a.UserID, a.SessionID, a.Query, a.CreatedAt)
	return err
}

func (r *TraceRepository) Finish(ctx context.Context, a model.AgentTrace, spans []model.AgentTraceSpan) error {
	for _, s := range spans {
		_, err := r.db.Exec(ctx, `INSERT INTO agent_trace_spans (`+spanColumns+`)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
			s.ID, s.TenantID, s.TraceID, s.SessionID, s.Seq, s.Iteration, s.SpanType, s.Name,
			s.InputData, s.OutputData, s.PromptTokens, s.CompletionTokens, s.DurationMS, s.Status, s.ErrorMessage, s.CreatedAt)
		if err != nil {
			return err
		}
	}
	_, err := r.db.Exec(ctx, `UPDATE agent_traces SET message_id=$4, final_answer=$5, status=$6,
 error_message=$7, step_count=$8, prompt_tokens=$9, completion_tokens=$10, total_tokens=$11, duration_ms=$12
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, a.TenantID, a.UserID, a.ID, a.MessageID, a.FinalAnswer,
		a.Status, a.ErrorMessage, a.StepCount, a.PromptTokens, a.CompletionTokens, a.TotalTokens, a.DurationMS)
	return err
}

func (r *TraceRepository) List(ctx context.Context, tenantID, userID, sessionID string) ([]model.AgentTrace, error) {
	rows, err := r.db.Query(ctx, `SELECT `+traceColumns+` FROM agent_traces
 WHERE tenant_id=$1 AND user_id=$2 AND ($3='' OR session_id=$3) ORDER BY created_at DESC, id`, tenantID, userID, sessionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.AgentTrace])
}

func (r *TraceRepository) Get(ctx context.Context, tenantID, userID, id string) (model.AgentTrace, error) {
	rows, err := r.db.Query(ctx, `SELECT `+traceColumns+` FROM agent_traces
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
	if err != nil {
		return model.AgentTrace{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByName[model.AgentTrace])
}

func (r *TraceRepository) Spans(ctx context.Context, tenantID, traceID string) ([]model.AgentTraceSpan, error) {
	rows, err := r.db.Query(ctx, `SELECT `+spanColumns+` FROM agent_trace_spans
 WHERE tenant_id=$1 AND trace_id=$2 ORDER BY seq`, tenantID, traceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.AgentTraceSpan])
}
