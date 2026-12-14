package collaboration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/handler"
	"github.com/chenpeng/knopilot/internal/middleware"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/auth"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCollaboration(t *testing.T) {
	t.Chdir("../../..")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg, err := config.Load()
	must(t, err)
	admin, err := pgx.Connect(ctx, cfg.DatabaseURL)
	must(t, err)
	t.Cleanup(func() { must(t, admin.Close(context.Background())) })
	name := "knopilot_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{name}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+identifier)
	must(t, err)
	t.Cleanup(func() { _, err := admin.Exec(context.Background(), "DROP DATABASE "+identifier); must(t, err) })
	u, err := url.Parse(cfg.DatabaseURL)
	must(t, err)
	u.Path, u.RawPath = "/"+name, ""
	pool, err := db.Open(ctx, u.String())
	must(t, err)
	t.Cleanup(pool.Close)
	jwt := auth.NewJWT(cfg.JWTSecret, time.Hour)
	accounts := service.NewAuthService(pool, jwt)
	owner, err := accounts.Register(ctx, service.RegisterInput{Username: "owner", Password: "a", TenantID: "owner", TenantName: "工作组"})
	must(t, err)

	other, err := accounts.Register(ctx, service.RegisterInput{Username: "other", Password: "a", TenantID: "other", TenantName: "其他工作组"})
	must(t, err)
	peer, err := accounts.Register(ctx, service.RegisterInput{Username: "peer", Password: "a", TenantID: owner.User.TenantID})
	must(t, err)
	settings := model.DefaultKnowledgeBaseSettings()
	settings.Name = "协作资料"
	kb, err := service.NewKnowledgeBaseService(repository.NewKnowledgeBaseRepository(pool), nil).Create(ctx, owner.User.TenantID, owner.User.ID, settings)
	must(t, err)
	chats := repository.NewChatRepository(pool)
	session, err := chats.Create(ctx, model.ChatSession{ID: uuid.NewString(), TenantID: owner.User.TenantID, UserID: owner.User.ID, Title: "协作查询", KBIDs: []string{kb.ID}})
	must(t, err)
	repo := repository.NewCollabRepository(pool)
	rt := collaboration.NewRuntime(repo)
	bus := event.NewEventBus(256)
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Cancel()
	s := collaboration.Scope{TenantID: session.TenantID, UserID: session.UserID, ParentSessionID: session.ID, ParentTraceID: uuid.NewString(), GroupID: uuid.NewString(), KBIDs: session.KBIDs, Bus: bus}
	var running, peak atomic.Int32
	started := make(chan struct{}, 32)
	gate := make(chan struct{})
	lookup := func(ctx context.Context, task collaboration.ChildTask) (collaboration.ChildResult, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		started <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			return collaboration.ChildResult{}, ctx.Err()
		}
		current, err := chats.Get(ctx, task.Scope.TenantID, task.Scope.UserID, task.Scope.ParentSessionID)
		if err != nil {
			return collaboration.ChildResult{}, err
		}
		if !slices.Equal(task.Scope.KBIDs, current.KBIDs) {
			return collaboration.ChildResult{}, fmt.Errorf("任务 %s 授权范围错误", task.TaskName)
		}
		return collaboration.ChildResult{Summary: current.Title, Iterations: 1}, nil
	}
	for i := range 4 {
		_, err = rt.Spawn(ctx, s, lookup, fmt.Sprintf("query_%d", i), "研究员", "查询会话标题")
		must(t, err)
	}
	for range 3 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	queued, err := rt.Members(ctx, s)
	must(t, err)
	if len(queued) != 4 || !slices.ContainsFunc(queued, func(v model.CollabRun) bool { return v.Status == "queued" }) {
		t.Fatalf("任务排队异常：%+v", queued)
	}
	close(gate)
	waitAll := func(count int) {
		t.Helper()
		for {
			state, err := rt.Wait(ctx, s, time.Second)
			must(t, err)
			if len(state.Runs) != count {
				t.Fatalf("任务数量异常：%d", len(state.Runs))
			}
			finished := 0
			for _, v := range state.Runs {
				switch v.Status {
				case "queued", "running":
					continue
				case "succeeded":
					if v.ResultSummary != session.Title || !slices.Equal(v.KBIDs, s.KBIDs) {
						t.Fatalf("任务结果错误：%+v", v)
					}
					finished++
				default:
					t.Fatalf("任务异常：%+v", v)
				}
			}
			if finished == count {
				return
			}
		}
	}
	waitAll(4)
	if peak.Load() != 3 {
		t.Fatalf("并发峰值：%d", peak.Load())
	}
	for _, bad := range []string{"query_0", "Bad", "/root"} {
		if _, err := rt.Spawn(ctx, s, lookup, bad, "", "查询"); err == nil {
			t.Fatal("允许重复或非法名称", bad)
		}
	}
	if _, err := rt.Spawn(ctx, s, lookup, "long", "", strings.Repeat("文", 5400)); err == nil {
		t.Fatal("允许超长指令")
	}
	for i := 4; i < 16; i++ {
		_, err := rt.Spawn(ctx, s, lookup, fmt.Sprintf("query_%d", i), "研究员", "查询会话标题")
		must(t, err)
	}
	if _, err := rt.Spawn(ctx, s, lookup, "extra", "", "查询"); err == nil {
		t.Fatal("允许超过 16 个成员")
	}
	waitAll(16)
	s.GroupID = uuid.NewString()
	active := make(chan collaboration.ChildTask, 2)
	monitor := func(ctx context.Context, task collaboration.ChildTask) (collaboration.ChildResult, error) {
		if task.Prompt == "查询会话标题" {
			return lookup(ctx, task)
		}
		active <- task
		<-ctx.Done()
		return collaboration.ChildResult{}, ctx.Err()
	}
	root := tools.NewToolRegistry()
	child := tools.NewToolRegistry()
	tools.RegisterCollaborationTools(root, rt, s, monitor, false, "")
	tools.RegisterCollaborationTools(child, rt, s, monitor, true, "report")
	if len(root.ListTools()) != 6 || !slices.Equal(child.ListTools(), []string{"send_message"}) {
		t.Fatalf("工具范围错误：%v %v", root.ListTools(), child.ListTools())
	}
	call := func(reg *tools.ToolRegistry, name, args string) *tools.ToolResult {
		t.Helper()
		result, err := reg.ExecuteTool(ctx, name, json.RawMessage(args))
		must(t, err)
		if !result.Success {
			t.Fatal(result.Error)
		}
		return result
	}
	call(root, "spawn_agent", `{"task_name":"report","role":"研究员","prompt":"查询会话标题","kb_ids":["unauthorized"]}`)
	waitAll(1)
	call(root, "followup_task", `{"target":"report","message":"等待进一步指令"}`)
	var task collaboration.ChildTask
	select {
	case task = <-active:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !slices.Contains(task.History, session.Title) || !slices.Equal(task.Scope.KBIDs, s.KBIDs) {
		t.Fatalf("追问上下文错误：%+v", task)
	}
	call(root, "send_message", `{"to":"report","content":"复核会话"}`)
	call(root, "followup_task", `{"target":"report","message":"等待确认"}`)
	inbox, err := rt.Inbox(ctx, task)
	must(t, err)
	if len(inbox) != 2 || inbox[0].Content != "复核会话" || inbox[1].Content != "等待确认" {
		t.Fatalf("指导消息错误：%+v", inbox)
	}
	if res, _ := child.ExecuteTool(ctx, "spawn_agent", json.RawMessage(`{}`)); res.Success {
		t.Fatal("允许嵌套派生")
	}
	if res, _ := child.ExecuteTool(ctx, "send_message", json.RawMessage(`{"to":"report","content":"消息"}`)); res.Success {
		t.Fatal("允许子任务向其他成员发送消息")
	}
	waiting := make(chan *tools.ToolResult, 1)
	go func() {
		result, _ := root.ExecuteTool(ctx, "wait_agent", json.RawMessage(`{"timeout_seconds":10}`))
		waiting <- result
	}()
	call(child, "send_message", `{"to":"/root","content":"已复核"}`)
	select {
	case result := <-waiting:
		if !result.Success {
			t.Fatal(result.Error)
		}
		state := result.Data["snapshot"].(collaboration.Snapshot)
		if len(state.Messages) != 1 || !state.Messages[0].Consumed || state.Messages[0].Content != "已复核" {
			t.Fatalf("父信箱错误：%+v", state)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("消息未及时唤醒等待者")
	}
	remaining, err := repo.ConsumeMessages(ctx, s.TenantID, s.GroupID, collaboration.Root)
	must(t, err)
	if len(remaining) != 0 {
		t.Fatal("重复领取消息")
	}
	interrupted := call(root, "interrupt_agent", `{"target":"report"}`).Data["run"].(model.CollabRun)
	if interrupted.Status != "interrupted" {
		t.Fatal(interrupted)
	}
	call(root, "followup_task", `{"target":"report","message":"等待新的指令"}`)
	select {
	case task = <-active:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler.RegisterCollabRoutes(router.Group("/api/v1", middleware.Authenticate(jwt)), rt, chats)
	server := httptest.NewServer(router)
	defer server.Close()
	base := server.URL + "/api/v1/sessions/" + session.ID + "/agents"
	request := func(method, url, token string, status int) json.RawMessage {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		must(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := server.Client().Do(req)
		must(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s 返回 %d，期望 %d", url, resp.StatusCode, status)
		}
		var body struct {
			Data json.RawMessage `json:"data"`
		}
		must(t, json.NewDecoder(resp.Body).Decode(&body))
		return body.Data
	}
	interruptURL := base + "/" + task.RunID + "/interrupt"
	for _, token := range []string{peer.Token, other.Token} {
		request(http.MethodGet, base, token, http.StatusNotFound)
		request(http.MethodPost, interruptURL, token, http.StatusNotFound)
	}
	var state collaboration.Snapshot
	must(t, json.Unmarshal(request(http.MethodGet, base, owner.Token, http.StatusOK), &state))
	if len(state.Runs) != 17 || len(state.Messages) != 5 || state.Runs[16].Status != "running" {
		t.Fatalf("会话任务或消息数量异常：%d %d", len(state.Runs), len(state.Messages))
	}
	var stopped model.CollabRun
	must(t, json.Unmarshal(request(http.MethodPost, interruptURL, owner.Token, http.StatusOK), &stopped))
	if stopped.ID != task.RunID || stopped.Status != "interrupted" {
		t.Fatalf("中断结果错误：%+v", stopped)
	}
	for i := 2; i < 8; i++ {
		_, err = rt.Followup(ctx, s, lookup, "report", "查询会话标题")
		must(t, err)
		waitAll(1)
	}
	if _, err = rt.Followup(ctx, s, lookup, "report", "查询会话标题"); err == nil {
		t.Fatal("允许超过 8 轮追问")
	}
	seen := map[string]bool{}
	for len(sub.Events) > 0 {
		e := <-sub.Events
		switch v := e.Data.(type) {
		case model.CollabRun:
			if v.ID == task.RunID {
				seen[e.Type+":"+v.Status] = true
			}
		case model.CollabMessage:
			if v.Content == "已复核" {
				seen[e.Type] = true
			}
		}
	}
	for _, key := range []string{event.AgentSpawned + ":queued", event.AgentStatus + ":running", event.AgentStatus + ":interrupted", event.AgentMessage, event.AgentCompleted + ":interrupted", event.AgentCompleted + ":succeeded"} {
		if !seen[key] {
			t.Errorf("缺少事件 %s", key)
		}
	}

	// 让三个执行器等待取消，第四个任务保持排队。
	s.GroupID = uuid.NewString()
	for i := range 3 {
		_, err := rt.Spawn(ctx, s, monitor, fmt.Sprintf("watch_%d", i), "观察员", "等待通知")
		must(t, err)
		select {
		case <-active:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	queuedRun, err := rt.Spawn(ctx, s, lookup, "queued", "研究员", "查询会话标题")
	must(t, err)
	stopped, err = rt.Interrupt(ctx, s.TenantID, s.UserID, session.ID, queuedRun.ID)
	must(t, err)
	if stopped.Status != "interrupted" || stopped.Iterations != 0 {
		t.Fatalf("排队任务中断异常：%+v", stopped)
	}
	for i := range 3 {
		_, err = rt.Interrupt(ctx, s.TenantID, s.UserID, session.ID, fmt.Sprintf("watch_%d", i))
		must(t, err)
	}
	s.GroupID = uuid.NewString()
	readRun := func(ctx context.Context, task collaboration.ChildTask) (collaboration.ChildResult, error) {
		v, err := repo.GetRun(ctx, task.Scope.TenantID, task.Prompt)
		return collaboration.ChildResult{Summary: v.ResultSummary}, err
	}
	_, err = rt.Spawn(ctx, s, readRun, "missing", "研究员", uuid.NewString())
	must(t, err)
	state, err = rt.Wait(ctx, s, time.Second)
	must(t, err)
	if len(state.Runs) != 1 || state.Runs[0].Status != "failed" || state.Runs[0].ErrorMessage == "" {
		t.Fatalf("失败状态异常：%+v", state)
	}
}
