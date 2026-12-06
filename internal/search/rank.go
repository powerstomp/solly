package search

import (
	"cmp"
	"slices"
	"strings"
)

// DefaultRankSpec defines the default priority chain for SortRank ("Recommended").
const DefaultRankSpec = "format:flac|lossless,bitdepth:16,log,buddy,slot,speed"

type rankRuleKind uint8

const (
	rankRuleFormat rankRuleKind = iota + 1
	rankRuleBitDepth16
	rankRuleBitDepth24
	rankRuleHasLog
	rankRuleBuddy
	rankRuleFreeSlot
	rankRuleSpeed
	rankRuleQueue
)

type rankRule struct {
	kind    rankRuleKind
	formats []string
}

type compiledRanker struct {
	rules    []rankRule
	needsLog bool
}

func compileRanker(spec string) compiledRanker {
	if strings.TrimSpace(spec) == "" {
		spec = DefaultRankSpec
	}

	var out compiledRanker
	for raw := range strings.SplitSeq(spec, ",") {
		rule, ok := parseRankRule(strings.TrimSpace(raw))
		if !ok {
			continue
		}
		if rule.kind == rankRuleHasLog {
			out.needsLog = true
		}
		out.rules = append(out.rules, rule)
	}
	if len(out.rules) == 0 && spec != DefaultRankSpec {
		return compileRanker(DefaultRankSpec)
	}
	return out
}

func parseRankRule(token string) (rankRule, bool) {
	if token == "" {
		return rankRule{}, false
	}
	lower := strings.ToLower(token)
	switch {
	case lower == "log" || lower == "has_log":
		return rankRule{kind: rankRuleHasLog}, true
	case lower == "buddy" || lower == "buddies" || lower == "is_buddy":
		return rankRule{kind: rankRuleBuddy}, true
	case lower == "slot" || lower == "free_slot":
		return rankRule{kind: rankRuleFreeSlot}, true
	case lower == "speed":
		return rankRule{kind: rankRuleSpeed}, true
	case lower == "queue":
		return rankRule{kind: rankRuleQueue}, true
	case strings.HasPrefix(lower, "format:"):
		rawList := strings.TrimPrefix(lower, "format:")
		var formats []string
		for part := range strings.FieldsFuncSeq(rawList, func(r rune) bool {
			return r == '|' || r == ';' || r == ' '
		}) {
			norm := strings.TrimPrefix(part, ".")
			if norm != "" && !slices.Contains(formats, norm) {
				formats = append(formats, norm)
			}
		}
		if len(formats) == 0 {
			return rankRule{}, false
		}
		return rankRule{kind: rankRuleFormat, formats: formats}, true
	case strings.HasPrefix(lower, "bitdepth:"):
		mode := strings.TrimPrefix(lower, "bitdepth:")
		switch mode {
		case "16", "16_first", "16-bit", "16bit":
			return rankRule{kind: rankRuleBitDepth16}, true
		case "24", "24_first", "24-bit", "24bit", "hi_res", "hires":
			return rankRule{kind: rankRuleBitDepth24}, true
		default:
			return rankRule{}, false
		}
	default:
		return rankRule{}, false
	}
}

func formatRankTier(snap *sessionSnapshot, h Hit, formats []string) int {
	ext := snap.extString(h.ExtID)
	for i, target := range formats {
		if target == "lossless" {
			if h.BitDepth > 0 {
				return i
			}
			continue
		}
		if ext == target {
			return i
		}
	}
	return len(formats)
}

func bitDepthRankTier(bitDepth uint8, prefer16 bool) int {
	if prefer16 {
		switch {
		case bitDepth == 16:
			return 0
		case bitDepth >= 24:
			return 1
		case bitDepth > 0:
			return 2
		default:
			return 3
		}
	}
	switch {
	case bitDepth >= 24:
		return 0
	case bitDepth == 16:
		return 1
	case bitDepth > 0:
		return 2
	default:
		return 3
	}
}

func compareBoolBest(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}

// compareCandidates compares two hits/folders best-first (< 0 means A ranks above B).
func (r compiledRanker) compareCandidates(
	snap *sessionSnapshot,
	ha Hit, pa Peer, hasLogA, buddyA bool,
	hb Hit, pb Peer, hasLogB, buddyB bool,
) int {
	for _, rule := range r.rules {
		var c int
		switch rule.kind {
		case rankRuleFormat:
			c = cmp.Compare(formatRankTier(snap, ha, rule.formats), formatRankTier(snap, hb, rule.formats))
		case rankRuleBitDepth16:
			c = cmp.Compare(bitDepthRankTier(ha.BitDepth, true), bitDepthRankTier(hb.BitDepth, true))
		case rankRuleBitDepth24:
			c = cmp.Compare(bitDepthRankTier(ha.BitDepth, false), bitDepthRankTier(hb.BitDepth, false))
		case rankRuleHasLog:
			c = compareBoolBest(hasLogA, hasLogB)
		case rankRuleBuddy:
			c = compareBoolBest(buddyA, buddyB)
		case rankRuleFreeSlot:
			c = compareBoolBest(pa.SlotAvailable, pb.SlotAvailable)
		case rankRuleSpeed:
			c = cmp.Compare(pb.UploadSpeed, pa.UploadSpeed)
		case rankRuleQueue:
			c = cmp.Compare(pa.QueueLen, pb.QueueLen)
		}
		if c != 0 {
			return c
		}
	}

	// Deterministic tie-breakers within identical rule tiers.
	if c := compareBoolBest(pa.SlotAvailable, pb.SlotAvailable); c != 0 {
		return c
	}
	if c := cmp.Compare(pb.UploadSpeed, pa.UploadSpeed); c != 0 {
		return c
	}
	if c := cmp.Compare(hb.SampleRate, ha.SampleRate); c != 0 {
		return c
	}
	if c := cmp.Compare(effectiveBitrate(hb), effectiveBitrate(ha)); c != 0 {
		return c
	}
	return cmp.Compare(pa.QueueLen, pb.QueueLen)
}

// compareWithinFolder chooses the preferred representative audio hit inside a folder.
func (r compiledRanker) compareWithinFolder(snap *sessionSnapshot, a, b Hit) int {
	aAudio := isLikelyAudioHit(snap, a)
	bAudio := isLikelyAudioHit(snap, b)
	if aAudio != bAudio {
		if aAudio {
			return -1
		}
		return 1
	}
	for _, rule := range r.rules {
		var c int
		switch rule.kind {
		case rankRuleFormat:
			c = cmp.Compare(formatRankTier(snap, a, rule.formats), formatRankTier(snap, b, rule.formats))
		case rankRuleBitDepth16:
			c = cmp.Compare(bitDepthRankTier(a.BitDepth, true), bitDepthRankTier(b.BitDepth, true))
		case rankRuleBitDepth24:
			c = cmp.Compare(bitDepthRankTier(a.BitDepth, false), bitDepthRankTier(b.BitDepth, false))
		}
		if c != 0 {
			return c
		}
	}
	return compareHitQuality(b, a)
}

func isLikelyAudioHit(snap *sessionSnapshot, h Hit) bool {
	if h.BitDepth > 0 || h.Bitrate > 0 || h.Duration > 0 || h.SampleRate > 0 {
		return true
	}
	ext := snap.extString(h.ExtID)
	switch ext {
	case "log", "cue", "lrc", "txt", "nfo", "md5", "sfv",
		"m3u", "m3u8", "pls", "jpg", "jpeg", "png", "gif", "webp", "bmp", "pdf", "url":
		return false
	default:
		return ext != ""
	}
}

const (
	compFlagHasLog     uint8 = 1 << 0
	compFlagHasReq     uint8 = 1 << 1
	compFlagMixedAudio uint8 = 1 << 2
)

type folderCompanionIndex struct {
	flags  []uint8
	hasReq bool
}

func isAudioFormatExt(ext string) bool {
	switch ext {
	case "flac", "wav", "alac", "aiff", "aif", "ape", "wv", "dsf", "dff",
		"mp3", "opus", "ogg", "oga", "aac", "m4a", "wma":
		return true
	default:
		return false
	}
}

func scanFolderCompanions(snap *sessionSnapshot, requireExts []string, needLog, detectMixed bool) folderCompanionIndex {
	var reqSet map[string]struct{}
	if len(requireExts) > 0 {
		reqSet = make(map[string]struct{}, len(requireExts))
		for _, ext := range requireExts {
			norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
			if norm != "" {
				reqSet[norm] = struct{}{}
			}
		}
	}

	idx := folderCompanionIndex{hasReq: len(reqSet) > 0}
	if (!needLog && !idx.hasReq && !detectMixed) || len(snap.folders) == 0 {
		return idx
	}

	idx.flags = make([]uint8, len(snap.folders))
	var firstAudioExt []uint16
	if detectMixed {
		firstAudioExt = make([]uint16, len(snap.folders))
	}
	for i := range snap.hits {
		h := snap.hits[i]
		if int(h.FolderID) >= len(idx.flags) {
			continue
		}
		ext := snap.extString(h.ExtID)
		if needLog && ext == "log" {
			idx.flags[h.FolderID] |= compFlagHasLog
		}
		if idx.hasReq {
			if _, ok := reqSet[ext]; ok {
				idx.flags[h.FolderID] |= compFlagHasReq
			}
		}
		if detectMixed && h.ExtID < 0xffff && isAudioFormatExt(ext) {
			seen := firstAudioExt[h.FolderID]
			marker := h.ExtID + 1
			if seen == 0 {
				firstAudioExt[h.FolderID] = marker
			} else if seen != marker {
				idx.flags[h.FolderID] |= compFlagMixedAudio
			}
		}
	}
	return idx
}

func (idx *folderCompanionIndex) folderHasLog(folderID uint32) bool {
	if int(folderID) >= len(idx.flags) {
		return false
	}
	return idx.flags[folderID]&compFlagHasLog != 0
}

func (idx *folderCompanionIndex) folderHasMixedAudio(folderID uint32) bool {
	if int(folderID) >= len(idx.flags) {
		return false
	}
	return idx.flags[folderID]&compFlagMixedAudio != 0
}

func resolvePeerBuddies(peers []Peer, isBuddy func(string) bool) []bool {
	if isBuddy == nil || len(peers) == 0 {
		return nil
	}
	out := make([]bool, len(peers))
	for i, p := range peers {
		out[i] = isBuddy(p.Username)
	}
	return out
}

func (idx *folderCompanionIndex) matchesRequiredExt(folderID uint32) bool {
	if !idx.hasReq {
		return true
	}
	if int(folderID) >= len(idx.flags) {
		return false
	}
	return idx.flags[folderID]&compFlagHasReq != 0
}

// selectTopPage returns ids[offset:end] ordered by cmpFn using a bounded max-heap when
// only a small prefix of the full slice is requested.
func selectTopPage(ids []uint32, offset, end, heapCap int, cmpFn func(a, b uint32) int) []uint32 {
	total := len(ids)
	if end > 0 && end <= heapCap && end < total/4 {
		top := slices.Clone(ids[:end])
		for i := end/2 - 1; i >= 0; i-- {
			siftDownMax(top, i, cmpFn)
		}
		for _, id := range ids[end:] {
			if cmpFn(id, top[0]) < 0 {
				top[0] = id
				siftDownMax(top, 0, cmpFn)
			}
		}
		slices.SortFunc(top, cmpFn)
		return top[offset:end]
	}
	slices.SortFunc(ids, cmpFn)
	return ids[offset:end]
}
