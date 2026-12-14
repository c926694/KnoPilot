package collaboration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	MaxConcurrent = 3
	MaxMembers    = 16
	MaxFollowups  = 8
	Root          = "/root"
)

var taskPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
var ErrInactive = errors.New("当前任务没有运行")

type Scope struct {
	TenantID, UserID, ParentSessionID, ParentTraceID, GroupID string
	KBIDs                                                     []string
	Bus                                                       *event.EventBus
}

type ChildTask struct {
	RunID, GroupID, TaskName, Role, Prompt string
	History                                []string
	Scope                                  Scope
}

type ChildResult struct {
	Summary                                    string
	Iterations, PromptTokens, CompletionTokens int
}

type ChildExecutor func(context.Context, ChildTask) (ChildResult, error)
type Snapshot struct {
	Runs     []model.CollabRun     `json:"runs"`
	Messages []model.CollabMessage `json:"messages"`
}

type groupKey struct{ tenant, group string }

type Runtime struct {
	repo   *repository.CollabRepository
	mu     sync.Mutex
	groups map[groupKey]*group
}

type group struct {
	refs      int
	mu        sync.Mutex
	slots     chan struct{}
	changed   chan struct{}
	completed bool
	active    map[string]*execution
}

type execution struct {
	cancel context.CancelFunc
	done   chan struct{}
	run    model.CollabRun
	err    error
}

func NewRuntime(repo *repository.CollabRepository) *Runtime {
	return &Runtime{repo: repo, groups: make(map[groupKey]*group)}
}

// acquire 让等待者与后台任务共用分组，并在最后一次访问结束后释放分组。
func (r *Runtime) acquire(tenantID, groupID string) (*group, func()) {
	key := groupKey{tenantID, groupID}
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.groups[key]
	if g == nil {
		g = &group{slots: make(chan struct{}, MaxConcurrent), changed: make(chan struct{}), active: make(map[string]*execution)}
		r.groups[key] = g
	}
	g.refs++
	return g, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		g.refs--
		if g.refs == 0 {
			delete(r.groups, key)
		}
	}
}

// notify 在分组互斥期间唤醒所有已开始等待的调用。
func (g *group) notify() { close(g.changed); g.changed = make(chan struct{}) }

// emit 限制断开连接的订阅者对后台任务的影响。
func (s Scope) emit(ctx context.Context, kind string, value any) {
	if s.Bus == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.Bus.Emit(ctx, kind, value); err != nil && !errors.Is(err, event.ErrClosed) {
		slog.Warn("发送协作事件失败", "type", kind, "error", err)
	}
}

func (r *Runtime) List(ctx context.Context, tenantID, parentSessionID string) ([]model.CollabRun, error) {
	return r.repo.ListRunsBySession(ctx, tenantID, parentSessionID)
}

func (r *Runtime) Session(ctx context.Context, tenantID, sessionID string) (Snapshot, error) {
	runs, err := r.List(ctx, tenantID, sessionID)
	if err != nil {
		return Snapshot{}, err
	}
	messages, err := r.repo.ListMessagesBySession(ctx, tenantID, sessionID)
	return Snapshot{runs, messages}, err
}

// Members 仅允许当前会话的所有者访问当前协作组。
func (r *Runtime) Members(ctx context.Context, s Scope) ([]model.CollabRun, error) {
	if s.GroupID == "" || s.TenantID == "" || s.UserID == "" || s.ParentSessionID == "" {
		return nil, errors.New("协作范围不完整")
	}
	runs, err := r.repo.ListRunsByGroup(ctx, s.TenantID, s.GroupID)
	if err != nil {
		return nil, err
	}
	for _, v := range runs {
		if v.UserID != s.UserID || v.ParentSessionID != s.ParentSessionID {
			return nil, pgx.ErrNoRows
		}
	}
	return runs, nil
}

func validText(text string) bool { return strings.TrimSpace(text) != "" && len(text) <= 16000 }

func (r *Runtime) Spawn(ctx context.Context, s Scope, executor ChildExecutor, taskName, role, prompt string) (model.CollabRun, error) {
	if executor == nil || !taskPattern.MatchString(taskName) || !validText(prompt) {
		return model.CollabRun{}, errors.New("需要执行器、合法任务名称和 1 至 16000 字节的任务指令")
	}
	g, release := r.acquire(s.TenantID, s.GroupID)
	defer release()
	g.mu.Lock()
	defer g.mu.Unlock()
	runs, err := r.Members(ctx, s)
	if err != nil {
		return model.CollabRun{}, err
	}
	if len(runs) >= MaxMembers {
		return model.CollabRun{}, errors.New("协作组最多允许 16 个子任务")
	}
	for _, v := range runs {
		if v.TaskName == taskName {
			return model.CollabRun{}, errors.New("任务名称重复")
		}
	}
	v, err := r.repo.CreateRun(ctx, model.CollabRun{
		ID: uuid.NewString(), TenantID: s.TenantID, UserID: s.UserID,
		ParentSessionID: s.ParentSessionID, ParentTraceID: s.ParentTraceID, GroupID: s.GroupID,
		TaskName: taskName, Role: role, Prompt: prompt, KBIDs: append([]string{}, s.KBIDs...), Status: "queued",
	})
	if err != nil {
		return model.CollabRun{}, err
	}
	s.emit(ctx, event.AgentSpawned, v)
	r.start(ctx, s, executor, v, prompt, nil)
	return v, nil
}

// start 在释放分组互斥之前登记取消操作，排队期间也能中断。
func (r *Runtime) start(ctx context.Context, s Scope, executor ChildExecutor, v model.CollabRun, prompt string, history []string) {
	g, release := r.acquire(s.TenantID, s.GroupID)
	ctx, cancel := context.WithCancel(ctx)
	x := &execution{cancel: cancel, done: make(chan struct{})}
	g.active[v.ID] = x
	s.KBIDs = slices.Clone(v.KBIDs)
	task := ChildTask{RunID: v.ID, GroupID: s.GroupID, TaskName: v.TaskName, Role: v.Role, Prompt: prompt, History: history, Scope: s}
	go func() {
		defer release()
		defer cancel()
		started := time.Now()
		var result ChildResult
		var err error
		select {
		case g.slots <- struct{}{}:
			defer func() { <-g.slots }()
			result, err = r.execute(ctx, task, executor, v)
		case <-ctx.Done():
			err = ctx.Err()
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		defer close(x.done)
		delete(g.active, v.ID)
		v.Status = "succeeded"
		v.ResultSummary = result.Summary
		v.Iterations += result.Iterations
		v.PromptTokens += result.PromptTokens
		v.CompletionTokens += result.CompletionTokens
		v.DurationMS += time.Since(started).Milliseconds()
		if ctx.Err() != nil {
			v.Status = "interrupted"
			v.ErrorMessage = ctx.Err().Error()
		} else if err != nil {
			v.Status = "failed"
			v.ErrorMessage = err.Error()
		}
		// 父请求取消后也需要写入终态。
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		x.run, x.err = r.repo.UpdateRun(finish, v)
		if x.err != nil {
			slog.Error("保存协作任务结果失败", "run_id", v.ID, "error", x.err)
		} else {
			if v.Status == "interrupted" {
				s.emit(finish, event.AgentStatus, x.run)
			}
			s.emit(finish, event.AgentCompleted, x.run)
		}
		g.completed = true
		g.notify()
	}()
}

// execute 领取排队时收到的指导消息，执行器可在各轮之间通过 Inbox 读取后续消息。
func (r *Runtime) execute(ctx context.Context, task ChildTask, executor ChildExecutor, v model.CollabRun) (ChildResult, error) {
	v.Status = "running"
	v, err := r.repo.UpdateRun(ctx, v)
	if err != nil {
		return ChildResult{}, err
	}
	task.Scope.emit(ctx, event.AgentStatus, v)
	messages, err := r.Inbox(ctx, task)
	if err != nil {
		return ChildResult{}, err
	}
	for _, m := range messages {
		task.History = append(task.History, m.FromMember+": "+m.Content)
	}
	if err := ctx.Err(); err != nil {
		return ChildResult{}, err
	}
	return executor(ctx, task)
}

func (r *Runtime) Inbox(ctx context.Context, task ChildTask) ([]model.CollabMessage, error) {
	return r.repo.ConsumeMessages(ctx, task.Scope.TenantID, task.GroupID, task.TaskName)
}

func (r *Runtime) SendMessage(ctx context.Context, s Scope, fromMember, toMember, content string) (model.CollabMessage, error) {
	g, release := r.acquire(s.TenantID, s.GroupID)
	defer release()
	g.mu.Lock()
	defer g.mu.Unlock()
	runs, err := r.Members(ctx, s)
	if err != nil {
		return model.CollabMessage{}, err
	}
	members := map[string]bool{Root: true}
	for _, v := range runs {
		members[v.TaskName] = true
	}
	if !members[fromMember] || !members[toMember] || fromMember == toMember || !validText(content) {
		return model.CollabMessage{}, errors.New("收发成员或消息内容无效")
	}
	m, err := r.repo.CreateMessage(ctx, model.CollabMessage{ID: uuid.NewString(), TenantID: s.TenantID, ParentSessionID: s.ParentSessionID, GroupID: s.GroupID, FromMember: fromMember, ToMember: toMember, Content: content})
	if err != nil {
		return model.CollabMessage{}, err
	}
	s.emit(ctx, event.AgentMessage, m)
	if toMember == Root {
		g.notify()
	}
	return m, nil
}

func (r *Runtime) Followup(ctx context.Context, s Scope, executor ChildExecutor, target, message string) (model.CollabRun, error) {
	if target == Root || !validText(message) || executor == nil {
		return model.CollabRun{}, errors.New("追问目标、消息或执行器无效")
	}
	g, release := r.acquire(s.TenantID, s.GroupID)
	defer release()
	g.mu.Lock()
	defer g.mu.Unlock()
	runs, err := r.Members(ctx, s)
	if err != nil {
		return model.CollabRun{}, err
	}
	for _, v := range runs {
		if v.TaskName != target && v.ID != target {
			continue
		}
		m := model.CollabMessage{ID: uuid.NewString(), TenantID: s.TenantID, ParentSessionID: s.ParentSessionID, GroupID: s.GroupID, FromMember: Root, ToMember: v.TaskName, Content: message}
		if v.Status == "running" || v.Status == "queued" {
			m, err = r.repo.CreateMessage(ctx, m)
			if err != nil {
				return model.CollabRun{}, err
			}
			s.emit(ctx, event.AgentMessage, m)
			return v, nil
		}
		history, err := r.history(ctx, v)
		if err != nil {
			return model.CollabRun{}, err
		}
		v.Status = "queued"
		v.ErrorMessage = ""
		v.KBIDs = append([]string{}, s.KBIDs...)
		// 追问直接作为本轮指令传递，标记为已读并用独立 ID 前缀区分普通指导消息。
		m.ID = "followup_" + m.ID
		m.Consumed = true
		v, m, err = r.repo.QueueFollowup(ctx, v, m)
		if err != nil {
			return model.CollabRun{}, err
		}
		s.emit(ctx, event.AgentMessage, m)
		s.emit(ctx, event.AgentStatus, v)
		r.start(ctx, s, executor, v, message, history)
		return v, nil
	}
	return model.CollabRun{}, pgx.ErrNoRows
}

// history 只读取本成员参与的对话，按持久化的追问次数限制轮数。
func (r *Runtime) history(ctx context.Context, v model.CollabRun) ([]string, error) {
	messages, err := r.repo.ListMessagesByGroup(ctx, v.TenantID, v.GroupID)
	if err != nil {
		return nil, err
	}
	history := []string{v.Prompt}
	rounds := 0
	for _, m := range messages {
		if m.FromMember != v.TaskName && m.ToMember != v.TaskName {
			continue
		}
		if strings.HasPrefix(m.ID, "followup_") {
			rounds++
		}
		if m.Consumed || m.FromMember == v.TaskName {
			history = append(history, fmt.Sprintf("%s: %s", m.FromMember, m.Content))
		}
	}
	if rounds >= MaxFollowups {
		return nil, errors.New("每个任务最多追问 8 轮")
	}
	if v.ResultSummary != "" {
		history = append(history, v.ResultSummary)
	}
	return history, nil
}

func (r *Runtime) Interrupt(ctx context.Context, tenantID, userID, parentSessionID, target string) (model.CollabRun, error) {
	runs, err := r.List(ctx, tenantID, parentSessionID)
	if err != nil {
		return model.CollabRun{}, err
	}
	for _, v := range slices.Backward(runs) {
		if v.UserID != userID || (v.TaskName != target && v.ID != target) {
			continue
		}
		g, release := r.acquire(tenantID, v.GroupID)
		defer release()
		g.mu.Lock()
		x := g.active[v.ID]
		if x != nil {
			x.cancel()
		}
		g.mu.Unlock()
		if x == nil {
			return model.CollabRun{}, ErrInactive
		}
		select {
		case <-x.done:
			return x.run, x.err
		case <-ctx.Done():
			return model.CollabRun{}, ctx.Err()
		}
	}
	return model.CollabRun{}, pgx.ErrNoRows
}

func (r *Runtime) Wait(ctx context.Context, s Scope, timeout time.Duration) (Snapshot, error) {
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	timeout = max(time.Second, min(timeout, time.Minute))
	g, release := r.acquire(s.TenantID, s.GroupID)
	defer release()
	// 在查询之前订阅，确保查询期间的完成通知也能唤醒等待者。
	g.mu.Lock()
	changed, completed := g.changed, g.completed
	g.completed = false
	state, err := r.poll(ctx, s)
	g.mu.Unlock()
	if completed || err != nil || len(state.Messages) > 0 || !slices.ContainsFunc(state.Runs, func(v model.CollabRun) bool { return v.Status == "queued" || v.Status == "running" }) {
		return state, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	case <-changed:
		g.mu.Lock()
		g.completed = false
		g.mu.Unlock()
	case <-timer.C:
	}
	return r.poll(ctx, s)
}

// poll 验证组归属后领取父信箱中尚未读取的消息。
func (r *Runtime) poll(ctx context.Context, s Scope) (Snapshot, error) {
	runs, err := r.Members(ctx, s)
	if err != nil {
		return Snapshot{}, err
	}
	messages, err := r.repo.ConsumeMessages(ctx, s.TenantID, s.GroupID, Root)
	return Snapshot{runs, messages}, err
}
