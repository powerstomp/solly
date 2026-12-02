// Package api exposes the OpenAPI HTTP control plane and SSE event stream.
package api

import (
	"context"
	"errors"
	"time"

	"github.com/powerstomp/sovlseek/internal/config"
	"github.com/powerstomp/sovlseek/internal/events"
	"github.com/powerstomp/sovlseek/internal/transfers"
)

// Common sentinel errors mapped to HTTP status codes by API handlers.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	ErrUnavailable  = errors.New("service unavailable")
	ErrConflict     = errors.New("conflict")
)

// StatusSnapshot summarizes daemon runtime and Soulseek network state.
type StatusSnapshot struct {
	State           string `json:"state"`
	Online          bool   `json:"online"`
	Username        string `json:"username,omitempty"`
	ServerAddr      string `json:"server_addr,omitempty"`
	ListenPort      uint16 `json:"listen_port,omitempty"`
	NeedSetup       bool   `json:"need_setup"`
	SharesCount     int    `json:"shares_count"`
	SharesScanning  bool   `json:"shares_scanning"`
	ActiveDownloads int    `json:"active_downloads"`
	ActiveUploads   int    `json:"active_uploads"`
	DownloadBps     uint64 `json:"download_bps"`
	UploadBps       uint64 `json:"upload_bps"`
	Error           string `json:"error,omitempty"`
}

// ConfigView exposes configuration with password redacted.
type ConfigView struct {
	ServerAddr           string            `json:"server_addr"`
	Username             string            `json:"username"`
	Password             string            `json:"password"`
	PasswordSet          bool              `json:"password_set"`
	ListenPort           uint16            `json:"listen_port"`
	HTTPListenAddr       string            `json:"http_listen_addr"`
	HTTPAuthToken        string            `json:"http_auth_token,omitempty"`
	AllowedOrigins       []string          `json:"allowed_origins,omitempty"`
	DataDir              string            `json:"data_dir"`
	DownloadDir          string            `json:"download_dir"`
	IncompleteDir        string            `json:"incomplete_dir"`
	MaxSearchResults     int               `json:"max_search_results"`
	MinSearchChars       int               `json:"min_search_chars"`
	SearchEnabled        bool              `json:"search_enabled"`
	RevealBuddyShares    bool              `json:"reveal_buddy_shares"`
	UploadSlots          int               `json:"upload_slots"`
	MaxDownloadSpeedKBps int               `json:"max_download_speed_kbps"`
	MaxUploadSpeedKBps   int               `json:"max_upload_speed_kbps"`
	MaxQueueSize         int               `json:"max_queue_size"`
	MaxUserQueueFiles    int               `json:"max_user_queue_files"`
	PreferBuddies        bool              `json:"prefer_buddies"`
	BuddiesNoLimits      bool              `json:"buddies_no_limits"`
	UsernameSubfolders   bool              `json:"username_subfolders"`
	RescanOnStartup      bool              `json:"rescan_on_startup"`
	AutoConnect          bool              `json:"auto_connect"`
	AutoJoinRooms        []string          `json:"auto_join_rooms,omitempty"`
	UserInfoDescription  string            `json:"user_info_description,omitempty"`
	UserInfoPicture      string            `json:"user_info_picture,omitempty"`
	ShareFilters         []string          `json:"share_filters"`
	Shares               []config.ShareDir `json:"shares"`
}

// ConfigUpdateRequest updates daemon configuration fields.
type ConfigUpdateRequest struct {
	ServerAddr           string            `json:"server_addr"`
	Username             string            `json:"username"`
	Password             string            `json:"password,omitempty"`
	ClearPassword        bool              `json:"clear_password,omitempty"`
	ListenPort           uint16            `json:"listen_port"`
	HTTPListenAddr       string            `json:"http_listen_addr"`
	HTTPAuthToken        string            `json:"http_auth_token,omitempty"`
	AllowedOrigins       []string          `json:"allowed_origins,omitempty"`
	DataDir              string            `json:"data_dir"`
	DownloadDir          string            `json:"download_dir"`
	IncompleteDir        string            `json:"incomplete_dir"`
	MaxSearchResults     int               `json:"max_search_results"`
	MinSearchChars       int               `json:"min_search_chars"`
	SearchEnabled        bool              `json:"search_enabled"`
	RevealBuddyShares    bool              `json:"reveal_buddy_shares"`
	UploadSlots          int               `json:"upload_slots"`
	MaxDownloadSpeedKBps int               `json:"max_download_speed_kbps"`
	MaxUploadSpeedKBps   int               `json:"max_upload_speed_kbps"`
	MaxQueueSize         int               `json:"max_queue_size"`
	MaxUserQueueFiles    int               `json:"max_user_queue_files"`
	PreferBuddies        bool              `json:"prefer_buddies"`
	BuddiesNoLimits      bool              `json:"buddies_no_limits"`
	UsernameSubfolders   bool              `json:"username_subfolders"`
	RescanOnStartup      bool              `json:"rescan_on_startup"`
	AutoConnect          bool              `json:"auto_connect"`
	AutoJoinRooms        []string          `json:"auto_join_rooms,omitempty"`
	UserInfoDescription  string            `json:"user_info_description,omitempty"`
	UserInfoPicture      string            `json:"user_info_picture,omitempty"`
	ShareFilters         []string          `json:"share_filters"`
	Shares               []config.ShareDir `json:"shares"`
}

// ToConfig converts a ConfigUpdateRequest into a config.Config value.
func (r ConfigUpdateRequest) ToConfig() config.Config {
	return config.Config{
		ServerAddr:           r.ServerAddr,
		Username:             r.Username,
		Password:             r.Password,
		ListenPort:           r.ListenPort,
		HTTPListenAddr:       r.HTTPListenAddr,
		HTTPAuthToken:        r.HTTPAuthToken,
		AllowedOrigins:       r.AllowedOrigins,
		DataDir:              r.DataDir,
		DownloadDir:          r.DownloadDir,
		IncompleteDir:        r.IncompleteDir,
		MaxSearchResults:     r.MaxSearchResults,
		MinSearchChars:       r.MinSearchChars,
		SearchEnabled:        r.SearchEnabled,
		RevealBuddyShares:    r.RevealBuddyShares,
		UploadSlots:          r.UploadSlots,
		MaxDownloadSpeedKBps: r.MaxDownloadSpeedKBps,
		MaxUploadSpeedKBps:   r.MaxUploadSpeedKBps,
		MaxQueueSize:         r.MaxQueueSize,
		MaxUserQueueFiles:    r.MaxUserQueueFiles,
		PreferBuddies:        r.PreferBuddies,
		BuddiesNoLimits:      r.BuddiesNoLimits,
		UsernameSubfolders:   r.UsernameSubfolders,
		RescanOnStartup:      r.RescanOnStartup,
		AutoConnect:          r.AutoConnect,
		AutoJoinRooms:        r.AutoJoinRooms,
		UserInfoDescription:  r.UserInfoDescription,
		UserInfoPicture:      r.UserInfoPicture,
		ShareFilters:         r.ShareFilters,
		Shares:               r.Shares,
	}
}

// SharesSummary summarizes the local share catalog.
type SharesSummary struct {
	Roots      []config.ShareDir `json:"roots"`
	FileCount  int               `json:"file_count"`
	TotalSize  uint64            `json:"total_size"`
	Scanning   bool              `json:"scanning"`
	LastScanAt *time.Time        `json:"last_scan_at,omitempty"`
}

// SearchSessionDTO describes an outbound search session.
type SearchSessionDTO struct {
	ID        string    `json:"id"`
	Token     uint32    `json:"token"`
	Query     string    `json:"query"`
	Mode      string    `json:"mode"`
	Idle      bool      `json:"idle"`
	Revision  uint64    `json:"revision"`
	HitCount  int       `json:"hit_count"`
	PeerCount int       `json:"peer_count"`
	CreatedAt time.Time `json:"created_at"`
	LastHitAt time.Time `json:"last_hit_at"`
}

// StartSearchRequest starts a new outbound search.
type StartSearchRequest struct {
	Query    string `json:"query" minLength:"1"`
	Mode     string `json:"mode,omitempty" enum:"global,room,buddy,user,wishlist"`
	Room     string `json:"room,omitempty"`
	Username string `json:"username,omitempty"`
}

// SearchResultsQuery specifies pagination, sorting, and filtering for search results.
type SearchResultsQuery struct {
	Offset        int
	Limit         int
	Sort          string
	Dir           string
	Ext           string
	Query         string
	MinBitrate    uint32
	MinSize       uint64
	MaxSize       uint64
	SlotAvailable *bool
}

// SearchHitDTO represents one search result hit joined with its peer info.
type SearchHitDTO struct {
	Username      string `json:"username"`
	Country       string `json:"country,omitempty"`
	UploadSpeed   uint32 `json:"upload_speed"`
	QueueLen      uint32 `json:"queue_len"`
	SlotAvailable bool   `json:"slot_available"`
	VirtPath      string `json:"virt_path"`
	Dir           string `json:"dir"`
	Filename      string `json:"filename"`
	Ext           string `json:"ext"`
	Size          uint64 `json:"size"`
	Duration      uint32 `json:"duration"`
	Bitrate       uint32 `json:"bitrate"`
	SampleRate    uint32 `json:"sample_rate"`
	BitDepth      uint8  `json:"bit_depth"`
	IsVBR         bool   `json:"is_vbr"`
	IsPrivate     bool   `json:"is_private"`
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

// WishlistDTO represents a saved wishlist query.
type WishlistDTO struct {
	ID         string    `json:"id"`
	Query      string    `json:"query"`
	AutoSearch bool      `json:"auto_search"`
	FilterJSON string    `json:"filter_json"`
	CreatedAt  time.Time `json:"created_at"`
}

// CreateWishlistRequest creates or updates a wishlist entry.
type CreateWishlistRequest struct {
	ID         string `json:"id,omitempty"`
	Query      string `json:"query" minLength:"1"`
	AutoSearch *bool  `json:"auto_search,omitempty"`
	FilterJSON string `json:"filter_json,omitempty"`
}

// SearchHistoryDTO represents a past outbound search timestamp.
type SearchHistoryDTO struct {
	Query      string    `json:"query"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// RemoteFileDTO describes one file in a remote peer's browse tree.
type RemoteFileDTO struct {
	Name       string `json:"name"`
	Ext        string `json:"ext"`
	Size       uint64 `json:"size"`
	Duration   uint32 `json:"duration"`
	Bitrate    uint32 `json:"bitrate"`
	SampleRate uint32 `json:"sample_rate"`
	BitDepth   uint8  `json:"bit_depth"`
	IsVBR      bool   `json:"is_vbr"`
}

// BrowseFolderDTO groups remote files under a folder path.
type BrowseFolderDTO struct {
	Path      string          `json:"path"`
	IsPrivate bool            `json:"is_private"`
	Files     []RemoteFileDTO `json:"files"`
}

// BrowseTreeDTO represents a remote user's shared folders.
type BrowseTreeDTO struct {
	Username  string            `json:"username"`
	FetchedAt time.Time         `json:"fetched_at"`
	Folders   []BrowseFolderDTO `json:"folders"`
}

// BrowseUpdatedEvent is emitted over SSE when a peer's browse tree updates.
type BrowseUpdatedEvent struct {
	Username    string `json:"username"`
	FolderCount int    `json:"folder_count"`
}

// DownloadFolderRequest requests downloading all files in a remote folder.
type DownloadFolderRequest struct {
	FolderPath string `json:"folder_path" minLength:"1"`
	DestDir    string `json:"dest_dir,omitempty"`
	Recursive  bool   `json:"recursive,omitempty"`
}

// ChatMessageDTO represents a room or private chat message.
type ChatMessageDTO struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	Channel    string    `json:"channel"`
	Sender     string    `json:"sender"`
	Body       string    `json:"body"`
	IsOutgoing bool      `json:"is_outgoing"`
	Timestamp  time.Time `json:"timestamp"`
}

// RoomsSnapshot lists joined and known server chatrooms.
type RoomsSnapshot struct {
	Joined    []string   `json:"joined"`
	Available []RoomInfo `json:"available"`
}

// RoomInfo summarizes a Soulseek chatroom.
type RoomInfo struct {
	Name  string `json:"name"`
	Users uint32 `json:"users"`
}

// PeerDTO represents peer relationship flags, note, and optional live stats/info.
type PeerDTO struct {
	Username    string    `json:"username"`
	IsBuddy     bool      `json:"is_buddy"`
	IsBanned    bool      `json:"is_banned"`
	IsIgnored   bool      `json:"is_ignored"`
	Note        string    `json:"note"`
	Online      bool      `json:"online"`
	Status      string    `json:"status,omitempty"`
	UploadSpeed uint32    `json:"upload_speed,omitempty"`
	FilesCount  uint32    `json:"files_count,omitempty"`
	DirsCount   uint32    `json:"dirs_count,omitempty"`
	Description string    `json:"description,omitempty"`
	HasPicture  bool      `json:"has_picture,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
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

	ListWishlists(ctx context.Context) ([]WishlistDTO, error)
	UpsertWishlist(ctx context.Context, req CreateWishlistRequest) (WishlistDTO, error)
	DeleteWishlist(ctx context.Context, id string) error

	ListHistory(ctx context.Context, limit int) ([]SearchHistoryDTO, error)
	DeleteHistory(ctx context.Context, query string) error
	ClearHistory(ctx context.Context) error
}

// BrowseService retrieves remote users' shared trees and triggers folder downloads.
type BrowseService interface {
	GetTree(ctx context.Context, username string, pathFilter string, refresh bool) (BrowseTreeDTO, error)
	RefreshTree(ctx context.Context, username string) error
	DownloadFolder(ctx context.Context, username string, req DownloadFolderRequest) ([]transfers.Snapshot, error)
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

	SearchMessages(ctx context.Context, query, kind, channel string, limit, offset int) ([]ChatMessageDTO, error)
}

// PeerService manages buddies, bans, ignores, notes, and live user info/stats.
type PeerService interface {
	ListPeers(ctx context.Context, filter string) ([]PeerDTO, error)
	GetPeer(ctx context.Context, username string) (PeerDTO, error)
	UpdatePeer(ctx context.Context, username string, req PeerUpdateRequest) (PeerDTO, error)
	DeletePeer(ctx context.Context, username string) error
	RequestUserInfo(ctx context.Context, username string) (PeerDTO, error)
}

// Dependencies holds the service implementations wired into the HTTP API.
type Dependencies struct {
	Broker    *events.Broker
	Transfers *transfers.Manager
	Conn      ConnectionService
	Config    ConfigService
	Shares    ShareService
	Search    SearchService
	Browse    BrowseService
	Chat      ChatService
	Peers     PeerService
}
