package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/model"
)

func (r *DocumentRepository) ListReady(ctx context.Context, tenantID string, kbIDs []string, keyword string) ([]model.Document, error) {
	if len(kbIDs) == 0 {
		return []model.Document{}, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT `+documentColumns+` FROM documents
 WHERE tenant_id=$1 AND kb_id=ANY($2) AND status='ready' AND strpos(lower(filename),lower($3))>0
 ORDER BY filename, id`, tenantID, kbIDs, keyword)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.Document])
}

const documentColumns = `id, tenant_id, kb_id, uploader_user_id, filename, file_ext, mime_type,
 file_size, file_hash, storage_key, status, error_message, page_count, parent_chunk_count,
 child_chunk_count, summary, version, created_at, updated_at`

type DocumentRepository struct {
	pool *pgxpool.Pool
}

func NewDocumentRepository(pool *pgxpool.Pool) *DocumentRepository {
	return &DocumentRepository{pool: pool}
}

func (r *DocumentRepository) Get(ctx context.Context, tenantID, docID string) (model.Document, error) {
	return getDocument(ctx, r.pool, `SELECT `+documentColumns+` FROM documents
  WHERE tenant_id = $1 AND id = $2`, tenantID, docID)
}

func (r *DocumentRepository) GetByHash(ctx context.Context, tenantID, kbID, hash string) (model.Document, error) {
	return getDocument(ctx, r.pool, `SELECT `+documentColumns+` FROM documents
  WHERE tenant_id = $1 AND kb_id = $2 AND file_hash = $3`, tenantID, kbID, hash)
}

func (r *DocumentRepository) List(ctx context.Context, tenantID, kbID string) ([]model.Document, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+documentColumns+` FROM documents
  WHERE tenant_id = $1 AND kb_id = $2 ORDER BY created_at DESC, id`, tenantID, kbID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.Document])
}

func (r *DocumentRepository) ListByIDs(ctx context.Context, tenantID string, ids []string) ([]model.Document, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+documentColumns+` FROM documents
  WHERE id = ANY($1) AND tenant_id = $2 AND status = 'ready'`, ids, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[model.Document])
}

func (r *DocumentRepository) Insert(ctx context.Context, doc model.Document, actorID string) (model.Document, error) {
	return getDocument(ctx, r.pool, `INSERT INTO documents
  (id, tenant_id, kb_id, uploader_user_id, filename, file_ext, mime_type, file_size, file_hash, storage_key)
  SELECT $1::text, $2, $3, $4, $5::text, $6::text, $7::text, $8::bigint, $9::text, $10::text
  WHERE EXISTS (SELECT 1 FROM knowledge_bases WHERE tenant_id = $2 AND id = $3
   AND (visibility = 'tenant' OR owner_user_id = $4))
  ON CONFLICT (tenant_id, kb_id, file_hash) DO NOTHING RETURNING `+documentColumns,
		doc.ID, doc.TenantID, doc.KBID, actorID, doc.Filename, doc.FileExt, doc.MIMEType, doc.FileSize, doc.FileHash, doc.StorageKey)
}

func (r *DocumentRepository) Overwrite(ctx context.Context, previous, replacement model.Document) (model.Document, error) {
	var updated model.Document
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var err error
		updated, err = getDocument(ctx, tx, `UPDATE documents SET filename=$4, file_ext=$5, mime_type=$6,
   file_size=$7, storage_key=$8, version=version+1, status='pending', error_message='',
   page_count=1, parent_chunk_count=0, child_chunk_count=0, summary='', updated_at=NOW()
   WHERE tenant_id=$1 AND id=$2 AND version=$3 RETURNING `+documentColumns,
			previous.TenantID, previous.ID, previous.Version, replacement.Filename, replacement.FileExt,
			replacement.MIMEType, replacement.FileSize, replacement.StorageKey)
		if err != nil {
			return err
		}
		return deleteDocumentChunks(ctx, tx, previous.TenantID, previous.ID)
	})
	return updated, err
}

func (r *DocumentRepository) Retry(ctx context.Context, doc model.Document) (model.Document, error) {
	var updated model.Document
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var err error
		updated, err = getDocument(ctx, tx, `UPDATE documents SET status='pending', error_message='',
   page_count=1, parent_chunk_count=0, child_chunk_count=0, summary='', updated_at=NOW()
			WHERE tenant_id=$1 AND id=$2 AND version=$3 AND status='failed' RETURNING `+documentColumns,
			doc.TenantID, doc.ID, doc.Version)
		if err != nil {
			return err
		}
		return deleteDocumentChunks(ctx, tx, doc.TenantID, doc.ID)
	})
	return updated, err
}

func (r *DocumentRepository) Delete(ctx context.Context, doc model.Document) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		deleted, err := tx.Exec(ctx, `DELETE FROM documents WHERE tenant_id=$1 AND id=$2 AND version=$3`,
			doc.TenantID, doc.ID, doc.Version)
		if err != nil {
			return err
		}
		if deleted.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return deleteDocumentChunks(ctx, tx, doc.TenantID, doc.ID)
	})
}

func (r *DocumentRepository) Transition(ctx context.Context, tenantID, docID string, version int, from, to, message string) (model.Document, error) {
	return getDocument(ctx, r.pool, `UPDATE documents SET status=$5, error_message=$6, updated_at=NOW()
  WHERE tenant_id=$1 AND id=$2 AND version=$3 AND status=$4 RETURNING `+documentColumns,
		tenantID, docID, version, from, to, message)
}

func (r *DocumentRepository) Publish(ctx context.Context, doc model.Document, chunks []model.DocumentChunk) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE documents SET status='ready', error_message='', page_count=$4,
   parent_chunk_count=$5, child_chunk_count=$6, summary=$7, updated_at=NOW()
   WHERE tenant_id=$1 AND id=$2 AND version=$3 AND status='embedding'`,
			doc.TenantID, doc.ID, doc.Version, doc.PageCount, doc.ParentChunkCount, doc.ChildChunkCount, doc.Summary)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return insertChunks(ctx, tx, doc.Filename, chunks)
	})
}

func getDocument(ctx context.Context, db DBTX, query string, args ...any) (model.Document, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return model.Document{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[model.Document])
}

func deleteDocumentChunks(ctx context.Context, db DBTX, tenantID, docID string) error {
	_, err := db.Exec(ctx, `DELETE FROM document_chunks WHERE tenant_id=$1 AND doc_id=$2`, tenantID, docID)
	return err
}
