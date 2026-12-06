package shares

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var asciiSepTable [utf8.RuneSelf]bool

func init() {
	for i := range asciiSepTable {
		asciiSepTable[i] = IsSeparator(rune(i))
	}
}

func isASCIISeparator(b byte) bool {
	return asciiSepTable[b]
}

// appendLowerScratch appends the lowercased form of b into dst[:0], avoiding heap
// allocations whenever dst already has capacity, and reports whether b was pure ASCII.
func appendLowerScratch(dst, b []byte) ([]byte, bool) {
	return appendLowerInto(dst[:0], b)
}

// appendLowerInto appends the lowercased form of b onto dst and reports whether b was pure ASCII.
func appendLowerInto(dst, b []byte) ([]byte, bool) {
	startLen := len(dst)
	for i, c := range b {
		if c >= utf8.RuneSelf {
			if cap(dst) < startLen+len(b)+16 {
				grown := make([]byte, startLen, startLen+len(b)+16)
				copy(grown, dst[:startLen])
				dst = grown
			}
			dst = append(dst[:startLen], b[:i]...)
			for j := startLen; j < startLen+i; j++ {
				if dst[j] >= 'A' && dst[j] <= 'Z' {
					dst[j] += 'a' - 'A'
				}
			}
			for j := i; j < len(b); {
				r, size := utf8.DecodeRune(b[j:])
				if r == utf8.RuneError && size == 1 {
					dst = utf8.AppendRune(dst, unicode.ReplacementChar)
				} else {
					dst = utf8.AppendRune(dst, unicode.ToLower(r))
				}
				j += size
			}
			return dst, false
		}
	}
	if cap(dst) < startLen+len(b) {
		grown := make([]byte, startLen+len(b))
		copy(grown, dst[:startLen])
		dst = grown
	} else {
		dst = dst[:startLen+len(b)]
	}
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst[startLen+i] = c
	}
	return dst, true
}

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
