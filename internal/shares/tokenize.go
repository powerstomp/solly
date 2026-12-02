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
	lower := strings.ToLower(s)
	return strings.FieldsFunc(lower, IsSeparator)
}
