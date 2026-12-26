package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/metadata"
	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/shares"
	"github.com/powerstomp/solly/internal/slsk"
	"github.com/powerstomp/solly/internal/store"
	"github.com/powerstomp/solly/internal/transfers"
)

// metaCacheAdapter bridges store.DB to shares.MetadataCache, shares.MetadataBatchLookup, and shares.MetadataPruner.
type metaCacheAdapter struct {
	db *store.DB
}

func (a metaCacheAdapter) GetMetadata(ctx context.Context, realPath string) (shares.CachedMetadata, bool, error) {
	rec, ok, err := a.db.GetMetadata(ctx, realPath)
	if err != nil || !ok {
		return shares.CachedMetadata{}, ok, err
	}
	return toCachedMeta(rec), true, nil
}

func (a metaCacheAdapter) GetMetadataBatch(ctx context.Context, realPaths []string) (map[string]shares.CachedMetadata, error) {
	recs, err := a.db.GetMetadataBatch(ctx, realPaths)
	if err != nil {
		return nil, err
	}
	out := make(map[string]shares.CachedMetadata, len(recs))
	for p, rec := range recs {
		out[p] = toCachedMeta(rec)
	}
	return out, nil
}

func (a metaCacheAdapter) PutMetadataBatch(ctx context.Context, items []shares.CachedMetadata) error {
	recs := make([]store.MetadataRecord, len(items))
	for i, it := range items {
		recs[i] = store.MetadataRecord{
			RealPath:   it.RealPath,
			MtimeNs:    it.MtimeNs,
			Size:       it.Size,
			Duration:   it.Duration,
			Bitrate:    it.Bitrate,
			SampleRate: it.SampleRate,
			BitDepth:   it.BitDepth,
			Flags:      it.Flags,
		}
	}
	return a.db.UpsertMetadataBatch(ctx, recs)
}

func (a metaCacheAdapter) ForEachCachedPath(ctx context.Context, fn func(realPath string) error) error {
	return a.db.ForEachMetadataPath(ctx, fn)
}

func (a metaCacheAdapter) DeleteMetadataBatch(ctx context.Context, realPaths []string) error {
	return a.db.DeleteMetadataBatch(ctx, realPaths)
}

func toCachedMeta(rec store.MetadataRecord) shares.CachedMetadata {
	return shares.CachedMetadata{
		RealPath:   rec.RealPath,
		MtimeNs:    rec.MtimeNs,
		Size:       rec.Size,
		Duration:   rec.Duration,
		Bitrate:    rec.Bitrate,
		SampleRate: rec.SampleRate,
		BitDepth:   rec.BitDepth,
		Flags:      rec.Flags,
	}
}

// metaParserAdapter bridges internal/metadata to shares.MetadataParser.
type metaParserAdapter struct{}

func (metaParserAdapter) ParseAudio(path string) (shares.AudioMeta, error) {
	info, err := metadata.ParseFile(path)
	if err != nil {
		return shares.AudioMeta{}, err
	}
	var flags uint8
	if info.IsVBR {
		flags |= shares.FlagVBR
	}
	if info.IsLossless {
		flags |= shares.FlagLossless
	}
	return shares.AudioMeta{
		Duration:   info.Duration,
		Bitrate:    info.Bitrate,
		SampleRate: info.SampleRate,
		BitDepth:   info.BitDepth,
		Flags:      flags,
	}, nil
}

// transferStoreAdapter bridges store.DB to transfers.TransferStore.
type transferStoreAdapter struct {
	db *store.DB
}

func (a transferStoreAdapter) UpsertTransfer(ctx context.Context, rec transfers.PersistenceRecord) error {
	return a.db.UpsertTransfer(ctx, store.TransferRecord{
		ID:        rec.ID,
		Direction: uint8(rec.Dir),
		State:     uint8(rec.State),
		Username:  rec.Username,
		VirtPath:  rec.VirtPath,
		LocalPath: rec.LocalPath,
		Size:      rec.Size,
		BytesDone: rec.BytesDone,
		Error:     rec.Err,
		CreatedAt: rec.CreatedAt,
		UpdatedAt: rec.UpdatedAt,
	})
}

func (a transferStoreAdapter) UpdateTransferProgress(ctx context.Context, id string, state transfers.State, bytesDone uint64, localPath, errMsg string, updatedAt time.Time) error {
	err := a.db.UpdateTransferState(ctx, store.TransferCheckpoint{
		ID:        id,
		State:     uint8(state),
		BytesDone: bytesDone,
		LocalPath: localPath,
		Error:     errMsg,
		UpdatedAt: updatedAt,
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

func (a transferStoreAdapter) UpdateTransferCheckpoints(ctx context.Context, cps []transfers.PersistenceRecord) error {
	if len(cps) == 0 {
		return nil
	}
	out := make([]store.TransferCheckpoint, len(cps))
	for i, c := range cps {
		out[i] = store.TransferCheckpoint{
			ID:        c.ID,
			State:     uint8(c.State),
			BytesDone: c.BytesDone,
			LocalPath: c.LocalPath,
			Error:     c.Err,
			UpdatedAt: c.UpdatedAt,
		}
	}
	return a.db.UpdateTransferCheckpoints(ctx, out)
}

func (a transferStoreAdapter) GetTransfer(ctx context.Context, id string) (transfers.PersistenceRecord, bool, error) {
	rec, ok, err := a.db.GetTransfer(ctx, id)
	if err != nil || !ok {
		return transfers.PersistenceRecord{}, ok, err
	}
	return persistenceRecordsFromStore([]store.TransferRecord{rec})[0], true, nil
}

func (a transferStoreAdapter) DeleteTransfer(ctx context.Context, id string) error {
	err := a.db.DeleteTransfer(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

func (a transferStoreAdapter) ListActiveTransfers(ctx context.Context) ([]transfers.PersistenceRecord, error) {
	rows, err := a.db.ListActiveTransfers(ctx, uint8(transfers.StateCompleted))
	if err != nil {
		return nil, err
	}
	return persistenceRecordsFromStore(rows), nil
}

func (a transferStoreAdapter) QueryTransfersPage(
	ctx context.Context,
	dir transfers.Direction,
	q transfers.HistoryQuery,
) ([]transfers.PersistenceRecord, int, int, transfers.TransferStateCounts, error) {
	var statePtr *uint8
	if q.State != nil {
		s := uint8(*q.State)
		statePtr = &s
	}
	res, err := a.db.QueryTransfersPage(ctx, store.TransferPageQuery{
		Direction: uint8(dir),
		State:     statePtr,
		UserQuery: q.UserQuery,
		Grouped:   q.Grouped,
		Sort:      q.Sort,
		Dir:       q.Dir,
		Limit:     q.Limit,
		Offset:    q.Offset,
	})
	if err != nil {
		return nil, 0, 0, transfers.TransferStateCounts{}, err
	}
	counts := transfers.TransferStateCounts{
		All:          res.Counts.All,
		Transferring: res.Counts.Transferring,
		Queued:       res.Counts.Queued,
		Paused:       res.Counts.Paused,
		Completed:    res.Counts.Completed,
		Errored:      res.Counts.Errored,
	}
	return persistenceRecordsFromStore(res.Items), res.Total, res.TotalUsers, counts, nil
}

func (a transferStoreAdapter) DeleteTransferByDir(ctx context.Context, dir transfers.Direction, id string) (bool, error) {
	rec, ok, err := a.db.GetTransfer(ctx, id)
	if err != nil {
		return false, err
	}
	if !ok || rec.Direction != uint8(dir) {
		return false, nil
	}
	if err := a.db.DeleteTransfer(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (a transferStoreAdapter) DeleteTransfersFiltered(ctx context.Context, dir transfers.Direction, states []transfers.State, userQuery string) error {
	rawStates := make([]uint8, len(states))
	for i, s := range states {
		rawStates[i] = uint8(s)
	}
	_, err := a.db.DeleteTransfersFiltered(ctx, uint8(dir), rawStates, userQuery)
	return err
}

func persistenceRecordsFromStore(rows []store.TransferRecord) []transfers.PersistenceRecord {
	out := make([]transfers.PersistenceRecord, len(rows))
	for i, r := range rows {
		out[i] = transfers.PersistenceRecord{
			ID:        r.ID,
			Dir:       transfers.Direction(r.Direction),
			State:     transfers.State(r.State),
			Username:  r.Username,
			VirtPath:  r.VirtPath,
			LocalPath: r.LocalPath,
			Size:      r.Size,
			BytesDone: r.BytesDone,
			Err:       r.Error,
			CreatedAt: r.CreatedAt,
			UpdatedAt: r.UpdatedAt,
		}
	}
	return out
}

// shareResolverAdapter bridges shares.Store to transfers.ShareOpener.
type shareResolverAdapter struct {
	shares *shares.Store
}

func (a shareResolverAdapter) StatUpload(_ string, virtPath string, isBuddy bool) (uint64, error) {
	cat := a.shares.Current()
	if cat == nil {
		return 0, transfers.ErrFileNotShared
	}
	tier := shares.PermPublic
	if isBuddy {
		tier = shares.PermBuddy
	}
	size, err := cat.StatUpload(virtPath, tier)
	if err != nil {
		return 0, mapShareUploadError(err)
	}
	return size, nil
}

func (a shareResolverAdapter) OpenUpload(_ string, virtPath string, isBuddy bool) (*os.File, uint64, error) {
	cat := a.shares.Current()
	if cat == nil {
		return nil, 0, transfers.ErrFileNotShared
	}
	tier := shares.PermPublic
	if isBuddy {
		tier = shares.PermBuddy
	}
	f, size, err := cat.OpenUpload(virtPath, tier)
	if err != nil {
		return nil, 0, mapShareUploadError(err)
	}
	return f, size, nil
}

func mapShareUploadError(err error) error {
	if errors.Is(err, shares.ErrFileNotShared) {
		return transfers.ErrFileNotShared
	}
	return errors.Join(transfers.ErrFileReadError, err)
}

// peerPolicyCache caches buddy/ban/ignore peer flags for lock-free hot checks.
type peerPolicyCache struct {
	mu      sync.RWMutex
	buddies map[string]bool
	banned  map[string]bool
	ignored map[string]bool
}

func newPeerPolicyCache() *peerPolicyCache {
	return &peerPolicyCache{
		buddies: make(map[string]bool),
		banned:  make(map[string]bool),
		ignored: make(map[string]bool),
	}
}

func (p *peerPolicyCache) LoadFromRecords(recs []store.PeerRecord) {
	p.mu.Lock()
	clear(p.buddies)
	clear(p.banned)
	clear(p.ignored)
	for _, r := range recs {
		if r.IsBuddy {
			p.buddies[r.Username] = true
		}
		if r.IsBanned {
			p.banned[r.Username] = true
		}
		if r.IsIgnored {
			p.ignored[r.Username] = true
		}
	}
	p.mu.Unlock()
}

func (p *peerPolicyCache) UpdateFlags(username string, isBuddy, isBanned, isIgnored bool) {
	p.mu.Lock()
	if isBuddy {
		p.buddies[username] = true
	} else {
		delete(p.buddies, username)
	}
	if isBanned {
		p.banned[username] = true
	} else {
		delete(p.banned, username)
	}
	if isIgnored {
		p.ignored[username] = true
	} else {
		delete(p.ignored, username)
	}
	p.mu.Unlock()
}

func (p *peerPolicyCache) Remove(username string) {
	p.mu.Lock()
	delete(p.buddies, username)
	delete(p.banned, username)
	delete(p.ignored, username)
	p.mu.Unlock()
}

func (p *peerPolicyCache) IsBuddy(username string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.buddies[username]
}

func (p *peerPolicyCache) IsBanned(username string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.banned[username]
}

func (p *peerPolicyCache) IsIgnored(username string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ignored[username]
}

func (p *peerPolicyCache) TierFor(username string) shares.PermTier {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.banned[username] {
		return shares.PermBanned
	}
	if p.buddies[username] {
		return shares.PermBuddy
	}
	return shares.PermPublic
}

// transferPolicyAdapter bridges daemon peer policy and live user status to transfers.PeerPolicy.
type transferPolicyAdapter struct {
	d *Daemon
}

func (a transferPolicyAdapter) IsBuddy(username string) bool {
	return a.d.policy.IsBuddy(username)
}

func (a transferPolicyAdapter) IsBanned(username string) bool {
	return a.d.policy.IsBanned(username)
}

func (a transferPolicyAdapter) IsOnline(username string) bool {
	return a.d.peers.IsOnline(username)
}

// transferNetAdapter routes PeerSender + FileConnector calls to the active slsk.NetManager.
type transferNetAdapter struct {
	d *Daemon
}

func (a transferNetAdapter) SendQueueUpload(ctx context.Context, username, virtPath string) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	err := nm.SendPeer(ctx, username, &slsk.QueueUpload{FilePath: virtPath})
	if errors.Is(err, slsk.ErrUserOffline) {
		return fmt.Errorf("%w: %w", transfers.ErrUserOffline, err)
	}
	return err
}

func (a transferNetAdapter) SendPlaceInQueueRequest(ctx context.Context, username, virtPath string) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendPeer(ctx, username, &slsk.PlaceInQueueRequest{FilePath: virtPath})
}

func (a transferNetAdapter) SendPlaceInQueueResponse(ctx context.Context, username, virtPath string, place uint32) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendPeer(ctx, username, &slsk.PlaceInQueueResponse{FilePath: virtPath, Place: place})
}

func (a transferNetAdapter) SendTransferRequest(ctx context.Context, username string, dir transfers.Direction, token uint32, virtPath string, size uint64) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	sdir := slsk.TransferDownload
	if dir == transfers.DirUpload {
		sdir = slsk.TransferUpload
	}
	return nm.SendPeer(ctx, username, &slsk.TransferRequest{
		Direction: sdir,
		Token:     token,
		FilePath:  virtPath,
		FileSize:  size,
	})
}

func (a transferNetAdapter) SendTransferResponse(ctx context.Context, username string, token uint32, allowed bool, reason string) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendPeer(ctx, username, &slsk.TransferResponse{
		Token:   token,
		Allowed: allowed,
		Reason:  reason,
	})
}

func (a transferNetAdapter) SendUploadDenied(ctx context.Context, username, virtPath, reason string) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendPeer(ctx, username, &slsk.UploadDenied{FilePath: virtPath, Reason: reason})
}

func (a transferNetAdapter) SendUploadFailed(ctx context.Context, username, virtPath string) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendPeer(ctx, username, &slsk.UploadFailed{FilePath: virtPath})
}

func (a transferNetAdapter) SendUploadSpeed(ctx context.Context, speedBps uint32) error {
	nm := a.d.currentNet()
	if nm == nil {
		return slsk.ErrNotConnected
	}
	return nm.SendServer(ctx, &slsk.SendUploadSpeed{Speed: speedBps})
}

func (a transferNetAdapter) DialFile(ctx context.Context, username string, token uint32) (net.Conn, error) {
	nm := a.d.currentNet()
	if nm == nil {
		return nil, slsk.ErrNotConnected
	}
	return nm.DialFile(ctx, username, token)
}

// searchEventAdapter maps search.UpdatedEvent into events.SearchUpdatedPayload with session Query.
type searchEventAdapter struct {
	d *Daemon
}

func (a searchEventAdapter) Publish(typ events.Type, payload any) {
	if typ == events.TypeSearchUpdated {
		if ev, ok := payload.(search.UpdatedEvent); ok {
			var query string
			var prefMatches int
			wID := ev.WishlistID
			mode := searchModeName(ev.Mode)
			if sess, found := a.d.searchMgr.Get(ev.SessionID); found {
				sum := sess.Summary()
				query = sum.Query
				if wID == "" {
					wID = sum.WishlistID
				}
				mode = searchModeName(sum.Mode)
				cfg := a.d.snapshotConfig()
				prefMatches = sess.PreferredMatchCount(cfg.SearchRankSpec, cfg.SearchRankCutoff, a.d.policy.IsBuddy)
			}
			a.d.broker.Publish(typ, events.SearchUpdatedPayload{
				ID:               ev.SessionID,
				WishlistID:       wID,
				Mode:             mode,
				Token:            ev.Token,
				Query:            query,
				HitCount:         ev.HitCount,
				PeerCount:        ev.PeerCount,
				PreferredMatches: prefMatches,
				Revision:         ev.Revision,
				Idle:             ev.Idle,
			})
			if ev.Idle && ev.HitCount > 0 && wID != "" {
				a.d.wishlist.SchedulePersist(ev.SessionID)
			}
			return
		}
	}
	a.d.broker.Publish(typ, payload)
}

func transfersConfigFromApp(cfg config.Config) transfers.Config {
	tc := transfers.DefaultConfig()
	tc.DownloadDir = cfg.DownloadDir
	tc.IncompleteDir = cfg.IncompleteDir
	tc.DownloadPathTemplate = cfg.DownloadPathTemplate
	tc.UploadSlots = max(cfg.UploadSlots, 1)
	tc.QueueFileLimit = cfg.MaxUserQueueFiles
	tc.QueueSizeLimitMB = cfg.MaxQueueSize
	tc.PreferFriends = cfg.PreferBuddies
	tc.FriendsNoLimits = cfg.BuddiesNoLimits
	tc.DownloadLimitKBps = uint64(max(cfg.MaxDownloadSpeedKBps, 0))
	tc.UploadLimitKBps = uint64(max(cfg.MaxUploadSpeedKBps, 0))
	if cfg.TransferIdleTimeoutSec > 0 {
		tc.TransferIdleTimeout = time.Duration(cfg.TransferIdleTimeoutSec) * time.Second
	}
	return tc
}

func shareRootsFromConfig(cfg config.Config) []shares.ShareRoot {
	roots := make([]shares.ShareRoot, len(cfg.Shares))
	for i, s := range cfg.Shares {
		tier := shares.PermPublic
		if s.BuddyOnly {
			tier = shares.PermBuddy
		}
		roots[i] = shares.ShareRoot{
			VirtualName:   s.VirtualName,
			VirtualPrefix: s.VirtualPrefix(),
			RealPath:      s.Path,
			Tier:          tier,
		}
	}
	return roots
}
