package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	sse "github.com/tmaxmax/go-sse"
	"github.com/xuri/excelize/v2"

	"github.com/chenpeng/knopilot/internal/agent"
	"github.com/chenpeng/knopilot/internal/agent/compaction"
	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/pkg/storage"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/retrieval"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/internal/trace"
	"github.com/chenpeng/knopilot/internal/worker"
)

func TestWave3AIntegration(t *testing.T) {
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cfg, err := config.Load()
	requireNoError(t, err)
	for _, key := range []string{"OPENAI_API_KEY", "EMBEDDING_API_KEY", "RERANK_API_KEY", "VLM_API_URL", "WEB_SEARCH_API_KEY"} {
		t.Setenv(key, "")
	}
	pool := openIntegrationDatabase(t, ctx, cfg.DatabaseURL)
	cache := &redis.Client{Client: goredis.NewClient(&goredis.Options{Addr: cfg.RedisAddr, DB: 14})}
	t.Cleanup(func() { requireNoError(t, cache.Close()) })
	requireNoError(t, cache.Ping(ctx).Err())
	objects, err := storage.Open(ctx, cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket)
	requireNoError(t, err)
	kbs := repository.NewKnowledgeBaseRepository(pool)
	docs := repository.NewDocumentRepository(pool)
	chunks := repository.NewChunkRepository(pool)
	tenants := repository.NewTenantRepository(pool)
	providers := llm.NewProviderResolver(tenants, cfg.EmbeddingDim)
	search := retrieval.NewEngine(chunks, docs, kbs, providers)
	queue := worker.NewIngestQueue(cache)
	ingest := worker.NewIngestWorker(queue, docs, kbs, objects, parser.NewRegistry(), providers)
	documents := service.NewDocumentService(docs, chunks, kbs, objects, queue, providers, search)
	chats := repository.NewChatRepository(pool)
	approvals := repository.NewApprovalRepository(pool)
	memories := memory.NewService(repository.NewMemoryRepository(pool), providers)
	extraction := memory.NewWorker(cache, chats, memories)
	deps := tools.Dependencies{Search: search, Documents: docs, Chunks: chunks, Objects: objects, Editor: documents, Memory: memories, Web: tools.NewWebSearch(tenants)}
	workerCtx, stop := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { ingest.Run(workerCtx, 2) })
	workers.Go(func() { extraction.Run(workerCtx) })
	t.Cleanup(func() { stop(); workers.Wait() })
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	knowledge := service.NewKnowledgeBaseService(kbs, objects)
	traces := trace.NewService(repository.NewTraceRepository(pool))
	gin.SetMode(gin.TestMode)
	makeAPI := func() integrationAPI {
		broker := hitl.NewBroker(approvals, cache)
		requireNoError(t, broker.Listen(workerCtx))
		engine := agent.NewEngine(deps, broker, compaction.Settings{
			Enabled: true, MaxContextTokens: 4600, ReserveTokens: 900, KeepRecentTokens: 800, MaxSummaryTokens: 1000,
		})
		chat := service.NewChatService(chats, kbs, providers, engine, approvals, broker, memories, extraction)
		server := httptest.NewServer(handler.NewRouterWithAgent(pool, cache, jwt, accounts, knowledge, documents, handler.AgentRoutes{
			Chat: chat, Memory: memories, Trace: traces,
		}))
		t.Cleanup(server.Close)
		return integrationAPI{server.URL, server.Client()}
	}
	api, reviewAPI := makeAPI(), makeAPI()
	owner := call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/register", "",
		service.RegisterInput{Username: "owner", Password: "secret", TenantName: "运行验证"}, http.StatusCreated)
	member := call[service.AuthResult](t, api, http.MethodPost, "/api/v1/auth/register", "",
		service.RegisterInput{Username: "member", Password: "secret", TenantID: owner.Tenant.ID}, http.StatusCreated)
	kb := call[model.KnowledgeBase](t, api, http.MethodPost, "/api/v1/kbs", owner.Token,
		map[string]string{"name": "维护资料", "visibility": "private"}, http.StatusCreated)
	kbPath := "/api/v1/kbs/" + kb.ID
	manual := uploadWave3Document(t, ctx, api, owner.Token, kbPath, "manual.md",
		[]byte("# 液压泵安全操作\n\n液压泵维护前必须切断电源。液压泵检修压力上限为 12 MPa。"))

	startSession := func(t *testing.T, title string) model.ChatSession {
		t.Helper()
		return call[model.ChatSession](t, api, http.MethodPost, "/api/v1/sessions", owner.Token,
			map[string]any{"title": title, "kb_ids": []string{kb.ID}}, http.StatusCreated)
	}
	session := startSession(t, "维护记录")
	path := "/api/v1/sessions/" + session.ID
	t.Run("react_sse_replay_and_isolation", func(t *testing.T) {
		stream := readWave3Stream(t, ctx, api, owner.Token, path, "液压泵维护前必须切断电源吗？", 0, nil)
		for _, kind := range []string{event.Thinking, event.ToolCall, event.ToolResult, event.Citation, event.AnswerDelta, event.Done} {
			if len(stream[kind]) == 0 {
				t.Fatalf("缺少 %s 事件，收到 %v", kind, stream)
			}
		}
		done := decodeWave3[struct {
			MessageID string           `json:"message_id"`
			TraceID   string           `json:"trace_id"`
			Citations []model.Citation `json:"citations"`
			Usage     llm.Usage        `json:"usage"`
		}](t, stream[event.Done][0])
		if done.MessageID == "" || done.TraceID == "" || len(done.Citations) == 0 || done.Usage.TotalTokens <= 0 || done.Citations[0].DocID != manual.ID {
			t.Fatalf("结束事件字段不完整 %+v", done)
		}
		result := decodeWave3[struct {
			Data struct {
				Trace struct {
					Results []map[string]json.RawMessage `json:"results"`
				} `json:"retrieval_trace"`
			} `json:"data"`
		}](t, stream[event.ToolResult][0])
		if len(result.Data.Trace.Results) == 0 {
			t.Fatal("检索追踪没有召回明细")
		}
		for _, key := range []string{"chunk_id", "doc_id", "doc_name", "vector_score", "keyword_score", "rrf_score", "rerank_score", "rank_before", "rank_after"} {
			if result.Data.Trace.Results[0][key] == nil {
				t.Fatalf("检索明细缺少 %s", key)
			}
		}
		detail := call[service.SessionDetail](t, api, http.MethodGet, path, owner.Token, nil, http.StatusOK)
		if len(detail.Messages) != 2 || detail.Messages[1].ID != done.MessageID || !reflect.DeepEqual(detail.Messages[1].Citations, done.Citations) ||
			!strings.Contains(detail.Messages[1].Content, "切断电源") || !strings.Contains(detail.Messages[1].Content, "[1]") {
			t.Fatalf("消息回放与完成事件不一致 %+v", detail)
		}
		var answer strings.Builder
		for _, raw := range stream[event.AnswerDelta] {
			answer.WriteString(decodeWave3[map[string]string](t, raw)["delta"])
		}
		if answer.String() != detail.Messages[1].Content {
			t.Fatal("流式正文与保存内容不一致")
		}
		steps := decodeWave3[[]struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}](t, detail.Messages[1].AgentSteps)
		if !slices.ContainsFunc(steps, func(step struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}) bool {
			return step.Type == event.ToolResult && len(step.Data) > 0
		}) {
			t.Fatalf("步骤回放缺少工具结果 %+v", steps)
		}
		list := call[[]model.AgentTrace](t, api, http.MethodGet, "/api/v1/traces?session_id="+session.ID, owner.Token, nil, http.StatusOK)
		if len(list) != 1 || list[0].ID != done.TraceID || list[0].StepCount < 2 || list[0].Status != "completed" {
			t.Fatalf("会话追踪异常 %+v", list)
		}
		replay := call[trace.Detail](t, api, http.MethodGet, "/api/v1/traces/"+done.TraceID, owner.Token, nil, http.StatusOK)
		var spanTypes []string
		for i, span := range replay.Spans {
			if span.Seq != i+1 {
				t.Fatal("追踪步骤顺序错误")
			}
			spanTypes = append(spanTypes, span.SpanType)
		}
		for _, kind := range []string{"llm_think", "tool_call", "retrieval"} {
			if !slices.Contains(spanTypes, kind) {
				t.Fatalf("追踪缺少 %s", kind)
			}
		}
		call[any](t, api, http.MethodGet, path, member.Token, nil, http.StatusNotFound)
		call[any](t, api, http.MethodGet, "/api/v1/traces/"+done.TraceID, member.Token, nil, http.StatusNotFound)
		call[any](t, api, http.MethodPut, path, owner.Token, map[string]string{"title": "设备维护"}, http.StatusOK)
		sessions := call[[]model.ChatSession](t, api, http.MethodGet, "/api/v1/sessions", owner.Token, nil, http.StatusOK)
		if len(sessions) != 1 || sessions[0].Title != "设备维护" {
			t.Fatalf("会话标题更新失败 %+v", sessions)
		}
	})
	t.Run("first_turn_session_title", func(t *testing.T) {
		const query = " \t 液压泵   \r\n检修前必须先切断电源并确认设备完全停止运行　 "
		const autoTitle = "液压泵 检修前必须先切断电源并确认设备完全停止运"
		for _, initialTitle := range []string{"", "新对话", "新会话", "自定义标题"} {
			session := startSession(t, "")
			path := "/api/v1/sessions/" + session.ID
			if initialTitle == "" {
				emptyTitle := ""
				_, err := repository.NewChatRepository(pool).Update(ctx, owner.Tenant.ID, owner.User.ID, session.ID, &emptyTitle, nil)
				requireNoError(t, err)
			} else {
				call[model.ChatSession](t, api, http.MethodPut, path, owner.Token,
					map[string]string{"title": initialTitle}, http.StatusOK)
			}
			readWave3Stream(t, ctx, api, owner.Token, path, query, 0, nil)
			want := autoTitle
			if initialTitle == "自定义标题" {
				want = initialTitle
			}
			detail := call[service.SessionDetail](t, api, http.MethodGet, path, owner.Token, nil, http.StatusOK)
			if detail.Session.Title != want {
				t.Fatalf("会话标题为 %q，期望 %q", detail.Session.Title, want)
			}
			call[model.ChatSession](t, api, http.MethodPut, path, owner.Token,
				map[string]string{"title": "新对话"}, http.StatusOK)
			readWave3Stream(t, ctx, api, owner.Token, path, "压力上限是多少？", 0, nil)
			detail = call[service.SessionDetail](t, api, http.MethodGet, path, owner.Token, nil, http.StatusOK)
			if detail.Session.Title != "新对话" {
				t.Fatalf("后续问题改变了已有会话标题 %q", detail.Session.Title)
			}
		}
	})
	t.Run("table_files_and_read_only_queries", func(t *testing.T) {
		csvDoc := uploadWave3Document(t, ctx, api, owner.Token, kbPath, "orders.csv", []byte("sku,amount\na,10\nb,20\nc,0\nd,0\ne,0\n"))
		book := excelize.NewFile(excelize.Options{TmpDir: ".scratch/table-import"})
		defer book.Close()
		for index, sheet := range []string{"North", "South"} {
			if index == 0 {
				requireNoError(t, book.SetSheetName("Sheet1", sheet))
			} else {
				_, err := book.NewSheet(sheet)
				requireNoError(t, err)
			}
			requireNoError(t, book.SetSheetRow(sheet, "A1", &[]any{"sku", "amount"}))
			requireNoError(t, book.SetSheetRow(sheet, "A2", &[]any{"r", index*15 + 15}))
		}
		buffer, err := book.WriteToBuffer()
		requireNoError(t, err)
		xlsxDoc := uploadWave3Document(t, ctx, api, owner.Token, kbPath, "orders.xlsx", buffer.Bytes())
		registry := deps.Registry(tools.Scope{TenantID: owner.Tenant.ID, UserID: owner.User.ID, Knowledge: []model.KnowledgeBase{kb}})
		execute := func(id, action, statement string) (*tools.ToolResult, error) {
			args, err := json.Marshal(map[string]string{"doc_id": id, "action": action, "sql": statement})
			requireNoError(t, err)
			return registry.ExecuteTool(ctx, "analyze_table", args)
		}
		checkSnippet := func(result *tools.ToolResult, expected ...string) string {
			t.Helper()
			citations, ok := result.Data["citations"].([]model.Citation)
			if !ok || len(citations) != 1 || citations[0].Snippet == "" || utf8.RuneCountInString(citations[0].Snippet) > 400 {
				t.Fatalf("表格引用摘要格式异常 %+v", citations)
			}
			snippet := citations[0].Snippet
			for _, field := range expected {
				if !strings.Contains(snippet, field) {
					t.Fatalf("表格引用摘要缺少 %q，得到 %q", field, snippet)
				}
			}
			return snippet
		}
		schema, err := execute(csvDoc.ID, "schema", "")
		requireNoError(t, err)
		if !strings.Contains(schema.Output, `"type":"INTEGER"`) {
			t.Fatalf("CSV 字段推断异常 %+v", schema)
		}
		if snippet := checkSnippet(schema, "dataset", "sku TEXT", "amount INTEGER", `["a",10]`, `["b",20]`, `["c",0]`); strings.Contains(snippet, `["d",0]`) {
			t.Fatalf("表格结构摘要超出前三条样例 %q", snippet)
		}
		for _, test := range []struct{ id, sql, want, columns, row string }{
			{csvDoc.ID, "WITH subtotal AS (SELECT amount FROM dataset) SELECT SUM(amount) AS total FROM subtotal", "[[30]]", "total", "[30]"},
			{xlsxDoc.ID, "SELECT __sheet_name, SUM(amount) AS total FROM dataset GROUP BY __sheet_name ORDER BY __sheet_name", `[["North",15],["South",30]]`, "__sheet_name, total", `["North",15]`},
			{csvDoc.ID, "SELECT 'DELETE; DROP' FROM dataset LIMIT 1", `[["DELETE; DROP"]]`, "列名", `["DELETE; DROP"]`},
		} {
			result, err := execute(test.id, "query", test.sql)
			if err != nil {
				t.Fatalf("只读查询 %s 执行失败 %v", test.sql, err)
			}
			rows, err := json.Marshal(result.Data["rows"])
			requireNoError(t, err)
			if string(rows) != test.want {
				t.Fatalf("查询 %q 得到 %s，期望 %s", test.sql, rows, test.want)
			}
			checkSnippet(result, test.sql, test.columns, test.row)
		}
		statement := "SELECT sku, amount, '" + strings.Repeat("长内容", 140) + "' AS detail FROM dataset ORDER BY sku"
		longResult, err := execute(csvDoc.ID, "query", statement)
		requireNoError(t, err)
		if snippet := checkSnippet(longResult, "SELECT sku, amount", "sku, amount, detail", `["a",10`, `["b",20`, `["c",0`, `["d",0`); strings.Contains(snippet, `["e",0`) {
			t.Fatalf("表格查询摘要超出前四条结果 %q", snippet)
		}
		for _, sql := range []string{"DROP TABLE dataset", "DELETE FROM dataset", "PRAGMA table_info(dataset)",
			"SELECT * FROM dataset; SELECT 1", "WITH sample AS (SELECT 1) DELETE FROM dataset", "SELECT * FROM \"pragma_table_info\"('dataset')"} {
			result, err := execute(csvDoc.ID, "query", sql)
			if err == nil || result.Success {
				t.Fatalf("语句应被拒绝 %s, %+v", sql, result)
			}
		}
		tableSession := startSession(t, "表格分析")
		stream := readWave3Stream(t, ctx, api, owner.Token, "/api/v1/sessions/"+tableSession.ID, "汇总 orders.csv 的 amount 总和", 0, nil)
		var names []string
		for _, message := range stream[event.ToolCall] {
			payload := decodeWave3[struct {
				ToolName string `json:"tool_name"`
			}](t, message)
			names = append(names, payload.ToolName)
		}
		if !slices.Equal(names, []string{"list_documents", "analyze_table", "analyze_table"}) || len(stream[event.Citation]) != 1 {
			t.Fatalf("表格编排事件异常 %v", stream)
		}
		read := readWave3Stream(t, ctx, api, owner.Token, "/api/v1/sessions/"+tableSession.ID, "阅读 orders.xlsx 文档第 1 至 2 页原文", 0, nil)
		reference := decodeWave3[struct {
			Citations []model.Citation `json:"citations"`
		}](t, read[event.Citation][0])
		if len(reference.Citations) != 2 || reference.Citations[0].PageNum != 1 || reference.Citations[1].PageNum != 2 ||
			!strings.Contains(string(read[event.ToolResult][1]), "South") {
			t.Fatalf("跨页阅读缺少正文或页码 %+v", reference)
		}
	})
	t.Run("approval_between_instances", func(t *testing.T) {
		original, err := chunks.List(ctx, owner.Tenant.ID, manual.ID, "child")
		requireNoError(t, err)
		if len(original) == 0 {
			t.Fatal("入库文档缺少分片")
		}
		chunk := original[0]
		for _, approve := range []bool{false, true} {
			newText := "液压泵检修需要双人确认。"
			text := "修正分片 " + chunk.ID + " 为：" + newText
			var seen string
			stream := readWave3Stream(t, ctx, api, owner.Token, path, text, 0, func(data json.RawMessage) {
				payload := decodeWave3[map[string]json.RawMessage](t, data)
				if len(payload) != 4 || string(payload["tool_name"]) != `"update_chunk_content"` ||
					!strings.Contains(string(payload["args"]), newText) || len(payload["reason"]) == 0 {
					t.Fatalf("审批载荷异常 %s", data)
				}
				seen = decodeWave3[string](t, payload["approval_id"])
				list := call[[]model.AgentApproval](t, reviewAPI, http.MethodGet, "/api/v1/agent/approvals?status=pending", owner.Token, nil, http.StatusOK)
				if len(list) != 1 || list[0].ID != seen {
					t.Fatalf("审批列表不包含当前请求 %+v", list)
				}
				resolve := "/api/v1/agent/approvals/" + seen + "/resolve"
				body := map[string]any{"approved": approve, "note": "已核对"}
				call[any](t, reviewAPI, http.MethodPost, resolve, member.Token, body, http.StatusNotFound)
				call[model.AgentApproval](t, reviewAPI, http.MethodPost, resolve, owner.Token, body, http.StatusOK)
				call[any](t, reviewAPI, http.MethodPost, resolve, owner.Token, body, http.StatusConflict)
			})
			if seen == "" || len(stream[event.HITLResolved]) != 1 {
				t.Fatalf("审批事件不完整 %v", stream)
			}
			resolution := decodeWave3[map[string]json.RawMessage](t, stream[event.HITLResolved][0])
			if len(resolution) != 3 || decodeWave3[string](t, resolution["approval_id"]) != seen ||
				decodeWave3[bool](t, resolution["approved"]) != approve || decodeWave3[string](t, resolution["note"]) != "已核对" {
				t.Fatalf("审批结果载荷异常 %s", stream[event.HITLResolved][0])
			}
			after, err := chunks.GetVisible(ctx, owner.Tenant.ID, owner.User.ID, chunk.ID)
			requireNoError(t, err)
			if approve && after.Content != newText || !approve && after.Content != chunk.Content {
				t.Fatalf("分片内容与审批决定不一致 %+v", after)
			}
		}
	})
	t.Run("async_memory_cross_session_and_crud", func(t *testing.T) {
		other := startSession(t, "新的会话")
		readWave3Stream(t, ctx, api, owner.Token, path, "我喜欢喝乌龙茶。", 1, nil)
		entries := waitWave3Memories(t, ctx, api, owner.Token, "乌龙茶")
		if len(entries) != 1 || entries[0].SourceSessionID != session.ID || entries[0].Category != "preference" {
			t.Fatalf("自动提炼异常 %+v", entries)
		}
		memoryStream := readWave3Stream(t, ctx, api, owner.Token, "/api/v1/sessions/"+other.ID, "我喜欢喝什么？", 0, nil)
		if len(memoryStream[event.ToolCall]) == 0 || !strings.Contains(string(memoryStream[event.ToolCall][0]), "memory_search") ||
			!strings.Contains(string(memoryStream[event.ToolResult][0]), "乌龙茶") {
			t.Fatalf("跨会话记忆召回异常 %v", memoryStream)
		}
		call[any](t, api, http.MethodPost, path+"/extract-memories", owner.Token, nil, http.StatusAccepted)
		saved := call[model.UserMemory](t, api, http.MethodPost, "/api/v1/memories", owner.Token,
			map[string]string{"category": "habit", "topic": "巡检", "content": "每周三巡检"}, http.StatusCreated)
		memPath := "/api/v1/memories/" + saved.ID
		updated := call[model.UserMemory](t, api, http.MethodPut, memPath, owner.Token, map[string]string{"content": "每周五巡检"}, http.StatusOK)
		if updated.Topic != "巡检" || updated.Content != "每周五巡检" {
			t.Fatalf("记忆编辑结果异常 %+v", updated)
		}
		call[any](t, api, http.MethodDelete, memPath, member.Token, nil, http.StatusNotFound)
		call[any](t, api, http.MethodDelete, memPath, owner.Token, nil, http.StatusOK)
		if out := call[[]model.UserMemory](t, api, http.MethodGet, "/api/v1/memories?category=habit", owner.Token, nil, http.StatusOK); len(out) != 0 {
			t.Fatalf("已删除记忆仍然可见 %+v", out)
		}
		if out := call[[]model.UserMemory](t, api, http.MethodGet, "/api/v1/memories", member.Token, nil, http.StatusOK); len(out) != 0 {
			t.Fatalf("其他用户看到了记忆 %+v", out)
		}
		rejected := readWave3Stream(t, ctx, api, owner.Token, path, "请记住，我喜欢喝桂花茶。", 0, func(data json.RawMessage) {
			approval := decodeWave3[map[string]json.RawMessage](t, data)
			id := decodeWave3[string](t, approval["approval_id"])
			call[model.AgentApproval](t, reviewAPI, http.MethodPost, "/api/v1/agent/approvals/"+id+"/resolve", owner.Token,
				map[string]bool{"approved": false}, http.StatusOK)
		})
		if len(rejected[event.HITLResolved]) == 0 {
			t.Fatalf("记忆请求缺少审批结果 %v", rejected)
		}
		call[any](t, api, http.MethodPost, path+"/extract-memories", owner.Token, nil, http.StatusAccepted)
		approved := readWave3Stream(t, ctx, api, owner.Token, path, "请记住，我通常周四归档。", 0, func(data json.RawMessage) {
			approval := decodeWave3[map[string]json.RawMessage](t, data)
			id := decodeWave3[string](t, approval["approval_id"])
			call[model.AgentApproval](t, reviewAPI, http.MethodPost, "/api/v1/agent/approvals/"+id+"/resolve", owner.Token,
				map[string]bool{"approved": true}, http.StatusOK)
		})
		if len(approved[event.HITLResolved]) != 1 {
			t.Fatalf("记忆写入缺少审批结果 %v", approved)
		}
		readWave3Stream(t, ctx, api, owner.Token, path, "我经常在星期天整理日程。", 1, nil)
		waitWave3Memories(t, ctx, api, owner.Token, "星期天")
		queued := call[[]model.UserMemory](t, api, http.MethodGet, "/api/v1/memories", owner.Token, nil, http.StatusOK)
		approvalSaved := false
		for _, item := range queued {
			if strings.Contains(item.Content, "桂花茶") {
				t.Fatal("拒绝保存的记忆出现在列表")
			}
			if item.Content == "我通常周四归档。" {
				approvalSaved = true
			}
		}
		if !approvalSaved {
			t.Fatal("审批通过的记忆未写入")
		}
		call[any](t, api, http.MethodDelete, "/api/v1/sessions/"+other.ID, owner.Token, nil, http.StatusOK)
		call[any](t, api, http.MethodGet, "/api/v1/sessions/"+other.ID, owner.Token, nil, http.StatusNotFound)
	})
	t.Run("empty_recall_rewrites_query", func(t *testing.T) {
		outside := call[model.ChatSession](t, api, http.MethodPost, "/api/v1/sessions", member.Token,
			map[string]string{"title": "检索验证"}, http.StatusCreated)
		stream := readWave3Stream(t, ctx, api, member.Token, "/api/v1/sessions/"+outside.ID, "请问知识库中液压泵安全要求是什么？", 0, nil)
		if len(stream[event.ToolCall]) != 2 || len(stream[event.Citation]) != 0 {
			t.Fatalf("空召回的事件不正确 %v", stream)
		}
		type params struct{ Query, Mode string }
		type invocation struct {
			Args params `json:"args"`
		}
		first := decodeWave3[invocation](t, stream[event.ToolCall][0]).Args
		second := decodeWave3[invocation](t, stream[event.ToolCall][1]).Args
		if first.Query == second.Query || first.Mode != "hybrid" || second.Mode != "keyword" {
			t.Fatalf("二次检索参数不正确 %+v %+v", first, second)
		}
	})
	t.Run("context_compaction_checkpoint", func(t *testing.T) {
		long := startSession(t, "长会话")
		for i := range 4 {
			traceID := uuid.NewString()
			main := model.AgentTrace{ID: traceID, TenantID: owner.Tenant.ID, UserID: owner.User.ID, SessionID: long.ID,
				Query: strings.Repeat("已整理的巡检记录 ", 1600), CreatedAt: time.Now(), Status: "completed"}
			message := model.ChatMessage{ID: uuid.NewString(), TenantID: owner.Tenant.ID, SessionID: long.ID,
				Role: "user", Content: main.Query, Citations: []model.Citation{}, AgentSteps: json.RawMessage("[]"), TraceID: traceID}
			requireNoError(t, chats.StartTurn(ctx, message, main))
			message.ID, message.Role, message.Content = uuid.NewString(), "assistant", strings.Repeat("历史巡检结果已确认 ", 300)
			main.MessageID = message.ID
			main.StepCount = i + 1
			requireNoError(t, chats.FinishTurn(ctx, &message, main, nil))
		}
		longPath := "/api/v1/sessions/" + long.ID
		stream := readWave3Stream(t, ctx, api, owner.Token, longPath, "列出文档", 1, nil)
		if len(stream[event.Compaction]) == 0 {
			t.Fatalf("长历史未触发压缩 %v", stream)
		}
		stats := decodeWave3[struct {
			Before int `json:"tokens_before"`
			After  int `json:"tokens_after"`
		}](t, stream[event.Compaction][0])
		if stats.After >= stats.Before {
			t.Fatalf("压缩后 Token 没有减少 %+v", stats)
		}
		detail := call[service.SessionDetail](t, api, http.MethodGet, longPath, owner.Token, nil, http.StatusOK)
		if detail.Session.CompactedUntilMsgID == "" || detail.Session.CompactionSummary == "" || len(detail.Messages) != 10 {
			t.Fatalf("压缩检查点或完整历史异常，会话 %+v，%d 条消息", detail.Session, len(detail.Messages))
		}
	})
}

func readWave3Stream(t *testing.T, ctx context.Context, api integrationAPI, token, path, query string, maxSteps int,
	review func(json.RawMessage)) map[string][]json.RawMessage {
	t.Helper()
	data, err := json.Marshal(service.ChatInput{Query: query, MaxSteps: maxSteps})
	requireNoError(t, err)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.url+path+"/chat/stream", bytes.NewReader(data))
	requireNoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := api.client.Do(request)
	requireNoError(t, err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		raw, err := io.ReadAll(response.Body)
		requireNoError(t, err)
		t.Fatalf("事件流响应不正确 %d %s", response.StatusCode, raw)
	}
	result := make(map[string][]json.RawMessage)
	for message, err := range sse.Read(response.Body, &sse.ReadConfig{MaxEventSize: 2 << 20}) {
		requireNoError(t, err)
		raw := json.RawMessage(message.Data)
		if message.Type == event.Error {
			t.Fatalf("收到对话错误 %s", raw)
		}
		result[message.Type] = append(result[message.Type], raw)
		if message.Type == event.HITLRequest && review != nil {
			review(raw)
		}
	}
	if len(result[event.Done]) != 1 {
		t.Fatalf("事件流结束时缺少唯一的 done 事件 %v", result)
	}
	return result
}

func decodeWave3[T any](t *testing.T, data json.RawMessage) T {
	t.Helper()
	var value T
	requireNoError(t, json.Unmarshal(data, &value))
	return value
}

func uploadWave3Document(t *testing.T, ctx context.Context, api integrationAPI, token, kbPath, name string, content []byte) model.Document {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	requireNoError(t, err)
	_, err = part.Write(content)
	requireNoError(t, err)
	requireNoError(t, form.Close())
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.url+kbPath+"/documents/upload", &body)
	requireNoError(t, err)
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := api.client.Do(request)
	requireNoError(t, err)
	raw, err := io.ReadAll(response.Body)
	requireNoError(t, err)
	requireNoError(t, response.Body.Close())
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("上传 %s 返回 %d %s", name, response.StatusCode, raw)
	}
	uploaded := decodeWave3[struct {
		Data service.UploadResult `json:"data"`
	}](t, raw).Data.Document
	documentPath := "/api/v1/documents/" + uploaded.ID
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		request, err := http.NewRequestWithContext(cleanup, http.MethodDelete, api.url+documentPath, nil)
		requireNoError(t, err)
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := api.client.Do(request)
		requireNoError(t, err)
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("清理文档 %s 返回状态 %d", name, response.StatusCode)
		}
	})
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		document := call[model.Document](t, api, http.MethodGet, documentPath, token, nil, http.StatusOK)
		if document.Status == "ready" {
			return document
		}
		if document.Status == "failed" {
			t.Fatalf("入库失败 %+v", document)
		}
		select {
		case <-timeout.C:
			t.Fatalf("等待 %s 入库超时", name)
		case <-ticker.C:
		}
	}
}

func waitWave3Memories(t *testing.T, ctx context.Context, api integrationAPI, token, query string) []model.UserMemory {
	t.Helper()
	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		matches := call[[]model.UserMemory](t, api, http.MethodGet, "/api/v1/memories?query="+url.QueryEscape(query), token, nil, http.StatusOK)
		if len(matches) > 0 {
			return matches
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-timeout.C:
			t.Fatalf("未收到包含 %s 的记忆", query)
		case <-ticker.C:
		}
	}
}
