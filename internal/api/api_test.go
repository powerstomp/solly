package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/transfers"
)

type stubConn struct {
	mu     sync.Mutex
	online bool
}

func (s *stubConn) Status(_ context.Context) StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := events.ConnDisconnected
	if s.online {
		st = events.ConnOnline
	}
	return StatusSnapshot{
		State:      st,
		Online:     s.online,
		Username:   "testuser",
		ServerAddr: "server.slsknet.org:2242",
		ListenPort: 2234,
	}
}

func (s *stubConn) Connect(_ context.Context) error {
	s.mu.Lock()
	s.online = true
	s.mu.Unlock()
	return nil
}

func (s *stubConn) Disconnect(_ context.Context) error {
	s.mu.Lock()
	s.online = false
	s.mu.Unlock()
	return nil
}

type stubConfig struct {
	mu  sync.Mutex
	cfg config.Config
}

func (s *stubConfig) Get(_ context.Context) (config.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Clone(), nil
}

func (s *stubConfig) Update(_ context.Context, req ConfigUpdateRequest) (config.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := req.ToConfig().Clone()
	if !req.ClearPassword && next.Password == "" {
		next.Password = s.cfg.Password
	}
	next.Normalize()
	if err := next.Validate(); err != nil {
		return config.Config{}, ErrInvalidInput
	}
	s.cfg = next
	return s.cfg.Clone(), nil
}

func (s *stubConfig) Patch(_ context.Context, req ConfigPatchRequest) (config.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := req.ApplyTo(s.cfg)
	next.Normalize()
	if err := next.Validate(); err != nil {
		return config.Config{}, ErrInvalidInput
	}
	s.cfg = next
	return s.cfg.Clone(), nil
}

type stubShares struct {
	rescanned bool
}

func (s *stubShares) Summary(_ context.Context) SharesSummary {
	return SharesSummary{
		Roots:     []config.ShareDir{{VirtualName: "music", Path: "/music"}},
		FileCount: 42,
		TotalSize: 102400,
	}
}

func (s *stubShares) Rescan(_ context.Context, _ bool) error {
	s.rescanned = true
	return nil
}

type stubSearch struct {
	mu        sync.Mutex
	searches  map[string]SearchSessionDTO
	wishes    map[string]WishlistDTO
	history   []SearchHistoryDTO
	lastQuery SearchResultsQuery
}

func newStubSearch() *stubSearch {
	return &stubSearch{
		searches: make(map[string]SearchSessionDTO),
		wishes:   make(map[string]WishlistDTO),
		history:  []SearchHistoryDTO{{Query: "miles davis", LastUsedAt: time.Now()}},
	}
}

func (s *stubSearch) ListSearches(_ context.Context) []SearchSessionDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SearchSessionDTO, 0, len(s.searches))
	for _, item := range s.searches {
		out = append(out, item)
	}
	return out
}

func (s *stubSearch) GetSearch(_ context.Context, id string) (SearchSessionDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.searches[id]
	if !ok {
		return SearchSessionDTO{}, ErrNotFound
	}
	return item, nil
}

func (s *stubSearch) StartSearch(_ context.Context, req StartSearchRequest) (SearchSessionDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := SearchSessionDTO{
		ID:        "s1",
		Token:     10,
		Query:     req.Query,
		Mode:      "global",
		CreatedAt: time.Now(),
	}
	s.searches[sess.ID] = sess
	return sess, nil
}

func (s *stubSearch) StopSearch(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.searches[id]; !ok {
		return ErrNotFound
	}
	delete(s.searches, id)
	return nil
}

func (s *stubSearch) Results(_ context.Context, id string, q SearchResultsQuery) (SearchResultsPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.searches[id]; !ok {
		return SearchResultsPage{}, ErrNotFound
	}
	s.lastQuery = q
	return SearchResultsPage{
		SearchID: id,
		Revision: 1,
		Total:    1,
		Offset:   q.Offset,
		Limit:    q.Limit,
		Items: []SearchHitDTO{{
			Username:      "alice",
			VirtPath:      `music\track.flac`,
			Filename:      "track.flac",
			Ext:           "flac",
			Size:          12345,
			SlotAvailable: true,
		}},
	}, nil
}

func (s *stubSearch) GroupedResults(_ context.Context, id string, q SearchResultsQuery) (SearchGroupedResultsPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.searches[id]; !ok {
		return SearchGroupedResultsPage{}, ErrNotFound
	}
	s.lastQuery = q
	return SearchGroupedResultsPage{
		SearchID:     id,
		Revision:     1,
		TotalHits:    1,
		TotalUsers:   1,
		TotalFolders: 1,
		Offset:       q.Offset,
		Limit:        q.Limit,
		Users: []SearchUserGroupDTO{{
			Username:      "alice",
			SlotAvailable: true,
			FolderCount:   1,
			FileCount:     1,
			TotalSize:     12345,
			Ext:           "flac",
			Folders: []SearchFolderGroupDTO{{
				Dir:       "music",
				FileCount: 1,
				TotalSize: 12345,
				Ext:       "flac",
				Files: []SearchFolderFileDTO{{
					VirtPath: `music\track.flac`,
					Filename: "track.flac",
					Ext:      "flac",
					Size:     12345,
				}},
			}},
		}},
	}, nil
}

func (s *stubSearch) ListWishlists(_ context.Context) ([]WishlistDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]WishlistDTO, 0, len(s.wishes))
	for _, w := range s.wishes {
		out = append(out, w)
	}
	return out, nil
}

func (s *stubSearch) UpsertWishlist(_ context.Context, req CreateWishlistRequest) (WishlistDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := req.ID
	if id == "" {
		id = "w1"
	}
	w := WishlistDTO{
		ID:         id,
		Query:      req.Query,
		AutoSearch: true,
		CreatedAt:  time.Now(),
	}
	s.wishes[id] = w
	return w, nil
}

func (s *stubSearch) DeleteWishlist(_ context.Context, id string, demoteSession bool) (*SearchSessionDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.wishes[id]
	if !ok {
		return nil, ErrNotFound
	}
	delete(s.wishes, id)
	if demoteSession {
		delete(s.searches, "wishlist-"+id)
		sess := SearchSessionDTO{
			ID:        "search-demoted-" + id,
			Token:     21,
			Query:     w.Query,
			Mode:      "global",
			CreatedAt: time.Now(),
		}
		s.searches[sess.ID] = sess
		return &sess, nil
	}
	return nil, nil
}

func (s *stubSearch) OpenWishlistSearch(_ context.Context, id string) (SearchSessionDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.wishes[id]
	if !ok {
		return SearchSessionDTO{}, ErrNotFound
	}
	sess := SearchSessionDTO{
		ID:        "wishlist-" + w.ID,
		Token:     20,
		Query:     w.Query,
		Mode:      "wishlist",
		CreatedAt: time.Now(),
	}
	s.searches[sess.ID] = sess
	return sess, nil
}

func (s *stubSearch) ListHistory(_ context.Context, _ int) ([]SearchHistoryDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SearchHistoryDTO(nil), s.history...), nil
}

func (s *stubSearch) DeleteHistory(_ context.Context, query string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, h := range s.history {
		if h.Query == query {
			s.history = append(s.history[:i], s.history[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (s *stubSearch) ClearHistory(_ context.Context) error {
	s.mu.Lock()
	s.history = nil
	s.mu.Unlock()
	return nil
}

type stubBrowse struct {
	tm *transfers.Manager
}

func (s *stubBrowse) ListCached(_ context.Context) []CachedBrowseDTO {
	return []CachedBrowseDTO{{Username: "alice", NumFolders: 1, NumFiles: 1}}
}

func (s *stubBrowse) CloseCached(_ context.Context, _ string) bool {
	return true
}

func (s *stubBrowse) GetFolder(_ context.Context, _ string, folderPath string) (BrowseFolderDTO, error) {
	return BrowseFolderDTO{
		Path:  folderPath,
		Files: []RemoteFileDTO{{Name: "01.flac", Ext: "flac", Size: 2048}},
	}, nil
}

func (s *stubBrowse) SearchTree(_ context.Context, username, query string, _ int) (BrowseSearchDTO, error) {
	return BrowseSearchDTO{
		Username: username,
		Query:    query,
		Matches: []BrowseSearchHitDTO{{
			FolderPath: `music\album`,
			File:       RemoteFileDTO{Name: "01.flac", Ext: "flac", Size: 2048},
		}},
	}, nil
}

func (s *stubBrowse) GetTree(_ context.Context, username, _ string, _ bool) (BrowseTreeDTO, error) {
	return BrowseTreeDTO{
		Username:  username,
		FetchedAt: time.Now(),
		Folders: []BrowseFolderDTO{{
			Path:  `music\album`,
			Files: []RemoteFileDTO{{Name: "01.flac", Ext: "flac", Size: 2048}},
		}},
	}, nil
}

func (s *stubBrowse) GetChildren(_ context.Context, username, parentPath string, _ bool) (BrowseChildrenDTO, error) {
	if parentPath == "" {
		return BrowseChildrenDTO{
			Username:   username,
			FetchedAt:  time.Now(),
			Path:       "",
			Subfolders: []string{"music"},
			Files:      []RemoteFileDTO{},
		}, nil
	}
	return BrowseChildrenDTO{
		Username:   username,
		FetchedAt:  time.Now(),
		Path:       parentPath,
		Subfolders: []string{parentPath + `\album`},
		Files:      []RemoteFileDTO{{Name: "01.flac", Ext: "flac", Size: 2048}},
	}, nil
}

func (s *stubBrowse) RefreshTree(_ context.Context, _ string) error {
	return nil
}

func (s *stubBrowse) DownloadFolder(ctx context.Context, username string, req DownloadFolderRequest) ([]transfers.Snapshot, error) {
	snap, err := s.tm.EnqueueDownload(ctx, transfers.DownloadRequest{
		Username:   username,
		VirtPath:   req.FolderPath + `\01.flac`,
		DestSubdir: req.DestSubdir,
		Size:       2048,
	})
	if err != nil {
		return nil, err
	}
	return []transfers.Snapshot{snap}, nil
}

type stubChat struct {
	mu   sync.Mutex
	msgs []ChatMessageDTO
}

func (s *stubChat) ListRooms(_ context.Context) (RoomsSnapshot, error) {
	return RoomsSnapshot{
		Joined:    []string{"indie"},
		Available: []RoomInfo{{Name: "indie", Users: 42}},
	}, nil
}

func (s *stubChat) JoinRoom(_ context.Context, _ string) error  { return nil }
func (s *stubChat) LeaveRoom(_ context.Context, _ string) error { return nil }

func (s *stubChat) SayRoom(_ context.Context, room, body string) (ChatMessageDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := ChatMessageDTO{
		ID:         int64(len(s.msgs) + 1),
		Kind:       "room",
		Channel:    room,
		Sender:     "me",
		Body:       body,
		IsOutgoing: true,
		Timestamp:  time.Now(),
	}
	s.msgs = append(s.msgs, m)
	return m, nil
}

func (s *stubChat) ListRoomMessages(_ context.Context, room string, _ int64, _, _ int) ([]ChatMessageDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ChatMessageDTO
	for _, m := range s.msgs {
		if m.Kind == "room" && m.Channel == room {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *stubChat) SendPM(_ context.Context, username, body string) (ChatMessageDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := ChatMessageDTO{
		ID:         int64(len(s.msgs) + 1),
		Kind:       "pm",
		Channel:    username,
		Sender:     "me",
		Body:       body,
		IsOutgoing: true,
		Timestamp:  time.Now(),
	}
	s.msgs = append(s.msgs, m)
	return m, nil
}

func (s *stubChat) ListPMs(_ context.Context, username string, _ int64, _, _ int) ([]ChatMessageDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ChatMessageDTO
	for _, m := range s.msgs {
		if m.Kind == "pm" && m.Channel == username {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *stubChat) SearchMessages(_ context.Context, query string, _ ChatKind, _ string, _, _ int) ([]ChatMessageDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ChatMessageDTO
	for _, m := range s.msgs {
		if strings.Contains(m.Body, query) {
			out = append(out, m)
		}
	}
	return out, nil
}

type stubPeers struct {
	mu    sync.Mutex
	peers map[string]PeerDTO
}

func newStubPeers() *stubPeers {
	return &stubPeers{peers: make(map[string]PeerDTO)}
}

func (s *stubPeers) ListPeers(_ context.Context, filter PeerFilter) ([]PeerDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PeerDTO
	for _, p := range s.peers {
		switch filter {
		case "buddy":
			if !p.IsBuddy {
				continue
			}
		case "banned":
			if !p.IsBanned {
				continue
			}
		case "ignored":
			if !p.IsIgnored {
				continue
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *stubPeers) GetPeer(_ context.Context, username string) (PeerDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.peers[username]
	if !ok {
		return PeerDTO{}, ErrNotFound
	}
	return p, nil
}

func (s *stubPeers) UpdatePeer(_ context.Context, username string, req PeerUpdateRequest) (PeerDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[username]
	p.Username = username
	if req.IsBuddy != nil {
		p.IsBuddy = *req.IsBuddy
	}
	if req.IsBanned != nil {
		p.IsBanned = *req.IsBanned
	}
	if req.IsIgnored != nil {
		p.IsIgnored = *req.IsIgnored
	}
	if req.Note != nil {
		p.Note = *req.Note
	}
	p.UpdatedAt = time.Now()
	s.peers[username] = p
	return p, nil
}

func (s *stubPeers) DeletePeer(_ context.Context, username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.peers[username]; !ok {
		return ErrNotFound
	}
	delete(s.peers, username)
	return nil
}

func (s *stubPeers) RequestUserInfo(_ context.Context, username string) (PeerDTO, error) {
	return PeerDTO{Username: username, Online: true, FilesCount: 100, Description: "hi"}, nil
}

func (s *stubPeers) GetPeerPicture(_ context.Context, _ string) ([]byte, string, error) {
	return nil, "", ErrNotFound
}

func newTestServer(t *testing.T, sec SecurityConfig) (*httptest.Server, *events.Broker, *transfers.Manager) {
	t.Helper()
	broker := events.NewBroker()
	t.Cleanup(broker.Close)

	dlDir := t.TempDir()
	tmCfg := transfers.DefaultConfig()
	tmCfg.DownloadDir = dlDir
	tmCfg.IncompleteDir = dlDir
	tm := transfers.NewManager(transfers.WithConfig(tmCfg), transfers.WithDependencies(transfers.Dependencies{
		Broker: broker,
		Store:  transfers.NewMemoryStore(),
	}))

	cfg := config.Default()
	cfg.Username = "testuser"
	cfg.Password = "secret-password"

	deps := Dependencies{
		Broker:    broker,
		Transfers: tm,
		Conn:      &stubConn{},
		Config:    &stubConfig{cfg: cfg},
		Shares:    &stubShares{},
		Search:    newStubSearch(),
		Browse:    &stubBrowse{tm: tm},
		Chat:      &stubChat{},
		Peers:     newStubPeers(),
	}

	h := NewHandler(WithDependencies(deps), WithSecurity(sec))
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, broker, tm
}

func doJSON(t *testing.T, method, url, token string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestSecurityValidationAndMiddleware(t *testing.T) {
	if err := ValidateSecurity(SecurityConfig{ListenAddr: "0.0.0.0:8080"}); err == nil {
		t.Fatal("expected ValidateSecurity error for non-loopback without AuthToken")
	}
	if err := ValidateSecurity(SecurityConfig{ListenAddr: "0.0.0.0:8080", AuthToken: "tok"}); err != nil {
		t.Fatalf("unexpected ValidateSecurity error: %v", err)
	}
	if err := ValidateSecurity(SecurityConfig{ListenAddr: "127.0.0.1:8080"}); err != nil {
		t.Fatalf("unexpected ValidateSecurity error for loopback: %v", err)
	}

	srv, _, _ := newTestServer(t, SecurityConfig{
		ListenAddr:     "0.0.0.0:8080",
		AuthToken:      "secret-tok",
		AllowedOrigins: []string{"https://ui.example.com"},
	})

	// /healthz bypasses auth.
	resp := doJSON(t, http.MethodGet, srv.URL+"/healthz", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", resp.StatusCode)
	}

	// Missing bearer token on /api/* -> 401; /openapi.json -> 401.
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}
	resp = doJSON(t, http.MethodGet, srv.URL+"/openapi.json", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /openapi.json status = %d, want 401", resp.StatusCode)
	}

	// Disallowed Origin -> 403.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	req.Header.Set("Origin", "https://evil.example.net")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed origin status = %d, want 403", resp.StatusCode)
	}

	// Allowed Origin + valid bearer token -> 200.
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	req.Header.Set("Origin", "https://ui.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorized request status = %d, want 200", resp.StatusCode)
	}
}

func TestRESTEndpointsAndOpenAPI(t *testing.T) {
	srv, _, _ := newTestServer(t, SecurityConfig{ListenAddr: "127.0.0.1:8080"})

	// OpenAPI 3.1 spec must be generated.
	resp := doJSON(t, http.MethodGet, srv.URL+"/openapi.json", "", nil)
	rawSpec, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawSpec), `"3.1`) {
		t.Fatalf("expected OpenAPI 3.1 spec, got status=%d", resp.StatusCode)
	}

	// Connect & Config (password redacted).
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/connection/connect", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", resp.StatusCode)
	}
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/config", "", nil)
	var cfgView ConfigView
	_ = json.NewDecoder(resp.Body).Decode(&cfgView)
	_ = resp.Body.Close()
	if cfgView.Password != "" || !cfgView.PasswordSet {
		t.Fatalf("expected redacted password with password_set=true, got %+v", cfgView)
	}

	// Search + results + wishlist + history.
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/searches", "", StartSearchRequest{Query: "boardsofcanada"})
	var sess SearchSessionDTO
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || sess.ID != "s1" {
		t.Fatalf("start search failed: status=%d sess=%+v", resp.StatusCode, sess)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/searches/s1/results?limit=10&sort=quality&dir=desc", "", nil)
	var page SearchResultsPage
	_ = json.NewDecoder(resp.Body).Decode(&page)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(page.Items) != 1 {
		t.Fatalf("search results failed: status=%d page=%+v", resp.StatusCode, page)
	}

	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/wishlists", "", CreateWishlistRequest{Query: "aphex"})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create wishlist status = %d", resp.StatusCode)
	}

	// Browse & folder download -> creates transfer in TransferManager.
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/browse/alice/download-folder", "", DownloadFolderRequest{
		FolderPath: `music\album`,
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("download folder status = %d", resp.StatusCode)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/download", "", nil)
	var dlList struct {
		Items []transfers.Snapshot `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&dlList)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(dlList.Items) != 1 {
		t.Fatalf("list downloads failed: status=%d items=%+v", resp.StatusCode, dlList.Items)
	}

	dlID := dlList.Items[0].ID
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/transfers/download/"+dlID+"/pause", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pause download status = %d", resp.StatusCode)
	}

	// Enqueue a second download from another peer and verify user filtering + pagination.
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/transfers/download", "", map[string]any{
		"username":  "carol",
		"virt_path": `music\song2.flac`,
		"size":      1024,
		"paused":    true,
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("enqueue carol download status = %d", resp.StatusCode)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/download?q=caro&grouped=false&limit=1&offset=0", "", nil)
	var dlFiltered struct {
		Items          []transfers.Snapshot          `json:"items"`
		Total          int                           `json:"total"`
		TotalUsers     int                           `json:"total_users"`
		Counts         transfers.TransferStateCounts `json:"counts"`
		DownloadCounts transfers.TransferStateCounts `json:"download_counts"`
		UploadCounts   transfers.TransferStateCounts `json:"upload_counts"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&dlFiltered)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || dlFiltered.Total != 1 || dlFiltered.Counts.Paused != 1 || dlFiltered.DownloadCounts.Paused != 1 || len(dlFiltered.Items) != 1 || dlFiltered.Items[0].Username != "carol" {
		t.Fatalf("filtered paginated downloads unexpected: status=%d body=%+v", resp.StatusCode, dlFiltered)
	}

	// Chatroom + PM + FTS search.
	resp = doJSON(t, http.MethodPost, srv.URL+"/api/v1/rooms/indie/messages", "", map[string]string{"body": "hello world"})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("say room status = %d", resp.StatusCode)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/chat/search?q=hello", "", nil)
	var chatSearch struct {
		Items []ChatMessageDTO `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&chatSearch)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(chatSearch.Items) != 1 {
		t.Fatalf("chat search failed: status=%d items=%+v", resp.StatusCode, chatSearch.Items)
	}

	// Peers CRUD.
	isBuddy := true
	note := "flac collector"
	resp = doJSON(t, http.MethodPut, srv.URL+"/api/v1/peers/alice", "", PeerUpdateRequest{
		IsBuddy: &isBuddy,
		Note:    &note,
	})
	var peer PeerDTO
	_ = json.NewDecoder(resp.Body).Decode(&peer)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !peer.IsBuddy || peer.Note != note {
		t.Fatalf("update peer failed: status=%d peer=%+v", resp.StatusCode, peer)
	}
}

func TestSSEEventStream(t *testing.T) {
	srv, broker, _ := newTestServer(t, SecurityConfig{
		ListenAddr: "127.0.0.1:8080",
		AuthToken:  "sse-token",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events?token=sse-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)

	// Wait briefly for initial connection.status event and then publish a search.updated event.
	linesCh := make(chan string, 32)
	go func() {
		for {
			line, readErr := reader.ReadString('\n')
			if line != "" {
				linesCh <- line
			}
			if readErr != nil {
				close(linesCh)
				return
			}
		}
	}()

	var sawConn, sawSearch, sawSearchID, sawConfig, sawConfigSpec, published bool
	deadline := time.After(3 * time.Second)
	for !sawConn || !sawSearch || !sawSearchID || !sawConfig || !sawConfigSpec {
		select {
		case line, ok := <-linesCh:
			if !ok {
				t.Fatalf("SSE stream ended early: sawConn=%v sawSearch=%v sawSearchID=%v sawConfig=%v sawConfigSpec=%v", sawConn, sawSearch, sawSearchID, sawConfig, sawConfigSpec)
			}
			if strings.Contains(line, "connection.status") {
				sawConn = true
			}
			if sawConn && !published {
				published = true
				broker.Publish(events.TypeSearchUpdated, map[string]any{
					"session_id": "s1",
					"token":      10,
					"hit_count":  7,
				})
				broker.Publish(events.TypeConfigUpdated, events.ConfigUpdatedPayload{
					SearchRankSpec:   "format:opus,slot",
					SearchRankCutoff: 2,
				})
			}
			if strings.Contains(line, "search.updated") {
				sawSearch = true
			}
			if strings.Contains(line, `"search_id":"s1"`) {
				sawSearchID = true
			}
			if strings.Contains(line, "config.updated") {
				sawConfig = true
			}
			if strings.Contains(line, `"search_rank_spec":"format:opus,slot"`) {
				sawConfigSpec = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE events: sawConn=%v sawSearch=%v sawSearchID=%v sawConfig=%v sawConfigSpec=%v", sawConn, sawSearch, sawSearchID, sawConfig, sawConfigSpec)
		}
	}
	cancel()
}

func TestPatchConfigAndBrowseChildren(t *testing.T) {
	srv, _, _ := newTestServer(t, SecurityConfig{ListenAddr: "127.0.0.1:8080"})
	defer srv.Close()

	// PATCH only username, password & cap overrides without clobbering other fields.
	patchReq, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, srv.URL+"/api/v1/config", bytes.NewReader([]byte(`{"username":"patched_user","password":"secret","max_peers":256,"max_browse_frame_mb":32,"max_browse_decompressed_mb":96,"transfer_idle_timeout_sec":45}`)))
	if err != nil {
		t.Fatal(err)
	}
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	var view ConfigView
	_ = json.NewDecoder(resp.Body).Decode(&view)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/v1/config status = %d", resp.StatusCode)
	}
	if view.Username != "patched_user" || !view.PasswordSet || view.Password != "" || view.ServerAddr == "" {
		t.Fatalf("unexpected patched config view: %+v", view)
	}
	if view.MaxPeers != 256 || view.MaxBrowseFrameMB != 32 || view.MaxBrowseDecompressedMB != 96 || view.TransferIdleTimeoutSec != 45 {
		t.Fatalf("unexpected patched cap fields: %+v", view)
	}

	// GET /api/v1/browse/{username}/children
	childReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/api/v1/browse/alice/children?path=music", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(childReq)
	if err != nil {
		t.Fatal(err)
	}
	var children BrowseChildrenDTO
	_ = json.NewDecoder(resp.Body).Decode(&children)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/browse/alice/children status = %d", resp.StatusCode)
	}
	if children.Username != "alice" || len(children.Subfolders) != 1 || len(children.Files) != 1 {
		t.Fatalf("unexpected children response: %+v", children)
	}
}

func TestUIHandlerAndStaticAuthBypass(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>" + r.URL.Path + "</html>"))
	})
	h := NewHandler(
		WithUIHandler(ui),
		WithSecurity(SecurityConfig{
			ListenAddr: "0.0.0.0:8080",
			AuthToken:  "ui-secret",
		}),
	)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	// Embedded UI route loads without auth so the login/token modal can render.
	resp := doJSON(t, http.MethodGet, srv.URL+"/", "", nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<html>/</html>") {
		t.Fatalf("GET / failed: status=%d body=%q", resp.StatusCode, string(body))
	}

	// API routes remain protected.
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/status without token = %d, want 401", resp.StatusCode)
	}
}

func TestDebugPprofSecurityGateAndBrowseEndpoints(t *testing.T) {
	srvNoPprof, _, _ := newTestServer(t, SecurityConfig{ListenAddr: "127.0.0.1:8080"})
	defer srvNoPprof.Close()

	resp := doJSON(t, http.MethodGet, srvNoPprof.URL+"/debug/pprof/", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("expected /debug/pprof/ disabled when WithDebugHandlers(false), got 200")
	}

	// Enabled pprof must require Bearer token when AuthToken is configured.
	dlDir := t.TempDir()
	tmCfg := transfers.DefaultConfig()
	tmCfg.DownloadDir = dlDir
	tmCfg.IncompleteDir = dlDir
	tm := transfers.NewManager(transfers.WithConfig(tmCfg))
	h := NewHandler(
		WithDependencies(Dependencies{
			Browse: &stubBrowse{tm: tm},
			Config: &stubConfig{cfg: config.Default()},
		}),
		WithDebugHandlers(true),
		WithSecurity(SecurityConfig{
			ListenAddr: "0.0.0.0:8080",
			AuthToken:  "pprof-secret",
		}),
	)
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp = doJSON(t, http.MethodGet, srv.URL+"/debug/pprof/", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /debug/pprof/ without token = %d, want 401", resp.StatusCode)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/debug/pprof/", "pprof-secret", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/pprof/ with token = %d, want 200", resp.StatusCode)
	}

	// Verify new browse cache list, folder inspect, tree search, and close endpoints.
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/browse", "pprof-secret", nil)
	var listed struct {
		Items []CachedBrowseDTO `json:"items"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listed)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(listed.Items) != 1 {
		t.Fatalf("GET /api/v1/browse unexpected: status=%d items=%+v", resp.StatusCode, listed.Items)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/browse/alice/folder?path=music%5Calbum", "pprof-secret", nil)
	var folder BrowseFolderDTO
	_ = json.NewDecoder(resp.Body).Decode(&folder)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(folder.Files) != 1 {
		t.Fatalf("GET /api/v1/browse/alice/folder unexpected: status=%d folder=%+v", resp.StatusCode, folder)
	}

	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/browse/alice/search?q=flac", "pprof-secret", nil)
	var bsearch BrowseSearchDTO
	_ = json.NewDecoder(resp.Body).Decode(&bsearch)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(bsearch.Matches) != 1 {
		t.Fatalf("GET /api/v1/browse/alice/search unexpected: status=%d body=%+v", resp.StatusCode, bsearch)
	}

	resp = doJSON(t, http.MethodDelete, srv.URL+"/api/v1/browse/alice", "pprof-secret", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/v1/browse/alice status = %d, want 200", resp.StatusCode)
	}

	// Verify ErrTooLarge / ErrTimeout status mapping.
	if err := mapErr(ErrTooLarge); err == nil || err.(interface{ GetStatus() int }).GetStatus() != http.StatusRequestEntityTooLarge {
		t.Fatalf("mapErr(ErrTooLarge) unexpected: %v", err)
	}
	if err := mapErr(ErrTimeout); err == nil || err.(interface{ GetStatus() int }).GetStatus() != http.StatusGatewayTimeout {
		t.Fatalf("mapErr(ErrTimeout) unexpected: %v", err)
	}
}

func TestGetTransferEndpoint(t *testing.T) {
	ctx := t.Context()
	mem := transfers.NewMemoryStore()
	mgr := transfers.NewManager(transfers.WithDependencies(transfers.Dependencies{Store: mem}))
	mgr.SetOnline(ctx, false)
	defer func() { _ = mgr.Close(ctx) }()

	enq, err := mgr.EnqueueDownload(ctx, transfers.DownloadRequest{
		Username: "bob",
		VirtPath: `music\test.flac`,
		Paused:   true,
	})
	if err != nil {
		t.Fatalf("EnqueueDownload: %v", err)
	}

	// Seed a cold completed download directly into the backing store (not in manager memory).
	coldID := "cold-dl-1"
	if err := mem.UpsertTransfer(ctx, transfers.PersistenceRecord{
		ID:        coldID,
		Dir:       transfers.DirDownload,
		State:     transfers.StateCompleted,
		Username:  "alice",
		VirtPath:  `music\cold.flac`,
		LocalPath: "/tmp/cold (1).flac",
		Size:      123,
		BytesDone: 123,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("UpsertTransfer cold: %v", err)
	}

	srv := httptest.NewServer(NewHandler(WithDependencies(Dependencies{Transfers: mgr})))
	defer srv.Close()

	// Live hit
	resp := doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/download/"+enq.ID, "", nil)
	var gotTx transfers.Snapshot
	_ = json.NewDecoder(resp.Body).Decode(&gotTx)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotTx.ID != enq.ID || gotTx.Direction != events.TransferDirDownload {
		t.Fatalf("GET live transfer unexpected: status=%d snap=%+v", resp.StatusCode, gotTx)
	}

	// Cold store fallback
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/download/"+coldID, "", nil)
	var gotCold transfers.Snapshot
	_ = json.NewDecoder(resp.Body).Decode(&gotCold)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotCold.ID != coldID || gotCold.LocalPath != "/tmp/cold (1).flac" || gotCold.StateName != events.TransferStateCompleted {
		t.Fatalf("GET cold transfer unexpected: status=%d snap=%+v", resp.StatusCode, gotCold)
	}

	// Wrong direction -> 404
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/upload/"+enq.ID, "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET wrong direction status = %d, want 404", resp.StatusCode)
	}

	// Missing -> 404
	resp = doJSON(t, http.MethodGet, srv.URL+"/api/v1/transfers/download/missing-id", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing transfer status = %d, want 404", resp.StatusCode)
	}
}

func TestSearchSortDefaultsAndArrivalOverride(t *testing.T) {
	stub := newStubSearch()
	stub.searches["s1"] = SearchSessionDTO{ID: "s1", Token: 1, Query: "test", Mode: "global"}
	srv := httptest.NewServer(NewHandler(WithDependencies(Dependencies{Search: stub})))
	defer srv.Close()

	cases := []struct {
		name     string
		query    string
		wantSort string
	}{
		{name: "omitted defaults to rank", query: "", wantSort: "rank"},
		{name: "empty defaults to rank", query: "?sort=", wantSort: "rank"},
		{name: "arrival maps to SortDefault", query: "?sort=arrival", wantSort: ""},
		{name: "none maps to SortDefault", query: "?sort=none", wantSort: ""},
		{name: "explicit quality preserved", query: "?sort=quality", wantSort: "quality"},
	}
	for _, endpoint := range []string{"/api/v1/searches/s1/results", "/api/v1/searches/s1/groups"} {
		for _, tc := range cases {
			t.Run(endpoint+" "+tc.name, func(t *testing.T) {
				resp := doJSON(t, http.MethodGet, srv.URL+endpoint+tc.query, "", nil)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				stub.mu.Lock()
				got := stub.lastQuery.Sort
				stub.mu.Unlock()
				if got != tc.wantSort {
					t.Fatalf("Sort = %q, want %q", got, tc.wantSort)
				}
			})
		}
	}
}
