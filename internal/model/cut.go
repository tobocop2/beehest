package model

import (
	"strings"
	"unicode/utf8"
)

// KeptEnd returns the last limit bytes of text at most, with no part of a token at the start: when the limit cuts through a token, the rest of the token goes too.
// A half of a token has no known shape, so no redactor finds it.
func KeptEnd(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	kept := strings.ToValidUTF8(text[len(text)-limit:], "")
	if !isTokenRune(rune(text[len(text)-limit-1])) {
		return kept
	}

	return AfterToken(kept)
}

// AfterToken returns text from after its first character that no token holds, or an empty text when there is none. It is for a text that starts where a cut was made.
func AfterToken(text string) string {
	end := strings.IndexFunc(text, func(r rune) bool { return !isTokenRune(r) })
	if end < 0 {
		return ""
	}

	_, size := utf8.DecodeRuneInString(text[end:])

	return text[end+size:]
}

// isTokenRune reports whether a token of a known shape can hold r: an ASCII letter, a digit, '_', '=' or '-'.
func isTokenRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '=' || r == '-'
}
