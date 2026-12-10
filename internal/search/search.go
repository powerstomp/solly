// Package search manages outbound search sessions and inbound search query evaluation.
package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/powerstomp/solly/internal/events"
)

// Mode identifies the Soulseek search scope.
type Mode uint8

const (
	ModeGlobal Mode = iota
	ModeRoom
	ModeBuddy
	ModeUser
	ModeWishlist
)

const (
	defaultTickPeriod  = 500 * time.Millisecond
	defaultIdleTimeout = 15 * time.Second
)

var (
	// ErrSessionExists indicates a search session with the given ID or token already exists.
	ErrSessionExists = errors.New("search session already exists")
	// ErrEmptyQuery indicates an empty search query.
	ErrEmptyQuery = errors.New("search query is empty")
)

// EventPublisher emits daemon events (satisfied by *events.Broker).
type EventPublisher interface {
	Publish(typ events.Type, payload any)
}

// UpdatedEvent is emitted on events.TypeSearchUpdated when a session has new hits or goes idle.
type UpdatedEvent struct {
	SessionID string `json:"session_id"`
	Token     uint32 `json:"token"`
	Revision  uint64 `json:"revision"`
	HitCount  int    `json:"hit_count"`
	PeerCount int    `json:"peer_count"`
	Idle      bool   `json:"idle"`
}

// Peer summarizes a peer responding to an outbound search.
type Peer struct {
	Username      string
	Country       string
	UploadSpeed   uint32
	QueueLen      uint32
	SlotAvailable bool
}

const (
	hitFlagVBR     uint8 = 1 << 0
	hitFlagPrivate uint8 = 1 << 1
)

type folderEntry struct {
	PeerID   uint32
	DirOff   uint32
	DirLen   uint32
	NextHash int32
}

// Hit represents a single compact, pointer-free file returned by a peer for an outbound search.
type Hit struct {
	Size       uint64
	FolderID   uint32
	NameOff    uint32
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	NameLen    uint16
	ExtID      uint16
	BitDepth   uint8
	Flags      uint8
}

func (h Hit) isVBR() bool {
	return h.Flags&hitFlagVBR != 0
}

func (h Hit) isPrivate() bool {
	return h.Flags&hitFlagPrivate != 0
}

// ResponseFile describes one file received in a peer's FileSearchResponse.
type ResponseFile struct {
	VirtPath   string
	Size       uint64
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	BitDepth   uint8
	IsVBR      bool
	IsPrivate  bool
}

// PeerResponse represents a decoded FileSearchResponse from a single peer.
type PeerResponse struct {
	Username      string
	Country       string
	UploadSpeed   uint32
	QueueLen      uint32
	SlotAvailable bool
	Files         []ResponseFile
}

// SessionSummary provides a lock-free snapshot of a Session's metadata.
type SessionSummary struct {
	ID        string    `json:"id"`
	Token     uint32    `json:"token"`
	Query     string    `json:"query"`
	Mode      Mode      `json:"mode"`
	Idle      bool      `json:"idle"`
	Revision  uint64    `json:"revision"`
	HitCount  int       `json:"hit_count"`
	PeerCount int       `json:"peer_count"`
	CreatedAt time.Time `json:"created_at"`
	LastHitAt time.Time `json:"last_hit_at"`
}

// Session holds in-memory normalized peers and hits for an active search.
type Session struct {
	mu         sync.RWMutex
	ID         string
	Token      uint32
	Query      string
	Mode       Mode
	Idle       bool
	Revision   uint64
	Dirty      bool
	CreatedAt  time.Time
	LastHitAt  time.Time
	Peers      []Peer
	PeerByUser map[string]uint32
	Folders    []folderEntry
	folderHash map[uint64]int32
	dirArena   []byte
	nameArena  []byte
	exts       []string
	extByName  map[string]uint16
	Hits       []Hit
	hitHash    map[uint64]int32
	hitNext    []int32

	prefMu     sync.Mutex
	prefRev    uint64
	prefSpec   string
	prefCutoff int
	prefCount  int
}

// HitCount returns the number of hits collected in the session.
func (s *Session) HitCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.Hits)
}

// PreferredMatchCount returns how many hits currently satisfy the top cutoff rules of spec,
// caching the result per (revision, spec, cutoff).
func (s *Session) PreferredMatchCount(spec string, cutoff int, isBuddy func(string) bool) int {
	if cutoff <= 0 {
		return 0
	}
	snap := s.snapshot()
	if len(snap.hits) == 0 {
		return 0
	}
	normSpec := strings.TrimSpace(spec)
	if normSpec == "" {
		normSpec = DefaultRankSpec
	}

	s.prefMu.Lock()
	if s.prefRev == snap.revision && s.prefSpec == normSpec && s.prefCutoff == cutoff {
		count := s.prefCount
		s.prefMu.Unlock()
		return count
	}
	s.prefMu.Unlock()

	ranker := compileRankerWithCutoff(normSpec, cutoff)
	if ranker.cutoff <= 0 {
		return 0
	}
	companions := scanFolderCompanions(&snap, nil, ranker.needsLog)
	peerBuddies := resolvePeerBuddies(snap.peers, isBuddy)
	count := 0
	for i := range snap.hits {
		h := snap.hits[i]
		if int(h.FolderID) >= len(snap.folders) {
			continue
		}
		pid := snap.hitPeerID(h)
		if int(pid) >= len(snap.peers) {
			continue
		}
		isB := len(peerBuddies) > int(pid) && peerBuddies[pid]
		if ranker.matchesCutoff(&snap, h, snap.peers[pid], companions.folderHasLog(h.FolderID), isB) {
			count++
		}
	}

	s.prefMu.Lock()
	s.prefRev = snap.revision
	s.prefSpec = normSpec
	s.prefCutoff = cutoff
	s.prefCount = count
	s.prefMu.Unlock()
	return count
}

// cloneWith returns a deep copy of s assigned to newID and newMode.
func (s *Session) cloneWith(newID string, newMode Mode) *Session {
	s.mu.RLock()
	defer s.mu.RUnlock()

	peerByUser := maps.Clone(s.PeerByUser)
	if peerByUser == nil {
		peerByUser = make(map[string]uint32)
	}
	return &Session{
		ID:         newID,
		Token:      s.Token,
		Query:      s.Query,
		Mode:       newMode,
		Idle:       s.Idle,
		Revision:   s.Revision,
		Dirty:      s.Dirty,
		CreatedAt:  s.CreatedAt,
		LastHitAt:  s.LastHitAt,
		Peers:      slices.Clone(s.Peers),
		PeerByUser: peerByUser,
		Folders:    slices.Clone(s.Folders),
		folderHash: maps.Clone(s.folderHash),
		dirArena:   slices.Clone(s.dirArena),
		nameArena:  slices.Clone(s.nameArena),
		exts:       slices.Clone(s.exts),
		extByName:  maps.Clone(s.extByName),
		Hits:       slices.Clone(s.Hits),
		hitHash:    maps.Clone(s.hitHash),
		hitNext:    slices.Clone(s.hitNext),
	}
}

// Summary returns a point-in-time snapshot of the session's metadata.
func (s *Session) Summary() SessionSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return SessionSummary{
		ID:        s.ID,
		Token:     s.Token,
		Query:     s.Query,
		Mode:      s.Mode,
		Idle:      s.Idle,
		Revision:  s.Revision,
		HitCount:  len(s.Hits),
		PeerCount: len(s.Peers),
		CreatedAt: s.CreatedAt,
		LastHitAt: s.LastHitAt,
	}
}

// AddResponse normalizes and merges a peer's search hits into the session,
// deduplicating repeated files per (folder, filename) and returning the count of newly added hits.
func (s *Session) AddResponse(resp PeerResponse) int {
	return s.addResponseAt(resp, time.Now().UTC())
}

// Restore populates a restored session (e.g. persisted wishlist results) without marking it dirty or active.
func (s *Session) Restore(resps []PeerResponse, lastHitAt time.Time) {
	ts := lastHitAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	for _, r := range resps {
		s.addResponseAt(r, ts)
	}
	s.mu.Lock()
	s.Idle = true
	s.Dirty = false
	if !lastHitAt.IsZero() {
		s.LastHitAt = lastHitAt
	}
	s.mu.Unlock()
}

// ExportResponses snapshots up to maxHits newest hits grouped by peer along with the session revision and last-hit timestamp.
func (s *Session) ExportResponses(maxHits int) (resps []PeerResponse, rev uint64, lastHitAt time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rev = s.Revision
	lastHitAt = s.LastHitAt
	if len(s.Hits) == 0 {
		return nil, rev, lastHitAt
	}

	start := 0
	if maxHits > 0 && len(s.Hits) > maxHits {
		start = len(s.Hits) - maxHits
	}

	byPeer := make(map[uint32]int)
	for i := start; i < len(s.Hits); i++ {
		h := s.Hits[i]
		fe := s.Folders[h.FolderID]
		peerID := fe.PeerID
		idx, ok := byPeer[peerID]
		if !ok {
			p := s.Peers[peerID]
			idx = len(resps)
			byPeer[peerID] = idx
			resps = append(resps, PeerResponse{
				Username:      p.Username,
				Country:       p.Country,
				UploadSpeed:   p.UploadSpeed,
				QueueLen:      p.QueueLen,
				SlotAvailable: p.SlotAvailable,
			})
		}
		dir := string(s.dirArena[fe.DirOff : fe.DirOff+fe.DirLen])
		name := string(s.nameArena[h.NameOff : h.NameOff+uint32(h.NameLen)])
		virtPath := name
		if dir != "" {
			virtPath = dir + `\` + name
		}
		resps[idx].Files = append(resps[idx].Files, ResponseFile{
			VirtPath:   virtPath,
			Size:       h.Size,
			Duration:   h.Duration,
			Bitrate:    h.Bitrate,
			SampleRate: h.SampleRate,
			BitDepth:   h.BitDepth,
			IsVBR:      h.isVBR(),
			IsPrivate:  h.isPrivate(),
		})
	}
	return resps, rev, lastHitAt
}

func (s *Session) addResponseAt(resp PeerResponse, now time.Time) int {
	if resp.Username == "" {
		return 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.PeerByUser == nil {
		s.PeerByUser = make(map[string]uint32)
	}

	var peerChanged bool
	peerID, exists := s.PeerByUser[resp.Username]
	if !exists {
		peerID = uint32(len(s.Peers))
		s.PeerByUser[resp.Username] = peerID
		s.Peers = append(s.Peers, Peer{
			Username:      resp.Username,
			Country:       resp.Country,
			UploadSpeed:   resp.UploadSpeed,
			QueueLen:      resp.QueueLen,
			SlotAvailable: resp.SlotAvailable,
		})
	} else {
		p := &s.Peers[peerID]
		nextCountry := p.Country
		if resp.Country != "" {
			nextCountry = resp.Country
		}
		if nextCountry != p.Country ||
			p.UploadSpeed != resp.UploadSpeed ||
			p.QueueLen != resp.QueueLen ||
			p.SlotAvailable != resp.SlotAvailable {
			peerChanged = true
		}
		p.Country = nextCountry
		p.UploadSpeed = resp.UploadSpeed
		p.QueueLen = resp.QueueLen
		p.SlotAvailable = resp.SlotAvailable
	}

	added := 0
	updated := false
	if s.hitHash == nil && len(resp.Files) > 0 {
		s.hitHash = make(map[uint64]int32, len(resp.Files))
		if cap(s.hitNext) == 0 {
			s.hitNext = make([]int32, 0, len(resp.Files))
		}
	}
	var (
		hasLastFolder bool
		lastDir       string
		lastFolderID  uint32
	)
	for _, f := range resp.Files {
		dir, name, ext := splitVirtPath(f.VirtPath)
		var folderID uint32
		if hasLastFolder && dir == lastDir {
			folderID = lastFolderID
		} else {
			folderID = s.internFolderLocked(peerID, dir)
			hasLastFolder = true
			lastDir = dir
			lastFolderID = folderID
		}

		var flags uint8
		if f.IsVBR {
			flags |= hitFlagVBR
		}
		if f.IsPrivate {
			flags |= hitFlagPrivate
		}

		isNew, changed := s.upsertHitLocked(folderID, name, ext, f, flags)
		if isNew {
			added++
		} else if changed {
			updated = true
		}
	}

	if added > 0 {
		s.LastHitAt = now
		s.Idle = false
	}
	if added > 0 || updated || peerChanged {
		s.Dirty = true
		s.Revision++
	}
	return added
}

func (s *Session) checkAndClearDirty(now time.Time, idleTimeout time.Duration) (UpdatedEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ref := s.LastHitAt
	if ref.IsZero() {
		ref = s.CreatedAt
	}
	if !s.Idle && idleTimeout > 0 && !ref.IsZero() && now.Sub(ref) >= idleTimeout {
		s.Idle = true
		s.Dirty = true
		s.Revision++
	}

	if !s.Dirty {
		return UpdatedEvent{}, false
	}
	s.Dirty = false
	return UpdatedEvent{
		SessionID: s.ID,
		Token:     s.Token,
		Revision:  s.Revision,
		HitCount:  len(s.Hits),
		PeerCount: len(s.Peers),
		Idle:      s.Idle,
	}, true
}

func (s *Session) internFolderLocked(peerID uint32, dir string) uint32 {
	if s.folderHash == nil {
		s.folderHash = make(map[uint64]int32)
	}
	h := hashUint32String(peerID, dir)
	head, ok := s.folderHash[h]
	if ok {
		for cur := head; cur >= 0; cur = s.Folders[cur].NextHash {
			rec := s.Folders[cur]
			if rec.PeerID == peerID && bytesEqualString(s.dirArena[rec.DirOff:rec.DirOff+rec.DirLen], dir) {
				return uint32(cur)
			}
		}
	} else {
		head = -1
	}

	dirOff := uint32(len(s.dirArena))
	s.dirArena = append(s.dirArena, dir...)
	fi := int32(len(s.Folders))
	s.Folders = append(s.Folders, folderEntry{
		PeerID:   peerID,
		DirOff:   dirOff,
		DirLen:   uint32(len(dir)),
		NextHash: head,
	})
	s.folderHash[h] = fi
	return uint32(fi)
}

func (s *Session) internExtLocked(ext string) uint16 {
	if len(s.exts) == 0 {
		s.exts = []string{""}
	}
	if ext == "" {
		return 0
	}
	if s.extByName == nil {
		s.extByName = make(map[string]uint16)
	}
	if id, ok := s.extByName[ext]; ok {
		return id
	}
	if len(s.exts) >= math.MaxUint16 {
		return 0
	}
	id := uint16(len(s.exts))
	s.exts = append(s.exts, ext)
	s.extByName[ext] = id
	return id
}

func (s *Session) upsertHitLocked(folderID uint32, name, ext string, f ResponseFile, flags uint8) (isNew, updated bool) {
	if s.hitHash == nil {
		s.hitHash = make(map[uint64]int32)
	}
	nameLen := min(len(name), math.MaxUint16)
	keyName := name[:nameLen]
	h := hashUint32String(folderID, keyName)
	head, ok := s.hitHash[h]
	if ok {
		for cur := head; cur >= 0; cur = s.hitNext[cur] {
			rec := &s.Hits[cur]
			if rec.FolderID == folderID && bytesEqualString(s.nameArena[rec.NameOff:rec.NameOff+uint32(rec.NameLen)], keyName) {
				if rec.Size != f.Size ||
					rec.Duration != f.Duration ||
					rec.Bitrate != f.Bitrate ||
					rec.SampleRate != f.SampleRate ||
					rec.BitDepth != f.BitDepth ||
					rec.Flags != flags {
					rec.Size = f.Size
					rec.Duration = f.Duration
					rec.Bitrate = f.Bitrate
					rec.SampleRate = f.SampleRate
					rec.BitDepth = f.BitDepth
					rec.Flags = flags
					return false, true
				}
				return false, false
			}
		}
	} else {
		head = -1
	}

	nameOff := uint32(len(s.nameArena))
	s.nameArena = append(s.nameArena, keyName...)

	idx := int32(len(s.Hits))
	s.Hits = append(s.Hits, Hit{
		Size:       f.Size,
		FolderID:   folderID,
		NameOff:    nameOff,
		Duration:   f.Duration,
		Bitrate:    f.Bitrate,
		SampleRate: f.SampleRate,
		NameLen:    uint16(nameLen),
		ExtID:      s.internExtLocked(ext),
		BitDepth:   f.BitDepth,
		Flags:      flags,
	})
	s.hitNext = append(s.hitNext, head)
	s.hitHash[h] = idx
	return true, false
}

func hashUint32String(id uint32, s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for shift := uint(0); shift < 32; shift += 8 {
		h ^= uint64(byte(id >> shift))
		h *= prime64
	}
	h ^= 0
	h *= prime64
	for i := range len(s) {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func bytesEqualString(b []byte, s string) bool {
	return len(b) == len(s) && string(b) == s
}

func splitVirtPath(virtPath string) (dir, filename, ext string) {
	if idx := strings.LastIndexAny(virtPath, `\/`); idx >= 0 {
		dir = virtPath[:idx]
		filename = virtPath[idx+1:]
	} else {
		filename = virtPath
	}
	if dot := strings.LastIndexByte(filename, '.'); dot > 0 && dot < len(filename)-1 {
		ext = strings.ToLower(filename[dot+1:])
	}
	return dir, filename, ext
}

// ManagerOptions configures a Manager.
type ManagerOptions struct {
	Publisher   EventPublisher
	TickPeriod  time.Duration
	IdleTimeout time.Duration
}

// Manager tracks active outbound search sessions.
type Manager struct {
	mu          sync.RWMutex
	byToken     map[uint32]*Session
	byID        map[string]*Session
	nextToken   atomic.Uint32
	nextID      atomic.Uint64
	publisher   EventPublisher
	tickPeriod  time.Duration
	idleTimeout time.Duration
}

// NewManager creates an empty outbound search manager with default options.
func NewManager() *Manager {
	return NewManagerWithOptions(ManagerOptions{})
}

// NewManagerWithOptions creates an outbound search manager configured with opts.
func NewManagerWithOptions(opts ManagerOptions) *Manager {
	tick := opts.TickPeriod
	if tick <= 0 {
		tick = defaultTickPeriod
	}
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = defaultIdleTimeout
	}
	return &Manager{
		byToken:     make(map[uint32]*Session),
		byID:        make(map[string]*Session),
		publisher:   opts.Publisher,
		tickPeriod:  tick,
		idleTimeout: idle,
	}
}

// Count returns the number of active search sessions.
func (m *Manager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.byID)
}

func (m *Manager) allocTokenLocked() uint32 {
	for {
		token := m.nextToken.Add(1)
		if token == 0 {
			continue
		}
		if _, exists := m.byToken[token]; !exists {
			return token
		}
	}
}

func (m *Manager) allocManualIDLocked() string {
	for {
		seq := m.nextID.Add(1)
		id := fmt.Sprintf("search-%d", seq)
		if _, exists := m.byID[id]; !exists {
			return id
		}
	}
}

// StartSession allocates a new search session with a unique ID and token.
func (m *Manager) StartSession(query string, mode Mode) (*Session, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, ErrEmptyQuery
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	token := m.allocTokenLocked()
	id := m.allocManualIDLocked()

	now := time.Now().UTC()
	sess := &Session{
		ID:         id,
		Token:      token,
		Query:      trimmed,
		Mode:       mode,
		CreatedAt:  now,
		PeerByUser: make(map[string]uint32),
	}
	m.byID[id] = sess
	m.byToken[token] = sess
	return sess, nil
}

// EnsureWishlistSession returns an existing wishlist session matching id and query,
// or creates a new ModeWishlist session (replacing any stale session with a different query).
// When an old session is replaced, prevToken is its former Soulseek search token.
func (m *Manager) EnsureWishlistSession(id, query string) (sess *Session, prevToken uint32, err error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, 0, ErrEmptyQuery
	}
	if id == "" {
		return nil, 0, errors.New("session id is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.byID[id]; ok {
		if existing.Query == trimmed && existing.Mode == ModeWishlist {
			return existing, 0, nil
		}
		prevToken = existing.Token
		delete(m.byID, id)
		delete(m.byToken, existing.Token)
	}

	token := m.allocTokenLocked()
	sess = &Session{
		ID:         id,
		Token:      token,
		Query:      trimmed,
		Mode:       ModeWishlist,
		CreatedAt:  time.Now().UTC(),
		PeerByUser: make(map[string]uint32),
	}
	m.byID[id] = sess
	m.byToken[token] = sess
	return sess, prevToken, nil
}

// RegisterSession adds an externally constructed session (such as a restored wishlist) to the manager.
func (m *Manager) RegisterSession(id string, token uint32, query string, mode Mode) (*Session, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, ErrEmptyQuery
	}
	if id == "" || token == 0 {
		return nil, errors.New("session id and non-zero token are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.byID[id]; ok {
		return nil, ErrSessionExists
	}
	if _, ok := m.byToken[token]; ok {
		return nil, ErrSessionExists
	}

	sess := &Session{
		ID:         id,
		Token:      token,
		Query:      trimmed,
		Mode:       mode,
		CreatedAt:  time.Now().UTC(),
		PeerByUser: make(map[string]uint32),
	}
	m.byID[id] = sess
	m.byToken[token] = sess
	return sess, nil
}

// PromoteToWishlist promotes a manual search session (fromID) into a ModeWishlist session (toID),
// merging into any pre-existing session with toID if one is already active.
// If fromID's token was retired due to merging into an existing target, retiredToken is non-zero.
func (m *Manager) PromoteToWishlist(fromID, toID, query string) (sess *Session, retiredToken uint32, ok bool) {
	trimmed := strings.TrimSpace(query)
	if fromID == "" || toID == "" || trimmed == "" {
		return nil, 0, false
	}

	m.mu.Lock()
	src, hasSrc := m.byID[fromID]
	if !hasSrc || !strings.EqualFold(strings.TrimSpace(src.Query), trimmed) {
		m.mu.Unlock()
		return nil, 0, false
	}
	if fromID == toID {
		m.mu.Unlock()
		return src, 0, true
	}

	if existing, hasExisting := m.byID[toID]; hasExisting {
		resps, _, _ := src.ExportResponses(0)
		retiredToken = src.Token
		delete(m.byID, fromID)
		delete(m.byToken, retiredToken)
		m.mu.Unlock()
		for _, r := range resps {
			existing.AddResponse(r)
		}
		return existing, retiredToken, true
	}

	dst := src.cloneWith(toID, ModeWishlist)
	delete(m.byID, fromID)
	m.byID[toID] = dst
	m.byToken[dst.Token] = dst
	m.mu.Unlock()
	return dst, 0, true
}

// DemoteWishlistSession converts an active wishlist session into a manual ModeGlobal session,
// keeping all hits and the Soulseek search token intact.
func (m *Manager) DemoteWishlistSession(wishlistSessID string) (*Session, bool) {
	if wishlistSessID == "" {
		return nil, false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	src, ok := m.byID[wishlistSessID]
	if !ok {
		return nil, false
	}
	manualID := m.allocManualIDLocked()
	dst := src.cloneWith(manualID, ModeGlobal)
	delete(m.byID, wishlistSessID)
	m.byID[manualID] = dst
	m.byToken[dst.Token] = dst
	return dst, true
}

// Get retrieves an active session by ID.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.byID[id]
	return s, ok
}

// GetByToken retrieves an active session by Soulseek search token.
func (m *Manager) GetByToken(token uint32) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.byToken[token]
	return s, ok
}

// Remove drops an active session from memory by ID.
func (m *Manager) Remove(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byID[id]
	if !ok {
		return false
	}
	delete(m.byID, id)
	delete(m.byToken, s.Token)
	return true
}

// List returns summaries of all active search sessions sorted by creation time.
func (m *Manager) List() []SessionSummary {
	m.mu.RLock()
	sessions := make([]*Session, 0, len(m.byID))
	for _, s := range m.byID {
		sessions = append(sessions, s)
	}
	m.mu.RUnlock()

	out := make([]SessionSummary, len(sessions))
	for i, s := range sessions {
		out[i] = s.Summary()
	}
	slices.SortFunc(out, func(a, b SessionSummary) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// ActiveTokens returns all active search tokens.
func (m *Manager) ActiveTokens() []uint32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tokens := make([]uint32, 0, len(m.byToken))
	for tok := range m.byToken {
		tokens = append(tokens, tok)
	}
	slices.Sort(tokens)
	return tokens
}

// AddResponse routes a peer's FileSearchResponse to the matching session by token.
func (m *Manager) AddResponse(token uint32, resp PeerResponse) bool {
	m.mu.RLock()
	sess, ok := m.byToken[token]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	sess.AddResponse(resp)
	return true
}

// Run starts the 500ms dirty-check ticker emitting EventSearchUpdated until ctx is canceled.
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(m.tickPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.Tick(now.UTC())
		}
	}
}

// Tick evaluates dirty flags and idle timeouts across all active sessions and emits updates.
func (m *Manager) Tick(now time.Time) []UpdatedEvent {
	m.mu.RLock()
	sessions := make([]*Session, 0, len(m.byID))
	for _, s := range m.byID {
		sessions = append(sessions, s)
	}
	m.mu.RUnlock()

	var emitted []UpdatedEvent
	for _, s := range sessions {
		ev, dirty := s.checkAndClearDirty(now, m.idleTimeout)
		if !dirty {
			continue
		}
		emitted = append(emitted, ev)
		if m.publisher != nil {
			m.publisher.Publish(events.TypeSearchUpdated, ev)
		}
	}
	return emitted
}
