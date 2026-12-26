// Package transfers manages download and upload queues, file streaming, and transfer state.
package transfers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"time"

	"github.com/powerstomp/solly/internal/dlpath"
	"github.com/powerstomp/solly/internal/events"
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
	ErrFileNotShared    = errors.New("file not shared")
	ErrFileReadError    = errors.New("file read error")
	ErrUserOffline      = errors.New("user is offline")
)

// Direction indicates whether a transfer is a download or upload.
type Direction uint8

const (
	DirDownload Direction = iota
	DirUpload
)

// Wire returns the typed wire representation of Direction.
func (d Direction) Wire() events.TransferDirection {
	if d == DirUpload {
		return events.TransferDirUpload
	}
	return events.TransferDirDownload
}

// String returns the canonical string name of Direction.
func (d Direction) String() string {
	switch d {
	case DirDownload:
		return string(events.TransferDirDownload)
	case DirUpload:
		return string(events.TransferDirUpload)
	default:
		return "unknown"
	}
}

// State tracks the lifecycle of a file transfer.
type State uint8

const (
	StateQueued State = iota
	StateTransferring
	StatePaused
	StateCompleted
	StateErrored
)

// Wire returns the typed wire representation of State.
func (s State) Wire() events.TransferState {
	switch s {
	case StateQueued:
		return events.TransferStateQueued
	case StateTransferring:
		return events.TransferStateTransferring
	case StatePaused:
		return events.TransferStatePaused
	case StateCompleted:
		return events.TransferStateCompleted
	case StateErrored:
		return events.TransferStateErrored
	default:
		return ""
	}
}

// String returns the canonical string name of State.
func (s State) String() string {
	if w := s.Wire(); w != "" {
		return string(w)
	}
	return "unknown"
}

// Key uniquely identifies a transfer by direction, peer, and virtual path.
type Key struct {
	Dir      Direction
	Username string
	VirtPath string
}

// transferSession holds live handshake/streaming state for an awaiting or active transfer.
type transferSession struct {
	token         uint32
	awaitingTimer *time.Timer
	activeConn    net.Conn
	cancelActive  context.CancelFunc
	startedAt     time.Time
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
	QueuePos  uint32
	Err       string
	CreatedAt time.Time
	UpdatedAt time.Time

	// Internal runtime state protected by Manager.mu.
	destRel       string
	seq           uint64
	persistSeq    uint64
	lastTickBytes uint64
	lastTickAt    time.Time
	session       *transferSession
	retryAttempts int
	retryGen      uint64
	retryTimer    *time.Timer

	// Protected by Manager.persistMu.
	lastPersistedSeq uint64
}

func (t *Transfer) hasToken(token uint32) bool {
	return t.session != nil && t.session.token == token
}

func (t *Transfer) isQueuedLocally() bool {
	return t.State == StateQueued && t.session == nil
}

func (t *Transfer) isAwaitingPeer() bool {
	return t.State == StateQueued && t.session != nil && t.session.activeConn == nil
}

func (t *Transfer) isAwaitingToken(token uint32) bool {
	return t.isAwaitingPeer() && t.session.token == token
}

func (t *Transfer) snapshot() TransferDTO {
	return TransferDTO{
		ID:        t.ID,
		Dir:       t.Dir,
		Direction: t.Dir.Wire(),
		State:     t.State,
		StateName: t.State.Wire(),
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
		Direction: t.Dir.Wire(),
		State:     t.State.Wire(),
		Username:  t.Username,
		VirtPath:  t.VirtPath,
		LocalPath: t.LocalPath,
		Size:      t.Size,
		BytesDone: t.BytesDone.Load(),
		SpeedBps:  t.SpeedBps.Load(),
		QueuePos:  t.QueuePos,
		Error:     t.Err,
		UpdatedAt: t.UpdatedAt,
	}
}

func (t *Transfer) persistenceRecord() PersistenceRecord {
	return PersistenceRecord{
		ID:        t.ID,
		Dir:       t.Dir,
		State:     t.State,
		Username:  t.Username,
		VirtPath:  t.VirtPath,
		LocalPath: t.LocalPath,
		Size:      t.Size,
		BytesDone: t.BytesDone.Load(),
		Err:       t.Err,
		CreatedAt: t.CreatedAt,
		UpdatedAt: t.UpdatedAt,
	}
}

// TransferDTO is a race-free point-in-time copy of a Transfer.
type TransferDTO struct {
	ID        string                   `json:"id"`
	Dir       Direction                `json:"-"`
	Direction events.TransferDirection `json:"direction" enum:"download,upload"`
	State     State                    `json:"-"`
	StateName events.TransferState     `json:"state" enum:"queued,transferring,paused,completed,errored"`
	Username  string                   `json:"username"`
	VirtPath  string                   `json:"virt_path" doc:"Remote peer virtual path (uses the peer's separator, typically backslash)."`
	LocalPath string                   `json:"local_path" doc:"Canonical absolute local destination path; updated if a filename collision adds a numeric suffix."`
	Size      uint64                   `json:"size" doc:"Expected file size in bytes (0 if unknown when enqueued)."`
	BytesDone uint64                   `json:"bytes_done"`
	SpeedBps  uint64                   `json:"speed_bps"`
	QueuePos  uint32                   `json:"queue_pos"`
	Err       string                   `json:"error,omitempty"`
	CreatedAt time.Time                `json:"created_at"`
	UpdatedAt time.Time                `json:"updated_at"`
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

// ShareOpener validates, stats, and opens shared upload files confined within their ShareRoot.
type ShareOpener interface {
	StatUpload(username, virtPath string, isBuddy bool) (size uint64, err error)
	OpenUpload(username, virtPath string, isBuddy bool) (*os.File, uint64, error)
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

// TransferStore persists transfer state, checkpoints, and cold history queries.
type TransferStore interface {
	UpsertTransfer(ctx context.Context, rec PersistenceRecord) error
	UpdateTransferProgress(ctx context.Context, id string, state State, bytesDone uint64, localPath, errMsg string, updatedAt time.Time) error
	UpdateTransferCheckpoints(ctx context.Context, cps []PersistenceRecord) error
	GetTransfer(ctx context.Context, id string) (PersistenceRecord, bool, error)
	DeleteTransfer(ctx context.Context, id string) error
	DeleteTransferByDir(ctx context.Context, dir Direction, id string) (bool, error)
	DeleteTransfersFiltered(ctx context.Context, dir Direction, states []State, userQuery string) error
	ListActiveTransfers(ctx context.Context) ([]PersistenceRecord, error)
	QueryTransfersPage(ctx context.Context, dir Direction, q HistoryQuery) ([]PersistenceRecord, int, int, TransferStateCounts, error)
}

// HistoryQuery configures filtered/paginated transfer history reads.
type HistoryQuery struct {
	State     *State
	UserQuery string
	Grouped   bool
	Sort      string
	Dir       string
	Limit     int
	Offset    int
}

// TransferStateCounts breaks down matching transfers per lifecycle state.
type TransferStateCounts struct {
	All          int `json:"all"`
	Transferring int `json:"transferring"`
	Queued       int `json:"queued"`
	Paused       int `json:"paused"`
	Completed    int `json:"completed"`
	Errored      int `json:"errored"`
}

// HistoryPage holds one page of transfer snapshots alongside totals and state counts.
type HistoryPage struct {
	Items      []TransferDTO       `json:"items"`
	Total      int                 `json:"total"`
	TotalUsers int                 `json:"total_users"`
	Counts     TransferStateCounts `json:"counts"`
}

// TransferStats holds lightweight live transfer counts and aggregate throughput.
type TransferStats struct {
	ActiveDownloads  int
	ActiveUploads    int
	ErroredDownloads int
	ErroredUploads   int
	DownloadBps      uint64
	UploadBps        uint64
}

// Config configures the Transfer Manager.
type Config struct {
	DownloadDir          string
	IncompleteDir        string
	DownloadPathTemplate string
	UploadSlots          int
	QueueFileLimit       int
	QueueSizeLimitMB     int
	FIFOQueue            bool
	FriendsNoLimits      bool
	PreferFriends        bool
	DownloadLimitKBps    uint64
	UploadLimitKBps      uint64
	AwaitingTimeout      time.Duration
	TransferIdleTimeout  time.Duration
	TickInterval         time.Duration
	CheckpointInterval   time.Duration
}

// DefaultConfig returns sensible defaults for Config.
func DefaultConfig() Config {
	return Config{
		DownloadDir:          "./downloads",
		IncompleteDir:        "./downloads/incomplete",
		DownloadPathTemplate: dlpath.DefaultTemplate,
		UploadSlots:          2,
		QueueFileLimit:       50,
		QueueSizeLimitMB:     1024,
		PreferFriends:        true,
		AwaitingTimeout:      45 * time.Second,
		TransferIdleTimeout:  60 * time.Second,
		TickInterval:         time.Second,
		CheckpointInterval:   10 * time.Second,
	}
}

// Dependencies groups external collaborators injected into Manager.
type Dependencies struct {
	Broker              *events.Broker
	Sender              PeerSender
	Dialer              FileConnector
	Shares              ShareOpener
	Policy              PeerPolicy
	Store               TransferStore
	OnDownloadLifecycle func(ctx context.Context, stage, username, virtPath string)
	OnWatchUser         func(ctx context.Context, username string)
}

// peerTokenKey uniquely scopes a transfer token to a direction and peer.
type peerTokenKey struct {
	dir      Direction
	username string
	token    uint32
}

const defaultMaxSessionCompleted = 500

// Manager tracks active and queued downloads and uploads.
type Manager struct {
	mu      sync.RWMutex
	cfg     Config
	storage downloadStorage
	dlTmpl  *template.Template
	deps    Dependencies
	byID    map[string]*Transfer
	byKey   map[Key]*Transfer
	byToken map[peerTokenKey]*Transfer
	active  map[string]*Transfer // transferring transfers only (O(active) ticks/checkpoints)
	live    map[string]*Transfer // queued or transferring transfers (O(live) stats)

	completedOrder      []string
	maxSessionCompleted int

	uploadQueue      []*Transfer          // ordered list of queued uploads
	uploadActive     map[string]*Transfer // username -> active/awaiting upload
	nextToken        uint32
	nextSeq          uint64
	shuttingDown     bool
	online           bool
	dlLimiter        *RateLimiter
	ulLimiter        *RateLimiter
	baseCtx          context.Context
	baseCancel       context.CancelFunc
	runCtx           context.Context
	runCancel        context.CancelFunc
	runWG            sync.WaitGroup
	privilegedSet    map[string]struct{}
	hasLastTickStats bool
	lastTickStats    TransferStats

	persistMu sync.Mutex
}

// NewManager creates a transfer manager with default config and optional dependencies.
func NewManager(opts ...Option) *Manager {
	cfg := DefaultConfig()
	baseCtx, baseCancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:                 cfg,
		byID:                make(map[string]*Transfer),
		byKey:               make(map[Key]*Transfer),
		byToken:             make(map[peerTokenKey]*Transfer),
		active:              make(map[string]*Transfer),
		live:                make(map[string]*Transfer),
		maxSessionCompleted: defaultMaxSessionCompleted,
		uploadActive:        make(map[string]*Transfer),
		nextToken:           1,
		online:              true,
		dlLimiter:           NewRateLimiter(0),
		ulLimiter:           NewRateLimiter(0),
		baseCtx:             baseCtx,
		baseCancel:          baseCancel,
		privilegedSet:       make(map[string]struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	m.applyConfigLocked(m.cfg, DefaultConfig())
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
	m.applyConfigLocked(cfg, m.cfg)
	m.mu.Unlock()

	m.scheduleUploads(context.Background())
}

func (m *Manager) applyConfigLocked(cfg, fallback Config) {
	if cfg.UploadSlots <= 0 {
		cfg.UploadSlots = max(fallback.UploadSlots, 1)
	}
	if cfg.AwaitingTimeout <= 0 {
		cfg.AwaitingTimeout = fallback.AwaitingTimeout
	}
	if cfg.TransferIdleTimeout <= 0 {
		cfg.TransferIdleTimeout = fallback.TransferIdleTimeout
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = fallback.TickInterval
	}
	if cfg.CheckpointInterval <= 0 {
		cfg.CheckpointInterval = fallback.CheckpointInterval
	}
	m.storage = newDownloadStorage(cfg.DownloadDir, cfg.IncompleteDir)
	cfg.DownloadDir = m.storage.dlDir
	cfg.IncompleteDir = m.storage.incDir

	if cfg.DownloadPathTemplate == "" {
		cfg.DownloadPathTemplate = dlpath.DefaultTemplate
	}
	if parsed, err := dlpath.ParseTemplate(cfg.DownloadPathTemplate); err == nil {
		m.dlTmpl = parsed
	} else {
		cfg.DownloadPathTemplate = fallback.DownloadPathTemplate
		if m.dlTmpl == nil {
			if parsedFallback, fErr := dlpath.ParseTemplate(cfg.DownloadPathTemplate); fErr == nil {
				m.dlTmpl = parsedFallback
			}
		}
	}

	m.cfg = cfg
	m.dlLimiter.SetLimit(cfg.DownloadLimitKBps * 1024)
	m.ulLimiter.SetLimit(cfg.UploadLimitKBps * 1024)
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
		for _, t := range m.live {
			m.cancelRetryLocked(t)
			if t.State == StateQueued || t.State == StateTransferring {
				toPause = append(toPause, t)
			}
		}
		m.mu.Unlock()
		for _, t := range toPause {
			m.pauseTransfer(ctx, t, "offline")
		}
		return
	}
	type dlResumeItem struct {
		tr           *Transfer
		dispatchOnly bool
	}
	var toResumeDL []dlResumeItem
	var toResumeUL []string
	if !prev && online {
		for _, t := range m.byID {
			switch {
			case t.Dir == DirDownload && t.State == StatePaused && t.Err == "offline":
				toResumeDL = append(toResumeDL, dlResumeItem{tr: t, dispatchOnly: false})
			case t.Dir == DirDownload && t.isQueuedLocally():
				toResumeDL = append(toResumeDL, dlResumeItem{tr: t, dispatchOnly: true})
			case t.Dir == DirUpload && t.State == StatePaused && t.Err == "offline":
				toResumeUL = append(toResumeUL, t.ID)
			}
		}
	}
	m.mu.Unlock()

	if len(toResumeDL) == 0 && len(toResumeUL) == 0 {
		return
	}
	m.spawnAsync(func(bgCtx context.Context) {
		for _, item := range toResumeDL {
			if bgCtx.Err() != nil {
				return
			}
			if item.dispatchOnly {
				m.dispatchDownloadRequest(bgCtx, item.tr)
			} else {
				_ = m.ResumeDownload(bgCtx, item.tr.ID)
			}
		}
		for _, id := range toResumeUL {
			if bgCtx.Err() != nil {
				return
			}
			_ = m.RetryUpload(bgCtx, id)
		}
	})
}

func (m *Manager) asyncParentLocked() context.Context {
	if m.runCtx != nil {
		return m.runCtx
	}
	return m.baseCtx
}

func (m *Manager) spawnAsync(fn func(ctx context.Context)) bool {
	m.mu.RLock()
	if m.shuttingDown {
		m.mu.RUnlock()
		return false
	}
	bgCtx := m.asyncParentLocked()
	m.runWG.Go(func() {
		fn(bgCtx)
	})
	m.mu.RUnlock()
	return true
}

// Start launches background 1Hz tick emission and periodic SQLite checkpointing.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.runCancel != nil {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.runCtx = runCtx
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
	m.runCtx = nil
	baseCancel := m.baseCancel
	var activeCancels []context.CancelFunc
	var activeConns []net.Conn
	for _, t := range m.live {
		if t.session == nil {
			continue
		}
		if t.session.awaitingTimer != nil {
			t.session.awaitingTimer.Stop()
			t.session.awaitingTimer = nil
		}
		if t.session.cancelActive != nil {
			activeCancels = append(activeCancels, t.session.cancelActive)
			t.session.cancelActive = nil
		}
		if t.session.activeConn != nil {
			activeConns = append(activeConns, t.session.activeConn)
			t.session.activeConn = nil
		}
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if baseCancel != nil {
		baseCancel()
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

// Restore loads persisted active/recoverable transfers from TransferStore on startup,
// leaving completed history cold in the store.
func (m *Manager) Restore(ctx context.Context) error {
	if m.deps.Store == nil {
		return nil
	}
	records, err := m.deps.Store.ListActiveTransfers(ctx)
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
		if state == StateTransferring {
			if rec.Dir == DirDownload {
				state = StateQueued
			} else {
				state = StatePaused
			}
		}
		m.nextSeq++
		var destRel string
		if rec.Dir == DirDownload {
			var ok bool
			destRel, ok = m.storage.relWithinDownloadDir(rec.LocalPath)
			if !ok {
				destRel, _ = dlpath.ExpandRelPath(m.dlTmpl, rec.Username, rec.VirtPath, "")
			}
		}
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
			destRel:   destRel,
			seq:       m.nextSeq,
		}
		tr.BytesDone.Store(rec.BytesDone)
		m.byID[tr.ID] = tr
		m.byKey[key] = tr
		if tr.State == StateQueued || tr.State == StateTransferring {
			m.live[tr.ID] = tr
		}
	}
	return nil
}

// --- Central State Machine & Ordered Persistence ---

type transitionResult struct {
	tr  *Transfer
	seq uint64
	rec PersistenceRecord
	ev  events.TransferPayload
}

func (m *Manager) transitionLocked(tr *Transfer, next State, errMsg string) transitionResult {
	if next != StateQueued && next != StateTransferring {
		m.cleanupSessionLocked(tr)
		m.cancelRetryLocked(tr)
	}
	if next != StateQueued {
		m.dequeueUploadLocked(tr)
	}
	if next == StateCompleted || next == StatePaused || next == StateErrored {
		tr.SpeedBps.Store(0)
		tr.QueuePos = 0
	}
	tr.State = next
	tr.Err = errMsg
	tr.UpdatedAt = time.Now().UTC()

	if next == StateQueued || next == StateTransferring {
		m.live[tr.ID] = tr
	} else {
		delete(m.live, tr.ID)
	}
	if next == StateTransferring {
		m.active[tr.ID] = tr
	} else {
		delete(m.active, tr.ID)
	}

	tr.persistSeq++
	return transitionResult{
		tr:  tr,
		seq: tr.persistSeq,
		rec: tr.persistenceRecord(),
		ev:  m.eventPayloadLocked(tr),
	}
}

func (m *Manager) finishTransition(ctx context.Context, res transitionResult, isUpsert bool) {
	if m.deps.Store != nil && res.tr != nil {
		m.persistMu.Lock()
		if res.seq > res.tr.lastPersistedSeq {
			if isUpsert {
				_ = m.deps.Store.UpsertTransfer(ctx, res.rec)
			} else {
				_ = m.deps.Store.UpdateTransferProgress(ctx, res.rec.ID, res.rec.State, res.rec.BytesDone, res.rec.LocalPath, res.rec.Err, res.rec.UpdatedAt)
			}
			res.tr.lastPersistedSeq = res.seq
		}
		m.persistMu.Unlock()
	}
	m.publishState(res.ev)
}

func (m *Manager) cleanupSessionLocked(tr *Transfer) {
	delete(m.active, tr.ID)
	if tr.Dir == DirUpload && m.uploadActive[tr.Username] == tr {
		delete(m.uploadActive, tr.Username)
	}
	sess := tr.session
	if sess == nil {
		return
	}
	tr.session = nil
	if sess.awaitingTimer != nil {
		sess.awaitingTimer.Stop()
		sess.awaitingTimer = nil
	}
	if sess.token != 0 {
		delete(m.byToken, peerTokenKey{dir: tr.Dir, username: tr.Username, token: sess.token})
		sess.token = 0
	}
	if sess.cancelActive != nil {
		sess.cancelActive()
		sess.cancelActive = nil
	}
	if sess.activeConn != nil {
		_ = sess.activeConn.Close()
		sess.activeConn = nil
	}
}

func (m *Manager) removeTransferLocked(tr *Transfer) {
	m.cleanupSessionLocked(tr)
	m.cancelRetryLocked(tr)
	m.dequeueUploadLocked(tr)
	delete(m.live, tr.ID)
	delete(m.byID, tr.ID)
	delete(m.byKey, Key{Dir: tr.Dir, Username: tr.Username, VirtPath: tr.VirtPath})
}

func (m *Manager) pauseTransfer(ctx context.Context, tr *Transfer, reason string) {
	m.mu.Lock()
	if tr.State == StateCompleted || tr.State == StatePaused {
		m.mu.Unlock()
		return
	}
	m.cancelRetryLocked(tr)
	wasUpload := tr.Dir == DirUpload
	res := m.transitionLocked(tr, StatePaused, reason)
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	if wasUpload {
		m.scheduleUploads(ctx)
	}
}

func (m *Manager) pauseByDir(ctx context.Context, dir Direction, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok || tr.Dir != dir {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	if tr.State == StateCompleted {
		m.mu.Unlock()
		return ErrInvalidState
	}
	m.mu.Unlock()

	m.pauseTransfer(ctx, tr, "")
	return nil
}

func (m *Manager) removeByDir(ctx context.Context, dir Direction, id string, deleteIncomplete bool) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok {
		store := m.deps.Store
		m.mu.Unlock()
		if store != nil {
			m.persistMu.Lock()
			deleted, err := store.DeleteTransferByDir(ctx, dir, id)
			m.persistMu.Unlock()
			if err != nil {
				return err
			}
			if deleted {
				return nil
			}
		}
		return ErrTransferNotFound
	}
	if tr.Dir != dir {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	storage := m.storage
	store := m.deps.Store
	m.removeTransferLocked(tr)
	m.mu.Unlock()

	if dir == DirDownload && deleteIncomplete {
		storage.removeIncomplete(incompleteRelName(id))
	}
	if store != nil {
		m.persistMu.Lock()
		err := store.DeleteTransfer(ctx, id)
		m.persistMu.Unlock()
		if err != nil {
			return err
		}
	}
	if dir == DirUpload {
		m.scheduleUploads(ctx)
	}
	return nil
}

// --- Stats & Queries ---

// Stats returns live active/queued counts and aggregate download/upload speeds in O(live).
func (m *Manager) Stats() TransferStats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.statsLocked()
}

func (m *Manager) statsLocked() TransferStats {
	dl, ul := m.activeCountsLocked()
	dlErr, ulErr := m.erroredCountsLocked()
	st := TransferStats{
		ActiveDownloads:  dl,
		ActiveUploads:    ul,
		ErroredDownloads: dlErr,
		ErroredUploads:   ulErr,
	}
	for _, tr := range m.active {
		if tr.State != StateTransferring {
			continue
		}
		if tr.Dir == DirDownload {
			st.DownloadBps += tr.SpeedBps.Load()
		} else {
			st.UploadBps += tr.SpeedBps.Load()
		}
	}
	return st
}

func (m *Manager) erroredCountsLocked() (dl, ul int) {
	for _, tr := range m.byID {
		if tr.State != StateErrored {
			continue
		}
		if tr.Dir == DirDownload {
			dl++
		} else {
			ul++
		}
	}
	return dl, ul
}

func (m *Manager) activeCountsLocked() (dl, ul int) {
	for _, tr := range m.live {
		if tr.State != StateQueued && tr.State != StateTransferring {
			continue
		}
		if tr.Dir == DirDownload {
			dl++
		} else {
			ul++
		}
	}
	return dl, ul
}

// QueryDownloads returns a filtered/paginated page of downloads plus totals and state counts.
func (m *Manager) QueryDownloads(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	return m.queryByDir(ctx, DirDownload, q)
}

// QueryUploads returns a filtered/paginated page of uploads plus totals and state counts.
func (m *Manager) QueryUploads(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	return m.queryByDir(ctx, DirUpload, q)
}

func (m *Manager) queryByDir(ctx context.Context, dir Direction, q HistoryQuery) (HistoryPage, error) {
	if q.Limit <= 0 {
		if q.Grouped {
			q.Limit = 30
		} else {
			q.Limit = 100
		}
	}
	q.Offset = max(0, q.Offset)

	var (
		recs       []PersistenceRecord
		total      int
		totalUsers int
		counts     TransferStateCounts
		err        error
	)
	if m.deps.Store != nil {
		recs, total, totalUsers, counts, err = m.deps.Store.QueryTransfersPage(ctx, dir, q)
		if err != nil {
			return HistoryPage{}, err
		}
	} else {
		recs, total, totalUsers, counts = queryPersistenceRecords(m.snapshotRecordsByDir(dir), q)
	}

	items := make([]TransferDTO, len(recs))
	m.mu.RLock()
	for i, r := range recs {
		if tr, exists := m.byID[r.ID]; exists {
			items[i] = m.snapshotLocked(tr)
		} else {
			items[i] = snapshotFromRecord(r)
		}
	}
	m.mu.RUnlock()
	return HistoryPage{
		Items:      items,
		Total:      total,
		TotalUsers: totalUsers,
		Counts:     counts,
	}, nil
}

func (m *Manager) snapshotRecordsByDir(dir Direction) []PersistenceRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PersistenceRecord, 0, len(m.byID))
	for _, tr := range m.byID {
		if tr.Dir == dir {
			out = append(out, tr.persistenceRecord())
		}
	}
	return out
}

func snapshotFromRecord(r PersistenceRecord) TransferDTO {
	return TransferDTO{
		ID:        r.ID,
		Dir:       r.Dir,
		Direction: r.Dir.Wire(),
		State:     r.State,
		StateName: r.State.Wire(),
		Username:  r.Username,
		VirtPath:  r.VirtPath,
		LocalPath: r.LocalPath,
		Size:      r.Size,
		BytesDone: r.BytesDone,
		SpeedBps:  0,
		QueuePos:  0,
		Err:       r.Err,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func (m *Manager) recordCompletedLocked(tr *Transfer) {
	if m.deps.Store == nil || m.maxSessionCompleted <= 0 {
		return
	}
	m.completedOrder = append(m.completedOrder, tr.ID)
	for len(m.completedOrder) > m.maxSessionCompleted {
		oldestID := m.completedOrder[0]
		m.completedOrder = m.completedOrder[1:]
		old, exists := m.byID[oldestID]
		if !exists || old.State != StateCompleted {
			continue
		}
		delete(m.live, oldestID)
		delete(m.byID, oldestID)
		delete(m.byKey, Key{Dir: old.Dir, Username: old.Username, VirtPath: old.VirtPath})
	}
}

// Count returns the number of tracked transfers.
func (m *Manager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.byID)
}

// Get returns a snapshot of a transfer by ID from memory.
func (m *Manager) Get(id string) (TransferDTO, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tr, ok := m.byID[id]
	if !ok {
		return TransferDTO{}, false
	}
	return m.snapshotLocked(tr), true
}

// GetByDir returns a transfer snapshot by direction and ID, checking live memory
// first and falling back to persistent storage for evicted completed transfers.
func (m *Manager) GetByDir(ctx context.Context, dir Direction, id string) (TransferDTO, bool, error) {
	m.mu.RLock()
	tr, ok := m.byID[id]
	if ok {
		if tr.Dir != dir {
			m.mu.RUnlock()
			return TransferDTO{}, false, nil
		}
		snap := m.snapshotLocked(tr)
		m.mu.RUnlock()
		return snap, true, nil
	}
	store := m.deps.Store
	m.mu.RUnlock()

	if store == nil {
		return TransferDTO{}, false, nil
	}
	rec, found, err := store.GetTransfer(ctx, id)
	if err != nil || !found || rec.Dir != dir {
		return TransferDTO{}, false, err
	}
	return snapshotFromRecord(rec), true, nil
}

// ListDownloads returns snapshots of all tracked downloads sorted newest first.
func (m *Manager) ListDownloads() []TransferDTO {
	return m.listByDir(DirDownload)
}

// ListUploads returns snapshots of all tracked uploads sorted newest first.
func (m *Manager) ListUploads() []TransferDTO {
	return m.listByDir(DirUpload)
}

func (m *Manager) listByDir(dir Direction) []TransferDTO {
	m.mu.RLock()
	out := make([]TransferDTO, 0)
	for _, tr := range m.byID {
		if tr.Dir == dir {
			out = append(out, m.snapshotLocked(tr))
		}
	}
	m.mu.RUnlock()

	slices.SortFunc(out, func(a, b TransferDTO) int {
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

func (m *Manager) snapshotLocked(tr *Transfer) TransferDTO {
	snap := tr.snapshot()
	if tr.Dir == DirUpload && tr.isQueuedLocally() {
		snap.QueuePos = m.computeQueuePositionLocked(tr)
	}
	return snap
}

func (m *Manager) eventPayloadLocked(tr *Transfer) events.TransferPayload {
	p := tr.eventPayload()
	if tr.Dir == DirUpload && tr.isQueuedLocally() {
		p.QueuePos = m.computeQueuePositionLocked(tr)
	}
	return p
}

// --- Ticks & Checkpointing ---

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
	broker := m.deps.Broker
	hasSubs := broker != nil && broker.SubscriberCount() > 0

	var downloads []events.TransferPayload
	var uploads []events.TransferPayload
	var dlBps, ulBps uint64

	for id, tr := range m.active {
		if tr.State != StateTransferring {
			if tr.SpeedBps.Load() != 0 {
				tr.SpeedBps.Store(0)
			}
			delete(m.active, id)
			continue
		}
		done := tr.BytesDone.Load()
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
				inst := float64(delta) / dt
				var bps uint64
				if prev := tr.SpeedBps.Load(); prev == 0 {
					bps = uint64(inst)
				} else {
					alpha := 1 - math.Exp(-dt/3.0)
					bps = uint64(float64(prev)*(1-alpha) + inst*alpha)
				}
				tr.SpeedBps.Store(bps)
				tr.lastTickBytes = done
				tr.lastTickAt = now
			}
		}
		if hasSubs {
			p := tr.eventPayload()
			if tr.Dir == DirDownload {
				dlBps += p.SpeedBps
				downloads = append(downloads, p)
			} else {
				ulBps += p.SpeedBps
				uploads = append(uploads, p)
			}
		}
	}

	if !hasSubs {
		m.mu.Unlock()
		return
	}

	activeDL, activeUL := m.activeCountsLocked()

	curStats := TransferStats{
		ActiveDownloads: activeDL,
		ActiveUploads:   activeUL,
		DownloadBps:     dlBps,
		UploadBps:       ulBps,
	}
	statsChanged := !m.hasLastTickStats && (activeDL > 0 || activeUL > 0 || dlBps > 0 || ulBps > 0) ||
		(m.hasLastTickStats && curStats != m.lastTickStats)
	if len(downloads) == 0 && len(uploads) == 0 && !statsChanged {
		m.mu.Unlock()
		return
	}
	m.hasLastTickStats = true
	m.lastTickStats = curStats
	dlErr, ulErr := m.erroredCountsLocked()
	m.mu.Unlock()

	if downloads == nil {
		downloads = []events.TransferPayload{}
	}
	if uploads == nil {
		uploads = []events.TransferPayload{}
	}
	broker.Publish(events.TypeTransfersTick, events.TransfersTickPayload{
		Downloads:        downloads,
		Uploads:          uploads,
		DownloadBps:      dlBps,
		UploadBps:        ulBps,
		ActiveDownloads:  activeDL,
		ActiveUploads:    activeUL,
		ErroredDownloads: dlErr,
		ErroredUploads:   ulErr,
	})
}

func (m *Manager) checkpointAll(ctx context.Context) error {
	if m.deps.Store == nil {
		return nil
	}

	m.mu.RLock()
	var records []PersistenceRecord
	now := time.Now()
	for _, tr := range m.active {
		if tr.State == StateTransferring {
			rec := tr.persistenceRecord()
			rec.UpdatedAt = now
			records = append(records, rec)
		}
	}
	m.mu.RUnlock()

	if len(records) == 0 {
		return nil
	}
	m.persistMu.Lock()
	err := m.deps.Store.UpdateTransferCheckpoints(ctx, records)
	m.persistMu.Unlock()
	return err
}

func (m *Manager) publishState(payload events.TransferPayload) {
	if m.deps.Broker == nil {
		return
	}
	m.deps.Broker.Publish(events.TypeTransferState, payload)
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

const transferBufferSize = 128 * 1024

// idleConn wraps a net.Conn so every Read/Write enforces a bounded idle deadline
// and never clears deadlines inside transfer or handshake loops.
type idleConn struct {
	c       net.Conn
	timeout time.Duration
}

func (ic idleConn) Read(p []byte) (int, error) {
	if ic.timeout > 0 {
		_ = ic.c.SetReadDeadline(time.Now().Add(ic.timeout))
	}
	return ic.c.Read(p)
}

func (ic idleConn) Write(p []byte) (int, error) {
	if ic.timeout > 0 {
		_ = ic.c.SetWriteDeadline(time.Now().Add(ic.timeout))
	}
	return ic.c.Write(p)
}

func (ic idleConn) refreshRead(last *time.Time, refreshEvery time.Duration) {
	if ic.timeout <= 0 {
		return
	}
	now := time.Now()
	if last.IsZero() || now.Sub(*last) >= refreshEvery {
		_ = ic.c.SetReadDeadline(now.Add(ic.timeout))
		*last = now
	}
}

func (ic idleConn) refreshWrite(last *time.Time, refreshEvery time.Duration) {
	if ic.timeout <= 0 {
		return
	}
	now := time.Now()
	if last.IsZero() || now.Sub(*last) >= refreshEvery {
		_ = ic.c.SetWriteDeadline(now.Add(ic.timeout))
		*last = now
	}
}

// streamIdleConn enforces an idle read/write timeout across streaming chunks while
// throttling deadline timer updates through idleConn to at most once per refreshEvery.
type streamIdleConn struct {
	ic           idleConn
	refreshEvery time.Duration
	lastRead     time.Time
	lastWrite    time.Time
}

func newStreamIdleConn(c net.Conn, timeout time.Duration) *streamIdleConn {
	var refreshEvery time.Duration
	if timeout > 0 {
		refreshEvery = min(timeout/4, time.Second)
	}
	return &streamIdleConn{
		ic:           idleConn{c: c, timeout: timeout},
		refreshEvery: refreshEvery,
	}
}

func (sc *streamIdleConn) refreshRead() {
	sc.ic.refreshRead(&sc.lastRead, sc.refreshEvery)
}

func (sc *streamIdleConn) refreshWrite() {
	sc.ic.refreshWrite(&sc.lastWrite, sc.refreshEvery)
}

func (sc *streamIdleConn) Read(p []byte) (int, error) {
	sc.refreshRead()
	return sc.ic.c.Read(p)
}

func (sc *streamIdleConn) Write(p []byte) (int, error) {
	sc.refreshWrite()
	return sc.ic.c.Write(p)
}

func unwrapNetConn(c net.Conn) net.Conn {
	for c != nil {
		u, ok := c.(interface{ NetConn() net.Conn })
		if !ok {
			return c
		}
		c = u.NetConn()
	}
	return c
}

// completeIfExact verifies exact byte-count completion before transitioning to StateCompleted.
func completeIfExact(done, total uint64) error {
	if total > 0 && done < total {
		return io.ErrUnexpectedEOF
	}
	return nil
}
