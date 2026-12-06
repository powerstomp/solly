package transfers

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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

func newTestManager(t *testing.T, tmp string, mutate func(*Config), deps Dependencies) *Manager {
	t.Helper()
	cfg := DefaultConfig()
	cfg.DownloadDir = filepath.Join(tmp, "dl")
	cfg.IncompleteDir = filepath.Join(tmp, "inc")
	if mutate != nil {
		mutate(&cfg)
	}
	return NewManager(WithConfig(cfg), WithDependencies(deps))
}

func findSentMessage(msgs []sentMessage, kind, username string) (sentMessage, bool) {
	for _, m := range msgs {
		if m.kind == kind && m.username == username {
			return m, true
		}
	}
	return sentMessage{}, false
}

func TestDownloadLifecycleAndResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		broker := events.NewBroker()
		defer broker.Close()
		sender := &fakeSender{}
		store := newMemStore()

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Broker: broker,
			Sender: sender,
			Store:  store,
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		payload := bytes.Repeat([]byte("soulseek-audio-frame-"), 200)
		virtPath := `music\Artist\..\track01.flac`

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
		// Path traversal in virtPath must remain strictly confined inside DownloadDir.
		wantLocal := filepath.Join(tmp, "dl", "Artist", "track01.flac")
		if snap.LocalPath != wantLocal {
			t.Fatalf("unexpected LocalPath: got %s, want %s", snap.LocalPath, wantLocal)
		}
		if _, err := mgr.EnqueueDownload(ctx, DownloadRequest{
			Username:   "alice",
			VirtPath:   `music\other.flac`,
			DestSubdir: "../outside",
		}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for escaping DestSubdir, got %v", err)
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
		if offset := binary.LittleEndian.Uint64(offBuf[:]); offset != 512 {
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
	})
}

func TestDownloadDeniedAndPauseResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		sender := &fakeSender{}
		mgr := newTestManager(t, tmp, nil, Dependencies{Sender: sender})
		ctx := context.Background()
		defer func() { _ = mgr.Close(ctx) }()

		snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{
			Username: "bob",
			VirtPath: `music\song.mp3`,
			Size:     1000,
		})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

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
		synctest.Wait()
		got, _ = mgr.Get(snap.ID)
		if got.State != StateQueued {
			t.Fatalf("expected StateQueued after resume, got %s", got.StateName)
		}

		mgr.HandleUploadDenied(ctx, "bob", `music\song.mp3`, ReasonBanned)
		got, _ = mgr.Get(snap.ID)
		if got.State != StateErrored || got.Err != ReasonBanned {
			t.Fatalf("expected StateErrored Banned, got %s (%s)", got.StateName, got.Err)
		}
	})
}

func TestUploadQueueBuddyPrioritySlotLimitsAndStreaming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		fileA := filepath.Join(tmp, "a.flac")
		fileB := filepath.Join(tmp, "b.flac")
		fileC := filepath.Join(tmp, "c.flac")
		contentA := bytes.Repeat([]byte("A"), 1024)
		contentB := bytes.Repeat([]byte("B"), 1024)
		contentC := bytes.Repeat([]byte("C"), 1024)
		for name, data := range map[string][]byte{fileA: contentA, fileB: contentB, fileC: contentC} {
			if err := os.WriteFile(name, data, 0o644); err != nil {
				t.Fatal(err)
			}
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

		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.UploadSlots = 1
			cfg.PreferFriends = true
		}, Dependencies{
			Broker: broker,
			Sender: sender,
			Dialer: dialer,
			Shares: shares,
			Policy: policy,
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		// Banned user must be denied asynchronously.
		mgr.HandleQueueUpload(ctx, "baduser", "1.1.1.1", `music\a.flac`)
		synctest.Wait()
		if m, ok := findSentMessage(sender.all(), "upload_denied", "baduser"); !ok || m.reason != ReasonBanned {
			t.Fatalf("expected upload_denied Banned, got %+v", sender.all())
		}

		// Non-buddy user1 occupies the 1 upload slot; user2 then buddy1 queue behind.
		mgr.HandleQueueUpload(ctx, "user1", "1.1.1.2", `music\a.flac`)
		mgr.HandleQueueUpload(ctx, "user2", "1.1.1.3", `music\b.flac`)
		mgr.HandleQueueUpload(ctx, "buddy1", "1.1.1.4", `music\c.flac`)
		synctest.Wait()

		// Check PlaceInQueueRequest positions: buddy1 = 1, user2 = 2.
		mgr.HandlePlaceInQueueRequest(ctx, "buddy1", `music\c.flac`)
		mgr.HandlePlaceInQueueRequest(ctx, "user2", `music\b.flac`)
		bResp, _ := findSentMessage(sender.all(), "place_resp", "buddy1")
		u2Resp, _ := findSentMessage(sender.all(), "place_resp", "user2")
		if bResp.place != 1 || u2Resp.place != 2 {
			t.Fatalf("expected buddyPos=1 user2Pos=2, got %d and %d", bResp.place, u2Resp.place)
		}

		req1, ok := findSentMessage(sender.all(), "transfer_req", "user1")
		if !ok || req1.token == 0 {
			t.Fatalf("expected TransferRequest sent to user1, got %+v", sender.all())
		}

		peerSide1, ourSide1 := net.Pipe()
		dialer.mu.Lock()
		dialer.conns["user1"] = ourSide1
		dialer.mu.Unlock()

		mgr.HandleTransferResponse(ctx, "user1", req1.token, true, "")

		var initBuf [4]byte
		if _, err := io.ReadFull(peerSide1, initBuf[:]); err != nil {
			t.Fatal(err)
		}
		if binary.LittleEndian.Uint32(initBuf[:]) != req1.token {
			t.Fatalf("unexpected FileTransferInit token %d", binary.LittleEndian.Uint32(initBuf[:]))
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

		synctest.Wait()
		if _, ok := findSentMessage(sender.all(), "transfer_req", "user2"); ok {
			t.Fatal("user2 scheduled before prioritized buddy1")
		}
		if _, ok := findSentMessage(sender.all(), "transfer_req", "buddy1"); !ok {
			t.Fatalf("expected buddy1 TransferRequest after slot freed, got %+v", sender.all())
		}
	})
}

func TestRateLimiterAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
	})
}

func TestCheckpointBatchingTickTrimAndOnDemandUploadQueuePos(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		broker := events.NewBroker()
		defer broker.Close()
		st := newMemStore()

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Broker: broker,
			Store:  st,
		})
		ctx := context.Background()
		defer func() { _ = mgr.Close(ctx) }()

		if _, err := mgr.EnqueueDownload(ctx, DownloadRequest{
			Username: "alice",
			VirtPath: `music\queued.flac`,
			Size:     1000,
		}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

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
		mgr.active[trActive.ID] = trActive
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
		u1 := &Transfer{ID: "ul-1", Dir: DirUpload, State: StateQueued, Username: "carol", VirtPath: `music\u1.flac`, seq: 1}
		u2 := &Transfer{ID: "ul-2", Dir: DirUpload, State: StateQueued, Username: "dave", VirtPath: `music\u2.flac`, seq: 2}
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
	})
}

func TestRestoredTransferCleansIncompleteOnSizeMismatchAndRemove(t *testing.T) {
	tmp := t.TempDir()
	st := newMemStore()
	ctx := context.Background()
	now := time.Now()
	_ = st.UpsertTransfer(ctx, PersistenceRecord{
		ID:        "dl-restored",
		Dir:       DirDownload,
		State:     StateQueued,
		Username:  "alice",
		VirtPath:  `music\song.flac`,
		LocalPath: filepath.Join(tmp, "dl", "song.flac"),
		Size:      1000,
		BytesDone: 100,
		CreatedAt: now,
		UpdatedAt: now,
	})

	mgr := newTestManager(t, tmp, nil, Dependencies{Store: st})
	if err := mgr.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// Restored transfer must know its incompletePath for size-mismatch wipe and RemoveDownload cleanup.
	incPath := mgr.buildIncompletePath("alice", `music\song.flac`)
	if err := os.MkdirAll(filepath.Dir(incPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(incPath, bytes.Repeat([]byte("x"), 100), 0o644); err != nil {
		t.Fatal(err)
	}
	allowed, _ := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 11, `music\song.flac`, 2000)
	if !allowed {
		t.Fatal("expected HandleTransferRequest allowed")
	}
	if _, err := os.Stat(incPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale incomplete file wiped on size mismatch after Restore, err=%v", err)
	}

	if err := os.WriteFile(incPath, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RemoveDownload(ctx, "dl-restored", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(incPath); !os.IsNotExist(err) {
		t.Fatalf("expected RemoveDownload(deleteIncomplete=true) to remove %s", incPath)
	}
}

func TestStalledDownloadTimesOutOnTransferIdleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.TransferIdleTimeout = 60 * time.Second
		}, Dependencies{})
		ctx := context.Background()
		defer func() { _ = mgr.Close(ctx) }()

		snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\stall.flac`, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 12, `music\stall.flac`, 100); !ok {
			t.Fatal("expected HandleTransferRequest allowed for stall test")
		}

		peerConn, ourConn := net.Pipe()
		defer func() { _ = peerConn.Close() }()

		errCh := make(chan error, 1)
		go func() {
			errCh <- mgr.HandleIncomingFileConn(ctx, "alice", ourConn)
		}()

		var initBuf [4]byte
		binary.LittleEndian.PutUint32(initBuf[:], 12)
		_, _ = peerConn.Write(initBuf[:])
		var offBuf [8]byte
		if _, err := io.ReadFull(peerConn, offBuf[:]); err != nil {
			t.Fatal(err)
		}

		// Peer stalls without sending payload bytes; advance fake clock past TransferIdleTimeout (60s).
		synctest.Wait()
		time.Sleep(60 * time.Second)
		synctest.Wait()

		if err := <-errCh; err == nil {
			t.Fatal("expected stalled download to fail on TransferIdleTimeout")
		}
		got, _ := mgr.Get(snap.ID)
		if got.State != StateErrored {
			t.Fatalf("expected StateErrored on stall, got %s", got.StateName)
		}
	})
}

func TestTruncatedDownloadFailsWithError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		mgr := newTestManager(t, tmp, nil, Dependencies{})
		ctx := context.Background()
		defer func() { _ = mgr.Close(ctx) }()

		snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\trunc_dl.flac`, Size: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 21, `music\trunc_dl.flac`, 1000); !ok {
			t.Fatal("expected HandleTransferRequest allowed")
		}

		peerConn, ourConn := net.Pipe()
		errCh := make(chan error, 1)
		go func() {
			errCh <- mgr.HandleIncomingFileConn(ctx, "alice", ourConn)
		}()

		var initBuf [4]byte
		binary.LittleEndian.PutUint32(initBuf[:], 21)
		_, _ = peerConn.Write(initBuf[:])
		var offBuf [8]byte
		if _, err := io.ReadFull(peerConn, offBuf[:]); err != nil {
			t.Fatal(err)
		}
		// Send only 128 of 1000 expected bytes and close.
		_, _ = peerConn.Write(make([]byte, 128))
		_ = peerConn.Close()

		if err := <-errCh; err == nil {
			t.Fatal("expected truncated download to return error")
		}
		got, _ := mgr.Get(snap.ID)
		if got.State != StateErrored {
			t.Fatalf("expected StateErrored on truncated download, got %s", got.StateName)
		}
	})
}

func TestTruncatedUploadErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		truncPath := filepath.Join(tmp, "trunc.flac")
		if err := os.WriteFile(truncPath, make([]byte, 512), 0o644); err != nil {
			t.Fatal(err)
		}
		sender := newFakeSender()
		dialer := &fakeDialer{conns: make(map[string]net.Conn)}
		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Dialer: dialer,
			Shares: &fakeShares{files: map[string]string{`music\trunc.flac`: truncPath}},
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\trunc.flac`)
		synctest.Wait()
		req, ok := findSentMessage(sender.all(), "transfer_req", "bob")
		if !ok || req.token == 0 {
			t.Fatalf("expected TransferRequest to bob, got %+v", sender.all())
		}

		// Shrink file on disk before upload streams.
		if err := os.Truncate(truncPath, 64); err != nil {
			t.Fatal(err)
		}
		cPeer, cOur := net.Pipe()
		dialer.mu.Lock()
		dialer.conns["bob"] = cOur
		dialer.mu.Unlock()
		mgr.HandleTransferResponse(ctx, "bob", req.token, true, "")

		var ib [4]byte
		if _, err := io.ReadFull(cPeer, ib[:]); err != nil {
			t.Fatal(err)
		}
		var ob [8]byte
		if _, err := cPeer.Write(ob[:]); err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(cPeer)
		_ = cPeer.Close()

		synctest.Wait()
		uls := mgr.ListUploads()
		if len(uls) != 1 || uls[0].State != StateErrored {
			t.Fatalf("expected single truncated upload in StateErrored, got %+v", uls)
		}
	})
}

func TestAwaitingTimeoutTransitionsDownloadAndUploadToErrored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "wait.flac")
		if err := os.WriteFile(fPath, make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}
		sender := newFakeSender()
		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.AwaitingTimeout = 45 * time.Second
		}, Dependencies{
			Sender: sender,
			Shares: &fakeShares{files: map[string]string{`music\wait.flac`: fPath}},
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		dlSnap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\dlwait.flac`, Size: 256})
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 33, `music\dlwait.flac`, 256); !ok {
			t.Fatal("expected HandleTransferRequest allowed")
		}
		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\wait.flac`)
		synctest.Wait()

		// Advance fake clock by full 45s AwaitingTimeout in 0ms wall time.
		time.Sleep(45 * time.Second)
		synctest.Wait()

		gotDL, _ := mgr.Get(dlSnap.ID)
		if gotDL.State != StateErrored || gotDL.Err == "" {
			t.Fatalf("expected download StateErrored after AwaitingTimeout, got %+v", gotDL)
		}
		uls := mgr.ListUploads()
		if len(uls) != 1 || uls[0].State != StateErrored || uls[0].Err == "" {
			t.Fatalf("expected upload StateErrored after AwaitingTimeout, got %+v", uls)
		}
	})
}

func TestTickLoopEmitsTicksAndPeriodicCheckpoints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		broker := events.NewBroker()
		defer broker.Close()
		ch, unsub := broker.Subscribe(8)
		defer unsub()
		st := newMemStore()

		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.TickInterval = time.Second
			cfg.CheckpointInterval = 10 * time.Second
		}, Dependencies{
			Broker: broker,
			Store:  st,
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		trActive := &Transfer{
			ID:        "dl-tick",
			Dir:       DirDownload,
			State:     StateTransferring,
			Username:  "alice",
			VirtPath:  `music\tick.flac`,
			Size:      4096,
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}
		trActive.BytesDone.Store(1024)
		_ = st.UpsertTransfer(ctx, trActive.persistenceRecord())
		mgr.mu.Lock()
		mgr.byID[trActive.ID] = trActive
		mgr.byKey[Key{Dir: DirDownload, Username: "alice", VirtPath: `music\tick.flac`}] = trActive
		mgr.active[trActive.ID] = trActive
		mgr.mu.Unlock()

		// Advance 1s to fire tickLoop emission.
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case ev := <-ch:
			if ev.Type != events.TypeTransfersTick {
				t.Fatalf("expected TypeTransfersTick, got %s", ev.Type)
			}
		default:
			t.Fatal("expected TypeTransfersTick event after 1s")
		}

		// Advance 9s more (total 10s) to fire periodic CheckpointInterval.
		time.Sleep(9 * time.Second)
		synctest.Wait()
		st.mu.Lock()
		cpCalls := st.checkpointCalls
		st.mu.Unlock()
		if cpCalls < 1 {
			t.Fatalf("expected >= 1 periodic checkpoint calls at 10s, got %d", cpCalls)
		}
	})
}

func TestSetOnlineNonBlockingAndResumesUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "u.flac")
		if err := os.WriteFile(fPath, make([]byte, 128), 0o644); err != nil {
			t.Fatal(err)
		}

		gate := make(chan struct{})
		sentCh := make(chan sentMessage, 4)
		blockSender := &blockingFakeSender{gate: gate, sentCh: sentCh}

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: blockSender,
			Shares: &fakeShares{files: map[string]string{`music\u.flac`: fPath}},
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()
		defer close(gate)

		mgr.SetOnline(ctx, false)
		if _, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\d.flac`, Size: 100}); err != nil {
			t.Fatal(err)
		}
		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\u.flac`)
		mgr.SetOnline(ctx, false) // pauses queued upload with "offline"
		synctest.Wait()

		// SetOnline(true) must return even while blockSender is parked at <-gate.
		mgr.SetOnline(ctx, true)
		synctest.Wait()

		// Release gate for alice download and bob upload dispatches.
		gate <- struct{}{}
		gate <- struct{}{}
		synctest.Wait()

		var gotDL, gotUL bool
		for len(sentCh) > 0 {
			m := <-sentCh
			if m.kind == "queue_upload" && m.username == "alice" {
				gotDL = true
			}
			if m.kind == "transfer_req" && m.username == "bob" {
				gotUL = true
			}
		}
		if !gotDL || !gotUL {
			t.Fatalf("missing resumed dispatches: dl=%v ul=%v", gotDL, gotUL)
		}
	})
}

type blockingFakeSender struct {
	fakeSender
	gate   chan struct{}
	sentCh chan sentMessage
}

func (b *blockingFakeSender) SendQueueUpload(ctx context.Context, username, virtPath string) error {
	select {
	case <-b.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	b.sentCh <- sentMessage{kind: "queue_upload", username: username, virtPath: virtPath}
	return nil
}

func (b *blockingFakeSender) SendTransferRequest(ctx context.Context, username string, dir Direction, token uint32, virtPath string, size uint64) error {
	select {
	case <-b.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	b.sentCh <- sentMessage{kind: "transfer_req", username: username, dir: dir, token: token, virtPath: virtPath, size: size}
	return nil
}

func (b *blockingFakeSender) SendUploadDenied(ctx context.Context, username, virtPath, reason string) error {
	select {
	case <-b.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	b.sentCh <- sentMessage{kind: "upload_denied", username: username, virtPath: virtPath, reason: reason}
	return nil
}

func TestEnqueueAndResumeDownloadNonBlocking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		sentCh := make(chan sentMessage, 4)
		blockSender := &blockingFakeSender{gate: gate, sentCh: sentCh}

		mgr := newTestManager(t, t.TempDir(), nil, Dependencies{Sender: blockSender})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()
		defer close(gate)

		tr, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\track.flac`, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		gate <- struct{}{}
		synctest.Wait()
		if m := <-sentCh; m.kind != "queue_upload" || m.username != "alice" {
			t.Fatalf("unexpected sent message: %+v", m)
		}

		if err := mgr.PauseDownload(ctx, tr.ID); err != nil {
			t.Fatal(err)
		}
		if err := mgr.ResumeDownload(ctx, tr.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		gate <- struct{}{}
		synctest.Wait()
		if m := <-sentCh; m.kind != "queue_upload" || m.username != "alice" {
			t.Fatalf("unexpected resumed message: %+v", m)
		}
	})
}

func TestBanUserNonBlockingAndHandleUserStatusResumesUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "track.flac")
		if err := os.WriteFile(fPath, make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}

		gate := make(chan struct{})
		sentCh := make(chan sentMessage, 4)
		blockSender := &blockingFakeSender{gate: gate, sentCh: sentCh}
		pol := &fakePolicy{offline: map[string]bool{"bob": true}}

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: blockSender,
			Shares: &fakeShares{files: map[string]string{`music\track.flac`: fPath}},
			Policy: pol,
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()
		defer close(gate)

		// Queue an upload offline so it stays queued with Token == 0, then verify BanUser is non-blocking.
		mgr.SetOnline(ctx, false)
		mgr.HandleQueueUpload(ctx, "eve", "1.2.3.4", `music\track.flac`)
		mgr.BanUser(ctx, "eve")
		synctest.Wait()

		gate <- struct{}{}
		synctest.Wait()
		if m := <-sentCh; m.kind != "upload_denied" || m.username != "eve" || m.reason != ReasonBanned {
			t.Fatalf("unexpected BanUser message: %+v", m)
		}

		// Queue upload while bob is offline, pause via HandleUserStatus(false), then resume via HandleUserStatus(true).
		mgr.SetOnline(ctx, true)
		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\track.flac`)
		mgr.HandleUserStatus(ctx, "bob", false)

		pol.mu.Lock()
		delete(pol.offline, "bob")
		pol.mu.Unlock()
		mgr.HandleUserStatus(ctx, "bob", true)
		synctest.Wait()

		gate <- struct{}{}
		synctest.Wait()
		if m := <-sentCh; m.kind != "transfer_req" || m.username != "bob" {
			t.Fatalf("unexpected HandleUserStatus upload dispatch: %+v", m)
		}
	})
}

type fakeHistoryStore struct {
	*memStore
}

func (f *fakeHistoryStore) ListActiveTransfers(ctx context.Context) ([]PersistenceRecord, error) {
	all, err := f.ListTransfers(ctx)
	if err != nil {
		return nil, err
	}
	var out []PersistenceRecord
	for _, r := range all {
		if r.State != StateCompleted {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeHistoryStore) QueryTransfersPage(_ context.Context, dir Direction, q HistoryQuery) ([]PersistenceRecord, int, int, TransferStateCounts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	needle := strings.ToLower(strings.TrimSpace(q.UserQuery))
	var counts TransferStateCounts
	var filtered []PersistenceRecord
	for _, r := range f.recs {
		if r.Dir != dir {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(r.Username), needle) {
			continue
		}
		counts.All++
		switch r.State {
		case StateQueued:
			counts.Queued++
		case StateTransferring:
			counts.Transferring++
		case StatePaused:
			counts.Paused++
		case StateCompleted:
			counts.Completed++
		case StateErrored:
			counts.Errored++
		}
		if q.State != nil && r.State != *q.State {
			continue
		}
		filtered = append(filtered, r)
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	end := min(q.Offset+q.Limit, len(filtered))
	if q.Offset >= len(filtered) {
		return nil, len(filtered), 0, counts, nil
	}
	return slices.Clone(filtered[q.Offset:end]), len(filtered), 0, counts, nil
}

func (f *fakeHistoryStore) DeleteTransferByDir(_ context.Context, dir Direction, id string) (bool, error) {
	f.mu.Lock()
	rec, ok := f.recs[id]
	if ok && rec.Dir == dir {
		delete(f.recs, id)
		f.mu.Unlock()
		return true, nil
	}
	f.mu.Unlock()
	return false, nil
}

func (f *fakeHistoryStore) DeleteTransfersFiltered(_ context.Context, dir Direction, states []State, userQuery string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	needle := strings.ToLower(strings.TrimSpace(userQuery))
	for id, r := range f.recs {
		if r.Dir != dir {
			continue
		}
		if len(states) > 0 && !slices.Contains(states, r.State) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(r.Username), needle) {
			continue
		}
		delete(f.recs, id)
	}
	return nil
}

func TestColdHistoryRestoreEvictionAndStats(t *testing.T) {
	ctx := context.Background()
	st := &fakeHistoryStore{memStore: newMemStore()}
	now := time.Now().UTC()

	_ = st.UpsertTransfer(ctx, PersistenceRecord{
		ID:        "dl-done",
		Dir:       DirDownload,
		State:     StateCompleted,
		Username:  "alice",
		VirtPath:  `music\done.flac`,
		Size:      100,
		BytesDone: 100,
		CreatedAt: now.Add(-time.Hour),
		UpdatedAt: now.Add(-time.Hour),
	})
	_ = st.UpsertTransfer(ctx, PersistenceRecord{
		ID:        "dl-live",
		Dir:       DirDownload,
		State:     StateQueued,
		Username:  "bob",
		VirtPath:  `music\live.flac`,
		Size:      200,
		CreatedAt: now,
		UpdatedAt: now,
	})

	mgr := NewManager(WithDependencies(Dependencies{Store: st}))
	if err := mgr.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	// Restore with TransferHistoryStore must keep completed row cold on disk.
	if mgr.Count() != 1 {
		t.Fatalf("Count after Restore = %d, want 1", mgr.Count())
	}
	if _, ok := mgr.Get("dl-done"); ok {
		t.Fatal("expected completed dl-done not to load into RAM")
	}

	// Stats reports live queued/transferring without listing history.
	stats := mgr.Stats()
	if stats.ActiveDownloads != 1 || stats.ActiveUploads != 0 {
		t.Fatalf("unexpected Stats: %+v", stats)
	}

	// QueryDownloads still sees both live + cold completed rows with accurate counts.
	page, err := mgr.QueryDownloads(ctx, HistoryQuery{Grouped: false, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || page.Counts.Completed != 1 || page.Counts.Queued != 1 {
		t.Fatalf("unexpected QueryDownloads page: %+v", page)
	}

	// RemoveDownload removes cold completed row straight from SQLite.
	if err := mgr.RemoveDownload(ctx, "dl-done", false); err != nil {
		t.Fatalf("RemoveDownload cold failed: %v", err)
	}
	if err := mgr.RemoveDownload(ctx, "dl-missing", false); !errors.Is(err, ErrTransferNotFound) {
		t.Fatalf("expected ErrTransferNotFound for missing id, got %v", err)
	}
}

func TestEmitTickPublishesTrailingZeroOnIdle(t *testing.T) {
	tmp := t.TempDir()
	broker := events.NewBroker()
	defer broker.Close()
	ch, unsub := broker.Subscribe(8)
	defer unsub()

	mgr := newTestManager(t, tmp, nil, Dependencies{Broker: broker})
	t0 := time.Now()
	tr := &Transfer{
		ID:            "dl-finish",
		Dir:           DirDownload,
		State:         StateTransferring,
		Username:      "alice",
		VirtPath:      `music\track.flac`,
		Size:          4096,
		lastTickAt:    t0,
		lastTickBytes: 0,
		CreatedAt:     t0,
		UpdatedAt:     t0,
	}
	tr.BytesDone.Store(2048)

	mgr.mu.Lock()
	mgr.byID[tr.ID] = tr
	mgr.active[tr.ID] = tr
	mgr.mu.Unlock()

	mgr.emitTick(t0.Add(time.Second))
	ev := <-ch
	tick1 := ev.Payload.(events.TransfersTickPayload)
	if tick1.DownloadBps == 0 || tick1.ActiveDownloads != 1 {
		t.Fatalf("expected non-zero active tick, got %+v", tick1)
	}

	// Simulate transfer completing before next tick.
	mgr.mu.Lock()
	tr.State = StateCompleted
	tr.SpeedBps.Store(0)
	delete(mgr.active, tr.ID)
	mgr.mu.Unlock()

	mgr.emitTick(t0.Add(2 * time.Second))
	select {
	case ev2 := <-ch:
		tick2 := ev2.Payload.(events.TransfersTickPayload)
		if tick2.DownloadBps != 0 || tick2.UploadBps != 0 || tick2.ActiveDownloads != 0 || tick2.ActiveUploads != 0 {
			t.Fatalf("expected zeroed trailing tick, got %+v", tick2)
		}
	default:
		t.Fatal("expected trailing zero transfers.tick when transfer finishes")
	}

	// Subsequent idle tick must not spam duplicate zero ticks.
	mgr.emitTick(t0.Add(3 * time.Second))
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra idle tick: %+v", extra)
	default:
	}
}

type hookMemStore struct {
	*memStore
	onProgress func(id string, state State)
}

func (s *hookMemStore) UpdateTransferProgress(ctx context.Context, id string, state State, bytesDone uint64, errMsg string, updatedAt time.Time) error {
	err := s.memStore.UpdateTransferProgress(ctx, id, state, bytesDone, errMsg, updatedAt)
	if s.onProgress != nil {
		s.onProgress(id, state)
	}
	return err
}

func TestHandleTransferResponseConcurrentRetryAndCloseRaceFree(t *testing.T) {
	ctx := context.Background()

	// Case 1: HandleTransferResponse(allowed=false) vs concurrent RetryUpload while unlocked.
	{
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "track.flac")
		if err := os.WriteFile(fPath, make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}
		sender := newFakeSender()
		var mgr *Manager
		var once sync.Once
		var retryWG sync.WaitGroup
		st := &hookMemStore{
			memStore: newMemStore(),
			onProgress: func(id string, state State) {
				if state != StateErrored {
					return
				}
				once.Do(func() {
					retryWG.Go(func() {
						_ = mgr.RetryUpload(ctx, id)
					})
					time.Sleep(5 * time.Millisecond)
				})
			},
		}
		mgr = newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Store:  st,
			Shares: &fakeShares{files: map[string]string{`music\track.flac`: fPath}},
		})
		mgr.Start(ctx)
		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\track.flac`)
		mgr.mu.Lock()
		tok := mgr.byKey[Key{Dir: DirUpload, Username: "bob", VirtPath: `music\track.flac`}].Token
		mgr.mu.Unlock()
		mgr.HandleTransferResponse(ctx, "bob", tok, false, "denied")
		retryWG.Wait()
		_ = mgr.Close(ctx)
	}

	// Case 2: HandleTransferResponse(allowed=true) vs concurrent Close while runWG.Wait is in progress.
	{
		tmp := t.TempDir()
		fPath := filepath.Join(tmp, "track2.flac")
		if err := os.WriteFile(fPath, make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}
		dialer := &fakeDialer{conns: make(map[string]net.Conn)}
		sender := newFakeSender()
		var mgr *Manager
		var once sync.Once
		var closeWG sync.WaitGroup
		holdReady := make(chan struct{})
		releaseHold := make(chan struct{})
		st := &hookMemStore{
			memStore: newMemStore(),
			onProgress: func(_ string, state State) {
				if state != StateTransferring {
					return
				}
				once.Do(func() {
					closeWG.Go(func() {
						_ = mgr.Close(ctx)
					})
					time.Sleep(5 * time.Millisecond)
				})
			},
		}
		mgr = newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Dialer: dialer,
			Store:  st,
			Shares: &fakeShares{files: map[string]string{`music\track2.flac`: fPath}},
		})
		mgr.Start(ctx)
		// Keep a task in runWG briefly so Close stays inside runWG.Wait() while HandleTransferResponse returns.
		mgr.spawnAsync(func(_ context.Context) {
			close(holdReady)
			<-releaseHold
		})
		<-holdReady
		go func() {
			time.Sleep(15 * time.Millisecond)
			close(releaseHold)
		}()

		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\track2.flac`)
		mgr.mu.Lock()
		tok := mgr.byKey[Key{Dir: DirUpload, Username: "bob", VirtPath: `music\track2.flac`}].Token
		mgr.mu.Unlock()

		cPeer, cOur := net.Pipe()
		dialer.mu.Lock()
		dialer.conns["bob"] = cOur
		dialer.mu.Unlock()
		_ = cPeer.Close()

		mgr.HandleTransferResponse(ctx, "bob", tok, true, "")
		closeWG.Wait()
	}
}

type countingDeadlineConn struct {
	net.Conn
	mu          sync.Mutex
	readCalls   int
	writeCalls  int
	lastReadDL  time.Time
	lastWriteDL time.Time
}

func (c *countingDeadlineConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readCalls++
	c.lastReadDL = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *countingDeadlineConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeCalls++
	c.lastWriteDL = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

type netConnWrapper struct {
	net.Conn
}

func (w *netConnWrapper) NetConn() net.Conn {
	return w.Conn
}

func TestRateLimiterReturnAndUnlimitedFastPath(t *testing.T) {
	ctx := context.Background()
	rl := NewRateLimiter(64 * 1024)
	if rl.Limit() != 64*1024 {
		t.Fatalf("unexpected limit: %d", rl.Limit())
	}

	// Drain initial burst cleanly and verify Return refunds unused bytes capped at maxBurst.
	n, err := rl.Wait(ctx, 32*1024)
	if err != nil || n != 32*1024 {
		t.Fatalf("unexpected Wait grant: n=%d err=%v", n, err)
	}
	rl.Return(16 * 1024)
	n, err = rl.Wait(ctx, 16*1024)
	if err != nil || n != 16*1024 {
		t.Fatalf("expected immediate grant after Return: n=%d err=%v", n, err)
	}

	// Returning more than maxBurst must clamp burst credit to maxBurst (available Wait grant).
	rl.Return(10 * 1024 * 1024)
	n, err = rl.Wait(ctx, 64*1024)
	if err != nil || n != 32*1024 {
		t.Fatalf("expected burst grant clamped to maxBurst (32 KiB), got n=%d err=%v", n, err)
	}

	// Unlimited fast-path.
	rl.SetLimit(0)
	if rl.Limit() != 0 {
		t.Fatalf("expected Limit()==0, got %d", rl.Limit())
	}
	n, err = rl.Wait(ctx, 256*1024)
	if err != nil || n != 256*1024 {
		t.Fatalf("unlimited Wait failed: n=%d err=%v", n, err)
	}
	rl.Return(1024)
}

func TestStreamIdleConnCoarseDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer func() {
			_ = c1.Close()
			_ = c2.Close()
		}()

		cc := &countingDeadlineConn{Conn: c1}
		sc := newStreamIdleConn(cc, 60*time.Second)

		go func() {
			var b [1]byte
			for range 12 {
				_, _ = c2.Write(b[:])
				_, _ = c2.Read(b[:])
			}
		}()

		var buf [1]byte
		// Rapid reads/writes within 1s refresh window should set deadlines only once per direction.
		for range 10 {
			if _, err := sc.Read(buf[:]); err != nil {
				t.Fatal(err)
			}
			if _, err := sc.Write(buf[:]); err != nil {
				t.Fatal(err)
			}
		}
		if cc.readCalls != 1 || cc.writeCalls != 1 {
			t.Fatalf("expected 1 read & 1 write deadline update within refresh window, got read=%d write=%d", cc.readCalls, cc.writeCalls)
		}

		// After advancing past refreshEvery (1s), next Read/Write refreshes deadlines once more.
		time.Sleep(1100 * time.Millisecond)
		for range 2 {
			if _, err := sc.Read(buf[:]); err != nil {
				t.Fatal(err)
			}
			if _, err := sc.Write(buf[:]); err != nil {
				t.Fatal(err)
			}
		}
		if cc.readCalls != 2 || cc.writeCalls != 2 {
			t.Fatalf("expected 2 read & 2 write deadline updates after interval, got read=%d write=%d", cc.readCalls, cc.writeCalls)
		}
	})
}

func TestUploadTCPBufferedConnSendfileAndDownloadFlushResume(t *testing.T) {
	tmp := t.TempDir()
	payload := bytes.Repeat([]byte("sovlseek-transfer-chunk-0123456789abcdef"), 16*1024) // ~640 KiB
	srcPath := filepath.Join(tmp, "large.flac")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	acceptCh := make(chan net.Conn, 1)
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr == nil {
			acceptCh <- c
		}
	}()

	clientConn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clientConn.Close() }()
	serverConn := <-acceptCh
	defer func() { _ = serverConn.Close() }()

	if _, ok := unwrapNetConn(&netConnWrapper{Conn: serverConn}).(*net.TCPConn); !ok {
		t.Fatal("expected unwrapNetConn to expose underlying *net.TCPConn")
	}

	dialer := &fakeDialer{conns: map[string]net.Conn{
		"bob": &netConnWrapper{Conn: serverConn},
	}}
	mgr := newTestManager(t, tmp, nil, Dependencies{
		Sender: newFakeSender(),
		Dialer: dialer,
		Shares: &fakeShares{files: map[string]string{`music\large.flac`: srcPath}},
	})
	ctx := context.Background()
	mgr.Start(ctx)
	defer func() { _ = mgr.Close(ctx) }()

	mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\large.flac`)
	mgr.mu.Lock()
	tok := mgr.byKey[Key{Dir: DirUpload, Username: "bob", VirtPath: `music\large.flac`}].Token
	mgr.mu.Unlock()

	mgr.HandleTransferResponse(ctx, "bob", tok, true, "")

	var gotTokBuf [4]byte
	if _, err := io.ReadFull(clientConn, gotTokBuf[:]); err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(gotTokBuf[:]) != tok {
		t.Fatalf("unexpected token: got %d want %d", binary.LittleEndian.Uint32(gotTokBuf[:]), tok)
	}
	var offBuf [8]byte
	if _, err := clientConn.Write(offBuf[:]); err != nil {
		t.Fatal(err)
	}
	received := make([]byte, len(payload))
	if _, err := io.ReadFull(clientConn, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, payload) {
		t.Fatal("TCP sendfile upload payload mismatch")
	}

	// Verify download bufio.Writer flushes buffered <128 KiB tail on mid-transfer pause so resume offset on disk matches.
	dlSnap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "alice", VirtPath: `music\partial.flac`, Size: 100000})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := mgr.HandleTransferRequest(ctx, "alice", "1.2.3.4", DirUpload, 77, `music\partial.flac`, 100000); !ok {
		t.Fatal("expected HandleTransferRequest allowed")
	}
	pPeer, pOur := net.Pipe()
	defer func() { _ = pPeer.Close() }()
	dlDone := make(chan error, 1)
	go func() {
		dlDone <- mgr.HandleFileDownloadInit(ctx, "alice", 77, pOur)
	}()
	var dlOff [8]byte
	if _, err := io.ReadFull(pPeer, dlOff[:]); err != nil {
		t.Fatal(err)
	}
	part := bytes.Repeat([]byte("z"), 4096)
	if _, err := pPeer.Write(part); err != nil {
		t.Fatal(err)
	}
	// Wait briefly for streamDownload to buffer and count the 4096 bytes before pausing.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap, ok := mgr.Get(dlSnap.ID); ok && snap.BytesDone == uint64(len(part)) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := mgr.PauseDownload(ctx, dlSnap.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-dlDone; err == nil {
		t.Fatal("expected paused download stream to return error")
	}

	mgr.mu.Lock()
	incPath := mgr.byID[dlSnap.ID].incompletePath
	mgr.mu.Unlock()
	info, err := os.Stat(incPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(part)) {
		t.Fatalf("expected flushed incomplete file size %d after pause, got %d", len(part), info.Size())
	}
}

func TestRateLimiterFIFOFairnessPacingCancelAndZeroAlloc(t *testing.T) {
	// 1. Zero allocations on unlimited fast-path.
	unlimited := NewRateLimiter(0)
	bg := context.Background()
	if allocs := testing.AllocsPerRun(100, func() {
		n, err := unlimited.Wait(bg, 128*1024)
		if err != nil || n != 128*1024 {
			t.Fatalf("unlimited Wait failed: n=%d err=%v", n, err)
		}
		unlimited.Return(1024)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs on unlimited Wait/Return, got %v", allocs)
	}

	// 2. Sustained pacing accuracy + FIFO fairness across 4 concurrent consumers under synctest.
	synctest.Test(t, func(t *testing.T) {
		const bps = 100 * 1024 // 100 KiB/s
		rl := NewRateLimiter(bps)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		const workers = 4
		var totals [workers]int
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				for range 8 {
					n, err := rl.Wait(ctx, 16*1024)
					if err != nil {
						return
					}
					totals[idx] += n
				}
			}(w)
		}
		wg.Wait()

		sum := 0
		minTot, maxTot := totals[0], totals[0]
		for _, tot := range totals {
			sum += tot
			minTot = min(minTot, tot)
			maxTot = max(maxTot, tot)
		}
		if maxTot-minTot > 32*1024 {
			t.Fatalf("unfair FIFO distribution across workers: %v", totals)
		}
		if sum == 0 {
			t.Fatal("expected non-zero total bytes granted")
		}
	})

	// 3. Canceled waiter rolls back its future reservation so the next waiter isn't delayed.
	synctest.Test(t, func(t *testing.T) {
		rl := NewRateLimiter(64 * 1024)
		// Drain initial 32 KiB burst cleanly.
		n, err := rl.Wait(context.Background(), 32*1024)
		if err != nil || n != 32*1024 {
			t.Fatalf("burst drain failed: n=%d err=%v", n, err)
		}
		// Advance past one 100ms slice so the next reservation schedules in the future, then cancel it.
		_, _ = rl.Wait(context.Background(), 6553)
		cctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, waitErr := rl.Wait(cctx, 6553)
			errCh <- waitErr
		}()
		synctest.Wait()
		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		// Subsequent waiter should take the freed slot promptly rather than waiting for both slices.
		start := time.Now()
		if _, err := rl.Wait(context.Background(), 6553); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed > 120*time.Millisecond {
			t.Fatalf("canceled reservation was not rolled back cleanly, elapsed=%v", elapsed)
		}
	})
}

func TestThrottledTCPUploadUsesSendfilePath(t *testing.T) {
	tmp := t.TempDir()
	payload := bytes.Repeat([]byte("throttled-sendfile-check-0123456"), 4*1024) // 128 KiB
	srcPath := filepath.Join(tmp, "throttled.flac")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	acceptCh := make(chan net.Conn, 1)
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr == nil {
			acceptCh <- c
		}
	}()

	clientConn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clientConn.Close() }()
	serverConn := <-acceptCh
	defer func() { _ = serverConn.Close() }()

	mgr := newTestManager(t, tmp, func(cfg *Config) {
		cfg.UploadLimitKBps = 2048 // 2 MiB/s throttled sendfile path
	}, Dependencies{
		Sender: newFakeSender(),
		Dialer: &fakeDialer{conns: map[string]net.Conn{"bob": &netConnWrapper{Conn: serverConn}}},
		Shares: &fakeShares{files: map[string]string{`music\throttled.flac`: srcPath}},
	})
	ctx := context.Background()
	mgr.Start(ctx)
	defer func() { _ = mgr.Close(ctx) }()

	mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\throttled.flac`)
	mgr.mu.Lock()
	tok := mgr.byKey[Key{Dir: DirUpload, Username: "bob", VirtPath: `music\throttled.flac`}].Token
	mgr.mu.Unlock()
	mgr.HandleTransferResponse(ctx, "bob", tok, true, "")

	var gotTok [4]byte
	if _, err := io.ReadFull(clientConn, gotTok[:]); err != nil {
		t.Fatal(err)
	}
	var offBuf [8]byte
	if _, err := clientConn.Write(offBuf[:]); err != nil {
		t.Fatal(err)
	}
	received := make([]byte, len(payload))
	if _, err := io.ReadFull(clientConn, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, payload) {
		t.Fatal("throttled TCP sendfile upload payload mismatch")
	}
}
