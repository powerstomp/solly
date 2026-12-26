package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
)

func TestDaemonWiringSharesAPIAndShutdown(t *testing.T) {
	tmp := t.TempDir()
	shareDir := filepath.Join(tmp, "music")
	vipDir := filepath.Join(tmp, "vip")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vipDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create shared files in public and buddy-only roots.
	if err := os.WriteFile(filepath.Join(shareDir, "Miles Davis - So What.flac"), []byte("not-a-real-flac"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vipDir, "Rare Live.mp3"), []byte("not-a-real-mp3"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Username = "daemonuser"
	cfg.Password = "daemonpass"
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false
	cfg.Shares = []config.ShareDir{
		{VirtualName: "music", Path: shareDir},
		{VirtualName: "vip", Path: vipDir, BuddyOnly: true},
	}
	cfg.Normalize()

	cfgPath := filepath.Join(tmp, "config.json")
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	d, err := New(ctx, nil, cfgPath, cfg)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	d.Start(ctx, true, true)

	srv := httptest.NewServer(d.HTTPHandler())
	defer srv.Close()

	// Trigger share rescan via REST API.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/shares/rescan", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescan status = %d", resp.StatusCode)
	}

	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/shares", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	var shSummary api.SharesSummary
	_ = json.NewDecoder(resp.Body).Decode(&shSummary)
	_ = resp.Body.Close()
	if shSummary.FileCount != 2 {
		t.Fatalf("expected 2 shared files, got %d", shSummary.FileCount)
	}

	// Verify pre-packed browse cache & FolderContents for public vs buddy + RevealBuddyShares patch.
	handlers := d.slskHandlers()
	pubResp, err := handlers.OnSharedFileListRequest(ctx, "stranger", netip.AddrPort{})
	if err != nil || pubResp == nil || len(pubResp.RawZlib) == 0 {
		t.Fatalf("OnSharedFileListRequest stranger failed: resp=%+v err=%v", pubResp, err)
	}
	pubUnpacked, err := slsk.UnpackSharedFileListResponse(pubResp.RawZlib)
	if err != nil {
		t.Fatalf("UnpackSharedFileListResponse stranger: %v", err)
	}
	if len(pubUnpacked.PublicFolders) != 1 || len(pubUnpacked.PrivateFolders) != 0 {
		t.Fatalf("stranger browse before reveal = (%d pub, %d priv), want (1, 0)", len(pubUnpacked.PublicFolders), len(pubUnpacked.PrivateFolders))
	}

	// Patch reveal_buddy_shares=true -> updates browseCache immediately without needing a disk rescan.
	patchReq, _ := http.NewRequestWithContext(ctx, http.MethodPatch, srv.URL+"/api/v1/config", bytes.NewReader([]byte(`{"reveal_buddy_shares":true}`)))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch reveal_buddy_shares status = %d", resp.StatusCode)
	}

	pubResp2, err := handlers.OnSharedFileListRequest(ctx, "stranger", netip.AddrPort{})
	if err != nil || pubResp2 == nil {
		t.Fatalf("OnSharedFileListRequest stranger after reveal: %v", err)
	}
	pubUnpacked2, err := slsk.UnpackSharedFileListResponse(pubResp2.RawZlib)
	if err != nil {
		t.Fatalf("UnpackSharedFileListResponse stranger after reveal: %v", err)
	}
	if len(pubUnpacked2.PublicFolders) != 1 || len(pubUnpacked2.PrivateFolders) != 1 {
		t.Fatalf("stranger browse after reveal = (%d pub, %d priv), want (1, 1)", len(pubUnpacked2.PublicFolders), len(pubUnpacked2.PrivateFolders))
	}

	fcResp, err := handlers.OnFolderContentsRequest(ctx, "stranger", netip.AddrPort{}, &slsk.FolderContentsRequest{Token: 9, FolderPath: "music"})
	if err != nil || fcResp == nil || len(fcResp.Folders) != 1 || len(fcResp.Folders[0].Files) != 1 {
		t.Fatalf("OnFolderContentsRequest failed: resp=%+v err=%v", fcResp, err)
	}
	if fcResp.Folders[0].Files[0].Path != "Miles Davis - So What.flac" {
		t.Fatalf("unexpected folder file name: %q", fcResp.Folders[0].Files[0].Path)
	}

	// Peer CRUD persisted to SQLite.
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/api/v1/peers/alice", bytes.NewReader([]byte(`{"is_buddy":true,"note":"jazz"}`)))
	putReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update peer status = %d", resp.StatusCode)
	}
	if !d.policy.IsBuddy("alice") {
		t.Fatal("expected alice cached as buddy")
	}

	// Start search while offline fails fast with 503; enqueue download works offline.
	sReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/searches", bytes.NewReader([]byte(`{"query":"miles davis"}`)))
	sReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("start search offline status = %d, want 503", resp.StatusCode)
	}

	// Verify ModeBuddy keeps responses from buddies and drops non-buddy responses.
	buddySess, err := d.searchMgr.StartSession("miles davis", search.ModeBuddy)
	if err != nil {
		t.Fatalf("StartSession ModeBuddy: %v", err)
	}
	d.slskHandlers().OnFileSearchResponse("stranger", &slsk.FileSearchResponse{
		Token: buddySess.Token,
		PublicFiles: []slsk.SharedFile{
			{Path: `Music\Miles\01.flac`, Size: 100},
		},
	})
	d.slskHandlers().OnFileSearchResponse("alice", &slsk.FileSearchResponse{
		Token: buddySess.Token,
		PublicFiles: []slsk.SharedFile{
			{Path: `Music\Miles\02.flac`, Size: 200},
		},
	})
	if got := buddySess.HitCount(); got != 1 {
		t.Fatalf("ModeBuddy HitCount = %d, want 1 (buddy-only)", got)
	}

	// Verify shutdown stops inbound search responses first and closes cleanly.
	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if !d.bg.Closing() {
		t.Fatal("expected Closing=true after Shutdown")
	}
	// Calling OnFileSearchRequest after Shutdown must be a safe no-op.
	d.slskHandlers().OnFileSearchRequest(ctx, slsk.MsgTypeServer, "bob", 1, "miles")
}

func TestPickNextAutoWishlistRoundRobin(t *testing.T) {
	entries := []store.WishlistEntry{
		{ID: "w1", Query: "autechre amber", AutoSearch: true},
		{ID: "w2", Query: "disabled", AutoSearch: false},
		{ID: "w3", Query: "boards of canada", AutoSearch: true},
	}

	got, ok := pickNextAutoWishlist(entries, "")
	if !ok || got.ID != "w1" {
		t.Fatalf("first pick = (%+v, %v), want w1", got, ok)
	}
	got, ok = pickNextAutoWishlist(entries, "w1")
	if !ok || got.ID != "w3" {
		t.Fatalf("second pick = (%+v, %v), want w3", got, ok)
	}
	got, ok = pickNextAutoWishlist(entries, "w3")
	if !ok || got.ID != "w1" {
		t.Fatalf("wrap pick = (%+v, %v), want w1", got, ok)
	}
	got, ok = pickNextAutoWishlist(entries, "deleted")
	if !ok || got.ID != "w1" {
		t.Fatalf("deleted lastID fallback = (%+v, %v), want w1", got, ok)
	}

	if _, ok := pickNextAutoWishlist([]store.WishlistEntry{{ID: "w2", Query: "x", AutoSearch: false}}, ""); ok {
		t.Fatal("expected false when no auto_search entries exist")
	}
}

func TestDaemonWishlistAutoSearchScheduler(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	type wishReq struct {
		token uint32
		term  string
	}
	gotWish := make(chan wishReq, 8)

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		for {
			code, payload, err := slsk.ReadUint32Frame(c, slsk.MaxMsgSize1M)
			if err != nil {
				return
			}
			switch code {
			case slsk.CodeLogin:
				w := slsk.NewWriter(64)
				w.WriteBool(true)
				w.WriteString("welcome")
				_ = w.WriteIP(netip.MustParseAddr("127.0.0.1"))
				w.WriteString("")
				w.WriteBool(false)
				_ = slsk.WriteUint32Frame(c, slsk.CodeLogin, w.Bytes())

				// Send WishlistInterval = 1s (server code 104).
				var sec [4]byte
				binary.LittleEndian.PutUint32(sec[:], 1)
				_ = slsk.WriteUint32Frame(c, slsk.CodeWishlistInterval, sec[:])

			case slsk.CodeWishlistSearch:
				r := slsk.NewReader(payload)
				tok, _ := r.ReadUint32()
				term, _ := r.ReadString()
				gotWish <- wishReq{token: tok, term: term}
			}
		}
	}()

	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ServerAddr = ln.Addr().String()
	cfg.Username = "wishuser"
	cfg.Password = "wishpass"
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false

	ctx := context.Background()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx, true, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	// Seed two auto_search wishlists and one disabled wishlist.
	base := time.UnixMilli(1000).UTC()
	for _, w := range []store.WishlistEntry{
		{ID: "w1", Query: "autechre amber", AutoSearch: true, CreatedAt: base},
		{ID: "w2", Query: "skip me", AutoSearch: false, CreatedAt: base.Add(time.Millisecond)},
		{ID: "w3", Query: "boards of canada", AutoSearch: true, CreatedAt: base.Add(2 * time.Millisecond)},
	} {
		if err := d.db.UpsertWishlist(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	wishlistStarted := make(chan struct{}, 2)
	d.wishlist.SetHook(func(interval time.Duration) {
		if interval == time.Second {
			select {
			case wishlistStarted <- struct{}{}:
			default:
			}
		}
	})

	if err := d.connectNet(); err != nil {
		t.Fatalf("connectNet: %v", err)
	}
	// Wait until the client has processed CodeWishlistInterval from the mock server.
	select {
	case <-wishlistStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client OnWishlistInterval")
	}

	// Speed up interval locally after server handshake to test 3 round-robin ticks quickly.
	d.wishlist.SetInterval(25 * time.Millisecond)

	var got []wishReq
	deadline := time.After(3 * time.Second)
	for len(got) < 3 {
		select {
		case req := <-gotWish:
			got = append(got, req)
		case <-deadline:
			t.Fatalf("timed out waiting for 3 wishlist searches, got %+v", got)
		}
	}

	if got[0].term != "autechre amber" || got[1].term != "boards of canada" || got[2].term != "autechre amber" {
		t.Fatalf("unexpected wishlist rotation: %+v", got)
	}
	if got[0].token == 0 || got[0].token != got[2].token {
		t.Fatalf("expected w1 wishlist session token reuse across ticks: %+v", got)
	}
	sess, ok := d.searchMgr.Get("wishlist-w1")
	if !ok || sess.Mode != search.ModeWishlist || sess.Token != got[0].token {
		t.Fatalf("expected wishlist-w1 ModeWishlist session, got ok=%v sess=%+v", ok, sess)
	}
}

func TestTransfersConfigFromAppCaps(t *testing.T) {
	cfg := config.Default()
	cfg.TransferIdleTimeoutSec = 45
	tc := transfersConfigFromApp(cfg)
	if tc.TransferIdleTimeout != 45*time.Second {
		t.Fatalf("TransferIdleTimeout = %v, want 45s", tc.TransferIdleTimeout)
	}

	cfg.TransferIdleTimeoutSec = 0
	tcDefault := transfersConfigFromApp(cfg)
	wantDefault := transfers.DefaultConfig().TransferIdleTimeout
	if tcDefault.TransferIdleTimeout != wantDefault {
		t.Fatalf("default TransferIdleTimeout = %v, want %v", tcDefault.TransferIdleTimeout, wantDefault)
	}
}

func TestBrowseCacheAutoRebuildsOnVersionMismatch(t *testing.T) {
	cat := shares.NewCatalogFromEntries([]shares.FileEntry{
		{VirtPath: `music\a.flac`, Size: 100},
	}, nil)
	d := &Daemon{}
	// Seed stale cache tied to a different revealBuddy flag.
	d.browseCache.Store(&browseCache{
		cat:         cat,
		revealBuddy: false,
		publicZlib:  []byte("stale"),
	})

	bc := d.getBrowseCache(cat, true)
	if bc == nil || !bc.revealBuddy || bc.cat != cat {
		t.Fatalf("expected self-rebuilt browseCache for (cat, true), got %+v", bc)
	}
	if string(bc.publicZlib) == "stale" {
		t.Fatal("expected stale browseCache entry to be replaced")
	}
}

func TestReadUserInfoPictureLimitAndShutdownCancelsBackground(t *testing.T) {
	tmp := t.TempDir()
	smallPath := filepath.Join(tmp, "small.png")
	if err := os.WriteFile(smallPath, []byte("ok-pic"), 0o644); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(tmp, "big.bin")
	if err := os.WriteFile(bigPath, make([]byte, 128), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := readUserInfoPicture(smallPath, 64)
	if err != nil || string(got) != "ok-pic" {
		t.Fatalf("readUserInfoPicture(small) = %q, %v", got, err)
	}
	if _, err := readUserInfoPicture(bigPath, 64); err == nil {
		t.Fatal("expected error when picture exceeds size limit")
	}

	// Verify spawnBackground passes bgCtx so Shutdown cancels blocking tasks promptly.
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false

	ctx := context.Background()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx, true, true)

	started := make(chan struct{})
	d.spawnBackground(func(bgCtx context.Context) {
		close(started)
		<-bgCtx.Done()
	})
	<-started

	shutDone := make(chan error, 1)
	go func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		shutDone <- d.Shutdown(shutCtx)
	}()

	select {
	case err := <-shutDone:
		if err != nil {
			t.Fatalf("Shutdown returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Shutdown blocked waiting for spawnBackground task")
	}
}

func TestConnectSurvivesHTTPRequestCancellationAndRetriesAfterAuthFailure(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				for {
					code, payload, err := slsk.ReadUint32Frame(conn, slsk.MaxMsgSize1M)
					if err != nil {
						return
					}
					if code != slsk.CodeLogin {
						continue
					}
					r := slsk.NewReader(payload)
					_, _ = r.ReadString()
					pass, _ := r.ReadString()
					w := slsk.NewWriter(64)
					if pass == "goodpass" {
						w.WriteBool(true)
						w.WriteString("welcome")
						_ = w.WriteIP(netip.MustParseAddr("127.0.0.1"))
						w.WriteString("")
						w.WriteBool(false)
					} else {
						w.WriteBool(false)
						w.WriteString(slsk.RejectInvalidPassword)
						w.WriteString("bad credentials")
					}
					_ = slsk.WriteUint32Frame(conn, slsk.CodeLogin, w.Bytes())
				}
			}(c)
		}
	}()

	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ServerAddr = ln.Addr().String()
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false

	ctx := context.Background()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx, false, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	srv := httptest.NewServer(d.HTTPHandler())
	defer srv.Close()

	// 1. Configure wrong password via HTTP, then click Connect via an HTTP request whose
	// context cancels immediately after the HTTP response returns.
	patchReq, _ := http.NewRequestWithContext(ctx, http.MethodPatch, srv.URL+"/api/v1/config", bytes.NewReader([]byte(`{"username":"alice","password":"wrongpass"}`)))
	patchReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch config status = %d", resp.StatusCode)
	}

	evCh, unsub := d.broker.Subscribe(16)
	defer unsub()
	waitConnState := func(want events.ConnState) events.ConnStatusPayload {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			st := connService{d: d}.Status(ctx)
			if st.State == want {
				return events.ConnStatusPayload{State: st.State, Error: st.Error}
			}
			select {
			case ev := <-evCh:
				if ev.Type != events.TypeConnStatus {
					continue
				}
				p, ok := ev.Payload.(events.ConnStatusPayload)
				if ok && p.State == want {
					return p
				}
			case <-timeout:
				t.Fatalf("timed out waiting for conn state %q, last status=%+v", want, connService{d: d}.Status(ctx))
			}
		}
	}

	reqCtx, reqCancel := context.WithCancel(ctx)
	connReq, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+"/api/v1/connection/connect", nil)
	resp, err = http.DefaultClient.Do(connReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	reqCancel()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", resp.StatusCode)
	}

	// Wait for auth_failed with exact rejection reason.
	authFailed := waitConnState("auth_failed")
	if !strings.Contains(authFailed.Error, slsk.RejectInvalidPassword) {
		t.Fatalf("expected %s in status error, got %q", slsk.RejectInvalidPassword, authFailed.Error)
	}

	// 2. Update password and verify reconnect via HTTP reaches online (even though HTTP request ends).
	patchReq2, _ := http.NewRequestWithContext(ctx, http.MethodPatch, srv.URL+"/api/v1/config", bytes.NewReader([]byte(`{"password":"goodpass"}`)))
	patchReq2.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(patchReq2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch goodpass status = %d", resp.StatusCode)
	}

	waitConnState("online")
	st := connService{d: d}.Status(ctx)
	if !st.Online || st.State != "online" {
		t.Fatalf("expected online status, got %+v", st)
	}
}

func TestRescanSharesPublishesScanningTrueThenFalse(t *testing.T) {
	tmp := t.TempDir()
	shareDir := filepath.Join(tmp, "music")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "track.mp3"), []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false
	cfg.Shares = []config.ShareDir{{VirtualName: "music", Path: shareDir}}

	ctx := context.Background()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx, true, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	ch, unsub := d.broker.Subscribe(16)
	defer unsub()

	if err := (shareService{d: d}).Rescan(ctx, false); err != nil {
		t.Fatalf("Rescan failed: %v", err)
	}

	var states []bool
	deadline := time.After(3 * time.Second)
	for len(states) < 2 {
		select {
		case ev := <-ch:
			if ev.Type == events.TypeSharesUpdated {
				sum, ok := ev.Payload.(api.SharesSummary)
				if !ok {
					t.Fatalf("unexpected payload type %T", ev.Payload)
				}
				states = append(states, sum.Scanning)
				if len(states) == 2 && sum.FileCount != 1 {
					t.Fatalf("expected FileCount=1 on final event, got %+v", sum)
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for shares.updated events, got states=%v", states)
		}
	}
	if !states[0] || states[1] {
		t.Fatalf("scanning event transition = %v, want [true false]", states)
	}
}

func TestBrowseDownloadFolderCachedAndOfflineError(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false

	ctx := context.Background()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.Start(ctx, true, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	d.browseMgr.Set(browse.NewTree("halofan", []browse.Folder{
		{
			Path: `Music\SA-002`,
			Files: []browse.RemoteFile{
				{Name: "01 - intro.flac", Size: 100},
				{Name: "07 - plaza Blue age.flac", Size: 200},
				{Name: "SA-002.log", Size: 50},
			},
		},
	}))

	svc := browseService{d: d}
	snaps, err := svc.DownloadFolder(ctx, "halofan", api.DownloadFolderRequest{
		Dir: `Music\SA-002`,
	})
	if err != nil {
		t.Fatalf("DownloadFolder cached failed: %v", err)
	}
	if len(snaps) != 3 {
		t.Fatalf("queued %d files, want 3 (full folder)", len(snaps))
	}

	// Verify Exts and Files filters select subsets cleanly (e.g. mixed FLAC + MP3 folders).
	d.browseMgr.Set(browse.NewTree("mixedpeer", []browse.Folder{{
		Path: `Music\Mixed`,
		Files: []browse.RemoteFile{
			{Name: "01.flac", Ext: "flac", Size: 300},
			{Name: "01.mp3", Ext: "mp3", Size: 100},
			{Name: "rip.log", Ext: "log", Size: 20},
		},
	}}))
	flacOnly, err := svc.DownloadFolder(ctx, "mixedpeer", api.DownloadFolderRequest{
		Dir:  `Music\Mixed`,
		Exts: []string{"flac", "log"},
	})
	if err != nil || len(flacOnly) != 2 {
		t.Fatalf("DownloadFolder with Exts filter = %d (%+v), err=%v; want 2", len(flacOnly), flacOnly, err)
	}
	exactFile, err := svc.DownloadFolder(ctx, "mixedpeer", api.DownloadFolderRequest{
		Dir:   `Music\Mixed`,
		Files: []string{"01.mp3"},
	})
	if err != nil || len(exactFile) != 1 || !strings.HasSuffix(exactFile[0].VirtPath, "01.mp3") {
		t.Fatalf("DownloadFolder with Files filter unexpected: %+v err=%v", exactFile, err)
	}

	if _, err := svc.DownloadFolder(ctx, "uncached_peer", api.DownloadFolderRequest{
		Dir: `Music\Unknown`,
	}); !errors.Is(err, api.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable when offline & uncached, got %v", err)
	}

	// Verify ListCached / SearchTree / CloseCached lifecycle.
	if cached := svc.ListCached(ctx); len(cached) == 0 {
		t.Fatal("expected cached browse entries")
	}
	if srch, err := svc.SearchTree(ctx, "mixedpeer", "flac", 10); err != nil || len(srch.Items) != 1 {
		t.Fatalf("SearchTree unexpected: %+v err=%v", srch, err)
	}
	if !svc.CloseCached(ctx, "mixedpeer") || svc.CloseCached(ctx, "mixedpeer") {
		t.Fatal("CloseCached should succeed once then return false")
	}

	// Verify OnFolderContentsResponse wakes waiting folder fetches with normalized slashes.
	_, ch, cancelWait := d.peers.WaitFolderContents("peer1", `Music\SA-002`)
	defer cancelWait()
	d.slskHandlers().OnFolderContentsResponse("peer1", &slsk.FolderContentsResponse{
		Token:      42,
		FolderPath: `music/sa-002/`,
		Folders: []slsk.ShareFolder{{
			Path:  `music/sa-002`,
			Files: []slsk.SharedFile{{Path: "01.flac", Size: 123}},
		}},
	})
	select {
	case resp := <-ch:
		if len(resp.Folders) != 1 || len(resp.Folders[0].Files) != 1 {
			t.Fatalf("unexpected folder response: %+v", resp)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for folder contents waiter delivery")
	}
}

func TestAutoBuddyOnDownloadAndPeerPicture(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Username = "me"
	cfg.Password = "secret"
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoBuddyOnDownload = "enqueue"

	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	d.handleDownloadLifecycle(ctx, "enqueue", "milesfan", `Music\Miles\01.flac`)
	peer, ok, err := d.db.GetPeer(ctx, "milesfan")
	if err != nil || !ok || !peer.IsBuddy || peer.Note != "Downloaded: Miles" {
		t.Fatalf("unexpected auto-buddy peer: ok=%v err=%v peer=%+v", ok, err, peer)
	}

	// Verify existing buddy note is preserved and not overwritten.
	_, _ = (peerService{d: d}).UpdatePeer(ctx, "milesfan", api.PeerUpdateRequest{Note: new("custom")})
	d.handleDownloadLifecycle(ctx, "enqueue", "milesfan", `Music\Other\02.flac`)
	peer2, _, _ := d.db.GetPeer(ctx, "milesfan")
	if peer2.Note != "custom" {
		t.Fatalf("expected existing peer note preserved, got %q", peer2.Note)
	}

	// Verify GetPeerPicture returns ErrNotFound when uncached, PNG bytes when cached.
	svc := peerService{d: d}
	if _, _, err := svc.GetPeerPicture(ctx, "milesfan"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	pngHeader := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 1}
	d.peers.SetUserInfo("milesfan", &slsk.UserInfoResponse{Picture: pngHeader})
	pic, ct, err := svc.GetPeerPicture(ctx, "milesfan")
	if err != nil || ct != "image/png" || len(pic) != len(pngHeader) {
		t.Fatalf("unexpected GetPeerPicture result: ct=%q len=%d err=%v", ct, len(pic), err)
	}
}

func TestDaemonConcurrentLifecycleAndShutdownRaceFree(t *testing.T) {
	ctx := context.Background()
	for range 10 {
		tmp := t.TempDir()
		cfg := config.Default()
		cfg.Username = "me"
		cfg.Password = "secret"
		cfg.ServerAddr = "127.0.0.1:1"
		cfg.ListenPort = 0
		cfg.DataDir = filepath.Join(tmp, "data")
		cfg.DownloadDir = filepath.Join(tmp, "dl")
		cfg.IncompleteDir = filepath.Join(tmp, "inc")
		cfg.AutoConnect = false
		cfg.RescanOnStartup = false

		d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		d.Start(ctx, true, true)

		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				_ = d.connectNet()
			})
			wg.Go(func() {
				_ = d.disconnectNet()
			})
			wg.Go(func() {
				d.spawnBackground(func(bgCtx context.Context) {
					select {
					case <-bgCtx.Done():
					case <-time.After(5 * time.Millisecond):
					}
				})
			})
			wg.Go(func() {
				d.wishlist.SetInterval(20 * time.Millisecond)
			})
		}
		wg.Go(func() {
			shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = d.Shutdown(shutCtx)
		})
		wg.Wait()
	}
}

func TestPackCatalogBrowseZlibMatchesLegacy(t *testing.T) {
	entries := []shares.FileEntry{
		{VirtPath: `Music\Alpha\01 - Track.flac`, Size: 12345, Duration: 210, SampleRate: 44100, BitDepth: 16, Flags: shares.FlagLossless},
		{VirtPath: `Music\Alpha\02 - Lossy.mp3`, Size: 5432, Duration: 180, Bitrate: 320, Flags: shares.FlagVBR},
		{VirtPath: `Music\日本語\03 - テスト.flac`, Size: 9999, Duration: 95, SampleRate: 96000, BitDepth: 24, Flags: shares.FlagLossless},
		{VirtPath: `VIP\Secret\04 - Private.flac`, Size: 7777, Duration: 300, SampleRate: 44100, BitDepth: 16, Flags: shares.FlagLossless},
	}
	cat := shares.NewCatalogFromEntries(entries, []uint32{3})
	// Check streamed public view matches legacy ShareFolder pack byte-for-byte after unpack.
	for _, reveal := range []bool{false, true} {
		pub, priv := cat.BrowseFolders(shares.PermPublic, reveal)
		legacyZlib, err := (&slsk.SharedFileListResponse{
			PublicFolders:  folderFilesToShareFolders(pub),
			PrivateFolders: folderFilesToShareFolders(priv),
		}).Pack()
		if err != nil {
			t.Fatalf("legacy Pack(reveal=%v): %v", reveal, err)
		}
		streamZlib, err := packCatalogBrowseZlib(cat, shares.PermPublic, reveal)
		if err != nil {
			t.Fatalf("packCatalogBrowseZlib(reveal=%v): %v", reveal, err)
		}
		got, err := slsk.UnpackSharedFileListResponse(streamZlib)
		if err != nil {
			t.Fatalf("UnpackSharedFileListResponse(stream): %v", err)
		}
		want, err := slsk.UnpackSharedFileListResponse(legacyZlib)
		if err != nil {
			t.Fatalf("UnpackSharedFileListResponse(legacy): %v", err)
		}
		if len(got.PublicFolders) != len(want.PublicFolders) || len(got.PrivateFolders) != len(want.PrivateFolders) {
			t.Fatalf("reveal=%v folder count mismatch: got=(%d,%d) want=(%d,%d)",
				reveal, len(got.PublicFolders), len(got.PrivateFolders), len(want.PublicFolders), len(want.PrivateFolders))
		}
		for i := range want.PublicFolders {
			if got.PublicFolders[i].Path != want.PublicFolders[i].Path || len(got.PublicFolders[i].Files) != len(want.PublicFolders[i].Files) {
				t.Fatalf("public folder %d mismatch: got=%+v want=%+v", i, got.PublicFolders[i], want.PublicFolders[i])
			}
			for j, wf := range want.PublicFolders[i].Files {
				gf := got.PublicFolders[i].Files[j]
				if gf != wf {
					t.Fatalf("public file (%d,%d) mismatch:\n got=%+v\nwant=%+v", i, j, gf, wf)
				}
			}
		}
	}
}

func TestDaemonPersistsAndRestoresWishlistResults(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false
	cfgPath := filepath.Join(tmp, "config.json")

	ctx := context.Background()
	d1, err := New(ctx, nil, cfgPath, cfg)
	if err != nil {
		t.Fatalf("New(d1): %v", err)
	}
	if err := d1.db.UpsertWishlist(ctx, store.WishlistEntry{
		ID:         "w1",
		Query:      "overtkill genestealer",
		AutoSearch: true,
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	sess, _, err := d1.searchMgr.EnsureWishlistSession("wishlist-w1", "overtkill genestealer")
	if err != nil {
		t.Fatal(err)
	}
	sess.AddResponse(search.PeerResponse{
		Username:      "delightful",
		Country:       "NL",
		UploadSpeed:   2_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_000, Bitrate: 320, Duration: 253},
		},
	})
	// Repeat exact response to verify deduplication before persistence.
	sess.AddResponse(search.PeerResponse{
		Username:      "delightful",
		Country:       "NL",
		UploadSpeed:   2_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_000, Bitrate: 320, Duration: 253},
		},
	})

	if err := d1.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown(d1): %v", err)
	}

	// Verify cache.db was created separately in DataDir.
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "cache.db")); err != nil {
		t.Fatalf("expected cache.db in DataDir: %v", err)
	}

	// Restart daemon: wishlist session and its hit must be restored immediately.
	d2, err := New(ctx, nil, cfgPath, cfg)
	if err != nil {
		t.Fatalf("New(d2): %v", err)
	}
	defer func() { _ = d2.Shutdown(ctx) }()

	restored, ok := d2.searchMgr.Get("wishlist-w1")
	if !ok {
		t.Fatal("expected wishlist-w1 session restored after restart")
	}
	if restored.HitCount() != 1 || restored.Query != "overtkill genestealer" {
		t.Fatalf("unexpected restored session: count=%d query=%q", restored.HitCount(), restored.Query)
	}

	// Closing the search tab via StopSearch clears persisted results so a 3rd start stays empty.
	if err := (searchService{d: d2}).StopSearch(ctx, "wishlist-w1"); err != nil {
		t.Fatalf("StopSearch(wishlist-w1): %v", err)
	}
	if left, err := d2.db.ListWishlistResults(ctx, "w1"); err != nil || len(left) != 0 {
		t.Fatalf("expected persisted results cleared by StopSearch, got (%d, %v)", len(left), err)
	}

	// UpsertWishlist without ID on an existing query is idempotent (reuses existing ID).
	svc := searchService{d: d2}
	autoOff := false
	updatedW, err := svc.UpsertWishlist(ctx, api.CreateWishlistRequest{
		Query:      "overtkill genestealer",
		AutoSearch: &autoOff,
	})
	if err != nil {
		t.Fatalf("idempotent UpsertWishlist failed: %v", err)
	}
	if updatedW.ID != "w1" || updatedW.AutoSearch {
		t.Fatalf("expected reused ID w1 and auto_search=false, got %+v", updatedW)
	}
	opened, err := svc.OpenWishlistSearch(ctx, "w1")
	if err != nil {
		t.Fatalf("OpenWishlistSearch failed: %v", err)
	}
	if opened.ID != "wishlist-w1" || opened.Query != "overtkill genestealer" {
		t.Fatalf("unexpected OpenWishlistSearch result: %+v", opened)
	}

	// Inbound query rate and runtime diagnostics report cleanly.
	d2.inboundStats.recordQuery(time.Now().Unix())
	diag := (diagnosticsService{d: d2}).Runtime(ctx)
	if diag.InboundQueriesTotal == 0 || diag.InboundQueriesPerS <= 0 || diag.Goroutines <= 0 {
		t.Fatalf("unexpected runtime diagnostics: %+v", diag)
	}
}

func TestSearchEvalDecoupledFromSendQueue(t *testing.T) {
	tmp := t.TempDir()
	musicDir := filepath.Join(tmp, "music")
	if err := os.MkdirAll(musicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(musicDir, "aphex twin track.flac"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.Shares = []config.ShareDir{{VirtualName: "music", Path: musicDir}}

	ctx := t.Context()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	if err := d.rescanShares(ctx, false); err != nil {
		t.Fatal(err)
	}

	// Start only the eval worker so searchSendCh stays undrained, proving
	// evaluation finishes without network dialing and drops stale replies cleanly.
	evalCtx := d.bg.Start()
	d.spawnBackground(func(ctx context.Context) { d.runSearchEvalWorker(ctx) })

	nm := slsk.NewNetManager(slsk.Config{}, slsk.Handlers{})
	d.searchEvalCh <- searchEvalTask{nm: nm, source: slsk.MsgTypeDistributed, username: "alice", token: 42, query: "no-such-match"}
	d.searchEvalCh <- searchEvalTask{nm: nm, source: slsk.MsgTypeDistributed, username: "bob", token: 43, query: "aphex"}

	select {
	case task := <-d.searchSendCh:
		if task.username != "bob" || task.token != 43 || len(task.resp.PublicFiles) != 1 {
			t.Fatalf("unexpected queued reply task: %+v", task)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for evaluated search hit")
	}

	// Verify runSearchSendWorker drops stale tasks without calling SendPeer.
	sendCtx, cancelSend := context.WithCancel(evalCtx)
	d.searchSendCh <- searchSendTask{
		nm:         nm,
		source:     slsk.MsgTypeDistributed,
		username:   "carol",
		token:      44,
		query:      "aphex",
		resp:       &slsk.FileSearchResponse{Token: 44},
		enqueuedAt: time.Now().Add(-searchReplyTimeout - time.Second),
	}
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		d.runSearchSendWorker(sendCtx)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(d.searchSendCh) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancelSend()
	<-sendDone
	if len(d.searchSendCh) != 0 {
		t.Fatalf("expected stale task drained, remaining=%d", len(d.searchSendCh))
	}
}

func TestConfigServicePublishesConfigUpdatedEvent(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.Shares = []config.ShareDir{}

	ctx := t.Context()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	evCh, unsub := d.broker.Subscribe(8)
	defer unsub()

	spec := "format:opus|flac,slot"
	cutoff := 2
	updated, err := (configService{d: d}).Patch(ctx, api.ConfigPatchRequest{
		SearchRankSpec:   &spec,
		SearchRankCutoff: &cutoff,
	})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if updated.SearchRankSpec != spec || updated.SearchRankCutoff != cutoff {
		t.Fatalf("unexpected patched config: %+v", updated)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-evCh:
			if ev.Type != events.TypeConfigUpdated {
				continue
			}
			payload, ok := ev.Payload.(events.ConfigUpdatedPayload)
			if !ok {
				t.Fatalf("unexpected config.updated payload type %T", ev.Payload)
			}
			if payload.SearchRankSpec != spec || payload.SearchRankCutoff != cutoff {
				t.Fatalf("unexpected config.updated payload: %+v", payload)
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for config.updated event")
		}
	}
}

func TestWishlistPromoteDemoteAndNestedRecursiveDownload(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false
	cfg.Shares = []config.ShareDir{}

	ctx := t.Context()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.Start(ctx, true, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	svc := searchService{d: d}
	if _, err := svc.StartSearch(ctx, api.StartSearchRequest{
		Query: "boards of canada",
		Mode:  events.SearchModeGlobal,
	}); !errors.Is(err, api.ErrUnavailable) {
		t.Fatalf("expected StartSearch while offline to return ErrUnavailable, got %v", err)
	}
	sess, err := d.searchMgr.StartSession("boards of canada", search.ModeGlobal)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	started := svc.sessionDTO(sess, d.snapshotConfig())
	d.searchMgr.AddResponse(started.Token, search.PeerResponse{
		Username: "peer1",
		Files: []search.ResponseFile{
			{VirtPath: `Music\BoC\01.flac`, Size: 100},
			{VirtPath: `Music\BoC\02.flac`, Size: 200},
		},
	})

	// Promote manual search session to wishlist while keeping stable session ID, hits, and token.
	wDTO, err := svc.UpsertWishlist(ctx, api.CreateWishlistRequest{
		Query:        "boards of canada",
		FromSearchID: started.ID,
	})
	if err != nil {
		t.Fatalf("UpsertWishlist promote: %v", err)
	}
	if wDTO.SessionID != started.ID || wDTO.HitCount != 2 {
		t.Fatalf("expected promoted wishlist session %s with 2 hits, got %+v", started.ID, wDTO)
	}
	if promoted, ok := d.searchMgr.Get(started.ID); !ok || promoted.Summary().WishlistID != wDTO.ID {
		t.Fatalf("expected stable search ID %s with wishlist_id=%s", started.ID, wDTO.ID)
	}

	// Demote wishlist back to a manual search session in place.
	demoted, err := svc.DeleteWishlist(ctx, wDTO.ID, true)
	if err != nil {
		t.Fatalf("DeleteWishlist demote: %v", err)
	}
	if demoted == nil || demoted.ID != started.ID || demoted.HitCount != 2 || demoted.Mode != "global" || demoted.WishlistID != "" {
		t.Fatalf("unexpected demoted session: %+v", demoted)
	}

	// Recursive browse download preserves nested relative subfolder hierarchy.
	d.browseMgr.Set(browse.NewTree("nestedpeer", []browse.Folder{
		{
			Path: `Music\Album`,
			Files: []browse.RemoteFile{
				{Name: "01.flac", Size: 100},
			},
		},
		{
			Path: `Music\Album\Scans`,
			Files: []browse.RemoteFile{
				{Name: "cover.jpg", Size: 50},
			},
		},
		{
			Path: `Music\Album\Disc 2\Bonus`,
			Files: []browse.RemoteFile{
				{Name: "02.flac", Size: 120},
			},
		},
	}))

	bsvc := browseService{d: d}
	snaps, err := bsvc.DownloadFolder(ctx, "nestedpeer", api.DownloadFolderRequest{
		Dir:       `Music\Album`,
		Recursive: true,
	})
	if err != nil {
		t.Fatalf("DownloadFolder recursive: %v", err)
	}
	if len(snaps) != 3 {
		t.Fatalf("expected 3 recursive snaps, got %d", len(snaps))
	}
	gotLocal := make(map[string]bool, len(snaps))
	for _, snap := range snaps {
		rel, relErr := filepath.Rel(cfg.DownloadDir, snap.LocalPath)
		if relErr != nil {
			t.Fatalf("filepath.Rel(%q, %q): %v", cfg.DownloadDir, snap.LocalPath, relErr)
		}
		gotLocal[filepath.ToSlash(rel)] = true
	}
	for _, wantRel := range []string{"Album/01.flac", "Album/Scans/cover.jpg", "Album/Disc 2/Bonus/02.flac"} {
		if !gotLocal[wantRel] {
			t.Fatalf("missing expected nested output path %q in %+v", wantRel, gotLocal)
		}
	}
}

type stubOfflineSender struct {
	transfers.PeerSender
	mu      sync.Mutex
	offline bool
}

func (s *stubOfflineSender) SendQueueUpload(_ context.Context, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offline {
		return errors.Join(transfers.ErrUserOffline, slsk.ErrUserOffline)
	}
	return nil
}

func TestDaemonOfflinePeerWaitWatchAndBannedSearch(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ListenPort = 0
	cfg.DataDir = filepath.Join(tmp, "data")
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	cfg.AutoConnect = false
	cfg.RescanOnStartup = false
	cfg.Shares = []config.ShareDir{}

	ctx := t.Context()
	d, err := New(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.Start(ctx, true, true)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(shutCtx)
	}()

	// Outbound search responses from banned peers are ignored.
	sess, err := d.searchMgr.StartSession("test album", search.ModeGlobal)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	d.policy.UpdateFlags("badpeer", false, true, false)
	handlers := d.slskHandlers()
	handlers.OnFileSearchResponse("badpeer", &slsk.FileSearchResponse{
		Token:       sess.Summary().Token,
		PublicFiles: []slsk.SharedFile{{Path: `music\bad.flac`, Size: 123}},
	})
	handlers.OnFileSearchResponse("goodpeer", &slsk.FileSearchResponse{
		Token:       sess.Summary().Token,
		PublicFiles: []slsk.SharedFile{{Path: `music\good.flac`, Size: 456}},
	})
	if res := sess.QueryResults(search.QueryParams{Limit: 10}); len(res.Items) != 1 || res.Items[0].Username != "goodpeer" {
		t.Fatalf("expected only goodpeer hit after ban filter, got %+v", res.Items)
	}

	// Offline peer pause -> WatchUser -> OnUserStatus(online) auto-resume.
	watched := make(chan string, 2)
	sender := &stubOfflineSender{offline: true}
	d.transferMgr = transfers.NewManager(
		transfers.WithConfig(transfersConfigFromApp(cfg)),
		transfers.WithDependencies(transfers.Dependencies{
			Broker: d.broker,
			Sender: sender,
			Policy: transferPolicyAdapter{d: d},
			OnWatchUser: func(_ context.Context, username string) {
				watched <- username
			},
		}),
	)
	d.transferMgr.SetOnline(ctx, true)

	snap, err := d.transferMgr.EnqueueDownload(ctx, transfers.DownloadRequest{
		Username: "offlinepeer",
		VirtPath: `music\album\01.m4a`,
		Size:     100,
	})
	if err != nil {
		t.Fatalf("EnqueueDownload: %v", err)
	}
	select {
	case u := <-watched:
		if u != "offlinepeer" {
			t.Fatalf("watched %q, want offlinepeer", u)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WatchUser callback")
	}
	if waiting := d.transferMgr.OfflineWaitingUsers(); len(waiting) != 1 || waiting[0] != "offlinepeer" {
		t.Fatalf("OfflineWaitingUsers = %v, want [offlinepeer]", waiting)
	}

	sender.mu.Lock()
	sender.offline = false
	sender.mu.Unlock()
	handlers.OnUserStatus(&slsk.GetUserStatus{Username: "offlinepeer", Status: slsk.StatusOnline})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		got, _ := d.transferMgr.Get(snap.ID)
		if got.State == transfers.StateQueued && got.Err == "" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := d.transferMgr.Get(snap.ID)
	t.Fatalf("expected auto-resume after OnUserStatus(online), got %+v", got)
}
