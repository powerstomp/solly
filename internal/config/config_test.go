package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.ServerAddr != "server.slsknet.org:2242" {
		t.Fatalf("unexpected ServerAddr: %q", cfg.ServerAddr)
	}
	if cfg.ListenPort != 2234 {
		t.Fatalf("unexpected ListenPort: %d", cfg.ListenPort)
	}
	if cfg.HTTPListenAddr != "127.0.0.1:8080" {
		t.Fatalf("unexpected HTTPListenAddr: %q", cfg.HTTPListenAddr)
	}
	if cfg.MaxSearchResults != 100 || cfg.MinSearchChars != 3 {
		t.Fatalf("unexpected search defaults: max=%d min=%d", cfg.MaxSearchResults, cfg.MinSearchChars)
	}
	if !cfg.SearchEnabled || cfg.UploadSlots != 3 {
		t.Fatalf("unexpected transfer/search defaults: search=%v slots=%d", cfg.SearchEnabled, cfg.UploadSlots)
	}
	if cfg.MaxPeers != 512 || cfg.MaxBrowseFrameMB != 64 || cfg.MaxBrowseDecompressedMB != 128 || cfg.TransferIdleTimeoutSec != 60 {
		t.Fatalf("unexpected cap/timeout defaults: maxPeers=%d browseFrameMB=%d browseDecompMB=%d idleSec=%d",
			cfg.MaxPeers, cfg.MaxBrowseFrameMB, cfg.MaxBrowseDecompressedMB, cfg.TransferIdleTimeoutSec)
	}
	if len(cfg.ShareFilters) == 0 {
		t.Fatal("expected non-empty default ShareFilters")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() failed: %v", err)
	}
	if !cfg.NeedSetup() {
		t.Fatal("expected Default() to require credential setup")
	}
}

func TestLoadMissingFallsBackToDefault(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("Load missing file error: %v", err)
	}
	if cfg.ServerAddr != Default().ServerAddr || cfg.ListenPort != Default().ListenPort {
		t.Fatalf("expected defaults on missing file, got %+v", cfg)
	}
}

func TestLoadPartialMergesDefaultsAndNormalizesShares(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	musicA := filepath.Join(dir, "music-a")
	musicB := filepath.Join(dir, "music-b")

	raw := `{
		"username": " alice ",
		"password": "secret",
		"shares": [
			{"path": "` + filepath.ToSlash(musicA) + `"},
			{"virtual_name": "music-a", "path": "` + filepath.ToSlash(musicB) + `", "buddy_only": true}
		]
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write partial config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Username != "alice" || cfg.Password != "secret" || cfg.NeedSetup() {
		t.Fatalf("unexpected credentials: %q / %q", cfg.Username, cfg.Password)
	}
	if cfg.ServerAddr != Default().ServerAddr || cfg.UploadSlots != Default().UploadSlots {
		t.Fatalf("expected omitted fields to inherit defaults: %+v", cfg)
	}
	if len(cfg.Shares) != 2 {
		t.Fatalf("expected 2 shares, got %d", len(cfg.Shares))
	}
	if cfg.Shares[0].VirtualName != "music-a" || cfg.Shares[1].VirtualName != "music-a1" {
		t.Fatalf("unexpected normalized virtual names: %+v", cfg.Shares)
	}
	if cfg.Shares[0].VirtualPrefix() != `music-a\` {
		t.Fatalf("unexpected VirtualPrefix: %q", cfg.Shares[0].VirtualPrefix())
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")

	cfg := Default()
	cfg.Username = "bob"
	cfg.Password = "hunter2"
	cfg.ListenPort = 52234
	cfg.RevealBuddyShares = true
	cfg.MaxUploadSpeedKBps = 2500
	cfg.AutoJoinRooms = []string{"nicotine", "indie"}
	cfg.Shares = NormalizeShares([]ShareDir{
		{VirtualName: "flac", Path: filepath.Join(dir, "flac")},
		{VirtualName: "private", Path: filepath.Join(dir, "private"), BuddyOnly: true},
	})

	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Verify no temporary files remain in target directory.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("unexpected directory entries after atomic save: %v", entries)
	}

	// Overwrite existing file atomically.
	cfg.MaxSearchResults = 200
	if err := cfg.Save(path); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Save failed: %v", err)
	}
	if loaded.Username != "bob" || loaded.ListenPort != 52234 || loaded.MaxSearchResults != 200 {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
	if !loaded.RevealBuddyShares || loaded.MaxUploadSpeedKBps != 2500 {
		t.Fatalf("round-trip flags/limits mismatch: %+v", loaded)
	}
	if len(loaded.Shares) != 2 || !loaded.Shares[1].BuddyOnly {
		t.Fatalf("round-trip shares mismatch: %+v", loaded.Shares)
	}
}

func TestValidate(t *testing.T) {
	validBase := func() Config {
		c := Default()
		c.Shares = []ShareDir{{VirtualName: "music", Path: filepath.Join(t.TempDir(), "music")}}
		return c
	}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{
			name:    "invalid server_addr",
			mutate:  func(c *Config) { c.ServerAddr = "server.slsknet.org" },
			wantErr: "invalid server_addr",
		},
		{
			name:    "zero server port",
			mutate:  func(c *Config) { c.ServerAddr = "server.slsknet.org:0" },
			wantErr: "out of range",
		},
		{
			name:    "non-loopback http without token",
			mutate:  func(c *Config) { c.HTTPListenAddr = "0.0.0.0:8080" },
			wantErr: "http_auth_token is required",
		},
		{
			name: "non-loopback http with token",
			mutate: func(c *Config) {
				c.HTTPListenAddr = "0.0.0.0:8080"
				c.HTTPAuthToken = "top-secret"
			},
		},
		{
			name:   "localhost http without token",
			mutate: func(c *Config) { c.HTTPListenAddr = "localhost:8080" },
		},
		{
			name:   "ipv6 loopback without token",
			mutate: func(c *Config) { c.HTTPListenAddr = "[::1]:8080" },
		},
		{
			name:   "unix socket without token",
			mutate: func(c *Config) { c.HTTPListenAddr = "unix:///tmp/sovlseek.sock" },
		},
		{
			name:    "empty unix socket path",
			mutate:  func(c *Config) { c.HTTPListenAddr = "unix://" },
			wantErr: "empty unix socket path",
		},
		{
			name:    "zero max_search_results",
			mutate:  func(c *Config) { c.MaxSearchResults = 0 },
			wantErr: "max_search_results",
		},
		{
			name:    "zero min_search_chars",
			mutate:  func(c *Config) { c.MinSearchChars = 0 },
			wantErr: "min_search_chars",
		},
		{
			name:    "negative upload_slots",
			mutate:  func(c *Config) { c.UploadSlots = -1 },
			wantErr: "upload_slots",
		},
		{
			name:    "negative max_peers",
			mutate:  func(c *Config) { c.MaxPeers = -1 },
			wantErr: "max_peers",
		},
		{
			name:    "negative max_browse_frame_mb",
			mutate:  func(c *Config) { c.MaxBrowseFrameMB = -1 },
			wantErr: "max_browse_frame_mb",
		},
		{
			name:    "negative max_browse_decompressed_mb",
			mutate:  func(c *Config) { c.MaxBrowseDecompressedMB = -1 },
			wantErr: "max_browse_decompressed_mb",
		},
		{
			name:    "negative transfer_idle_timeout_sec",
			mutate:  func(c *Config) { c.TransferIdleTimeoutSec = -1 },
			wantErr: "transfer_idle_timeout_sec",
		},
		{
			name:    "share empty path",
			mutate:  func(c *Config) { c.Shares = []ShareDir{{VirtualName: "music", Path: "  "}} },
			wantErr: "path must not be empty",
		},
		{
			name:    "share empty virtual_name allowed",
			mutate:  func(c *Config) { c.Shares[0].VirtualName = "  " },
			wantErr: "",
		},
		{
			name:    "share slash in virtual_name",
			mutate:  func(c *Config) { c.Shares[0].VirtualName = "a/b" },
			wantErr: "path separators",
		},
		{
			name:    "share dotdot virtual_name",
			mutate:  func(c *Config) { c.Shares[0].VirtualName = ".." },
			wantErr: "invalid virtual_name",
		},
		{
			name: "duplicate share paths",
			mutate: func(c *Config) {
				p := c.Shares[0].Path
				c.Shares = append(c.Shares, ShareDir{VirtualName: "other", Path: p + string(filepath.Separator)})
			},
			wantErr: "duplicate path",
		},
		{
			name: "duplicate virtual_name",
			mutate: func(c *Config) {
				c.Shares = append(c.Shares, ShareDir{VirtualName: "music", Path: filepath.Join(t.TempDir(), "other")})
			},
			wantErr: "duplicate virtual_name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validBase()
			tc.mutate(&c)
			err := c.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected Validate error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestNormalizeVirtualNameAndShares(t *testing.T) {
	if got := NormalizeVirtualName(""); got != "Shared" {
		t.Fatalf("empty virtual name = %q, want Shared", got)
	}
	if got := NormalizeVirtualName("."); got != "_" {
		t.Fatalf("dot virtual name = %q, want _", got)
	}
	if got := NormalizeVirtualName(".."); got != "__" {
		t.Fatalf("dotdot virtual name = %q, want __", got)
	}
	if got := NormalizeVirtualName(` "my/rock\mix" `); got != "my_rock_mix" {
		t.Fatalf("sanitized virtual name = %q, want my_rock_mix", got)
	}

	dir := t.TempDir()
	normalized := NormalizeShares([]ShareDir{
		{Path: filepath.Join(dir, "albums") + string(filepath.Separator)},
		{VirtualName: "albums", Path: filepath.Join(dir, "albums2")},
		{VirtualName: "albums", Path: filepath.Join(dir, "albums3"), BuddyOnly: true},
	})
	if len(normalized) != 3 {
		t.Fatalf("expected 3 shares, got %d", len(normalized))
	}
	wantNames := []string{"albums", "albums1", "albums2"}
	for i, want := range wantNames {
		if normalized[i].VirtualName != want {
			t.Fatalf("share[%d].VirtualName = %q, want %q", i, normalized[i].VirtualName, want)
		}
	}

	orig := Default()
	orig.Shares = normalized
	cloned := orig.Clone()
	cloned.Shares[0].VirtualName = "changed"
	cloned.ShareFilters[0] = "changed"
	if orig.Shares[0].VirtualName == "changed" || orig.ShareFilters[0] == "changed" {
		t.Fatal("Clone did not isolate slices")
	}
}

func TestSaveRejectsEmptyPathAndInvalidConfig(t *testing.T) {
	cfg := Default()
	if err := cfg.Save(""); err == nil {
		t.Fatal("expected error for empty config path")
	}
	cfg.MaxSearchResults = -1
	if err := cfg.Save(filepath.Join(t.TempDir(), "cfg.json")); err == nil {
		t.Fatal("expected error saving invalid config")
	}
}
