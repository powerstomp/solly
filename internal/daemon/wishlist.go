package daemon

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/slsk"
	"github.com/powerstomp/solly/internal/store"
)

// wishlistRunner manages periodic wishlist auto-searches and debounced persistence
// of wishlist result revisions.
type wishlistRunner struct {
	log        *slog.Logger
	db         *store.DB
	searchMgr  *search.Manager
	bg         *bgGroup
	currentNet func() *slsk.NetManager

	mu           sync.Mutex
	cancel       context.CancelFunc
	lastID       string
	interval     time.Duration
	lastRunAt    time.Time
	hook         func(time.Duration)
	persistMu    sync.Mutex
	persistedRev map[string]uint64
}

func newWishlistRunner(
	log *slog.Logger,
	db *store.DB,
	searchMgr *search.Manager,
	bg *bgGroup,
	currentNet func() *slsk.NetManager,
) *wishlistRunner {
	return &wishlistRunner{
		log:          log,
		db:           db,
		searchMgr:    searchMgr,
		bg:           bg,
		currentNet:   currentNet,
		persistedRev: make(map[string]uint64),
	}
}

func (w *wishlistRunner) SetHook(fn func(time.Duration)) {
	w.mu.Lock()
	w.hook = fn
	w.mu.Unlock()
}

func (w *wishlistRunner) SetInterval(interval time.Duration) {
	parent := w.bg.Context()
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.interval = max(interval, 0)
	if interval <= 0 || w.bg.Closing() {
		w.mu.Unlock()
		return
	}
	w.lastRunAt = time.Now().UTC()
	loopCtx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	hook := w.hook
	w.mu.Unlock()

	if hook != nil {
		hook(interval)
	}
	if !w.bg.Spawn(func(_ context.Context) {
		w.runLoop(loopCtx, interval)
	}) {
		cancel()
	}
}

func (w *wishlistRunner) Stop() {
	w.SetInterval(0)
}

func (w *wishlistRunner) runLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runNextSearch(ctx)
		}
	}
}

func (w *wishlistRunner) runNextSearch(ctx context.Context) {
	if w.bg.Closing() {
		return
	}
	nm := w.currentNet()
	if nm == nil || nm.State() != slsk.StateOnline {
		return
	}

	entries, err := w.db.ListWishlists(ctx)
	if err != nil || len(entries) == 0 {
		return
	}

	w.mu.Lock()
	entry, ok := pickNextAutoWishlist(entries, w.lastID)
	if ok {
		w.lastID = entry.ID
		w.lastRunAt = time.Now().UTC()
	}
	w.mu.Unlock()
	if !ok {
		return
	}

	sess, prevToken, err := w.searchMgr.EnsureWishlistSession(wishlistSessionPrefix+entry.ID, entry.Query)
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
		w.log.Warn("send wishlist search", "id", entry.ID, "err", err)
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

func (w *wishlistRunner) ScheduleInfo() (intervalSec int, nextRunAt *time.Time) {
	w.mu.Lock()
	iv := w.interval
	last := w.lastRunAt
	running := w.cancel != nil
	w.mu.Unlock()
	if iv <= 0 {
		return 0, nil
	}
	sec := int(iv / time.Second)
	if !running || last.IsZero() {
		return sec, nil
	}
	next := last.Add(iv).UTC()
	return sec, &next
}

func (w *wishlistRunner) OpenSession(ctx context.Context, entry store.WishlistEntry) (*search.Session, error) {
	sessID := wishlistSessionPrefix + entry.ID
	existing, had := w.searchMgr.GetByWishlistID(entry.ID)
	if !had {
		existing, had = w.searchMgr.Get(sessID)
	}
	if had {
		sum := existing.Summary()
		if sum.Query == strings.TrimSpace(entry.Query) && sum.Mode == search.ModeWishlist && sum.HitCount > 0 {
			return existing, nil
		}
		sessID = sum.ID
	}

	sess, prevToken, err := w.searchMgr.EnsureWishlistSession(sessID, entry.Query)
	if err != nil {
		return nil, err
	}
	nm := w.currentNet()
	if nm != nil {
		if prevToken != 0 {
			nm.UnregisterSearchToken(prevToken)
		}
		if nm.State() == slsk.StateOnline {
			if err := nm.SendServer(ctx, &slsk.WishlistSearch{
				Token:      sess.Token,
				SearchTerm: sess.Query,
			}); err != nil && ctx.Err() == nil {
				w.log.Warn("send wishlist search", "id", entry.ID, "err", err)
			}
		}
	}
	return sess, nil
}

func (w *wishlistRunner) SchedulePersist(sessID string) {
	w.bg.Spawn(func(ctx context.Context) {
		w.PersistSession(ctx, sessID)
	})
}

func (w *wishlistRunner) PersistDirty(ctx context.Context) {
	for _, sum := range w.searchMgr.List() {
		if sum.WishlistID != "" && sum.HitCount > 0 {
			w.PersistSession(ctx, sum.ID)
		}
	}
}

func (w *wishlistRunner) PersistSession(ctx context.Context, sessID string) {
	sess, found := w.searchMgr.Get(sessID)
	if !found {
		return
	}
	sum := sess.Summary()
	wID := sum.WishlistID
	if wID == "" {
		var ok bool
		wID, ok = strings.CutPrefix(sessID, wishlistSessionPrefix)
		if !ok || wID == "" {
			return
		}
	}
	if sum.Mode != search.ModeWishlist {
		return
	}

	resps, rev, lastHitAt := sess.ExportResponses(maxPersistedWishlistHits)
	if len(resps) == 0 {
		return
	}

	w.persistMu.Lock()
	if rev <= w.persistedRev[wID] {
		w.persistMu.Unlock()
		return
	}
	w.persistMu.Unlock()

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
	if err := w.db.UpsertWishlistResults(ctx, wID, rows, maxPersistedWishlistHits); err != nil {
		if ctx.Err() == nil {
			w.log.Debug("persist wishlist results", "wishlist_id", wID, "err", err)
		}
		return
	}

	w.persistMu.Lock()
	if rev > w.persistedRev[wID] {
		w.persistedRev[wID] = rev
	}
	w.persistMu.Unlock()
}

func (w *wishlistRunner) ForgetPersistedRev(wishlistID string) {
	w.persistMu.Lock()
	delete(w.persistedRev, wishlistID)
	w.persistMu.Unlock()
}

func (w *wishlistRunner) ClearPersistedResults(ctx context.Context, wishlistID string) {
	w.ForgetPersistedRev(wishlistID)
	if err := w.db.DeleteWishlistResults(ctx, wishlistID); err != nil && ctx.Err() == nil {
		w.log.Warn("clear wishlist persisted results", "wishlist_id", wishlistID, "err", err)
	}
}

func (w *wishlistRunner) Restore(ctx context.Context) error {
	entries, err := w.db.ListWishlists(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		rows, err := w.db.ListWishlistResults(ctx, entry.ID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		sess, _, err := w.searchMgr.EnsureWishlistSession(wishlistSessionPrefix+entry.ID, entry.Query)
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
		w.persistedRev[entry.ID] = sess.Summary().Revision
	}
	return nil
}
