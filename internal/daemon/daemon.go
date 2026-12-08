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
	searchReplyWorkers       = 8
	searchReplyQueueSize     = 512
	searchReplyTimeout       = 10 * time.Second
	maxUserInfoPictureBytes  = 8 << 20
	wishlistSessionPrefix    = "wishlist-"
	maxPersistedWishlistHits = 2500
)

type searchReplyTask struct {
	nm       *slsk.NetManager
	source   slsk.MessageType
	username string
	token    uint32
	query    string
}

type searchEvalConfig struct {
	enabled           bool
	revealBuddyShares bool
	maxResults        int
	minSearchChars    int
	username          string
}

type browseResult struct {
	tree *browse.Tree
	err  error
}

type browseWaiter struct {
	ch         chan browseResult
	progressCh chan struct{}
}

type folderTokenKey struct {
	username string
	token    uint32
}

type Daemon struct {
	log         *slog.Logger
	cfgPath     string
	enableDebug bool

	cfgMu sync.RWMutex
	cfg   config.Config

	db          *store.DB
	cacheDB     *store.DB
	broker      *events.Broker
	sharesStore *shares.Store
	scanner     *shares.Scanner
	searchMgr   *search.Manager
	browseMgr   *browse.Manager
	transferMgr *transfers.Manager
	policy      *peerPolicyCache

	sharesMu       sync.Mutex
	sharesScanning bool
	lastScanAt     *time.Time
	browseMu       sync.Mutex
	browseCache    atomic.Pointer[browseCache]

	netMu          sync.Mutex
	netLifecycleMu sync.Mutex
	netMgr         *slsk.NetManager
	netErr         string

	excludedPhrases atomic.Pointer[[]string]

	roomsMu        sync.RWMutex
	joinedRooms    map[string]struct{}
	availableRooms []api.RoomInfo

	userMetaMu         sync.RWMutex
	userStats          map[string]slsk.UserStats
	userInfo           map[string]*slsk.UserInfoResponse
	userInfoWaiters    map[string][]chan *slsk.UserInfoResponse
	browseWaiters      map[string][]*browseWaiter
	folderWaiters      map[string][]chan *slsk.FolderContentsResponse
	folderTokenWaiters map[folderTokenKey][]chan *slsk.FolderContentsResponse
	folderTokenSeq     atomic.Uint32

	shuttingDown         atomic.Bool
	searchReplyCh        chan searchReplyTask
	autoBuddyMu          sync.Mutex
	wishlistMu           sync.Mutex
	wishlistCancel       context.CancelFunc
	wishlistLastID       string
	wishlistHook         func(time.Duration)
	wishlistPersistMu    sync.Mutex
	wishlistPersistedRev map[string]uint64
	bgMu                 sync.Mutex
	bgCtx                context.Context
	bgCancel             context.CancelFunc
	bgClosed             bool
	bgWG                 sync.WaitGroup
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
		log:                  logger,
		cfgPath:              cfgPath,
		cfg:                  cfg.Clone(),
		db:                   db,
		cacheDB:              cacheDB,
		broker:               broker,
		sharesStore:          sharesStore,
		scanner:              scanner,
		browseMgr:            browseMgr,
		policy:               policy,
		joinedRooms:          make(map[string]struct{}),
		userStats:            make(map[string]slsk.UserStats),
		userInfo:             make(map[string]*slsk.UserInfoResponse),
		userInfoWaiters:      make(map[string][]chan *slsk.UserInfoResponse),
		browseWaiters:        make(map[string][]*browseWaiter),
		folderWaiters:        make(map[string][]chan *slsk.FolderContentsResponse),
		folderTokenWaiters:   make(map[folderTokenKey][]chan *slsk.FolderContentsResponse),
		searchReplyCh:        make(chan searchReplyTask, searchReplyQueueSize),
		wishlistPersistedRev: make(map[string]uint64),
	}
	d.searchMgr = search.NewManagerWithOptions(search.ManagerOptions{
		Publisher: searchEventAdapter{d: d},
	})
	if err := d.restoreWishlists(ctx); err != nil {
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
	bgCtx, cancel := context.WithCancel(context.Background())
	d.bgMu.Lock()
	d.bgCtx = bgCtx
	d.bgCancel = cancel
	d.bgClosed = false
	d.bgMu.Unlock()

	d.transferMgr.Start(bgCtx)
	d.spawnBackground(func(ctx context.Context) {
		d.searchMgr.Run(ctx)
	})
	d.spawnBackground(func(ctx context.Context) {
		d.runBrowsePruneLoop(ctx)
	})
	for range searchReplyWorkers {
		d.spawnBackground(func(ctx context.Context) {
			d.runSearchReplyWorker(ctx)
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
	d.shuttingDown.Store(true)
	d.bgMu.Lock()
	d.bgClosed = true
	bgCancel := d.bgCancel
	d.bgMu.Unlock()

	// 2. Cancel background tickers/scans and close Soulseek sockets before waiting.
	d.log.Info("disconnecting from Soulseek")
	d.setWishlistInterval(0)
	if bgCancel != nil {
		bgCancel()
	}
	var firstErr error
	if err := d.disconnectNet(); err != nil {
		firstErr = err
	}
	if err := d.transferMgr.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	d.bgWG.Wait()
	d.persistDirtyWishlists(ctx)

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
		Broker:    d.broker,
		Transfers: d.transferMgr,
		Conn:      connService{d: d},
		Config:    configService{d: d},
		Shares:    shareService{d: d},
		Search:    searchService{d: d},
		Browse:    browseService{d: d},
		Chat:      chatService{d: d},
		Peers:     peerService{d: d},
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
	d.bgMu.Lock()
	if d.shuttingDown.Load() || d.bgClosed {
		d.bgMu.Unlock()
		return false
	}
	parent := d.bgCtx
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		d.bgMu.Unlock()
		return false
	}
	d.bgWG.Go(func() {
		fn(parent)
	})
	d.bgMu.Unlock()
	return true
}

func (d *Daemon) dispatchAsync(timeout time.Duration, fn func(context.Context)) {
	d.spawnBackground(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		fn(ctx)
	})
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

func (d *Daemon) isPeerOnline(username string) bool {
	d.userMetaMu.RLock()
	st, ok := d.userStats[username]
	d.userMetaMu.RUnlock()
	if !ok || !st.HasStatus {
		return true
	}
	return st.Status != slsk.StatusOffline
}

func (d *Daemon) selfUploadSpeed() uint32 {
	username := d.snapshotConfig().Username
	if username == "" {
		return 0
	}
	d.userMetaMu.RLock()
	speed := d.userStats[username].UploadSpeed
	d.userMetaMu.RUnlock()
	return speed
}

func (d *Daemon) runSearchReplyWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case task := <-d.searchReplyCh:
			if d.shuttingDown.Load() || task.nm == nil {
				continue
			}
			debugEnabled := d.log.Enabled(ctx, slog.LevelDebug)
			var evalStart time.Time
			if debugEnabled {
				evalStart = time.Now()
			}
			cfg := d.readSearchEvalConfig()
			if !cfg.enabled {
				if debugEnabled {
					d.log.Debug("inbound search query", "src", task.source, "user", task.username, "token", task.token, "query", task.query, "skipped", "disabled")
				}
				continue
			}
			tier := d.policy.TierFor(task.username)
			if tier == shares.PermBanned {
				if debugEnabled {
					d.log.Debug("inbound search query", "src", task.source, "user", task.username, "token", task.token, "query", task.query, "skipped", "banned")
				}
				continue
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
				continue
			}

			_, queued, slotAvail := d.transferMgr.UploadQueueStats()
			resp := &slsk.FileSearchResponse{
				SearchUsername:   cfg.username,
				Token:            task.token,
				PublicFiles:      entriesToSharedFiles(res.Public),
				SlotAvailable:    slotAvail,
				UploadSpeed:      d.selfUploadSpeed(),
				NumQueuedUploads: queued,
				PrivateFiles:     entriesToSharedFiles(res.Private),
			}
			sendCtx, cancel := context.WithTimeout(ctx, searchReplyTimeout)
			sendErr := task.nm.SendPeer(sendCtx, task.username, resp)
			cancel()
			if sendErr != nil {
				d.log.Debug("failed to send inbound search reply", "user", task.username, "hits", res.Total(), "err", sendErr)
			} else {
				d.log.Debug("sent inbound search reply", "src", task.source, "user", task.username, "query", task.query, "public", len(res.Public), "private", len(res.Private))
			}
		}
	}
}

func (d *Daemon) currentNet() *slsk.NetManager {
	d.netMu.Lock()
	defer d.netMu.Unlock()
	return d.netMgr
}

func (d *Daemon) lifecycleContext() context.Context {
	d.bgMu.Lock()
	bg := d.bgCtx
	d.bgMu.Unlock()
	if bg != nil {
		return bg
	}
	return context.Background()
}

func (d *Daemon) connectNet() error {
	d.netLifecycleMu.Lock()
	defer d.netLifecycleMu.Unlock()

	if d.shuttingDown.Load() {
		return fmt.Errorf("%w: daemon is shutting down", api.ErrUnavailable)
	}
	cfg := d.snapshotConfig()
	if cfg.NeedSetup() {
		return fmt.Errorf("%w: username and password are required", api.ErrInvalidInput)
	}

	var stale *slsk.NetManager
	d.netMu.Lock()
	if d.netMgr != nil {
		st := d.netMgr.State()
		if st != slsk.StateAuthFailed && st != slsk.StateDisconnected && st != slsk.StateShuttingDown {
			d.netMu.Unlock()
			return nil
		}
		stale = d.netMgr
		d.netMgr = nil
	}
	d.netMu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}

	if d.shuttingDown.Load() {
		return fmt.Errorf("%w: daemon is shutting down", api.ErrUnavailable)
	}

	d.netMu.Lock()
	if d.netMgr != nil {
		d.netMu.Unlock()
		return nil
	}
	listenAddr := fmt.Sprintf(":%d", cfg.ListenPort)
	nm := slsk.NewNetManager(slsk.Config{
		ServerAddr:           cfg.ServerAddr,
		Username:             cfg.Username,
		Password:             cfg.Password,
		ListenAddr:           listenAddr,
		MaxPeers:             cfg.MaxPeers,
		MaxBrowseFrameBytes:  uint32(max(cfg.MaxBrowseFrameMB, 0)) << 20,
		MaxDecompressedBytes: int64(max(cfg.MaxBrowseDecompressedMB, 0)) << 20,
		StrictResponseFilter: true,
		Logger:               d.log,
	}, d.slskHandlers())
	d.netMgr = nm
	d.netErr = ""
	d.netMu.Unlock()

	d.log.Info("connecting to Soulseek", "server", cfg.ServerAddr, "slsk_port", cfg.ListenPort)
	if err := nm.Start(d.lifecycleContext()); err != nil {
		d.netMu.Lock()
		if d.netMgr == nm {
			d.netMgr = nil
			d.netErr = err.Error()
		}
		d.netMu.Unlock()
		return err
	}
	return nil
}

func (d *Daemon) disconnectNet() error {
	d.netLifecycleMu.Lock()
	defer d.netLifecycleMu.Unlock()

	d.netMu.Lock()
	nm := d.netMgr
	d.netMgr = nil
	d.netErr = ""
	d.netMu.Unlock()

	if nm == nil {
		return nil
	}
	d.log.Info("disconnecting from Soulseek")
	d.setWishlistInterval(0)
	d.transferMgr.SetOnline(context.Background(), false)
	return nm.Close()
}

func (d *Daemon) setWishlistInterval(interval time.Duration) {
	parent := d.lifecycleContext()
	d.wishlistMu.Lock()
	if d.wishlistCancel != nil {
		d.wishlistCancel()
		d.wishlistCancel = nil
	}
	if interval <= 0 || d.shuttingDown.Load() {
		d.wishlistMu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(parent)
	d.wishlistCancel = cancel
	hook := d.wishlistHook
	d.wishlistMu.Unlock()

	if hook != nil {
		hook(interval)
	}
	if !d.spawnBackground(func(_ context.Context) {
		d.runWishlistLoop(loopCtx, interval)
	}) {
		cancel()
	}
}

func (d *Daemon) runWishlistLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.runNextWishlistSearch(ctx)
		}
	}
}

func (d *Daemon) runNextWishlistSearch(ctx context.Context) {
	if d.shuttingDown.Load() {
		return
	}
	nm := d.currentNet()
	if nm == nil || nm.State() != slsk.StateOnline {
		return
	}

	entries, err := d.db.ListWishlists(ctx)
	if err != nil || len(entries) == 0 {
		return
	}

	d.wishlistMu.Lock()
	entry, ok := pickNextAutoWishlist(entries, d.wishlistLastID)
	if ok {
		d.wishlistLastID = entry.ID
	}
	d.wishlistMu.Unlock()
	if !ok {
		return
	}

	sess, prevToken, err := d.searchMgr.EnsureWishlistSession(wishlistSessionPrefix+entry.ID, entry.Query)
	if err != nil {
		return
	}
	if prevToken != 0 {
		nm.UnregisterSearchToken(prevToken)
	}
	if err := nm.SendServer(ctx, &slsk.WishlistSearch{
		Token:      sess.Token,
		SearchTerm: sess.Query,
	}); err != nil && ctx.Err() == nil {
		d.log.Warn("send wishlist search", "id", entry.ID, "err", err)
	}
}

func pickNextAutoWishlist(entries []store.WishlistEntry, lastID string) (store.WishlistEntry, bool) {
	n := len(entries)
	if n == 0 {
		return store.WishlistEntry{}, false
	}
	start := 0
	if lastID != "" {
		for i, e := range entries {
			if e.ID == lastID {
				start = (i + 1) % n
				break
			}
		}
	}
	for i := range n {
		cand := entries[(start+i)%n]
		if cand.AutoSearch && strings.TrimSpace(cand.Query) != "" {
			return cand, true
		}
	}
	return store.WishlistEntry{}, false
}

func (d *Daemon) scheduleWishlistPersist(sessID string) {
	d.spawnBackground(func(ctx context.Context) {
		d.persistWishlistSession(ctx, sessID)
	})
}

func (d *Daemon) persistDirtyWishlists(ctx context.Context) {
	for _, sum := range d.searchMgr.List() {
		if strings.HasPrefix(sum.ID, wishlistSessionPrefix) && sum.HitCount > 0 {
			d.persistWishlistSession(ctx, sum.ID)
		}
	}
}

func (d *Daemon) persistWishlistSession(ctx context.Context, sessID string) {
	wID, ok := strings.CutPrefix(sessID, wishlistSessionPrefix)
	if !ok || wID == "" {
		return
	}
	sess, found := d.searchMgr.Get(sessID)
	if !found || sess.Mode != search.ModeWishlist {
		return
	}

	resps, rev, lastHitAt := sess.ExportResponses(maxPersistedWishlistHits)
	if len(resps) == 0 {
		return
	}

	d.wishlistPersistMu.Lock()
	if rev <= d.wishlistPersistedRev[wID] {
		d.wishlistPersistMu.Unlock()
		return
	}
	d.wishlistPersistMu.Unlock()

	seenAt := lastHitAt
	if seenAt.IsZero() {
		seenAt = time.Now().UTC()
	}
	rows := make([]store.WishlistResultRecord, 0, len(resps)*4)
	for _, pr := range resps {
		for _, f := range pr.Files {
			rows = append(rows, store.WishlistResultRecord{
				WishlistID:    wID,
				Username:      pr.Username,
				Country:       pr.Country,
				UploadSpeed:   pr.UploadSpeed,
				QueueLen:      pr.QueueLen,
				SlotAvailable: pr.SlotAvailable,
				VirtPath:      f.VirtPath,
				Size:          f.Size,
				Duration:      f.Duration,
				Bitrate:       f.Bitrate,
				SampleRate:    f.SampleRate,
				BitDepth:      f.BitDepth,
				IsVBR:         f.IsVBR,
				IsPrivate:     f.IsPrivate,
				SeenAt:        seenAt,
			})
		}
	}
	if err := d.db.UpsertWishlistResults(ctx, wID, rows, maxPersistedWishlistHits); err != nil {
		if ctx.Err() == nil {
			d.log.Debug("persist wishlist results", "wishlist_id", wID, "err", err)
		}
		return
	}

	d.wishlistPersistMu.Lock()
	if rev > d.wishlistPersistedRev[wID] {
		d.wishlistPersistedRev[wID] = rev
	}
	d.wishlistPersistMu.Unlock()
}

func (d *Daemon) clearWishlistPersistedResults(ctx context.Context, wishlistID string) {
	d.wishlistPersistMu.Lock()
	delete(d.wishlistPersistedRev, wishlistID)
	d.wishlistPersistMu.Unlock()
	if err := d.db.DeleteWishlistResults(ctx, wishlistID); err != nil && ctx.Err() == nil {
		d.log.Warn("clear wishlist persisted results", "wishlist_id", wishlistID, "err", err)
	}
}

func (d *Daemon) restoreWishlists(ctx context.Context) error {
	entries, err := d.db.ListWishlists(ctx)
	if err != nil {
		return err
	}
	for _, w := range entries {
		rows, err := d.db.ListWishlistResults(ctx, w.ID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		sess, _, err := d.searchMgr.EnsureWishlistSession(wishlistSessionPrefix+w.ID, w.Query)
		if err != nil {
			continue
		}
		var (
			resps     []search.PeerResponse
			byPeer    = make(map[string]int)
			lastHitAt time.Time
		)
		for _, r := range rows {
			idx, ok := byPeer[r.Username]
			if !ok {
				idx = len(resps)
				byPeer[r.Username] = idx
				resps = append(resps, search.PeerResponse{
					Username:      r.Username,
					Country:       r.Country,
					UploadSpeed:   r.UploadSpeed,
					QueueLen:      r.QueueLen,
					SlotAvailable: r.SlotAvailable,
				})
			}
			resps[idx].Files = append(resps[idx].Files, search.ResponseFile{
				VirtPath:   r.VirtPath,
				Size:       r.Size,
				Duration:   r.Duration,
				Bitrate:    r.Bitrate,
				SampleRate: r.SampleRate,
				BitDepth:   r.BitDepth,
				IsVBR:      r.IsVBR,
				IsPrivate:  r.IsPrivate,
			})
			if r.SeenAt.After(lastHitAt) {
				lastHitAt = r.SeenAt
			}
		}
		sess.Restore(resps, lastHitAt)
		d.wishlistPersistedRev[w.ID] = sess.Summary().Revision
	}
	return nil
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
		return err
	}
	numFolders, numFiles := cat.Stats(cfg.RevealBuddyShares)
	d.log.Info("share scan finished", "files", numFiles, "folders", numFolders, "duration_ms", time.Since(scanStart).Milliseconds())
	d.rebuildBrowseCache(cat, cfg.RevealBuddyShares)

	now := time.Now().UTC()
	d.sharesMu.Lock()
	d.lastScanAt = &now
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
			d.netMu.Lock()
			if err != nil {
				d.netErr = err.Error()
			} else if state == slsk.StateOnline || state == slsk.StateDisconnected {
				d.netErr = ""
			}
			errText := d.netErr
			d.netMu.Unlock()

			cfg := d.snapshotConfig()
			if state != slsk.StateOnline {
				d.setWishlistInterval(0)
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
				State:      state.String(),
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
				for _, room := range cfg.AutoJoinRooms {
					if strings.TrimSpace(room) != "" {
						_ = nm.SendServer(ctx, &slsk.JoinRoom{RoomName: room})
					}
				}
			})
		},

		OnFileSearchRequest: func(ctx context.Context, source slsk.MessageType, username string, token uint32, query string) {
			if d.shuttingDown.Load() {
				return
			}
			nm := d.currentNet()
			if nm == nil {
				return
			}
			select {
			case d.searchReplyCh <- searchReplyTask{nm: nm, source: source, username: username, token: token, query: query}:
			default:
				d.log.Debug("inbound search query dropped", "src", source, "user", username, "token", token, "query", query, "reason", "queue_full")
			}
		},

		OnFileSearchResponse: func(username string, msg *slsk.FileSearchResponse) {
			if d.shuttingDown.Load() {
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
				d.notifyBrowseProgress(username)
			}
			complete := func(err error) {
				if err != nil {
					d.failBrowseWaiters(username, err)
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
			d.failBrowseWaiters(username, err)
		},

		OnFolderContentsResponse: func(username string, msg *slsk.FolderContentsResponse) {
			if msg == nil {
				return
			}
			key := folderWaiterKey(username, msg.FolderPath)
			tokKey := folderTokenKey{username: username, token: msg.Token}
			d.userMetaMu.Lock()
			var pathWaiters, tokWaiters []chan *slsk.FolderContentsResponse
			if msg.FolderPath != "" {
				pathWaiters = d.folderWaiters[key]
				delete(d.folderWaiters, key)
			}
			if msg.Token != 0 {
				tokWaiters = d.folderTokenWaiters[tokKey]
				delete(d.folderTokenWaiters, tokKey)
			}
			d.userMetaMu.Unlock()
			sent := make(map[chan *slsk.FolderContentsResponse]struct{}, len(pathWaiters)+len(tokWaiters))
			for _, ch := range pathWaiters {
				sent[ch] = struct{}{}
				ch <- msg
			}
			for _, ch := range tokWaiters {
				if _, ok := sent[ch]; ok {
					continue
				}
				ch <- msg
			}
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
			d.setWishlistInterval(time.Duration(seconds) * time.Second)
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
				pic, picErr = readUserInfoPicture(cfg.UserInfoPicture, maxUserInfoPictureBytes)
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
			d.userMetaMu.Lock()
			d.userInfo[username] = msg
			waiters := d.userInfoWaiters[username]
			delete(d.userInfoWaiters, username)
			d.userMetaMu.Unlock()
			for _, ch := range waiters {
				ch <- msg
			}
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
				Room:       msg.RoomName,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: msg.Username == d.snapshotConfig().Username,
				Timestamp:  now.Unix(),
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
			d.broker.Publish(events.TypePrivateMessage, events.PrivateMessagePayload{
				ID:         id,
				Peer:       msg.Username,
				Sender:     msg.Username,
				Body:       msg.Message,
				IsOutgoing: false,
				Timestamp:  ts.Unix(),
			})
		},

		OnJoinRoom: func(msg *slsk.JoinRoom) {
			d.roomsMu.Lock()
			d.joinedRooms[msg.RoomName] = struct{}{}
			d.roomsMu.Unlock()
		},

		OnLeaveRoom: func(room string) {
			d.roomsMu.Lock()
			delete(d.joinedRooms, room)
			d.roomsMu.Unlock()
		},

		OnRoomList: func(msg *slsk.RoomList) {
			d.log.Debug("received room list", "count", len(msg.Rooms))
			rooms := make([]api.RoomInfo, 0, len(msg.Rooms))
			for _, r := range msg.Rooms {
				rooms = append(rooms, api.RoomInfo{Name: r.Name, Users: r.NumUsers})
			}
			d.roomsMu.Lock()
			d.availableRooms = rooms
			d.roomsMu.Unlock()
		},

		OnUserStatus: func(msg *slsk.GetUserStatus) {
			online := msg.Status != slsk.StatusOffline
			d.userMetaMu.Lock()
			st := d.userStats[msg.Username]
			st.HasStatus = true
			st.Status = msg.Status
			d.userStats[msg.Username] = st
			d.userMetaMu.Unlock()
			d.transferMgr.HandleUserStatus(context.Background(), msg.Username, online)
		},

		OnUserStats: func(msg *slsk.GetUserStats) {
			d.userMetaMu.Lock()
			prev := d.userStats[msg.Username]
			next := msg.Stats
			if !next.HasStatus && prev.HasStatus {
				next.HasStatus = true
				next.Status = prev.Status
			}
			d.userStats[msg.Username] = next
			d.userMetaMu.Unlock()
		},

		OnWatchUser: func(msg *slsk.WatchUser) {
			if msg.Exists && msg.Stats != nil {
				d.userMetaMu.Lock()
				d.userStats[msg.Username] = *msg.Stats
				d.userMetaMu.Unlock()
			}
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

func (d *Daemon) notifyBrowseProgress(username string) {
	d.userMetaMu.RLock()
	waiters := d.browseWaiters[username]
	for _, w := range waiters {
		select {
		case w.progressCh <- struct{}{}:
		default:
		}
	}
	d.userMetaMu.RUnlock()
}

func (d *Daemon) publishBrowseTree(username string, tree *browse.Tree) {
	d.browseMgr.Set(tree)

	d.userMetaMu.Lock()
	waiters := d.browseWaiters[username]
	delete(d.browseWaiters, username)
	d.userMetaMu.Unlock()
	for _, w := range waiters {
		w.ch <- browseResult{tree: tree}
	}

	d.broker.Publish(events.TypeBrowseUpdated, api.BrowseUpdatedEvent{
		Username:    username,
		FolderCount: tree.FolderCount(),
	})
}

func (d *Daemon) failBrowseWaiters(username string, err error) {
	if err == nil {
		return
	}
	d.userMetaMu.Lock()
	waiters := d.browseWaiters[username]
	delete(d.browseWaiters, username)
	d.userMetaMu.Unlock()
	for _, w := range waiters {
		w.ch <- browseResult{err: err}
	}
}

func folderWaiterKey(username, folderPath string) string {
	return username + "\x00" + slsk.NormalizeFolderKey(folderPath)
}

func (d *Daemon) handleDownloadLifecycle(ctx context.Context, stage, username, virtPath string) {
	cfg := d.snapshotConfig()
	if cfg.AutoBuddyOnDownload == "" || cfg.AutoBuddyOnDownload == "off" || cfg.AutoBuddyOnDownload != stage {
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
