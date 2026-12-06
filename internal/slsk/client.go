package slsk

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ConnType identifies a Soulseek peer connection role.
type ConnType string

const (
	ConnPeer    ConnType = "P"
	ConnFile    ConnType = "F"
	ConnDistrib ConnType = "D"
)

// ConnState represents the daemon's Soulseek server connection state machine.
type ConnState uint8

const (
	StateDisconnected ConnState = iota
	StateConnecting
	StateHandshaking
	StateOnline
	StateReconnecting
	StateAuthFailed
	StateShuttingDown
)

// String returns a human-readable state name.
func (s ConnState) String() string {
	switch s {
	case StateDisconnected:
		return "disconnected"
	case StateConnecting:
		return "connecting"
	case StateHandshaking:
		return "handshaking"
	case StateOnline:
		return "online"
	case StateReconnecting:
		return "reconnecting"
	case StateAuthFailed:
		return "auth_failed"
	case StateShuttingDown:
		return "shutting_down"
	default:
		return "unknown"
	}
}

var (
	// ErrNotConnected indicates no active authenticated server connection.
	ErrNotConnected = errors.New("slsk: not connected to server")
	// ErrUserOffline indicates the server reported 0.0.0.0 for the target user.
	ErrUserOffline = errors.New("slsk: user is offline")
	// ErrPeerConnectFailed indicates both direct and indirect peer connection attempts failed.
	ErrPeerConnectFailed = errors.New("slsk: failed to connect to peer")
	// ErrShuttingDown indicates NetManager is shutting down.
	ErrShuttingDown = errors.New("slsk: shutting down")
)

// PeerSender sends peer ("P") wire messages to a remote user.
type PeerSender interface {
	SendPeer(ctx context.Context, username string, msg PeerMessage) error
}

// ServerSender sends server ("S") wire messages to the Soulseek server.
type ServerSender interface {
	SendServer(ctx context.Context, msg ServerMessage) error
}

// FileDialer opens outbound file ("F") connections to a remote user.
type FileDialer interface {
	DialFile(ctx context.Context, username string, transferToken uint32) (net.Conn, error)
}

// PeerConn represents an active control connection to a Soulseek peer.
type PeerConn struct {
	Username string
	Addr     netip.AddrPort
	Conn     net.Conn
	Outbound chan []byte
	Closed   chan struct{}
}

// Config configures NetManager networking, timeouts, and credentials.
type Config struct {
	ServerAddr            string
	Username              string
	Password              string
	ListenAddr            string // e.g. ":12234" or "127.0.0.1:0"
	MajorVersion          uint32
	MinorVersion          uint32
	DialTimeout           time.Duration
	IndirectTimeout       time.Duration
	PeerIdleTimeout       time.Duration
	PeerGhostTimeout      time.Duration
	UserAddrTTL           time.Duration
	ReconnectMinBackoff   time.Duration
	ReconnectJitter       time.Duration
	ReconnectMaxBackoff   time.Duration
	MaxPeers              int
	MaxBrowseFrameBytes   uint32
	MaxUserInfoFrameBytes uint32
	MaxDecompressedBytes  int64
	LargeMsgReadTimeout   time.Duration
	StrictResponseFilter  bool
	Logger                *slog.Logger
}

func (c *Config) setDefaults() {
	if c.ServerAddr == "" {
		c.ServerAddr = "server.slsknet.org:2242"
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":12234"
	}
	// MajorVersion 177 is allocated for experimental third-party Soulseek clients.
	if c.MajorVersion == 0 {
		c.MajorVersion = 177
	}
	if c.MinorVersion == 0 {
		c.MinorVersion = 24340
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = 5 * time.Second
	}
	if c.IndirectTimeout <= 0 {
		c.IndirectTimeout = 20 * time.Second
	}
	if c.PeerIdleTimeout <= 0 {
		c.PeerIdleTimeout = 60 * time.Second
	}
	if c.PeerGhostTimeout <= 0 {
		c.PeerGhostTimeout = 10 * time.Second
	}
	if c.UserAddrTTL <= 0 {
		c.UserAddrTTL = 30 * time.Minute
	}
	if c.ReconnectMinBackoff <= 0 {
		c.ReconnectMinBackoff = 5 * time.Second
	}
	if c.ReconnectJitter < 0 {
		c.ReconnectJitter = 0
	} else if c.ReconnectJitter == 0 {
		c.ReconnectJitter = 10 * time.Second
	}
	if c.ReconnectMaxBackoff <= 0 {
		c.ReconnectMaxBackoff = 300 * time.Second
	}
	if c.MaxPeers <= 0 {
		c.MaxPeers = 512
	}
	if c.MaxBrowseFrameBytes == 0 {
		c.MaxBrowseFrameBytes = 64 << 20
	}
	if c.MaxUserInfoFrameBytes == 0 {
		c.MaxUserInfoFrameBytes = 16 << 20
	}
	if c.MaxDecompressedBytes <= 0 {
		c.MaxDecompressedBytes = MaxDecompressedSize
	}
	if c.LargeMsgReadTimeout <= 0 {
		c.LargeMsgReadTimeout = 60 * time.Second
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Handlers receives decoded protocol events and connection callbacks.
// All fields are optional; nil callbacks are ignored.
type Handlers struct {
	// Server & connection lifecycle.
	OnStateChange func(state ConnState, err error)
	OnLogin       func(msg *Login)
	OnRelogged    func()

	// Inbound/outbound search, shares, and browse.
	OnFileSearchRequest      func(ctx context.Context, source MessageType, username string, token uint32, query string)
	OnFileSearchResponse     func(username string, msg *FileSearchResponse)
	OnSharedFileListRequest  func(ctx context.Context, username string, addr netip.AddrPort) (*SharedFileListResponse, error)
	OnSharedFileListResponse func(username string, msg *SharedFileListResponse)
	OnSharedFileListStream   func(username string) (sink BrowseStreamSink, onProgress func(int64), complete func(err error))
	OnSharedFileListError    func(username string, err error)
	OnFolderContentsRequest  func(ctx context.Context, username string, addr netip.AddrPort, msg *FolderContentsRequest) (*FolderContentsResponse, error)
	OnFolderContentsResponse func(username string, msg *FolderContentsResponse)
	OnExcludedSearchPhrases  func(phrases []string)
	OnWishlistInterval       func(seconds uint32)

	// Transfers & user profile.
	OnQueueUpload          func(username string, addr netip.AddrPort, msg *QueueUpload)
	OnPlaceInQueueRequest  func(username string, msg *PlaceInQueueRequest)
	OnPlaceInQueueResponse func(username string, msg *PlaceInQueueResponse)
	OnTransferRequest      func(username string, msg *TransferRequest)
	OnTransferResponse     func(username string, msg *TransferResponse)
	OnUploadFailed         func(username string, msg *UploadFailed)
	OnUploadDenied         func(username string, msg *UploadDenied)
	OnUserInfoRequest      func(username string, addr netip.AddrPort) (*UserInfoResponse, error)
	OnUserInfoResponse     func(username string, msg *UserInfoResponse)
	OnIncomingFileConn     func(username string, token uint32, conn net.Conn)

	// Chatrooms, private messages, and user status/stats.
	OnSayChatroom       func(msg *SayChatroom)
	OnGlobalRoomMessage func(msg *GlobalRoomMessage)
	OnJoinRoom          func(msg *JoinRoom)
	OnLeaveRoom         func(room string)
	OnUserJoinedRoom    func(msg *UserJoinedRoom)
	OnUserLeftRoom      func(msg *UserLeftRoom)
	OnRoomList          func(msg *RoomList)
	OnRoomTickers       func(msg *RoomTickers)
	OnRoomTickerAdded   func(msg *RoomTickerAdded)
	OnRoomTickerRemoved func(msg *RoomTickerRemoved)
	OnCantCreateRoom    func(room string)
	OnRoomMembers       func(msg *RoomMembers)
	OnRoomOperators     func(msg *RoomOperators)
	OnPrivateMessage    func(msg *MessageUser)
	OnUserStatus        func(msg *GetUserStatus)
	OnUserStats         func(msg *GetUserStats)
	OnWatchUser         func(msg *WatchUser)
	OnPrivilegedUsers   func(usernames []string)
	OnAdminMessage      func(message string)
	OnServerMessage     func(msg ServerMessage)
}

// Stats reports live NetManager connection counts and distributed tree state.
type Stats struct {
	State              ConnState
	ListenPort         uint16
	ActivePeers        int
	DistribChildren    int
	DistribBranchLevel int32
	DistribBranchRoot  string
	HasDistribParent   bool
	IsServerParent     bool
}

type cachedAddr struct {
	addr      netip.AddrPort
	offline   bool
	updatedAt time.Time
}

type addrResult struct {
	addr    netip.AddrPort
	offline bool
	err     error
}

// NetManager manages the Soulseek server connection, listener socket, "P" peer pool,
// direct + indirect ("PierceFireWall") handshakes, "F" file handshakes, and "D" distrib tree.
type NetManager struct {
	cfg      Config
	handlers Handlers
	log      *slog.Logger

	tokenSeq atomic.Uint32

	// Lifecycle
	runMu    sync.Mutex
	started  bool
	closing  bool
	runCtx   context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	listener net.Listener

	// Server connection state
	stateMu    sync.RWMutex
	state      ConnState
	listenPort uint16
	localIP    netip.Addr
	serverConn *serverConn

	// Address cache & pending GetPeerAddress lookups
	addrMu      sync.Mutex
	userAddrs   map[string]cachedAddr
	pendingAddr map[string][]chan addrResult

	// Peer pool & indirect waiters & response allow-lists
	peerMu              sync.Mutex
	peers               map[string]*peerConn
	secondaryPeers      map[*peerConn]struct{}
	inflightDials       map[string]*inflightPeerDial
	pendingIndirect     map[uint32]*indirectWaiter
	latePeerTokens      map[uint32]latePeerToken
	allowedBrowse       map[string]time.Time
	allowedUserInfo     map[string]time.Time
	allowedFolders      map[string]time.Time
	allowedFolderTokens map[folderTokenKey]time.Time
	allowedSearchTokens map[uint32]struct{}

	// Distributed overlay
	distribMu         sync.Mutex
	distribParent     *distribConn
	isServerParent    bool
	branchLevel       int32
	branchRoot        string
	potentialParents  map[string]*parentCandidateState
	distribChildren   map[string]*distribConn
	distribMinSpeed   uint32
	distribSpeedRatio uint32
	maxDistribChild   int
	uploadSpeed       uint32
}

// NewNetManager creates a NetManager with the provided config and callbacks.
func NewNetManager(cfg Config, handlers Handlers) *NetManager {
	cfg.setDefaults()
	nm := &NetManager{
		cfg:                 cfg,
		handlers:            handlers,
		log:                 cfg.Logger,
		userAddrs:           make(map[string]cachedAddr),
		pendingAddr:         make(map[string][]chan addrResult),
		peers:               make(map[string]*peerConn),
		secondaryPeers:      make(map[*peerConn]struct{}),
		inflightDials:       make(map[string]*inflightPeerDial),
		pendingIndirect:     make(map[uint32]*indirectWaiter),
		latePeerTokens:      make(map[uint32]latePeerToken),
		allowedBrowse:       make(map[string]time.Time),
		allowedUserInfo:     make(map[string]time.Time),
		allowedFolders:      make(map[string]time.Time),
		allowedFolderTokens: make(map[folderTokenKey]time.Time),
		allowedSearchTokens: make(map[uint32]struct{}),
		potentialParents:    make(map[string]*parentCandidateState),
		distribChildren:     make(map[string]*distribConn),
		distribSpeedRatio:   1,
	}
	// Seed token generator in a wide range to avoid collisions across restarts.
	nm.tokenSeq.Store(rand.Uint32N(0x7fffffff / 1000))
	return nm
}

// NextToken returns a monotonically increasing non-zero protocol token.
func (m *NetManager) NextToken() uint32 {
	for {
		v := m.tokenSeq.Add(1)
		if v != 0 {
			return v
		}
	}
}

// Start binds the peer listening socket and begins the server connection/reconnect loop.
func (m *NetManager) Start(ctx context.Context) error {
	m.runMu.Lock()
	if m.started || m.closing {
		m.runMu.Unlock()
		return errors.New("slsk: NetManager already started")
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", m.cfg.ListenAddr)
	if err != nil {
		m.runMu.Unlock()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	m.listener = ln
	m.runCtx = runCtx
	m.cancel = cancel
	m.started = true

	var listenPort uint16
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		listenPort = uint16(ta.Port)
		if addr, ok := netip.AddrFromSlice(ta.IP); ok {
			m.stateMu.Lock()
			m.localIP = addr.Unmap()
			m.stateMu.Unlock()
		}
	}
	m.stateMu.Lock()
	m.listenPort = listenPort
	m.stateMu.Unlock()
	m.wg.Go(func() { m.acceptLoop(runCtx, ln) })
	m.wg.Go(func() { m.peerReapLoop(runCtx) })
	m.wg.Go(func() { m.serverLoop(runCtx) })
	m.runMu.Unlock()

	m.log.Debug("slsk: NetManager started", "listen_addr", ln.Addr().String(), "server", m.cfg.ServerAddr)
	return nil
}

// Close shuts down the listener, server connection, and all peer/distributed sockets.
func (m *NetManager) Close() error {
	m.runMu.Lock()
	if !m.started || m.closing {
		m.runMu.Unlock()
		return nil
	}
	cancel := m.cancel
	ln := m.listener
	m.started = false
	m.closing = true
	m.runCtx = nil
	m.runMu.Unlock()

	m.setState(StateShuttingDown, nil)
	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	m.closeAllConnections()
	m.wg.Wait()

	m.runMu.Lock()
	m.closing = false
	m.runMu.Unlock()

	m.setState(StateDisconnected, nil)
	return nil
}

// State returns the current server connection state.
func (m *NetManager) State() ConnState {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.state
}

// ListenPort returns the bound TCP listening port for incoming peer connections.
func (m *NetManager) ListenPort() uint16 {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.listenPort
}

// Username returns the configured Soulseek username.
func (m *NetManager) Username() string {
	return m.cfg.Username
}

func (m *NetManager) managerContext() context.Context {
	m.runMu.Lock()
	ctx := m.runCtx
	m.runMu.Unlock()
	return ctx
}

func (m *NetManager) spawnWG(fn func(context.Context)) bool {
	m.runMu.Lock()
	if !m.started || m.closing || m.runCtx == nil || m.runCtx.Err() != nil {
		m.runMu.Unlock()
		return false
	}
	ctx := m.runCtx
	m.wg.Go(func() { fn(ctx) })
	m.runMu.Unlock()
	return true
}

// Stats returns a snapshot of current NetManager metrics.
func (m *NetManager) Stats() Stats {
	m.stateMu.RLock()
	st := m.state
	lp := m.listenPort
	m.stateMu.RUnlock()

	m.peerMu.Lock()
	nPeers := len(m.peers) + len(m.secondaryPeers)
	m.peerMu.Unlock()

	m.distribMu.Lock()
	nChild := len(m.distribChildren)
	bl := m.branchLevel
	br := m.branchRoot
	hasParent := m.distribParent != nil
	isSrvParent := m.isServerParent
	m.distribMu.Unlock()

	return Stats{
		State:              st,
		ListenPort:         lp,
		ActivePeers:        nPeers,
		DistribChildren:    nChild,
		DistribBranchLevel: bl,
		DistribBranchRoot:  br,
		HasDistribParent:   hasParent,
		IsServerParent:     isSrvParent,
	}
}

// ExpectBrowse marks a SharedFileListResponse from username as expected when StrictResponseFilter is true.
func (m *NetManager) ExpectBrowse(username string) {
	m.peerMu.Lock()
	m.allowedBrowse[username] = time.Now().Add(5 * time.Minute)
	m.peerMu.Unlock()
}

// ExpectUserInfo marks a UserInfoResponse from username as expected when StrictResponseFilter is true.
func (m *NetManager) ExpectUserInfo(username string) {
	m.peerMu.Lock()
	m.allowedUserInfo[username] = time.Now().Add(2 * time.Minute)
	m.peerMu.Unlock()
}

type folderTokenKey struct {
	username string
	token    uint32
}

// NormalizeFolderKey canonicalizes a Soulseek virtual folder path for resilient matching.
func NormalizeFolderKey(folderPath string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(folderPath), "/", `\`)
	norm = strings.TrimRight(norm, `\`)
	return strings.ToLower(norm)
}

// ExpectFolderContents marks a FolderContentsResponse for (username, folderPath) as expected.
func (m *NetManager) ExpectFolderContents(username, folderPath string) {
	m.ExpectFolderContentsToken(username, 0, folderPath)
}

// ExpectFolderContentsToken marks a FolderContentsResponse matching folderPath or token as expected.
func (m *NetManager) ExpectFolderContentsToken(username string, token uint32, folderPath string) {
	exp := time.Now().Add(2 * time.Minute)
	m.peerMu.Lock()
	if folderPath != "" {
		m.allowedFolders[username+"\x00"+NormalizeFolderKey(folderPath)] = exp
	}
	if token != 0 {
		m.allowedFolderTokens[folderTokenKey{username: username, token: token}] = exp
	}
	m.peerMu.Unlock()
}

// RegisterSearchToken marks an outbound search token as active.
func (m *NetManager) RegisterSearchToken(token uint32) {
	m.peerMu.Lock()
	m.allowedSearchTokens[token] = struct{}{}
	m.peerMu.Unlock()
}

// UnregisterSearchToken removes an active outbound search token.
func (m *NetManager) UnregisterSearchToken(token uint32) {
	m.peerMu.Lock()
	delete(m.allowedSearchTokens, token)
	m.peerMu.Unlock()
}

func (m *NetManager) setState(state ConnState, err error) {
	m.stateMu.Lock()
	changed := m.state != state || err != nil
	m.state = state
	m.stateMu.Unlock()

	if changed && m.handlers.OnStateChange != nil {
		m.handlers.OnStateChange(state, err)
	}
}
