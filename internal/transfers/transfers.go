// Package transfers manages download and upload queues, file streaming, and transfer state.
package transfers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/powerstomp/sovlseek/internal/events"
)

// Soulseek protocol reject reasons matching nicotine-plus TransferRejectReason.
const (
	ReasonQueued              = "Queued"
	ReasonComplete            = "Complete"
	ReasonCancelled           = "Cancelled"
	ReasonFileReadError       = "File read error."
	ReasonFileNotShared       = "File not shared."
	ReasonBanned              = "Banned"
	ReasonPendingShutdown     = "Pending shutdown."
	ReasonTooManyFiles        = "Too many files"
	ReasonTooManyMegabytes    = "Too many megabytes"
	ReasonDisallowedExtension = "Disallowed extension"
)

var (
	ErrTransferNotFound = errors.New("transfer not found")
	ErrInvalidState     = errors.New("invalid transfer state for operation")
	ErrInvalidRequest   = errors.New("invalid transfer request")
)

// Direction indicates whether a transfer is a download or upload.
type Direction uint8

const (
	DirDownload Direction = iota
	DirUpload
)

// String returns the canonical string name of Direction.
func (d Direction) String() string {
	switch d {
	case DirDownload:
		return "download"
	case DirUpload:
		return "upload"
	default:
		return "unknown"
	}
}

// State tracks the lifecycle of a file transfer.
type State uint8

const (
	StateQueued State = iota
	StateRequesting
	StateRemoteQueued
	StateAwaitingFileConn
	StateTransferring
	StatePaused
	StateCompleted
	StateErrored
)

// String returns the canonical string name of State.
func (s State) String() string {
	switch s {
	case StateQueued:
		return "queued"
	case StateRequesting:
		return "requesting"
	case StateRemoteQueued:
		return "remote_queued"
	case StateAwaitingFileConn:
		return "awaiting_file_conn"
	case StateTransferring:
		return "transferring"
	case StatePaused:
		return "paused"
	case StateCompleted:
		return "completed"
	case StateErrored:
		return "errored"
	default:
		return "unknown"
	}
}

// Key uniquely identifies a transfer by direction, peer, and virtual path.
type Key struct {
	Dir      Direction
	Username string
	VirtPath string
}

// Transfer tracks one download or upload with atomic hot progress counters.
type Transfer struct {
	ID        string
	Dir       Direction
	State     State
	Username  string
	VirtPath  string
	LocalPath string
	Size      uint64
	BytesDone atomic.Uint64
	SpeedBps  atomic.Uint64
	Token     uint32
	QueuePos  uint32
	Err       string
	CreatedAt time.Time
	UpdatedAt time.Time

	// Internal runtime state protected by Manager.mu.
	seq            uint64
	lastTickBytes  uint64
	lastTickAt     time.Time
	activeConn     net.Conn
	cancelActive   context.CancelFunc
	awaitingTimer  *time.Timer
	incompletePath string
	startedAt      time.Time
}

// Snapshot is a race-free point-in-time copy of a Transfer.
type Snapshot struct {
	ID        string    `json:"id"`
	Dir       Direction `json:"dir"`
	Direction string    `json:"direction"`
	State     State     `json:"state_code"`
	StateName string    `json:"state"`
	Username  string    `json:"username"`
	VirtPath  string    `json:"virt_path"`
	LocalPath string    `json:"local_path"`
	Size      uint64    `json:"size"`
	BytesDone uint64    `json:"bytes_done"`
	SpeedBps  uint64    `json:"speed_bps"`
	QueuePos  uint32    `json:"queue_pos"`
	Err       string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (t *Transfer) snapshot() Snapshot {
	return Snapshot{
		ID:        t.ID,
		Dir:       t.Dir,
		Direction: t.Dir.String(),
		State:     t.State,
		StateName: t.State.String(),
		Username:  t.Username,
		VirtPath:  t.VirtPath,
		LocalPath: t.LocalPath,
		Size:      t.Size,
		BytesDone: t.BytesDone.Load(),
		SpeedBps:  t.SpeedBps.Load(),
		QueuePos:  t.QueuePos,
		Err:       t.Err,
		CreatedAt: t.CreatedAt,
		UpdatedAt: t.UpdatedAt,
	}
}

func (t *Transfer) eventPayload() events.TransferPayload {
	return events.TransferPayload{
		ID:        t.ID,
		Direction: t.Dir.String(),
		State:     t.State.String(),
		Username:  t.Username,
		VirtPath:  t.VirtPath,
		LocalPath: t.LocalPath,
		Size:      t.Size,
		BytesDone: t.BytesDone.Load(),
		SpeedBps:  t.SpeedBps.Load(),
		QueuePos:  t.QueuePos,
		Error:     t.Err,
		UpdatedAt: t.UpdatedAt.Unix(),
	}
}

// PeerSender sends Soulseek transfer control messages to peers and the server.
type PeerSender interface {
	SendQueueUpload(ctx context.Context, username, virtPath string) error
	SendPlaceInQueueRequest(ctx context.Context, username, virtPath string) error
	SendPlaceInQueueResponse(ctx context.Context, username, virtPath string, place uint32) error
	SendTransferRequest(ctx context.Context, username string, dir Direction, token uint32, virtPath string, size uint64) error
	SendTransferResponse(ctx context.Context, username string, token uint32, allowed bool, reason string) error
	SendUploadDenied(ctx context.Context, username, virtPath, reason string) error
	SendUploadFailed(ctx context.Context, username, virtPath string) error
	SendUploadSpeed(ctx context.Context, speedBps uint32) error
}

// FileConnector opens outbound "F" connections to peers for uploads and sends FileTransferInit.
type FileConnector interface {
	DialFile(ctx context.Context, username string, token uint32) (net.Conn, error)
}

// ShareResolver resolves virtual share paths to real disk paths for uploads.
type ShareResolver interface {
	ResolveUpload(username, virtPath string, isBuddy bool) (realPath string, size uint64, ok bool)
}

// PeerPolicy provides buddy/ban/online status checks.
type PeerPolicy interface {
	IsBuddy(username string) bool
	IsBanned(username string) bool
	IsOnline(username string) bool
}

// PersistenceRecord represents a persisted transfer row.
type PersistenceRecord struct {
	ID        string
	Dir       Direction
	State     State
	Username  string
	VirtPath  string
	LocalPath string
	Size      uint64
	BytesDone uint64
	Err       string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TransferStore persists transfer state and checkpoints to durable storage.
type TransferStore interface {
	UpsertTransfer(ctx context.Context, rec PersistenceRecord) error
	UpdateTransferProgress(ctx context.Context, id string, state State, bytesDone uint64, errMsg string, updatedAt time.Time) error
	DeleteTransfer(ctx context.Context, id string) error
	ListTransfers(ctx context.Context) ([]PersistenceRecord, error)
}

// Config configures the Transfer Manager.
type Config struct {
	DownloadDir        string
	IncompleteDir      string
	UsernameSubfolders bool
	UploadSlots        int
	QueueFileLimit     int
	QueueSizeLimitMB   int
	FIFOQueue          bool
	FriendsNoLimits    bool
	PreferFriends      bool
	DownloadLimitKBps  uint64
	UploadLimitKBps    uint64
	AwaitingTimeout    time.Duration
	TickInterval       time.Duration
	CheckpointInterval time.Duration
}

// DefaultConfig returns sensible defaults for Config.
func DefaultConfig() Config {
	return Config{
		DownloadDir:        "./downloads",
		IncompleteDir:      "./downloads/incomplete",
		UploadSlots:        2,
		QueueFileLimit:     50,
		QueueSizeLimitMB:   1024,
		PreferFriends:      true,
		AwaitingTimeout:    45 * time.Second,
		TickInterval:       time.Second,
		CheckpointInterval: 10 * time.Second,
	}
}

// Dependencies groups external collaborators injected into Manager.
type Dependencies struct {
	Broker *events.Broker
	Sender PeerSender
	Dialer FileConnector
	Shares ShareResolver
	Policy PeerPolicy
	Store  TransferStore
}

// peerTokenKey uniquely scopes a transfer token to a direction and peer.
type peerTokenKey struct {
	dir      Direction
	username string
	token    uint32
}

// Manager tracks active and queued downloads and uploads.
type Manager struct {
	mu      sync.RWMutex
	cfg     Config
	deps    Dependencies
	byID    map[string]*Transfer
	byKey   map[Key]*Transfer
	byToken map[peerTokenKey]*Transfer

	uploadQueue   []*Transfer // ordered list of queued uploads
	uploadActive  map[string]map[string]*Transfer
	uploadQueued  map[string]map[string]*Transfer
	nextToken     uint32
	nextSeq       uint64
	shuttingDown  bool
	online        bool
	dlLimiter     *RateLimiter
	ulLimiter     *RateLimiter
	runCancel     context.CancelFunc
	runWG         sync.WaitGroup
	privilegedSet map[string]struct{}
}

// NewManager creates a transfer manager with default config and optional dependencies.
func NewManager(opts ...Option) *Manager {
	cfg := DefaultConfig()
	m := &Manager{
		cfg:           cfg,
		byID:          make(map[string]*Transfer),
		byKey:         make(map[Key]*Transfer),
		byToken:       make(map[peerTokenKey]*Transfer),
		uploadActive:  make(map[string]map[string]*Transfer),
		uploadQueued:  make(map[string]map[string]*Transfer),
		nextToken:     1,
		online:        true,
		dlLimiter:     NewRateLimiter(cfg.DownloadLimitKBps * 1024),
		ulLimiter:     NewRateLimiter(cfg.UploadLimitKBps * 1024),
		privilegedSet: make(map[string]struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	if m.cfg.UploadSlots <= 0 {
		m.cfg.UploadSlots = 2
	}
	if m.cfg.AwaitingTimeout <= 0 {
		m.cfg.AwaitingTimeout = 45 * time.Second
	}
	if m.cfg.TickInterval <= 0 {
		m.cfg.TickInterval = time.Second
	}
	if m.cfg.CheckpointInterval <= 0 {
		m.cfg.CheckpointInterval = 10 * time.Second
	}
	if m.cfg.IncompleteDir == "" && m.cfg.DownloadDir != "" {
		m.cfg.IncompleteDir = filepath.Join(m.cfg.DownloadDir, "incomplete")
	}
	m.dlLimiter.SetLimit(m.cfg.DownloadLimitKBps * 1024)
	m.ulLimiter.SetLimit(m.cfg.UploadLimitKBps * 1024)
	return m
}

// Option customizes a Manager at construction time.
type Option func(*Manager)

// WithConfig configures Manager settings.
func WithConfig(cfg Config) Option {
	return func(m *Manager) {
		m.cfg = cfg
	}
}

// WithDependencies wires collaborators into Manager.
func WithDependencies(deps Dependencies) Option {
	return func(m *Manager) {
		m.deps = deps
	}
}

// UpdateConfig updates runtime transfer limits and directory settings.
func (m *Manager) UpdateConfig(cfg Config) {
	m.mu.Lock()
	if cfg.UploadSlots <= 0 {
		cfg.UploadSlots = 1
	}
	if cfg.AwaitingTimeout <= 0 {
		cfg.AwaitingTimeout = m.cfg.AwaitingTimeout
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = m.cfg.TickInterval
	}
	if cfg.CheckpointInterval <= 0 {
		cfg.CheckpointInterval = m.cfg.CheckpointInterval
	}
	if cfg.IncompleteDir == "" && cfg.DownloadDir != "" {
		cfg.IncompleteDir = filepath.Join(cfg.DownloadDir, "incomplete")
	}
	m.cfg = cfg
	m.dlLimiter.SetLimit(cfg.DownloadLimitKBps * 1024)
	m.ulLimiter.SetLimit(cfg.UploadLimitKBps * 1024)
	m.mu.Unlock()

	m.scheduleUploads(context.Background())
}

// SetPrivilegedUsers updates the set of Soulseek-privileged usernames.
func (m *Manager) SetPrivilegedUsers(users []string) {
	m.mu.Lock()
	clear(m.privilegedSet)
	for _, u := range users {
		if u != "" {
			m.privilegedSet[u] = struct{}{}
		}
	}
	m.mu.Unlock()
}

// SetOnline sets whether the daemon is currently logged in to the Soulseek server.
func (m *Manager) SetOnline(ctx context.Context, online bool) {
	m.mu.Lock()
	prev := m.online
	m.online = online
	if !online {
		var toPause []*Transfer
		for _, t := range m.byID {
			if t.State == StateQueued || t.State == StateRequesting || t.State == StateRemoteQueued || t.State == StateAwaitingFileConn || t.State == StateTransferring {
				toPause = append(toPause, t)
			}
		}
		m.mu.Unlock()
		for _, t := range toPause {
			m.pauseTransferLockedCall(ctx, t, "offline")
		}
		return
	}
	var toResume []*Transfer
	if !prev && online {
		for _, t := range m.byID {
			if t.Dir == DirDownload && t.State == StatePaused && t.Err == "offline" {
				toResume = append(toResume, t)
			}
		}
	}
	m.mu.Unlock()

	for _, t := range toResume {
		_ = m.ResumeDownload(ctx, t.ID)
	}
}

// Start launches background 1Hz tick emission and periodic SQLite checkpointing.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.runCancel != nil {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.runCancel = cancel
	tickInterval := m.cfg.TickInterval
	cpInterval := m.cfg.CheckpointInterval
	m.mu.Unlock()

	m.runWG.Go(func() {
		m.tickLoop(runCtx, tickInterval, cpInterval)
	})
}

// Close gracefully stops background loops, active transfers, and flushes checkpoints.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.shuttingDown = true
	cancel := m.runCancel
	m.runCancel = nil
	var activeCancels []context.CancelFunc
	var activeConns []net.Conn
	for _, t := range m.byID {
		if t.awaitingTimer != nil {
			t.awaitingTimer.Stop()
			t.awaitingTimer = nil
		}
		if t.cancelActive != nil {
			activeCancels = append(activeCancels, t.cancelActive)
			t.cancelActive = nil
		}
		if t.activeConn != nil {
			activeConns = append(activeConns, t.activeConn)
			t.activeConn = nil
		}
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, fn := range activeCancels {
		fn()
	}
	for _, c := range activeConns {
		_ = c.Close()
	}
	m.runWG.Wait()

	return m.checkpointAll(ctx)
}

// Restore loads persisted transfers from TransferStore on startup.
func (m *Manager) Restore(ctx context.Context) error {
	if m.deps.Store == nil {
		return nil
	}
	records, err := m.deps.Store.ListTransfers(ctx)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, rec := range records {
		key := Key{Dir: rec.Dir, Username: rec.Username, VirtPath: rec.VirtPath}
		if _, exists := m.byKey[key]; exists {
			continue
		}
		state := rec.State
		// Active network states cannot survive a process restart; restore as queued (downloads) or paused (uploads).
		switch state {
		case StateRequesting, StateRemoteQueued, StateAwaitingFileConn, StateTransferring:
			if rec.Dir == DirDownload {
				state = StateQueued
			} else {
				state = StatePaused
			}
		}
		m.nextSeq++
		tr := &Transfer{
			ID:        rec.ID,
			Dir:       rec.Dir,
			State:     state,
			Username:  rec.Username,
			VirtPath:  rec.VirtPath,
			LocalPath: rec.LocalPath,
			Size:      rec.Size,
			Err:       rec.Err,
			CreatedAt: rec.CreatedAt,
			UpdatedAt: rec.UpdatedAt,
			seq:       m.nextSeq,
		}
		tr.BytesDone.Store(rec.BytesDone)
		m.byID[tr.ID] = tr
		m.byKey[key] = tr
	}
	return nil
}

// Count returns the number of tracked transfers.
func (m *Manager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.byID)
}

// Get returns a snapshot of a transfer by ID.
func (m *Manager) Get(id string) (Snapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tr, ok := m.byID[id]
	if !ok {
		return Snapshot{}, false
	}
	return tr.snapshot(), true
}

// ListDownloads returns snapshots of all tracked downloads sorted newest first.
func (m *Manager) ListDownloads() []Snapshot {
	return m.listByDir(DirDownload)
}

// ListUploads returns snapshots of all tracked uploads sorted newest first.
func (m *Manager) ListUploads() []Snapshot {
	return m.listByDir(DirUpload)
}

func (m *Manager) listByDir(dir Direction) []Snapshot {
	m.mu.RLock()
	out := make([]Snapshot, 0)
	for _, tr := range m.byID {
		if tr.Dir == dir {
			out = append(out, tr.snapshot())
		}
	}
	m.mu.RUnlock()

	slices.SortFunc(out, func(a, b Snapshot) int {
		if a.CreatedAt.Equal(b.CreatedAt) {
			return strings.Compare(a.ID, b.ID)
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		return 1
	})
	return out
}

func (m *Manager) tickLoop(ctx context.Context, tickInterval, cpInterval time.Duration) {
	tickTicker := time.NewTicker(tickInterval)
	defer tickTicker.Stop()

	cpTicker := time.NewTicker(cpInterval)
	defer cpTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tickTicker.C:
			m.emitTick(now)
		case <-cpTicker.C:
			_ = m.checkpointAll(ctx)
		}
	}
}

func (m *Manager) emitTick(now time.Time) {
	m.mu.Lock()
	var downloads []events.TransferPayload
	var uploads []events.TransferPayload
	var dlBps, ulBps uint64

	for _, tr := range m.byID {
		done := tr.BytesDone.Load()
		if tr.State == StateTransferring {
			if tr.lastTickAt.IsZero() {
				tr.lastTickAt = now
				tr.lastTickBytes = done
			} else {
				dt := now.Sub(tr.lastTickAt).Seconds()
				if dt > 0 {
					var delta uint64
					if done >= tr.lastTickBytes {
						delta = done - tr.lastTickBytes
					}
					bps := uint64(float64(delta) / dt)
					tr.SpeedBps.Store(bps)
					tr.lastTickBytes = done
					tr.lastTickAt = now
				}
			}
		} else if tr.SpeedBps.Load() != 0 {
			tr.SpeedBps.Store(0)
		}

		p := tr.eventPayload()
		if tr.Dir == DirDownload {
			dlBps += p.SpeedBps
			if tr.State != StateCompleted && tr.State != StatePaused && tr.State != StateErrored {
				downloads = append(downloads, p)
			}
		} else {
			ulBps += p.SpeedBps
			if tr.State != StateCompleted && tr.State != StatePaused && tr.State != StateErrored {
				uploads = append(uploads, p)
			}
		}
	}
	broker := m.deps.Broker
	m.mu.Unlock()

	if broker == nil {
		return
	}
	if len(downloads) == 0 && len(uploads) == 0 {
		return
	}
	broker.Publish(events.TypeTransfersTick, events.TransfersTickPayload{
		Downloads:   downloads,
		Uploads:     uploads,
		DownloadBps: dlBps,
		UploadBps:   ulBps,
	})
}

func (m *Manager) checkpointAll(ctx context.Context) error {
	if m.deps.Store == nil {
		return nil
	}

	m.mu.RLock()
	records := make([]PersistenceRecord, 0)
	for _, tr := range m.byID {
		if tr.State == StateTransferring || tr.State == StateRequesting || tr.State == StateRemoteQueued || tr.State == StateAwaitingFileConn {
			records = append(records, PersistenceRecord{
				ID:        tr.ID,
				Dir:       tr.Dir,
				State:     tr.State,
				Username:  tr.Username,
				VirtPath:  tr.VirtPath,
				LocalPath: tr.LocalPath,
				Size:      tr.Size,
				BytesDone: tr.BytesDone.Load(),
				Err:       tr.Err,
				CreatedAt: tr.CreatedAt,
				UpdatedAt: time.Now(),
			})
		}
	}
	m.mu.RUnlock()

	var firstErr error
	for _, rec := range records {
		if err := m.deps.Store.UpdateTransferProgress(ctx, rec.ID, rec.State, rec.BytesDone, rec.Err, rec.UpdatedAt); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) persistUpsert(ctx context.Context, tr *Transfer) {
	if m.deps.Store == nil {
		return
	}
	rec := PersistenceRecord{
		ID:        tr.ID,
		Dir:       tr.Dir,
		State:     tr.State,
		Username:  tr.Username,
		VirtPath:  tr.VirtPath,
		LocalPath: tr.LocalPath,
		Size:      tr.Size,
		BytesDone: tr.BytesDone.Load(),
		Err:       tr.Err,
		CreatedAt: tr.CreatedAt,
		UpdatedAt: tr.UpdatedAt,
	}
	_ = m.deps.Store.UpsertTransfer(ctx, rec)
}

func (m *Manager) persistState(ctx context.Context, tr *Transfer) {
	if m.deps.Store == nil {
		return
	}
	_ = m.deps.Store.UpdateTransferProgress(ctx, tr.ID, tr.State, tr.BytesDone.Load(), tr.Err, tr.UpdatedAt)
}

func (m *Manager) emitState(tr *Transfer) {
	if m.deps.Broker == nil {
		return
	}
	m.deps.Broker.Publish(events.TypeTransferState, tr.eventPayload())
}

func (m *Manager) allocTokenLocked(dir Direction, username string) uint32 {
	for {
		tok := m.nextToken
		m.nextToken++
		if m.nextToken == 0 {
			m.nextToken = 1
		}
		if _, exists := m.byToken[peerTokenKey{dir: dir, username: username, token: tok}]; !exists {
			return tok
		}
	}
}

func makeTransferID(dir Direction, username, virtPath string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d\x00%s\x00%s", dir, username, virtPath)
	sum := h.Sum(nil)
	prefix := "dl"
	if dir == DirUpload {
		prefix = "ul"
	}
	return prefix + "-" + hex.EncodeToString(sum[:8])
}

func (m *Manager) isPrivilegedLocked(username string) bool {
	if username == "" {
		return false
	}
	if _, ok := m.privilegedSet[username]; ok {
		return true
	}
	if m.deps.Policy != nil && m.cfg.PreferFriends && m.deps.Policy.IsBuddy(username) {
		return true
	}
	return false
}

func (m *Manager) isOnline(username string) bool {
	if !m.online {
		return false
	}
	if m.deps.Policy != nil {
		return m.deps.Policy.IsOnline(username)
	}
	return true
}

func (m *Manager) isBanned(username string) bool {
	if m.deps.Policy != nil {
		return m.deps.Policy.IsBanned(username)
	}
	return false
}

func (m *Manager) isBuddy(username string) bool {
	if m.deps.Policy != nil {
		return m.deps.Policy.IsBuddy(username)
	}
	return false
}
