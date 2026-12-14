package event

import (
	"context"
	"testing"
	"time"
)

func TestEventBusBroadcastAndCancel(t *testing.T) {
	bus := NewEventBus(2)
	first := bus.Subscribe()
	second := bus.Subscribe()
	if err := bus.Emit(context.Background(), Thinking, map[string]string{"step": "1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-first.Events:
		if event.Type != Thinking {
			t.Fatalf("unexpected event type %q", event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("first subscriber did not receive event")
	}
	select {
	case event := <-second.Events:
		if event.Type != Thinking {
			t.Fatalf("unexpected event type %q", event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("second subscriber did not receive event")
	}
	first.Cancel()
	bus.Close()
	if err := bus.Emit(context.Background(), Done, nil); err != ErrClosed {
		t.Fatalf("publish after close returned %v", err)
	}
}
