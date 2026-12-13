package textutil

import (
	"strings"
	"unicode"
)

// SearchTerms 同时用于全文索引、查询和本地相关性评分。
func SearchTerms(text string) (terms, bigrams []string) {
	var word []rune
	var previous rune
	flush := func() {
		if len(word) > 0 {
			terms = append(terms, string(word))
			word = word[:0]
		}
	}
	for _, char := range strings.ToLower(text) {
		switch {
		case unicode.Is(unicode.Han, char):
			flush()
			terms = append(terms, string(char))
			if previous != 0 {
				bigrams = append(bigrams, string([]rune{previous, char}))
			}
			previous = char
		case unicode.IsLetter(char) || unicode.IsDigit(char) || (len(word) > 0 && unicode.IsMark(char)):
			previous = 0
			word = append(word, char)
		default:
			flush()
			previous = 0
		}
	}
	flush()
	return
}

func SearchText(text string) string {
	terms, bigrams := SearchTerms(text)
	return strings.Join(append(terms, bigrams...), " ")
}
