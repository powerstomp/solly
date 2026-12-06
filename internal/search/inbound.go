package search

import (
	"cmp"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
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
	if cat != nil && cat.NumFolders() > 0 && cat.NumFiles() > 0 {
		maxPhraseLen := 0
		for _, p := range excludedLower {
			if len(p) > maxPhraseLen {
				maxPhraseLen = len(p)
			}
		}
		numFolders := cat.NumFolders()
		workers := min(max(1, runtime.GOMAXPROCS(0)), 8)
		if cat.NumFiles() < 4096 || numFolders < workers*2 {
			workers = 1
		}

		scanRange := func(startF, endF int) *roaring.Bitmap {
			var local *roaring.Bitmap
			var scratch []byte
			for fid := startF; fid < endF; fid++ {
				startID, endID := cat.FolderRange(uint32(fid))
				if startID >= endID {
					continue
				}
				if cat.FolderContainsAnyPhraseFold(uint32(fid), excludedLower, &scratch) {
					if local == nil {
						local = roaring.New()
					}
					local.AddRange(uint64(startID), uint64(endID))
					continue
				}
				for id := startID; id < endID; id++ {
					if cat.FileTailContainsAnyPhraseFold(id, maxPhraseLen, excludedLower, &scratch) {
						if local == nil {
							local = roaring.New()
						}
						local.Add(id)
					}
				}
			}
			return local
		}

		if workers == 1 {
			bm = scanRange(0, numFolders)
		} else {
			shards := make([]*roaring.Bitmap, workers)
			var wg sync.WaitGroup
			for w := range workers {
				sf := (w * numFolders) / workers
				ef := ((w + 1) * numFolders) / workers
				wg.Go(func() {
					shards[w] = scanRange(sf, ef)
				})
			}
			wg.Wait()
			for _, sb := range shards {
				if sb == nil {
					continue
				}
				if bm == nil {
					bm = sb
				} else {
					bm.Or(sb)
				}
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
	prevFolder := uint32(math.MaxUint32)
	prevFolderMatched := false
	for {
		n := it.NextMany(buf)
		if n == 0 {
			break
		}
		for _, id := range buf[:n] {
			fid := cat.FileFolderID(id)
			if fid != prevFolder {
				prevFolder = fid
				prevFolderMatched = cat.FolderHasSuffixToken(fid, suffix)
			}
			if prevFolderMatched || cat.FileNameHasSuffixToken(id, suffix) {
				keep.Add(id)
			}
		}
	}
	return keep
}

// floydSampleIndices picks k distinct uniformly random indices from [0, n) sorted ascending.
func floydSampleIndices(n, k int) []uint32 {
	picked := make(map[uint32]struct{}, k)
	out := make([]uint32, 0, k)
	for i := n - k; i < n; i++ {
		r := uint32(rand.IntN(i + 1))
		if _, exists := picked[r]; exists {
			r = uint32(i)
		}
		picked[r] = struct{}{}
		out = append(out, r)
	}
	slices.Sort(out)
	return out
}

func collectBitmapEntries(cat *shares.ShareCatalog, bm *roaring.Bitmap, limit int, excludedLower []string) []shares.FileEntry {
	if bm == nil || bm.IsEmpty() || limit <= 0 {
		return nil
	}

	numFiles := cat.NumFiles()
	card := bm.GetCardinality()
	var selected []uint32
	var scratch []byte

	// Jump straight to random ranks via Roaring Select() when candidate set is much larger
	// than limit, avoiding a full bitmap scan + per-element RNG calls.
	if card > uint64(limit*4) && card <= uint64(math.MaxUint32) {
		sampleCount := limit
		if len(excludedLower) > 0 {
			sampleCount = min(int(card), max(limit*3, limit+32))
		}
		ranks := floydSampleIndices(int(card), sampleCount)
		selected = make([]uint32, 0, limit)
		droppedByExcl := 0
		for _, rank := range ranks {
			id, err := bm.Select(rank)
			if err != nil || int(id) >= numFiles {
				continue
			}
			if len(excludedLower) > 0 && cat.ContainsAnyPhraseFoldScratch(id, excludedLower, &scratch) {
				droppedByExcl++
				continue
			}
			selected = append(selected, id)
			if len(selected) == limit {
				break
			}
		}
		// Only fall back to sequential reservoir sampling if excluded filtering trimmed too many hits
		// and there are still unvisited items in bm.
		if len(selected) < limit && droppedByExcl > 0 && sampleCount < int(card) {
			selected = nil
		}
	}

	if selected == nil {
		selected = make([]uint32, 0, min(int(card), limit))
		buf := make([]uint32, 256)
		it := bm.ManyIterator()
		seen := 0

		for {
			n := it.NextMany(buf)
			if n == 0 {
				break
			}
			for _, id := range buf[:n] {
				if int(id) >= numFiles {
					continue
				}
				if len(excludedLower) > 0 && cat.ContainsAnyPhraseFoldScratch(id, excludedLower, &scratch) {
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
	}

	if len(selected) == 0 {
		return nil
	}

	out := make([]shares.FileEntry, 0, len(selected))
	for _, id := range selected {
		if entry, ok := cat.Entry(id); ok {
			out = append(out, entry)
		}
	}
	slices.SortFunc(out, func(a, b shares.FileEntry) int {
		return strings.Compare(a.VirtPath, b.VirtPath)
	})
	return out
}
