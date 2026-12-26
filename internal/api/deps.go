// Package api exposes the OpenAPI HTTP control plane and SSE event stream.
package api

import (
	"context"
	"errors"
	"time"

	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/transfers"
)

// Common sentinel errors mapped to HTTP status codes by API handlers.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	ErrUnavailable  = errors.New("service unavailable")
	ErrConflict     = errors.New("conflict")
	ErrTooLarge     = errors.New("payload too large")
	ErrTimeout      = errors.New("timeout")
)

// PeerStatus identifies a peer's Soulseek availability status on the wire.
type PeerStatus string

const (
	PeerStatusOnline  PeerStatus = "online"
	PeerStatusAway    PeerStatus = "away"
	PeerStatusOffline PeerStatus = "offline"
	PeerStatusUnknown PeerStatus = "unknown"
)

// ChatKind identifies whether a chat message is from a room or private chat.
type ChatKind string

const (
	ChatKindRoom ChatKind = "room"
	ChatKindPM   ChatKind = "pm"
)

// SortDir specifies ascending or descending sort order on list endpoints.
type SortDir string

const (
	SortDirAsc  SortDir = "asc"
	SortDirDesc SortDir = "desc"
)

// SearchSort specifies the sort field on search result endpoints.
type SearchSort string

const (
	SearchSortRank     SearchSort = "rank"
	SearchSortArrival  SearchSort = "arrival"
	SearchSortNone     SearchSort = "none"
	SearchSortSize     SearchSort = "size"
	SearchSortBitrate  SearchSort = "bitrate"
	SearchSortQuality  SearchSort = "quality"
	SearchSortDuration SearchSort = "duration"
	SearchSortFilename SearchSort = "filename"
	SearchSortDir      SearchSort = "dir"
	SearchSortExt      SearchSort = "ext"
	SearchSortUsername SearchSort = "username"
	SearchSortUser     SearchSort = "user"
	SearchSortCountry  SearchSort = "country"
	SearchSortSpeed    SearchSort = "speed"
	SearchSortQueue    SearchSort = "queue"
)

// TransferSort specifies the sort field on transfer list endpoints.
type TransferSort string

const (
	TransferSortStatus  TransferSort = "status"
	TransferSortCreated TransferSort = "created"
	TransferSortRecent  TransferSort = "recent"
	TransferSortUser    TransferSort = "user"
)

// PeerFilter selects a subset of stored peers on GET /api/v1/peers.
type PeerFilter string

const (
	PeerFilterBuddy   PeerFilter = "buddy"
	PeerFilterBanned  PeerFilter = "banned"
	PeerFilterIgnored PeerFilter = "ignored"
)

// StatusSnapshot summarizes daemon runtime and Soulseek network state.
type StatusSnapshot struct {
	State            events.ConnState `json:"state" enum:"disconnected,connecting,handshaking,online,reconnecting,auth_failed,shutting_down,unknown"`
	Online           bool             `json:"online"`
	Username         string           `json:"username,omitempty"`
	ServerAddr       string           `json:"server_addr,omitempty"`
	ListenPort       uint16           `json:"listen_port,omitempty"`
	NeedSetup        bool             `json:"need_setup"`
	SharesCount      int              `json:"shares_count"`
	SharesScanning   bool             `json:"shares_scanning"`
	ActiveDownloads  int              `json:"active_downloads"`
	ActiveUploads    int              `json:"active_uploads"`
	ErroredDownloads int              `json:"errored_downloads"`
	ErroredUploads   int              `json:"errored_uploads"`
	DownloadBps      uint64           `json:"download_bps"`
	UploadBps        uint64           `json:"upload_bps"`
	Error            string           `json:"error,omitempty"`
}

// ConfigView exposes configuration with password redacted.
type ConfigView struct {
	ServerAddr              string               `json:"server_addr"`
	Username                string               `json:"username"`
	Password                string               `json:"password"`
	PasswordSet             bool                 `json:"password_set"`
	ListenPort              uint16               `json:"listen_port"`
	HTTPListenAddr          string               `json:"http_listen_addr"`
	HTTPAuthToken           string               `json:"http_auth_token"`
	AllowedOrigins          []string             `json:"allowed_origins"`
	DataDir                 string               `json:"data_dir"`
	DownloadDir             string               `json:"download_dir"`
	IncompleteDir           string               `json:"incomplete_dir"`
	MaxSearchResults        int                  `json:"max_search_results"`
	MinSearchChars          int                  `json:"min_search_chars"`
	SearchEnabled           bool                 `json:"search_enabled"`
	RevealBuddyShares       bool                 `json:"reveal_buddy_shares"`
	UploadSlots             int                  `json:"upload_slots"`
	MaxDownloadSpeedKBps    int                  `json:"max_download_speed_kbps"`
	MaxUploadSpeedKBps      int                  `json:"max_upload_speed_kbps"`
	MaxQueueSize            int                  `json:"max_queue_size"`
	MaxUserQueueFiles       int                  `json:"max_user_queue_files"`
	MaxPeers                int                  `json:"max_peers"`
	MaxBrowseFrameMB        int                  `json:"max_browse_frame_mb"`
	MaxBrowseDecompressedMB int                  `json:"max_browse_decompressed_mb"`
	TransferIdleTimeoutSec  int                  `json:"transfer_idle_timeout_sec"`
	PreferBuddies           bool                 `json:"prefer_buddies"`
	BuddiesNoLimits         bool                 `json:"buddies_no_limits"`
	DownloadPathTemplate    string               `json:"download_path_template"`
	SearchRankSpec          string               `json:"search_rank_spec"`
	SearchRankCutoff        int                  `json:"search_rank_cutoff"`
	AutoBuddyOnDownload     config.AutoBuddyMode `json:"auto_buddy_on_download" enum:"off,enqueue,complete"`
	AutoBuddyNote           string               `json:"auto_buddy_note"`
	RescanOnStartup         bool                 `json:"rescan_on_startup"`
	AutoConnect             bool                 `json:"auto_connect"`
	AutoJoinRooms           []string             `json:"auto_join_rooms"`
	UserInfoDescription     string               `json:"user_info_description"`
	UserInfoPicture         string               `json:"user_info_picture"`
	ShareFilters            []string             `json:"share_filters"`
	Shares                  []config.ShareDir    `json:"shares"`
}

// ConfigUpdateRequest updates daemon configuration fields.
type ConfigUpdateRequest struct {
	ServerAddr              string               `json:"server_addr"`
	Username                string               `json:"username"`
	Password                string               `json:"password,omitempty"`
	ClearPassword           bool                 `json:"clear_password,omitempty"`
	ListenPort              uint16               `json:"listen_port"`
	HTTPListenAddr          string               `json:"http_listen_addr"`
	HTTPAuthToken           string               `json:"http_auth_token"`
	AllowedOrigins          []string             `json:"allowed_origins"`
	DataDir                 string               `json:"data_dir"`
	DownloadDir             string               `json:"download_dir"`
	IncompleteDir           string               `json:"incomplete_dir"`
	MaxSearchResults        int                  `json:"max_search_results"`
	MinSearchChars          int                  `json:"min_search_chars"`
	SearchEnabled           bool                 `json:"search_enabled"`
	RevealBuddyShares       bool                 `json:"reveal_buddy_shares"`
	UploadSlots             int                  `json:"upload_slots"`
	MaxDownloadSpeedKBps    int                  `json:"max_download_speed_kbps"`
	MaxUploadSpeedKBps      int                  `json:"max_upload_speed_kbps"`
	MaxQueueSize            int                  `json:"max_queue_size"`
	MaxUserQueueFiles       int                  `json:"max_user_queue_files"`
	MaxPeers                int                  `json:"max_peers"`
	MaxBrowseFrameMB        int                  `json:"max_browse_frame_mb"`
	MaxBrowseDecompressedMB int                  `json:"max_browse_decompressed_mb"`
	TransferIdleTimeoutSec  int                  `json:"transfer_idle_timeout_sec"`
	PreferBuddies           bool                 `json:"prefer_buddies"`
	BuddiesNoLimits         bool                 `json:"buddies_no_limits"`
	DownloadPathTemplate    string               `json:"download_path_template,omitempty"`
	SearchRankSpec          string               `json:"search_rank_spec,omitempty"`
	SearchRankCutoff        int                  `json:"search_rank_cutoff,omitempty"`
	AutoBuddyOnDownload     config.AutoBuddyMode `json:"auto_buddy_on_download,omitempty" enum:"off,enqueue,complete"`
	AutoBuddyNote           string               `json:"auto_buddy_note"`
	RescanOnStartup         bool                 `json:"rescan_on_startup"`
	AutoConnect             bool                 `json:"auto_connect"`
	AutoJoinRooms           []string             `json:"auto_join_rooms"`
	UserInfoDescription     string               `json:"user_info_description"`
	UserInfoPicture         string               `json:"user_info_picture"`
	ShareFilters            []string             `json:"share_filters"`
	Shares                  []config.ShareDir    `json:"shares"`
}

// ToConfig converts a ConfigUpdateRequest into a config.Config value.
func (r ConfigUpdateRequest) ToConfig() config.Config {
	return config.Config{
		ServerAddr:              r.ServerAddr,
		Username:                r.Username,
		Password:                r.Password,
		ListenPort:              r.ListenPort,
		HTTPListenAddr:          r.HTTPListenAddr,
		HTTPAuthToken:           r.HTTPAuthToken,
		AllowedOrigins:          r.AllowedOrigins,
		DataDir:                 r.DataDir,
		DownloadDir:             r.DownloadDir,
		IncompleteDir:           r.IncompleteDir,
		MaxSearchResults:        r.MaxSearchResults,
		MinSearchChars:          r.MinSearchChars,
		SearchEnabled:           r.SearchEnabled,
		RevealBuddyShares:       r.RevealBuddyShares,
		UploadSlots:             r.UploadSlots,
		MaxDownloadSpeedKBps:    r.MaxDownloadSpeedKBps,
		MaxUploadSpeedKBps:      r.MaxUploadSpeedKBps,
		MaxQueueSize:            r.MaxQueueSize,
		MaxUserQueueFiles:       r.MaxUserQueueFiles,
		MaxPeers:                r.MaxPeers,
		MaxBrowseFrameMB:        r.MaxBrowseFrameMB,
		MaxBrowseDecompressedMB: r.MaxBrowseDecompressedMB,
		TransferIdleTimeoutSec:  r.TransferIdleTimeoutSec,
		PreferBuddies:           r.PreferBuddies,
		BuddiesNoLimits:         r.BuddiesNoLimits,
		DownloadPathTemplate:    r.DownloadPathTemplate,
		SearchRankSpec:          r.SearchRankSpec,
		SearchRankCutoff:        r.SearchRankCutoff,
		AutoBuddyOnDownload:     r.AutoBuddyOnDownload,
		AutoBuddyNote:           r.AutoBuddyNote,
		RescanOnStartup:         r.RescanOnStartup,
		AutoConnect:             r.AutoConnect,
		AutoJoinRooms:           r.AutoJoinRooms,
		UserInfoDescription:     r.UserInfoDescription,
		UserInfoPicture:         r.UserInfoPicture,
		ShareFilters:            r.ShareFilters,
		Shares:                  r.Shares,
	}
}

// ConfigPatchRequest partially updates daemon configuration fields (nil fields are preserved).
type ConfigPatchRequest struct {
	ServerAddr              *string               `json:"server_addr,omitempty"`
	Username                *string               `json:"username,omitempty"`
	Password                *string               `json:"password,omitempty"`
	ClearPassword           bool                  `json:"clear_password,omitempty"`
	ListenPort              *uint16               `json:"listen_port,omitempty"`
	HTTPListenAddr          *string               `json:"http_listen_addr,omitempty"`
	HTTPAuthToken           *string               `json:"http_auth_token,omitempty"`
	AllowedOrigins          *[]string             `json:"allowed_origins,omitempty"`
	DataDir                 *string               `json:"data_dir,omitempty"`
	DownloadDir             *string               `json:"download_dir,omitempty"`
	IncompleteDir           *string               `json:"incomplete_dir,omitempty"`
	MaxSearchResults        *int                  `json:"max_search_results,omitempty"`
	MinSearchChars          *int                  `json:"min_search_chars,omitempty"`
	SearchEnabled           *bool                 `json:"search_enabled,omitempty"`
	RevealBuddyShares       *bool                 `json:"reveal_buddy_shares,omitempty"`
	UploadSlots             *int                  `json:"upload_slots,omitempty"`
	MaxDownloadSpeedKBps    *int                  `json:"max_download_speed_kbps,omitempty"`
	MaxUploadSpeedKBps      *int                  `json:"max_upload_speed_kbps,omitempty"`
	MaxQueueSize            *int                  `json:"max_queue_size,omitempty"`
	MaxUserQueueFiles       *int                  `json:"max_user_queue_files,omitempty"`
	MaxPeers                *int                  `json:"max_peers,omitempty"`
	MaxBrowseFrameMB        *int                  `json:"max_browse_frame_mb,omitempty"`
	MaxBrowseDecompressedMB *int                  `json:"max_browse_decompressed_mb,omitempty"`
	TransferIdleTimeoutSec  *int                  `json:"transfer_idle_timeout_sec,omitempty"`
	PreferBuddies           *bool                 `json:"prefer_buddies,omitempty"`
	BuddiesNoLimits         *bool                 `json:"buddies_no_limits,omitempty"`
	DownloadPathTemplate    *string               `json:"download_path_template,omitempty"`
	SearchRankSpec          *string               `json:"search_rank_spec,omitempty"`
	SearchRankCutoff        *int                  `json:"search_rank_cutoff,omitempty"`
	AutoBuddyOnDownload     *config.AutoBuddyMode `json:"auto_buddy_on_download,omitempty" enum:",off,enqueue,complete"`
	AutoBuddyNote           *string               `json:"auto_buddy_note,omitempty"`
	RescanOnStartup         *bool                 `json:"rescan_on_startup,omitempty"`
	AutoConnect             *bool                 `json:"auto_connect,omitempty"`
	AutoJoinRooms           *[]string             `json:"auto_join_rooms,omitempty"`
	UserInfoDescription     *string               `json:"user_info_description,omitempty"`
	UserInfoPicture         *string               `json:"user_info_picture,omitempty"`
	ShareFilters            *[]string             `json:"share_filters,omitempty"`
	Shares                  *[]config.ShareDir    `json:"shares,omitempty"`
}

// ApplyTo merges non-nil fields from p onto a copy of cfg.
func (p ConfigPatchRequest) ApplyTo(cfg config.Config) config.Config {
	next := cfg.Clone()
	if p.ServerAddr != nil {
		next.ServerAddr = *p.ServerAddr
	}
	if p.Username != nil {
		next.Username = *p.Username
	}
	if p.ClearPassword {
		next.Password = ""
	} else if p.Password != nil && *p.Password != "" {
		next.Password = *p.Password
	}
	if p.ListenPort != nil {
		next.ListenPort = *p.ListenPort
	}
	if p.HTTPListenAddr != nil {
		next.HTTPListenAddr = *p.HTTPListenAddr
	}
	if p.HTTPAuthToken != nil {
		next.HTTPAuthToken = *p.HTTPAuthToken
	}
	if p.AllowedOrigins != nil {
		next.AllowedOrigins = *p.AllowedOrigins
	}
	if p.DataDir != nil {
		next.DataDir = *p.DataDir
	}
	if p.DownloadDir != nil {
		next.DownloadDir = *p.DownloadDir
	}
	if p.IncompleteDir != nil {
		next.IncompleteDir = *p.IncompleteDir
	}
	if p.MaxSearchResults != nil {
		next.MaxSearchResults = *p.MaxSearchResults
	}
	if p.MinSearchChars != nil {
		next.MinSearchChars = *p.MinSearchChars
	}
	if p.SearchEnabled != nil {
		next.SearchEnabled = *p.SearchEnabled
	}
	if p.RevealBuddyShares != nil {
		next.RevealBuddyShares = *p.RevealBuddyShares
	}
	if p.UploadSlots != nil {
		next.UploadSlots = *p.UploadSlots
	}
	if p.MaxDownloadSpeedKBps != nil {
		next.MaxDownloadSpeedKBps = *p.MaxDownloadSpeedKBps
	}
	if p.MaxUploadSpeedKBps != nil {
		next.MaxUploadSpeedKBps = *p.MaxUploadSpeedKBps
	}
	if p.MaxQueueSize != nil {
		next.MaxQueueSize = *p.MaxQueueSize
	}
	if p.MaxUserQueueFiles != nil {
		next.MaxUserQueueFiles = *p.MaxUserQueueFiles
	}
	if p.MaxPeers != nil {
		next.MaxPeers = *p.MaxPeers
	}
	if p.MaxBrowseFrameMB != nil {
		next.MaxBrowseFrameMB = *p.MaxBrowseFrameMB
	}
	if p.MaxBrowseDecompressedMB != nil {
		next.MaxBrowseDecompressedMB = *p.MaxBrowseDecompressedMB
	}
	if p.TransferIdleTimeoutSec != nil {
		next.TransferIdleTimeoutSec = *p.TransferIdleTimeoutSec
	}
	if p.PreferBuddies != nil {
		next.PreferBuddies = *p.PreferBuddies
	}
	if p.BuddiesNoLimits != nil {
		next.BuddiesNoLimits = *p.BuddiesNoLimits
	}
	if p.DownloadPathTemplate != nil {
		next.DownloadPathTemplate = *p.DownloadPathTemplate
	}
	if p.SearchRankSpec != nil {
		next.SearchRankSpec = *p.SearchRankSpec
	}
	if p.SearchRankCutoff != nil {
		next.SearchRankCutoff = *p.SearchRankCutoff
	}
	if p.AutoBuddyOnDownload != nil {
		next.AutoBuddyOnDownload = *p.AutoBuddyOnDownload
	}
	if p.AutoBuddyNote != nil {
		next.AutoBuddyNote = *p.AutoBuddyNote
	}
	if p.RescanOnStartup != nil {
		next.RescanOnStartup = *p.RescanOnStartup
	}
	if p.AutoConnect != nil {
		next.AutoConnect = *p.AutoConnect
	}
	if p.AutoJoinRooms != nil {
		next.AutoJoinRooms = *p.AutoJoinRooms
	}
	if p.UserInfoDescription != nil {
		next.UserInfoDescription = *p.UserInfoDescription
	}
	if p.UserInfoPicture != nil {
		next.UserInfoPicture = *p.UserInfoPicture
	}
	if p.ShareFilters != nil {
		next.ShareFilters = *p.ShareFilters
	}
	if p.Shares != nil {
		next.Shares = *p.Shares
	}
	return next.Clone()
}

// SharesSummary summarizes the local share catalog.
type SharesSummary struct {
	Roots              []config.ShareDir `json:"roots"`
	FileCount          int               `json:"file_count"`
	TotalSize          uint64            `json:"total_size"`
	Scanning           bool              `json:"scanning"`
	LastScanAt         time.Time         `json:"last_scan_at,omitzero"`
	LastScanDurationMs int64             `json:"last_scan_duration_ms,omitempty"`
	Error              string            `json:"error,omitempty"`
}

// RuntimeDiagnosticsDTO exposes daemon network, search, cache, and Go runtime metrics.
type RuntimeDiagnosticsDTO struct {
	State               events.ConnState `json:"state" enum:"disconnected,connecting,handshaking,online,reconnecting,auth_failed,shutting_down,unknown"`
	ListenPort          uint16           `json:"listen_port"`
	ActivePeers         int              `json:"active_peers"`
	HasDistribParent    bool             `json:"has_distrib_parent"`
	IsServerParent      bool             `json:"is_server_parent"`
	DistribBranchLevel  int32            `json:"distrib_branch_level"`
	DistribBranchRoot   string           `json:"distrib_branch_root,omitempty"`
	DistribChildren     int              `json:"distrib_children"`
	InboundQueriesPerS  float64          `json:"inbound_queries_per_sec"`
	InboundQueriesTotal uint64           `json:"inbound_queries_total"`
	InboundRepliesTotal uint64           `json:"inbound_replies_total"`
	InboundDroppedTotal uint64           `json:"inbound_dropped_total"`
	InboundSkippedTotal uint64           `json:"inbound_skipped_total"`
	EventsDroppedTotal  uint64           `json:"events_dropped_total"`
	SearchEvalQueue     int              `json:"search_eval_queue"`
	SearchSendQueue     int              `json:"search_send_queue"`
	SearchSessions      int              `json:"search_sessions"`
	BrowseCacheUsers    int              `json:"browse_cache_users"`
	BrowseCacheBytes    int64            `json:"browse_cache_bytes"`
	WishlistIntervalSec int              `json:"wishlist_interval_sec"`
	NextWishlistAt      time.Time        `json:"next_wishlist_at,omitzero"`
	LastScanDurationMs  int64            `json:"last_scan_duration_ms,omitempty"`
	Goroutines          int              `json:"goroutines"`
	HeapAllocBytes      uint64           `json:"heap_alloc_bytes"`
}

// SearchSessionDTO describes an outbound search session.
type SearchSessionDTO struct {
	ID               string            `json:"id"`
	Token            uint32            `json:"token"`
	Query            string            `json:"query"`
	Mode             events.SearchMode `json:"mode" enum:"global,room,buddy,user,wishlist"`
	Room             string            `json:"room,omitempty"`
	Username         string            `json:"username,omitempty"`
	WishlistID       string            `json:"wishlist_id,omitempty"`
	Idle             bool              `json:"idle" doc:"True once 15s have elapsed since the last hit (or search creation if no hits). Soulseek has no explicit end-of-search packet."`
	Revision         uint64            `json:"revision"`
	HitCount         int               `json:"hit_count"`
	PeerCount        int               `json:"peer_count"`
	PreferredMatches int               `json:"preferred_matches"`
	CreatedAt        time.Time         `json:"created_at"`
	LastHitAt        time.Time         `json:"last_hit_at,omitzero"`
}

// StartSearchRequest starts a new outbound search.
type StartSearchRequest struct {
	Query    string            `json:"query" minLength:"1"`
	Mode     events.SearchMode `json:"mode,omitempty" enum:"global,room,buddy,user" doc:"Defaults to global. buddy sends a global FileSearch and keeps only responses from peers marked as buddies."`
	Room     string            `json:"room,omitempty" doc:"Target chatroom name when mode is room."`
	Username string            `json:"username,omitempty" doc:"Target peer username when mode is user."`
}

// SearchResultsQuery specifies pagination, sorting, and filtering for search results.
type SearchResultsQuery struct {
	Offset        int
	Limit         int
	Sort          string
	Dir           string
	Ext           string
	RequireExt    string
	Rank          string
	RankCutoff    int
	Query         string
	MinBitrate    uint32
	MinSize       uint64
	MaxSize       uint64
	SlotAvailable *bool
	PublicOnly    *bool
}

// SearchHitDTO represents one search result hit joined with its peer info.
type SearchHitDTO struct {
	Username      string `json:"username"`
	Country       string `json:"country,omitempty"`
	UploadSpeed   uint32 `json:"upload_speed"`
	QueueLen      uint32 `json:"queue_len"`
	SlotAvailable bool   `json:"slot_available"`
	IsBuddy       bool   `json:"is_buddy"`
	VirtPath      string `json:"virt_path"`
	Dir           string `json:"dir"`
	Filename      string `json:"filename"`
	Ext           string `json:"ext"`
	Size          uint64 `json:"size"`
	Duration      uint32 `json:"duration,omitempty"`
	Bitrate       uint32 `json:"bitrate,omitempty"`
	SampleRate    uint32 `json:"sample_rate,omitempty"`
	BitDepth      uint8  `json:"bit_depth,omitempty"`
	IsVBR         bool   `json:"is_vbr"`
	IsPrivate     bool   `json:"is_private"`
	IsPreferred   bool   `json:"is_preferred"`
}

// SearchResultsPage contains paginated outbound search results.
type SearchResultsPage struct {
	SearchID string         `json:"search_id"`
	Revision uint64         `json:"revision"`
	Total    int            `json:"total"`
	Offset   int            `json:"offset"`
	Limit    int            `json:"limit"`
	Items    []SearchHitDTO `json:"items"`
}

// SearchFolderGroupDTO represents one directory from a peer in grouped search results.
// SearchFolderFileDTO holds per-file metadata inside a SearchFolderGroupDTO
// without repeating peer/folder fields already present on the parent objects.
type SearchFolderFileDTO struct {
	VirtPath    string `json:"virt_path"`
	Filename    string `json:"filename"`
	Ext         string `json:"ext"`
	Size        uint64 `json:"size"`
	Duration    uint32 `json:"duration,omitempty"`
	Bitrate     uint32 `json:"bitrate,omitempty"`
	SampleRate  uint32 `json:"sample_rate,omitempty"`
	BitDepth    uint8  `json:"bit_depth,omitempty"`
	IsVBR       bool   `json:"is_vbr"`
	IsPrivate   bool   `json:"is_private"`
	IsPreferred bool   `json:"is_preferred"`
}

// SearchFolderGroupDTO aggregates matching files in one peer directory.
type SearchFolderGroupDTO struct {
	Dir             string                `json:"dir"`
	FileCount       int                   `json:"file_count"`
	TotalSize       uint64                `json:"total_size"`
	Ext             string                `json:"ext"`
	Bitrate         uint32                `json:"bitrate,omitempty"`
	SampleRate      uint32                `json:"sample_rate,omitempty"`
	BitDepth        uint8                 `json:"bit_depth,omitempty"`
	IsVBR           bool                  `json:"is_vbr"`
	IsPrivate       bool                  `json:"is_private"`
	HasLog          bool                  `json:"has_log"`
	HasMixedFormats bool                  `json:"has_mixed_formats"`
	IsPreferred     bool                  `json:"is_preferred"`
	Files           []SearchFolderFileDTO `json:"files"`
}

// SearchUserGroupDTO aggregates all matching folders and files for a responding peer.
type SearchUserGroupDTO struct {
	Username      string                 `json:"username"`
	Country       string                 `json:"country,omitempty"`
	UploadSpeed   uint32                 `json:"upload_speed"`
	QueueLen      uint32                 `json:"queue_len"`
	SlotAvailable bool                   `json:"slot_available"`
	IsBuddy       bool                   `json:"is_buddy"`
	FolderCount   int                    `json:"folder_count"`
	FileCount     int                    `json:"file_count"`
	TotalSize     uint64                 `json:"total_size"`
	Ext           string                 `json:"ext"`
	Bitrate       uint32                 `json:"bitrate,omitempty"`
	SampleRate    uint32                 `json:"sample_rate,omitempty"`
	BitDepth      uint8                  `json:"bit_depth,omitempty"`
	IsVBR         bool                   `json:"is_vbr"`
	IsPreferred   bool                   `json:"is_preferred"`
	Folders       []SearchFolderGroupDTO `json:"folders"`
}

// SearchGroupedResultsPage contains search hits grouped by user and folder.
type SearchGroupedResultsPage struct {
	SearchID     string               `json:"search_id"`
	Revision     uint64               `json:"revision"`
	TotalHits    int                  `json:"total_hits"`
	TotalUsers   int                  `json:"total_users"`
	TotalFolders int                  `json:"total_folders"`
	Offset       int                  `json:"offset"`
	Limit        int                  `json:"limit"`
	Items        []SearchUserGroupDTO `json:"items"`
}

// WishlistDTO represents a saved wishlist query.
type WishlistDTO struct {
	ID               string    `json:"id"`
	Query            string    `json:"query"`
	AutoSearch       bool      `json:"auto_search"`
	CreatedAt        time.Time `json:"created_at"`
	SessionID        string    `json:"session_id,omitempty"`
	HitCount         int       `json:"hit_count"`
	PeerCount        int       `json:"peer_count"`
	PreferredMatches int       `json:"preferred_matches"`
	Revision         uint64    `json:"revision"`
	LastHitAt        time.Time `json:"last_hit_at,omitzero"`
	Deleted          bool      `json:"deleted,omitempty"`
}

// WishlistListMeta summarizes wishlist runner scheduling state.
type WishlistListMeta struct {
	Items       []WishlistDTO `json:"items"`
	IntervalSec int           `json:"interval_sec"`
	NextRunAt   time.Time     `json:"next_run_at,omitzero"`
}

// CreateWishlistRequest creates or updates a wishlist entry.
type CreateWishlistRequest struct {
	ID           string `json:"id,omitempty"`
	Query        string `json:"query" minLength:"1"`
	AutoSearch   *bool  `json:"auto_search,omitempty"`
	FromSearchID string `json:"from_search_id,omitempty" doc:"Optional active manual search ID to promote in place into this wishlist."`
}

// SearchHistoryDTO represents a past outbound search timestamp.
type SearchHistoryDTO struct {
	Query      string    `json:"query"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// RemoteFileDTO describes one file in a remote peer's browse tree.
type RemoteFileDTO struct {
	Filename   string `json:"filename"`
	Ext        string `json:"ext"`
	Size       uint64 `json:"size"`
	Duration   uint32 `json:"duration,omitempty"`
	Bitrate    uint32 `json:"bitrate,omitempty"`
	SampleRate uint32 `json:"sample_rate,omitempty"`
	BitDepth   uint8  `json:"bit_depth,omitempty"`
	IsVBR      bool   `json:"is_vbr"`
}

// BrowseFolderDTO groups remote files under a folder path.
type BrowseFolderDTO struct {
	Dir       string          `json:"dir"`
	IsPrivate bool            `json:"is_private"`
	Files     []RemoteFileDTO `json:"files"`
}

// BrowseTreeDTO represents a remote user's shared folders.
type BrowseTreeDTO struct {
	Username  string            `json:"username"`
	FetchedAt time.Time         `json:"fetched_at"`
	Folders   []BrowseFolderDTO `json:"folders"`
}

// BrowseChildrenDTO represents immediate child folders and files under a remote directory path.
type BrowseChildrenDTO struct {
	Username   string          `json:"username"`
	FetchedAt  time.Time       `json:"fetched_at"`
	Dir        string          `json:"dir"`
	Subfolders []string        `json:"subfolders"`
	Files      []RemoteFileDTO `json:"files"`
}

// BrowseUpdatedEvent is emitted over SSE when a peer's browse tree updates.
type BrowseUpdatedEvent struct {
	Username    string `json:"username"`
	FolderCount int    `json:"folder_count"`
}

// CachedBrowseDTO summarizes a remote user's cached browse tree held in memory.
type CachedBrowseDTO struct {
	Username    string    `json:"username"`
	FetchedAt   time.Time `json:"fetched_at"`
	LastUsedAt  time.Time `json:"last_used_at"`
	NumFolders  int       `json:"num_folders"`
	NumFiles    int       `json:"num_files"`
	TotalSize   uint64    `json:"total_size"`
	ApproxBytes int64     `json:"approx_bytes"`
}

// BrowseSearchHitDTO pairs a matching file with its folder path inside a cached browse tree.
type BrowseSearchHitDTO struct {
	Dir       string        `json:"dir"`
	IsPrivate bool          `json:"is_private"`
	File      RemoteFileDTO `json:"file"`
}

// BrowseSearchDTO contains search hits within a peer's cached browse tree.
type BrowseSearchDTO struct {
	Username string               `json:"username"`
	Query    string               `json:"query"`
	Items    []BrowseSearchHitDTO `json:"items"`
}

// DownloadFolderRequest requests downloading all or selected files in a remote folder.
type DownloadFolderRequest struct {
	Dir        string   `json:"dir" minLength:"1"`
	DestSubdir string   `json:"dest_subdir,omitempty" doc:"Optional relative subdirectory inside download_dir (e.g. staging/job-1); parent traversal and absolute paths are rejected."`
	Recursive  bool     `json:"recursive,omitempty" doc:"Include nested subfolders when present in the cached browse tree."`
	Exts       []string `json:"exts,omitempty" doc:"Optional extension allowlist (case-insensitive, leading dot optional), e.g. [\"flac\", \"cue\"]."`
	Files      []string `json:"files,omitempty" doc:"Optional exact filename allowlist inside the matched folder(s) for batch-downloading selected tracks."`
}

// ChatMessageDTO represents a room or private chat message.
type ChatMessageDTO struct {
	ID         int64     `json:"id"`
	Kind       ChatKind  `json:"kind" enum:"room,pm"`
	Channel    string    `json:"channel"`
	Sender     string    `json:"sender"`
	Body       string    `json:"body"`
	IsOutgoing bool      `json:"is_outgoing"`
	Timestamp  time.Time `json:"timestamp"`
}

// RoomsSnapshot lists joined and known server chatrooms plus persisted DM peers.
type RoomsSnapshot struct {
	Joined    []string   `json:"joined"`
	Available []RoomInfo `json:"available"`
	PmPeers   []string   `json:"pm_peers"`
}

// RoomInfo summarizes a Soulseek chatroom.
type RoomInfo struct {
	Name  string `json:"name"`
	Users uint32 `json:"users"`
}

// PeerDTO represents peer relationship flags, note, and optional live stats/info.
type PeerDTO struct {
	Username    string     `json:"username"`
	IsBuddy     bool       `json:"is_buddy"`
	IsBanned    bool       `json:"is_banned"`
	IsIgnored   bool       `json:"is_ignored"`
	Note        string     `json:"note"`
	Online      bool       `json:"online"`
	Status      PeerStatus `json:"status" enum:"online,away,offline,unknown"`
	UploadSpeed uint32     `json:"upload_speed"`
	FilesCount  uint32     `json:"files_count"`
	DirsCount   uint32     `json:"dirs_count"`
	Description string     `json:"description,omitempty"`
	HasPicture  bool       `json:"has_picture"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// PeerUpdateRequest updates buddy/ban/ignore/note settings for a peer.
type PeerUpdateRequest struct {
	IsBuddy   *bool   `json:"is_buddy,omitempty"`
	IsBanned  *bool   `json:"is_banned,omitempty"`
	IsIgnored *bool   `json:"is_ignored,omitempty"`
	Note      *string `json:"note,omitempty"`
}

// ConnectionService manages Soulseek server connectivity and daemon status.
type ConnectionService interface {
	Status(ctx context.Context) StatusSnapshot
	Connect(ctx context.Context) error
	Disconnect(ctx context.Context) error
}

// ConfigService reads and updates daemon configuration.
type ConfigService interface {
	Get(ctx context.Context) (config.Config, error)
	Update(ctx context.Context, req ConfigUpdateRequest) (config.Config, error)
	Patch(ctx context.Context, req ConfigPatchRequest) (config.Config, error)
}

// ProfilePictureService manages the daemon's own uploaded profile picture.
type ProfilePictureService interface {
	GetPicture(ctx context.Context) ([]byte, string, error)
	SetPicture(ctx context.Context, raw []byte) (config.Config, error)
	DeletePicture(ctx context.Context) (config.Config, error)
}

// ShareService inspects and rescans local shared folders.
type ShareService interface {
	Summary(ctx context.Context) SharesSummary
	Rescan(ctx context.Context, force bool) error
}

// SearchService manages outbound searches, wishlists, and search history.
type SearchService interface {
	ListSearches(ctx context.Context) []SearchSessionDTO
	GetSearch(ctx context.Context, id string) (SearchSessionDTO, error)
	StartSearch(ctx context.Context, req StartSearchRequest) (SearchSessionDTO, error)
	StopSearch(ctx context.Context, id string) error
	Results(ctx context.Context, id string, q SearchResultsQuery) (SearchResultsPage, error)
	GroupedResults(ctx context.Context, id string, q SearchResultsQuery) (SearchGroupedResultsPage, error)

	ListWishlists(ctx context.Context) ([]WishlistDTO, error)
	UpsertWishlist(ctx context.Context, req CreateWishlistRequest) (WishlistDTO, error)
	DeleteWishlist(ctx context.Context, id string, demoteSession bool) (*SearchSessionDTO, error)
	OpenWishlistSearch(ctx context.Context, id string) (SearchSessionDTO, error)

	ListHistory(ctx context.Context, limit int) ([]SearchHistoryDTO, error)
	DeleteHistory(ctx context.Context, query string) error
	ClearHistory(ctx context.Context) error
}

// BrowseService retrieves remote users' shared trees, single-folder listings, and folder downloads.
type BrowseService interface {
	ListCached(ctx context.Context) []CachedBrowseDTO
	CloseCached(ctx context.Context, username string) bool
	GetTree(ctx context.Context, username string, pathFilter string, refresh bool) (BrowseTreeDTO, error)
	GetChildren(ctx context.Context, username string, parentPath string, refresh bool) (BrowseChildrenDTO, error)
	GetFolder(ctx context.Context, username string, folderPath string) (BrowseFolderDTO, error)
	SearchTree(ctx context.Context, username string, query string, limit int) (BrowseSearchDTO, error)
	RefreshTree(ctx context.Context, username string) error
	DownloadFolder(ctx context.Context, username string, req DownloadFolderRequest) ([]transfers.TransferDTO, error)
}

// ChatService manages chatrooms, private messages, and FTS5 message search.
type ChatService interface {
	ListRooms(ctx context.Context) (RoomsSnapshot, error)
	JoinRoom(ctx context.Context, room string) error
	LeaveRoom(ctx context.Context, room string) error
	SayRoom(ctx context.Context, room, body string) (ChatMessageDTO, error)
	ListRoomMessages(ctx context.Context, room string, beforeID int64, limit, offset int) ([]ChatMessageDTO, error)

	SendPM(ctx context.Context, username, body string) (ChatMessageDTO, error)
	ListPMs(ctx context.Context, username string, beforeID int64, limit, offset int) ([]ChatMessageDTO, error)

	SearchMessages(ctx context.Context, query string, kind ChatKind, channel string, limit, offset int) ([]ChatMessageDTO, error)
}

// PeerService manages buddies, bans, ignores, notes, and live user info/stats.
type PeerService interface {
	ListPeers(ctx context.Context, filter PeerFilter) ([]PeerDTO, error)
	GetPeer(ctx context.Context, username string) (PeerDTO, error)
	UpdatePeer(ctx context.Context, username string, req PeerUpdateRequest) (PeerDTO, error)
	DeletePeer(ctx context.Context, username string) error
	RequestUserInfo(ctx context.Context, username string) (PeerDTO, error)
	GetPeerPicture(ctx context.Context, username string) ([]byte, string, error)
}

// DiagnosticsService provides runtime daemon metrics.
type DiagnosticsService interface {
	Runtime(ctx context.Context) RuntimeDiagnosticsDTO
}

// WishlistScheduleProvider optionally supplies wishlist auto-search cadence to list-wishlists.
type WishlistScheduleProvider interface {
	WishlistSchedule(ctx context.Context) (intervalSec int, nextRunAt time.Time)
}

// Dependencies holds the service implementations wired into the HTTP API.
type Dependencies struct {
	Broker      *events.Broker
	Transfers   *transfers.Manager
	Conn        ConnectionService
	Config      ConfigService
	Shares      ShareService
	Search      SearchService
	Browse      BrowseService
	Chat        ChatService
	Peers       PeerService
	Diagnostics DiagnosticsService
}
