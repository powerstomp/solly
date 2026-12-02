package search

import (
	"cmp"
	"slices"
	"strings"
)

// SortField selects the field used to order search results.
type SortField string

const (
	SortDefault  SortField = ""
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
		haystack := strings.ToLower(h.Dir + `\` + h.Filename + " " + p.Username)
		for _, term := range cf.includeTerms {
			if !strings.Contains(haystack, term) {
				return false
			}
		}
		for _, term := range cf.excludeTerms {
			if strings.Contains(haystack, term) {
				return false
			}
		}
	}
	return true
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

// QueryResults filters, sorts using slices.SortFunc, and paginates the session's collected hits.
func (s *Session) QueryResults(params QueryParams) QueryResult {
	cf := compileFilter(params)

	s.mu.RLock()
	revision := s.Revision
	idle := s.Idle
	totalHits := len(s.Hits)
	id := s.ID

	matched := make([]ResultItem, 0, len(s.Hits))
	for _, h := range s.Hits {
		if int(h.PeerID) >= len(s.Peers) {
			continue
		}
		p := s.Peers[h.PeerID]
		if !cf.matches(h, p) {
			continue
		}
		matched = append(matched, ResultItem{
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
		})
	}
	s.mu.RUnlock()

	if params.Sort != SortDefault {
		desc := params.Dir == OrderDesc
		slices.SortFunc(matched, func(a, b ResultItem) int {
			c := compareResultItems(params.Sort, a, b)
			if desc {
				c = -c
			}
			if c != 0 {
				return c
			}
			// Deterministic tie-breakers.
			if c := strings.Compare(strings.ToLower(a.Dir), strings.ToLower(b.Dir)); c != 0 {
				return c
			}
			if c := strings.Compare(strings.ToLower(a.Filename), strings.ToLower(b.Filename)); c != 0 {
				return c
			}
			return strings.Compare(a.Username, b.Username)
		})
	} else if params.Dir == OrderDesc {
		slices.Reverse(matched)
	}

	filteredTotal := len(matched)
	offset := max(0, params.Offset)
	limit := params.Limit
	if offset >= filteredTotal {
		return QueryResult{
			SessionID:    id,
			Revision:     revision,
			Idle:         idle,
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

	return QueryResult{
		SessionID:    id,
		Revision:     revision,
		Idle:         idle,
		TotalHits:    totalHits,
		FilteredHits: filteredTotal,
		Offset:       offset,
		Limit:        limit,
		Items:        matched[offset:end],
	}
}

func compareResultItems(field SortField, a, b ResultItem) int {
	switch field {
	case SortFilename:
		return strings.Compare(strings.ToLower(a.Filename), strings.ToLower(b.Filename))
	case SortDir:
		return strings.Compare(strings.ToLower(a.Dir), strings.ToLower(b.Dir))
	case SortSize:
		return cmp.Compare(a.Size, b.Size)
	case SortBitrate:
		return cmp.Compare(effectiveResultBitrate(a), effectiveResultBitrate(b))
	case SortQuality:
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
		return cmp.Compare(effectiveResultBitrate(a), effectiveResultBitrate(b))
	case SortDuration:
		return cmp.Compare(a.Duration, b.Duration)
	case SortSpeed:
		return cmp.Compare(a.UploadSpeed, b.UploadSpeed)
	case SortQueue:
		return cmp.Compare(a.QueueLen, b.QueueLen)
	case SortUser:
		return strings.Compare(strings.ToLower(a.Username), strings.ToLower(b.Username))
	case SortCountry:
		return strings.Compare(strings.ToLower(a.Country), strings.ToLower(b.Country))
	case SortExt:
		return strings.Compare(a.Ext, b.Ext)
	default:
		return 0
	}
}

func effectiveResultBitrate(item ResultItem) uint32 {
	if item.Bitrate > 0 {
		return item.Bitrate
	}
	if item.SampleRate > 0 && item.BitDepth > 0 {
		return (item.SampleRate * uint32(item.BitDepth) * 2) / 1000
	}
	return 0
}
