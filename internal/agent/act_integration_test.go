package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/config"
	"github.com/chenpeng/knopilot/internal/event"
	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/db"
	"github.com/chenpeng/knopilot/internal/repository"
)

func TestConsecutiveDuplicateToolCalls(t *testing.T) {
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tenantID, userID, kbID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	bus := event.NewEventBus(8)
	defer bus.Close()
	events := bus.Subscribe()
	defer events.Cancel()
	deps := tools.Dependencies{Documents: repository.NewDocumentRepository(pool)}
	state := runState{
		input:    RunInput{Bus: bus},
		registry: deps.Registry(tools.Scope{TenantID: tenantID, UserID: userID, Knowledge: []model.KnowledgeBase{{ID: kbID}}}),
	}
	engine := Engine{}
	calls := []llm.ToolCall{
		{ID: "one", Function: llm.FunctionCall{Name: "list_documents", Arguments: `{"keyword":"维护","kb_ids":["` + kbID + `"]}`}},
		{ID: "two", Function: llm.FunctionCall{Name: "list_documents", Arguments: `{"kb_ids":["` + kbID + `"],"keyword":"维护"}`}},
	}
	if err := engine.act(ctx, &state, 1, calls); err != nil {
		t.Fatal(err)
	}
	first := state.messages[0]
	second := state.messages[1]
	var executed, blocked toolObservation
	if err := json.Unmarshal([]byte(first.Content), &executed); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(second.Content), &blocked); err != nil {
		t.Fatal(err)
	}
	if first.ToolCallID != "one" || !executed.Success || second.ToolCallID != "two" || blocked.Success || !strings.Contains(blocked.Error, "拦截连续重复") {
		t.Fatalf("工具结果不符合执行顺序 %+v %+v", executed, blocked)
	}
	for _, want := range []string{event.ToolCall, event.ToolCall, event.ToolResult, event.ToolResult} {
		select {
		case got := <-events.Events:
			if got.Type != want {
				t.Fatalf("收到事件 %s，期望 %s", got.Type, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
