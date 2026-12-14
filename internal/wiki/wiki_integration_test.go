package wiki_test

import (
	"bytes"
	"context"
	"encoding/json"

	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/wiki"
	"github.com/chenpeng/knopilot/migrations"
)

func TestWikiLinks(t *testing.T) {
	got := wiki.ExtractWikiLinks("[[ ABC |标题]] [[中文/引擎_1-2]] [[abc]] [[../bad]] `[[ignored]]`\n\n    [[code]]")
	if !slices.Equal(got, []string{"abc", "中文/引擎_1-2"}) {
		t.Fatal(got)
	}
	for _, s := range []string{"/x", "x/", "x//y", "../x", "a/../b"} {
		if wiki.NormalizeSlug(s) != "" || wiki.NormalizeFolderPath(s) != "" {
			t.Fatal(s)
		}
	}
	if wiki.NormalizeFolderPath("A/B/C/D") != "" || wiki.NormalizeFolderPath(" A / B / C ") != "A/B/C" {
		t.Fatal("目录层级错误")
	}
}
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// 使用独立 schema 执行项目迁移，测试结束后清理本次创建的全部数据。
func database(t *testing.T) *pgxpool.Pool {
	ctx := t.Context()
	dsn := os.Getenv("WIKI_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://knopilot:knopilot@127.0.0.1:28432/knopilot?sslmode=disable"
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	check(t, err)
	schema := "wiki_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, "CREATE SCHEMA "+schema)
	check(t, err)
	t.Cleanup(func() { _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); check(t, err) })
	_, err = pool.Exec(ctx, migrations.Initial)
	check(t, err)
	_, err = pool.Exec(ctx, migrations.Extensions)
	check(t, err)
	return pool
}

type response struct {
	status int
	body   []byte
	err    error
}

func request(url, token, method, path string, body any) response {
	b, err := json.Marshal(body)
	if err != nil {
		return response{err: err}
	}
	req, err := http.NewRequest(method, url+path, bytes.NewReader(b))
	if err != nil {
		return response{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return response{res.StatusCode, data, err}
}
func decode[T any](t *testing.T, r response) T {
	t.Helper()
	var out struct {
		Data T `json:"data"`
	}
	check(t, json.Unmarshal(r.body, &out))
	return out.Data
}
func TestWikiIntegration(t *testing.T) {
	pool := database(t)
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); check(t, err) }
	exec(`INSERT INTO tenants(id,name) VALUES ('a','甲'),('b','乙')`)
	users := repository.NewUserRepository(pool)
	jwt := auth.NewJWT(uuid.NewString(), time.Hour)
	tokens := map[string]string{}
	for _, id := range []string{"owner", "reader", "admin", "other"} {
		tenant, role := "a", model.RoleMember
		if id == "other" {
			tenant = "b"
		}
		if id == "admin" {
			role = model.RoleAdmin
		}
		u, err := users.Create(ctx, model.User{ID: id, Username: id, TenantID: tenant, Role: role})
		check(t, err)
		tokens[id], err = jwt.Sign(u)
		check(t, err)
	}
	exec(`INSERT INTO knowledge_bases(id,tenant_id,owner_user_id,name,visibility) VALUES ('kb','a','owner','共享','tenant'),('private','a','owner','私有','private')`)
	svc := wiki.NewService(repository.NewWikiRepository(pool), repository.NewKnowledgeBaseRepository(pool), repository.NewDocumentRepository(pool), users)
	router := gin.New()
	router.UseRawPath = true
	handler.RegisterWikiRoutes(router.Group("/api/v1", middleware.Authenticate(jwt)), svc)
	server := httptest.NewServer(router)
	defer server.Close()
	url := server.URL + "/api/v1/kbs/kb/wiki"
	call := func(actor, method, path string, body any, status int) response {
		t.Helper()
		r := request(url, tokens[actor], method, path, body)
		check(t, r.err)
		if r.status != status {
			t.Fatalf("%s %s: %d %s", method, path, r.status, r.body)
		}
		return r
	}
	var original string
	for _, item := range []struct{ file, slug, title, refs string }{
		{"doc1_stardust_memo.md", "memo", "备忘录", "[[Project/Engine|幽能引擎]] [[cole]]"},
		{"doc2_psionic_engine.md", "project/engine", "幽能引擎", "[[memo|备忘录]]"},
		{"doc3_dr_cole_log.md", "cole", "个人日志", "[[project/engine]] [[unknown]]"},
	} {
		data, err := os.ReadFile("../../testdata/wiki/" + item.file)
		check(t, err)
		exec(`INSERT INTO documents(id,tenant_id,kb_id,uploader_user_id,filename,file_ext,file_hash,storage_key,status,summary) VALUES ($1,'a','kb','owner',$2,'md',$1,$2,'ready',$3)`, item.slug, item.file, item.title)
		content := string(data) + "\n" + item.refs
		if item.slug == "memo" {
			original = content
		}
		p := decode[model.WikiPage](t, call("owner", "POST", "/pages", gin.H{"slug": item.slug, "title": item.title, "content": content, "folder_path": "项目/资料/原文", "source_doc_ids": []string{item.slug}}, 201))
		if p.Version != 1 || p.FolderPath != "项目/资料/原文" {
			t.Fatal(p)
		}
	}
	d := decode[wiki.PageDetail](t, call("reader", "GET", "/pages/project%2Fengine", nil, 200))
	if len(d.Backlinks) != 2 || d.Backlinks[0].Slug != "cole" || d.Backlinks[1].Slug != "memo" || len(d.SourceDocs) != 1 || d.SourceDocs[0].Filename != "doc2_psionic_engine.md" {
		t.Fatal(d)
	}
	graph := decode[wiki.Graph](t, call("owner", "GET", "/graph", nil, 200))
	if len(graph.Nodes) != 3 || len(graph.Edges) != 5 || !slices.Contains(graph.Edges, wiki.Edge{SourceSlug: "cole", TargetSlug: "unknown", Broken: true}) {
		t.Fatal(graph)
	}
	call("other", "GET", "/pages/memo", nil, 404)
	call("reader", "PUT", "/pages/memo", gin.H{"expected_version": 1, "content": "拒绝修改"}, 403)
	call("owner", "POST", "/pages", gin.H{"slug": "Memo", "title": "重复"}, 409)
	call("owner", "PUT", "/pages/memo", gin.H{"content": "缺少版本"}, 400)
	pages := decode[[]model.WikiPage](t, call("reader", "GET", "/pages?query=StarQuartz&page_size=1", nil, 200))
	if len(pages) != 1 {
		t.Fatal(pages)
	}
	edits := make(chan response, 2)
	for _, actor := range []string{"owner", "admin"} {
		go func() {
			edits <- request(url, tokens[actor], "PUT", "/pages/memo", gin.H{"expected_version": 1, "content": actor})
		}()
	}
	var statuses []int
	for range 2 {
		r := <-edits
		check(t, r.err)
		statuses = append(statuses, r.status)
	}
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{200, 409}) {
		t.Fatal(statuses)
	}
	call("owner", "PUT", "/pages/memo", gin.H{"expected_version": 1, "content": "过期"}, 409)
	restored := decode[model.WikiPage](t, call("owner", "POST", "/pages/memo/rollback", gin.H{"version": 1, "expected_version": 2}, 200))
	if restored.Content != original || restored.Version != 3 || len(restored.OutboundLinks) != 2 {
		t.Fatal(restored)
	}
	revisions := decode[[]model.WikiRevision](t, call("owner", "GET", "/pages/memo/revisions", nil, 200))
	if len(revisions) != 3 || revisions[0].Version != 3 || revisions[2].Content != original {
		t.Fatal(revisions)
	}
	registry := tools.NewToolRegistry()
	tools.RegisterWikiTools(registry, svc, "a", "owner", []string{"kb"})
	tool := func(name string, args gin.H, success bool) string {
		t.Helper()
		raw, err := json.Marshal(args)
		check(t, err)
		r, err := registry.ExecuteTool(ctx, "wiki_"+name, raw)
		check(t, err)
		if r.Success != success {
			t.Fatalf("%s: %+v", name, r)
		}
		return r.Output
	}
	if len(registry.ListTools()) != 6 {
		t.Fatal(registry.ListTools())
	}
	for _, name := range registry.ListTools() {
		if registry.ConcurrentSafe(name) != slices.Contains([]string{"wiki_list_pages", "wiki_search", "wiki_read_page"}, name) {
			t.Fatal(name)
		}
	}
	if !strings.Contains(tool("list_pages", gin.H{"folder_path": "项目/资料/原文"}, true), "project/engine") {
		t.Fatal("缺少目录页面")
	}
	if !strings.Contains(tool("search", gin.H{"query": "#403"}, true), "cole") {
		t.Fatal("关键词检索失败")
	}
	if !strings.Contains(tool("read_page", gin.H{"slug": "memo"}, true), "doc1_stardust_memo.md") {
		t.Fatal("缺少来源文档")
	}
	tool("read_page", gin.H{"kb_id": "private", "slug": "memo"}, false)
	write := gin.H{"kb_id": "kb", "slug": "notes", "title": "笔记", "content": "测试测试"}
	tool("write_page", write, true)
	write["content"] = "测试测试甲"
	tool("write_page", write, true)
	replace := gin.H{"kb_id": "kb", "slug": "notes", "old_text": "测试", "new_text": "乙"}
	tool("replace_text", replace, false)
	replace["old_text"] = "不存在"
	tool("replace_text", replace, false)
	replace["old_text"] = "甲"
	tool("replace_text", replace, true)
	notes := decode[wiki.PageDetail](t, call("owner", "GET", "/pages/notes", nil, 200))
	if notes.Page.Content != "测试测试乙" || notes.Page.Version != 3 {
		t.Fatal(notes)
	}
	tool("flag_issue", gin.H{"kb_id": "kb", "page_slug": "notes", "title": "检查依据", "description": "核查资料", "issue_type": "todo", "severity": "low"}, true)
	call("owner", "POST", "/issues", gin.H{"page_slug": "memo", "title": "检查记录", "issue_type": "contradiction", "severity": "high"}, 201)
	exec(`DELETE FROM documents WHERE id='cole'`)
	exec(`UPDATE documents SET status='pending' WHERE id='memo'`)
	var broken string
	for range 2 {
		lint := decode[wiki.LintResult](t, call("owner", "POST", "/lint", nil, 200))
		if lint.Scanned != 4 || len(lint.Issues) != 5 || lint.Counts["broken_link"] != 1 || lint.Counts["todo"] != 1 || lint.Counts["missing_source"] != 1 {
			t.Fatalf("%+v", lint)
		}
		for _, i := range lint.Issues {
			if i.IssueType == "broken_link" && i.PageSlug == "cole" && i.Description == "unknown" {
				broken = i.ID
			}
		}
	}
	if broken == "" {
		t.Fatal("缺少断链问题")
	}
	call("other", "PUT", "/issues/"+broken, gin.H{"status": "resolved"}, 404)
	call("owner", "PUT", "/issues/"+broken, gin.H{"status": "resolved", "resolution_note": "已核查"}, 200)
	resolved := decode[[]model.WikiIssue](t, call("owner", "GET", "/issues?status=resolved", nil, 200))
	if len(resolved) != 1 || resolved[0].ResolutionNote != "已核查" {
		t.Fatal(resolved)
	}
	call("owner", "DELETE", "/pages/notes", nil, 200)
	call("owner", "GET", "/pages/notes", nil, 404)
	for _, scope := range []wiki.Scope{{TenantID: "b", UserID: "other", KBID: "kb"}, {TenantID: "a", UserID: "reader", KBID: "private"}} {
		restricted := tools.NewToolRegistry()
		tools.RegisterWikiTools(restricted, svc, scope.TenantID, scope.UserID, []string{scope.KBID})
		result, err := restricted.ExecuteTool(ctx, "wiki_list_pages", json.RawMessage(`{}`))
		check(t, err)
		if result.Success {
			t.Fatal(scope)
		}
	}
}
