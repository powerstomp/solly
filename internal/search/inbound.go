package search

import (
	"cmp"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/RoaringBitmap/roaring/v2"

	"github.com/powerstomp/solly/internal/shares"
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
	return parseInboundQueryInto(query, nil)
}

func parseInboundQueryInto(query string, incBuf []string) ParsedQuery {
	lower := strings.ToLower(query)
	if lower == "" {
		return ParsedQuery{}
	}

	if !strings.ContainsAny(lower, "-*") {
		included := dedupSortedTokens(shares.AppendTokens(incBuf, lower))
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

	tokens := shares.AppendTokens(incBuf, lower)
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
	// Deprecated: Excluded phrases are evaluated at query time via ExcludedPhrases.
	ExcludedIndex *ExcludedIndex
}

// ExcludedIndex caches a precomputed Roaring mask of excluded files bound to a ShareCatalog.
//
// Deprecated: Excluded phrases are evaluated at query time in collectBitmapEntries; retained as reference.
type ExcludedIndex struct {
	cat     *shares.ShareCatalog
	phrases []string
	mask    *roaring.Bitmap
}

// NewExcludedIndex precomputes a Roaring bitmap of all FileIDs in cat whose VirtPath
// contains any phrase in phrases (case-insensitive).
//
// Deprecated: Excluded phrases are evaluated at query time in collectBitmapEntries; retained as reference.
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
	if len(phrases) == 0 {
		return nil
	}
	clean := true
	for _, p := range phrases {
		if p == "" || strings.TrimSpace(p) != p || strings.ContainsFunc(p, unicode.IsUpper) {
			clean = false
			break
		}
	}
	if clean {
		return phrases
	}
	out := make([]string, 0, len(phrases))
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

	var tokScratch [MaxInboundTokens * 2]string
	pq := parseInboundQueryInto(trimmed, tokScratch[:0])
	if len(pq.Included) == 0 ||
		len(pq.Included) > MaxInboundTokens ||
		len(pq.Excluded) > MaxInboundTokens ||
		len(pq.Partial) > MaxPartialTokens {
		return EvalResult{}
	}

	// Look up all included bitmaps, sort smallest-first, and intersect via FastAnd.
	var bmScratch [MaxInboundTokens]*roaring.Bitmap
	incBitmaps := bmScratch[:0]
	for _, tok := range pq.Included {
		bm := cat.Postings[tok]
		if bm == nil || bm.IsEmpty() {
			return EvalResult{}
		}
		incBitmaps = append(incBitmaps, bm)
	}

	var res *roaring.Bitmap
	if len(incBitmaps) == 1 {
		res = incBitmaps[0].Clone()
	} else {
		slices.SortFunc(incBitmaps, func(a, b *roaring.Bitmap) int {
			return cmp.Compare(a.GetCardinality(), b.GetCardinality())
		})
		res = roaring.FastAnd(incBitmaps...)
	}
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

type exclusionMemoFilter struct {
	cat          *shares.ShareCatalog
	phrases      []string
	maxPhraseLen int
	scratch      []byte
	prevFolder   uint32
	prevExcluded bool
}

func newExclusionMemoFilter(cat *shares.ShareCatalog, excludedLower []string) *exclusionMemoFilter {
	maxLen := 0
	for _, p := range excludedLower {
		maxLen = max(maxLen, len(p))
	}
	return &exclusionMemoFilter{
		cat:          cat,
		phrases:      excludedLower,
		maxPhraseLen: maxLen,
		prevFolder:   math.MaxUint32,
	}
}

func (f *exclusionMemoFilter) isExcluded(id uint32) bool {
	fid := f.cat.FileFolderID(id)
	if fid != f.prevFolder {
		f.prevFolder = fid
		f.prevExcluded = f.cat.FolderContainsAnyPhraseFold(fid, f.phrases, &f.scratch)
	}
	if f.prevExcluded {
		return true
	}
	return f.cat.FileTailContainsAnyPhraseFold(id, f.maxPhraseLen, f.phrases, &f.scratch)
}

func collectBitmapEntries(cat *shares.ShareCatalog, bm *roaring.Bitmap, limit int, excludedLower []string) []shares.FileEntry {
	if bm == nil || bm.IsEmpty() || limit <= 0 {
		return nil
	}

	numFiles := cat.NumFiles()
	card := bm.GetCardinality()
	var selected []uint32
	var filter *exclusionMemoFilter
	if len(excludedLower) > 0 {
		filter = newExclusionMemoFilter(cat, excludedLower)
	}

	smallCap := max(uint64(limit)*8, 512)
	switch {
	case card <= smallCap:
		var stackBuf [512]uint32
		var allIDs []uint32
		if int(card) <= len(stackBuf) {
			allIDs = stackBuf[:0]
		} else {
			allIDs = make([]uint32, 0, int(card))
		}
		var iterBuf [256]uint32
		it := bm.ManyIterator()
		for {
			n := it.NextMany(iterBuf[:])
			if n == 0 {
				break
			}
			for _, id := range iterBuf[:n] {
				if int(id) < numFiles {
					allIDs = append(allIDs, id)
				}
			}
		}
		if len(allIDs) <= limit {
			if filter == nil {
				selected = allIDs
			} else {
				selected = allIDs[:0]
				for _, id := range allIDs {
					if !filter.isExcluded(id) {
						selected = append(selected, id)
					}
				}
			}
			break
		}
		// Partial Fisher-Yates selects limit random candidates into allIDs[:limit].
		for i := range limit {
			j := i + rand.IntN(len(allIDs)-i)
			allIDs[i], allIDs[j] = allIDs[j], allIDs[i]
		}
		picked := allIDs[:limit]
		if filter == nil {
			selected = picked
			break
		}
		// Sort picked IDs by fileID (= ascending folderID) so folder exclusion checks once per album.
		slices.Sort(picked)
		selected = make([]uint32, 0, limit)
		for _, id := range picked {
			if !filter.isExcluded(id) {
				selected = append(selected, id)
			}
		}
		// Refill from remaining pool only if excluded files dropped us below limit.
		for remStart := limit; len(selected) < limit && remStart < len(allIDs); {
			batchEnd := min(remStart+(limit-len(selected)), len(allIDs))
			for i := remStart; i < batchEnd; i++ {
				j := i + rand.IntN(len(allIDs)-i)
				allIDs[i], allIDs[j] = allIDs[j], allIDs[i]
			}
			extra := allIDs[remStart:batchEnd]
			slices.Sort(extra)
			for _, id := range extra {
				if !filter.isExcluded(id) {
					selected = append(selected, id)
				}
			}
			remStart = batchEnd
		}

	case card <= uint64(math.MaxUint32):
		// Jump straight to sorted random ranks via Roaring Select(), preserving ascending folder order.
		sampleCount := limit
		if filter != nil {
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
			if filter != nil && filter.isExcluded(id) {
				droppedByExcl++
				continue
			}
			selected = append(selected, id)
			if len(selected) == limit {
				break
			}
		}
		if len(selected) < limit && droppedByExcl > 0 && sampleCount < int(card) {
			selected = nil
		}
	}

	if selected == nil {
		// Fallback for huge/overflow bitmaps or heavy exclusions (>2/3 rejected in random sample).
		if filter != nil {
			filter.prevFolder = math.MaxUint32
		}
		selected = make([]uint32, 0, min(int(card), limit))
		var iterBuf [256]uint32
		it := bm.ManyIterator()
		seen := 0

		for {
			n := it.NextMany(iterBuf[:])
			if n == 0 {
				break
			}
			for _, id := range iterBuf[:n] {
				if int(id) >= numFiles {
					continue
				}
				if filter != nil && filter.isExcluded(id) {
					continue
				}
				if len(selected) < limit {
					selected = append(selected, id)
				} else {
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
