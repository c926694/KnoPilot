package repository

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/model"
)

const sessionColumns = `id, tenant_id, user_id, title, kb_ids, compaction_summary, compacted_until_msg_id, created_at, updated_at`
const messageColumns = `id, tenant_id, session_id, role, content, citations, agent_steps, trace_id,
 prompt_tokens, completion_tokens, created_at`

type ChatRepository struct{ db *pgxpool.Pool }

func NewChatRepository(db *pgxpool.Pool) *ChatRepository { return &ChatRepository{db: db} }

func (r *ChatRepository) Create(ctx context.Context, session model.ChatSession) (model.ChatSession, error) {
	return chatSession(ctx, r.db, `INSERT INTO chat_sessions (id, tenant_id, user_id, title, kb_ids)
 VALUES ($1,$2,$3,$4,$5) RETURNING `+sessionColumns,
		session.ID, session.TenantID, session.UserID, session.Title, session.KBIDs)
}

func (r *ChatRepository) Get(ctx context.Context, tenantID, userID, id string) (model.ChatSession, error) {
	return chatSession(ctx, r.db, `SELECT `+sessionColumns+` FROM chat_sessions WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
}

func (r *ChatRepository) List(ctx context.Context, tenantID, userID string) ([]model.ChatSession, error) {
	rows, err := r.db.Query(ctx, `SELECT `+sessionColumns+` FROM chat_sessions WHERE tenant_id=$1 AND user_id=$2 ORDER BY updated_at DESC, id`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.ChatSession])
}

func (r *ChatRepository) Update(ctx context.Context, tenantID, userID, id string, title *string, kbIDs *[]string) (model.ChatSession, error) {
	var knowledge json.RawMessage
	if kbIDs != nil {
		var err error
		knowledge, err = json.Marshal(*kbIDs)
		if err != nil {
			return model.ChatSession{}, err
		}
	}
	return chatSession(ctx, r.db, `UPDATE chat_sessions SET title=COALESCE($4, title), kb_ids=COALESCE($5, kb_ids), updated_at=NOW()
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3 RETURNING `+sessionColumns, tenantID, userID, id, title, knowledge)
}

func (r *ChatRepository) Delete(ctx context.Context, tenantID, userID, id string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM chat_sessions WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `DELETE FROM chat_messages WHERE tenant_id=$1 AND session_id=$2`, tenantID, id)
		return err
	})
}

func (r *ChatRepository) Messages(ctx context.Context, tenantID, sessionID string) ([]model.ChatMessage, error) {
	rows, err := r.db.Query(ctx, `SELECT `+messageColumns+` FROM chat_messages
 WHERE tenant_id=$1 AND session_id=$2 ORDER BY created_at, id`, tenantID, sessionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.ChatMessage])
}

func (r *ChatRepository) StartTurn(ctx context.Context, message model.ChatMessage, trace model.AgentTrace) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := touchSession(ctx, tx, trace); err != nil {
			return err
		}
		if err := writeMessage(ctx, tx, message); err != nil {
			return err
		}
		return NewTraceRepository(tx).Create(ctx, trace)
	})
}

func (r *ChatRepository) FinishTurn(ctx context.Context, message *model.ChatMessage, trace model.AgentTrace, spans []model.AgentTraceSpan) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if message != nil {
			if err := touchSession(ctx, tx, trace); err != nil {
				return err
			}
			if err := writeMessage(ctx, tx, *message); err != nil {
				return err
			}
		}
		return NewTraceRepository(tx).Finish(ctx, trace, spans)
	})
}

func (r *ChatRepository) Checkpoint(ctx context.Context, session model.ChatSession, summary, previousID, throughID string) error {
	_, err := r.db.Exec(ctx, `UPDATE chat_sessions SET compaction_summary=$4, compacted_until_msg_id=$5
 WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND compacted_until_msg_id=$6`,
		session.TenantID, session.UserID, session.ID, summary, throughID, previousID)
	return err
}

func chatSession(ctx context.Context, db DBTX, sql string, args ...any) (model.ChatSession, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return model.ChatSession{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByName[model.ChatSession])
}

func touchSession(ctx context.Context, db DBTX, trace model.AgentTrace) error {
	tag, err := db.Exec(ctx, `UPDATE chat_sessions SET updated_at=NOW() WHERE tenant_id=$1 AND user_id=$2 AND id=$3`,
		trace.TenantID, trace.UserID, trace.SessionID)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func writeMessage(ctx context.Context, db DBTX, m model.ChatMessage) error {
	_, err := db.Exec(ctx, `INSERT INTO chat_messages
 (id, tenant_id, session_id, role, content, citations, agent_steps, trace_id, prompt_tokens, completion_tokens)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, m.ID, m.TenantID, m.SessionID, m.Role, m.Content,
		m.Citations, m.AgentSteps, m.TraceID, m.PromptTokens, m.CompletionTokens)
	return err
}
