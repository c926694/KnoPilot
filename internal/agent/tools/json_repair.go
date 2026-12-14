package tools

import (
	"strings"
	"unicode"
)

// RepairJSON 修复模型常见的 JSON 参数格式问题。
func RepairJSON(input string) string {
	repaired, _ := RepairJSONDetail(input)
	return repaired
}

// RepairJSONDetail 返回修复后的 JSON，以及是否因为截断补齐了字符串或括号。
func RepairJSONDetail(input string) (string, bool) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "{}", false
	}
	if s[0] != '{' {
		if strings.Contains(s, ":") || strings.Contains(s, "=") {
			s = "{" + s + "}"
		} else {
			return s, false
		}
	}
	s = normalizeSingleQuotes(s)
	s = fixInvalidEscapes(s)
	s = trimAfterTopLevelValue(s)
	s = fixTrailingCommas(s)
	return balanceBrackets(s)
}

func normalizeSingleQuotes(s string) string {
	var out strings.Builder
	inDouble, inSingle, escaped := false, false, false
	for _, r := range s {
		if escaped {
			out.WriteRune(r)
			escaped = false
			continue
		}
		if (inDouble || inSingle) && r == '\\' {
			out.WriteRune(r)
			escaped = true
			continue
		}
		switch r {
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
			out.WriteRune(r)
		case '\'':
			if !inDouble {
				inSingle = !inSingle
				out.WriteRune('"')
			} else {
				out.WriteRune(r)
			}
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

func fixInvalidEscapes(s string) string {
	var out strings.Builder
	inString := false
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if !inString {
			out.WriteRune(r)
			if r == '"' {
				inString = true
			}
			continue
		}
		if r == '"' {
			out.WriteRune(r)
			inString = false
			continue
		}
		if r != '\\' {
			out.WriteRune(r)
			continue
		}
		if i+1 >= len(runes) {
			out.WriteString("\\\\")
			continue
		}
		next := runes[i+1]
		switch next {
		case '"', '\\', '/', 'b', 'f', 'n', 'r', 't', 'u':
			out.WriteRune(r)
			out.WriteRune(next)
			i++
		default:
			out.WriteString("\\\\")
			out.WriteRune(next)
			i++
		}
	}
	return out.String()
}

func trimAfterTopLevelValue(s string) string {
	depth := 0
	inString, escaped := false, false
	for i, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if inString {
			if r == '\\' {
				escaped = true
			} else if r == '"' {
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				end := i + len(string(r))
				if strings.TrimSpace(s[end:]) != "" {
					return s[:end]
				}
				return s
			}
		}
	}
	return s
}

func fixTrailingCommas(s string) string {
	var out strings.Builder
	inString, escaped := false, false
	runes := []rune(s)
	for i, r := range runes {
		if escaped {
			out.WriteRune(r)
			escaped = false
			continue
		}
		if inString && r == '\\' {
			out.WriteRune(r)
			escaped = true
			continue
		}
		if r == '"' {
			inString = !inString
			out.WriteRune(r)
			continue
		}
		if inString {
			out.WriteRune(r)
			continue
		}
		if r == ',' {
			j := i + 1
			for j < len(runes) && unicode.IsSpace(runes[j]) {
				j++
			}
			if j < len(runes) && (runes[j] == '}' || runes[j] == ']') {
				continue
			}
		}
		out.WriteRune(r)
	}
	return out.String()
}

func balanceBrackets(s string) (string, bool) {
	stack := make([]rune, 0, 4)
	inString, escaped := false, false
	for _, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if inString {
			if r == '\\' {
				escaped = true
			} else if r == '"' {
				inString = false
			}
			continue
		}
		if r == '"' {
			inString = true
			continue
		}
		switch r {
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) > 0 && stack[len(stack)-1] == r {
				stack = stack[:len(stack)-1]
			}
		}
	}
	closed := false
	if inString {
		s += "\""
		closed = true
	}
	for i := len(stack) - 1; i >= 0; i-- {
		s += string(stack[i])
		closed = true
	}
	return s, closed
}
