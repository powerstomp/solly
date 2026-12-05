package search

import (
	"cmp"
	"slices"
	"strings"
)

// FolderGroup represents one directory from a responding peer in grouped search results.
type FolderGroup struct {
	Dir        string       `json:"dir"`
	FileCount  int          `json:"file_count"`
	TotalSize  uint64       `json:"total_size"`
	Ext        string       `json:"ext"`
	Bitrate    uint32       `json:"bitrate"`
	SampleRate uint32       `json:"sample_rate"`
	BitDepth   uint8        `json:"bit_depth"`
	IsVBR      bool         `json:"is_vbr"`
	IsPrivate  bool         `json:"is_private"`
	Files      []ResultItem `json:"files"`
}

// UserGroup aggregates all matching folders and files for a single responding peer.
type UserGroup struct {
	Username      string        `json:"username"`
	Country       string        `json:"country"`
	UploadSpeed   uint32        `json:"upload_speed"`
	QueueLen      uint32        `json:"queue_len"`
	SlotAvailable bool          `json:"slot_available"`
	FolderCount   int           `json:"folder_count"`
	FileCount     int           `json:"file_count"`
	TotalSize     uint64        `json:"total_size"`
	Ext           string        `json:"ext"`
	Bitrate       uint32        `json:"bitrate"`
	SampleRate    uint32        `json:"sample_rate"`
	BitDepth      uint8         `json:"bit_depth"`
	IsVBR         bool          `json:"is_vbr"`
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

type peerDirKey struct {
	peerID uint32
	dir    string
}

type folderNode struct {
	dir        string
	totalSize  uint64
	bestHit    uint32
	isPrivate  bool
	hitHead    int32
	fileCount  int32
	nextFolder int32
}

type userNode struct {
	peerID      uint32
	folderHead  int32
	lastFolder  int32
	folderCount int
	fileCount   int
	totalSize   uint64
	bestHit     uint32
	bestDur     uint32
	useMap      bool
}

const linearFolderScanCap = 12

// QueryGroupedResults filters matching hits and aggregates them by user and folder
// using flat index slabs so 100k+ hit sessions across tens of thousands of folders
// group with minimal allocations.
func (s *Session) QueryGroupedResults(params QueryParams) GroupedQueryResult {
	cf := compileFilter(params)
	snap := s.snapshot()

	userIndex := make([]int32, len(snap.peers))
	for i := range userIndex {
		userIndex[i] = -1
	}

	nextHit := make([]int32, len(snap.hits))
	folderSlab := make([]folderNode, 0, min(len(snap.hits), 2048))
	users := make([]userNode, 0, min(len(snap.peers), 256))
	var bigFolders map[peerDirKey]int32

	totalHits := 0

	for i := range snap.hits {
		h := snap.hits[i]
		if int(h.PeerID) >= len(snap.peers) {
			continue
		}
		p := snap.peers[h.PeerID]
		if !cf.matches(h, p) {
			continue
		}
		totalHits++

		ui := userIndex[h.PeerID]
		if ui < 0 {
			ui = int32(len(users))
			userIndex[h.PeerID] = ui
			users = append(users, userNode{
				peerID:     h.PeerID,
				folderHead: -1,
				lastFolder: -1,
			})
		}

		u := &users[ui]
		u.fileCount++
		u.totalSize += h.Size
		if u.fileCount == 1 {
			u.bestHit = uint32(i)
			u.bestDur = h.Duration
		} else {
			if compareHitQuality(h, snap.hits[u.bestHit]) > 0 {
				u.bestHit = uint32(i)
			}
			if h.Duration > u.bestDur {
				u.bestDur = h.Duration
			}
		}

		fi := findOrAddFolder(u, h, uint32(i), &folderSlab, &bigFolders)
		u.lastFolder = fi
		fg := &folderSlab[fi]
		fg.totalSize += h.Size
		if h.IsPrivate {
			fg.isPrivate = true
		}
		if fg.fileCount == 0 || compareHitQuality(h, snap.hits[fg.bestHit]) > 0 {
			fg.bestHit = uint32(i)
		}
		fg.fileCount++
		nextHit[i] = fg.hitHead
		fg.hitHead = int32(i)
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
			return compareUserNodes(params.Sort, desc, &snap, &users[ia], &users[ib], folderSlab)
		}
		if limit > 0 && end <= 512 && end < totalUsers/4 {
			top := make([]uint32, end)
			for i := range end {
				top[i] = uint32(i)
			}
			for i := end/2 - 1; i >= 0; i-- {
				siftDownMax(top, i, cmpUsers)
			}
			for i := end; i < totalUsers; i++ {
				idx := uint32(i)
				if cmpUsers(idx, top[0]) < 0 {
					top[0] = idx
					siftDownMax(top, 0, cmpUsers)
				}
			}
			slices.SortFunc(top, cmpUsers)
			pageIDs = top[offset:end]
		} else {
			userOrder := make([]uint32, totalUsers)
			for i := range totalUsers {
				userOrder[i] = uint32(i)
			}
			slices.SortFunc(userOrder, cmpUsers)
			pageIDs = userOrder[offset:end]
		}
	}

	out := make([]UserGroup, len(pageIDs))
	for i, ui := range pageIDs {
		out[i] = buildUserGroupFromSlabs(&snap, &users[ui], folderSlab, nextHit)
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

func findOrAddFolder(
	u *userNode,
	h Hit,
	hitIdx uint32,
	slab *[]folderNode,
	bigFolders *map[peerDirKey]int32,
) int32 {
	if u.lastFolder >= 0 && (*slab)[u.lastFolder].dir == h.Dir {
		return u.lastFolder
	}
	if u.useMap {
		key := peerDirKey{peerID: u.peerID, dir: h.Dir}
		if fi, ok := (*bigFolders)[key]; ok {
			return fi
		}
		fi := appendFolderNode(u, h, hitIdx, slab)
		(*bigFolders)[key] = fi
		return fi
	}

	for cur := u.folderHead; cur >= 0; cur = (*slab)[cur].nextFolder {
		if (*slab)[cur].dir == h.Dir {
			return cur
		}
	}

	if u.folderCount >= linearFolderScanCap {
		if *bigFolders == nil {
			*bigFolders = make(map[peerDirKey]int32, 256)
		}
		for cur := u.folderHead; cur >= 0; cur = (*slab)[cur].nextFolder {
			(*bigFolders)[peerDirKey{peerID: u.peerID, dir: (*slab)[cur].dir}] = cur
		}
		u.useMap = true
		fi := appendFolderNode(u, h, hitIdx, slab)
		(*bigFolders)[peerDirKey{peerID: u.peerID, dir: h.Dir}] = fi
		return fi
	}

	return appendFolderNode(u, h, hitIdx, slab)
}

func appendFolderNode(u *userNode, h Hit, hitIdx uint32, slab *[]folderNode) int32 {
	fi := int32(len(*slab))
	*slab = append(*slab, folderNode{
		dir:        h.Dir,
		bestHit:    hitIdx,
		isPrivate:  h.IsPrivate,
		hitHead:    -1,
		nextFolder: u.folderHead,
	})
	u.folderHead = fi
	u.folderCount++
	return fi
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
	case SortUser:
		c = compareFold(pa.Username, pb.Username)
	case SortCountry:
		c = compareFold(pa.Country, pb.Country)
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
		c = strings.Compare(ha.Ext, hb.Ext)
	case SortDir:
		da := ha.Dir
		db := hb.Dir
		if a.folderHead >= 0 {
			da = slab[a.folderHead].dir
		}
		if b.folderHead >= 0 {
			db = slab[b.folderHead].dir
		}
		c = compareFold(da, db)
	case SortFilename:
		c = compareFold(ha.Filename, hb.Filename)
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
	return compareFold(pa.Username, pb.Username)
}

func buildUserGroupFromSlabs(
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
		fa, fb := slab[ia], slab[ib]
		if c := compareHitQuality(snap.hits[fb.bestHit], snap.hits[fa.bestHit]); c != 0 {
			return c
		}
		return compareFold(fa.dir, fb.dir)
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
			return compareFold(snap.hits[ia].Filename, snap.hits[ib].Filename)
		})

		files := make([]ResultItem, len(hitIDs))
		for j, hid := range hitIDs {
			files[j] = makeResultItem(snap.hits[hid], p)
		}

		folders[i] = FolderGroup{
			Dir:        fg.dir,
			FileCount:  len(files),
			TotalSize:  fg.totalSize,
			Ext:        fBest.Ext,
			Bitrate:    fBest.Bitrate,
			SampleRate: fBest.SampleRate,
			BitDepth:   fBest.BitDepth,
			IsVBR:      fBest.IsVBR,
			IsPrivate:  fg.isPrivate,
			Files:      files,
		}
	}

	return UserGroup{
		Username:      p.Username,
		Country:       p.Country,
		UploadSpeed:   p.UploadSpeed,
		QueueLen:      p.QueueLen,
		SlotAvailable: p.SlotAvailable,
		FolderCount:   len(folders),
		FileCount:     u.fileCount,
		TotalSize:     u.totalSize,
		Ext:           best.Ext,
		Bitrate:       best.Bitrate,
		SampleRate:    best.SampleRate,
		BitDepth:      best.BitDepth,
		IsVBR:         best.IsVBR,
		Folders:       folders,
	}
}
