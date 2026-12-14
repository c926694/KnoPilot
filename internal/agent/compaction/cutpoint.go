// Package compaction 管理 Agent 上下文窗口和多轮对话摘要。
package compaction

// Message 是压缩器使用的最小消息表示。
type Message struct {
	Role       string
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

// ToolCall 表示 assistant 发起的一次工具调用。
type ToolCall struct {
	ID   string
	Name string
}

// CutPoint 是历史摘要区间和保留区间的边界。
type CutPoint struct {
	FirstKeptIdx int
	TurnStartIdx int
	IsSplitTurn  bool
}

// TokenEstimator 使用稳定的字符比例估算消息 token 数。
type TokenEstimator struct {
	CharsPerToken int
}

// NewTokenEstimator 创建默认估算器。
func NewTokenEstimator() *TokenEstimator {
	return &TokenEstimator{CharsPerToken: 4}
}

// EstimateString 估算文本 token 数。
func (e *TokenEstimator) EstimateString(text string) int {
	if e == nil || e.CharsPerToken <= 0 {
		e = NewTokenEstimator()
	}
	runes := []rune(text)
	if len(runes) == 0 {
		return 1
	}
	return (len(runes) + e.CharsPerToken - 1) / e.CharsPerToken
}

// EstimateMessage 估算一条消息的 token 数。
func (e *TokenEstimator) EstimateMessage(message *Message) int {
	if message == nil {
		return 0
	}
	total := e.EstimateString(message.Content) + 4
	for _, call := range message.ToolCalls {
		total += e.EstimateString(call.ID) + e.EstimateString(call.Name) + 4
	}
	total += e.EstimateString(message.ToolCallID)
	return total
}

func isCutPointMessage(message *Message) bool {
	return message.Role != "tool"
}

func isTurnStartMessage(message *Message) bool {
	return message.Role == "user"
}

// FindCutPoint 从尾部累计 token，并在合法消息边界保留完整工具调用回合。
func FindCutPoint(messages []Message, start, keepRecentTokens int, estimator *TokenEstimator) CutPoint {
	if start < 0 {
		start = 0
	}
	if start > len(messages) {
		start = len(messages)
	}
	cutIdx := len(messages) - 1
	for cutIdx >= start && !isCutPointMessage(&messages[cutIdx]) {
		cutIdx--
	}
	if cutIdx < start {
		return CutPoint{FirstKeptIdx: start, TurnStartIdx: -1}
	}
	accumulated := 0
	for index := len(messages) - 1; index >= start; index-- {
		accumulated += estimator.EstimateMessage(&messages[index])
		if accumulated > keepRecentTokens {
			break
		}
		if isCutPointMessage(&messages[index]) {
			cutIdx = index
		}
	}
	if isTurnStartMessage(&messages[cutIdx]) {
		return CutPoint{FirstKeptIdx: cutIdx, TurnStartIdx: -1}
	}
	turnStart := findTurnStart(messages, cutIdx, start)
	return CutPoint{FirstKeptIdx: cutIdx, TurnStartIdx: turnStart, IsSplitTurn: turnStart >= 0}
}

func findTurnStart(messages []Message, entryIndex, start int) int {
	for index := entryIndex; index >= start; index-- {
		if isTurnStartMessage(&messages[index]) {
			return index
		}
	}
	return -1
}
