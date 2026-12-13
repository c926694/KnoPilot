package textutil

import (
	"strings"
	"unicode"
)

func TruncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}

	count := 0
	for index := range text {
		if count == limit {
			return text[:index]
		}
		count++
	}
	return text
}

func EstimateTokens(text string) int {
	var latinRunes, otherRunes int
	for _, char := range text {
		switch {
		case unicode.IsSpace(char):
			continue
		case char <= unicode.MaxASCII && (unicode.IsLetter(char) || unicode.IsDigit(char)):
			latinRunes++
		default:
			otherRunes++
		}
	}
	return (latinRunes+3)/4 + otherRunes
}

func Normalize(text string) string {
	text = strings.ToValidUTF8(text, "�")
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	return strings.TrimSpace(text)
}
