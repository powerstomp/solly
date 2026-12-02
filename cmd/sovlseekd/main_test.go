package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/powerstomp/sovlseek/internal/api"
	"github.com/powerstomp/sovlseek/internal/config"
	"github.com/powerstomp/sovlseek/internal/slsk"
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
