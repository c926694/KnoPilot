package wiki

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalid         = errors.New("Wiki 参数无效")
	ErrForbidden       = errors.New("没有知识库写入权限")
	ErrVersionConflict = repository.ErrVersionConflict
)

type Service struct {
	wikiRepo *repository.WikiRepository
	kbRepo   *repository.KnowledgeBaseRepository
	docRepo  *repository.DocumentRepository
	userRepo *repository.UserRepository
}

func NewService(w *repository.WikiRepository, k *repository.KnowledgeBaseRepository, d *repository.DocumentRepository, u *repository.UserRepository) *Service {
	return &Service{w, k, d, u}
}

type Scope struct{ TenantID, UserID, KBID string }

// 读取身份来自认证上下文，写入时查询当前用户角色与编辑人名称。
func (s *Service) visible(ctx context.Context, a Scope) error {
	_, err := s.kbRepo.GetVisible(ctx, a.TenantID, a.UserID, a.KBID)
	return err
}
func (s *Service) editor(ctx context.Context, a Scope) (model.User, error) {
	kb, err := s.kbRepo.GetVisible(ctx, a.TenantID, a.UserID, a.KBID)
	if err != nil {
		return model.User{}, err
	}
	u, err := s.userRepo.Get(ctx, a.TenantID, a.UserID)
	if err != nil {
		return model.User{}, err
	}
	if kb.OwnerUserID != u.ID && u.Role != model.RoleAdmin {
		return model.User{}, ErrForbidden
	}
	return u, nil
}
func (s *Service) ListPages(ctx context.Context, a Scope, f repository.WikiPageFilter) ([]model.WikiPage, int, error) {
	if err := s.visible(ctx, a); err != nil {
		return nil, 0, err
	}
	if f.FolderPath != "" {
		f.FolderPath = NormalizeFolderPath(f.FolderPath)
		if f.FolderPath == "" {
			return nil, 0, ErrInvalid
		}
	}
	return s.wikiRepo.ListPages(ctx, a.TenantID, a.KBID, f)
}

type SourceDoc struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Summary  string `json:"summary"`
}
type PageDetail struct {
	Page       model.WikiPage            `json:"page"`
	Backlinks  []repository.WikiBacklink `json:"backlinks"`
	SourceDocs []SourceDoc               `json:"source_docs"`
}

func (s *Service) GetPageDetail(ctx context.Context, a Scope, slug string) (PageDetail, error) {
	var d PageDetail
	if err := s.visible(ctx, a); err != nil {
		return d, err
	}
	p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
	if err != nil {
		return d, err
	}
	d.Page = p
	d.Backlinks, err = s.wikiRepo.ListBacklinks(ctx, a.TenantID, a.KBID, p.Slug)
	if err != nil {
		return d, err
	}
	d.SourceDocs = []SourceDoc{}
	if len(p.SourceDocIDs) > 0 {
		docs, err := s.docRepo.ListByIDs(ctx, a.TenantID, p.SourceDocIDs)
		if err != nil {
			return d, err
		}
		for _, doc := range docs {
			if doc.KBID == a.KBID {
				d.SourceDocs = append(d.SourceDocs, SourceDoc{doc.ID, doc.Filename, doc.Summary})
			}
		}
	}
	return d, nil
}

// 指针区分省略字段与主动清空内容。
type PageInput struct {
	Slug            string   `json:"slug"`
	Title           *string  `json:"title"`
	Content         *string  `json:"content"`
	PageType        *string  `json:"page_type"`
	FolderPath      *string  `json:"folder_path"`
	Status          *string  `json:"status"`
	Summary         *string  `json:"summary"`
	SourceDocIDs    []string `json:"source_doc_ids"`
	ChangeSummary   string   `json:"change_summary"`
	ExpectedVersion int      `json:"expected_version"`
}

func (s *Service) CreatePage(ctx context.Context, a Scope, in PageInput) (model.WikiPage, error) {
	user, err := s.editor(ctx, a)
	if err != nil {
		return model.WikiPage{}, err
	}
	return s.create(ctx, a, user, in)
}
func (s *Service) create(ctx context.Context, a Scope, user model.User, in PageInput) (model.WikiPage, error) {
	p := model.WikiPage{ID: uuid.NewString(), TenantID: a.TenantID, KBID: a.KBID, CreatedBy: user.ID, Slug: NormalizeSlug(in.Slug), PageType: "concept", Status: "published", SourceDocIDs: []string{}}
	if p.Slug == "" {
		return model.WikiPage{}, fmt.Errorf("%w: slug", ErrInvalid)
	}
	return s.save(ctx, p, user, in)
}
func (s *Service) UpdatePage(ctx context.Context, a Scope, slug string, in PageInput) (model.WikiPage, error) {
	if in.ExpectedVersion < 1 {
		return model.WikiPage{}, fmt.Errorf("%w: expected_version", ErrInvalid)
	}
	return s.edit(ctx, a, slug, in, false)
}

// Agent 写入使用读取时的版本，数据库更新仍然检查版本号。
func (s *Service) WritePage(ctx context.Context, a Scope, in PageInput) (model.WikiPage, error) {
	return s.edit(ctx, a, in.Slug, in, true)
}
func (s *Service) edit(ctx context.Context, a Scope, slug string, in PageInput, upsert bool) (model.WikiPage, error) {
	user, err := s.editor(ctx, a)
	if err != nil {
		return model.WikiPage{}, err
	}
	p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
	if upsert && errors.Is(err, pgx.ErrNoRows) {
		return s.create(ctx, a, user, in)
	}
	if err != nil {
		return model.WikiPage{}, err
	}
	if !upsert && p.Version != in.ExpectedVersion {
		return model.WikiPage{}, ErrVersionConflict
	}
	return s.save(ctx, p, user, in)
}

// 将编辑字段合并到当前页面，省略的元数据保持原值。
func (in PageInput) apply(p *model.WikiPage) error {
	if in.Title != nil {
		p.Title = strings.TrimSpace(*in.Title)
	}
	if p.Title == "" {
		return fmt.Errorf("%w: title", ErrInvalid)
	}
	if in.Content != nil {
		p.Content = *in.Content
	}
	if in.Summary != nil {
		p.Summary = *in.Summary
	}
	if in.SourceDocIDs != nil {
		p.SourceDocIDs = in.SourceDocIDs
	}
	if in.PageType != nil {
		if !slices.Contains([]string{"summary", "entity", "concept", "synthesis", "comparison", "index"}, *in.PageType) {
			return fmt.Errorf("%w: page_type", ErrInvalid)
		}
		p.PageType = *in.PageType
	}
	if in.Status != nil {
		if *in.Status != "draft" && *in.Status != "published" {
			return fmt.Errorf("%w: status", ErrInvalid)
		}
		p.Status = *in.Status
	}
	if in.FolderPath != nil {
		p.FolderPath = NormalizeFolderPath(*in.FolderPath)
		if p.FolderPath == "" && *in.FolderPath != "" {
			return fmt.Errorf("%w: folder_path", ErrInvalid)
		}
	}
	return nil
}

// 页面写入和历史快照必须同时成功。
func (s *Service) save(ctx context.Context, p model.WikiPage, user model.User, in PageInput) (model.WikiPage, error) {
	if err := in.apply(&p); err != nil {
		return model.WikiPage{}, err
	}
	p.OutboundLinks = ExtractWikiLinks(p.Content)
	p.UpdatedBy = user.ID
	var saved model.WikiPage
	err := s.wikiRepo.InTransaction(ctx, func(tx *repository.WikiRepository) error {
		var err error
		if p.Version == 0 {
			saved, err = tx.CreatePage(ctx, p)
		} else {
			saved, err = tx.UpdatePageWithVersion(ctx, p, p.Version)
		}
		if err != nil {
			return err
		}
		return tx.CreateRevision(ctx, model.WikiRevision{ID: uuid.NewString(), TenantID: p.TenantID, KBID: p.KBID, PageID: p.ID, Version: saved.Version, Title: p.Title, Content: p.Content, EditorID: user.ID, EditorName: user.Username, ChangeSummary: in.ChangeSummary})
	})
	return saved, err
}
func (s *Service) DeletePage(ctx context.Context, a Scope, slug string) error {
	if _, err := s.editor(ctx, a); err != nil {
		return err
	}
	return s.wikiRepo.DeletePage(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
}
func (s *Service) ReplaceText(ctx context.Context, a Scope, slug, oldText, newText string, expected int) (model.WikiPage, error) {
	user, err := s.editor(ctx, a)
	if err != nil {
		return model.WikiPage{}, err
	}
	p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
	if err != nil {
		return model.WikiPage{}, err
	}
	if p.Version != expected {
		return model.WikiPage{}, ErrVersionConflict
	}
	// 首次与末次位置相同才能排除重叠匹配。
	pos := strings.Index(p.Content, oldText)
	if oldText == "" || pos < 0 || pos != strings.LastIndex(p.Content, oldText) {
		return model.WikiPage{}, fmt.Errorf("%w: old_text 必须恰好出现一次", ErrInvalid)
	}
	p.Content = p.Content[:pos] + newText + p.Content[pos+len(oldText):]
	return s.save(ctx, p, user, PageInput{ChangeSummary: "替换正文片段"})
}
func (s *Service) ListRevisions(ctx context.Context, a Scope, slug string) ([]model.WikiRevision, error) {
	if err := s.visible(ctx, a); err != nil {
		return nil, err
	}
	p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
	if err != nil {
		return nil, err
	}
	return s.wikiRepo.ListRevisions(ctx, a.TenantID, a.KBID, p.ID)
}
func (s *Service) RollbackPage(ctx context.Context, a Scope, slug string, version, expected int) (model.WikiPage, error) {
	user, err := s.editor(ctx, a)
	if err != nil {
		return model.WikiPage{}, err
	}
	p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(slug))
	if err != nil {
		return model.WikiPage{}, err
	}
	if expected != 0 && expected != p.Version {
		return model.WikiPage{}, ErrVersionConflict
	}
	v, err := s.wikiRepo.GetRevision(ctx, a.TenantID, a.KBID, p.ID, version)
	if err != nil {
		return model.WikiPage{}, err
	}
	p.Title, p.Content = v.Title, v.Content
	return s.save(ctx, p, user, PageInput{ChangeSummary: fmt.Sprintf("恢复版本 %d", version)})
}

type Node struct {
	repository.WikiBacklink
	FolderPath string `json:"folder_path"`
	Status     string `json:"status"`
}
type Edge struct {
	SourceSlug string `json:"source_slug"`
	TargetSlug string `json:"target_slug"`
	Broken     bool   `json:"broken"`
}
type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

func pageIndex(pages []model.WikiPage) map[string]bool {
	index := make(map[string]bool, len(pages))
	for _, p := range pages {
		index[p.Slug] = true
	}
	return index
}
func (s *Service) Graph(ctx context.Context, a Scope) (Graph, error) {
	if err := s.visible(ctx, a); err != nil {
		return Graph{}, err
	}
	pages, err := s.wikiRepo.AllPages(ctx, a.TenantID, a.KBID)
	if err != nil {
		return Graph{}, err
	}
	index := pageIndex(pages)
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	for _, p := range pages {
		g.Nodes = append(g.Nodes, Node{repository.WikiBacklink{ID: p.ID, Slug: p.Slug, Title: p.Title, PageType: p.PageType}, p.FolderPath, p.Status})
		for _, target := range p.OutboundLinks {
			g.Edges = append(g.Edges, Edge{p.Slug, target, !index[target]})
		}
	}
	return g, nil
}

type IssueInput struct {
	PageSlug    string `json:"page_slug"`
	IssueType   string `json:"issue_type"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

func (s *Service) CreateIssue(ctx context.Context, a Scope, in IssueInput) (model.WikiIssue, error) {
	if _, err := s.editor(ctx, a); err != nil {
		return model.WikiIssue{}, err
	}
	if !slices.Contains([]string{"broken_link", "outdated", "contradiction", "missing_source", "todo"}, in.IssueType) || !slices.Contains([]string{"low", "medium", "high"}, in.Severity) || strings.TrimSpace(in.Title) == "" {
		return model.WikiIssue{}, ErrInvalid
	}
	issue := model.WikiIssue{ID: uuid.NewString(), TenantID: a.TenantID, KBID: a.KBID, CreatedBy: a.UserID, IssueType: in.IssueType, Severity: in.Severity, Title: in.Title, Description: in.Description}
	if in.PageSlug != "" {
		p, err := s.wikiRepo.GetPageBySlug(ctx, a.TenantID, a.KBID, NormalizeSlug(in.PageSlug))
		if err != nil {
			return model.WikiIssue{}, err
		}
		issue.PageID, issue.PageSlug = p.ID, p.Slug
	}
	return s.wikiRepo.CreateIssue(ctx, issue)
}
func (s *Service) ListIssues(ctx context.Context, a Scope, status string) ([]model.WikiIssue, error) {
	if err := s.visible(ctx, a); err != nil {
		return nil, err
	}
	return s.wikiRepo.ListIssues(ctx, a.TenantID, a.KBID, status)
}
func (s *Service) ResolveIssue(ctx context.Context, a Scope, id, note string) (model.WikiIssue, error) {
	if _, err := s.editor(ctx, a); err != nil {
		return model.WikiIssue{}, err
	}
	return s.wikiRepo.UpdateIssue(ctx, a.TenantID, a.KBID, id, note)
}

type LintResult struct {
	Scanned int               `json:"scanned"`
	Counts  map[string]int    `json:"counts"`
	Issues  []model.WikiIssue `json:"issues"`
}

func (s *Service) Lint(ctx context.Context, a Scope) (LintResult, error) {
	if _, err := s.editor(ctx, a); err != nil {
		return LintResult{}, err
	}
	pages, err := s.wikiRepo.AllPages(ctx, a.TenantID, a.KBID)
	if err != nil {
		return LintResult{}, err
	}
	var ids []string
	for _, p := range pages {
		ids = append(ids, p.SourceDocIDs...)
	}
	existing, err := s.wikiRepo.ExistingDocIDs(ctx, a.TenantID, a.KBID, ids)
	if err != nil {
		return LintResult{}, err
	}
	issues := inspectPages(pages, existing, a.UserID)
	result := LintResult{Scanned: len(pages), Counts: map[string]int{"broken_link": 0, "todo": 0, "missing_source": 0}}
	err = s.wikiRepo.InTransaction(ctx, func(tx *repository.WikiRepository) error {
		if err := tx.DeleteOpenAutoIssues(ctx, a.TenantID, a.KBID); err != nil {
			return err
		}
		for _, i := range issues {
			if _, err := tx.CreateIssue(ctx, i); err != nil {
				return err
			}
			result.Counts[i.IssueType]++
		}
		return nil
	})
	if err != nil {
		return LintResult{}, err
	}
	result.Issues, err = s.wikiRepo.ListIssues(ctx, a.TenantID, a.KBID, "open")
	return result, err
}

// 使用全库页面与文档索引检查引用，每个缺失目标单独记录。
func inspectPages(pages []model.WikiPage, existing []string, user string) []model.WikiIssue {
	index := pageIndex(pages)
	docs := map[string]bool{}
	for _, id := range existing {
		docs[id] = true
	}
	var issues []model.WikiIssue
	for _, p := range pages {
		add := func(kind, title, description string) {
			issues = append(issues, model.WikiIssue{ID: "lint:" + uuid.NewString(), TenantID: p.TenantID, KBID: p.KBID, CreatedBy: user, PageID: p.ID, PageSlug: p.Slug, IssueType: kind, Severity: "medium", Title: title, Description: description})
		}
		for _, slug := range p.OutboundLinks {
			if !index[slug] {
				add("broken_link", "链接目标不存在："+slug, slug)
			}
		}
		if p.Status == "published" && utf8.RuneCountInString(strings.TrimSpace(p.Content)) < 10 {
			add("todo", "已发布页面需要补充正文", "正文少于 10 个字符")
		}
		for _, id := range p.SourceDocIDs {
			if !docs[id] {
				add("missing_source", "来源文档不存在："+id, id)
			}
		}
	}
	return issues
}
