package compaction

import (
	"context"
	"errors"
	"strings"
)

// SummaryProvider 为压缩器提供可选的外部摘要模型。
type SummaryProvider interface {
	Summarize(ctx context.Context, previousSummary string, messages []Message, maxTokens int) (string, error)
}

// Result 是一次压缩后的摘要和消息尾部。
type Result struct {
	Summary      string
	Messages     []Message
	CutPoint     CutPoint
	Compacted    bool
	TokensBefore int
	TokensAfter  int
}

// Compactor 在上下文超过预算时生成摘要并保留近期完整消息。
type Compactor struct {
	Settings   Settings
	Estimator  *TokenEstimator
	Summarizer SummaryProvider
}

// New 创建上下文压缩器。
func New(settings Settings, summarizer SummaryProvider) *Compactor {
	return &Compactor{Settings: settings.Normalize(), Estimator: NewTokenEstimator(), Summarizer: summarizer}
}

// Compact 生成结构化摘要。摘要服务失败时使用确定性提取器。
func (c *Compactor) Compact(ctx context.Context, previousSummary string, messages []Message) (Result, error) {
	if c == nil {
		return Result{}, errors.New("compactor is nil")
	}
	if c.Estimator == nil {
		c.Estimator = NewTokenEstimator()
	}
	total := estimateMessages(c.Estimator, messages)
	result := Result{Summary: previousSummary, Messages: cloneMessages(messages), TokensBefore: total}
	if !c.Settings.ShouldCompact(total) {
		result.TokensAfter = total
		return result, nil
	}
	start := 0
	if len(messages) > 0 && messages[0].Role == "system" {
		start = 1
	}
	cut := FindCutPoint(messages, start, c.Settings.KeepRecentTokens, c.Estimator)
	if cut.FirstKeptIdx <= start {
		result.TokensAfter = total
		return result, nil
	}
	prefix := messages[start:cut.FirstKeptIdx]
	summary := ""
	var err error
	if c.Summarizer != nil {
		summary, err = c.Summarizer.Summarize(ctx, previousSummary, prefix, c.Settings.summaryBudget())
	}
	if err != nil || strings.TrimSpace(summary) == "" {
		summary = fallbackSummary(previousSummary, prefix)
	}
	result.Summary = summary
	result.CutPoint = cut
	result.Compacted = true
	result.Messages = append(result.Messages[:0], messages[:start]...)
	result.Messages = append(result.Messages, messages[cut.FirstKeptIdx:]...)
	result.TokensAfter = estimateMessages(c.Estimator, result.Messages) + c.Estimator.EstimateString(summary)
	return result, nil
}

func estimateMessages(estimator *TokenEstimator, messages []Message) int {
	total := 0
	for index := range messages {
		total += estimator.EstimateMessage(&messages[index])
	}
	return total
}

func cloneMessages(messages []Message) []Message {
	cloned := make([]Message, len(messages))
	for index, message := range messages {
		cloned[index] = message
		cloned[index].ToolCalls = append([]ToolCall(nil), message.ToolCalls...)
	}
	return cloned
}

func fallbackSummary(previous string, messages []Message) string {
	goals := make([]string, 0)
	facts := make([]string, 0)
	conclusions := make([]string, 0)
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if content == "" {
			continue
		}
		switch message.Role {
		case "user":
			goals = append(goals, content)
		case "assistant":
			conclusions = append(conclusions, content)
		case "tool":
			facts = append(facts, content)
		}
	}
	var builder strings.Builder
	if strings.TrimSpace(previous) != "" {
		builder.WriteString("已有摘要\n")
		builder.WriteString(strings.TrimSpace(previous))
		builder.WriteString("\n")
	}
	builder.WriteString("用户目标\n")
	builder.WriteString(joinSummaryItems(goals))
	builder.WriteString("\n已确认事实\n")
	builder.WriteString(joinSummaryItems(facts))
	builder.WriteString("\n关键结论\n")
	builder.WriteString(joinSummaryItems(conclusions))
	builder.WriteString("\n未完成事项\n")
	builder.WriteString("根据近期消息继续处理")
	return builder.String()
}

func joinSummaryItems(items []string) string {
	if len(items) == 0 {
		return "无"
	}
	return "- " + strings.Join(items, "\n- ")
}
