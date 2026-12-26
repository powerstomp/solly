package search

import (
	"cmp"
	"slices"
	"strings"
)

// FolderFile holds per-file metadata inside a FolderGroup without repeating parent peer/dir fields.
type FolderFile struct {
	Filename    string `json:"filename"`
	Ext         string `json:"ext"`
	Size        uint64 `json:"size"`
	Duration    uint32 `json:"duration,omitempty"`
	Bitrate     uint32 `json:"bitrate,omitempty"`
	SampleRate  uint32 `json:"sample_rate,omitempty"`
	BitDepth    uint8  `json:"bit_depth,omitempty"`
	IsVBR       bool   `json:"is_vbr"`
	IsPrivate   bool   `json:"is_private"`
	IsPreferred bool   `json:"is_preferred"`
}

// FolderGroup represents one directory from a responding peer in grouped search results.
type FolderGroup struct {
	Dir             string       `json:"dir"`
	FileCount       int          `json:"file_count"`
	TotalSize       uint64       `json:"total_size"`
	Ext             string       `json:"ext"`
	Bitrate         uint32       `json:"bitrate"`
	SampleRate      uint32       `json:"sample_rate"`
	BitDepth        uint8        `json:"bit_depth"`
	IsVBR           bool         `json:"is_vbr"`
	IsPrivate       bool         `json:"is_private"`
	HasLog          bool         `json:"has_log"`
	HasMixedFormats bool         `json:"has_mixed_formats"`
	IsPreferred     bool         `json:"is_preferred"`
	Files           []FolderFile `json:"files"`
}

// UserGroup aggregates all matching folders and files for a single responding peer.
type UserGroup struct {
	Username      string        `json:"username"`
	Country       string        `json:"country"`
	UploadSpeed   uint32        `json:"upload_speed"`
	QueueLen      uint32        `json:"queue_len"`
	SlotAvailable bool          `json:"slot_available"`
	IsBuddy       bool          `json:"is_buddy"`
	FolderCount   int           `json:"folder_count"`
	FileCount     int           `json:"file_count"`
	TotalSize     uint64        `json:"total_size"`
	Ext           string        `json:"ext"`
	Bitrate       uint32        `json:"bitrate"`
	SampleRate    uint32        `json:"sample_rate"`
	BitDepth      uint8         `json:"bit_depth"`
	IsVBR         bool          `json:"is_vbr"`
	IsPreferred   bool          `json:"is_preferred"`
	Folders       []FolderGroup `json:"folders"`
}

// GroupedQueryResult holds paginated user->folder->file groups for a search session.
type GroupedQueryResult struct {
	SessionID    string      `json:"session_id"`
	Revision     uint64      `json:"revision"`
	Idle         bool        `json:"idle"`
	TotalHits    int         `json:"total_hits"`
	TotalUsers   int         `json:"total_users"`
	TotalFolders int         `json:"total_folders"`
	Offset       int         `json:"offset"`
	Limit        int         `json:"limit"`
	Users        []UserGroup `json:"users"`
}

type folderNode struct {
	folderID        uint32
	totalSize       uint64
	bestHit         uint32
	firstAudioExt   uint16
	isPrivate       bool
	hasLog          bool
	hasMixedFormats bool
	isPreferred     bool
	hitHead         int32
	fileCount       int32
	nextFolder      int32
}

type userNode struct {
	peerID      uint32
	isBuddy     bool
	isPreferred bool
	folderHead  int32
	bestFolder  int32
	folderCount int
	fileCount   int
	totalSize   uint64
	bestHit     uint32
	bestDur     uint32
}

func (s *Session) QueryGroupedResults(params QueryParams) GroupedQueryResult {
	cf := compileFilter(params)
	useRank := params.Sort == SortRank
	var ranker compiledRanker
	if useRank || params.RankCutoff > 0 {
		ranker = compileRankerWithCutoff(params.Rank, params.RankCutoff)
	}
	snap := s.snapshot()
	companions := scanFolderCompanions(&snap, params.RequireExts, true)
	peerBuddies := resolvePeerBuddies(snap.peers, params.IsBuddy)

	userIndex := make([]int32, len(snap.peers))
	for i := range userIndex {
		userIndex[i] = -1
	}
	folderIndex := make([]int32, len(snap.folders))
	for i := range folderIndex {
		folderIndex[i] = -1
	}

	nextHit := make([]int32, len(snap.hits))
	folderSlab := make([]folderNode, 0, min(len(snap.folders), 2048))
	users := make([]userNode, 0, min(len(snap.peers), 256))

	totalHits := 0

	for i := range snap.hits {
		h := snap.hits[i]
		if int(h.FolderID) >= len(snap.folders) {
			continue
		}
		peerID := snap.hitPeerID(h)
		if int(peerID) >= len(snap.peers) {
			continue
		}
		p := snap.peers[peerID]
		if !cf.matches(&snap, h, p) || !companions.matchesRequiredExt(h.FolderID) {
			continue
		}
		totalHits++

		ui := userIndex[peerID]
		if ui < 0 {
			ui = int32(len(users))
			userIndex[peerID] = ui
			users = append(users, userNode{
				peerID:     peerID,
				isBuddy:    len(peerBuddies) > int(peerID) && peerBuddies[peerID],
				folderHead: -1,
				bestFolder: -1,
			})
		}

		u := &users[ui]
		u.fileCount++
		u.totalSize += h.Size
		if h.Duration > u.bestDur {
			u.bestDur = h.Duration
		}

		fi := folderIndex[h.FolderID]
		if fi < 0 {
			fi = int32(len(folderSlab))
			folderIndex[h.FolderID] = fi
			folderSlab = append(folderSlab, folderNode{
				folderID:   h.FolderID,
				bestHit:    uint32(i),
				isPrivate:  h.isPrivate(),
				hasLog:     companions.folderHasLog(h.FolderID),
				hitHead:    -1,
				nextFolder: u.folderHead,
			})
			u.folderHead = fi
			u.folderCount++
		}
		fg := &folderSlab[fi]
		fg.totalSize += h.Size
		if h.isPrivate() {
			fg.isPrivate = true
		}
		if h.ExtID < 0xffff && isAudioFormatExt(snap.extString(h.ExtID)) {
			marker := h.ExtID + 1
			if fg.firstAudioExt == 0 {
				fg.firstAudioExt = marker
			} else if fg.firstAudioExt != marker {
				fg.hasMixedFormats = true
			}
		}
		if ranker.matchesCutoff(&snap, h, p, fg.hasLog, u.isBuddy) {
			fg.isPreferred = true
			u.isPreferred = true
		}
		if fg.fileCount == 0 || isBetterFolderHit(&snap, useRank, ranker, h, snap.hits[fg.bestHit]) {
			fg.bestHit = uint32(i)
		}
		fg.fileCount++
		nextHit[i] = fg.hitHead
		fg.hitHead = int32(i)
	}

	for ui := range users {
		u := &users[ui]
		p := snap.peers[u.peerID]
		bestFi := u.folderHead
		for cur := folderSlab[bestFi].nextFolder; cur >= 0; cur = folderSlab[cur].nextFolder {
			if compareFolderNodes(useRank, ranker, &snap, folderSlab[cur], folderSlab[bestFi], p) < 0 {
				bestFi = cur
			}
		}
		u.bestFolder = bestFi
		u.bestHit = folderSlab[bestFi].bestHit
	}

	totalUsers := len(users)
	totalFolders := len(folderSlab)
	offset := max(0, params.Offset)
	limit := params.Limit
	if offset >= totalUsers {
		return GroupedQueryResult{
			SessionID:    snap.id,
			Revision:     snap.revision,
			Idle:         snap.idle,
			TotalHits:    totalHits,
			TotalUsers:   totalUsers,
			TotalFolders: totalFolders,
			Offset:       offset,
			Limit:        limit,
			Users:        []UserGroup{},
		}
	}

	end := totalUsers
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}

	var pageIDs []uint32
	if params.Sort == SortDefault {
		pageIDs = make([]uint32, end-offset)
		if params.Dir == OrderDesc {
			for i := offset; i < end; i++ {
				pageIDs[i-offset] = uint32(totalUsers - 1 - i)
			}
		} else {
			for i := offset; i < end; i++ {
				pageIDs[i-offset] = uint32(i)
			}
		}
	} else {
		desc := params.Dir == OrderDesc
		cmpUsers := func(ia, ib uint32) int {
			if useRank {
				return compareRankedUsers(ranker, &snap, &users[ia], &users[ib], folderSlab)
			}
			return compareUserNodes(params.Sort, desc, &snap, &users[ia], &users[ib], folderSlab)
		}
		userOrder := make([]uint32, totalUsers)
		for i := range totalUsers {
			userOrder[i] = uint32(i)
		}
		pageIDs = selectTopPage(userOrder, offset, end, 512, cmpUsers)
	}

	out := make([]UserGroup, len(pageIDs))
	for i, ui := range pageIDs {
		out[i] = buildUserGroupFromSlabs(useRank, ranker, &snap, &users[ui], folderSlab, nextHit)
	}

	return GroupedQueryResult{
		SessionID:    snap.id,
		Revision:     snap.revision,
		Idle:         snap.idle,
		TotalHits:    totalHits,
		TotalUsers:   totalUsers,
		TotalFolders: totalFolders,
		Offset:       offset,
		Limit:        limit,
		Users:        out,
	}
}

func isBetterFolderHit(snap *sessionSnapshot, useRank bool, ranker compiledRanker, cand, cur Hit) bool {
	if useRank {
		return ranker.compareWithinFolder(snap, cand, cur) < 0
	}
	candAudio := isLikelyAudioHit(snap, cand)
	curAudio := isLikelyAudioHit(snap, cur)
	if candAudio != curAudio {
		return candAudio
	}
	return compareHitQuality(cand, cur) > 0
}

func compareFolderNodes(
	useRank bool,
	ranker compiledRanker,
	snap *sessionSnapshot,
	fa, fb folderNode,
	p Peer,
) int {
	if useRank {
		if c := ranker.compareCandidates(
			snap,
			snap.hits[fa.bestHit], p, fa.hasLog, false,
			snap.hits[fb.bestHit], p, fb.hasLog, false,
		); c != 0 {
			return c
		}
		if c := compareBoolBest(!fa.hasMixedFormats, !fb.hasMixedFormats); c != 0 {
			return c
		}
		if c := compareBoolBest(fa.fileCount > 1, fb.fileCount > 1); c != 0 {
			return c
		}
		return compareFoldBytes(snap.dirBytes(fa.folderID), snap.dirBytes(fb.folderID))
	}
	if c := compareHitQuality(snap.hits[fb.bestHit], snap.hits[fa.bestHit]); c != 0 {
		return c
	}
	return compareFoldBytes(snap.dirBytes(fa.folderID), snap.dirBytes(fb.folderID))
}

func compareRankedUsers(
	ranker compiledRanker,
	snap *sessionSnapshot,
	a, b *userNode,
	slab []folderNode,
) int {
	pa := snap.peers[a.peerID]
	pb := snap.peers[b.peerID]
	fa := slab[a.bestFolder]
	fb := slab[b.bestFolder]
	if c := ranker.compareCandidates(
		snap,
		snap.hits[fa.bestHit], pa, fa.hasLog, a.isBuddy,
		snap.hits[fb.bestHit], pb, fb.hasLog, b.isBuddy,
	); c != 0 {
		return c
	}
	if c := compareBoolBest(!fa.hasMixedFormats, !fb.hasMixedFormats); c != 0 {
		return c
	}
	if c := compareBoolBest(fa.fileCount > 1, fb.fileCount > 1); c != 0 {
		return c
	}
	return compareFoldString(pa.Username, pb.Username)
}

func compareUserNodes(
	field SortField,
	desc bool,
	snap *sessionSnapshot,
	a, b *userNode,
	slab []folderNode,
) int {
	pa := snap.peers[a.peerID]
	pb := snap.peers[b.peerID]
	ha := snap.hits[a.bestHit]
	hb := snap.hits[b.bestHit]

	var c int
	switch field {
	case SortDefault, SortRank:
	case SortUser:
		c = compareFoldString(pa.Username, pb.Username)
	case SortCountry:
		c = compareFoldString(pa.Country, pb.Country)
	case SortSpeed:
		c = cmp.Compare(pa.UploadSpeed, pb.UploadSpeed)
	case SortQueue:
		c = cmp.Compare(pa.QueueLen, pb.QueueLen)
	case SortSize:
		c = cmp.Compare(a.totalSize, b.totalSize)
	case SortDuration:
		c = cmp.Compare(a.bestDur, b.bestDur)
	case SortBitrate:
		c = cmp.Compare(effectiveBitrate(ha), effectiveBitrate(hb))
	case SortExt:
		c = strings.Compare(snap.extString(ha.ExtID), snap.extString(hb.ExtID))
	case SortDir:
		da := ha.FolderID
		db := hb.FolderID
		if a.folderHead >= 0 {
			da = slab[a.folderHead].folderID
		}
		if b.folderHead >= 0 {
			db = slab[b.folderHead].folderID
		}
		c = compareFoldBytes(snap.dirBytes(da), snap.dirBytes(db))
	case SortFilename:
		c = compareFoldBytes(snap.nameBytes(ha), snap.nameBytes(hb))
	case SortQuality:
		c = compareHitQuality(ha, hb)
	}
	if desc {
		c = -c
	}
	if c != 0 {
		return c
	}
	if pa.SlotAvailable != pb.SlotAvailable {
		if pa.SlotAvailable {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(pb.UploadSpeed, pa.UploadSpeed); c != 0 {
		return c
	}
	return compareFoldString(pa.Username, pb.Username)
}

func buildUserGroupFromSlabs(
	useRank bool,
	ranker compiledRanker,
	snap *sessionSnapshot,
	u *userNode,
	slab []folderNode,
	nextHit []int32,
) UserGroup {
	p := snap.peers[u.peerID]
	best := snap.hits[u.bestHit]

	folderIndices := make([]int32, 0, u.folderCount)
	for cur := u.folderHead; cur >= 0; cur = slab[cur].nextFolder {
		folderIndices = append(folderIndices, cur)
	}

	slices.SortFunc(folderIndices, func(ia, ib int32) int {
		return compareFolderNodes(useRank, ranker, snap, slab[ia], slab[ib], p)
	})

	folders := make([]FolderGroup, len(folderIndices))
	for i, fi := range folderIndices {
		fg := slab[fi]
		fBest := snap.hits[fg.bestHit]

		hitIDs := make([]uint32, 0, fg.fileCount)
		for hi := fg.hitHead; hi >= 0; hi = nextHit[hi] {
			hitIDs = append(hitIDs, uint32(hi))
		}
		slices.SortFunc(hitIDs, func(ia, ib uint32) int {
			return compareFoldBytes(snap.nameBytes(snap.hits[ia]), snap.nameBytes(snap.hits[ib]))
		})

		files := make([]FolderFile, len(hitIDs))
		for j, hid := range hitIDs {
			h := snap.hits[hid]
			files[j] = FolderFile{
				Filename:    snap.nameString(h),
				Ext:         snap.extString(h.ExtID),
				Size:        h.Size,
				Duration:    h.Duration,
				Bitrate:     h.Bitrate,
				SampleRate:  h.SampleRate,
				BitDepth:    h.BitDepth,
				IsVBR:       h.isVBR(),
				IsPrivate:   h.isPrivate(),
				IsPreferred: ranker.matchesCutoff(snap, h, p, fg.hasLog, u.isBuddy),
			}
		}

		folders[i] = FolderGroup{
			Dir:             snap.dirString(fg.folderID),
			FileCount:       len(files),
			TotalSize:       fg.totalSize,
			Ext:             snap.extString(fBest.ExtID),
			Bitrate:         fBest.Bitrate,
			SampleRate:      fBest.SampleRate,
			BitDepth:        fBest.BitDepth,
			IsVBR:           fBest.isVBR(),
			IsPrivate:       fg.isPrivate,
			HasLog:          fg.hasLog,
			HasMixedFormats: fg.hasMixedFormats,
			IsPreferred:     fg.isPreferred,
			Files:           files,
		}
	}

	return UserGroup{
		Username:      p.Username,
		Country:       p.Country,
		UploadSpeed:   p.UploadSpeed,
		QueueLen:      p.QueueLen,
		SlotAvailable: p.SlotAvailable,
		IsBuddy:       u.isBuddy,
		FolderCount:   len(folders),
		FileCount:     u.fileCount,
		TotalSize:     u.totalSize,
		Ext:           snap.extString(best.ExtID),
		Bitrate:       best.Bitrate,
		SampleRate:    best.SampleRate,
		BitDepth:      best.BitDepth,
		IsVBR:         best.isVBR(),
		IsPreferred:   u.isPreferred,
		Folders:       folders,
	}
}
