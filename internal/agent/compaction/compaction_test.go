package compaction

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type failingSummaryProvider struct{}

func (failingSummaryProvider) Summarize(context.Context, string, []Message, int) (string, error) {
	return "", errors.New("summary unavailable")
}

func TestFindCutPointKeepsAssistantToolResultTogether(t *testing.T) {
	estimator := NewTokenEstimator()
	messages := []Message{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "old question"},
		{Role: "assistant", Content: "calling tool", ToolCalls: []ToolCall{{ID: "1", Name: "search"}}},
		{Role: "tool", Content: "large result", ToolCallID: "1"},
		{Role: "assistant", Content: "old answer"},
		{Role: "user", Content: "recent question"},
		{Role: "assistant", Content: "recent answer"},
	}
	cut := FindCutPoint(messages, 1, estimator.EstimateString("recent questionrecent answer")+4, estimator)
	if cut.FirstKeptIdx >= len(messages) || messages[cut.FirstKeptIdx].Role == "tool" {
		t.Fatalf("cut points to an orphaned tool result: %+v", cut)
	}
}

func TestCompactorFallbackSummary(t *testing.T) {
	compactor := New(Settings{Enabled: true, MaxContextTokens: 80, ReserveTokens: 20, KeepRecentTokens: 20}, failingSummaryProvider{})
	messages := []Message{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "请记住我的项目目标"},
		{Role: "assistant", Content: strings.Repeat("已确认事实 ", 25)},
		{Role: "user", Content: "继续处理近期任务"},
		{Role: "assistant", Content: "近期结果"},
	}
	result, err := compactor.Compact(context.Background(), "", messages)
	if err != nil || !result.Compacted {
		t.Fatalf("compaction did not run: %+v %v", result, err)
	}
	if !strings.Contains(result.Summary, "用户目标") || !strings.Contains(result.Summary, "关键结论") {
		t.Fatalf("fallback summary does not contain required sections: %s", result.Summary)
	}
	if len(result.Messages) == 0 || result.Messages[0].Role != "system" {
		t.Fatalf("system message was not retained: %+v", result.Messages)
	}
}
