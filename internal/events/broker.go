// Package events provides non-blocking event fan-out to daemon subscribers.
package events

import (
	"context"
	"sync"
	"sync/atomic"
)

// Type identifies a live daemon event emitted over SSE.
type Type string

const (
	TypeSearchUpdated   Type = "search.updated"
	TypeTransfersTick   Type = "transfers.tick"
	TypeTransferState   Type = "transfer.state"
	TypeChatMessage     Type = "chat.message"
	TypePrivateMessage  Type = "pm.message"
	TypeConnStatus      Type = "connection.status"
	TypeSharesUpdated   Type = "shares.updated"
	TypeBrowseUpdated   Type = "browse.updated"
	TypePeerUpdated     Type = "peer.updated"
	TypeWishlistUpdated Type = "wishlist.updated"
	TypeConfigUpdated   Type = "config.updated"
)

// DropPolicy controls what happens when a subscriber's buffer is full.
type DropPolicy uint8

const (
	// DropNewest drops the newly published event when the subscriber buffer is full.
	DropNewest DropPolicy = iota
	// DropOldest evicts the oldest queued event so the newest event is kept.
	DropOldest
)

// SubscribeOptions configures a subscriber channel.
type SubscribeOptions struct {
	BufSize    int
	DropPolicy DropPolicy
}

// Event carries a typed notification to UI/CLI subscribers.
type Event struct {
	ID      uint64 `json:"id"`
	Type    Type   `json:"type"`
	Payload any    `json:"payload"`
}

// ConnState identifies the Soulseek server connection state on the wire.
type ConnState string

const (
	ConnDisconnected ConnState = "disconnected"
	ConnConnecting   ConnState = "connecting"
	ConnHandshaking  ConnState = "handshaking"
	ConnOnline       ConnState = "online"
	ConnReconnecting ConnState = "reconnecting"
	ConnAuthFailed   ConnState = "auth_failed"
	ConnShuttingDown ConnState = "shutting_down"
	ConnUnknown      ConnState = "unknown"
)

// SearchMode identifies an outbound search scope on the wire.
type SearchMode string

const (
	SearchModeGlobal   SearchMode = "global"
	SearchModeRoom     SearchMode = "room"
	SearchModeBuddy    SearchMode = "buddy"
	SearchModeUser     SearchMode = "user"
	SearchModeWishlist SearchMode = "wishlist"
)

// TransferDirection identifies whether a transfer is a download or upload on the wire.
type TransferDirection string

const (
	TransferDirDownload TransferDirection = "download"
	TransferDirUpload   TransferDirection = "upload"
)

// TransferState identifies a transfer lifecycle state on the wire.
type TransferState string

const (
	TransferStateQueued       TransferState = "queued"
	TransferStateTransferring TransferState = "transferring"
	TransferStatePaused       TransferState = "paused"
	TransferStateCompleted    TransferState = "completed"
	TransferStateErrored      TransferState = "errored"
)

// SearchUpdatedPayload summarizes an outbound search update.
type SearchUpdatedPayload struct {
	SearchID         string     `json:"search_id"`
	WishlistID       string     `json:"wishlist_id,omitempty"`
	Mode             SearchMode `json:"mode" enum:"global,room,buddy,user,wishlist"`
	Token            uint32     `json:"token"`
	Query            string     `json:"query"`
	HitCount         int        `json:"hit_count"`
	PeerCount        int        `json:"peer_count"`
	PreferredMatches int        `json:"preferred_matches"`
	Revision         uint64     `json:"revision"`
	Idle             bool       `json:"idle"`
}

// TransferPayload summarizes a single transfer state or progress snapshot.
type TransferPayload struct {
	ID        string            `json:"id"`
	Direction TransferDirection `json:"direction" enum:"download,upload"`
	State     TransferState     `json:"state" enum:"queued,transferring,paused,completed,errored"`
	Username  string            `json:"username"`
	VirtPath  string            `json:"virt_path"`
	LocalPath string            `json:"local_path" doc:"Canonical absolute local destination path; updated if a filename collision adds a numeric suffix."`
	Size      uint64            `json:"size"`
	BytesDone uint64            `json:"bytes_done"`
	SpeedBps  uint64            `json:"speed_bps"`
	QueuePos  uint32            `json:"queue_pos"`
	Error     string            `json:"error,omitempty"`
	UpdatedAt int64             `json:"updated_at"`
}

// TransfersTickPayload carries the 1Hz coalesced transfer progress snapshot.
type TransfersTickPayload struct {
	Downloads        []TransferPayload `json:"downloads"`
	Uploads          []TransferPayload `json:"uploads"`
	DownloadBps      uint64            `json:"download_bps"`
	UploadBps        uint64            `json:"upload_bps"`
	ActiveDownloads  int               `json:"active_downloads"`
	ActiveUploads    int               `json:"active_uploads"`
	ErroredDownloads int               `json:"errored_downloads"`
	ErroredUploads   int               `json:"errored_uploads"`
}

// ChatMessagePayload notifies subscribers of a chatroom message.
type ChatMessagePayload struct {
	ID         int64  `json:"id"`
	Room       string `json:"room"`
	Sender     string `json:"sender"`
	Body       string `json:"body"`
	IsOutgoing bool   `json:"is_outgoing"`
	Timestamp  int64  `json:"timestamp"`
}

// PrivateMessagePayload notifies subscribers of a private message.
type PrivateMessagePayload struct {
	ID         int64  `json:"id"`
	Peer       string `json:"peer"`
	Sender     string `json:"sender"`
	Body       string `json:"body"`
	IsOutgoing bool   `json:"is_outgoing"`
	Timestamp  int64  `json:"timestamp"`
}

// ConnStatusPayload reports daemon connection state changes.
type ConnStatusPayload struct {
	State      ConnState `json:"state" enum:"disconnected,connecting,handshaking,online,reconnecting,auth_failed,shutting_down,unknown"`
	Username   string    `json:"username,omitempty"`
	ServerAddr string    `json:"server_addr,omitempty"`
	ListenPort uint16    `json:"listen_port,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// ConfigUpdatedPayload notifies subscribers when server-synced UI configuration changes.
type ConfigUpdatedPayload struct {
	SearchRankSpec   string `json:"search_rank_spec"`
	SearchRankCutoff int    `json:"search_rank_cutoff"`
}

type subscriber struct {
	mu     sync.Mutex
	ch     chan Event
	policy DropPolicy
	closed bool
}

func (s *subscriber) send(ev Event) (delivered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}

	select {
	case s.ch <- ev:
		return true
	default:
	}

	if s.policy == DropOldest {
		// Evict one stale item to make room for the newest event.
		select {
		case <-s.ch:
		default:
		}
		select {
		case s.ch <- ev:
			return true
		default:
		}
	}

	return false
}

func (s *subscriber) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

// Broker fans out events without blocking slow subscribers.
type Broker struct {
	mu        sync.RWMutex
	closed    bool
	nextID    atomic.Uint64
	subSeq    uint64
	subs      map[uint64]*subscriber
	published atomic.Uint64
	dropped   atomic.Uint64
}

// NewBroker constructs an empty event broker.
func NewBroker() *Broker {
	return &Broker{
		subs: make(map[uint64]*subscriber),
	}
}

// Subscribe registers a buffered event channel using DropNewest policy and returns an unsubscribe function.
func (b *Broker) Subscribe(bufSize int) (<-chan Event, func()) {
	return b.SubscribeWithOptions(SubscribeOptions{
		BufSize:    bufSize,
		DropPolicy: DropNewest,
	})
}

// SubscribeWithOptions registers a buffered event channel with the given options.
func (b *Broker) SubscribeWithOptions(opts SubscribeOptions) (<-chan Event, func()) {
	bufSize := opts.BufSize
	if bufSize <= 0 {
		bufSize = 64
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}

	ch := make(chan Event, bufSize)
	sub := &subscriber{
		ch:     ch,
		policy: opts.DropPolicy,
	}

	b.subSeq++
	id := b.subSeq
	b.subs[id] = sub

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			s, ok := b.subs[id]
			if ok {
				delete(b.subs, id)
			}
			b.mu.Unlock()
			if ok {
				s.close()
			}
		})
	}

	return ch, unsub
}

// SubscribeContext registers a subscriber channel that automatically unsubscribes when ctx is done.
func (b *Broker) SubscribeContext(ctx context.Context, opts SubscribeOptions) <-chan Event {
	ch, unsub := b.SubscribeWithOptions(opts)
	context.AfterFunc(ctx, unsub)
	return ch
}

// Publish emits an event to all subscribers without blocking.
func (b *Broker) Publish(typ Type, payload any) {
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return
	}
	ev := Event{
		ID:      b.nextID.Add(1),
		Type:    typ,
		Payload: payload,
	}
	b.published.Add(1)

	var dropped int64
	for _, sub := range b.subs {
		if !sub.send(ev) {
			dropped++
		}
	}
	b.mu.RUnlock()

	if dropped > 0 {
		b.dropped.Add(uint64(dropped))
	}
}

// SubscriberCount returns the number of active subscribers.
func (b *Broker) SubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// PublishedCount returns the total number of events published.
func (b *Broker) PublishedCount() uint64 {
	return b.published.Load()
}

// DroppedCount returns the total number of per-subscriber deliveries dropped due to full buffers.
func (b *Broker) DroppedCount() uint64 {
	return b.dropped.Load()
}

// Close closes all active subscriber channels and prevents further publishes.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*subscriber, 0, len(b.subs))
	for id, sub := range b.subs {
		subs = append(subs, sub)
		delete(b.subs, id)
	}
	b.mu.Unlock()

	for _, sub := range subs {
		sub.close()
	}
}
