package repository

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

const chunkColumns = `id, tenant_id, kb_id, doc_id, parent_chunk_id, chunk_type, chunk_index,
 content, heading_path, page_num, start_offset, end_offset, visibility, owner_user_id, metadata,
 token_count, created_at, updated_at`

type ChunkRepository struct {
	pool *pgxpool.Pool
}

func NewChunkRepository(pool *pgxpool.Pool) *ChunkRepository {
	return &ChunkRepository{pool: pool}
}

func (r *ChunkRepository) List(ctx context.Context, tenantID, docID, chunkType string) ([]model.DocumentChunk, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+chunkColumns+` FROM document_chunks
  WHERE tenant_id=$1 AND doc_id=$2 AND ($3='all' OR chunk_type=$3)
  ORDER BY start_offset, chunk_type DESC, chunk_index`, tenantID, docID, chunkType)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByNameLax[model.DocumentChunk])
}

func (r *ChunkRepository) ParentPages(ctx context.Context, tenantID, docID string, start, end int) ([]model.DocumentChunk, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+chunkColumns+` FROM document_chunks
 WHERE tenant_id=$1 AND doc_id=$2 AND chunk_type='parent' AND page_num >= $3 AND page_num <= $4
 ORDER BY start_offset, chunk_index`, tenantID, docID, start, end)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByNameLax[model.DocumentChunk])
}

func (r *ChunkRepository) GetVisible(ctx context.Context, tenantID, userID, id string) (model.DocumentChunk, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+chunkColumns+` FROM document_chunks
  WHERE tenant_id=$1 AND id=$2 AND (visibility='tenant' OR owner_user_id=$3)`, tenantID, id, userID)
	if err != nil {
		return model.DocumentChunk{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByNameLax[model.DocumentChunk])
}

func (r *ChunkRepository) UpdateContent(ctx context.Context, tenantID, userID, id, content string, vector pgvector.Vector) (model.DocumentChunk, error) {
	return updateChunkContent(ctx, r.pool, tenantID, userID, id, content, vector)
}

func updateChunkContent(ctx context.Context, db DBTX, tenantID, userID, id, content string, vector pgvector.Vector) (model.DocumentChunk, error) {
	rows, err := db.Query(ctx, `UPDATE document_chunks SET content=$4, tsv=to_tsvector('simple',$5),
  embedding=$6, token_count=$7, updated_at=NOW(), metadata=metadata || '{"content_edited":true}'::jsonb
  WHERE tenant_id=$1 AND id=$2 AND (visibility='tenant' OR owner_user_id=$3)
  RETURNING `+chunkColumns, tenantID, id, userID, content, textutil.SearchText(content), vector, textutil.EstimateTokens(content))
	if err != nil {
		return model.DocumentChunk{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByNameLax[model.DocumentChunk])
}

func (r *ChunkRepository) UpdateParent(ctx context.Context, doc model.Document, parent model.DocumentChunk,
	userID, content string, vector pgvector.Vector, children []model.DocumentChunk) (model.DocumentChunk, error) {
	var updated model.DocumentChunk
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		// 检查文档版本，并与覆盖重传、删除和入库发布使用相同的写入顺序。
		result, err := tx.Exec(ctx, `UPDATE documents SET updated_at=NOW() WHERE tenant_id=$1 AND id=$2 AND version=$3 AND status='ready'`,
			doc.TenantID, doc.ID, doc.Version)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		updated, err = updateChunkContent(ctx, tx, doc.TenantID, userID, parent.ID, content, vector)
		if err != nil {
			return err
		}
		deleted, err := tx.Exec(ctx, `DELETE FROM document_chunks WHERE tenant_id=$1 AND parent_chunk_id=$2 AND doc_id=$3`,
			doc.TenantID, parent.ID, doc.ID)
		if err != nil {
			return err
		}
		if err := insertChunks(ctx, tx, doc.Filename, children); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE documents SET child_chunk_count=child_chunk_count+$3
			WHERE tenant_id=$1 AND id=$2`, doc.TenantID, doc.ID, int64(len(children))-deleted.RowsAffected())
		return err
	})
	return updated, err
}

func (r *ChunkRepository) Parents(ctx context.Context, tenantID, userID string, kbIDs, ids []string) ([]model.DocumentChunk, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+chunkColumns+` FROM document_chunks
  WHERE id = ANY($1) AND tenant_id=$2 AND kb_id=ANY($3) AND chunk_type='parent'
  AND (visibility='tenant' OR owner_user_id=$4)`, ids, tenantID, kbIDs, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByNameLax[model.DocumentChunk])
}

type ChunkHit struct {
	ID            string  `json:"chunk_id" db:"id"`
	KBID          string  `json:"kb_id" db:"kb_id"`
	DocID         string  `json:"doc_id" db:"doc_id"`
	ParentChunkID string  `json:"parent_chunk_id" db:"parent_chunk_id"`
	Content       string  `json:"content" db:"content"`
	StartOffset   int     `json:"start_offset" db:"start_offset"`
	EndOffset     int     `json:"end_offset" db:"end_offset"`
	Edited        bool    `json:"-" db:"edited"`
	EditedStart   *int    `json:"-" db:"edited_start"`
	EditedEnd     *int    `json:"-" db:"edited_end"`
	Score         float64 `json:"score" db:"score"`
}

const hitFields = `id, kb_id, doc_id, parent_chunk_id, content, start_offset, end_offset,
 COALESCE((metadata->>'content_edited')::boolean, false) AS edited,
 (metadata->>'edited_start')::int AS edited_start, (metadata->>'edited_end')::int AS edited_end`
const recallScope = ` WHERE tenant_id = $1 AND kb_id = ANY($2) AND chunk_type = 'child'
 AND (visibility = 'tenant' OR owner_user_id = $3)`

func (r *ChunkRepository) VectorSearch(ctx context.Context, tenantID string, kbIDs []string, userID string, vector pgvector.Vector, limit int) ([]ChunkHit, error) {
	return r.search(ctx, `SELECT * FROM (SELECT `+hitFields+`, 1 - (embedding <=> $4) AS score FROM document_chunks`+recallScope+
		` AND embedding IS NOT NULL AND (embedding <=> $4) < 'NaN'::float8 ORDER BY embedding <=> $4 LIMIT $5) AS hits
		ORDER BY score DESC, id`,
		tenantID, kbIDs, userID, vector, limit)
}

func (r *ChunkRepository) KeywordSearch(ctx context.Context, tenantID string, kbIDs []string, userID, query string, limit int) ([]ChunkHit, error) {
	return r.search(ctx, `SELECT `+hitFields+`, ts_rank_cd(tsv, plainto_tsquery('simple',$4))::float8 AS score
  FROM document_chunks`+recallScope+` AND tsv @@ plainto_tsquery('simple',$4) ORDER BY score DESC, id LIMIT $5`,
		tenantID, kbIDs, userID, query, limit)
}

func (r *ChunkRepository) search(ctx context.Context, sql string, args ...any) ([]ChunkHit, error) {
	rows, err := r.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[ChunkHit])
}

func insertChunks(ctx context.Context, tx pgx.Tx, filename string, chunks []model.DocumentChunk) error {
	// 写入时读取知识库的当前可见范围，避免使用解析阶段读取的设置。
	const query = `INSERT INTO document_chunks (
  id, tenant_id, kb_id, doc_id, parent_chunk_id, chunk_type, chunk_index, content, heading_path, page_num,
  start_offset, end_offset, visibility, owner_user_id, metadata, tsv, embedding, token_count)
  SELECT $1::text, tenant_id, id, $4::text, $5::text, $6::text, $7::int, $8::text, $9::text, $10::int,
  $11::int, $12::int, visibility, owner_user_id, jsonb_build_object('tenant_id',tenant_id,'kb_id',id,
   'visibility',visibility,'owner_user_id',owner_user_id,'doc_name',$13::text) || $17::jsonb,
  to_tsvector('simple',$14), $15::vector, $16::int
  FROM knowledge_bases WHERE tenant_id=$2 AND id=$3`
	batch := &pgx.Batch{}
	for _, chunk := range chunks {
		metadata := chunk.Metadata
		if metadata == nil {
			metadata = json.RawMessage("{}")
		}
		batch.Queue(query, chunk.ID, chunk.TenantID, chunk.KBID, chunk.DocID, chunk.ParentChunkID,
			chunk.ChunkType, chunk.ChunkIndex, chunk.Content, chunk.HeadingPath, chunk.PageNum, chunk.StartOffset,
			chunk.EndOffset, filename, textutil.SearchText(chunk.Content), chunk.Embedding, chunk.TokenCount, metadata).
			Exec(func(result pgconn.CommandTag) error {
				if result.RowsAffected() != 1 {
					return fmt.Errorf("分片所属知识库已删除")
				}
				return nil
			})
	}
	return tx.SendBatch(ctx, batch).Close()
}
