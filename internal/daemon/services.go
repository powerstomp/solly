package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/powerstomp/solly/internal/api"
	"github.com/powerstomp/solly/internal/browse"
	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/dlpath"
	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/shares"
	"github.com/powerstomp/solly/internal/slsk"
	"github.com/powerstomp/solly/internal/store"
	"github.com/powerstomp/solly/internal/transfers"
)

func entriesToSharedFiles(entries []shares.FileEntry) []slsk.SharedFile {
	return entriesToSharedFilesWithPath(entries, false)
}

func entriesToBaseSharedFiles(entries []shares.FileEntry) []slsk.SharedFile {
	return entriesToSharedFilesWithPath(entries, true)
}

func folderFilesToShareFolders(folders []shares.FolderFiles) []slsk.ShareFolder {
	if len(folders) == 0 {
		return nil
	}
	out := make([]slsk.ShareFolder, len(folders))
	for i, f := range folders {
		out[i] = slsk.ShareFolder{
			Path:  f.Path,
			Files: entriesToBaseSharedFiles(f.Files),
		}
	}
	return out
}

func catalogFileAttrs(duration, bitrate, sampleRate uint32, bitDepth, flags uint8) slsk.FileAttributes {
	var attrs slsk.FileAttributes
	isLossless := flags&shares.FlagLossless != 0 || bitDepth > 0
	if isLossless {
		attrs.Length = duration
		attrs.SampleRate = sampleRate
		attrs.BitDepth = uint32(bitDepth)
		if duration > 0 || sampleRate > 0 || bitDepth > 0 {
			attrs.Present |= slsk.AttrPresentLength
		}
		if sampleRate > 0 {
			attrs.Present |= slsk.AttrPresentSampleRate
		}
		if bitDepth > 0 {
			attrs.Present |= slsk.AttrPresentBitDepth
		}
		return attrs
	}
	attrs.Bitrate = bitrate
	attrs.Length = duration
	if flags&shares.FlagVBR != 0 {
		attrs.VBR = 1
	}
	if bitrate > 0 {
		attrs.Present |= slsk.AttrPresentBitrate | slsk.AttrPresentVBR
	}
	if duration > 0 || bitrate > 0 {
		attrs.Present |= slsk.AttrPresentLength
	}
	return attrs
}

func entriesToSharedFilesWithPath(entries []shares.FileEntry, baseOnly bool) []slsk.SharedFile {
	out := make([]slsk.SharedFile, len(entries))
	for i, e := range entries {
		wirePath := e.VirtPath
		if baseOnly {
			wirePath = shares.VirtBase(e.VirtPath)
		}
		out[i] = slsk.SharedFile{
			Code:  1,
			Path:  wirePath,
			Size:  e.Size,
			Attrs: catalogFileAttrs(e.Duration, e.Bitrate, e.SampleRate, e.BitDepth, e.Flags),
		}
	}
	return out
}

func sharedFileToSearchFile(f slsk.SharedFile, isPrivate bool) search.ResponseFile {
	return search.ResponseFile{
		VirtPath:   f.Path,
		Size:       f.Size,
		Duration:   f.Attrs.Length,
		Bitrate:    f.Attrs.Bitrate,
		SampleRate: f.Attrs.SampleRate,
		BitDepth:   uint8(f.Attrs.BitDepth),
		IsVBR:      f.Attrs.VBR != 0,
		IsPrivate:  isPrivate,
	}
}

func shareFolderToBrowse(f slsk.ShareFolder, isPrivate bool) browse.Folder {
	files := make([]browse.RemoteFile, len(f.Files))
	for i, sf := range f.Files {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(sf.Path), "."))
		files[i] = browse.RemoteFile{
			Name:       sf.Path,
			Ext:        ext,
			Size:       sf.Size,
			Duration:   sf.Attrs.Length,
			Bitrate:    sf.Attrs.Bitrate,
			SampleRate: sf.Attrs.SampleRate,
			BitDepth:   uint8(sf.Attrs.BitDepth),
			IsVBR:      sf.Attrs.VBR != 0,
		}
	}
	return browse.Folder{
		Path:      f.Path,
		IsPrivate: isPrivate,
		Files:     files,
	}
}

type connService struct {
	d *Daemon
}

func (s connService) Status(_ context.Context) api.StatusSnapshot {
	cfg := s.d.snapshotConfig()
	nm, errText := s.d.net.Snapshot()

	st := slsk.StateDisconnected
	var lp uint16
	if nm != nil {
		st = nm.State()
		lp = nm.ListenPort()
	}
	return api.StatusSnapshot{
		State:      events.ConnState(st.String()),
		Online:     st == slsk.StateOnline,
		Username:   cfg.Username,
		ServerAddr: cfg.ServerAddr,
		ListenPort: lp,
		NeedSetup:  cfg.NeedSetup(),
		Error:      errText,
	}
}

func (s connService) Connect(_ context.Context) error {
	return s.d.connectNet()
}

func (s connService) Disconnect(_ context.Context) error {
	return s.d.disconnectNet()
}

type configService struct {
	d *Daemon
}

func (s configService) Get(_ context.Context) (config.Config, error) {
	return s.d.snapshotConfig(), nil
}

func (s configService) Update(ctx context.Context, req api.ConfigUpdateRequest) (config.Config, error) {
	next := req.ToConfig().Clone()
	s.d.cfgMu.RLock()
	prev := s.d.cfg.Clone()
	s.d.cfgMu.RUnlock()

	if !req.ClearPassword && next.Password == "" {
		next.Password = prev.Password
	}
	return s.apply(ctx, prev, next)
}

func (s configService) Patch(ctx context.Context, req api.ConfigPatchRequest) (config.Config, error) {
	s.d.cfgMu.RLock()
	prev := s.d.cfg.Clone()
	s.d.cfgMu.RUnlock()

	next := req.ApplyTo(prev)
	return s.apply(ctx, prev, next)
}

func (s configService) apply(ctx context.Context, prev, next config.Config) (config.Config, error) {
	next.Normalize()
	if err := next.Validate(); err != nil {
		return config.Config{}, fmt.Errorf("%w: %w", api.ErrInvalidInput, err)
	}
	if s.d.cfgPath != "" {
		if err := next.Save(s.d.cfgPath); err != nil {
			return config.Config{}, err
		}
	}

	s.d.cfgMu.Lock()
	s.d.cfg = next.Clone()
	s.d.cfgMu.Unlock()

	s.d.transferMgr.UpdateConfig(transfersConfigFromApp(next))

	sharesChanged := !slices.Equal(prev.Shares, next.Shares) || !slices.Equal(prev.ShareFilters, next.ShareFilters)
	if sharesChanged {
		s.d.spawnBackground(func(bgCtx context.Context) {
			_ = s.d.rescanShares(bgCtx, false)
		})
	} else if prev.RevealBuddyShares != next.RevealBuddyShares {
		cat := s.d.sharesStore.Current()
		s.d.rebuildBrowseCache(cat, next.RevealBuddyShares)
		if nm := s.d.currentNet(); nm != nil && nm.State() == slsk.StateOnline && cat != nil {
			numFolders, numFiles := cat.Stats(next.RevealBuddyShares)
			_ = nm.SendServer(ctx, &slsk.SharedFoldersFiles{
				NumFolders: numFolders,
				NumFiles:   numFiles,
			})
		}
	}

	netChanged := prev.Username != next.Username ||
		prev.Password != next.Password ||
		prev.ServerAddr != next.ServerAddr ||
		prev.ListenPort != next.ListenPort ||
		prev.MaxPeers != next.MaxPeers ||
		prev.MaxBrowseFrameMB != next.MaxBrowseFrameMB ||
		prev.MaxBrowseDecompressedMB != next.MaxBrowseDecompressedMB
	if netChanged || sharesChanged {
		s.d.log.Info("configuration updated", "net_changed", netChanged, "shares_changed", sharesChanged, "server", next.ServerAddr, "slsk_port", next.ListenPort)
	}
	if netChanged {
		if s.d.currentNet() != nil {
			_ = s.d.disconnectNet()
			if !next.NeedSetup() {
				if err := s.d.connectNet(); err != nil {
					s.d.log.Warn("reconnect after config update failed", "err", err)
				}
			}
		} else if prev.NeedSetup() && !next.NeedSetup() && next.AutoConnect {
			if err := s.d.connectNet(); err != nil {
				s.d.log.Warn("auto-connect after setup failed", "err", err)
			}
		}
	}

	if s.d.broker != nil {
		s.d.broker.Publish(events.TypeConfigUpdated, events.ConfigUpdatedPayload{
			SearchRankSpec:   next.SearchRankSpec,
			SearchRankCutoff: next.SearchRankCutoff,
		})
	}

	return next, nil
}

func (s configService) GetPicture(_ context.Context) ([]byte, string, error) {
	cfg := s.d.snapshotConfig()
	if cfg.UserInfoPicture == "" {
		return nil, "", api.ErrNotFound
	}
	data, ct, err := s.d.ownProfilePictureBytes(cfg.UserInfoPicture)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", api.ErrNotFound
		}
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", api.ErrNotFound
	}
	return data, ct, nil
}

func (s configService) SetPicture(ctx context.Context, raw []byte) (config.Config, error) {
	s.d.cfgMu.RLock()
	prev := s.d.cfg.Clone()
	s.d.cfgMu.RUnlock()

	target, _, err := s.d.saveUploadedProfilePicture(prev.DataDir, raw)
	if err != nil {
		if errors.Is(err, ErrInvalidPicture) {
			return config.Config{}, fmt.Errorf("%w: %w", api.ErrInvalidInput, err)
		}
		return config.Config{}, err
	}
	next := prev.Clone()
	next.UserInfoPicture = target
	return s.apply(ctx, prev, next)
}

func (s configService) DeletePicture(ctx context.Context) (config.Config, error) {
	s.d.cfgMu.RLock()
	prev := s.d.cfg.Clone()
	s.d.cfgMu.RUnlock()

	s.d.clearOwnProfilePictureCache()
	for _, ext := range []string{".jpg", ".png"} {
		_ = os.Remove(filepath.Join(prev.DataDir, profilePicBaseName+ext))
	}
	next := prev.Clone()
	next.UserInfoPicture = ""
	return s.apply(ctx, prev, next)
}

type shareService struct {
	d *Daemon
}

func (s shareService) Summary(_ context.Context) api.SharesSummary {
	cfg := s.d.snapshotConfig()
	cat := s.d.sharesStore.Current()
	s.d.sharesMu.Lock()
	scanning := s.d.sharesScanning
	lastScan := s.d.lastScanAt
	lastDur := s.d.lastScanDurationMs
	lastErr := s.d.lastScanErr
	s.d.sharesMu.Unlock()

	fileCount, totalSize := cat.Summary()
	return api.SharesSummary{
		Roots:              slices.Clone(cfg.Shares),
		FileCount:          fileCount,
		TotalSize:          totalSize,
		Scanning:           scanning,
		LastScanAt:         lastScan,
		LastScanDurationMs: lastDur,
		Error:              lastErr,
	}
}

func (s shareService) Rescan(ctx context.Context, force bool) error {
	return s.d.rescanShares(ctx, force)
}

type searchService struct {
	d *Daemon
}

func searchModeName(m search.Mode) events.SearchMode {
	switch m {
	case search.ModeGlobal:
		return events.SearchModeGlobal
	case search.ModeRoom:
		return events.SearchModeRoom
	case search.ModeBuddy:
		return events.SearchModeBuddy
	case search.ModeUser:
		return events.SearchModeUser
	case search.ModeWishlist:
		return events.SearchModeWishlist
	default:
		return events.SearchModeGlobal
	}
}

func parseSearchMode(s events.SearchMode) search.Mode {
	switch s {
	case events.SearchModeRoom:
		return search.ModeRoom
	case events.SearchModeBuddy:
		return search.ModeBuddy
	case events.SearchModeUser:
		return search.ModeUser
	case events.SearchModeWishlist:
		return search.ModeWishlist
	case events.SearchModeGlobal:
		return search.ModeGlobal
	default:
		return search.ModeGlobal
	}
}

func toSearchSessionDTO(sum search.SessionSummary, prefMatches int) api.SearchSessionDTO {
	var room, username string
	switch sum.Mode {
	case search.ModeRoom:
		room = sum.Target
	case search.ModeUser:
		username = sum.Target
	case search.ModeGlobal, search.ModeBuddy, search.ModeWishlist:
	}
	return api.SearchSessionDTO{
		ID:               sum.ID,
		Token:            sum.Token,
		Query:            sum.Query,
		Mode:             searchModeName(sum.Mode),
		Room:             room,
		Username:         username,
		WishlistID:       sum.WishlistID,
		Idle:             sum.Idle,
		Revision:         sum.Revision,
		HitCount:         sum.HitCount,
		PeerCount:        sum.PeerCount,
		PreferredMatches: prefMatches,
		CreatedAt:        sum.CreatedAt,
		LastHitAt:        sum.LastHitAt,
	}
}

func (s searchService) sessionDTO(sess *search.Session, cfg config.Config) api.SearchSessionDTO {
	sum := sess.Summary()
	pref := sess.PreferredMatchCount(cfg.SearchRankSpec, cfg.SearchRankCutoff, s.d.policy.IsBuddy)
	return toSearchSessionDTO(sum, pref)
}

func (s searchService) ListSearches(_ context.Context) []api.SearchSessionDTO {
	cfg := s.d.snapshotConfig()
	list := s.d.searchMgr.List()
	out := make([]api.SearchSessionDTO, len(list))
	for i, item := range list {
		pref := 0
		if sess, ok := s.d.searchMgr.Get(item.ID); ok {
			pref = sess.PreferredMatchCount(cfg.SearchRankSpec, cfg.SearchRankCutoff, s.d.policy.IsBuddy)
		}
		out[i] = toSearchSessionDTO(item, pref)
	}
	return out
}

func (s searchService) GetSearch(_ context.Context, id string) (api.SearchSessionDTO, error) {
	sess, ok := s.d.searchMgr.Get(id)
	if !ok {
		return api.SearchSessionDTO{}, api.ErrNotFound
	}
	return s.sessionDTO(sess, s.d.snapshotConfig()), nil
}

func (s searchService) StartSearch(ctx context.Context, req api.StartSearchRequest) (api.SearchSessionDTO, error) {
	nm := s.d.currentNet()
	if nm == nil || nm.State() != slsk.StateOnline {
		return api.SearchSessionDTO{}, fmt.Errorf("%w: not connected to Soulseek server", api.ErrUnavailable)
	}
	mode := parseSearchMode(req.Mode)
	sess, err := s.d.searchMgr.StartSession(req.Query, mode)
	if err != nil {
		return api.SearchSessionDTO{}, fmt.Errorf("%w: %w", api.ErrInvalidInput, err)
	}
	switch mode {
	case search.ModeRoom:
		sess.SetTarget(req.Room)
	case search.ModeUser:
		sess.SetTarget(req.Username)
	case search.ModeGlobal, search.ModeBuddy, search.ModeWishlist:
	}

	var sendErr error
	switch mode {
	case search.ModeRoom:
		sendErr = nm.SendServer(ctx, &slsk.RoomSearch{RoomName: req.Room, Token: sess.Token, SearchTerm: sess.Query})
	case search.ModeUser:
		sendErr = nm.SendServer(ctx, &slsk.UserSearch{Username: req.Username, Token: sess.Token, SearchTerm: sess.Query})
	case search.ModeWishlist:
		sendErr = nm.SendServer(ctx, &slsk.WishlistSearch{Token: sess.Token, SearchTerm: sess.Query})
	case search.ModeGlobal, search.ModeBuddy:
		sendErr = nm.SendServer(ctx, &slsk.FileSearch{Token: sess.Token, SearchTerm: sess.Query})
	}
	if sendErr != nil {
		nm.UnregisterSearchToken(sess.Token)
		s.d.searchMgr.Remove(sess.ID)
		s.d.log.Warn("send outbound search", "err", sendErr)
		return api.SearchSessionDTO{}, sendErr
	}
	_ = s.d.db.RecordSearchHistory(ctx, sess.Query, time.Now().UTC())
	s.d.log.Debug("outbound search sent", "id", sess.ID, "mode", mode, "token", sess.Token, "query", sess.Query)

	return s.sessionDTO(sess, s.d.snapshotConfig()), nil
}

func (s searchService) StopSearch(ctx context.Context, id string) error {
	sess, ok := s.d.searchMgr.Get(id)
	if !ok {
		return api.ErrNotFound
	}
	if nm := s.d.currentNet(); nm != nil {
		nm.UnregisterSearchToken(sess.Token)
	}
	wID := sess.Summary().WishlistID
	s.d.searchMgr.Remove(id)
	if wID != "" {
		s.d.wishlist.ClearPersistedResults(ctx, wID)
	}
	return nil
}

func (s searchService) toSearchQueryParams(q api.SearchResultsQuery) search.QueryParams {
	cfg := s.d.snapshotConfig()
	var exts []string
	if q.Ext != "" {
		exts = strings.Split(q.Ext, ",")
	}
	var requireExts []string
	if q.RequireExt != "" {
		requireExts = strings.Split(q.RequireExt, ",")
	}
	sortField := search.SortField(q.Sort)
	if q.Sort == "username" {
		sortField = search.SortUser
	}
	rankSpec := q.Rank
	if strings.TrimSpace(rankSpec) == "" {
		rankSpec = cfg.SearchRankSpec
	}
	rankCutoff := q.RankCutoff
	if rankCutoff <= 0 && strings.TrimSpace(q.Rank) == "" {
		rankCutoff = cfg.SearchRankCutoff
	}
	return search.QueryParams{
		Offset:      q.Offset,
		Limit:       q.Limit,
		Sort:        sortField,
		Dir:         search.SortOrder(q.Dir),
		Include:     q.Query,
		Exts:        exts,
		RequireExts: requireExts,
		Rank:        rankSpec,
		RankCutoff:  rankCutoff,
		MinBitrate:  q.MinBitrate,
		MinSize:     q.MinSize,
		MaxSize:     q.MaxSize,
		SlotOnly:    q.SlotAvailable != nil && *q.SlotAvailable,
		PublicOnly:  q.PublicOnly != nil && *q.PublicOnly,
		IsBuddy:     s.d.policy.IsBuddy,
	}
}

func toSearchHitDTO(it search.ResultItem) api.SearchHitDTO {
	virtPath := it.Filename
	if it.Dir != "" {
		virtPath = it.Dir + `\` + it.Filename
	}
	return api.SearchHitDTO{
		Username:      it.Username,
		Country:       it.Country,
		UploadSpeed:   it.UploadSpeed,
		QueueLen:      it.QueueLen,
		SlotAvailable: it.SlotAvailable,
		IsBuddy:       it.IsBuddy,
		VirtPath:      virtPath,
		Dir:           it.Dir,
		Filename:      it.Filename,
		Ext:           it.Ext,
		Size:          it.Size,
		Duration:      it.Duration,
		Bitrate:       it.Bitrate,
		SampleRate:    it.SampleRate,
		BitDepth:      it.BitDepth,
		IsVBR:         it.IsVBR,
		IsPrivate:     it.IsPrivate,
		IsPreferred:   it.IsPreferred,
	}
}

func (s searchService) Results(_ context.Context, id string, q api.SearchResultsQuery) (api.SearchResultsPage, error) {
	sess, ok := s.d.searchMgr.Get(id)
	if !ok {
		return api.SearchResultsPage{}, api.ErrNotFound
	}
	res := sess.QueryResults(s.toSearchQueryParams(q))
	items := make([]api.SearchHitDTO, len(res.Items))
	for i, it := range res.Items {
		items[i] = toSearchHitDTO(it)
	}
	return api.SearchResultsPage{
		SearchID: res.SessionID,
		Revision: res.Revision,
		Total:    res.FilteredHits,
		Offset:   res.Offset,
		Limit:    res.Limit,
		Items:    items,
	}, nil
}

func (s searchService) GroupedResults(_ context.Context, id string, q api.SearchResultsQuery) (api.SearchGroupedResultsPage, error) {
	sess, ok := s.d.searchMgr.Get(id)
	if !ok {
		return api.SearchGroupedResultsPage{}, api.ErrNotFound
	}
	res := sess.QueryGroupedResults(s.toSearchQueryParams(q))
	users := make([]api.SearchUserGroupDTO, len(res.Users))
	for i, ug := range res.Users {
		folders := make([]api.SearchFolderGroupDTO, len(ug.Folders))
		for j, fg := range ug.Folders {
			files := make([]api.SearchFolderFileDTO, len(fg.Files))
			for k, f := range fg.Files {
				virtPath := f.Filename
				if fg.Dir != "" {
					virtPath = fg.Dir + `\` + f.Filename
				}
				files[k] = api.SearchFolderFileDTO{
					VirtPath:    virtPath,
					Filename:    f.Filename,
					Ext:         f.Ext,
					Size:        f.Size,
					Duration:    f.Duration,
					Bitrate:     f.Bitrate,
					SampleRate:  f.SampleRate,
					BitDepth:    f.BitDepth,
					IsVBR:       f.IsVBR,
					IsPrivate:   f.IsPrivate,
					IsPreferred: f.IsPreferred,
				}
			}
			folders[j] = api.SearchFolderGroupDTO{
				Dir:             fg.Dir,
				FileCount:       fg.FileCount,
				TotalSize:       fg.TotalSize,
				Ext:             fg.Ext,
				Bitrate:         fg.Bitrate,
				SampleRate:      fg.SampleRate,
				BitDepth:        fg.BitDepth,
				IsVBR:           fg.IsVBR,
				IsPrivate:       fg.IsPrivate,
				HasLog:          fg.HasLog,
				HasMixedFormats: fg.HasMixedFormats,
				IsPreferred:     fg.IsPreferred,
				Files:           files,
			}
		}
		users[i] = api.SearchUserGroupDTO{
			Username:      ug.Username,
			Country:       ug.Country,
			UploadSpeed:   ug.UploadSpeed,
			QueueLen:      ug.QueueLen,
			SlotAvailable: ug.SlotAvailable,
			IsBuddy:       ug.IsBuddy,
			FolderCount:   ug.FolderCount,
			FileCount:     ug.FileCount,
			TotalSize:     ug.TotalSize,
			Ext:           ug.Ext,
			Bitrate:       ug.Bitrate,
			SampleRate:    ug.SampleRate,
			BitDepth:      ug.BitDepth,
			IsVBR:         ug.IsVBR,
			IsPreferred:   ug.IsPreferred,
			Folders:       folders,
		}
	}
	return api.SearchGroupedResultsPage{
		SearchID:     res.SessionID,
		Revision:     res.Revision,
		TotalHits:    res.TotalHits,
		TotalUsers:   res.TotalUsers,
		TotalFolders: res.TotalFolders,
		Offset:       res.Offset,
		Limit:        res.Limit,
		Items:        users,
	}, nil
}

func (s searchService) wishlistDTO(r store.WishlistEntry, cfg config.Config) api.WishlistDTO {
	dto := api.WishlistDTO{
		ID:               r.ID,
		Query:            r.Query,
		AutoSearch:       r.AutoSearch,
		CreatedAt:        r.CreatedAt,
		SessionID:        "",
		HitCount:         0,
		PeerCount:        0,
		PreferredMatches: 0,
		Revision:         0,
		LastHitAt:        time.Time{},
		Deleted:          false,
	}
	if sess, ok := s.d.searchMgr.GetByWishlistID(r.ID); ok {
		sum := sess.Summary()
		dto.SessionID = sum.ID
		dto.HitCount = sum.HitCount
		dto.PeerCount = sum.PeerCount
		dto.PreferredMatches = sess.PreferredMatchCount(cfg.SearchRankSpec, cfg.SearchRankCutoff, s.d.policy.IsBuddy)
		dto.Revision = sum.Revision
		dto.LastHitAt = sum.LastHitAt
	}
	return dto
}

func (s searchService) ListWishlists(ctx context.Context) ([]api.WishlistDTO, error) {
	rows, err := s.d.db.ListWishlists(ctx)
	if err != nil {
		return nil, err
	}
	cfg := s.d.snapshotConfig()
	out := make([]api.WishlistDTO, len(rows))
	for i, r := range rows {
		out[i] = s.wishlistDTO(r, cfg)
	}
	return out, nil
}

func (s searchService) WishlistSchedule(_ context.Context) (int, time.Time) {
	return s.d.wishlist.ScheduleInfo()
}

func (s searchService) UpsertWishlist(ctx context.Context, req api.CreateWishlistRequest) (api.WishlistDTO, error) {
	trimmedQuery := strings.TrimSpace(req.Query)
	if trimmedQuery == "" {
		return api.WishlistDTO{}, fmt.Errorf("%w: query must not be empty", api.ErrInvalidInput)
	}
	id := strings.TrimSpace(req.ID)
	createdAt := time.Now().UTC()
	if id != "" {
		if existing, found, err := s.d.db.GetWishlist(ctx, id); err != nil {
			return api.WishlistDTO{}, err
		} else if found {
			createdAt = existing.CreatedAt
		}
	} else {
		if existing, found, err := s.d.db.GetWishlistByQuery(ctx, trimmedQuery); err != nil {
			return api.WishlistDTO{}, err
		} else if found {
			id = existing.ID
			createdAt = existing.CreatedAt
		} else {
			id = uuid.NewString()
		}
	}
	auto := true
	if req.AutoSearch != nil {
		auto = *req.AutoSearch
	}
	entry := store.WishlistEntry{
		ID:         id,
		Query:      trimmedQuery,
		AutoSearch: auto,
		CreatedAt:  createdAt,
	}
	if err := s.d.db.UpsertWishlist(ctx, entry); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return api.WishlistDTO{}, fmt.Errorf("%w: wishlist query %q already exists", api.ErrConflict, trimmedQuery)
		}
		return api.WishlistDTO{}, err
	}
	promoted := false
	var promotedSess *search.Session
	if fromID := strings.TrimSpace(req.FromSearchID); fromID != "" {
		if sess, retiredTok, ok := s.d.searchMgr.PromoteToWishlist(fromID, entry.ID, entry.Query); ok {
			promoted = true
			promotedSess = sess
			if retiredTok != 0 {
				if nm := s.d.currentNet(); nm != nil {
					nm.UnregisterSearchToken(retiredTok)
				}
			}
			if sess != nil && sess.HitCount() > 0 {
				s.d.wishlist.SchedulePersist(sess.Summary().ID)
			}
		}
	}
	if !promoted {
		if sess, ok := s.d.searchMgr.GetByWishlistID(entry.ID); ok {
			sum := sess.Summary()
			if !entry.AutoSearch || sum.Query != entry.Query {
				if nm := s.d.currentNet(); nm != nil {
					nm.UnregisterSearchToken(sess.Token)
				}
				s.d.searchMgr.Remove(sum.ID)
				if sum.Query != entry.Query {
					s.d.wishlist.ClearPersistedResults(ctx, entry.ID)
				}
			}
		}
	}
	cfg := s.d.snapshotConfig()
	dto := s.wishlistDTO(entry, cfg)
	if promotedSess != nil {
		sum := promotedSess.Summary()
		s.d.broker.Publish(events.TypeSearchUpdated, events.SearchUpdatedPayload{
			ID:               sum.ID,
			WishlistID:       sum.WishlistID,
			Mode:             searchModeName(sum.Mode),
			Token:            sum.Token,
			Query:            sum.Query,
			HitCount:         sum.HitCount,
			PeerCount:        sum.PeerCount,
			PreferredMatches: promotedSess.PreferredMatchCount(cfg.SearchRankSpec, cfg.SearchRankCutoff, s.d.policy.IsBuddy),
			Revision:         sum.Revision,
			Idle:             sum.Idle,
		})
	}
	s.d.broker.Publish(events.TypeWishlistUpdated, dto)
	return dto, nil
}

func (s searchService) DeleteWishlist(ctx context.Context, id string, demoteSession bool) (*api.SearchSessionDTO, error) {
	err := s.d.db.DeleteWishlist(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, api.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sessID := wishlistSessionPrefix + id
	var demoted *api.SearchSessionDTO
	if demoteSession {
		if newSess, ok := s.d.searchMgr.DemoteWishlistSession(id); ok {
			cfg := s.d.snapshotConfig()
			dto := s.sessionDTO(newSess, cfg)
			demoted = &dto
			s.d.broker.Publish(events.TypeSearchUpdated, events.SearchUpdatedPayload{
				ID:               dto.ID,
				WishlistID:       "",
				Mode:             dto.Mode,
				Token:            dto.Token,
				Query:            dto.Query,
				HitCount:         dto.HitCount,
				PeerCount:        dto.PeerCount,
				PreferredMatches: dto.PreferredMatches,
				Revision:         dto.Revision,
				Idle:             dto.Idle,
			})
		} else if newSess, ok := s.d.searchMgr.DemoteWishlistSession(sessID); ok {
			cfg := s.d.snapshotConfig()
			dto := s.sessionDTO(newSess, cfg)
			demoted = &dto
			s.d.broker.Publish(events.TypeSearchUpdated, events.SearchUpdatedPayload{
				ID:               dto.ID,
				WishlistID:       "",
				Mode:             dto.Mode,
				Token:            dto.Token,
				Query:            dto.Query,
				HitCount:         dto.HitCount,
				PeerCount:        dto.PeerCount,
				PreferredMatches: dto.PreferredMatches,
				Revision:         dto.Revision,
				Idle:             dto.Idle,
			})
		}
	} else {
		sess, ok := s.d.searchMgr.GetByWishlistID(id)
		if !ok {
			sess, ok = s.d.searchMgr.Get(sessID)
		}
		if ok {
			if nm := s.d.currentNet(); nm != nil {
				nm.UnregisterSearchToken(sess.Token)
			}
			s.d.searchMgr.Remove(sess.Summary().ID)
		}
	}
	s.d.wishlist.ForgetPersistedRev(id)
	s.d.broker.Publish(events.TypeWishlistUpdated, api.WishlistDTO{
		ID:               id,
		Query:            "",
		AutoSearch:       false,
		CreatedAt:        time.Time{},
		SessionID:        "",
		HitCount:         0,
		PeerCount:        0,
		PreferredMatches: 0,
		Revision:         0,
		LastHitAt:        time.Time{},
		Deleted:          true,
	})
	return demoted, nil
}

func (s searchService) OpenWishlistSearch(ctx context.Context, id string) (api.SearchSessionDTO, error) {
	entry, found, err := s.d.db.GetWishlist(ctx, id)
	if err != nil {
		return api.SearchSessionDTO{}, err
	}
	if !found {
		return api.SearchSessionDTO{}, api.ErrNotFound
	}
	sess, err := s.d.wishlist.OpenSession(ctx, entry)
	if err != nil {
		return api.SearchSessionDTO{}, err
	}
	return s.sessionDTO(sess, s.d.snapshotConfig()), nil
}

func (s searchService) ListHistory(ctx context.Context, limit int) ([]api.SearchHistoryDTO, error) {
	rows, err := s.d.db.ListSearchHistory(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]api.SearchHistoryDTO, len(rows))
	for i, r := range rows {
		out[i] = api.SearchHistoryDTO{
			Query:      r.Query,
			LastUsedAt: r.LastUsedAt,
		}
	}
	return out, nil
}

func (s searchService) DeleteHistory(ctx context.Context, query string) error {
	err := s.d.db.DeleteSearchHistory(ctx, query)
	if errors.Is(err, store.ErrNotFound) {
		return api.ErrNotFound
	}
	return err
}

func (s searchService) ClearHistory(ctx context.Context) error {
	return s.d.db.ClearSearchHistory(ctx)
}

type browseService struct {
	d *Daemon
}

func mapBrowseStreamErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, slsk.ErrFrameTooLarge) || errors.Is(err, slsk.ErrDecompressedTooLarge) {
		return fmt.Errorf("%w: %w", api.ErrTooLarge, err)
	}
	return fmt.Errorf("%w: %w", api.ErrUnavailable, err)
}

func (s browseService) ListCached(_ context.Context) []api.CachedBrowseDTO {
	cached := s.d.browseMgr.ListCached()
	out := make([]api.CachedBrowseDTO, len(cached))
	for i, item := range cached {
		out[i] = api.CachedBrowseDTO{
			Username:    item.Username,
			FetchedAt:   item.FetchedAt,
			LastUsedAt:  item.LastUsedAt,
			NumFolders:  item.NumFolders,
			NumFiles:    item.NumFiles,
			TotalSize:   item.TotalSize,
			ApproxBytes: item.ApproxBytes,
		}
	}
	return out
}

func (s browseService) CloseCached(_ context.Context, username string) bool {
	return s.d.browseMgr.Remove(username)
}

func (s browseService) ensureTree(ctx context.Context, username string, refresh bool) (*browse.Tree, error) {
	const (
		browseStallTimeout = 30 * time.Second
		browseMaxTimeout   = 3 * time.Minute
	)
	tree, ok := s.d.browseMgr.Get(username)
	if !ok || refresh {
		nm := s.d.currentNet()
		if nm == nil {
			if !ok {
				return nil, fmt.Errorf("%w: not connected", api.ErrUnavailable)
			}
		} else {
			waiter, cancelWait := s.d.peers.WaitBrowse(username)
			defer cancelWait()

			if err := nm.SendPeer(ctx, username, &slsk.SharedFileListRequest{}); err != nil {
				if !ok {
					return nil, err
				}
			} else {
				stallTimer := time.NewTimer(browseStallTimeout)
				defer stallTimer.Stop()
				maxTimer := time.NewTimer(browseMaxTimeout)
				defer maxTimer.Stop()

			waitLoop:
				for {
					select {
					case res := <-waiter.ch:
						if res.err != nil {
							if !ok {
								return nil, mapBrowseStreamErr(res.err)
							}
							break waitLoop
						}
						tree = res.tree
						ok = tree != nil
						break waitLoop
					case <-waiter.progressCh:
						if !stallTimer.Stop() {
							select {
							case <-stallTimer.C:
							default:
							}
						}
						stallTimer.Reset(browseStallTimeout)
					case <-stallTimer.C:
						if !ok {
							return nil, fmt.Errorf("%w: timed out waiting for %s's share list", api.ErrTimeout, username)
						}
						break waitLoop
					case <-maxTimer.C:
						if !ok {
							return nil, fmt.Errorf("%w: exceeded %s transfer limit waiting for %s's share list", api.ErrTimeout, browseMaxTimeout, username)
						}
						break waitLoop
					case <-ctx.Done():
						if !ok {
							return nil, ctx.Err()
						}
						break waitLoop
					}
				}
			}
		}
	}
	if !ok || tree == nil {
		return nil, api.ErrNotFound
	}
	return tree, nil
}

func toRemoteFileDTOs(files []browse.RemoteFile) []api.RemoteFileDTO {
	out := make([]api.RemoteFileDTO, len(files))
	for i, rf := range files {
		out[i] = api.RemoteFileDTO{
			Filename:   rf.Name,
			Ext:        rf.Ext,
			Size:       rf.Size,
			Duration:   rf.Duration,
			Bitrate:    rf.Bitrate,
			SampleRate: rf.SampleRate,
			BitDepth:   rf.BitDepth,
			IsVBR:      rf.IsVBR,
		}
	}
	return out
}

func (s browseService) GetTree(ctx context.Context, username, pathFilter string, refresh bool) (api.BrowseTreeDTO, error) {
	tree, err := s.ensureTree(ctx, username, refresh)
	if err != nil {
		return api.BrowseTreeDTO{}, err
	}

	folders := tree.ListFolders(pathFilter, true)
	dtoFolders := make([]api.BrowseFolderDTO, len(folders))
	for i, f := range folders {
		dtoFolders[i] = api.BrowseFolderDTO{
			Dir:       f.Path,
			IsPrivate: f.IsPrivate,
			Files:     toRemoteFileDTOs(f.Files),
		}
	}
	return api.BrowseTreeDTO{
		Username:  tree.Username,
		FetchedAt: tree.FetchedAt,
		Folders:   dtoFolders,
	}, nil
}

func (s browseService) GetChildren(ctx context.Context, username, parentPath string, refresh bool) (api.BrowseChildrenDTO, error) {
	tree, err := s.ensureTree(ctx, username, refresh)
	if err != nil {
		return api.BrowseChildrenDTO{}, err
	}
	subfolders, files := tree.DirectChildren(parentPath)
	return api.BrowseChildrenDTO{
		Username:   tree.Username,
		FetchedAt:  tree.FetchedAt,
		Dir:        parentPath,
		Subfolders: subfolders,
		Files:      toRemoteFileDTOs(files),
	}, nil
}

func (s browseService) RefreshTree(ctx context.Context, username string) error {
	nm := s.d.currentNet()
	if nm == nil {
		return fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}
	return nm.SendPeer(ctx, username, &slsk.SharedFileListRequest{})
}

func (s browseService) fetchFolderContents(ctx context.Context, username, folderPath string) ([]browse.Folder, error) {
	nm := s.d.currentNet()
	if nm == nil {
		return nil, fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}

	tok, ch, cancelWait := s.d.peers.WaitFolderContents(username, folderPath)
	defer cancelWait()

	if err := nm.SendPeer(ctx, username, &slsk.FolderContentsRequest{
		Token:      tok,
		FolderPath: folderPath,
	}); err != nil {
		return nil, fmt.Errorf("%w: %w", api.ErrUnavailable, err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case resp := <-ch:
		if resp == nil || len(resp.Folders) == 0 {
			return nil, nil
		}
		folders := make([]browse.Folder, 0, len(resp.Folders))
		for _, sf := range resp.Folders {
			f := shareFolderToBrowse(sf, false)
			if f.Path == "" {
				f.Path = folderPath
			}
			if len(f.Files) > 0 {
				folders = append(folders, f)
			}
		}
		return folders, nil
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: timed out waiting for folder %q from %s", api.ErrTimeout, folderPath, username)
	}
}

func (s browseService) GetFolder(ctx context.Context, username, folderPath string) (api.BrowseFolderDTO, error) {
	normReq := slsk.NormalizeFolderKey(folderPath)
	if tree, ok := s.d.browseMgr.Get(username); ok && tree != nil {
		if folders := tree.ListFolders(folderPath, false); len(folders) > 0 {
			return api.BrowseFolderDTO{
				Dir:       folders[0].Path,
				IsPrivate: folders[0].IsPrivate,
				Files:     toRemoteFileDTOs(folders[0].Files),
			}, nil
		}
	}

	folders, err := s.fetchFolderContents(ctx, username, folderPath)
	if err != nil {
		return api.BrowseFolderDTO{}, err
	}
	if len(folders) == 0 {
		return api.BrowseFolderDTO{}, api.ErrNotFound
	}
	var merged []browse.RemoteFile
	chosenPath := folders[0].Path
	for _, f := range folders {
		if slsk.NormalizeFolderKey(f.Path) == normReq {
			chosenPath = f.Path
			merged = append(merged, f.Files...)
		}
	}
	if len(merged) == 0 {
		for _, f := range folders {
			merged = append(merged, f.Files...)
		}
	}
	if len(merged) == 0 {
		return api.BrowseFolderDTO{}, api.ErrNotFound
	}
	return api.BrowseFolderDTO{
		Dir:       chosenPath,
		IsPrivate: folders[0].IsPrivate,
		Files:     toRemoteFileDTOs(merged),
	}, nil
}

func (s browseService) SearchTree(_ context.Context, username, query string, limit int) (api.BrowseSearchDTO, error) {
	tree, ok := s.d.browseMgr.Get(username)
	if !ok || tree == nil {
		return api.BrowseSearchDTO{}, api.ErrNotFound
	}
	matches := tree.Search(query, limit)
	out := make([]api.BrowseSearchHitDTO, len(matches))
	for i, m := range matches {
		out[i] = api.BrowseSearchHitDTO{
			Dir:       m.FolderPath,
			IsPrivate: m.IsPrivate,
			File: api.RemoteFileDTO{
				Filename:   m.File.Name,
				Ext:        m.File.Ext,
				Size:       m.File.Size,
				Duration:   m.File.Duration,
				Bitrate:    m.File.Bitrate,
				SampleRate: m.File.SampleRate,
				BitDepth:   m.File.BitDepth,
				IsVBR:      m.File.IsVBR,
			},
		}
	}
	return api.BrowseSearchDTO{
		Username: tree.Username,
		Query:    query,
		Items:    out,
	}, nil
}

func (s browseService) DownloadFolder(ctx context.Context, username string, req api.DownloadFolderRequest) ([]transfers.TransferDTO, error) {
	var folders []browse.Folder
	if tree, ok := s.d.browseMgr.Get(username); ok && tree != nil {
		folders = tree.ListFolders(req.Dir, req.Recursive)
	}

	if len(folders) == 0 {
		if !req.Recursive && req.Dir != "" {
			var err error
			folders, err = s.fetchFolderContents(ctx, username, req.Dir)
			if err != nil {
				return nil, err
			}
		} else {
			tree, err := s.ensureTree(ctx, username, false)
			if err != nil {
				return nil, err
			}
			folders = tree.ListFolders(req.Dir, req.Recursive)
		}
	}
	if len(folders) == 0 {
		return nil, api.ErrNotFound
	}

	return s.enqueueFolders(ctx, username, folders, req)
}

func normalizeDownloadExtFilter(exts []string) map[string]struct{} {
	if len(exts) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(exts))
	for _, ext := range exts {
		norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if norm != "" {
			out[norm] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeDownloadFileFilter(files []string) map[string]struct{} {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(files))
	for _, f := range files {
		if norm := strings.TrimSpace(f); norm != "" {
			out[strings.ToLower(norm)] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func relativeSubfolderPath(baseFolder, targetFolder string) string {
	normBase := strings.TrimRight(strings.ReplaceAll(baseFolder, `\`, "/"), "/")
	normTarget := strings.TrimRight(strings.ReplaceAll(targetFolder, `\`, "/"), "/")
	if normBase == "" || normTarget == "" || strings.EqualFold(normBase, normTarget) {
		return ""
	}
	if len(normTarget) <= len(normBase) || !strings.EqualFold(normTarget[:len(normBase)], normBase) || normTarget[len(normBase)] != '/' {
		return ""
	}
	return strings.TrimLeft(normTarget[len(normBase)+1:], "/")
}

func (s browseService) enqueueFolders(
	ctx context.Context,
	username string,
	folders []browse.Folder,
	req api.DownloadFolderRequest,
) ([]transfers.TransferDTO, error) {
	baseSubdir, err := dlpath.SanitizeSubdir(req.DestSubdir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", api.ErrInvalidInput, err)
	}
	var fallbackRoot string
	if baseSubdir == "" && req.Recursive {
		fallbackRoot = dlpath.BuildVars(username, strings.TrimRight(req.Dir, `\/`)+"/x").Folder
	}
	extFilter := normalizeDownloadExtFilter(req.Exts)
	fileFilter := normalizeDownloadFileFilter(req.Files)
	out := make([]transfers.TransferDTO, 0)
	for _, folder := range folders {
		destSubdir := baseSubdir
		if req.Recursive {
			if rel := relativeSubfolderPath(req.Dir, folder.Path); rel != "" {
				if relSub, subErr := dlpath.SanitizeSubdir(rel); subErr == nil && relSub != "" {
					root := destSubdir
					if root == "" {
						root = fallbackRoot
					}
					if root != "" {
						destSubdir = filepath.Join(root, relSub)
					} else {
						destSubdir = relSub
					}
				}
			}
		}
		for _, f := range folder.Files {
			if fileFilter != nil {
				if _, ok := fileFilter[strings.ToLower(f.Name)]; !ok {
					continue
				}
			}
			if extFilter != nil {
				if _, ok := extFilter[strings.ToLower(f.Ext)]; !ok {
					continue
				}
			}
			virtPath := f.Name
			if folder.Path != "" {
				trimmed := strings.TrimRight(folder.Path, `\/`)
				if !strings.HasPrefix(f.Name, trimmed+`\`) && !strings.HasPrefix(f.Name, trimmed+`/`) {
					sep := `\`
					if strings.ContainsRune(folder.Path, '/') && !strings.ContainsRune(folder.Path, '\\') {
						sep = `/`
					}
					virtPath = trimmed + sep + f.Name
				}
			}
			snap, err := s.d.transferMgr.EnqueueDownload(ctx, transfers.DownloadRequest{
				Username:   username,
				VirtPath:   virtPath,
				DestSubdir: destSubdir,
				Size:       f.Size,
			})
			if err != nil {
				return out, err
			}
			out = append(out, snap)
		}
	}
	return out, nil
}

type chatService struct {
	d *Daemon
}

func (s chatService) ListRooms(ctx context.Context) (api.RoomsSnapshot, error) {
	joined, avail := s.d.rooms.Snapshot()
	pmPeers, err := s.d.db.ListPrivateMessagePeers(ctx)
	if err != nil {
		return api.RoomsSnapshot{}, err
	}
	if pmPeers == nil {
		pmPeers = []string{}
	}
	return api.RoomsSnapshot{
		Joined:    joined,
		Available: avail,
		PmPeers:   pmPeers,
	}, nil
}

func (s chatService) JoinRoom(ctx context.Context, room string) error {
	nm := s.d.currentNet()
	if nm == nil {
		return fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}
	if err := nm.SendServer(ctx, &slsk.JoinRoom{RoomName: room}); err != nil {
		return err
	}
	s.d.rooms.Join(room)
	return nil
}

func (s chatService) LeaveRoom(ctx context.Context, room string) error {
	nm := s.d.currentNet()
	if nm == nil {
		return fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}
	if err := nm.SendServer(ctx, &slsk.LeaveRoom{RoomName: room}); err != nil {
		return err
	}
	s.d.rooms.Leave(room)
	return nil
}

func (s chatService) SayRoom(ctx context.Context, room, body string) (api.ChatMessageDTO, error) {
	nm := s.d.currentNet()
	if nm == nil {
		return api.ChatMessageDTO{}, fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}
	if err := nm.SendServer(ctx, &slsk.SayChatroom{RoomName: room, Message: body}); err != nil {
		return api.ChatMessageDTO{}, err
	}
	now := time.Now().UTC()
	sender := s.d.snapshotConfig().Username
	id, err := s.d.db.InsertChatMessage(ctx, store.ChatMessage{
		Kind:       store.ChatRoom,
		Channel:    room,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	})
	if err != nil {
		return api.ChatMessageDTO{}, err
	}
	s.d.broker.Publish(events.TypeChatMessage, events.ChatMessagePayload{
		ID:         id,
		Kind:       events.ChatKindRoom,
		Channel:    room,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	})
	return api.ChatMessageDTO{
		ID:         id,
		Kind:       api.ChatKindRoom,
		Channel:    room,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	}, nil
}

func (s chatService) ListRoomMessages(ctx context.Context, room string, beforeID int64, limit, offset int) ([]api.ChatMessageDTO, error) {
	rows, err := s.d.db.ListChatMessages(ctx, store.ChatListQuery{
		Kind:     store.ChatRoom,
		Channel:  room,
		BeforeID: beforeID,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		return nil, err
	}
	return toChatDTOs(rows), nil
}

func (s chatService) SendPM(ctx context.Context, username, body string) (api.ChatMessageDTO, error) {
	nm := s.d.currentNet()
	if nm == nil {
		return api.ChatMessageDTO{}, fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}
	if err := nm.SendServer(ctx, &slsk.MessageUser{Username: username, Message: body}); err != nil {
		return api.ChatMessageDTO{}, err
	}
	now := time.Now().UTC()
	sender := s.d.snapshotConfig().Username
	id, err := s.d.db.InsertChatMessage(ctx, store.ChatMessage{
		Kind:       store.ChatPrivate,
		Channel:    username,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	})
	if err != nil {
		return api.ChatMessageDTO{}, err
	}
	s.d.broker.Publish(events.TypePrivateMessage, events.ChatMessagePayload{
		ID:         id,
		Kind:       events.ChatKindPM,
		Channel:    username,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	})
	return api.ChatMessageDTO{
		ID:         id,
		Kind:       api.ChatKindPM,
		Channel:    username,
		Sender:     sender,
		Body:       body,
		IsOutgoing: true,
		Timestamp:  now,
	}, nil
}

func (s chatService) ListPMs(ctx context.Context, username string, beforeID int64, limit, offset int) ([]api.ChatMessageDTO, error) {
	rows, err := s.d.db.ListChatMessages(ctx, store.ChatListQuery{
		Kind:     store.ChatPrivate,
		Channel:  username,
		BeforeID: beforeID,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		return nil, err
	}
	return toChatDTOs(rows), nil
}

func (s chatService) SearchMessages(ctx context.Context, query string, kind api.ChatKind, channel string, limit, offset int) ([]api.ChatMessageDTO, error) {
	var kindPtr *store.ChatKind
	switch kind {
	case api.ChatKindRoom:
		k := store.ChatRoom
		kindPtr = &k
	case api.ChatKindPM:
		k := store.ChatPrivate
		kindPtr = &k
	}
	rows, err := s.d.db.SearchChatMessages(ctx, store.ChatSearchQuery{
		Query:   query,
		Kind:    kindPtr,
		Channel: channel,
		Limit:   limit,
		Offset:  offset,
	})
	if err != nil {
		return nil, err
	}
	return toChatDTOs(rows), nil
}

func toChatDTOs(rows []store.ChatMessage) []api.ChatMessageDTO {
	out := make([]api.ChatMessageDTO, len(rows))
	for i, r := range rows {
		kind := api.ChatKindRoom
		if r.Kind == store.ChatPrivate {
			kind = api.ChatKindPM
		}
		out[i] = api.ChatMessageDTO{
			ID:         r.ID,
			Kind:       kind,
			Channel:    r.Channel,
			Sender:     r.Sender,
			Body:       r.Body,
			IsOutgoing: r.IsOutgoing,
			Timestamp:  r.Timestamp,
		}
	}
	return out
}

type peerService struct {
	d *Daemon
}

func (s peerService) ListPeers(ctx context.Context, filter api.PeerFilter) ([]api.PeerDTO, error) {
	var (
		rows []store.PeerRecord
		err  error
	)
	switch filter {
	case api.PeerFilterBuddy:
		rows, err = s.d.db.ListBuddies(ctx)
	case api.PeerFilterBanned:
		rows, err = s.d.db.ListBannedPeers(ctx)
	case api.PeerFilterIgnored:
		rows, err = s.d.db.ListIgnoredPeers(ctx)
	default:
		rows, err = s.d.db.ListPeers(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]api.PeerDTO, len(rows))
	for i, r := range rows {
		out[i] = s.enrichPeer(r)
	}
	return out, nil
}

func (s peerService) GetPeer(ctx context.Context, username string) (api.PeerDTO, error) {
	rec, ok, err := s.d.db.GetPeer(ctx, username)
	if err != nil {
		return api.PeerDTO{}, err
	}
	if !ok {
		rec = store.PeerRecord{Username: username}
	}
	return s.enrichPeer(rec), nil
}

func (s peerService) UpdatePeer(ctx context.Context, username string, req api.PeerUpdateRequest) (api.PeerDTO, error) {
	rec, ok, err := s.d.db.GetPeer(ctx, username)
	if err != nil {
		return api.PeerDTO{}, err
	}
	if !ok {
		rec = store.PeerRecord{Username: username}
	}
	wasBuddy := rec.IsBuddy
	wasBanned := rec.IsBanned

	if req.IsBuddy != nil {
		rec.IsBuddy = *req.IsBuddy
	}
	if req.IsBanned != nil {
		rec.IsBanned = *req.IsBanned
	}
	if req.IsIgnored != nil {
		rec.IsIgnored = *req.IsIgnored
	}
	if req.Note != nil {
		rec.Note = *req.Note
	}
	rec.UpdatedAt = time.Now().UTC()

	if err := s.d.db.UpsertPeer(ctx, rec); err != nil {
		return api.PeerDTO{}, err
	}
	s.d.policy.UpdateFlags(username, rec.IsBuddy, rec.IsBanned, rec.IsIgnored)

	if !wasBanned && rec.IsBanned {
		rec.IsBuddy = false
		if err := s.d.db.UpsertPeer(ctx, rec); err != nil {
			return api.PeerDTO{}, err
		}
		s.d.policy.UpdateFlags(username, rec.IsBuddy, rec.IsBanned, rec.IsIgnored)
		s.d.transferMgr.BanUser(ctx, username)
	}
	if !wasBuddy && rec.IsBuddy {
		if nm := s.d.currentNet(); nm != nil && nm.State() == slsk.StateOnline {
			_ = nm.SendServer(ctx, &slsk.WatchUser{Username: username})
		}
	} else if wasBuddy && !rec.IsBuddy {
		if nm := s.d.currentNet(); nm != nil && nm.State() == slsk.StateOnline {
			_ = nm.SendServer(ctx, &slsk.UnwatchUser{Username: username})
		}
	}

	dto := s.enrichPeer(rec)
	s.d.broker.Publish(events.TypePeerUpdated, dto)
	return dto, nil
}

func (s peerService) DeletePeer(ctx context.Context, username string) error {
	rec, found, _ := s.d.db.GetPeer(ctx, username)
	err := s.d.db.DeletePeer(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return api.ErrNotFound
	}
	if err != nil {
		return err
	}
	s.d.policy.Remove(username)
	s.d.peers.Remove(username)
	if found && rec.IsBuddy {
		if nm := s.d.currentNet(); nm != nil && nm.State() == slsk.StateOnline {
			_ = nm.SendServer(ctx, &slsk.UnwatchUser{Username: username})
		}
	}
	return nil
}

func (s peerService) RequestUserInfo(ctx context.Context, username string) (api.PeerDTO, error) {
	nm := s.d.currentNet()
	if nm == nil {
		return api.PeerDTO{}, fmt.Errorf("%w: not connected", api.ErrUnavailable)
	}

	ch, cancelWait := s.d.peers.WaitUserInfo(username)
	defer cancelWait()

	_ = nm.SendServer(ctx, &slsk.GetUserStatus{Username: username})
	_ = nm.SendServer(ctx, &slsk.GetUserStats{Username: username})
	if err := nm.SendPeer(ctx, username, &slsk.UserInfoRequest{}); err != nil {
		return api.PeerDTO{}, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case <-ch:
	case <-waitCtx.Done():
	}

	return s.GetPeer(ctx, username)
}

func (s peerService) GetPeerPicture(_ context.Context, username string) ([]byte, string, error) {
	pic := s.d.peers.Picture(username)

	if len(pic) == 0 {
		return nil, "", api.ErrNotFound
	}
	ct := http.DetectContentType(pic)
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
	default:
		ct = "application/octet-stream"
	}
	return pic, ct, nil
}

func (s peerService) enrichPeer(rec store.PeerRecord) api.PeerDTO {
	dto := api.PeerDTO{
		Username:    rec.Username,
		IsBuddy:     rec.IsBuddy,
		IsBanned:    rec.IsBanned,
		IsIgnored:   rec.IsIgnored,
		Note:        rec.Note,
		Online:      false,
		Status:      api.PeerStatusUnknown,
		UploadSpeed: 0,
		FilesCount:  0,
		DirsCount:   0,
		Description: "",
		HasPicture:  false,
		UpdatedAt:   rec.UpdatedAt,
	}

	st, ok, info := s.d.peers.Snapshot(rec.Username)
	if ok {
		dto.UploadSpeed = st.UploadSpeed
		dto.FilesCount = st.NumFiles
		dto.DirsCount = st.NumFolders
		if st.HasStatus {
			switch st.Status {
			case slsk.StatusOnline:
				dto.Online = true
				dto.Status = api.PeerStatusOnline
			case slsk.StatusAway:
				dto.Online = true
				dto.Status = api.PeerStatusAway
			case slsk.StatusOffline:
				dto.Online = false
				dto.Status = api.PeerStatusOffline
			default:
				dto.Online = false
				dto.Status = api.PeerStatusOffline
			}
		}
	}
	if info != nil {
		dto.Description = info.Description
		dto.HasPicture = len(info.Picture) > 0
	}
	return dto
}

type diagnosticsService struct {
	d *Daemon
}

func (s diagnosticsService) Runtime(_ context.Context) api.RuntimeDiagnosticsDTO {
	var netStats slsk.Stats
	if nm := s.d.currentNet(); nm != nil {
		netStats = nm.Stats()
	}
	cached := s.d.browseMgr.ListCached()
	var cacheBytes int64
	for _, c := range cached {
		cacheBytes += c.ApproxBytes
	}
	s.d.sharesMu.Lock()
	lastScanDur := s.d.lastScanDurationMs
	s.d.sharesMu.Unlock()

	ivSec, nextRun := s.d.wishlist.ScheduleInfo()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	nowSec := time.Now().Unix()
	return api.RuntimeDiagnosticsDTO{
		State:               events.ConnState(netStats.State.String()),
		ListenPort:          netStats.ListenPort,
		ActivePeers:         netStats.ActivePeers,
		HasDistribParent:    netStats.HasDistribParent,
		IsServerParent:      netStats.IsServerParent,
		DistribBranchLevel:  netStats.DistribBranchLevel,
		DistribBranchRoot:   netStats.DistribBranchRoot,
		DistribChildren:     netStats.DistribChildren,
		InboundQueriesPerS:  s.d.inboundStats.ratePerSec(nowSec),
		InboundQueriesTotal: s.d.inboundStats.queriesTotal.Load(),
		InboundRepliesTotal: s.d.inboundStats.repliesTotal.Load(),
		InboundDroppedTotal: s.d.inboundStats.droppedTotal.Load(),
		InboundSkippedTotal: s.d.inboundStats.skippedTotal.Load(),
		EventsDroppedTotal:  s.d.broker.DroppedCount(),
		SearchEvalQueue:     len(s.d.searchEvalCh),
		SearchSendQueue:     len(s.d.searchSendCh),
		SearchSessions:      s.d.searchMgr.Count(),
		BrowseCacheUsers:    len(cached),
		BrowseCacheBytes:    cacheBytes,
		WishlistIntervalSec: ivSec,
		NextWishlistAt:      nextRun,
		LastScanDurationMs:  lastScanDur,
		Goroutines:          runtime.NumGoroutine(),
		HeapAllocBytes:      mem.HeapAlloc,
	}
}
