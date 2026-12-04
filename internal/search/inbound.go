package search

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/RoaringBitmap/roaring/v2"

	"github.com/powerstomp/sovlseek/internal/shares"
)

// Inbound search effort bounds and wildcard evaluation thresholds.
const (
	MaxInboundQueryBytes = 256
	MaxInboundTokens     = 16
	MaxPartialTokens     = 3
	MinPartialRunes      = 2
	DirectFilterCardMax  = 2048
)

// ParsedQuery holds the included, partial (*suffix), and excluded (-word) tokens
// parsed from an inbound Soulseek search query.
type ParsedQuery struct {
	Included []string
	Partial  []string
	Excluded []string
}

// ParseInboundQuery parses an inbound search string using nicotine-plus tokenization
// rules, extracting -excluded words, *suffix partial tokens, and included tokens.
func ParseInboundQuery(query string) ParsedQuery {
	lower := strings.ToLower(query)
	if lower == "" {
		return ParsedQuery{}
	}

	if !strings.ContainsAny(lower, "-*") {
		included := dedupSortedTokens(shares.Tokenize(lower))
		return ParsedQuery{Included: included}
	}

	var excluded, partial []string
	for word := range strings.FieldsSeq(lower) {
		if word == "" {
			continue
		}
		switch word[0] {
		case '-':
			excluded = append(excluded, shares.Tokenize(word)...)
		case '*':
			for _, tok := range shares.Tokenize(word) {
				if utf8.RuneCountInString(tok) >= MinPartialRunes {
					partial = append(partial, tok)
				}
			}
		}
	}
	excluded = dedupSortedTokens(excluded)
	partial = dedupSortedTokens(partial)

	tokens := shares.Tokenize(lower)
	included := tokens[:0]
	for _, tok := range tokens {
		if slices.Contains(excluded, tok) || slices.Contains(partial, tok) {
			continue
		}
		included = append(included, tok)
	}
	included = dedupSortedTokens(included)

	return ParsedQuery{
		Included: included,
		Partial:  partial,
		Excluded: excluded,
	}
}

func dedupSortedTokens(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	if len(tokens) > 1 {
		slices.Sort(tokens)
		tokens = slices.Compact(tokens)
	}
	return tokens
}

// EvalOptions configures inbound search evaluation against a ShareCatalog.
type EvalOptions struct {
	Tier              shares.PermTier
	RevealBuddyShares bool
	MaxResults        int
	MinSearchChars    int
	ExcludedPhrases   []string
	ExcludedIndex     *ExcludedIndex
}

// ExcludedIndex caches a precomputed Roaring mask of excluded files bound to a ShareCatalog.
type ExcludedIndex struct {
	cat     *shares.ShareCatalog
	phrases []string
	mask    *roaring.Bitmap
}

// NewExcludedIndex precomputes a Roaring bitmap of all FileIDs in cat whose VirtPath
// contains any phrase in phrases (case-insensitive).
func NewExcludedIndex(cat *shares.ShareCatalog, phrases []string) *ExcludedIndex {
	excludedLower := normalizeExcludedPhrases(phrases)
	if len(excludedLower) == 0 {
		return nil
	}
	var bm *roaring.Bitmap
	if cat != nil && len(cat.Files) > 0 {
		for i := range cat.Files {
			if containsExcludedPhrase(cat.Files[i].VirtPath, excludedLower) {
				if bm == nil {
					bm = roaring.New()
				}
				bm.Add(uint32(i))
			}
		}
		if bm != nil {
			bm.RunOptimize()
		}
	}
	return &ExcludedIndex{
		cat:     cat,
		phrases: excludedLower,
		mask:    bm,
	}
}

func normalizeExcludedPhrases(phrases []string) []string {
	var out []string
	for _, p := range phrases {
		if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
			out = append(out, lp)
		}
	}
	return out
}

// EvalResult holds matched public and private (locked buddy) entries for a query.
type EvalResult struct {
	Public  []shares.FileEntry
	Private []shares.FileEntry
}

// Total returns the combined count of public and private matches.
func (r EvalResult) Total() int {
	return len(r.Public) + len(r.Private)
}

// EvaluateInbound evaluates query against cat using Roaring set operations and BuddyMask filtering.
func EvaluateInbound(cat *shares.ShareCatalog, query string, opts EvalOptions) EvalResult {
	if cat == nil || opts.Tier == shares.PermBanned || opts.MaxResults <= 0 || len(cat.Postings) == 0 {
		return EvalResult{}
	}
	trimmed := strings.TrimSpace(query)
	if len(trimmed) > MaxInboundQueryBytes {
		return EvalResult{}
	}
	if opts.MinSearchChars > 0 && utf8.RuneCountInString(trimmed) < opts.MinSearchChars {
		return EvalResult{}
	}

	pq := ParseInboundQuery(trimmed)
	if len(pq.Included) == 0 ||
		len(pq.Included) > MaxInboundTokens ||
		len(pq.Excluded) > MaxInboundTokens ||
		len(pq.Partial) > MaxPartialTokens {
		return EvalResult{}
	}

	// Look up all included bitmaps, sort smallest-first, and intersect via FastAnd.
	incBitmaps := make([]*roaring.Bitmap, 0, len(pq.Included))
	for _, tok := range pq.Included {
		bm := cat.Postings[tok]
		if bm == nil || bm.IsEmpty() {
			return EvalResult{}
		}
		incBitmaps = append(incBitmaps, bm)
	}
	slices.SortFunc(incBitmaps, func(a, b *roaring.Bitmap) int {
		return cmp.Compare(a.GetCardinality(), b.GetCardinality())
	})

	res := roaring.FastAnd(incBitmaps...)
	if res.IsEmpty() {
		return EvalResult{}
	}

	// Subtract -excluded terms via AndNot before scanning wildcards.
	for _, excl := range pq.Excluded {
		if bm := cat.Postings[excl]; bm != nil {
			res.AndNot(bm)
			if res.IsEmpty() {
				return EvalResult{}
			}
		}
	}

	// Subtract precomputed server excluded phrases when bound to this catalog.
	if opts.ExcludedIndex != nil && opts.ExcludedIndex.cat == cat && opts.ExcludedIndex.mask != nil {
		res.AndNot(opts.ExcludedIndex.mask)
		if res.IsEmpty() {
			return EvalResult{}
		}
	}

	// Apply *suffix partial terms. Filter res directly when candidate count is small to avoid
	// scanning all Postings keys.
	for _, suffix := range pq.Partial {
		card := res.GetCardinality()
		if card <= DirectFilterCardMax || card < uint64(len(cat.Postings))/16 {
			res = filterBitmapBySuffix(cat, res, suffix)
			if res.IsEmpty() {
				return EvalResult{}
			}
			continue
		}

		var matches []*roaring.Bitmap
		for key, bm := range cat.Postings {
			if len(key) >= len(suffix) && strings.HasSuffix(key, suffix) {
				matches = append(matches, bm)
			}
		}
		if len(matches) == 0 {
			return EvalResult{}
		}
		res.AndAny(matches...)
		if res.IsEmpty() {
			return EvalResult{}
		}
	}

	// Apply BuddyMask public/buddy split.
	var pubBM, privBM *roaring.Bitmap
	if opts.Tier == shares.PermBuddy {
		pubBM = res
	} else {
		if cat.BuddyMask != nil {
			if opts.RevealBuddyShares {
				privBM = roaring.And(res, cat.BuddyMask)
			}
			res.AndNot(cat.BuddyMask)
		}
		pubBM = res
	}

	var excludedLower []string
	switch {
	case opts.ExcludedIndex != nil:
		if opts.ExcludedIndex.cat != cat {
			excludedLower = opts.ExcludedIndex.phrases
		}
	case len(opts.ExcludedPhrases) > 0:
		excludedLower = normalizeExcludedPhrases(opts.ExcludedPhrases)
	}

	pub := collectBitmapEntries(cat, pubBM, opts.MaxResults, excludedLower)
	remaining := opts.MaxResults - len(pub)
	var priv []shares.FileEntry
	if remaining > 0 && privBM != nil {
		priv = collectBitmapEntries(cat, privBM, remaining, excludedLower)
	}

	return EvalResult{
		Public:  pub,
		Private: priv,
	}
}

func filterBitmapBySuffix(cat *shares.ShareCatalog, bm *roaring.Bitmap, suffix string) *roaring.Bitmap {
	keep := roaring.New()
	buf := make([]uint32, 256)
	it := bm.ManyIterator()
	for {
		n := it.NextMany(buf)
		if n == 0 {
			break
		}
		for _, id := range buf[:n] {
			if int(id) >= len(cat.Files) {
				continue
			}
			for _, tok := range shares.Tokenize(cat.Files[id].VirtPath) {
				if len(tok) >= len(suffix) && strings.HasSuffix(tok, suffix) {
					keep.Add(id)
					break
				}
			}
		}
	}
	return keep
}

func collectBitmapEntries(cat *shares.ShareCatalog, bm *roaring.Bitmap, limit int, excludedLower []string) []shares.FileEntry {
	if bm == nil || bm.IsEmpty() || limit <= 0 {
		return nil
	}

	selected := make([]uint32, 0, min(int(bm.GetCardinality()), limit))
	buf := make([]uint32, 256)
	it := bm.ManyIterator()
	seen := 0

	for {
		n := it.NextMany(buf)
		if n == 0 {
			break
		}
		for _, id := range buf[:n] {
			if int(id) >= len(cat.Files) {
				continue
			}
			if len(excludedLower) > 0 && containsExcludedPhrase(cat.Files[id].VirtPath, excludedLower) {
				continue
			}
			if len(selected) < limit {
				selected = append(selected, id)
			} else {
				// Reservoir sampling guarantees <= limit uniform random hits without full materialization.
				j := rand.IntN(seen + 1)
				if j < limit {
					selected[j] = id
				}
			}
			seen++
		}
	}

	if len(selected) == 0 {
		return nil
	}

	out := make([]shares.FileEntry, len(selected))
	for i, id := range selected {
		out[i] = cat.Files[id]
	}
	slices.SortFunc(out, func(a, b shares.FileEntry) int {
		return strings.Compare(a.VirtPath, b.VirtPath)
	})
	return out
}

func containsExcludedPhrase(virtPath string, excludedLower []string) bool {
	lower := strings.ToLower(virtPath)
	for _, phrase := range excludedLower {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}
