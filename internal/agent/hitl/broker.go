package hitl

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/redis"
	"github.com/chenpeng/knopilot/internal/repository"
)

const wakeChannel = "knopilot:hitl:wake"

var (
	ErrApprovalNotFound = errors.New("审批单不存在")
	ErrApprovalResolved = repository.ErrApprovalResolved
	ErrRejected         = errors.New("审批被拒绝")
)

type ApprovalStore interface {
	Create(context.Context, model.AgentApproval) error
	Get(ctx context.Context, tenantID, userID, id string) (model.AgentApproval, error)
	Resolve(ctx context.Context, tenantID, userID, id, status, note string) (model.AgentApproval, error)
}

type Request struct {
	TenantID  string
	UserID    string
	SessionID string
	TraceID   string
	ToolName  string
	ToolArgs  json.RawMessage
	Reason    string
	Timeout   time.Duration
	Bus       *event.EventBus
	Record    func(string, any)
}

type Broker struct {
	store ApprovalStore
	cache *redis.Client
	mu    sync.Mutex
	wait  map[string]chan struct{}
}

func NewBroker(store ApprovalStore, cache *redis.Client) *Broker {
	return &Broker{store: store, cache: cache, wait: make(map[string]chan struct{})}
}

func (b *Broker) Listen(ctx context.Context) error {
	if b.cache == nil {
		return nil
	}
	subscription := b.cache.Subscribe(ctx, wakeChannel)
	if _, err := subscription.Receive(ctx); err != nil {
		subscription.Close()
		return err
	}
	go func() {
		defer subscription.Close()
		messages := subscription.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case message, ok := <-messages:
				if !ok {
					return
				}
				b.wake(message.Payload)
			}
		}
	}()
	return nil
}

func (b *Broker) RequestApproval(ctx context.Context, request Request) (model.AgentApproval, error) {
	approval := model.AgentApproval{
		ID: uuid.NewString(), TenantID: request.TenantID, UserID: request.UserID,
		SessionID: request.SessionID, TraceID: request.TraceID, ToolName: request.ToolName,
		ToolArgs: request.ToolArgs, Reason: request.Reason, Status: "pending", CreatedAt: time.Now(),
	}
	waiter := make(chan struct{}, 1)
	b.mu.Lock()
	b.wait[approval.ID] = waiter
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.wait, approval.ID)
		b.mu.Unlock()
	}()
	if err := b.store.Create(ctx, approval); err != nil {
		return model.AgentApproval{}, err
	}
	defer func() {
		if approval.Status != "pending" {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := b.store.Resolve(cleanup, approval.TenantID, approval.UserID, approval.ID, "expired", "审批等待已结束"); err != nil &&
			!errors.Is(err, ErrApprovalResolved) && !errors.Is(err, pgx.ErrNoRows) {
			slog.ErrorContext(cleanup, "更新审批过期状态失败", "error", err)
		}
	}()
	if err := request.emit(ctx, event.HITLRequest, map[string]any{
		"approval_id": approval.ID, "tool_name": approval.ToolName, "args": approval.ToolArgs, "reason": approval.Reason,
	}); err != nil {
		return approval, err
	}
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	waitContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// 通知连接重连期间，定期读取持久化的审批结果。
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-waitContext.Done():
			return approval, waitContext.Err()
		case <-waiter:
		case <-ticker.C:
		}
		resolved, err := b.store.Get(waitContext, approval.TenantID, approval.UserID, approval.ID)
		if err != nil {
			return approval, err
		}
		if resolved.Status == "pending" {
			continue
		}
		approval = resolved
		approved := approval.Status == "approved"
		if err := request.emit(ctx, event.HITLResolved, map[string]any{
			"approval_id": approval.ID, "approved": approved, "note": approval.DecisionNote,
		}); err != nil {
			return approval, err
		}
		if !approved {
			return approval, ErrRejected
		}
		return approval, nil
	}
}

func (r Request) emit(ctx context.Context, name string, data any) error {
	if r.Record != nil {
		r.Record(name, data)
	}
	if r.Bus == nil {
		return nil
	}
	return r.Bus.Emit(ctx, name, data)
}

func (b *Broker) Resolve(ctx context.Context, approvalID, tenantID, userID string, approved bool, note string) (model.AgentApproval, error) {
	status := "rejected"
	if approved {
		status = "approved"
	}
	approval, err := b.store.Resolve(ctx, tenantID, userID, approvalID, status, note)
	if errors.Is(err, pgx.ErrNoRows) {
		return approval, ErrApprovalNotFound
	}
	if err != nil {
		return approval, err
	}
	b.wake(approvalID)
	if b.cache != nil {
		if err := b.cache.Publish(ctx, wakeChannel, approvalID).Err(); err != nil {
			slog.WarnContext(ctx, "发布审批通知失败", "approval_id", approvalID, "error", err)
		}
	}
	return approval, nil
}

func (b *Broker) wake(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if waiter := b.wait[id]; waiter != nil {
		select {
		case waiter <- struct{}{}:
		default:
		}
	}
}
