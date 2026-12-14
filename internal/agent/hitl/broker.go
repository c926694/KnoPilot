// Package hitl 提供高风险 Agent 工具的人工审批等待器。
package hitl

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/model"
)

var (
	ErrApprovalNotFound = errors.New("审批单不存在")
	ErrApprovalResolved = errors.New("审批单已经处理")
)

// ApprovalStore 持久化审批单。数据库适配器可以实现该接口。
type ApprovalStore interface {
	Create(ctx context.Context, approval model.AgentApproval) error
	Get(ctx context.Context, id string) (model.AgentApproval, error)
	Resolve(ctx context.Context, id, status, note, userID string) (model.AgentApproval, error)
}

// Request 描述一次审批请求。
type Request struct {
	TenantID  string
	UserID    string
	SessionID string
	TraceID   string
	ToolName  string
	ToolArgs  json.RawMessage
	Reason    string
	Timeout   time.Duration
}

// Broker 协调审批单、事件总线和等待通道。
type Broker struct {
	store ApprovalStore
	bus   *event.EventBus
	mu    sync.Mutex
	wait  map[string]chan model.AgentApproval
}

// NewBroker 创建 Broker。store 可以为空，此时使用内存存储。
func NewBroker(store ApprovalStore, bus *event.EventBus) *Broker {
	return &Broker{store: store, bus: bus, wait: make(map[string]chan model.AgentApproval)}
}

// RequestApproval 创建审批单并等待处理结果。
func (b *Broker) RequestApproval(ctx context.Context, request Request) (model.AgentApproval, error) {
	approval := model.AgentApproval{
		ID: uuid.NewString(), TenantID: request.TenantID, UserID: request.UserID,
		SessionID: request.SessionID, TraceID: request.TraceID, ToolName: request.ToolName,
		ToolArgs: request.ToolArgs, Reason: request.Reason, Status: "pending", CreatedAt: time.Now(),
	}
	if b.store != nil {
		if err := b.store.Create(ctx, approval); err != nil {
			return model.AgentApproval{}, err
		}
	}
	waiter := make(chan model.AgentApproval, 1)
	b.mu.Lock()
	b.wait[approval.ID] = waiter
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.wait, approval.ID)
		b.mu.Unlock()
	}()
	if b.bus != nil {
		_ = b.bus.Emit(ctx, event.HITLRequest, approval)
	}
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resolved := <-waiter:
		if b.bus != nil {
			_ = b.bus.Emit(ctx, event.HITLResolved, resolved)
		}
		if resolved.Status != "approved" {
			return resolved, errors.New("审批被拒绝")
		}
		return resolved, nil
	case <-timer.C:
		return approval, context.DeadlineExceeded
	case <-ctx.Done():
		return approval, ctx.Err()
	}
}

// Resolve 处理审批结果并唤醒等待中的 Agent。
func (b *Broker) Resolve(ctx context.Context, approvalID, tenantID, userID string, approved bool, note string) (model.AgentApproval, error) {
	status := "rejected"
	if approved {
		status = "approved"
	}
	var approval model.AgentApproval
	var err error
	if b.store != nil {
		approval, err = b.store.Resolve(ctx, approvalID, status, note, userID)
		if err != nil {
			return model.AgentApproval{}, err
		}
	} else {
		b.mu.Lock()
		waiter, ok := b.wait[approvalID]
		b.mu.Unlock()
		if !ok {
			return model.AgentApproval{}, ErrApprovalNotFound
		}
		approval = model.AgentApproval{ID: approvalID, TenantID: tenantID, UserID: userID, Status: status, DecisionNote: note, ResolvedBy: userID, ResolvedAt: ptrTime(time.Now())}
		select {
		case waiter <- approval:
		default:
			return model.AgentApproval{}, ErrApprovalResolved
		}
		return approval, nil
	}
	b.mu.Lock()
	waiter, ok := b.wait[approvalID]
	b.mu.Unlock()
	if !ok {
		return approval, nil
	}
	select {
	case waiter <- approval:
	default:
		return approval, ErrApprovalResolved
	}
	return approval, nil
}

func ptrTime(value time.Time) *time.Time { return &value }
