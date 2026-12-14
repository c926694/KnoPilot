package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
)

type toolExecution struct {
	call       llm.ToolCall
	tool       tools.Tool
	args       json.RawMessage
	result     *tools.ToolResult
	err        error
	start      time.Time
	durationMS int64
}

func (e *Engine) act(ctx context.Context, s *runState, iteration int, calls []llm.ToolCall) error {
	outcomes := make([]toolExecution, len(calls))
	var group errgroup.Group
	group.SetLimit(8)
	startBatch := 0
	flush := func(end int) error {
		if err := group.Wait(); err != nil {
			return err
		}
		for index := startBatch; index < end; index++ {
			if err := s.observeTool(ctx, iteration, &outcomes[index]); err != nil {
				return err
			}
		}
		startBatch = end
		return nil
	}
	for index, call := range calls {
		name := call.Function.Name
		requiresApproval := s.registry.RequiresApproval(name)
		serial := requiresApproval || !s.registry.ConcurrentSafe(name)
		if serial {
			if err := flush(index); err != nil {
				return err
			}
		}
		current := &outcomes[index]
		current.call = call
		current.start = time.Now()
		current.tool, current.err = s.registry.GetTool(name)
		if current.err == nil {
			current.args, current.err = tools.PrepareArgs(current.tool, json.RawMessage(call.Function.Arguments))
		}
		if current.err == nil && s.repeated(name, current.args) {
			current.err = errors.New("已拦截连续重复的工具调用。请改变检索词、筛选条件或处理方式。")
		}
		args := any(current.args)
		if current.args == nil {
			args = call.Function.Arguments
		}
		if err := s.emit(ctx, event.ToolCall, map[string]any{"iteration": iteration, "call_id": call.ID, "tool_name": name, "args": args}); err != nil {
			_ = group.Wait()
			return err
		}
		if !serial {
			group.Go(func() error {
				current.execute(ctx, s.registry)
				return nil
			})
			continue
		}
		if current.err == nil && requiresApproval {
			start := time.Now()
			var approval model.AgentApproval
			if e.approvals == nil {
				current.err = errors.New("审批服务不可用")
			} else {
				approval, current.err = e.approvals.RequestApproval(ctx, hitl.Request{
					TenantID: s.input.Scope.TenantID, UserID: s.input.Scope.UserID, SessionID: s.input.Scope.SessionID,
					TraceID: s.input.TraceID, ToolName: name, ToolArgs: current.args, Reason: current.tool.Description(),
					Bus: s.input.Bus, Record: s.record,
				})
			}
			status := "ok"
			if current.err != nil {
				status = "blocked"
			}
			s.recorder.Add(iteration, "hitl", name, status, start, current.args, map[string]any{
				"approval_id": approval.ID, "approved": approval.Status == "approved", "note": approval.DecisionNote,
			}, llm.Usage{}, current.err)
		}
		current.execute(ctx, s.registry)
		if err := flush(index + 1); err != nil {
			return err
		}
	}
	if err := flush(len(outcomes)); err != nil {
		return err
	}
	return ctx.Err()
}

func (a *toolExecution) execute(ctx context.Context, registry *tools.ToolRegistry) {
	start := time.Now()
	if a.err == nil {
		a.result, a.err = registry.ExecutePrepared(ctx, a.tool, a.args)
	}
	a.durationMS = time.Since(start).Milliseconds()
	if a.result == nil {
		a.result = &tools.ToolResult{Success: false, Error: a.err.Error()}
	}
}

func (s *runState) observeTool(ctx context.Context, iteration int, execution *toolExecution) error {
	result := execution.result
	call := execution.call
	name := call.Function.Name
	citations := s.registerCitations(result)
	if result.Output == "" {
		result.Output = result.Error
	}
	payload := map[string]any{"iteration": iteration, "call_id": call.ID, "tool_name": name,
		"success": result.Success, "duration_ms": execution.durationMS, "output": result.Output, "data": result.Data}
	if result.Error != "" {
		payload["error"] = result.Error
	}
	status := "ok"
	if !result.Success {
		status = "error"
	}
	s.recorder.Add(iteration, "tool_call", name, status, execution.start, execution.args, payload, llm.Usage{}, execution.err)
	if retrieval, ok := result.Data["retrieval_trace"]; ok {
		s.recorder.Add(iteration, "retrieval", name, status, execution.start, execution.args, retrieval, llm.Usage{}, execution.err)
	}
	if err := s.emit(ctx, event.ToolResult, payload); err != nil {
		return err
	}
	if len(citations) > 0 {
		if err := s.emit(ctx, event.Citation, map[string]any{"citations": citations}); err != nil {
			return err
		}
	}
	observation := toolObservation{Success: result.Success, Output: result.Output, Error: result.Error, Data: map[string]any{}}
	for _, key := range []string{"citations", "retry_recommended", "documents", "table_name", "columns", "rows"} {
		if value, ok := result.Data[key]; ok {
			observation.Data[key] = value
		}
	}
	content, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	s.messages = append(s.messages, runtimeMessage{Message: llm.Message{Role: "tool", Content: string(content), ToolCallID: call.ID}})
	return nil
}

type toolObservation struct {
	Success bool           `json:"success"`
	Output  string         `json:"output"`
	Error   string         `json:"error,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

var numberedSource = regexp.MustCompile(`(?m)^\[([0-9]+)\]`)

func (s *runState) registerCitations(result *tools.ToolResult) []model.Citation {
	sources, ok := result.Data["citations"].([]model.Citation)
	if !ok || len(sources) == 0 {
		return nil
	}
	numbering := make(map[int]int, len(sources))
	registered := make([]model.Citation, 0, len(sources))
	fresh := make([]model.Citation, 0, len(sources))
	for _, source := range sources {
		original := source.Index
		for _, known := range s.result.Citations {
			if known.DocID == source.DocID && known.ChunkID == source.ChunkID && known.StartOffset == source.StartOffset && known.EndOffset == source.EndOffset {
				source.Index = known.Index
				numbering[original] = source.Index
				break
			}
		}
		if _, found := numbering[original]; !found {
			source.Index = len(s.result.Citations) + 1
			s.result.Citations = append(s.result.Citations, source)
			fresh = append(fresh, source)
			numbering[original] = source.Index
		}
		registered = append(registered, source)
	}
	result.Data["citations"] = registered
	result.Output = numberedSource.ReplaceAllStringFunc(result.Output, func(label string) string {
		index, _ := strconv.Atoi(label[1 : len(label)-1])
		if updated := numbering[index]; updated > 0 {
			return fmt.Sprintf("[%d]", updated)
		}
		return label
	})
	return fresh
}
