package tools

import (
	"fmt"
	"unicode/utf8"
)

const (
	// DefaultMaxToolOutput 是工具输出的默认 rune 上限。
	DefaultMaxToolOutput    = 24000
	truncationMarkerReserve = 200
)

// TruncateToolOutput 按 Unicode rune 保留前 70% 和后 30% 的输出。
func TruncateToolOutput(output string, maxRunes int) string {
	count := utf8.RuneCountInString(output)
	if maxRunes <= 0 || count <= maxRunes {
		return output
	}
	usable := maxRunes - truncationMarkerReserve
	if usable <= 0 {
		return string([]rune(output)[:maxRunes])
	}
	head := usable * 70 / 100
	tail := usable - head
	runes := []rune(output)
	marker := fmt.Sprintf("\n\n... [output truncated: %d → %d chars, showing first %d + last %d] ...\n\n", count, maxRunes, head, tail)
	if tail == 0 {
		return string(runes[:head]) + marker
	}
	return string(runes[:head]) + marker + string(runes[len(runes)-tail:])
}
