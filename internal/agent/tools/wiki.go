package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/wiki"
)

// 每次调用同时检查会话授权范围与知识库当前权限。
func RegisterWikiTools(registry *ToolRegistry, svc *wiki.Service, tenantID, userID string, kbIDs []string) {
	type action func(context.Context, wiki.Scope, map[string]string) (any, error)
	register := func(name, description string, read bool, required, optional []string, run action) {
		props := map[string]any{}
		for _, key := range slices.Concat(required, optional) {
			prop := map[string]any{"type": "string"}
			if key != "new_text" && key != "summary" && key != "folder_path" {
				prop["minLength"] = 1
			}
			props[key] = prop
		}
		schema, err := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required})
		if err != nil {
			panic(err)
		}
		base := NewBaseTool(name, description, schema)
		base.Concurrent = read
		registry.RegisterTool(callable{base, func(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
			var args map[string]string
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, err
			}
			kb := args["kb_id"]
			if read && kb == "" && len(kbIDs) == 1 {
				kb = kbIDs[0]
			}
			if kb == "" || !slices.Contains(kbIDs, kb) {
				return &ToolResult{Error: "请提供会话授权范围内的 kb_id"}, nil
			}
			value, err := run(ctx, wiki.Scope{TenantID: tenantID, UserID: userID, KBID: kb}, args)
			if err != nil {
				return &ToolResult{Error: err.Error()}, nil
			}
			data, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			return &ToolResult{Success: true, Output: string(data), Data: map[string]any{"result": value}}, nil
		}})
	}
	list := func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		pages, total, err := svc.ListPages(ctx, a, repository.WikiPageFilter{Query: args["query"], PageType: args["page_type"], FolderPath: args["folder_path"], PageSize: 200})
		if err != nil {
			return nil, err
		}
		results := make([]map[string]any, 0, len(pages))
		for _, p := range pages {
			results = append(results, map[string]any{"slug": p.Slug, "title": p.Title, "page_type": p.PageType, "folder_path": p.FolderPath, "summary": p.Summary, "version": p.Version})
		}
		return map[string]any{"pages": results, "total": total}, nil
	}
	register("wiki_list_pages", "按目录与分类列出 Wiki 页面", true, []string{}, []string{"kb_id", "page_type", "folder_path"}, list)
	register("wiki_search", "按关键词搜索 Wiki 页面", true, []string{"query"}, []string{"kb_id"}, func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		if strings.TrimSpace(args["query"]) == "" {
			return nil, wiki.ErrInvalid
		}
		return list(ctx, a, args)
	})
	register("wiki_read_page", "读取 Wiki 正文、版本、反向链接与来源文档", true, []string{"slug"}, []string{"kb_id"}, func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		return svc.GetPageDetail(ctx, a, args["slug"])
	})
	register("wiki_write_page", "创建或更新 Wiki 页面，正文支持 [[slug|标题]]", false, []string{"kb_id", "slug", "title", "content"}, []string{"page_type", "folder_path", "summary", "change_summary"}, func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		field := func(key string) *string {
			v, ok := args[key]
			if !ok {
				return nil
			}
			return &v
		}
		return svc.WritePage(ctx, a, wiki.PageInput{Slug: args["slug"], Title: field("title"), Content: field("content"), PageType: field("page_type"), FolderPath: field("folder_path"), Summary: field("summary"), ChangeSummary: args["change_summary"]})
	})
	register("wiki_replace_text", "替换 Wiki 页面中唯一匹配的正文片段", false, []string{"kb_id", "slug", "old_text", "new_text"}, nil, func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		d, err := svc.GetPageDetail(ctx, a, args["slug"])
		if err != nil {
			return nil, err
		}
		return svc.ReplaceText(ctx, a, d.Page.Slug, args["old_text"], args["new_text"], d.Page.Version)
	})
	register("wiki_flag_issue", "标记 Wiki 问题，类型为 broken_link、outdated、contradiction、missing_source 或 todo，级别为 low、medium 或 high", false, []string{"kb_id", "page_slug", "issue_type", "severity", "title", "description"}, nil, func(ctx context.Context, a wiki.Scope, args map[string]string) (any, error) {
		return svc.CreateIssue(ctx, a, wiki.IssueInput{PageSlug: args["page_slug"], IssueType: args["issue_type"], Severity: args["severity"], Title: args["title"], Description: args["description"]})
	})
}
