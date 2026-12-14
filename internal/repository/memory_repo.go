package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

const memoryColumns = `id, tenant_id, user_id, category, topic, content, source_session_id, confirmed,
 embedding, tsv::text AS tsv, created_at, updated_at`

type MemoryRepository struct{ db DBTX }

func NewMemoryRepository(db DBTX) *MemoryRepository { return &MemoryRepository{db: db} }

func (r *MemoryRepository) Create(ctx context.Context, m model.UserMemory) (model.UserMemory, error) {
	return r.one(ctx, `INSERT INTO user_memories
 (id, tenant_id, user_id, category, topic, content, source_session_id, confirmed, embedding, tsv)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,to_tsvector('simple',$10)) RETURNING `+memoryColumns,
		m.ID, m.TenantID, m.UserID, m.Category, m.Topic, m.Content, m.SourceSessionID, m.Confirmed,
		m.Embedding, textutil.SearchText(m.Topic+" "+m.Content))
}

func (r *MemoryRepository) InsertExtracted(ctx context.Context, m model.UserMemory) error {
	_, err := r.db.Exec(ctx, `INSERT INTO user_memories
 (id, tenant_id, user_id, category, topic, content, source_session_id, confirmed, embedding, tsv)
 SELECT $1,$2,$3,$4,$5,$6,$7,TRUE,$8,to_tsvector('simple',$9)
 WHERE NOT EXISTS (SELECT 1 FROM user_memories WHERE tenant_id=$2 AND user_id=$3 AND lower(content)=lower($6))
 ON CONFLICT (id) DO NOTHING`,
		m.ID, m.TenantID, m.UserID, m.Category, m.Topic, m.Content, m.SourceSessionID,
		m.Embedding, textutil.SearchText(m.Topic+" "+m.Content))
	return err
}

func (r *MemoryRepository) HasContent(ctx context.Context, tenantID, userID, content string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (
 SELECT 1 FROM user_memories WHERE tenant_id=$1 AND user_id=$2 AND lower(content)=lower($3)
 )`, tenantID, userID, content).Scan(&exists)
	return exists, err
}

func (r *MemoryRepository) Get(ctx context.Context, tenantID, userID, id string) (model.UserMemory, error) {
	return r.one(ctx, `SELECT `+memoryColumns+` FROM user_memories WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
}

func (r *MemoryRepository) Update(ctx context.Context, m model.UserMemory) (model.UserMemory, error) {
	return r.one(ctx, `UPDATE user_memories SET category=$4, topic=$5, content=$6, confirmed=$7, embedding=$8,
 tsv=to_tsvector('simple',$9), updated_at=NOW() WHERE tenant_id=$1 AND user_id=$2 AND id=$3 RETURNING `+memoryColumns,
		m.TenantID, m.UserID, m.ID, m.Category, m.Topic, m.Content, m.Confirmed,
		m.Embedding, textutil.SearchText(m.Topic+" "+m.Content))
}

func (r *MemoryRepository) Delete(ctx context.Context, tenantID, userID, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM user_memories WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, tenantID, userID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func (r *MemoryRepository) List(ctx context.Context, tenantID, userID, category, query string) ([]model.UserMemory, error) {
	return r.list(ctx, `SELECT `+memoryColumns+` FROM user_memories
 WHERE tenant_id=$1 AND user_id=$2 AND ($3='' OR category=$3)
 AND ($4='' OR strpos(lower(topic || ' ' || content),lower($4))>0 OR tsv @@ plainto_tsquery('simple',$5))
 ORDER BY updated_at DESC,id`, tenantID, userID, category, query, textutil.SearchText(query))
}

func (r *MemoryRepository) VectorSearch(ctx context.Context, tenantID, userID string, vector pgvector.Vector, limit int) ([]model.UserMemory, error) {
	return r.list(ctx, `SELECT `+memoryColumns+` FROM user_memories
 WHERE tenant_id=$1 AND user_id=$2 AND confirmed AND embedding IS NOT NULL AND embedding <=> $3 < 0.85
 ORDER BY embedding <=> $3, id LIMIT $4`, tenantID, userID, vector, limit)
}

func (r *MemoryRepository) KeywordSearch(ctx context.Context, tenantID, userID, query string, limit int) ([]model.UserMemory, error) {
	return r.list(ctx, `SELECT `+memoryColumns+` FROM user_memories
 WHERE tenant_id=$1 AND user_id=$2 AND confirmed
 AND (tsv @@ plainto_tsquery('simple',$4) OR strpos(lower(topic || ' ' || content),lower($3))>0)
 ORDER BY ts_rank_cd(tsv,plainto_tsquery('simple',$4)) DESC, updated_at DESC,id LIMIT $5`,
		tenantID, userID, query, textutil.SearchText(query), limit)
}

func (r *MemoryRepository) list(ctx context.Context, sql string, args ...any) ([]model.UserMemory, error) {
	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.UserMemory])
}

func (r *MemoryRepository) one(ctx context.Context, sql string, args ...any) (model.UserMemory, error) {
	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return model.UserMemory{}, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByName[model.UserMemory])
}
