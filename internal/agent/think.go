package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/llm"
)

func (s *runState) think(ctx context.Context, iteration int, definitions []llm.ToolDefinition) (llm.ChatResponse, error) {
	return s.stream(ctx, iteration, "llm_think", definitions)
}

func (s *runState) stream(ctx context.Context, iteration int, kind string, definitions []llm.ToolDefinition) (llm.ChatResponse, error) {
	start := time.Now()
	messages := make([]llm.Message, 0, len(s.messages))
	for _, message := range s.messages {
		messages = append(messages, message.Message)
	}
	if s.summary != "" {
		messages[0].Content += "\n历史对话摘要：\n" + s.summary
	}
	streamCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	activity := make(chan struct{}, 1)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		timer := time.NewTimer(s.compactor.Settings.StallTimeout)
		defer timer.Stop()
		for {
			select {
			case <-finished:
				return
			case <-streamCtx.Done():
				return
			case <-activity:
				timer.Reset(s.compactor.Settings.StallTimeout)
			case <-timer.C:
				cancel(ErrStreamStalled)
				return
			}
		}
	}()

	const toolPreambleBufferRunes = 120
	answerStartLen := s.answer.Len()
	bufferPreamble := len(definitions) > 0
	streamedAnswer := false
	var content, reasoning, pending strings.Builder
	var usage llm.Usage
	calls := make(map[int]llm.ToolCall)
	onDelta := func(delta llm.ChatResponse) error {
		select {
		case activity <- struct{}{}:
		default:
		}
		usage = largestUsage(usage, delta.Usage)
		for _, fragment := range delta.Message.ToolCalls {
			call := calls[fragment.Index]
			call.Index = fragment.Index
			call.ID += fragment.ID
			if fragment.Type != "" {
				call.Type = fragment.Type
			}
			call.Function.Name += fragment.Function.Name
			call.Function.Arguments += fragment.Function.Arguments
			calls[fragment.Index] = call
		}
		if text := delta.Message.ReasoningContent; text != "" {
			reasoning.WriteString(text)
			if err := s.emit(streamCtx, event.Thinking, map[string]any{"iteration": iteration, "content": text}); err != nil {
				return err
			}
		}
		if text := delta.Message.Content; text != "" {
			content.WriteString(text)
			if len(calls) == 0 {
				if !bufferPreamble || streamedAnswer {
					s.answer.WriteString(text)
					return s.emit(streamCtx, event.AnswerDelta, map[string]string{"delta": text})
				}
				pending.WriteString(text)
				if utf8.RuneCountInString(pending.String()) >= toolPreambleBufferRunes {
					flushed := pending.String()
					pending.Reset()
					streamedAnswer = true
					s.answer.WriteString(flushed)
					return s.emit(streamCtx, event.AnswerDelta, map[string]string{"delta": flushed})
				}
			}
		}
		return streamCtx.Err()
	}
	reply, err := s.provider.ChatStream(streamCtx, llm.ChatRequest{Messages: messages, Tools: definitions}, onDelta)
	if cause := context.Cause(streamCtx); cause != nil {
		err = cause
	}
	usage = largestUsage(usage, reply.Usage)
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	s.result.Usage.PromptTokens += usage.PromptTokens
	s.result.Usage.CompletionTokens += usage.CompletionTokens
	s.result.Usage.TotalTokens += usage.TotalTokens
	if err == nil {
		reply.Message.Role = "assistant"
		if len(calls) > 0 {
			reply.Message.ToolCalls = reply.Message.ToolCalls[:0]
			for _, call := range calls {
				reply.Message.ToolCalls = append(reply.Message.ToolCalls, call)
			}
			slices.SortFunc(reply.Message.ToolCalls, func(a, b llm.ToolCall) int { return a.Index - b.Index })
		}
		for i := range reply.Message.ToolCalls {
			call := &reply.Message.ToolCalls[i]
			if call.ID == "" {
				call.ID = uuid.NewString()
			}
			if call.Type == "" {
				call.Type = "function"
			}
		}
		if content.Len() > 0 {
			reply.Message.Content = content.String()
		}
		if len(reply.Message.ToolCalls) > 0 {
			if s.answer.Len() > answerStartLen {
				kept := s.answer.String()[:answerStartLen]
				s.answer.Reset()
				s.answer.WriteString(kept)
			}
			if trimmed := strings.TrimSpace(reply.Message.Content); trimmed != "" && reasoning.Len() == 0 && reply.Message.ReasoningContent == "" {
				data := map[string]any{"iteration": iteration, "content": trimmed}
				s.record(event.Thinking, data)
				err = s.emit(streamCtx, event.Thinking, data)
			}
		} else if pending.Len() > 0 {
			flushed := pending.String()
			pending.Reset()
			s.answer.WriteString(flushed)
			err = s.emit(streamCtx, event.AnswerDelta, map[string]string{"delta": flushed})
		} else if content.Len() == 0 && reply.Message.Content != "" {
			s.answer.WriteString(reply.Message.Content)
			err = s.emit(streamCtx, event.AnswerDelta, map[string]string{"delta": reply.Message.Content})
		}
	}
	if reasoning.Len() > 0 {
		reply.Message.ReasoningContent = reasoning.String()
	}
	if reply.Message.ReasoningContent != "" {
		data := map[string]any{"iteration": iteration, "content": reply.Message.ReasoningContent}
		s.record(event.Thinking, data)
		if reasoning.Len() == 0 && err == nil {
			err = s.emit(streamCtx, event.Thinking, data)
		}
	}
	status := "ok"
	var spanErr error
	if err != nil {
		status = "error"
		spanErr = err
	}
	s.recorder.Add(iteration, kind, kind, status, start, map[string]any{"message_count": len(messages), "tools_enabled": len(definitions) > 0},
		map[string]any{"reasoning": reply.Message.ReasoningContent, "content": reply.Message.Content,
			"tool_calls": reply.Message.ToolCalls, "finish_reason": reply.FinishReason}, usage, spanErr)
	return reply, err
}

func largestUsage(a, b llm.Usage) llm.Usage {
	return llm.Usage{PromptTokens: max(a.PromptTokens, b.PromptTokens),
		CompletionTokens: max(a.CompletionTokens, b.CompletionTokens), TotalTokens: max(a.TotalTokens, b.TotalTokens)}
}

func (s *runState) requireAnswer() error {
	if strings.TrimSpace(s.answer.String()) == "" {
		return fmt.Errorf("模型未返回最终回答")
	}
	return nil
}
