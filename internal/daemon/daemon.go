package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/powerstomp/solly/internal/api"
	"github.com/powerstomp/solly/internal/browse"
	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/shares"
	"github.com/powerstomp/solly/internal/slsk"
	"github.com/powerstomp/solly/internal/store"
	"github.com/powerstomp/solly/internal/transfers"
	webui "github.com/powerstomp/solly/web"
)

const (
	searchEvalWorkers        = 4
	searchEvalQueueSize      = 1024
	searchSendWorkers        = 64
	searchSendQueueSize      = 1024
	searchReplyTimeout       = 5 * time.Second
	maxUserInfoPictureBytes  = 8 << 20
	wishlistSessionPrefix    = "wishlist-"
	maxPersistedWishlistHits = 2500
)

type searchEvalTask struct {
	nm       *slsk.NetManager
	source   slsk.MessageType
	username string
	token    uint32
	query    string
}

type searchSendTask struct {
	nm         *slsk.NetManager
	source     slsk.MessageType
	username   string
	token      uint32
	query      string
	resp       *slsk.FileSearchResponse
	enqueuedAt time.Time
}

type searchEvalConfig struct {
	enabled           bool
	revealBuddyShares bool
	maxResults        int
	minSearchChars    int
	username          string
}

type Daemon struct {
	log         *slog.Logger
	cfgPath     string
	enableDebug bool

	cfgMu sync.RWMutex
	cfg   config.Config

	ownPicMu      sync.RWMutex
	ownPicPath    string
	ownPicModTime time.Time
	ownPicData    []byte
	ownPicCT      string

	db          *store.DB
	cacheDB     *store.DB
	broker      *events.Broker
	sharesStore *shares.Store
	scanner     *shares.Scanner
	searchMgr   *search.Manager
	browseMgr   *browse.Manager
	transferMgr *transfers.Manager
	policy      *peerPolicyCache

	sharesMu           sync.Mutex
	sharesScanning     bool
	lastScanAt         time.Time
	lastScanDurationMs int64
	lastScanErr        string
	browseMu           sync.Mutex
	browseCache        atomic.Pointer[browseCache]

	net      *netController
	rooms    *roomState
	peers    *peerCache
	wishlist *wishlistRunner
	bg       bgGroup

	excludedPhrases atomic.Pointer[[]string]
	searchEvalCh    chan searchEvalTask
	searchSendCh    chan searchSendTask
	inboundStats    inboundSearchStats
	autoBuddyMu     sync.Mutex
}

type inboundSearchStats struct {
	queriesTotal atomic.Uint64
	repliesTotal atomic.Uint64
	droppedTotal atomic.Uint64
	skippedTotal atomic.Uint64
	buckets      [5]atomic.Uint64 // packed (epochSec << 32) | count
}

func (s *inboundSearchStats) recordQuery(nowSec int64) {
	s.queriesTotal.Add(1)
	if nowSec <= 0 {
		return
	}
	slot := &s.buckets[nowSec%5]
	secKey := uint64(nowSec)
	for {
		cur := slot.Load()
		if cur>>32 == secKey {
			if slot.CompareAndSwap(cur, cur+1) {
				return
			}
			continue
		}
		if slot.CompareAndSwap(cur, (secKey<<32)|1) {
			return
		}
	}
}

func (s *inboundSearchStats) ratePerSec(nowSec int64) float64 {
	if nowSec <= 0 {
		return 0
	}
	minSec := nowSec - 4
	var total uint64
	for i := range s.buckets {
		v := s.buckets[i].Load()
		sec := int64(v >> 32)
		if sec >= minSec && sec <= nowSec {
			total += v & 0xffffffff
		}
	}
	return float64(total) / 5.0
}

func New(ctx context.Context, logger *slog.Logger, cfgPath string, cfg config.Config) (*Daemon, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return nil, fmt.Errorf("create data_dir: %w", err)
	}
	if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
		return nil, fmt.Errorf("create download_dir: %w", err)
	}
	if err := os.MkdirAll(cfg.IncompleteDir, 0o755); err != nil {
		return nil, fmt.Errorf("create incomplete_dir: %w", err)
	}

	dbPath := filepath.Join(cfg.DataDir, "solly.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}

	cachePath := filepath.Join(cfg.DataDir, "cache.db")
	cacheDB, err := store.OpenCache(ctx, cachePath)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open metadata cache store: %w", err)
	}

	broker := events.NewBroker()
	policy := newPeerPolicyCache()
	peers, err := db.ListPeers(ctx)
	if err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		broker.Close()
		return nil, fmt.Errorf("load peers: %w", err)
	}
	policy.LoadFromRecords(peers)

	sharesStore := shares.NewStore()
	scanner := shares.NewScanner(metaCacheAdapter{db: cacheDB}, metaParserAdapter{})
	browseMgr := browse.NewManagerWithConfig(browse.ManagerConfig{
		MaxTrees: 8,
		MaxBytes: 256 << 20,
		IdleTTL:  20 * time.Minute,
	})

	d := &Daemon{
		log:          logger,
		cfgPath:      cfgPath,
		cfg:          cfg.Clone(),
		db:           db,
		cacheDB:      cacheDB,
		broker:       broker,
		sharesStore:  sharesStore,
		scanner:      scanner,
		browseMgr:    browseMgr,
		policy:       policy,
		net:          &netController{},
		rooms:        newRoomState(),
		peers:        newPeerCache(),
		searchEvalCh: make(chan searchEvalTask, searchEvalQueueSize),
		searchSendCh: make(chan searchSendTask, searchSendQueueSize),
	}
	d.searchMgr = search.NewManagerWithOptions(search.ManagerOptions{
		Publisher: searchEventAdapter{d: d},
	})
	d.wishlist = newWishlistRunner(logger, db, d.searchMgr, &d.bg, d.currentNet)
	if err := d.wishlist.Restore(ctx); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		broker.Close()
		return nil, fmt.Errorf("restore wishlists: %w", err)
	}

	tm := transfers.NewManager(
		transfers.WithConfig(transfersConfigFromApp(cfg)),
		transfers.WithDependencies(transfers.Dependencies{
			Broker:              broker,
			Sender:              transferNetAdapter{d: d},
			Dialer:              transferNetAdapter{d: d},
			Shares:              shareResolverAdapter{shares: sharesStore},
			Policy:              transferPolicyAdapter{d: d},
			Store:               transferStoreAdapter{db: db},
			OnDownloadLifecycle: d.handleDownloadLifecycle,
			OnWatchUser: func(ctx context.Context, username string) {
				if nm := d.currentNet(); nm != nil && nm.State() == slsk.StateOnline {
					_ = nm.SendServer(ctx, &slsk.WatchUser{Username: username})
				}
			},
		}),
	)
	// Start offline until server login completes so queued downloads don't
	// race network startup.
	tm.SetOnline(ctx, false)
	if err := tm.Restore(ctx); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		broker.Close()
		return nil, fmt.Errorf("restore transfers: %w", err)
	}
	d.transferMgr = tm

	return d, nil
}

// SetDebug toggles auth-protected /debug/pprof/ handlers on HTTPHandler.
func (d *Daemon) SetDebug(enabled bool) {
	d.enableDebug = enabled
}

// Start launches background workers and optionally initiates share scan and Soulseek login.
func (d *Daemon) Start(ctx context.Context, noConnect, noScan bool) {
	bgCtx := d.bg.Start()

	d.transferMgr.Start(bgCtx)
	d.spawnBackground(func(ctx context.Context) {
		d.searchMgr.Run(ctx)
	})
	d.spawnBackground(func(ctx context.Context) {
		d.runBrowsePruneLoop(ctx)
	})
	for range searchEvalWorkers {
		d.spawnBackground(func(ctx context.Context) {
			d.runSearchEvalWorker(ctx)
		})
	}
	for range searchSendWorkers {
		d.spawnBackground(func(ctx context.Context) {
			d.runSearchSendWorker(ctx)
		})
	}

	cfg := d.snapshotConfig()
	if !noScan && cfg.RescanOnStartup && len(cfg.Shares) > 0 {
		d.spawnBackground(func(ctx context.Context) {
			if err := d.rescanShares(ctx, false); err != nil && ctx.Err() == nil {
				d.log.Warn("startup share scan failed", "err", err)
			}
		})
	}

	if !noConnect && cfg.AutoConnect && !cfg.NeedSetup() {
		if err := d.connectNet(); err != nil {
			d.log.Warn("startup Soulseek connect failed", "err", err)
		}
	}
}

func (d *Daemon) Shutdown(ctx context.Context) error {
	// 1. Stop admitting background/search tasks immediately before closing sockets.
	d.bg.BeginShutdown()

	// 2. Cancel background tickers/scans and close Soulseek sockets before waiting.
	d.wishlist.Stop()
	var firstErr error
	if err := d.disconnectNet(); err != nil {
		firstErr = err
	}
	if err := d.transferMgr.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	d.bg.Wait()
	d.wishlist.PersistDirty(ctx)

	// 4. Flush pending SQLite writes and close databases.
	if d.cacheDB != nil {
		if err := d.cacheDB.Flush(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := d.cacheDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := d.db.Flush(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := d.db.Close(); err != nil && firstErr == nil {
		firstErr = err
	}

	// 5. Close SSE event broker.
	d.broker.Close()
	return firstErr
}

func (d *Daemon) HTTPHandler() http.Handler {
	cfg := d.snapshotConfig()
	deps := api.Dependencies{
		Broker:      d.broker,
		Transfers:   d.transferMgr,
		Conn:        connService{d: d},
		Config:      configService{d: d},
		Shares:      shareService{d: d},
		Search:      searchService{d: d},
		Browse:      browseService{d: d},
		Chat:        chatService{d: d},
		Peers:       peerService{d: d},
		Diagnostics: diagnosticsService{d: d},
	}
	return api.NewHandler(
		api.WithDependencies(deps),
		api.WithUIHandler(webui.Handler()),
		api.WithDebugHandlers(d.enableDebug),
		api.WithSecurity(api.SecurityConfig{
			ListenAddr:     cfg.HTTPListenAddr,
			AuthToken:      cfg.HTTPAuthToken,
			AllowedOrigins: cfg.AllowedOrigins,
		}),
	)
}

type browseCache struct {
	cat         *shares.ShareCatalog
	revealBuddy bool
	publicZlib  []byte
	buddyZlib   []byte
}

func (d *Daemon) getBrowseCache(cat *shares.ShareCatalog, revealBuddy bool) *browseCache {
	if cat == nil {
		return nil
	}
	if bc := d.browseCache.Load(); bc != nil && bc.cat == cat && bc.revealBuddy == revealBuddy {
		return bc
	}
	return d.rebuildBrowseCache(cat, revealBuddy)
}

func packCatalogBrowseZlib(cat *shares.ShareCatalog, tier shares.PermTier, revealBuddy bool) ([]byte, error) {
	pubIDs, privIDs := cat.SortedBrowseFolderIDs(tier, revealBuddy)
	enc := slsk.NewBrowseZlibEncoder()

	writeSection := func(ids []uint32) error {
		if err := enc.WriteSectionCount(uint32(len(ids))); err != nil {
			return err
		}
		for _, fid := range ids {
			if err := enc.BeginFolder(cat.FolderPathBytes(fid), cat.FolderFileCount(fid)); err != nil {
				return err
			}
			if err := cat.ForEachFolderFile(fid, func(name []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth, flags uint8) error {
				return enc.WriteFile(name, size, catalogFileAttrs(duration, bitrate, sampleRate, bitDepth, flags))
			}); err != nil {
				return err
			}
		}
		return nil
	}

	if err := writeSection(pubIDs); err != nil {
		return nil, err
	}
	if err := enc.WriteUnknown(0); err != nil {
		return nil, err
	}
	if err := writeSection(privIDs); err != nil {
		return nil, err
	}
	return enc.Finish()
}

func (d *Daemon) rebuildBrowseCache(cat *shares.ShareCatalog, revealBuddy bool) *browseCache {
	if cat == nil {
		d.browseCache.Store(nil)
		return nil
	}
	d.browseMu.Lock()
	defer d.browseMu.Unlock()
	if bc := d.browseCache.Load(); bc != nil && bc.cat == cat && bc.revealBuddy == revealBuddy {
		return bc
	}
	// Release any previous compressed browse blobs so GC can reclaim them before streaming the new one.
	d.browseCache.Store(nil)

	pubZlib, err := packCatalogBrowseZlib(cat, shares.PermPublic, revealBuddy)
	if err != nil {
		d.log.Warn("pack public browse response", "err", err)
		return nil
	}

	var budZlib []byte
	if cat.HasBuddyShares() {
		budZlib, err = packCatalogBrowseZlib(cat, shares.PermBuddy, false)
		if err != nil {
			d.log.Warn("pack buddy browse response", "err", err)
			budZlib = nil
		}
	}

	bc := &browseCache{
		cat:         cat,
		revealBuddy: revealBuddy,
		publicZlib:  pubZlib,
		buddyZlib:   budZlib,
	}
	d.browseCache.Store(bc)
	return bc
}

func (d *Daemon) spawnBackground(fn func(context.Context)) bool {
	return d.bg.Spawn(fn)
}

func (d *Daemon) dispatchAsync(timeout time.Duration, fn func(context.Context)) {
	d.bg.Dispatch(timeout, fn)
}

func (d *Daemon) setExcludedPhrases(phrases []string) {
	var norm []string
	for _, p := range phrases {
		if lp := strings.ToLower(strings.TrimSpace(p)); lp != "" {
			norm = append(norm, lp)
		}
	}
	if len(norm) == 0 {
		d.excludedPhrases.Store(nil)
		return
	}
	d.excludedPhrases.Store(&norm)
}

func (d *Daemon) snapshotConfig() config.Config {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return d.cfg.Clone()
}

func (d *Daemon) readSearchEvalConfig() searchEvalConfig {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return searchEvalConfig{
		enabled:           d.cfg.SearchEnabled,
		revealBuddyShares: d.cfg.RevealBuddyShares,
		maxResults:        d.cfg.MaxSearchResults,
		minSearchChars:    d.cfg.MinSearchChars,
		username:          d.cfg.Username,
	}
}

func (d *Daemon) runSearchEvalWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case task := <-d.searchEvalCh:
			if d.bg.Closing() || task.nm == nil {
				continue
			}
			resp, ok := d.evaluateSearchTask(ctx, task)
			if !ok {
				continue
			}
			select {
			case d.searchSendCh <- searchSendTask{
				nm:         task.nm,
				source:     task.source,
				username:   task.username,
				token:      task.token,
				query:      task.query,
				resp:       resp,
				enqueuedAt: time.Now(),
			}:
			default:
				d.inboundStats.droppedTotal.Add(1)
				d.log.Debug("outbound search reply dropped", "src", task.source, "user", task.username, "token", task.token, "reason", "send_queue_full")
			}
		}
	}
}

func (d *Daemon) evaluateSearchTask(ctx context.Context, task searchEvalTask) (*slsk.FileSearchResponse, bool) {
	d.inboundStats.recordQuery(time.Now().Unix())
	debugEnabled := d.log.Enabled(ctx, slog.LevelDebug)
	var evalStart time.Time
	if debugEnabled {
		evalStart = time.Now()
	}
	cfg := d.readSearchEvalConfig()
	if !cfg.enabled {
		d.inboundStats.skippedTotal.Add(1)
		if debugEnabled {
			d.log.Debug("inbound search query", "src", task.source, "user", task.username, "token", task.token, "query", task.query, "skipped", "disabled")
		}
		return nil, false
	}
	tier := d.policy.TierFor(task.username)
	if tier == shares.PermBanned {
		d.inboundStats.skippedTotal.Add(1)
		if debugEnabled {
			d.log.Debug("inbound search query", "src", task.source, "user", task.username, "token", task.token, "query", task.query, "skipped", "banned")
		}
		return nil, false
	}
	cat := d.sharesStore.Current()
	var res search.EvalResult
	if cat != nil {
		var excl []string
		if ep := d.excludedPhrases.Load(); ep != nil {
			excl = *ep
		}
		res = search.EvaluateInbound(cat, task.query, search.EvalOptions{
			Tier:              tier,
			RevealBuddyShares: cfg.revealBuddyShares,
			MaxResults:        cfg.maxResults,
			MinSearchChars:    cfg.minSearchChars,
			ExcludedPhrases:   excl,
		})
	}
	if debugEnabled {
		d.log.Debug("inbound search query",
			"src", task.source,
			"user", task.username,
			"token", task.token,
			"query", task.query,
			"hits", res.Total(),
			"shared", cat != nil,
			"eval_us", time.Since(evalStart).Microseconds(),
		)
	}
	if res.Total() == 0 {
		return nil, false
	}

	_, queued, slotAvail := d.transferMgr.UploadQueueStats()
	return &slsk.FileSearchResponse{
		SearchUsername:   cfg.username,
		Token:            task.token,
		PublicFiles:      entriesToSharedFiles(res.Public),
		SlotAvailable:    slotAvail,
		UploadSpeed:      d.peers.UploadSpeed(cfg.username),
		NumQueuedUploads: queued,
		PrivateFiles:     entriesToSharedFiles(res.Private),
	}, true
}

func (d *Daemon) runSearchSendWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case task := <-d.searchSendCh:
			if d.bg.Closing() || task.nm == nil || task.resp == nil {
				continue
			}
			if time.Since(task.enqueuedAt) > searchReplyTimeout {
				d.inboundStats.droppedTotal.Add(1)
				d.log.Debug("outbound search reply dropped", "src", task.source, "user", task.username, "token", task.token, "reason", "stale")
				continue
			}
			sendCtx, cancel := context.WithTimeout(ctx, searchReplyTimeout)
			sendErr := task.nm.SendPeer(sendCtx, task.username, task.resp)
			cancel()
			if sendErr != nil {
				d.inboundStats.droppedTotal.Add(1)
				d.log.Debug("failed to send inbound search reply", "user", task.username, "hits", len(task.resp.PublicFiles)+len(task.resp.PrivateFiles), "err", sendErr)
			} else {
				d.inboundStats.repliesTotal.Add(1)
				d.log.Debug("sent inbound search reply", "src", task.source, "user", task.username, "query", task.query, "public", len(task.resp.PublicFiles), "private", len(task.resp.PrivateFiles))
			}
		}
	}
}

func (d *Daemon) currentNet() *slsk.NetManager {
	return d.net.Current()
}

func (d *Daemon) connectNet() error {
	return d.net.Connect(d.bg.Context(), d.bg.Closing, d.snapshotConfig(), d.slskHandlers(), d.log)
}

func (d *Daemon) disconnectNet() error {
	return d.net.Disconnect(func() {
		d.wishlist.Stop()
		d.transferMgr.SetOnline(context.Background(), false)
	}, d.log)
}

func (d *Daemon) beginShareScan(ctx context.Context) error {
	d.sharesMu.Lock()
	if d.sharesScanning {
		d.sharesMu.Unlock()
		return fmt.Errorf("%w: share scan already in progress", api.ErrConflict)
	}
	d.sharesScanning = true
	d.sharesMu.Unlock()

	d.broker.Publish(events.TypeSharesUpdated, (shareService{d: d}).Summary(ctx))
	return nil
}

func (d *Daemon) finishShareScan(ctx context.Context, force bool) error {
	defer func() {
		d.sharesMu.Lock()
		d.sharesScanning = false
		d.sharesMu.Unlock()
		d.broker.Publish(events.TypeSharesUpdated, (shareService{d: d}).Summary(context.Background()))
	}()

	cfg := d.snapshotConfig()
	var scanner *shares.Scanner
	if force {
		scanner = shares.NewScanner(nil, metaParserAdapter{})
	} else {
		scanner = d.scanner
	}

	scanStart := time.Now()
	cat, err := scanner.RescanAndSwap(ctx, d.sharesStore, shares.ScanOptions{
		Roots:   shareRootsFromConfig(cfg),
		Filters: cfg.ShareFilters,
	})
	if err != nil {
		d.sharesMu.Lock()
		d.lastScanErr = err.Error()
		d.sharesMu.Unlock()
		return err
	}
	numFolders, numFiles := cat.Stats(cfg.RevealBuddyShares)
	scanDurationMs := time.Since(scanStart).Milliseconds()
	d.log.Info("share scan finished", "files", numFiles, "folders", numFolders, "duration_ms", scanDurationMs)
	d.rebuildBrowseCache(cat, cfg.RevealBuddyShares)

	now := time.Now().UTC()
	d.sharesMu.Lock()
	d.lastScanAt = now
	d.lastScanDurationMs = scanDurationMs
	d.lastScanErr = ""
	d.sharesMu.Unlock()

	if nm := d.currentNet(); nm != nil && nm.State() == slsk.StateOnline {
		numFolders, numFiles := cat.Stats(cfg.RevealBuddyShares)
		_ = nm.SendServer(ctx, &slsk.SharedFoldersFiles{
			NumFolders: numFolders,
			NumFiles:   numFiles,
		})
	}

	return nil
}

func (d *Daemon) rescanShares(ctx context.Context, force bool) error {
	if err := d.beginShareScan(ctx); err != nil {
		return err
	}
	return d.finishShareScan(ctx, force)
}

func (d *Daemon) slskHandlers() slsk.Handlers {
	return slsk.Handlers{
		OnStateChange: func(state slsk.ConnState, err error) {
			errText := d.net.RecordTransition(state, err)

			cfg := d.snapshotConfig()
			if state != slsk.StateOnline {
				d.wishlist.Stop()
				d.peers.ClearStatuses()
				d.rooms.ClearJoined()
			}
			d.transferMgr.SetOnline(context.Background(), state == slsk.StateOnline)

			var lp uint16
			if nm := d.currentNet(); nm != nil {
				lp = nm.ListenPort()
			}
			if err != nil {
				d.log.Warn("Soulseek state transition", "state", state.String(), "slsk_port", lp, "err", err)
			} else {
				d.log.Info("Soulseek state transition", "state", state.String(), "slsk_port", lp)
			}
			d.broker.Publish(events.TypeConnStatus, events.ConnStatusPayload{
				State:      events.ConnState(state.String()),
				Username:   cfg.Username,
				ServerAddr: cfg.ServerAddr,
				ListenPort: lp,
				Error:      errText,
			})
		},

		OnLogin: func(msg *slsk.Login) {
			if !msg.Success {
				return
			}
			d.dispatchAsync(15*time.Second, func(ctx context.Context) {
				nm := d.currentNet()
				if nm == nil {
					return
				}
				cfg := d.snapshotConfig()
				if cat := d.sharesStore.Current(); cat != nil {
					numFolders, numFiles := cat.Stats(cfg.RevealBuddyShares)
					_ = nm.SendServer(ctx, &slsk.SharedFoldersFiles{
						NumFolders: numFolders,
						NumFiles:   numFiles,
					})
				}
				if peers, err := d.db.ListBuddies(ctx); err == nil {
					for _, p := range peers {
						_ = nm.SendServer(ctx, &slsk.WatchUser{Username: p.Username})
					}
				}
				if d.transferMgr != nil {
					for _, u := range d.transferMgr.OfflineWaitingUsers() {
						_ = nm.SendServer(ctx, &slsk.WatchUser{Username: u})
					}
				}
				for _, room := range cfg.AutoJoinRooms {
					if strings.TrimSpace(room) != "" {
						_ = nm.SendServer(ctx, &slsk.JoinRoom{RoomName: room})
					}
				}
			})
		},

		OnFileSearchRequest: func(ctx context.Context, source slsk.MessageType, username string, token uint32, query string) {
			if d.bg.Closing() {
				return
			}
			nm := d.currentNet()
			if nm == nil {
				return
			}
			select {
			case d.searchEvalCh <- searchEvalTask{nm: nm, source: source, username: username, token: token, query: query}:
			default:
				d.inboundStats.droppedTotal.Add(1)
				d.log.Debug("inbound search query dropped", "src", source, "user", username, "token", token, "query", query, "reason", "eval_queue_full")
			}
		},

		OnFileSearchResponse: func(username string, msg *slsk.FileSearchResponse) {
			if d.bg.Closing() || d.policy.IsBanned(username) {
				return
			}
			if sess, ok := d.searchMgr.GetByToken(msg.Token); ok && sess.Mode == search.ModeBuddy && !d.policy.IsBuddy(username) {
				return
			}
			d.log.Debug("received outbound search response", "user", username, "token", msg.Token, "public", len(msg.PublicFiles), "private", len(msg.PrivateFiles), "slot_available", msg.SlotAvailable)
			files := make([]search.ResponseFile, 0, len(msg.PublicFiles)+len(msg.PrivateFiles))
			for _, f := range msg.PublicFiles {
				files = append(files, sharedFileToSearchFile(f, false))
			}
			for _, f := range msg.PrivateFiles {
				files = append(files, sharedFileToSearchFile(f, true))
			}
			d.searchMgr.AddResponse(msg.Token, search.PeerResponse{
				Username:      username,
				UploadSpeed:   msg.UploadSpeed,
				QueueLen:      msg.NumQueuedUploads,
				SlotAvailable: msg.SlotAvailable,
				Files:         files,
			})
		},

		OnSharedFileListRequest: func(_ context.Context, username string, _ netip.AddrPort) (*slsk.SharedFileListResponse, error) {
			tier := d.policy.TierFor(username)
			if tier == shares.PermBanned {
				return nil, nil
			}
			cat := d.sharesStore.Current()
			cfg := d.snapshotConfig()
			bc := d.getBrowseCache(cat, cfg.RevealBuddyShares)
			if bc == nil {
				return &slsk.SharedFileListResponse{}, nil
			}
			if tier == shares.PermBuddy && bc.buddyZlib != nil {
				return &slsk.SharedFileListResponse{RawZlib: bc.buddyZlib}, nil
			}
			return &slsk.SharedFileListResponse{RawZlib: bc.publicZlib}, nil
		},

		OnSharedFileListStream: func(username string) (slsk.BrowseStreamSink, func(int64), func(error)) {
			b := browse.NewBuilder(username, 0)
			onProgress := func(_ int64) {
				d.peers.NotifyBrowseProgress(username)
			}
			complete := func(err error) {
				if err != nil {
					d.peers.FailBrowseWaiters(username, err)
					return
				}
				tree := b.Build()
				d.publishBrowseTree(username, tree)
			}
			return b, onProgress, complete
		},

		OnSharedFileListResponse: func(username string, msg *slsk.SharedFileListResponse) {
			b := browse.NewBuilder(username, len(msg.PublicFolders)+len(msg.PrivateFolders))
			addShareFolders := func(src []slsk.ShareFolder, priv bool) {
				for _, f := range src {
					fi := b.BeginFolder(f.Path, priv, len(f.Files))
					for _, sf := range f.Files {
						b.AddFile(fi, sf.Path, "", sf.Size, sf.Attrs.Length, sf.Attrs.Bitrate, sf.Attrs.SampleRate, uint8(sf.Attrs.BitDepth), sf.Attrs.VBR != 0)
					}
				}
			}
			addShareFolders(msg.PublicFolders, false)
			addShareFolders(msg.PrivateFolders, true)
			tree := b.Build()
			d.publishBrowseTree(username, tree)
		},

		OnSharedFileListError: func(username string, err error) {
			d.peers.FailBrowseWaiters(username, err)
		},

		OnFolderContentsResponse: func(username string, msg *slsk.FolderContentsResponse) {
			d.peers.ResolveFolderContents(username, msg)
		},

		OnFolderContentsRequest: func(_ context.Context, username string, _ netip.AddrPort, msg *slsk.FolderContentsRequest) (*slsk.FolderContentsResponse, error) {
			tier := d.policy.TierFor(username)
			if tier == shares.PermBanned {
				return nil, nil
			}
			cat := d.sharesStore.Current()
			if cat == nil {
				return &slsk.FolderContentsResponse{Token: msg.Token, FolderPath: msg.FolderPath}, nil
			}
			cfg := d.snapshotConfig()
			files, ok := cat.FolderContents(msg.FolderPath, tier, cfg.RevealBuddyShares)
			if !ok {
				return &slsk.FolderContentsResponse{Token: msg.Token, FolderPath: msg.FolderPath}, nil
			}
			return &slsk.FolderContentsResponse{
				Token:      msg.Token,
				FolderPath: msg.FolderPath,
				Folders: []slsk.ShareFolder{{
					Path:  msg.FolderPath,
					Files: entriesToBaseSharedFiles(files),
				}},
			}, nil
		},

		OnExcludedSearchPhrases: func(phrases []string) {
			d.log.Debug("excluded search phrases updated", "count", len(phrases), "phrases", phrases)
			d.setExcludedPhrases(phrases)
		},

		OnWishlistInterval: func(seconds uint32) {
			d.log.Debug("wishlist search interval updated", "seconds", seconds)
			d.wishlist.SetInterval(time.Duration(seconds) * time.Second)
		},

		OnQueueUpload: func(username string, addr netip.AddrPort, msg *slsk.QueueUpload) {
			d.log.Debug("inbound queue upload request", "user", username, "file", msg.FilePath)
			d.transferMgr.HandleQueueUpload(context.Background(), username, addr.Addr().String(), msg.FilePath)
		},

		OnPlaceInQueueRequest: func(username string, msg *slsk.PlaceInQueueRequest) {
			d.transferMgr.HandlePlaceInQueueRequest(context.Background(), username, msg.FilePath)
		},

		OnPlaceInQueueResponse: func(username string, msg *slsk.PlaceInQueueResponse) {
			d.transferMgr.HandlePlaceInQueueResponse(context.Background(), username, msg.FilePath, msg.Place)
		},

		OnTransferRequest: func(username string, msg *slsk.TransferRequest) {
			dir := transfers.DirDownload
			if msg.Direction == slsk.TransferUpload {
				dir = transfers.DirUpload
			}
			allowed, reason := d.transferMgr.HandleTransferRequest(context.Background(), username, "", dir, msg.Token, msg.FilePath, msg.FileSize)
			d.log.Debug("inbound transfer request", "user", username, "dir", msg.Direction, "file", msg.FilePath, "size", msg.FileSize, "allowed", allowed, "reason", reason)
			d.dispatchAsync(5*time.Second, func(ctx context.Context) {
				if nm := d.currentNet(); nm != nil {
					_ = nm.SendPeer(ctx, username, &slsk.TransferResponse{
						Token:   msg.Token,
						Allowed: allowed,
						Reason:  reason,
					})
				}
			})
		},

		OnTransferResponse: func(username string, msg *slsk.TransferResponse) {
			d.transferMgr.HandleTransferResponse(context.Background(), username, msg.Token, msg.Allowed, msg.Reason)
		},

		OnUploadFailed: func(username string, msg *slsk.UploadFailed) {
			d.transferMgr.HandleUploadFailed(context.Background(), username, msg.FilePath)
		},

		OnUploadDenied: func(username string, msg *slsk.UploadDenied) {
			d.transferMgr.HandleUploadDenied(context.Background(), username, msg.FilePath, msg.Reason)
		},

		OnIncomingFileConn: func(username string, token uint32, conn net.Conn) {
			if !d.spawnBackground(func(_ context.Context) {
				_ = d.transferMgr.HandleFileDownloadInit(context.Background(), username, token, conn)
			}) {
				_ = conn.Close()
			}
		},

		OnUserInfoRequest: func(_ string, _ netip.AddrPort) (*slsk.UserInfoResponse, error) {
			cfg := d.snapshotConfig()
			var pic []byte
			if cfg.UserInfoPicture != "" {
				var picErr error
				pic, _, picErr = d.ownProfilePictureBytes(cfg.UserInfoPicture)
				if picErr != nil {
					d.log.Warn("skipping user info picture", "path", cfg.UserInfoPicture, "err", picErr)
				}
			}
			slotsTotal, queued, slotAvail := d.transferMgr.UploadQueueStats()
			return &slsk.UserInfoResponse{
				Description:      cfg.UserInfoDescription,
				Picture:          pic,
				NumUploadSlots:   slotsTotal,
				NumQueuedUploads: queued,
				SlotAvailable:    slotAvail,
			}, nil
		},

		OnUserInfoResponse: func(username string, msg *slsk.UserInfoResponse) {
			d.peers.SetUserInfo(username, msg)
		},

		OnSayChatroom: func(msg *slsk.SayChatroom) {
			if d.policy.IsIgnored(msg.Username) {
				return
			}
			now := time.Now().UTC()
			id, err := d.db.InsertChatMessage(context.Background(), store.ChatMessage{
				Kind:       store.ChatRoom,
				Channel:    msg.RoomName,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: msg.Username == d.snapshotConfig().Username,
				Timestamp:  now,
			})
			if err != nil {
				d.log.Warn("persist chatroom message", "err", err)
			}
			d.broker.Publish(events.TypeChatMessage, events.ChatMessagePayload{
				ID:         id,
				Kind:       events.ChatKindRoom,
				Channel:    msg.RoomName,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: msg.Username == d.snapshotConfig().Username,
				Timestamp:  now,
			})
		},

		OnPrivateMessage: func(msg *slsk.MessageUser) {
			if msg.MessageID != 0 {
				msgID := msg.MessageID
				d.dispatchAsync(5*time.Second, func(ctx context.Context) {
					if nm := d.currentNet(); nm != nil {
						_ = nm.SendServer(ctx, &slsk.MessageAcked{MessageID: msgID})
					}
				})
			}
			if d.policy.IsIgnored(msg.Username) {
				return
			}
			ts := time.Now().UTC()
			if msg.Timestamp > 0 {
				ts = time.Unix(int64(msg.Timestamp), 0).UTC()
			}
			id, err := d.db.InsertChatMessage(context.Background(), store.ChatMessage{
				Kind:       store.ChatPrivate,
				Channel:    msg.Username,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: false,
				Timestamp:  ts,
			})
			if err != nil {
				d.log.Warn("persist private message", "err", err)
			}
			d.broker.Publish(events.TypePrivateMessage, events.ChatMessagePayload{
				ID:         id,
				Kind:       events.ChatKindPM,
				Channel:    msg.Username,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: false,
				Timestamp:  ts,
			})
		},

		OnJoinRoom: func(msg *slsk.JoinRoom) {
			d.rooms.Join(msg.RoomName)
		},

		OnLeaveRoom: func(room string) {
			d.rooms.Leave(room)
		},

		OnRoomList: func(msg *slsk.RoomList) {
			d.log.Debug("received room list", "count", len(msg.Rooms))
			rooms := make([]api.RoomInfo, 0, len(msg.Rooms))
			for _, r := range msg.Rooms {
				rooms = append(rooms, api.RoomInfo{Name: r.Name, Users: r.NumUsers})
			}
			d.rooms.SetAvailable(rooms)
		},

		OnUserStatus: func(msg *slsk.GetUserStatus) {
			online := msg.Status != slsk.StatusOffline
			d.peers.UpdateStatus(msg.Username, msg.Status)
			d.transferMgr.HandleUserStatus(context.Background(), msg.Username, online)
			d.publishPeerSnapshot(msg.Username)
		},

		OnUserStats: func(msg *slsk.GetUserStats) {
			d.peers.MergeStats(msg.Username, msg.Stats)
			d.publishPeerSnapshot(msg.Username)
		},

		OnWatchUser: func(msg *slsk.WatchUser) {
			if msg.Exists && msg.Stats != nil {
				d.peers.SetStats(msg.Username, *msg.Stats)
				if msg.Stats.HasStatus {
					d.transferMgr.HandleUserStatus(context.Background(), msg.Username, msg.Stats.Status != slsk.StatusOffline)
				}
			} else if !msg.Exists {
				d.peers.MarkNotFound(msg.Username)
			}
			d.publishPeerSnapshot(msg.Username)
		},

		OnPrivilegedUsers: func(usernames []string) {
			d.transferMgr.SetPrivilegedUsers(usernames)
		},
	}
}

func (d *Daemon) runBrowsePruneLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.browseMgr.PruneExpired()
		}
	}
}

func (d *Daemon) publishBrowseTree(username string, tree *browse.Tree) {
	d.browseMgr.Set(tree)
	d.peers.ResolveBrowseTree(username, tree)

	d.broker.Publish(events.TypeBrowseUpdated, api.BrowseUpdatedEvent{
		Username:    username,
		FolderCount: tree.FolderCount(),
	})
}

func (d *Daemon) handleDownloadLifecycle(ctx context.Context, stage, username, virtPath string) {
	cfg := d.snapshotConfig()
	if cfg.AutoBuddyOnDownload == "" || cfg.AutoBuddyOnDownload == config.AutoBuddyOff || string(cfg.AutoBuddyOnDownload) != stage {
		return
	}
	if username == "" || username == cfg.Username {
		return
	}
	if d.policy.IsBanned(username) || d.policy.IsIgnored(username) || d.policy.IsBuddy(username) {
		return
	}

	d.autoBuddyMu.Lock()
	defer d.autoBuddyMu.Unlock()

	if d.policy.IsBanned(username) || d.policy.IsIgnored(username) || d.policy.IsBuddy(username) {
		return
	}

	note := strings.TrimSpace(cfg.AutoBuddyNote)
	if note == "" {
		note = defaultAutoBuddyNote(virtPath)
	}
	rec, ok, err := d.db.GetPeer(ctx, username)
	if err != nil {
		d.log.Warn("auto-buddy peer lookup failed", "user", username, "err", err)
		return
	}
	if ok && (rec.IsBuddy || rec.IsBanned || rec.IsIgnored) {
		return
	}
	req := api.PeerUpdateRequest{
		IsBuddy: new(true),
	}
	if !ok || strings.TrimSpace(rec.Note) == "" {
		req.Note = &note
	}
	if _, err := (peerService{d: d}).UpdatePeer(ctx, username, req); err != nil && ctx.Err() == nil {
		d.log.Warn("auto-buddy peer update failed", "user", username, "err", err)
	}
}

func defaultAutoBuddyNote(virtPath string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(virtPath), `\`, "/")
	parts := strings.Split(norm, "/")
	var nonEmpty []string
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) >= 2 {
		return "Downloaded: " + nonEmpty[len(nonEmpty)-2]
	}
	if len(nonEmpty) == 1 {
		return "Downloaded: " + nonEmpty[0]
	}
	return "Auto-added on download"
}

func readUserInfoPicture(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if info, err := f.Stat(); err == nil && info.Size() > maxBytes {
		return nil, fmt.Errorf("picture exceeds %d byte limit", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("picture exceeds %d byte limit", maxBytes)
	}
	return data, nil
}
