// Package search manages outbound search sessions and inbound search query evaluation.
package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/powerstomp/sovlseek/internal/events"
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
}

// HitCount returns the number of hits collected in the session.
func (s *Session) HitCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.Hits)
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

// AddResponse normalizes and appends a peer's search hits into the session without an arbitrary hit cap.
func (s *Session) AddResponse(resp PeerResponse) int {
	return s.addResponseAt(resp, time.Now().UTC())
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
		if resp.Country != "" {
			p.Country = resp.Country
		}
		p.UploadSpeed = resp.UploadSpeed
		p.QueueLen = resp.QueueLen
		p.SlotAvailable = resp.SlotAvailable
	}

	added := 0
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

		nameLen := min(len(name), math.MaxUint16)
		nameOff := uint32(len(s.nameArena))
		s.nameArena = append(s.nameArena, name[:nameLen]...)

		var flags uint8
		if f.IsVBR {
			flags |= hitFlagVBR
		}
		if f.IsPrivate {
			flags |= hitFlagPrivate
		}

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
		added++
	}

	if added > 0 {
		s.LastHitAt = now
		s.Idle = false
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
	h := hashPeerDir(peerID, dir)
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

func hashPeerDir(peerID uint32, dir string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for shift := uint(0); shift < 32; shift += 8 {
		h ^= uint64(byte(peerID >> shift))
		h *= prime64
	}
	h ^= 0
	h *= prime64
	for i := range len(dir) {
		h ^= uint64(dir[i])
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

// StartSession allocates a new search session with a unique ID and token.
func (m *Manager) StartSession(query string, mode Mode) (*Session, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, ErrEmptyQuery
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	token := m.allocTokenLocked()

	var id string
	for {
		seq := m.nextID.Add(1)
		id = fmt.Sprintf("search-%d", seq)
		if _, exists := m.byID[id]; !exists {
			break
		}
	}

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
