package shares

import (
	"strings"
	"unicode"
)

// IsSeparator reports whether r separates search/index tokens, matching nicotine-plus
// PUNCTUATION (ASCII and Unicode punctuation/symbols) and whitespace.
func IsSeparator(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
}

// Tokenize lowercases s and splits it on whitespace and punctuation/symbol separators.
func Tokenize(s string) []string {
	if s == "" {
		return nil
	}
	return AppendTokens(nil, strings.ToLower(s))
}

// AppendTokens splits an already-lowercased string on separator runes and appends
// non-empty token substrings to dst without allocating intermediate slices.
func AppendTokens(dst []string, lower string) []string {
	start := -1
	for i, r := range lower {
		if IsSeparator(r) {
			if start >= 0 {
				dst = append(dst, lower[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		dst = append(dst, lower[start:])
	}
	return dst
}
