package agent

import (
	"context"
	"errors"
	"strings"
	"time"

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
	state.messages = append(state.messages, runtimeMessage{Message: llm.Message{Role: "system", Content: systemPrompt(input.Scope.Knowledge, input.Memories)}})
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

var ErrStreamStalled = errors.New("模型输出超过空闲等待时间")
