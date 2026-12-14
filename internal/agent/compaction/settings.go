package compaction

import "time"

const (
	// DefaultReserveTokens 为下一轮模型回复保留的 token 数。
	DefaultReserveTokens = 16384
	// DefaultKeepRecentTokens 是压缩后原样保留的近期消息预算。
	DefaultKeepRecentTokens = 20000
)

// Settings 配置上下文压缩策略。
type Settings struct {
	Enabled          bool
	MaxContextTokens int
	ReserveTokens    int
	KeepRecentTokens int
	MaxSummaryTokens int
	StallTimeout     time.Duration
}

// Normalize 补齐默认值并限制近期消息预算。
func (s Settings) Normalize() Settings {
	if s.ReserveTokens <= 0 {
		s.ReserveTokens = DefaultReserveTokens
	}
	if s.KeepRecentTokens <= 0 {
		s.KeepRecentTokens = DefaultKeepRecentTokens
	}
	if s.MaxContextTokens > 0 {
		usable := s.MaxContextTokens - s.ReserveTokens
		if quarter := usable / 4; quarter > 0 && s.KeepRecentTokens > quarter {
			s.KeepRecentTokens = quarter
		}
	}
	return s
}

// Threshold 返回触发压缩的上下文 token 阈值。
func (s Settings) Threshold() int {
	if s.MaxContextTokens <= 0 {
		return 0
	}
	threshold := s.MaxContextTokens - s.ReserveTokens
	if threshold < 1 {
		return 1
	}
	return threshold
}

// ShouldCompact 判断当前上下文是否超过预算。
func (s Settings) ShouldCompact(contextTokens int) bool {
	return s.Enabled && s.Threshold() > 0 && contextTokens > s.Threshold()
}

func (s Settings) summaryBudget() int {
	budget := s.ReserveTokens * 4 / 5
	if s.MaxSummaryTokens > 0 && s.MaxSummaryTokens < budget {
		budget = s.MaxSummaryTokens
	}
	if s.KeepRecentTokens > 0 && s.KeepRecentTokens < budget {
		budget = s.KeepRecentTokens
	}
	if budget < 1024 {
		return 1024
	}
	return budget
}
