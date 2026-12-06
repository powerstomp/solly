// Package transfers manages download and upload queues, file streaming, and transfer state.
package transfers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"time"

	"github.com/powerstomp/sovlseek/internal/dlpath"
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

// RootedShareOpener opens shared upload files confined within their ShareRoot via os.Root.
type RootedShareOpener interface {
	OpenUpload(username, virtPath string, isBuddy bool) (*os.File, uint64, string, bool)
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
	UpdateTransferCheckpoints(ctx context.Context, cps []PersistenceRecord) error
	DeleteTransfer(ctx context.Context, id string) error
	ListTransfers(ctx context.Context) ([]PersistenceRecord, error)
}

// HistoryQuery configures filtered/paginated transfer history reads.
type HistoryQuery struct {
	State     *State
	UserQuery string
	Grouped   bool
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
	Items      []Snapshot          `json:"items"`
	Total      int                 `json:"total"`
	TotalUsers int                 `json:"total_users"`
	Counts     TransferStateCounts `json:"counts"`
}

// TransferStats holds lightweight live transfer counts and aggregate throughput.
type TransferStats struct {
	ActiveDownloads int
	ActiveUploads   int
	DownloadBps     uint64
	UploadBps       uint64
}

// TransferHistoryStore extends TransferStore with cold SQLite querying and targeted deletes.
type TransferHistoryStore interface {
	TransferStore
	ListActiveTransfers(ctx context.Context) ([]PersistenceRecord, error)
	QueryTransfersPage(ctx context.Context, dir Direction, q HistoryQuery) ([]PersistenceRecord, int, int, TransferStateCounts, error)
	DeleteTransferByDir(ctx context.Context, dir Direction, id string) (bool, error)
	DeleteTransfersFiltered(ctx context.Context, dir Direction, states []State, userQuery string) error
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
	Shares              ShareResolver
	Policy              PeerPolicy
	Store               TransferStore
	OnDownloadLifecycle func(ctx context.Context, stage, username, virtPath string)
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
	dlTmpl  *template.Template
	deps    Dependencies
	byID    map[string]*Transfer
	byKey   map[Key]*Transfer
	byToken map[peerTokenKey]*Transfer
	active  map[string]*Transfer // transferring transfers only (O(active) ticks/checkpoints)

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
		maxSessionCompleted: defaultMaxSessionCompleted,
		uploadActive:        make(map[string]*Transfer),
		nextToken:           1,
		online:              true,
		dlLimiter:           NewRateLimiter(cfg.DownloadLimitKBps * 1024),
		ulLimiter:           NewRateLimiter(cfg.UploadLimitKBps * 1024),
		baseCtx:             baseCtx,
		baseCancel:          baseCancel,
		privilegedSet:       make(map[string]struct{}),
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
	if m.cfg.TransferIdleTimeout <= 0 {
		m.cfg.TransferIdleTimeout = 60 * time.Second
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
	if m.cfg.DownloadPathTemplate == "" {
		m.cfg.DownloadPathTemplate = dlpath.DefaultTemplate
	}
	if parsed, err := dlpath.ParseTemplate(m.cfg.DownloadPathTemplate); err == nil {
		m.dlTmpl = parsed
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
	if cfg.TransferIdleTimeout <= 0 {
		cfg.TransferIdleTimeout = m.cfg.TransferIdleTimeout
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
	if cfg.DownloadPathTemplate == "" {
		cfg.DownloadPathTemplate = dlpath.DefaultTemplate
	}
	if parsed, err := dlpath.ParseTemplate(cfg.DownloadPathTemplate); err == nil {
		m.dlTmpl = parsed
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
			if t.State == StateQueued || t.State == StateTransferring {
				toPause = append(toPause, t)
			}
		}
		m.mu.Unlock()
		for _, t := range toPause {
			m.pauseTransferLockedCall(ctx, t, "offline")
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
			case t.Dir == DirDownload && t.State == StateQueued && t.Token == 0:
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

// Restore loads persisted active/recoverable transfers from TransferStore on startup.
// Completed history remains cold on disk when TransferHistoryStore is available.
func (m *Manager) Restore(ctx context.Context) error {
	if m.deps.Store == nil {
		return nil
	}
	var (
		records []PersistenceRecord
		err     error
	)
	if hs, ok := m.deps.Store.(TransferHistoryStore); ok {
		records, err = hs.ListActiveTransfers(ctx)
	} else {
		records, err = m.deps.Store.ListTransfers(ctx)
	}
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
		var incPath string
		if rec.Dir == DirDownload {
			incPath = m.buildIncompletePath(rec.Username, rec.VirtPath)
		}
		tr := &Transfer{
			ID:             rec.ID,
			Dir:            rec.Dir,
			State:          state,
			Username:       rec.Username,
			VirtPath:       rec.VirtPath,
			LocalPath:      rec.LocalPath,
			Size:           rec.Size,
			Err:            rec.Err,
			CreatedAt:      rec.CreatedAt,
			UpdatedAt:      rec.UpdatedAt,
			seq:            m.nextSeq,
			incompletePath: incPath,
		}
		tr.BytesDone.Store(rec.BytesDone)
		m.byID[tr.ID] = tr
		m.byKey[key] = tr
		if tr.State == StateTransferring {
			m.active[tr.ID] = tr
		}
	}
	return nil
}

// Stats returns live active/queued counts and aggregate download/upload speeds in O(active + live).
func (m *Manager) Stats() TransferStats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.statsLocked()
}

func (m *Manager) statsLocked() TransferStats {
	dl, ul := m.activeCountsLocked()
	st := TransferStats{
		ActiveDownloads: dl,
		ActiveUploads:   ul,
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

func (m *Manager) activeCountsLocked() (dl, ul int) {
	for _, tr := range m.byID {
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

	if hs, ok := m.deps.Store.(TransferHistoryStore); ok {
		recs, total, totalUsers, counts, err := hs.QueryTransfersPage(ctx, dir, q)
		if err != nil {
			return HistoryPage{}, err
		}
		items := make([]Snapshot, len(recs))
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

	return m.queryMemoryByDir(dir, q), nil
}

func (m *Manager) queryMemoryByDir(dir Direction, q HistoryQuery) HistoryPage {
	userNeedle := strings.ToLower(strings.TrimSpace(q.UserQuery))
	all := m.listByDir(dir)

	var counts TransferStateCounts
	var filtered []Snapshot
	for _, s := range all {
		if userNeedle != "" && !strings.Contains(strings.ToLower(s.Username), userNeedle) {
			continue
		}
		counts.All++
		switch s.State {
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
		if q.State != nil && s.State != *q.State {
			continue
		}
		filtered = append(filtered, s)
	}

	slices.SortFunc(filtered, func(a, b Snapshot) int {
		if pa, pb := transferStatePriority(a.State), transferStatePriority(b.State); pa != pb {
			return cmp.Compare(pb, pa)
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			if a.UpdatedAt.After(b.UpdatedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	total := len(filtered)
	if !q.Grouped {
		if q.Offset >= total {
			return HistoryPage{Items: []Snapshot{}, Total: total, Counts: counts}
		}
		end := min(q.Offset+q.Limit, total)
		return HistoryPage{
			Items:  slices.Clone(filtered[q.Offset:end]),
			Total:  total,
			Counts: counts,
		}
	}

	type userBucket struct {
		username   string
		maxPrio    int
		maxUpdated time.Time
		items      []Snapshot
	}
	byUser := make(map[string]*userBucket)
	var buckets []*userBucket
	for _, s := range filtered {
		ub, ok := byUser[s.Username]
		if !ok {
			ub = &userBucket{username: s.Username, maxUpdated: s.UpdatedAt}
			byUser[s.Username] = ub
			buckets = append(buckets, ub)
		}
		if p := transferStatePriority(s.State); p > ub.maxPrio {
			ub.maxPrio = p
		}
		if s.UpdatedAt.After(ub.maxUpdated) {
			ub.maxUpdated = s.UpdatedAt
		}
		ub.items = append(ub.items, s)
	}

	slices.SortFunc(buckets, func(a, b *userBucket) int {
		if a.maxPrio != b.maxPrio {
			return cmp.Compare(b.maxPrio, a.maxPrio)
		}
		if !a.maxUpdated.Equal(b.maxUpdated) {
			if a.maxUpdated.After(b.maxUpdated) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.username, b.username)
	})

	totalUsers := len(buckets)
	if q.Offset >= totalUsers {
		return HistoryPage{Items: []Snapshot{}, Total: total, TotalUsers: totalUsers, Counts: counts}
	}
	end := min(q.Offset+q.Limit, totalUsers)
	items := make([]Snapshot, 0)
	for _, ub := range buckets[q.Offset:end] {
		items = append(items, ub.items...)
	}
	return HistoryPage{
		Items:      items,
		Total:      total,
		TotalUsers: totalUsers,
		Counts:     counts,
	}
}

func transferStatePriority(st State) int {
	switch st {
	case StateTransferring:
		return 3
	case StateQueued:
		return 2
	case StatePaused, StateErrored:
		return 1
	default:
		return 0
	}
}

func snapshotFromRecord(r PersistenceRecord) Snapshot {
	return Snapshot{
		ID:        r.ID,
		Dir:       r.Dir,
		Direction: r.Dir.String(),
		State:     r.State,
		StateName: r.State.String(),
		Username:  r.Username,
		VirtPath:  r.VirtPath,
		LocalPath: r.LocalPath,
		Size:      r.Size,
		BytesDone: r.BytesDone,
		Err:       r.Err,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func (m *Manager) recordCompletedLocked(tr *Transfer) {
	if _, ok := m.deps.Store.(TransferHistoryStore); !ok || m.maxSessionCompleted <= 0 {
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

// Get returns a snapshot of a transfer by ID.
func (m *Manager) Get(id string) (Snapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tr, ok := m.byID[id]
	if !ok {
		return Snapshot{}, false
	}
	return m.snapshotLocked(tr), true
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
			out = append(out, m.snapshotLocked(tr))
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

func (m *Manager) snapshotLocked(tr *Transfer) Snapshot {
	snap := tr.snapshot()
	if tr.Dir == DirUpload && tr.State == StateQueued && tr.Token == 0 {
		snap.QueuePos = m.computeQueuePositionLocked(tr)
	}
	return snap
}

func (m *Manager) eventPayloadLocked(tr *Transfer) events.TransferPayload {
	p := tr.eventPayload()
	if tr.Dir == DirUpload && tr.State == StateQueued && tr.Token == 0 {
		p.QueuePos = m.computeQueuePositionLocked(tr)
	}
	return p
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
				bps := uint64(float64(delta) / dt)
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
	m.mu.Unlock()

	if downloads == nil {
		downloads = []events.TransferPayload{}
	}
	if uploads == nil {
		uploads = []events.TransferPayload{}
	}
	broker.Publish(events.TypeTransfersTick, events.TransfersTickPayload{
		Downloads:       downloads,
		Uploads:         uploads,
		DownloadBps:     dlBps,
		UploadBps:       ulBps,
		ActiveDownloads: activeDL,
		ActiveUploads:   activeUL,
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
	return m.deps.Store.UpdateTransferCheckpoints(ctx, records)
}

func (m *Manager) persistUpsertRecord(ctx context.Context, rec PersistenceRecord) {
	if m.deps.Store == nil {
		return
	}
	_ = m.deps.Store.UpsertTransfer(ctx, rec)
}

func (m *Manager) persistStateRecord(ctx context.Context, rec PersistenceRecord) {
	if m.deps.Store == nil {
		return
	}
	_ = m.deps.Store.UpdateTransferProgress(ctx, rec.ID, rec.State, rec.BytesDone, rec.Err, rec.UpdatedAt)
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
