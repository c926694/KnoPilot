package repository

import (
	"context"
	"errors"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrVersionConflict = errors.New("页面版本冲突，请重新读取页面")
var ErrSlugConflict = errors.New("页面 slug 已存在")

type WikiRepository struct {
	db   DBTX
	pool *pgxpool.Pool
}

func NewWikiRepository(pool *pgxpool.Pool) *WikiRepository {
	return &WikiRepository{db: pool, pool: pool}
}

// 页面与快照共用事务，巡检生成的问题单也按批次提交。
func (r *WikiRepository) InTransaction(ctx context.Context, fn func(*WikiRepository) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error { return fn(&WikiRepository{db: tx}) })
}
func wikiOne[T any](rows pgx.Rows, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
}
func wikiMany[T any](rows pgx.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[T])
}
func (r *WikiRepository) CreatePage(ctx context.Context, p model.WikiPage) (model.WikiPage, error) {
	page, err := wikiOne[model.WikiPage](r.db.Query(ctx, `INSERT INTO wiki_pages
 (id,tenant_id,kb_id,slug,title,page_type,folder_path,status,summary,content,source_doc_ids,outbound_links,created_by,updated_by)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)
 ON CONFLICT (tenant_id,kb_id,slug) DO NOTHING RETURNING *`, p.ID, p.TenantID, p.KBID, p.Slug, p.Title, p.PageType, p.FolderPath, p.Status, p.Summary, p.Content, p.SourceDocIDs, p.OutboundLinks, p.CreatedBy))
	if errors.Is(err, pgx.ErrNoRows) {
		return page, ErrSlugConflict
	}
	return page, err
}
func (r *WikiRepository) GetPageBySlug(ctx context.Context, tenant, kb, slug string) (model.WikiPage, error) {
	return wikiOne[model.WikiPage](r.db.Query(ctx, `SELECT * FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 AND slug=$3`, tenant, kb, slug))
}
func (r *WikiRepository) GetPageByID(ctx context.Context, tenant, kb, id string) (model.WikiPage, error) {
	return wikiOne[model.WikiPage](r.db.Query(ctx, `SELECT * FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 AND id=$3`, tenant, kb, id))
}

type WikiPageFilter struct {
	FolderPath string `form:"folder_path" json:"folder_path"`
	PageType   string `form:"page_type" json:"page_type"`
	Status     string `form:"status" json:"status"`
	Query      string `form:"query" json:"query"`
	Page       int    `form:"page"`
	PageSize   int    `form:"page_size"`
}

func (r *WikiRepository) ListPages(ctx context.Context, tenant, kb string, f WikiPageFilter) ([]model.WikiPage, int, error) {
	const filter = ` FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 AND ($3='' OR folder_path=$3)
 AND ($4='' OR page_type=$4) AND ($5='' OR status=$5)
 AND ($6='' OR strpos(lower(concat_ws(' ',slug,title,summary,content)),lower($6))>0)`
	args := []any{tenant, kb, f.FolderPath, f.PageType, f.Status, f.Query}
	var total int
	if err := r.db.QueryRow(ctx, `SELECT count(*)`+filter, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	size := min(f.PageSize, 200)
	if size <= 0 {
		size = 50
	}
	pages, err := wikiMany[model.WikiPage](r.db.Query(ctx, `SELECT *`+filter+` ORDER BY updated_at DESC,id LIMIT $7 OFFSET $8`, append(args, size, (max(f.Page, 1)-1)*size)...))
	return pages, total, err
}

// 全库图谱与巡检需要覆盖所有页面。
func (r *WikiRepository) AllPages(ctx context.Context, tenant, kb string) ([]model.WikiPage, error) {
	return wikiMany[model.WikiPage](r.db.Query(ctx, `SELECT * FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 ORDER BY slug`, tenant, kb))
}
func (r *WikiRepository) UpdatePageWithVersion(ctx context.Context, p model.WikiPage, expected int) (model.WikiPage, error) {
	page, err := wikiOne[model.WikiPage](r.db.Query(ctx, `UPDATE wiki_pages SET title=$4,page_type=$5,folder_path=$6,status=$7,summary=$8,
 content=$9,source_doc_ids=$10,outbound_links=$11,updated_by=$12,version=version+1,updated_at=now()
 WHERE id=$1 AND tenant_id=$2 AND version=$3 AND kb_id=$13 RETURNING *`, p.ID, p.TenantID, expected, p.Title, p.PageType, p.FolderPath, p.Status, p.Summary, p.Content, p.SourceDocIDs, p.OutboundLinks, p.UpdatedBy, p.KBID))
	if errors.Is(err, pgx.ErrNoRows) {
		return page, ErrVersionConflict
	}
	return page, err
}
func (r *WikiRepository) DeletePage(ctx context.Context, tenant, kb, slug string) error {
	return r.InTransaction(ctx, func(tx *WikiRepository) error {
		var id string
		if err := tx.db.QueryRow(ctx, `DELETE FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 AND slug=$3 RETURNING id`, tenant, kb, slug).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.db.Exec(ctx, `DELETE FROM wiki_revisions WHERE tenant_id=$1 AND kb_id=$2 AND page_id=$3`, tenant, kb, id); err != nil {
			return err
		}
		_, err := tx.db.Exec(ctx, `DELETE FROM wiki_issues WHERE tenant_id=$1 AND kb_id=$2 AND page_id=$3`, tenant, kb, id)
		return err
	})
}

type WikiBacklink struct {
	ID       string `json:"id"`
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	PageType string `json:"page_type" db:"page_type"`
}

func (r *WikiRepository) ListBacklinks(ctx context.Context, tenant, kb, slug string) ([]WikiBacklink, error) {
	return wikiMany[WikiBacklink](r.db.Query(ctx, `SELECT id,slug,title,page_type FROM wiki_pages WHERE tenant_id=$1 AND kb_id=$2 AND outbound_links @> jsonb_build_array($3::text) ORDER BY slug`, tenant, kb, slug))
}
func (r *WikiRepository) CreateRevision(ctx context.Context, v model.WikiRevision) error {
	_, err := r.db.Exec(ctx, `INSERT INTO wiki_revisions (id,tenant_id,kb_id,page_id,version,title,content,change_summary,editor_id,editor_name)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, v.ID, v.TenantID, v.KBID, v.PageID, v.Version, v.Title, v.Content, v.ChangeSummary, v.EditorID, v.EditorName)
	return err
}
func (r *WikiRepository) ListRevisions(ctx context.Context, tenant, kb, page string) ([]model.WikiRevision, error) {
	return wikiMany[model.WikiRevision](r.db.Query(ctx, `SELECT * FROM wiki_revisions WHERE tenant_id=$1 AND kb_id=$2 AND page_id=$3 ORDER BY version DESC`, tenant, kb, page))
}
func (r *WikiRepository) GetRevision(ctx context.Context, tenant, kb, page string, version int) (model.WikiRevision, error) {
	return wikiOne[model.WikiRevision](r.db.Query(ctx, `SELECT * FROM wiki_revisions WHERE tenant_id=$1 AND kb_id=$2 AND page_id=$3 AND version=$4`, tenant, kb, page, version))
}

func (r *WikiRepository) CreateIssue(ctx context.Context, i model.WikiIssue) (model.WikiIssue, error) {
	return wikiOne[model.WikiIssue](r.db.Query(ctx, `INSERT INTO wiki_issues (id,tenant_id,kb_id,page_id,page_slug,issue_type,severity,title,description,created_by)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING *`, i.ID, i.TenantID, i.KBID, i.PageID, i.PageSlug, i.IssueType, i.Severity, i.Title, i.Description, i.CreatedBy))
}
func (r *WikiRepository) ListIssues(ctx context.Context, tenant, kb, status string) ([]model.WikiIssue, error) {
	return wikiMany[model.WikiIssue](r.db.Query(ctx, `SELECT * FROM wiki_issues WHERE tenant_id=$1 AND kb_id=$2 AND ($3='' OR status=$3) ORDER BY updated_at DESC,id`, tenant, kb, status))
}
func (r *WikiRepository) GetIssue(ctx context.Context, tenant, kb, id string) (model.WikiIssue, error) {
	return wikiOne[model.WikiIssue](r.db.Query(ctx, `SELECT * FROM wiki_issues WHERE tenant_id=$1 AND kb_id=$2 AND id=$3`, tenant, kb, id))
}
func (r *WikiRepository) UpdateIssue(ctx context.Context, tenant, kb, id, note string) (model.WikiIssue, error) {
	return wikiOne[model.WikiIssue](r.db.Query(ctx, `UPDATE wiki_issues SET status='resolved',resolution_note=$4,updated_at=now() WHERE tenant_id=$1 AND kb_id=$2 AND id=$3 RETURNING *`, tenant, kb, id, note))
}

// 巡检问题使用专属 ID 前缀，保留人工问题和已处理记录。
func (r *WikiRepository) DeleteOpenAutoIssues(ctx context.Context, tenant, kb string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM wiki_issues WHERE tenant_id=$1 AND kb_id=$2 AND status='open' AND id LIKE 'lint:%'`, tenant, kb)
	return err
}

// 文档处理期间仍然存在，巡检需要包含所有处理状态。
func (r *WikiRepository) ExistingDocIDs(ctx context.Context, tenant, kb string, ids []string) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT id FROM documents WHERE tenant_id=$1 AND kb_id=$2 AND id=ANY($3)`, tenant, kb, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
