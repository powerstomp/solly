package search

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/RoaringBitmap/roaring/v2"

	"github.com/powerstomp/sovlseek/internal/shares"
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

	excludedSet := make(map[string]struct{})
	partialSet := make(map[string]struct{})

	if strings.ContainsAny(lower, "-*") {
		for word := range strings.FieldsSeq(lower) {
			if word == "" {
				continue
			}
			switch word[0] {
			case '-':
				for _, tok := range shares.Tokenize(word) {
					excludedSet[tok] = struct{}{}
				}
			case '*':
				for _, tok := range shares.Tokenize(word) {
					partialSet[tok] = struct{}{}
				}
			}
		}
	}

	includedSet := make(map[string]struct{})
	for _, tok := range shares.Tokenize(lower) {
		if _, isExcl := excludedSet[tok]; isExcl {
			continue
		}
		if _, isPart := partialSet[tok]; isPart {
			continue
		}
		includedSet[tok] = struct{}{}
	}

	included := slices.Collect(maps.Keys(includedSet))
	partial := slices.Collect(maps.Keys(partialSet))
	excluded := slices.Collect(maps.Keys(excludedSet))
	slices.Sort(included)
	slices.Sort(partial)
	slices.Sort(excluded)

	return ParsedQuery{
		Included: included,
		Partial:  partial,
		Excluded: excluded,
	}
}

// EvalOptions configures inbound search evaluation against a ShareCatalog.
type EvalOptions struct {
	Tier              shares.PermTier
	RevealBuddyShares bool
	MaxResults        int
	MinSearchChars    int
	ExcludedPhrases   []string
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
	if opts.MinSearchChars > 0 && utf8.RuneCountInString(trimmed) < opts.MinSearchChars {
		return EvalResult{}
	}

	pq := ParseInboundQuery(trimmed)
	if len(pq.Included) == 0 {
		return EvalResult{}
	}

	// Look up all included bitmaps and pick the smallest one first.
	incBitmaps := make([]*roaring.Bitmap, 0, len(pq.Included))
	minIdx := 0
	var minCard uint64
	for i, tok := range pq.Included {
		bm := cat.Postings[tok]
		if bm == nil || bm.IsEmpty() {
			return EvalResult{}
		}
		card := bm.GetCardinality()
		if i == 0 || card < minCard {
			minIdx = i
			minCard = card
		}
		incBitmaps = append(incBitmaps, bm)
	}

	res := incBitmaps[minIdx].Clone()
	for i, bm := range incBitmaps {
		if i == minIdx {
			continue
		}
		res.And(bm)
		if res.IsEmpty() {
			return EvalResult{}
		}
	}

	// Apply *suffix partial terms via FastOr + And.
	for _, suffix := range pq.Partial {
		var matches []*roaring.Bitmap
		for key, bm := range cat.Postings {
			if len(key) >= len(suffix) && strings.HasSuffix(key, suffix) {
				matches = append(matches, bm)
			}
		}
		if len(matches) == 0 {
			return EvalResult{}
		}
		combined := roaring.FastOr(matches...)
		res.And(combined)
		if res.IsEmpty() {
			return EvalResult{}
		}
	}

	// Subtract -excluded terms via AndNot.
	for _, excl := range pq.Excluded {
		if bm := cat.Postings[excl]; bm != nil {
			res.AndNot(bm)
			if res.IsEmpty() {
				return EvalResult{}
			}
		}
	}

	// Apply BuddyMask public/buddy split.
	var pubBM, privBM *roaring.Bitmap
	if opts.Tier == shares.PermBuddy {
		pubBM = res
	} else {
		if cat.BuddyMask != nil {
			if opts.RevealBuddyShares {
				privBM = res.Clone()
				privBM.And(cat.BuddyMask)
			}
			res.AndNot(cat.BuddyMask)
		}
		pubBM = res
	}

	excludedLower := make([]string, 0, len(opts.ExcludedPhrases))
	for _, p := range opts.ExcludedPhrases {
		if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
			excludedLower = append(excludedLower, lp)
		}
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

// PackFileSearchResponse encodes and zlib-compresses a FileSearchResponse (peer code 9) body.
func PackFileSearchResponse(username string, token uint32, slotAvailable bool, uploadSpeed, queueLen uint32, res EvalResult) ([]byte, error) {
	var raw []byte
	raw = shares.AppendPackedString(raw, username)
	raw = binary.LittleEndian.AppendUint32(raw, token)
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(res.Public)))
	for _, e := range res.Public {
		raw = shares.AppendPackedFileInfo(raw, e.VirtPath, e)
	}

	if slotAvailable {
		raw = append(raw, 1)
	} else {
		raw = append(raw, 0)
	}
	raw = binary.LittleEndian.AppendUint32(raw, uploadSpeed)
	raw = binary.LittleEndian.AppendUint32(raw, queueLen)
	raw = binary.LittleEndian.AppendUint32(raw, 0) // unknown
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(res.Private)))
	for _, e := range res.Private {
		raw = shares.AppendPackedFileInfo(raw, e.VirtPath, e)
	}

	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
