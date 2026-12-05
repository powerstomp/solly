package search

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SortField selects the field used to order search results.
type SortField string

const (
	SortDefault  SortField = ""
	SortRank     SortField = "rank"
	SortFilename SortField = "filename"
	SortDir      SortField = "dir"
	SortSize     SortField = "size"
	SortBitrate  SortField = "bitrate"
	SortQuality  SortField = "quality"
	SortDuration SortField = "duration"
	SortSpeed    SortField = "speed"
	SortQueue    SortField = "queue"
	SortUser     SortField = "user"
	SortCountry  SortField = "country"
	SortExt      SortField = "ext"
)

// SortOrder specifies ascending or descending sort order.
type SortOrder string

const (
	OrderAsc  SortOrder = "asc"
	OrderDesc SortOrder = "desc"
)

// QueryParams configures filtering, sorting, and pagination on a Session's results.
type QueryParams struct {
	Offset        int
	Limit         int
	Sort          SortField
	Dir           SortOrder
	Include       string
	Exclude       string
	Exts          []string
	ExcludeExts   []string
	RequireExts   []string
	Rank          string
	MinSize       uint64
	MaxSize       uint64
	MinBitrate    uint32
	MaxBitrate    uint32
	MinDuration   uint32
	MaxDuration   uint32
	MinSampleRate uint32
	MinBitDepth   uint8
	LosslessOnly  bool
	SlotOnly      bool
	PublicOnly    bool
	Country       string
}

// ResultItem is a denormalized search hit joined with its responding peer metadata.
type ResultItem struct {
	Username      string `json:"username"`
	Country       string `json:"country"`
	UploadSpeed   uint32 `json:"upload_speed"`
	QueueLen      uint32 `json:"queue_len"`
	SlotAvailable bool   `json:"slot_available"`
	Dir           string `json:"dir"`
	Filename      string `json:"filename"`
	Ext           string `json:"ext"`
	Size          uint64 `json:"size"`
	Duration      uint32 `json:"duration"`
	Bitrate       uint32 `json:"bitrate"`
	SampleRate    uint32 `json:"sample_rate"`
	BitDepth      uint8  `json:"bit_depth"`
	IsVBR         bool   `json:"is_vbr"`
	IsPrivate     bool   `json:"is_private"`
}

// QueryResult holds a filtered, sorted, paginated slice of search results.
type QueryResult struct {
	SessionID    string       `json:"session_id"`
	Revision     uint64       `json:"revision"`
	Idle         bool         `json:"idle"`
	TotalHits    int          `json:"total_hits"`
	FilteredHits int          `json:"filtered_hits"`
	Offset       int          `json:"offset"`
	Limit        int          `json:"limit"`
	Items        []ResultItem `json:"items"`
}

type compiledFilter struct {
	includeTerms []string
	excludeTerms []string
	includeExts  map[string]struct{}
	excludeExts  map[string]struct{}
	country      string
	params       QueryParams
}

func compileFilter(p QueryParams) compiledFilter {
	cf := compiledFilter{
		params:  p,
		country: strings.ToUpper(strings.TrimSpace(p.Country)),
	}
	for w := range strings.FieldsSeq(strings.ToLower(p.Include)) {
		cf.includeTerms = append(cf.includeTerms, w)
	}
	for w := range strings.FieldsSeq(strings.ToLower(p.Exclude)) {
		cf.excludeTerms = append(cf.excludeTerms, w)
	}
	if len(p.Exts) > 0 {
		cf.includeExts = make(map[string]struct{}, len(p.Exts))
		for _, ext := range p.Exts {
			norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
			if norm != "" {
				cf.includeExts[norm] = struct{}{}
			}
		}
	}
	if len(p.ExcludeExts) > 0 {
		cf.excludeExts = make(map[string]struct{}, len(p.ExcludeExts))
		for _, ext := range p.ExcludeExts {
			norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
			if norm != "" {
				cf.excludeExts[norm] = struct{}{}
			}
		}
	}
	return cf
}

func (cf *compiledFilter) matches(h Hit, p Peer) bool {
	if cf.params.SlotOnly && !p.SlotAvailable {
		return false
	}
	if cf.params.PublicOnly && h.IsPrivate {
		return false
	}
	if cf.params.LosslessOnly && h.BitDepth == 0 {
		return false
	}
	if cf.country != "" && !strings.EqualFold(p.Country, cf.country) {
		return false
	}
	if cf.params.MinSize > 0 && h.Size < cf.params.MinSize {
		return false
	}
	if cf.params.MaxSize > 0 && h.Size > cf.params.MaxSize {
		return false
	}
	effBitrate := effectiveBitrate(h)
	if cf.params.MinBitrate > 0 && effBitrate < cf.params.MinBitrate {
		return false
	}
	if cf.params.MaxBitrate > 0 && effBitrate > cf.params.MaxBitrate {
		return false
	}
	if cf.params.MinDuration > 0 && h.Duration < cf.params.MinDuration {
		return false
	}
	if cf.params.MaxDuration > 0 && h.Duration > cf.params.MaxDuration {
		return false
	}
	if cf.params.MinSampleRate > 0 && h.SampleRate < cf.params.MinSampleRate {
		return false
	}
	if cf.params.MinBitDepth > 0 && h.BitDepth < cf.params.MinBitDepth {
		return false
	}
	if len(cf.includeExts) > 0 {
		if _, ok := cf.includeExts[h.Ext]; !ok {
			return false
		}
	}
	if len(cf.excludeExts) > 0 {
		if _, ok := cf.excludeExts[h.Ext]; ok {
			return false
		}
	}
	if len(cf.includeTerms) > 0 || len(cf.excludeTerms) > 0 {
		for _, term := range cf.includeTerms {
			if !hitContainsFold(h, p.Username, term) {
				return false
			}
		}
		for _, term := range cf.excludeTerms {
			if hitContainsFold(h, p.Username, term) {
				return false
			}
		}
	}
	return true
}

func hitContainsFold(h Hit, username, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	if strings.ContainsRune(needleLower, '\\') {
		return containsFold(h.Dir+`\`+h.Filename, needleLower)
	}
	return containsFold(h.Dir, needleLower) ||
		containsFold(h.Filename, needleLower) ||
		containsFold(username, needleLower)
}

func effectiveBitrate(h Hit) uint32 {
	if h.Bitrate > 0 {
		return h.Bitrate
	}
	if h.SampleRate > 0 && h.BitDepth > 0 {
		return (h.SampleRate * uint32(h.BitDepth) * 2) / 1000
	}
	return 0
}

type sessionSnapshot struct {
	id       string
	revision uint64
	idle     bool
	peers    []Peer
	hits     []Hit
}

func (s *Session) snapshot() sessionSnapshot {
	s.mu.RLock()
	nHits := len(s.Hits)
	snap := sessionSnapshot{
		id:       s.ID,
		revision: s.Revision,
		idle:     s.Idle,
		peers:    slices.Clone(s.Peers),
		hits:     s.Hits[:nHits:nHits],
	}
	s.mu.RUnlock()
	return snap
}

func makeResultItem(h Hit, p Peer) ResultItem {
	return ResultItem{
		Username:      p.Username,
		Country:       p.Country,
		UploadSpeed:   p.UploadSpeed,
		QueueLen:      p.QueueLen,
		SlotAvailable: p.SlotAvailable,
		Dir:           h.Dir,
		Filename:      h.Filename,
		Ext:           h.Ext,
		Size:          h.Size,
		Duration:      h.Duration,
		Bitrate:       h.Bitrate,
		SampleRate:    h.SampleRate,
		BitDepth:      h.BitDepth,
		IsVBR:         h.IsVBR,
		IsPrivate:     h.IsPrivate,
	}
}

// QueryResults filters, sorts, and paginates the session's collected hits using zero-allocation
// case-insensitive comparisons and bounded top-K selection for small pages.
func (s *Session) QueryResults(params QueryParams) QueryResult {
	cf := compileFilter(params)
	useRank := params.Sort == SortRank
	var ranker compiledRanker
	if useRank {
		ranker = compileRanker(params.Rank)
	}
	snap := s.snapshot()
	totalHits := len(snap.hits)
	companions := scanFolderCompanions(&snap, params.RequireExts, useRank && ranker.needsLog)

	matched := make([]uint32, 0, min(totalHits, 1024))
	for i := range snap.hits {
		h := snap.hits[i]
		if int(h.PeerID) >= len(snap.peers) {
			continue
		}
		if cf.matches(h, snap.peers[h.PeerID]) && companions.matchesRequiredExt(h.PeerID, h.Dir) {
			matched = append(matched, uint32(i))
		}
	}

	filteredTotal := len(matched)
	offset := max(0, params.Offset)
	limit := params.Limit
	if offset >= filteredTotal {
		return QueryResult{
			SessionID:    snap.id,
			Revision:     snap.revision,
			Idle:         snap.idle,
			TotalHits:    totalHits,
			FilteredHits: filteredTotal,
			Offset:       offset,
			Limit:        limit,
			Items:        []ResultItem{},
		}
	}

	end := filteredTotal
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}

	var pageIDs []uint32
	if params.Sort == SortDefault {
		pageIDs = make([]uint32, end-offset)
		if params.Dir == OrderDesc {
			for i := offset; i < end; i++ {
				pageIDs[i-offset] = matched[filteredTotal-1-i]
			}
		} else {
			copy(pageIDs, matched[offset:end])
		}
	} else {
		desc := params.Dir == OrderDesc
		cmpID := func(ia, ib uint32) int {
			if useRank {
				a, b := snap.hits[ia], snap.hits[ib]
				pa, pb := snap.peers[a.PeerID], snap.peers[b.PeerID]
				if c := ranker.compareCandidates(
					a, pa, companions.folderHasLog(a.PeerID, a.Dir),
					b, pb, companions.folderHasLog(b.PeerID, b.Dir),
				); c != 0 {
					return c
				}
				if c := compareFold(a.Dir, b.Dir); c != 0 {
					return c
				}
				if c := compareFold(a.Filename, b.Filename); c != 0 {
					return c
				}
				return strings.Compare(pa.Username, pb.Username)
			}
			return compareHitsAt(params.Sort, desc, &snap, ia, ib)
		}
		pageIDs = selectTopPage(matched, offset, end, 2048, cmpID)
	}

	items := make([]ResultItem, len(pageIDs))
	for i, idx := range pageIDs {
		h := snap.hits[idx]
		items[i] = makeResultItem(h, snap.peers[h.PeerID])
	}

	return QueryResult{
		SessionID:    snap.id,
		Revision:     snap.revision,
		Idle:         snap.idle,
		TotalHits:    totalHits,
		FilteredHits: filteredTotal,
		Offset:       offset,
		Limit:        limit,
		Items:        items,
	}
}

func siftDownMax(heap []uint32, root int, cmpFn func(a, b uint32) int) {
	n := len(heap)
	for {
		left := 2*root + 1
		if left >= n {
			break
		}
		largest := left
		if right := left + 1; right < n && cmpFn(heap[right], heap[left]) > 0 {
			largest = right
		}
		if cmpFn(heap[largest], heap[root]) <= 0 {
			break
		}
		heap[root], heap[largest] = heap[largest], heap[root]
		root = largest
	}
}

func compareHitsAt(field SortField, desc bool, snap *sessionSnapshot, ia, ib uint32) int {
	a := snap.hits[ia]
	b := snap.hits[ib]
	pa := snap.peers[a.PeerID]
	pb := snap.peers[b.PeerID]
	c := compareHitPair(field, a, pa, b, pb)
	if desc {
		c = -c
	}
	if c != 0 {
		return c
	}
	if c := compareFold(a.Dir, b.Dir); c != 0 {
		return c
	}
	if c := compareFold(a.Filename, b.Filename); c != 0 {
		return c
	}
	return strings.Compare(pa.Username, pb.Username)
}

func compareHitQuality(a, b Hit) int {
	aLossless := a.BitDepth > 0
	bLossless := b.BitDepth > 0
	if aLossless != bLossless {
		if aLossless {
			return 1
		}
		return -1
	}
	if aLossless {
		if c := cmp.Compare(a.BitDepth, b.BitDepth); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SampleRate, b.SampleRate); c != 0 {
			return c
		}
	}
	return cmp.Compare(effectiveBitrate(a), effectiveBitrate(b))
}

func compareHitPair(field SortField, a Hit, pa Peer, b Hit, pb Peer) int {
	switch field {
	case SortFilename:
		return compareFold(a.Filename, b.Filename)
	case SortDir:
		return compareFold(a.Dir, b.Dir)
	case SortSize:
		return cmp.Compare(a.Size, b.Size)
	case SortBitrate:
		return cmp.Compare(effectiveBitrate(a), effectiveBitrate(b))
	case SortQuality:
		return compareHitQuality(a, b)
	case SortDuration:
		return cmp.Compare(a.Duration, b.Duration)
	case SortSpeed:
		return cmp.Compare(pa.UploadSpeed, pb.UploadSpeed)
	case SortQueue:
		return cmp.Compare(pa.QueueLen, pb.QueueLen)
	case SortUser:
		return compareFold(pa.Username, pb.Username)
	case SortCountry:
		return compareFold(pa.Country, pb.Country)
	case SortExt:
		return strings.Compare(a.Ext, b.Ext)
	default:
		return 0
	}
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// compareFold performs zero-allocation case-insensitive lexicographical comparison.
func compareFold(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		ba, bb := a[i], b[i]
		if ba >= utf8.RuneSelf || bb >= utf8.RuneSelf {
			return compareFoldUnicode(a[i:], b[i:])
		}
		la, lb := asciiLower(ba), asciiLower(bb)
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
	}
	return cmp.Compare(len(a), len(b))
}

func compareFoldUnicode(a, b string) int {
	for len(a) > 0 && len(b) > 0 {
		ra, sa := utf8.DecodeRuneInString(a)
		rb, sb := utf8.DecodeRuneInString(b)
		la, lb := unicode.ToLower(ra), unicode.ToLower(rb)
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		a = a[sa:]
		b = b[sb:]
	}
	return cmp.Compare(len(a), len(b))
}

// containsFold reports whether lowercased ASCII/UTF-8 needleLower occurs in s without allocations.
func containsFold(s, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	if len(s) < len(needleLower) {
		return false
	}
	// Fall back if either string uses non-ASCII bytes.
	for i := range len(needleLower) {
		if needleLower[i] >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(s), needleLower)
		}
	}
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(s), needleLower)
		}
	}
	first := needleLower[0]
	limit := len(s) - len(needleLower)
	for i := 0; i <= limit; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		match := true
		for j := 1; j < len(needleLower); j++ {
			if asciiLower(s[i+j]) != needleLower[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
