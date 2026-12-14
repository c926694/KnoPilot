package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/chenpeng/knopilot/internal/agent/collaboration"
	"github.com/chenpeng/knopilot/internal/agent/compaction"
	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/trace"
)

const DefaultMaxSteps = 8

type AgentStep struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type RunInput struct {
	Scope        tools.Scope
	TraceID      string
	Query        string
	History      []model.ChatMessage
	Summary      string
	CheckpointID string
	Checkpoint   func(ctx context.Context, summary, previousID, throughID string) error
	Memories     []model.UserMemory
	MaxSteps     int
	Bus          *event.EventBus
}

type RunResult struct {
	Answer     string
	Steps      []AgentStep
	Spans      []model.AgentTraceSpan
	Citations  []model.Citation
	Usage      llm.Usage
	Iterations int
}

type Engine struct {
	tools     tools.Dependencies
	approvals *hitl.Broker
	settings  compaction.Settings
}

func NewEngine(deps tools.Dependencies, approvals *hitl.Broker, settings compaction.Settings) *Engine {
	if settings.MaxContextTokens == 0 {
		settings.Enabled = true
		settings.MaxContextTokens = 32768
	}
	if settings.StallTimeout <= 0 {
		settings.StallTimeout = 30 * time.Second
	}
	return &Engine{tools: deps, approvals: approvals, settings: settings.Normalize()}
}

type runtimeMessage struct {
	llm.Message
	persistedID string
}

type runState struct {
	input             RunInput
	registry          *tools.ToolRegistry
	provider          llm.ChatProvider
	compactor         *compaction.Compactor
	recorder          trace.Recorder
	result            RunResult
	messages          []runtimeMessage
	summary           string
	checkpointSummary string
	checkpointID      string
	previousCall      string
	repeats           int
	answer            strings.Builder
}

func (e *Engine) Run(ctx context.Context, input RunInput, providers llm.Providers) (RunResult, error) {
	if !input.Scope.IsChild && input.Scope.EnableCollaboration && e.tools.Collab != nil {
		kbIDs := make([]string, 0, len(input.Scope.Knowledge))
		for _, kb := range input.Scope.Knowledge {
			kbIDs = append(kbIDs, kb.ID)
		}
		groupID := input.TraceID
		if groupID == "" {
			groupID = input.Scope.SessionID
		}
		input.Scope.CollabScope = collaboration.Scope{
			TenantID:        input.Scope.TenantID,
			UserID:          input.Scope.UserID,
			ParentSessionID: input.Scope.SessionID,
			ParentTraceID:   input.TraceID,
			GroupID:         groupID,
			KBIDs:           kbIDs,
			Bus:             input.Bus,
		}
		parentScope := input.Scope
		parentMaxSteps := input.MaxSteps
		input.Scope.ChildExecutor = func(childCtx context.Context, task collaboration.ChildTask) (collaboration.ChildResult, error) {
			return e.runChild(childCtx, parentScope, task, parentMaxSteps, providers)
		}
	}
	registry := e.tools.Registry(input.Scope)
	provider := providers.Chat
	var summarizer compaction.SummaryProvider
	if providers.ChatConfigured {
		summarizer = modelSummarizer{ChatProvider: provider}
	} else {
		provider = LocalPlanner{}
	}
	state := runState{
		input: input, registry: registry, provider: provider, compactor: compaction.New(e.settings, summarizer),
		recorder: trace.Recorder{TenantID: input.Scope.TenantID, SessionID: input.Scope.SessionID, TraceID: input.TraceID},
		result:   RunResult{Steps: []AgentStep{}, Citations: []model.Citation{}}, summary: input.Summary,
		checkpointSummary: input.Summary, checkpointID: input.CheckpointID,
	}
	state.messages = append(state.messages, runtimeMessage{Message: llm.Message{Role: "system", Content: systemPrompt(input.Scope, input.Memories)}})
	for _, message := range input.History {
		state.messages = append(state.messages, runtimeMessage{Message: llm.Message{Role: message.Role, Content: message.Content}, persistedID: message.ID})
	}
	state.messages = append(state.messages, runtimeMessage{Message: llm.Message{Role: "user", Content: input.Query}})
	if input.MaxSteps <= 0 {
		input.MaxSteps = DefaultMaxSteps
	}
	err := e.run(ctx, &state, input.MaxSteps)
	state.result.Answer = state.answer.String()
	state.result.Spans = state.recorder.Spans
	return state.result, err
}

func (e *Engine) run(ctx context.Context, state *runState, maxSteps int) error {
	definitions := state.registry.GetFunctionDefinitions()
	defs := make([]llm.ToolDefinition, 0, len(definitions))
	for _, def := range definitions {
		defs = append(defs, llm.ToolDefinition{Type: "function", Function: llm.FunctionDefinition{
			Name: def.Name, Description: def.Description, Parameters: def.Parameters}})
	}
	for iteration := 1; iteration <= maxSteps; iteration++ {
		state.result.Iterations = iteration
		if err := state.observe(ctx, iteration); err != nil {
			return err
		}
		response, err := state.think(ctx, iteration, defs)
		if err != nil {
			return err
		}
		if len(response.Message.ToolCalls) == 0 {
			if strings.TrimSpace(response.Message.Content) != "" {
				return nil
			}
			return state.finalize(ctx, iteration)
		}
		state.messages = append(state.messages, runtimeMessage{Message: response.Message})
		if err := e.act(ctx, state, iteration, response.Message.ToolCalls); err != nil {
			return err
		}
	}
	return state.finalize(ctx, maxSteps)
}

func (s *runState) emit(ctx context.Context, name string, data any) error {
	if name != event.AnswerDelta && name != event.Thinking && name != event.Citation {
		s.record(name, data)
	}
	return s.input.Bus.Emit(ctx, name, data)
}

func (s *runState) record(name string, data any) {
	s.result.Steps = append(s.result.Steps, AgentStep{Type: name, Data: data})
}

func (e *Engine) runChild(ctx context.Context, parent tools.Scope, task collaboration.ChildTask, maxSteps int, providers llm.Providers) (collaboration.ChildResult, error) {
	childScope := parent
	childScope.IsChild = true
	childScope.ChildName = task.TaskName
	childScope.CollabScope = task.Scope
	childScope.ChildExecutor = nil
	// 子 Agent 拥有独立事件流，不向父 SSE 推送零散正文增量，仅通过协作事件同步进展。
	childBus := event.NewEventBus(16)
	defer childBus.Close()
	query := task.Prompt
	if task.Role != "" {
		query = "你的角色：" + task.Role + "\n\n任务说明：\n" + query
	}
	if len(task.History) > 0 {
		query = "过往协作上下文：\n" + strings.Join(task.History, "\n---\n") + "\n\n当前追问指令：\n" + query
	}
	if e.tools.Collab != nil {
		if inbox, err := e.tools.Collab.Inbox(ctx, task); err == nil && len(inbox) > 0 {
			notes := make([]string, 0, len(inbox))
			for _, msg := range inbox {
				notes = append(notes, msg.FromMember+": "+msg.Content)
			}
			query += "\n\n父 Agent 补充指导：\n" + strings.Join(notes, "\n")
		}
	}
	childSteps := maxSteps
	if childSteps <= 0 || childSteps > 6 {
		childSteps = 6
	}
	res, err := e.Run(ctx, RunInput{
		Scope:    childScope,
		TraceID:  task.RunID,
		Query:    query,
		MaxSteps: childSteps,
		Bus:      childBus,
	}, providers)
	return collaboration.ChildResult{
		Summary:          strings.TrimSpace(res.Answer),
		Iterations:       res.Iterations,
		PromptTokens:     res.Usage.PromptTokens,
		CompletionTokens: res.Usage.CompletionTokens,
	}, err
}

var ErrStreamStalled = errors.New("模型输出超过空闲等待时间")
