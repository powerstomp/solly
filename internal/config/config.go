// Package config loads, validates, normalizes, and atomically persists JSON daemon configuration.
package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/powerstomp/solly/internal/dlpath"
)

// ShareDir configures a local directory mapped to a Soulseek virtual share name.
type ShareDir struct {
	VirtualName string `json:"virtual_name"`
	Path        string `json:"path"`
	BuddyOnly   bool   `json:"buddy_only"`
}

// VirtualPrefix returns the normalized Soulseek virtual root prefix ending with a backslash.
func (s ShareDir) VirtualPrefix() string {
	return NormalizeVirtualName(s.VirtualName) + `\`
}

// AutoBuddyMode controls when a peer is automatically added as a buddy on downloads.
type AutoBuddyMode string

const (
	AutoBuddyOff      AutoBuddyMode = "off"
	AutoBuddyEnqueue  AutoBuddyMode = "enqueue"
	AutoBuddyComplete AutoBuddyMode = "complete"
)

// Config holds the daemon runtime configuration.
type Config struct {
	ServerAddr              string        `json:"server_addr"`
	Username                string        `json:"username"`
	Password                string        `json:"password"`
	ListenPort              uint16        `json:"listen_port"`
	HTTPListenAddr          string        `json:"http_listen_addr"`
	HTTPAuthToken           string        `json:"http_auth_token,omitempty"`
	AllowedOrigins          []string      `json:"allowed_origins,omitempty"`
	DataDir                 string        `json:"data_dir"`
	DownloadDir             string        `json:"download_dir"`
	IncompleteDir           string        `json:"incomplete_dir"`
	MaxSearchResults        int           `json:"max_search_results"`
	MinSearchChars          int           `json:"min_search_chars"`
	SearchEnabled           bool          `json:"search_enabled"`
	RevealBuddyShares       bool          `json:"reveal_buddy_shares"`
	UploadSlots             int           `json:"upload_slots"`
	MaxDownloadSpeedKBps    int           `json:"max_download_speed_kbps"`
	MaxUploadSpeedKBps      int           `json:"max_upload_speed_kbps"`
	MaxQueueSize            int           `json:"max_queue_size"`
	MaxUserQueueFiles       int           `json:"max_user_queue_files"`
	MaxPeers                int           `json:"max_peers"`
	MaxBrowseFrameMB        int           `json:"max_browse_frame_mb"`
	MaxBrowseDecompressedMB int           `json:"max_browse_decompressed_mb"`
	TransferIdleTimeoutSec  int           `json:"transfer_idle_timeout_sec"`
	PreferBuddies           bool          `json:"prefer_buddies"`
	BuddiesNoLimits         bool          `json:"buddies_no_limits"`
	DownloadPathTemplate    string        `json:"download_path_template"`
	SearchRankSpec          string        `json:"search_rank_spec,omitempty"`
	SearchRankCutoff        int           `json:"search_rank_cutoff"`
	AutoBuddyOnDownload     AutoBuddyMode `json:"auto_buddy_on_download"`
	AutoBuddyNote           string        `json:"auto_buddy_note,omitempty"`
	RescanOnStartup         bool          `json:"rescan_on_startup"`
	AutoConnect             bool          `json:"auto_connect"`
	AutoJoinRooms           []string      `json:"auto_join_rooms,omitempty"`
	UserInfoDescription     string        `json:"user_info_description,omitempty"`
	UserInfoPicture         string        `json:"user_info_picture,omitempty"`
	ShareFilters            []string      `json:"share_filters"`
	Shares                  []ShareDir    `json:"shares"`
}

// Default returns baseline daemon configuration.
func Default() Config {
	return Config{
		ServerAddr:              "server.slsknet.org:2242",
		ListenPort:              12234,
		HTTPListenAddr:          "127.0.0.1:12235",
		DataDir:                 "./data",
		DownloadDir:             "./downloads",
		IncompleteDir:           "./data/incomplete",
		MaxSearchResults:        100,
		MinSearchChars:          3,
		SearchEnabled:           true,
		UploadSlots:             3,
		MaxQueueSize:            10000,
		MaxUserQueueFiles:       100,
		MaxPeers:                512,
		MaxBrowseFrameMB:        128,
		MaxBrowseDecompressedMB: 512,
		TransferIdleTimeoutSec:  60,
		DownloadPathTemplate:    dlpath.DefaultTemplate,
		SearchRankCutoff:        1,
		AutoBuddyOnDownload:     AutoBuddyOff,
		RescanOnStartup:         true,
		AutoConnect:             true,
		ShareFilters: []string{
			".*",
			`.*\`,
			`@eaDir\`,
			`#recycle\`,
			`#snapshot\`,
			"desktop.ini",
			"Thumbs.db",
		},
	}
}

// NeedSetup reports whether Soulseek login credentials are missing.
func (c Config) NeedSetup() bool {
	return strings.TrimSpace(c.Username) == "" || c.Password == ""
}

// Load reads JSON configuration from path, falling back to Default if missing.
// Missing fields inherit defaults, share roots are normalized, and the result is validated.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.Normalize()
			return cfg, nil
		}
		return Config{}, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save validates and atomically writes cfg as indented JSON to path using temp-file + rename.
func (c Config) Save(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config path must not be empty")
	}
	if err := c.Validate(); err != nil {
		return err
	}

	data, err := json.Marshal(c, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".solly-config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Normalize cleans string fields, directory paths, and share roots.
func (c *Config) Normalize() {
	c.ServerAddr = strings.TrimSpace(c.ServerAddr)
	c.Username = strings.TrimSpace(c.Username)
	c.HTTPListenAddr = strings.TrimSpace(c.HTTPListenAddr)
	c.DataDir = normalizeDirPath(c.DataDir)
	c.DownloadDir = normalizeDirPath(c.DownloadDir)
	c.IncompleteDir = normalizeDirPath(c.IncompleteDir)
	if strings.TrimSpace(c.DownloadPathTemplate) == "" {
		c.DownloadPathTemplate = dlpath.DefaultTemplate
	}
	c.SearchRankSpec = strings.TrimSpace(c.SearchRankSpec)
	if c.SearchRankCutoff < 0 {
		c.SearchRankCutoff = 0
	}
	c.AutoBuddyOnDownload = AutoBuddyMode(strings.ToLower(strings.TrimSpace(string(c.AutoBuddyOnDownload))))
	if c.AutoBuddyOnDownload == "" {
		c.AutoBuddyOnDownload = AutoBuddyOff
	}
	c.AutoBuddyNote = strings.TrimSpace(c.AutoBuddyNote)
	if len(c.Shares) > 0 {
		c.Shares = NormalizeShares(c.Shares)
	}
}

// Validate checks configuration invariants and returns a descriptive error on invalid fields.
func (c Config) Validate() error {
	if err := validateHostPort(c.ServerAddr, false); err != nil {
		return fmt.Errorf("invalid server_addr %q: %w", c.ServerAddr, err)
	}
	if err := c.validateHTTPListenAddr(); err != nil {
		return err
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return errors.New("data_dir must not be empty")
	}
	if strings.TrimSpace(c.DownloadDir) == "" {
		return errors.New("download_dir must not be empty")
	}
	if strings.TrimSpace(c.IncompleteDir) == "" {
		return errors.New("incomplete_dir must not be empty")
	}
	if c.MaxSearchResults < 1 {
		return fmt.Errorf("max_search_results must be >= 1, got %d", c.MaxSearchResults)
	}
	if c.MinSearchChars < 1 {
		return fmt.Errorf("min_search_chars must be >= 1, got %d", c.MinSearchChars)
	}
	if c.UploadSlots < 0 {
		return fmt.Errorf("upload_slots must be >= 0, got %d", c.UploadSlots)
	}
	if c.MaxDownloadSpeedKBps < 0 {
		return fmt.Errorf("max_download_speed_kbps must be >= 0, got %d", c.MaxDownloadSpeedKBps)
	}
	if c.MaxUploadSpeedKBps < 0 {
		return fmt.Errorf("max_upload_speed_kbps must be >= 0, got %d", c.MaxUploadSpeedKBps)
	}
	if c.MaxQueueSize < 0 {
		return fmt.Errorf("max_queue_size must be >= 0, got %d", c.MaxQueueSize)
	}
	if c.MaxUserQueueFiles < 0 {
		return fmt.Errorf("max_user_queue_files must be >= 0, got %d", c.MaxUserQueueFiles)
	}
	if c.MaxPeers < 0 {
		return fmt.Errorf("max_peers must be >= 0, got %d", c.MaxPeers)
	}
	if c.MaxBrowseFrameMB < 0 {
		return fmt.Errorf("max_browse_frame_mb must be >= 0, got %d", c.MaxBrowseFrameMB)
	}
	if c.MaxBrowseDecompressedMB < 0 {
		return fmt.Errorf("max_browse_decompressed_mb must be >= 0, got %d", c.MaxBrowseDecompressedMB)
	}
	if c.TransferIdleTimeoutSec < 0 {
		return fmt.Errorf("transfer_idle_timeout_sec must be >= 0, got %d", c.TransferIdleTimeoutSec)
	}
	if err := dlpath.ValidateTemplate(c.DownloadPathTemplate); err != nil {
		return fmt.Errorf("invalid download_path_template: %w", err)
	}
	if c.SearchRankCutoff < 0 {
		return fmt.Errorf("search_rank_cutoff must be >= 0, got %d", c.SearchRankCutoff)
	}
	switch c.AutoBuddyOnDownload {
	case "", AutoBuddyOff, AutoBuddyEnqueue, AutoBuddyComplete:
	default:
		return fmt.Errorf("invalid auto_buddy_on_download %q", c.AutoBuddyOnDownload)
	}
	return validateShares(c.Shares)
}

func (c Config) validateHTTPListenAddr() error {
	addr := strings.TrimSpace(c.HTTPListenAddr)
	if addr == "" {
		return errors.New("http_listen_addr must not be empty")
	}
	if sockPath, ok := strings.CutPrefix(addr, "unix:"); ok {
		if strings.TrimSpace(strings.TrimPrefix(sockPath, "//")) == "" {
			return fmt.Errorf("invalid http_listen_addr %q: empty unix socket path", c.HTTPListenAddr)
		}
		return nil
	}
	if err := validateHostPort(addr, true); err != nil {
		return fmt.Errorf("invalid http_listen_addr %q: %w", c.HTTPListenAddr, err)
	}
	if !IsLoopbackHTTPAddr(addr) && strings.TrimSpace(c.HTTPAuthToken) == "" {
		return errors.New("http_auth_token is required when http_listen_addr is non-loopback")
	}
	return nil
}

// IsLoopbackHTTPAddr reports whether addr targets a local loopback TCP interface or Unix socket.
func IsLoopbackHTTPAddr(addr string) bool {
	addr = strings.TrimSpace(addr)
	if strings.HasPrefix(addr, "unix:") {
		return true
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NormalizeSharePath trims surrounding whitespace and cleans a filesystem share path.
func NormalizeSharePath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

// NormalizeVirtualName sanitizes a Soulseek virtual share root name following nicotine-plus semantics.
func NormalizeVirtualName(name string) string {
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, `\`, "_")
	name = strings.Trim(name, ` "`+"\t\r\n")
	switch name {
	case "", ".":
		if name == "." {
			return "_"
		}
		return "Shared"
	case "..":
		return "__"
	}
	return name
}

// NormalizeShares cleans each ShareDir path, derives missing virtual names from the directory
// base name, normalizes virtual names, and deduplicates colliding virtual names.
func NormalizeShares(shares []ShareDir) []ShareDir {
	if len(shares) == 0 {
		return nil
	}
	out := make([]ShareDir, len(shares))
	used := make(map[string]struct{}, len(shares))
	for i, s := range shares {
		cleanPath := NormalizeSharePath(s.Path)
		vname := strings.TrimSpace(s.VirtualName)
		if vname == "" {
			vname = defaultVirtualName(cleanPath)
		}
		base := NormalizeVirtualName(vname)
		candidate := base
		for counter := 1; ; counter++ {
			if _, exists := used[candidate]; !exists {
				break
			}
			candidate = base + strconv.Itoa(counter)
		}
		used[candidate] = struct{}{}
		out[i] = ShareDir{
			VirtualName: candidate,
			Path:        cleanPath,
			BuddyOnly:   s.BuddyOnly,
		}
	}
	return out
}

func defaultVirtualName(cleanPath string) string {
	if cleanPath == "" {
		return "Shared"
	}
	vol := filepath.VolumeName(cleanPath)
	trimmed := strings.TrimPrefix(cleanPath, vol)
	if trimmed == "" || trimmed == string(filepath.Separator) {
		return "Shared"
	}
	base := filepath.Base(cleanPath)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "Shared"
	}
	return base
}

func normalizeDirPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func validateHostPort(addr string, allowZeroPort bool) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !allowZeroPort && strings.TrimSpace(host) == "" {
		return errors.New("missing host")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid port %q", portStr)
	}
	minPort := 1
	if allowZeroPort {
		minPort = 0
	}
	if port < minPort || port > 65535 {
		return fmt.Errorf("port %d out of range", port)
	}
	return nil
}

func validateShares(shares []ShareDir) error {
	seenNames := make(map[string]struct{}, len(shares))
	seenPaths := make(map[string]struct{}, len(shares))
	for i, s := range shares {
		cleanPath := NormalizeSharePath(s.Path)
		if cleanPath == "" {
			return fmt.Errorf("shares[%d]: path must not be empty", i)
		}
		if _, dup := seenPaths[cleanPath]; dup {
			return fmt.Errorf("shares[%d]: duplicate path %q", i, cleanPath)
		}
		seenPaths[cleanPath] = struct{}{}

		vname := strings.TrimSpace(s.VirtualName)
		if vname == "" {
			continue
		}
		if strings.ContainsAny(vname, `/\`) {
			return fmt.Errorf("shares[%d]: virtual_name %q must not contain path separators", i, vname)
		}
		if vname == "." || vname == ".." {
			return fmt.Errorf("shares[%d]: invalid virtual_name %q", i, vname)
		}
		if _, dup := seenNames[vname]; dup {
			return fmt.Errorf("shares[%d]: duplicate virtual_name %q", i, vname)
		}
		seenNames[vname] = struct{}{}
	}
	return nil
}

// Clone returns a deep copy of Config so callers can mutate slices safely.
func (c Config) Clone() Config {
	c.AllowedOrigins = slices.Clone(c.AllowedOrigins)
	c.AutoJoinRooms = slices.Clone(c.AutoJoinRooms)
	c.ShareFilters = slices.Clone(c.ShareFilters)
	c.Shares = slices.Clone(c.Shares)
	return c
}
