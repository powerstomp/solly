package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/powerstomp/sovlseek/internal/api"
	"github.com/powerstomp/sovlseek/internal/config"
	"github.com/powerstomp/sovlseek/internal/search"
	"github.com/powerstomp/sovlseek/internal/slsk"
	"github.com/powerstomp/sovlseek/internal/store"
)

func TestDaemonWiringSharesAPIAndShutdown(t *testing.T) {
	tmp := t.TempDir()
	shareDir := filepath.Join(tmp, "music")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create a valid shared file in shareDir.
	if err := os.WriteFile(filepath.Join(shareDir, "Miles Davis - So What.flac"), []byte("not-a-real-flac"), 0o644); err != nil {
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
	}
	cfg.Normalize()

	cfgPath := filepath.Join(tmp, "config.json")
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	d, err := newDaemon(ctx, nil, cfgPath, cfg)
	if err != nil {
		t.Fatalf("newDaemon failed: %v", err)
	}
	d.Start(ctx, true, true)

	srv := httptest.NewServer(d.httpHandler())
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
	if shSummary.FileCount != 1 {
		t.Fatalf("expected 1 shared file, got %d", shSummary.FileCount)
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

	// Start search & enqueue download via REST API.
	sReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/searches", bytes.NewReader([]byte(`{"query":"miles davis"}`)))
	sReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatal(err)
	}
	var sess api.SearchSessionDTO
	_ = json.NewDecoder(resp.Body).Decode(&sess)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || sess.Query != "miles davis" {
		t.Fatalf("start search failed: status=%d sess=%+v", resp.StatusCode, sess)
	}

	// Verify shutdown stops inbound search responses first and closes cleanly.
	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if !d.shuttingDown.Load() {
		t.Fatal("expected shuttingDown=true after Shutdown")
	}
	// Calling OnFileSearchRequest after Shutdown must be a safe no-op.
	d.slskHandlers().OnFileSearchRequest(ctx, slsk.MsgTypeServer, "bob", 1, "miles")
}

func TestRunRejectsNonLoopbackWithoutToken(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	err := run([]string{
		"-config", cfgPath,
		"-http", "0.0.0.0:8080",
		"-data-dir", filepath.Join(tmp, "data"),
		"-no-connect",
		"-no-scan",
	})
	if err == nil {
		t.Fatal("expected run to reject non-loopback HTTP address without auth token")
	}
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
	d, err := newDaemon(ctx, nil, filepath.Join(tmp, "config.json"), cfg)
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
		{ID: "w1", Query: "autechre amber", AutoSearch: true, FilterJSON: "{}", CreatedAt: base},
		{ID: "w2", Query: "skip me", AutoSearch: false, FilterJSON: "{}", CreatedAt: base.Add(time.Millisecond)},
		{ID: "w3", Query: "boards of canada", AutoSearch: true, FilterJSON: "{}", CreatedAt: base.Add(2 * time.Millisecond)},
	} {
		if err := d.db.UpsertWishlist(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.connectNet(ctx); err != nil {
		t.Fatalf("connectNet: %v", err)
	}
	// Wait until the client has processed CodeWishlistInterval from the mock server.
	waitDeadline := time.Now().Add(3 * time.Second)
	for {
		d.wishlistMu.Lock()
		active := d.wishlistCancel != nil
		d.wishlistMu.Unlock()
		if active {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatal("timed out waiting for client OnWishlistInterval")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Speed up interval locally after server handshake to test 3 round-robin ticks quickly.
	d.setWishlistInterval(25 * time.Millisecond)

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
