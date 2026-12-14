// Package event 提供请求范围内的 SSE 事件总线。
package event

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	Thinking       = "thinking"
	ToolCall       = "tool_call"
	ToolResult     = "tool_result"
	Citation       = "citation"
	Compaction     = "compaction"
	HITLRequest    = "hitl_request"
	HITLResolved   = "hitl_resolved"
	AgentSpawned   = "agent_spawned"
	AgentStatus    = "agent_status"
	AgentMessage   = "agent_message"
	AgentCompleted = "agent_completed"
	AnswerDelta    = "answer_delta"
	Done           = "done"
	Error          = "error"
)

var ErrClosed = errors.New("event bus is closed")

// Event 是发送给 SSE 客户端的一条事件。
type Event struct {
	Type string    `json:"type"`
	Data any       `json:"data,omitempty"`
	At   time.Time `json:"at"`
}

type subscriber struct {
	ch     chan Event
	done   chan struct{}
	mu     sync.RWMutex
	closed bool
}

func (s *subscriber) close() {
	close(s.done)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	close(s.ch)
}

// Subscription 持有一次订阅及其取消操作。
type Subscription struct {
	Events <-chan Event
	cancel func()
}

// Cancel 移除订阅。重复调用没有副作用。
func (s *Subscription) Cancel() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// EventBus 是请求级、并发安全的事件广播器。
type EventBus struct {
	mu          sync.RWMutex
	subscribers map[*subscriber]struct{}
	buffer      int
	closed      bool
}

// NewEventBus 创建事件总线。buffer 小于等于零时使用 32。
func NewEventBus(buffer int) *EventBus {
	if buffer <= 0 {
		buffer = 32
	}
	return &EventBus{subscribers: make(map[*subscriber]struct{}), buffer: buffer}
}

// Subscribe 创建一个通道安全的订阅。
func (b *EventBus) Subscribe() *Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		closed := make(chan Event)
		close(closed)
		return &Subscription{Events: closed}
	}
	s := &subscriber{ch: make(chan Event, b.buffer), done: make(chan struct{})}
	b.subscribers[s] = struct{}{}
	var once sync.Once
	return &Subscription{
		Events: s.ch,
		cancel: func() {
			once.Do(func() {
				b.mu.Lock()
				defer b.mu.Unlock()
				if _, ok := b.subscribers[s]; ok {
					delete(b.subscribers, s)
					s.close()
				}
			})
		},
	}
}

// Publish 同步广播一条事件。慢订阅者会施加背压，保证事件顺序与完整性。
func (b *EventBus) Publish(ctx context.Context, ev Event) error {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return ErrClosed
	}
	subscribers := make([]*subscriber, 0, len(b.subscribers))
	for s := range b.subscribers {
		subscribers = append(subscribers, s)
	}
	b.mu.RUnlock()
	for _, s := range subscribers {
		if err := publishToSubscriber(ctx, s, ev); err != nil {
			return err
		}
	}
	return nil
}

func publishToSubscriber(ctx context.Context, subscriber *subscriber, ev Event) error {
	subscriber.mu.RLock()
	defer subscriber.mu.RUnlock()
	if subscriber.closed {
		return nil
	}
	select {
	case subscriber.ch <- ev:
		return nil
	case <-subscriber.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Emit 使用请求上下文发布一条事件。
func (b *EventBus) Emit(ctx context.Context, eventType string, data any) error {
	return b.Publish(ctx, Event{Type: eventType, Data: data})
}

// Close 关闭总线及其全部订阅。
func (b *EventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for s := range b.subscribers {
		s.close()
		delete(b.subscribers, s)
	}
}
