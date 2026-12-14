package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/agent"
	"github.com/chenpeng/knopilot/internal/agent/hitl"
	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/memory"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
)

type SessionDetail struct {
	Session  model.ChatSession   `json:"session"`
	Messages []model.ChatMessage `json:"messages"`
}

type ChatInput struct {
	Query               string   `json:"query"`
	KBIDs               []string `json:"kb_ids"`
	EnableWebSearch     bool     `json:"enable_web_search"`
	EnableSandbox       bool     `json:"enable_sandbox"`
	EnableCollaboration bool     `json:"enable_collaboration"`
	MaxSteps            int      `json:"max_steps"`
}

type ChatTurn struct {
	session   model.ChatSession
	history   []model.ChatMessage
	knowledge []model.KnowledgeBase
	input     ChatInput
}

type ChatService struct {
	chats     *repository.ChatRepository
	knowledge *repository.KnowledgeBaseRepository
	providers *llm.ProviderResolver
	engine    *agent.Engine
	approvals *repository.ApprovalRepository
	broker    *hitl.Broker
	memories  *memory.Service
	worker    *memory.Worker
}

func NewChatService(chats *repository.ChatRepository, knowledge *repository.KnowledgeBaseRepository, providers *llm.ProviderResolver,
	engine *agent.Engine, approvals *repository.ApprovalRepository, broker *hitl.Broker, memories *memory.Service, worker *memory.Worker) *ChatService {
	return &ChatService{chats: chats, knowledge: knowledge, providers: providers, engine: engine,
		approvals: approvals, broker: broker, memories: memories, worker: worker}
}

func (s *ChatService) Create(ctx context.Context, tenantID, userID, title string, kbIDs []string) (model.ChatSession, error) {
	if title == "" {
		title = "新对话"
	}
	if len(kbIDs) > 0 {
		// 确保会话只绑定当前用户可以访问的知识库。
		if _, err := s.visibleKnowledge(ctx, tenantID, userID, kbIDs); err != nil {
			return model.ChatSession{}, err
		}
	}
	if kbIDs == nil {
		kbIDs = []string{}
	}
	return s.chats.Create(ctx, model.ChatSession{ID: uuid.NewString(), TenantID: tenantID, UserID: userID, Title: title, KBIDs: kbIDs})
}

func (s *ChatService) List(ctx context.Context, tenantID, userID string) ([]model.ChatSession, error) {
	return s.chats.List(ctx, tenantID, userID)
}

func (s *ChatService) Get(ctx context.Context, tenantID, userID, id string) (SessionDetail, error) {
	session, err := s.chats.Get(ctx, tenantID, userID, id)
	if err != nil {
		return SessionDetail{}, err
	}
	messages, err := s.chats.Messages(ctx, tenantID, id)
	return SessionDetail{Session: session, Messages: messages}, err
}

func (s *ChatService) Update(ctx context.Context, tenantID, userID, id string, title *string, kbIDs *[]string) (model.ChatSession, error) {
	if kbIDs != nil && len(*kbIDs) > 0 {
		// 更新绑定时重新核对知识库访问权限。
		if _, err := s.visibleKnowledge(ctx, tenantID, userID, *kbIDs); err != nil {
			return model.ChatSession{}, err
		}
	}
	return s.chats.Update(ctx, tenantID, userID, id, title, kbIDs)
}

func (s *ChatService) Delete(ctx context.Context, tenantID, userID, id string) error {
	return s.chats.Delete(ctx, tenantID, userID, id)
}

func (s *ChatService) Prepare(ctx context.Context, tenantID, userID, id string, input ChatInput) (ChatTurn, error) {
	// 在开始事件流前确认会话权限并读取可用于本轮的历史。
	detail, err := s.Get(ctx, tenantID, userID, id)
	if err != nil {
		return ChatTurn{}, err
	}
	ids := input.KBIDs
	if ids == nil {
		ids = detail.Session.KBIDs
	}
	// 每轮重新确认所选知识库权限，避免使用已撤销的访问范围。
	knowledge, err := s.visibleKnowledge(ctx, tenantID, userID, ids)
	if err != nil {
		return ChatTurn{}, err
	}
	return ChatTurn{session: detail.Session, history: detail.Messages, knowledge: knowledge, input: input}, nil
}

func (s *ChatService) Stream(ctx context.Context, turn ChatTurn, bus *event.EventBus) error {
	session, input := turn.session, turn.input
	main := model.AgentTrace{ID: uuid.NewString(), TenantID: session.TenantID, UserID: session.UserID, SessionID: session.ID,
		Query: input.Query, CreatedAt: time.Now(), Status: "running"}
	userMessage := model.ChatMessage{ID: uuid.NewString(), TenantID: session.TenantID, SessionID: session.ID, Role: "user",
		Content: input.Query, Citations: []model.Citation{}, AgentSteps: json.RawMessage("[]"), TraceID: main.ID}
	if err := s.chats.StartTurn(ctx, userMessage, main); err != nil {
		return err
	}
	if len(turn.history) == 0 {
		s.nameSessionFromQuery(ctx, session, input.Query)
	}
	// 执行本轮对话并保留成功、中断或错误时已记录的步骤。
	result, runErr := s.runTurn(ctx, turn, main.ID, bus)
	main.FinalAnswer, main.StepCount = result.Answer, result.Iterations
	main.PromptTokens, main.CompletionTokens, main.TotalTokens = result.Usage.PromptTokens, result.Usage.CompletionTokens, result.Usage.TotalTokens
	main.DurationMS = time.Since(main.CreatedAt).Milliseconds()
	main.Status = "completed"
	var assistant *model.ChatMessage
	if runErr == nil {
		steps, err := json.Marshal(result.Steps)
		if err != nil {
			return err
		}
		main.MessageID = uuid.NewString()
		assistant = &model.ChatMessage{ID: main.MessageID, TenantID: session.TenantID, SessionID: session.ID, Role: "assistant",
			Content: result.Answer, Citations: result.Citations, AgentSteps: steps, TraceID: main.ID,
			PromptTokens: main.PromptTokens, CompletionTokens: main.CompletionTokens}
	} else {
		main.Status = "failed"
		if ctx.Err() != nil {
			main.Status = "cancelled"
		}
		main.ErrorMessage = runErr.Error()
	}
	// 客户端断开时仍保存已执行步骤，用以回放中断原因。
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if err := s.chats.FinishTurn(persist, assistant, main, result.Spans); err != nil {
		return errors.Join(runErr, err)
	}
	if runErr != nil {
		return runErr
	}
	if err := s.worker.Enqueue(persist, memory.Task{TenantID: session.TenantID, UserID: session.UserID, SessionID: session.ID, MessageID: userMessage.ID}); err != nil {
		slog.ErrorContext(persist, "投递记忆提炼任务失败", "session_id", session.ID, "error", err)
	}
	return bus.Emit(ctx, event.Done, map[string]any{"message_id": assistant.ID, "trace_id": main.ID,
		"citations": result.Citations, "usage": result.Usage})
}

// 根据首轮问题命名仍使用默认标题的会话。
func (s *ChatService) nameSessionFromQuery(ctx context.Context, session model.ChatSession, query string) {
	switch session.Title {
	case "", "新对话", "新会话":
		characters := []rune(strings.Join(strings.Fields(query), " "))
		title := string(characters[:min(24, len(characters))])
		if _, err := s.chats.Update(ctx, session.TenantID, session.UserID, session.ID, &title, nil); err != nil {
			slog.WarnContext(ctx, "自动更新会话标题失败", "session_id", session.ID, "error", err)
		}
	}
}

func (s *ChatService) runTurn(ctx context.Context, turn ChatTurn, traceID string, bus *event.EventBus) (agent.RunResult, error) {
	session, input := turn.session, turn.input
	providers, err := s.providers.Resolve(ctx, session.TenantID, "")
	if err != nil {
		return agent.RunResult{}, err
	}
	memories, err := s.memories.Search(ctx, session.TenantID, session.UserID, input.Query, 4)
	if err != nil {
		return agent.RunResult{}, err
	}
	history := turn.history
	if session.CompactedUntilMsgID != "" {
		index := slices.IndexFunc(history, func(message model.ChatMessage) bool { return message.ID == session.CompactedUntilMsgID })
		if index >= 0 {
			history = history[index+1:]
		}
	}
	return s.engine.Run(ctx, agent.RunInput{
		Scope: tools.Scope{TenantID: session.TenantID, UserID: session.UserID, SessionID: session.ID, Knowledge: turn.knowledge,
			EnableWebSearch: input.EnableWebSearch, EnableSandbox: input.EnableSandbox, EnableCollaboration: input.EnableCollaboration},
		TraceID: traceID, Query: input.Query, History: history, Summary: session.CompactionSummary,
		CheckpointID: session.CompactedUntilMsgID, Memories: memories, MaxSteps: input.MaxSteps, Bus: bus,
		Checkpoint: func(ctx context.Context, summary, previousID, throughID string) error {
			return s.chats.Checkpoint(ctx, session, summary, previousID, throughID)
		},
	}, providers)
}

func (s *ChatService) ListApprovals(ctx context.Context, tenantID, userID, status string) ([]model.AgentApproval, error) {
	return s.approvals.List(ctx, tenantID, userID, status)
}

func (s *ChatService) ResolveApproval(ctx context.Context, tenantID, userID, id string, approved bool, note string) (model.AgentApproval, error) {
	return s.broker.Resolve(ctx, id, tenantID, userID, approved, note)
}

func (s *ChatService) ExtractMemories(ctx context.Context, tenantID, userID, id string) error {
	if _, err := s.chats.Get(ctx, tenantID, userID, id); err != nil {
		return err
	}
	return s.worker.Enqueue(ctx, memory.Task{TenantID: tenantID, UserID: userID, SessionID: id})
}

func (s *ChatService) visibleKnowledge(ctx context.Context, tenantID, userID string, ids []string) ([]model.KnowledgeBase, error) {
	if len(ids) == 0 {
		return s.knowledge.ListVisible(ctx, tenantID, userID)
	}
	knowledge, err := s.knowledge.ListVisibleByIDs(ctx, tenantID, userID, ids)
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(knowledge))
	for _, kb := range knowledge {
		visible[kb.ID] = true
	}
	for _, id := range ids {
		if !visible[id] {
			return nil, ErrNotFound
		}
	}
	return knowledge, nil
}
