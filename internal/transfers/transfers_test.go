package transfers

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/powerstomp/sovlseek/internal/events"
)

type sentMessage struct {
	kind     string
	username string
	virtPath string
	dir      Direction
	token    uint32
	size     uint64
	place    uint32
	allowed  bool
	reason   string
	speed    uint32
}

type fakeSender struct {
	mu     sync.Mutex
	msgs   []sentMessage
	notify chan struct{}
}

func newFakeSender() *fakeSender {
	return &fakeSender{notify: make(chan struct{}, 1)}
}

func (f *fakeSender) record(m sentMessage) {
	f.mu.Lock()
	f.msgs = append(f.msgs, m)
	f.mu.Unlock()
	if f.notify != nil {
		select {
		case f.notify <- struct{}{}:
		default:
		}
	}
}

func (f *fakeSender) all() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sentMessage, len(f.msgs))
	copy(out, f.msgs)
	return out
}

func (f *fakeSender) SendQueueUpload(_ context.Context, username, virtPath string) error {
	f.record(sentMessage{kind: "queue_upload", username: username, virtPath: virtPath})
	return nil
}

func (f *fakeSender) SendPlaceInQueueRequest(_ context.Context, username, virtPath string) error {
	f.record(sentMessage{kind: "place_req", username: username, virtPath: virtPath})
	return nil
}

func (f *fakeSender) SendPlaceInQueueResponse(_ context.Context, username, virtPath string, place uint32) error {
	f.record(sentMessage{kind: "place_resp", username: username, virtPath: virtPath, place: place})
	return nil
}

func (f *fakeSender) SendTransferRequest(_ context.Context, username string, dir Direction, token uint32, virtPath string, size uint64) error {
	f.record(sentMessage{kind: "transfer_req", username: username, dir: dir, token: token, virtPath: virtPath, size: size})
	return nil
}

func (f *fakeSender) SendTransferResponse(_ context.Context, username string, token uint32, allowed bool, reason string) error {
	f.record(sentMessage{kind: "transfer_resp", username: username, token: token, allowed: allowed, reason: reason})
	return nil
}

func (f *fakeSender) SendUploadDenied(_ context.Context, username, virtPath, reason string) error {
	f.record(sentMessage{kind: "upload_denied", username: username, virtPath: virtPath, reason: reason})
	return nil
}

func (f *fakeSender) SendUploadFailed(_ context.Context, username, virtPath string) error {
	f.record(sentMessage{kind: "upload_failed", username: username, virtPath: virtPath})
	return nil
}

func (f *fakeSender) SendUploadSpeed(_ context.Context, speedBps uint32) error {
	f.record(sentMessage{kind: "upload_speed", speed: speedBps})
	return nil
}

type fakeDialer struct {
	mu    sync.Mutex
	conns map[string]net.Conn
}

func (f *fakeDialer) DialFile(_ context.Context, username string, token uint32) (net.Conn, error) {
	f.mu.Lock()
	c, ok := f.conns[username]
	if ok {
		delete(f.conns, username)
	}
	f.mu.Unlock()
	if !ok {
		return nil, net.ErrClosed
	}
	var initBuf [4]byte
	binary.LittleEndian.PutUint32(initBuf[:], token)
	if _, err := c.Write(initBuf[:]); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

type fakeShares struct {
	files map[string]string
}

func (f *fakeShares) ResolveUpload(_ string, virtPath string, _ bool) (string, uint64, bool) {
	p, ok := f.files[virtPath]
	if !ok {
		return "", 0, false
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", 0, false
	}
	return p, uint64(info.Size()), true
}

type fakePolicy struct {
	mu      sync.RWMutex
	buddies map[string]bool
	banned  map[string]bool
	offline map[string]bool
}

func (p *fakePolicy) IsBuddy(u string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.buddies[u]
}

func (p *fakePolicy) IsBanned(u string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.banned[u]
}

func (p *fakePolicy) IsOnline(u string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return !p.offline[u]
}

type memStore struct {
	mu              sync.Mutex
	recs            map[string]PersistenceRecord
	checkpointCalls int
}

func newMemStore() *memStore {
	return &memStore{recs: make(map[string]PersistenceRecord)}
}

func (s *memStore) UpsertTransfer(_ context.Context, rec PersistenceRecord) error {
	s.mu.Lock()
	s.recs[rec.ID] = rec
	s.mu.Unlock()
	return nil
}

func (s *memStore) UpdateTransferProgress(_ context.Context, id string, state State, bytesDone uint64, errMsg string, updatedAt time.Time) error {
	s.mu.Lock()
	if rec, ok := s.recs[id]; ok {
		rec.State = state
		rec.BytesDone = bytesDone
		rec.Err = errMsg
		rec.UpdatedAt = updatedAt
		s.recs[id] = rec
	}
	s.mu.Unlock()
	return nil
}

func (s *memStore) UpdateTransferCheckpoints(_ context.Context, cps []PersistenceRecord) error {
	s.mu.Lock()
	s.checkpointCalls++
	for _, cp := range cps {
		if rec, ok := s.recs[cp.ID]; ok {
			rec.State = cp.State
			rec.BytesDone = cp.BytesDone
			rec.Err = cp.Err
			rec.UpdatedAt = cp.UpdatedAt
			s.recs[cp.ID] = rec
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *memStore) DeleteTransfer(_ context.Context, id string) error {
	s.mu.Lock()
	delete(s.recs, id)
	s.mu.Unlock()
	return nil
}

func (s *memStore) ListTransfers(_ context.Context) ([]PersistenceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PersistenceRecord, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, r)
	}
	return out, nil
}

func TestDownloadLifecycleAndResume(t *testing.T) {
	tmp := t.TempDir()
	dlDir := filepath.Join(tmp, "dl")
	incDir := filepath.Join(tmp, "inc")

	broker := events.NewBroker()
	defer broker.Close()
	sender := &fakeSender{}
	store := newMemStore()

	cfg := DefaultConfig()
	cfg.DownloadDir = dlDir
	cfg.IncompleteDir = incDir
	cfg.TickInterval = 20 * time.Millisecond

	mgr := NewManager(WithConfig(cfg), WithDependencies(Dependencies{
		Broker: broker,
		Sender: sender,
		Store:  store,
	}))
	mgr.Start(context.Background())
	defer func() { _ = mgr.Close(context.Background()) }()

	payload := bytes.Repeat([]byte("soulseek-audio-frame-"), 200)
	virtPath := `music\Artist\..\track01.flac`

	ctx := context.Background()
	snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{
		Username: "alice",
		VirtPath: virtPath,
		Size:     uint64(len(payload)),
	})
	if err != nil {
		t.Fatalf("EnqueueDownload failed: %v", err)
	}
	if snap.State != StateQueued {
		t.Fatalf("expected StateQueued, got %s", snap.StateName)
	}
	// Path traversal in virtPath must be stripped to safe basename.
	if filepath.Base(snap.LocalPath) != "track01.flac" || filepath.Dir(snap.LocalPath) != dlDir {
		t.Fatalf("unsafe LocalPath: %s", snap.LocalPath)
	}

	mgr.HandlePlaceInQueueResponse(ctx, "alice", virtPath, 4)
	got, _ := mgr.Get(snap.ID)
	if got.State != StateQueued || got.QueuePos != 4 {
		t.Fatalf("expected StateQueued pos=4, got %s pos=%d", got.StateName, got.QueuePos)
	}

	// Pre-populate incomplete file with first 512 bytes to test resume offset.
	incPath := mgr.buildIncompletePath("alice", virtPath)
	if err := os.MkdirAll(filepath.Dir(incPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(incPath, payload[:512], 0o644); err != nil {
		t.Fatal(err)
	}

	allowed, reason := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 77, virtPath, uint64(len(payload)))
	if !allowed || reason != "" {
		t.Fatalf("HandleTransferRequest denied: allowed=%v reason=%s", allowed, reason)
	}

	clientConn, serverConn := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- mgr.HandleIncomingFileConn(ctx, "alice", serverConn)
	}()

	var initBuf [4]byte
	binary.LittleEndian.PutUint32(initBuf[:], 77)
	if _, err := clientConn.Write(initBuf[:]); err != nil {
		t.Fatal(err)
	}

	var offBuf [8]byte
	if _, err := io.ReadFull(clientConn, offBuf[:]); err != nil {
		t.Fatal(err)
	}
	offset := binary.LittleEndian.Uint64(offBuf[:])
	if offset != 512 {
		t.Fatalf("expected resume offset 512, got %d", offset)
	}

	if _, err := clientConn.Write(payload[512:]); err != nil {
		t.Fatal(err)
	}
	_ = clientConn.Close()

	if err := <-errCh; err != nil {
		t.Fatalf("HandleIncomingFileConn failed: %v", err)
	}

	got, _ = mgr.Get(snap.ID)
	if got.State != StateCompleted || got.BytesDone != uint64(len(payload)) {
		t.Fatalf("expected completed %d bytes, got state=%s done=%d err=%s", len(payload), got.StateName, got.BytesDone, got.Err)
	}

	diskData, err := os.ReadFile(got.LocalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(diskData, payload) {
		t.Fatal("downloaded file content mismatch")
	}
}

func TestDownloadDeniedAndPauseResume(t *testing.T) {
	tmp := t.TempDir()
	sender := &fakeSender{}
	cfg := DefaultConfig()
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	mgr := NewManager(WithConfig(cfg), WithDependencies(Dependencies{Sender: sender}))

	ctx := context.Background()
	snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{
		Username: "bob",
		VirtPath: `music\song.mp3`,
		Size:     1000,
	})
	if err != nil {
		t.Fatal(err)
	}

	mgr.HandleUploadDenied(ctx, "bob", `music\song.mp3`, ReasonTooManyFiles)
	got, _ := mgr.Get(snap.ID)
	if got.State != StateQueued || got.Err != ReasonTooManyFiles {
		t.Fatalf("expected StateQueued with reason on Too many files, got %s (%s)", got.StateName, got.Err)
	}

	if err := mgr.PauseDownload(ctx, snap.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = mgr.Get(snap.ID)
	if got.State != StatePaused {
		t.Fatalf("expected StatePaused, got %s", got.StateName)
	}

	if err := mgr.ResumeDownload(ctx, snap.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = mgr.Get(snap.ID)
	if got.State != StateQueued {
		t.Fatalf("expected StateQueued after resume, got %s", got.StateName)
	}

	mgr.HandleUploadDenied(ctx, "bob", `music\song.mp3`, ReasonBanned)
	got, _ = mgr.Get(snap.ID)
	if got.State != StateErrored || got.Err != ReasonBanned {
		t.Fatalf("expected StateErrored Banned, got %s (%s)", got.StateName, got.Err)
	}
}

func TestUploadQueueBuddyPrioritySlotLimitsAndStreaming(t *testing.T) {
	tmp := t.TempDir()
	fileA := filepath.Join(tmp, "a.flac")
	fileB := filepath.Join(tmp, "b.flac")
	fileC := filepath.Join(tmp, "c.flac")
	contentA := bytes.Repeat([]byte("A"), 1024)
	contentB := bytes.Repeat([]byte("B"), 1024)
	contentC := bytes.Repeat([]byte("C"), 1024)
	if err := os.WriteFile(fileA, contentA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, contentB, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileC, contentC, 0o644); err != nil {
		t.Fatal(err)
	}

	broker := events.NewBroker()
	defer broker.Close()
	sender := newFakeSender()
	dialer := &fakeDialer{conns: make(map[string]net.Conn)}
	shares := &fakeShares{files: map[string]string{
		`music\a.flac`: fileA,
		`music\b.flac`: fileB,
		`music\c.flac`: fileC,
	}}
	policy := &fakePolicy{
		buddies: map[string]bool{"buddy1": true},
		banned:  map[string]bool{"baduser": true},
		offline: make(map[string]bool),
	}

	cfg := DefaultConfig()
	cfg.UploadSlots = 1
	cfg.PreferFriends = true
	cfg.TickInterval = 15 * time.Millisecond

	mgr := NewManager(WithConfig(cfg), WithDependencies(Dependencies{
		Broker: broker,
		Sender: sender,
		Dialer: dialer,
		Shares: shares,
		Policy: policy,
	}))
	mgr.Start(context.Background())
	defer func() { _ = mgr.Close(context.Background()) }()

	ctx := context.Background()

	// Banned user must be denied immediately.
	mgr.HandleQueueUpload(ctx, "baduser", "1.1.1.1", `music\a.flac`)
	msgs := sender.all()
	if len(msgs) != 1 || msgs[0].kind != "upload_denied" || msgs[0].reason != ReasonBanned {
		t.Fatalf("expected upload_denied Banned, got %+v", msgs)
	}

	// Non-buddy user1 occupies the 1 upload slot.
	mgr.HandleQueueUpload(ctx, "user1", "1.1.1.2", `music\a.flac`)
	// Normal user2 queues second, buddy1 queues third -> buddy1 must jump ahead of user2.
	mgr.HandleQueueUpload(ctx, "user2", "1.1.1.3", `music\b.flac`)
	mgr.HandleQueueUpload(ctx, "buddy1", "1.1.1.4", `music\c.flac`)

	// Check PlaceInQueueRequest positions: buddy1 = 1, user2 = 2.
	mgr.HandlePlaceInQueueRequest(ctx, "buddy1", `music\c.flac`)
	mgr.HandlePlaceInQueueRequest(ctx, "user2", `music\b.flac`)

	var buddyPos, user2Pos uint32
	for _, m := range sender.all() {
		if m.kind == "place_resp" && m.username == "buddy1" {
			buddyPos = m.place
		}
		if m.kind == "place_resp" && m.username == "user2" {
			user2Pos = m.place
		}
	}
	if buddyPos != 1 || user2Pos != 2 {
		t.Fatalf("expected buddyPos=1 user2Pos=2, got %d and %d", buddyPos, user2Pos)
	}

	// Find TransferRequest sent to user1 and stream fileA with resume offset 256.
	var token1 uint32
	for _, m := range sender.all() {
		if m.kind == "transfer_req" && m.username == "user1" {
			token1 = m.token
		}
	}
	if token1 == 0 {
		t.Fatal("expected TransferRequest sent to user1")
	}

	peerSide1, ourSide1 := net.Pipe()
	dialer.mu.Lock()
	dialer.conns["user1"] = ourSide1
	dialer.mu.Unlock()

	mgr.HandleTransferResponse(ctx, "user1", token1, true, "")

	var initBuf [4]byte
	if _, err := io.ReadFull(peerSide1, initBuf[:]); err != nil {
		t.Fatal(err)
	}
	if gotTok := binary.LittleEndian.Uint32(initBuf[:]); gotTok != token1 {
		t.Fatalf("expected FileTransferInit token %d, got %d", token1, gotTok)
	}
	var offBuf [8]byte
	binary.LittleEndian.PutUint64(offBuf[:], 256)
	if _, err := peerSide1.Write(offBuf[:]); err != nil {
		t.Fatal(err)
	}
	received, err := io.ReadAll(peerSide1)
	if err != nil {
		t.Fatal(err)
	}
	_ = peerSide1.Close()
	if !bytes.Equal(received, contentA[256:]) {
		t.Fatalf("uploaded resume bytes mismatch: got %d bytes", len(received))
	}

	// After user1 completes, slot opens and buddy1 (not user2!) must get the next TransferRequest.
	deadline := time.After(2 * time.Second)
	var buddyReq bool
	for !buddyReq {
		for _, m := range sender.all() {
			if m.kind == "transfer_req" && m.username == "buddy1" {
				buddyReq = true
				break
			}
			if m.kind == "transfer_req" && m.username == "user2" {
				t.Fatal("user2 scheduled before prioritized buddy1")
			}
		}
		if buddyReq {
			break
		}
		select {
		case <-sender.notify:
		case <-deadline:
			t.Fatal("timed out waiting for buddy1 TransferRequest after slot freed")
		}
	}
}

func TestRateLimiterAndRestore(t *testing.T) {
	rl := NewRateLimiter(64 * 1024)
	ctx := context.Background()
	n, err := rl.Wait(ctx, 16*1024)
	if err != nil || n == 0 {
		t.Fatalf("expected non-zero grant, got n=%d err=%v", n, err)
	}
	rl.SetLimit(0)
	if n, err := rl.Wait(ctx, 100000); err != nil || n != 100000 {
		t.Fatalf("unlimited Wait failed: n=%d err=%v", n, err)
	}

	store := newMemStore()
	now := time.Now()
	_ = store.UpsertTransfer(ctx, PersistenceRecord{
		ID:        "dl-1",
		Dir:       DirDownload,
		State:     StateTransferring,
		Username:  "alice",
		VirtPath:  `music\x.mp3`,
		LocalPath: "/tmp/x.mp3",
		Size:      2048,
		BytesDone: 512,
		CreatedAt: now,
		UpdatedAt: now,
	})

	mgr := NewManager(WithDependencies(Dependencies{Store: store}))
	if err := mgr.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	got, ok := mgr.Get("dl-1")
	if !ok {
		t.Fatal("expected restored transfer dl-1")
	}
	if got.State != StateQueued || got.BytesDone != 512 {
		t.Fatalf("expected StateQueued with 512 bytes, got %s (%d)", got.StateName, got.BytesDone)
	}

	slotsTotal, queuedCount, slotAvail := mgr.UploadQueueStats()
	if slotsTotal == 0 || queuedCount != 0 || !slotAvail {
		t.Fatalf("unexpected UploadQueueStats: total=%d queued=%d avail=%v", slotsTotal, queuedCount, slotAvail)
	}

	if err := mgr.Close(ctx); err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	if err := mgr.HandleFileDownloadInit(ctx, "alice", 1, c2); err == nil {
		t.Fatal("expected HandleFileDownloadInit to reject after Close")
	}
}

func TestCheckpointBatchingTickTrimAndOnDemandUploadQueuePos(t *testing.T) {
	broker := events.NewBroker()
	defer broker.Close()
	st := newMemStore()

	mgr := NewManager(WithDependencies(Dependencies{
		Broker: broker,
		Store:  st,
	}))

	ctx := context.Background()
	if _, err := mgr.EnqueueDownload(ctx, DownloadRequest{
		Username: "alice",
		VirtPath: `music\queued.flac`,
		Size:     1000,
	}); err != nil {
		t.Fatal(err)
	}

	// Queued-only transfers must not trigger checkpoint writes.
	if err := mgr.checkpointAll(ctx); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	callsAfterQueued := st.checkpointCalls
	st.mu.Unlock()
	if callsAfterQueued != 0 {
		t.Fatalf("checkpointCalls with only queued transfers = %d, want 0", callsAfterQueued)
	}

	// Add an active transferring download and verify a single batched checkpoint runs.
	trActive := &Transfer{
		ID:        "dl-active",
		Dir:       DirDownload,
		State:     StateTransferring,
		Username:  "bob",
		VirtPath:  `music\active.flac`,
		Size:      2000,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	trActive.BytesDone.Store(500)
	_ = st.UpsertTransfer(ctx, trActive.persistenceRecord())
	mgr.mu.Lock()
	mgr.byID[trActive.ID] = trActive
	mgr.byKey[Key{Dir: DirDownload, Username: "bob", VirtPath: `music\active.flac`}] = trActive
	mgr.mu.Unlock()

	if err := mgr.checkpointAll(ctx); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	callsAfterActive := st.checkpointCalls
	saved := st.recs[trActive.ID]
	st.mu.Unlock()
	if callsAfterActive != 1 {
		t.Fatalf("checkpointCalls after active transfer = %d, want 1", callsAfterActive)
	}
	if saved.BytesDone != 500 {
		t.Fatalf("checkpointed BytesDone = %d, want 500", saved.BytesDone)
	}

	// With 0 subscribers, emitTick must not publish.
	pubBefore := broker.PublishedCount()
	mgr.emitTick(time.Now())
	if broker.PublishedCount() != pubBefore {
		t.Fatalf("expected no publish with 0 subscribers")
	}

	// With a subscriber, emitTick publishes only StateTransferring (not queued).
	ch, unsub := broker.Subscribe(4)
	defer unsub()
	mgr.emitTick(time.Now())
	ev := <-ch
	if ev.Type != events.TypeTransfersTick {
		t.Fatalf("expected TypeTransfersTick, got %s", ev.Type)
	}
	tick := ev.Payload.(events.TransfersTickPayload)
	if len(tick.Downloads) != 1 || tick.Downloads[0].ID != "dl-active" {
		t.Fatalf("expected only active download in tick, got %+v", tick.Downloads)
	}

	// On-demand upload QueuePos calculation.
	u1 := &Transfer{
		ID:       "ul-1",
		Dir:      DirUpload,
		State:    StateQueued,
		Username: "carol",
		VirtPath: `music\u1.flac`,
		seq:      1,
	}
	u2 := &Transfer{
		ID:       "ul-2",
		Dir:      DirUpload,
		State:    StateQueued,
		Username: "dave",
		VirtPath: `music\u2.flac`,
		seq:      2,
	}
	mgr.mu.Lock()
	mgr.byID[u1.ID] = u1
	mgr.byID[u2.ID] = u2
	mgr.uploadQueue = []*Transfer{u1, u2}
	mgr.mu.Unlock()

	snap1, _ := mgr.Get("ul-1")
	snap2, _ := mgr.Get("ul-2")
	if snap1.QueuePos != 1 || snap2.QueuePos != 2 {
		t.Fatalf("expected upload QueuePos (1, 2), got (%d, %d)", snap1.QueuePos, snap2.QueuePos)
	}
}
