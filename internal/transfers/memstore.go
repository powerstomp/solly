package transfers

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// MemoryStore is an in-memory TransferStore implementation primarily used by tests
// and storeless configurations.
type MemoryStore struct {
	mu              sync.Mutex
	recs            map[string]PersistenceRecord
	checkpointCalls int
}

// NewMemoryStore constructs an empty in-memory TransferStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{recs: make(map[string]PersistenceRecord)}
}

func (s *MemoryStore) UpsertTransfer(_ context.Context, rec PersistenceRecord) error {
	s.mu.Lock()
	s.recs[rec.ID] = rec
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) UpdateTransferProgress(_ context.Context, id string, state State, bytesDone uint64, localPath, errMsg string, updatedAt time.Time) error {
	s.mu.Lock()
	if rec, ok := s.recs[id]; ok {
		rec.State = state
		rec.BytesDone = bytesDone
		if localPath != "" {
			rec.LocalPath = localPath
		}
		rec.Err = errMsg
		rec.UpdatedAt = updatedAt
		s.recs[id] = rec
	}
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) UpdateTransferCheckpoints(_ context.Context, cps []PersistenceRecord) error {
	s.mu.Lock()
	s.checkpointCalls++
	for _, cp := range cps {
		if rec, ok := s.recs[cp.ID]; ok {
			rec.State = cp.State
			rec.BytesDone = cp.BytesDone
			if cp.LocalPath != "" {
				rec.LocalPath = cp.LocalPath
			}
			rec.Err = cp.Err
			rec.UpdatedAt = cp.UpdatedAt
			s.recs[cp.ID] = rec
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) GetTransfer(_ context.Context, id string) (PersistenceRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.recs[id]
	return rec, ok, nil
}

func (s *MemoryStore) DeleteTransfer(_ context.Context, id string) error {
	s.mu.Lock()
	delete(s.recs, id)
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) DeleteTransferByDir(_ context.Context, dir Direction, id string) (bool, error) {
	s.mu.Lock()
	rec, ok := s.recs[id]
	if ok && rec.Dir == dir {
		delete(s.recs, id)
		s.mu.Unlock()
		return true, nil
	}
	s.mu.Unlock()
	return false, nil
}

func (s *MemoryStore) DeleteTransfersFiltered(_ context.Context, dir Direction, states []State, userQuery string) error {
	needle := strings.ToLower(strings.TrimSpace(userQuery))
	s.mu.Lock()
	for id, r := range s.recs {
		if r.Dir != dir {
			continue
		}
		if len(states) > 0 && !slices.Contains(states, r.State) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(r.Username), needle) {
			continue
		}
		delete(s.recs, id)
	}
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) ListActiveTransfers(_ context.Context) ([]PersistenceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PersistenceRecord, 0, len(s.recs))
	for _, r := range s.recs {
		if r.State != StateCompleted {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *MemoryStore) QueryTransfersPage(_ context.Context, dir Direction, q HistoryQuery) ([]PersistenceRecord, int, int, TransferStateCounts, error) {
	s.mu.Lock()
	all := make([]PersistenceRecord, 0, len(s.recs))
	for _, r := range s.recs {
		if r.Dir == dir {
			all = append(all, r)
		}
	}
	s.mu.Unlock()

	items, total, totalUsers, counts := queryPersistenceRecords(all, q)
	return items, total, totalUsers, counts, nil
}

func queryPersistenceRecords(all []PersistenceRecord, q HistoryQuery) ([]PersistenceRecord, int, int, TransferStateCounts) {
	limit := q.Limit
	if limit <= 0 {
		if q.Grouped {
			limit = 30
		} else {
			limit = 100
		}
	}
	offset := max(0, q.Offset)
	userNeedle := strings.ToLower(strings.TrimSpace(q.UserQuery))

	var counts TransferStateCounts
	var filtered []PersistenceRecord
	for _, r := range all {
		if userNeedle != "" && !strings.Contains(strings.ToLower(r.Username), userNeedle) {
			continue
		}
		counts.All++
		switch r.State {
		case StateQueued:
			counts.Queued++
		case StateTransferring:
			counts.Transferring++
		case StatePaused:
			counts.Paused++
		case StateCompleted:
			counts.Completed++
		case StateErrored:
			counts.Errored++
		}
		if q.State != nil && r.State != *q.State {
			continue
		}
		filtered = append(filtered, r)
	}

	sortKey, asc := normalizeHistorySort(q.Sort, q.Dir)
	slices.SortFunc(filtered, func(a, b PersistenceRecord) int {
		return comparePersistenceRecords(a, b, sortKey, asc)
	})

	total := len(filtered)
	if !q.Grouped {
		if offset >= total {
			return []PersistenceRecord{}, total, 0, counts
		}
		end := min(offset+limit, total)
		return slices.Clone(filtered[offset:end]), total, 0, counts
	}

	type userBucket struct {
		username   string
		maxPrio    int
		minCreated time.Time
		maxCreated time.Time
		minUpdated time.Time
		maxUpdated time.Time
		items      []PersistenceRecord
	}
	byUser := make(map[string]*userBucket)
	var buckets []*userBucket
	for _, r := range filtered {
		ub, ok := byUser[r.Username]
		if !ok {
			ub = &userBucket{
				username:   r.Username,
				minCreated: r.CreatedAt,
				maxCreated: r.CreatedAt,
				minUpdated: r.UpdatedAt,
				maxUpdated: r.UpdatedAt,
			}
			byUser[r.Username] = ub
			buckets = append(buckets, ub)
		}
		if p := transferStatePriority(r.State); p > ub.maxPrio {
			ub.maxPrio = p
		}
		if r.CreatedAt.Before(ub.minCreated) {
			ub.minCreated = r.CreatedAt
		}
		if r.CreatedAt.After(ub.maxCreated) {
			ub.maxCreated = r.CreatedAt
		}
		if r.UpdatedAt.Before(ub.minUpdated) {
			ub.minUpdated = r.UpdatedAt
		}
		if r.UpdatedAt.After(ub.maxUpdated) {
			ub.maxUpdated = r.UpdatedAt
		}
		ub.items = append(ub.items, r)
	}

	slices.SortFunc(buckets, func(a, b *userBucket) int {
		var res int
		switch sortKey {
		case "created":
			if asc {
				res = a.minCreated.Compare(b.minCreated)
			} else {
				res = b.maxCreated.Compare(a.maxCreated)
			}
		case "recent":
			if asc {
				res = a.minUpdated.Compare(b.minUpdated)
			} else {
				res = b.maxUpdated.Compare(a.maxUpdated)
			}
		case "user":
			la, lb := strings.ToLower(a.username), strings.ToLower(b.username)
			if asc {
				res = strings.Compare(la, lb)
			} else {
				res = strings.Compare(lb, la)
			}
		default:
			switch {
			case a.maxPrio != b.maxPrio && asc:
				res = cmp.Compare(a.maxPrio, b.maxPrio)
			case a.maxPrio != b.maxPrio:
				res = cmp.Compare(b.maxPrio, a.maxPrio)
			case asc:
				res = a.maxCreated.Compare(b.maxCreated)
			default:
				res = b.maxCreated.Compare(a.maxCreated)
			}
		}
		if res != 0 {
			return res
		}
		return strings.Compare(a.username, b.username)
	})

	totalUsers := len(buckets)
	if offset >= totalUsers {
		return []PersistenceRecord{}, total, totalUsers, counts
	}
	end := min(offset+limit, totalUsers)
	items := make([]PersistenceRecord, 0)
	for _, ub := range buckets[offset:end] {
		items = append(items, ub.items...)
	}
	return items, total, totalUsers, counts
}

func normalizeHistorySort(sortBy, dir string) (key string, asc bool) {
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "created", "recent", "user":
		key = strings.ToLower(strings.TrimSpace(sortBy))
	default:
		key = "status"
	}
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "asc":
		return key, true
	case "desc":
		return key, false
	default:
		return key, key == "user"
	}
}

func comparePersistenceRecords(a, b PersistenceRecord, sortKey string, asc bool) int {
	var res int
	switch sortKey {
	case "created":
		if asc {
			res = a.CreatedAt.Compare(b.CreatedAt)
		} else {
			res = b.CreatedAt.Compare(a.CreatedAt)
		}
	case "recent":
		if asc {
			res = a.UpdatedAt.Compare(b.UpdatedAt)
		} else {
			res = b.UpdatedAt.Compare(a.UpdatedAt)
		}
	case "user":
		la, lb := strings.ToLower(a.Username), strings.ToLower(b.Username)
		if asc {
			res = strings.Compare(la, lb)
		} else {
			res = strings.Compare(lb, la)
		}
		if res == 0 {
			res = b.CreatedAt.Compare(a.CreatedAt)
		}
	default:
		if pa, pb := transferStatePriority(a.State), transferStatePriority(b.State); pa != pb {
			if asc {
				res = cmp.Compare(pa, pb)
			} else {
				res = cmp.Compare(pb, pa)
			}
		} else if asc {
			res = a.CreatedAt.Compare(b.CreatedAt)
		} else {
			res = b.CreatedAt.Compare(a.CreatedAt)
		}
	}
	if res != 0 {
		return res
	}
	return strings.Compare(a.ID, b.ID)
}

func transferStatePriority(st State) int {
	switch st {
	case StateTransferring:
		return 3
	case StateQueued:
		return 2
	case StatePaused, StateErrored:
		return 1
	case StateCompleted:
		return 0
	default:
		return 0
	}
}
