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
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/powerstomp/solly/internal/events"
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

// fakeShares implements rooted ShareOpener using os.OpenRoot / os.OpenInRoot.
type fakeShares struct {
	rootDir string
	files   map[string]string // virtPath -> relative path under rootDir
}

func (f *fakeShares) StatUpload(_ string, virtPath string, _ bool) (uint64, error) {
	rel, ok := f.files[virtPath]
	if !ok {
		return 0, ErrFileNotShared
	}
	root, err := os.OpenRoot(f.rootDir)
	if err != nil {
		return 0, ErrFileReadError
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(rel)
	if err != nil || info.IsDir() {
		return 0, ErrFileReadError
	}
	return uint64(info.Size()), nil
}

func (f *fakeShares) OpenUpload(_ string, virtPath string, _ bool) (*os.File, uint64, error) {
	rel, ok := f.files[virtPath]
	if !ok {
		return nil, 0, ErrFileNotShared
	}
	file, err := os.OpenInRoot(f.rootDir, rel)
	if err != nil {
		return nil, 0, ErrFileReadError
	}
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		_ = file.Close()
		return nil, 0, ErrFileReadError
	}
	return file, uint64(info.Size()), nil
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

type memStore = MemoryStore

func newMemStore() *MemoryStore {
	return NewMemoryStore()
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

func startPipeDownload(t *testing.T, ctx context.Context, mgr *Manager, username, virtPath string, token uint32, size uint64) (TransferDTO, net.Conn, chan error) {
	t.Helper()
	snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: username, VirtPath: virtPath, Size: size})
	if err != nil {
		t.Fatalf("EnqueueDownload: %v", err)
	}
	if ok, reason := mgr.HandleTransferRequest(ctx, username, "1.2.3.4", DirUpload, token, virtPath, size); !ok {
		t.Fatalf("HandleTransferRequest denied: %s", reason)
	}
	peerConn, ourConn := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- mgr.HandleIncomingFileConn(ctx, username, ourConn)
	}()

	var initBuf [4]byte
	binary.LittleEndian.PutUint32(initBuf[:], token)
	if _, err := peerConn.Write(initBuf[:]); err != nil {
		t.Fatal(err)
	}
	var offBuf [8]byte
	if _, err := io.ReadFull(peerConn, offBuf[:]); err != nil {
		t.Fatal(err)
	}
	return snap, peerConn, errCh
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
		incPath := filepath.Join(tmp, "inc", incompleteRelName(snap.ID))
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
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		contentA := bytes.Repeat([]byte("A"), 1024)
		contentB := bytes.Repeat([]byte("B"), 1024)
		contentC := bytes.Repeat([]byte("C"), 1024)
		for name, data := range map[string][]byte{"a.flac": contentA, "b.flac": contentB, "c.flac": contentC} {
			if err := os.WriteFile(filepath.Join(shareDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		broker := events.NewBroker()
		defer broker.Close()
		sender := newFakeSender()
		dialer := &fakeDialer{conns: make(map[string]net.Conn)}
		shares := &fakeShares{
			rootDir: shareDir,
			files: map[string]string{
				`music\a.flac`: "a.flac",
				`music\b.flac`: "b.flac",
				`music\c.flac`: "c.flac",
			},
		}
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

func TestRestoreAndCloseRejectsIncomingConn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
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

func TestCheckpointBatchingTickTrimAndLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		broker := events.NewBroker()
		defer broker.Close()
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

		// Queued-only transfers must not trigger checkpoint writes or ticks.
		if _, err := mgr.EnqueueDownload(ctx, DownloadRequest{
			Username: "alice",
			VirtPath: `music\queued.flac`,
			Size:     1000,
		}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if err := mgr.checkpointAll(ctx); err != nil {
			t.Fatal(err)
		}
		st.mu.Lock()
		callsAfterQueued := st.checkpointCalls
		st.mu.Unlock()
		if callsAfterQueued != 0 {
			t.Fatalf("checkpointCalls with only queued transfers = %d, want 0", callsAfterQueued)
		}

		// Start a real active transferring download over net.Pipe.
		snap, peerConn, errCh := startPipeDownload(t, ctx, mgr, "bob", `music\active.flac`, 51, 2000)
		if _, err := peerConn.Write(make([]byte, 500)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// With 0 subscribers, advancing 1s must not publish tick events.
		pubBefore := broker.PublishedCount()
		time.Sleep(time.Second)
		synctest.Wait()
		if broker.PublishedCount() != pubBefore {
			t.Fatal("expected no tick publish with 0 subscribers")
		}

		// With a subscriber, tickLoop publishes only the active transfer and checkpoints at 10s.
		ch, unsub := broker.Subscribe(8)
		defer unsub()
		time.Sleep(time.Second)
		synctest.Wait()
		ev := <-ch
		if ev.Type != events.TypeTransfersTick {
			t.Fatalf("expected TypeTransfersTick, got %s", ev.Type)
		}
		tick := ev.Payload.(events.TransfersTickPayload)
		if len(tick.Downloads) != 1 || tick.Downloads[0].ID != snap.ID {
			t.Fatalf("expected only active download %s in tick, got %+v", snap.ID, tick.Downloads)
		}

		time.Sleep(9 * time.Second)
		synctest.Wait()
		st.mu.Lock()
		cpCalls := st.checkpointCalls
		saved := st.recs[snap.ID]
		st.mu.Unlock()
		if cpCalls < 1 {
			t.Fatalf("expected >= 1 periodic checkpoint calls, got %d", cpCalls)
		}
		if saved.BytesDone != 500 {
			t.Fatalf("checkpointed BytesDone = %d, want 500", saved.BytesDone)
		}

		if _, err := peerConn.Write(make([]byte, 1500)); err != nil {
			t.Fatal(err)
		}
		_ = peerConn.Close()
		if err := <-errCh; err != nil {
			t.Fatalf("download finish failed: %v", err)
		}
	})
}

func TestEmitTickPublishesTrailingZeroOnIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		broker := events.NewBroker()
		defer broker.Close()
		ch, unsub := broker.Subscribe(8)
		defer unsub()

		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.TickInterval = time.Second
		}, Dependencies{Broker: broker})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		_, peerConn, errCh := startPipeDownload(t, ctx, mgr, "alice", `music\track.flac`, 71, 4096)
		if _, err := peerConn.Write(make([]byte, 2048)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Drain initial queued/transferring state events before the 1s tick fires.
		drainStateEvents := func() {
			for {
				select {
				case ev := <-ch:
					if ev.Type == events.TypeTransfersTick {
						t.Fatalf("unexpected early tick: %+v", ev)
					}
				default:
					return
				}
			}
		}
		drainStateEvents()

		time.Sleep(time.Second)
		synctest.Wait()
		ev1 := <-ch
		if ev1.Type != events.TypeTransfersTick {
			t.Fatalf("expected TypeTransfersTick, got %s", ev1.Type)
		}
		tick1 := ev1.Payload.(events.TransfersTickPayload)
		if tick1.DownloadBps == 0 || tick1.ActiveDownloads != 1 {
			t.Fatalf("expected non-zero active tick, got %+v", tick1)
		}

		// Finish download and verify one trailing zero tick, then silence.
		if _, err := peerConn.Write(make([]byte, 2048)); err != nil {
			t.Fatal(err)
		}
		_ = peerConn.Close()
		if err := <-errCh; err != nil {
			t.Fatalf("download completion failed: %v", err)
		}
		synctest.Wait()
		drainStateEvents()

		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case ev2 := <-ch:
			tick2 := ev2.Payload.(events.TransfersTickPayload)
			if tick2.DownloadBps != 0 || tick2.UploadBps != 0 || tick2.ActiveDownloads != 0 || tick2.ActiveUploads != 0 {
				t.Fatalf("expected zeroed trailing tick, got %+v", tick2)
			}
		default:
			t.Fatal("expected trailing zero transfers.tick when transfer finishes")
		}

		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case extra := <-ch:
			t.Fatalf("unexpected extra idle tick: %+v", extra)
		default:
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

	// Restored transfer must derive its incomplete filename for size-mismatch wipe and RemoveDownload cleanup.
	incPath := filepath.Join(tmp, "inc", incompleteRelName("dl-restored"))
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

		snap, peerConn, errCh := startPipeDownload(t, ctx, mgr, "alice", `music\stall.flac`, 12, 100)
		defer func() { _ = peerConn.Close() }()

		// Peer stalls without sending payload bytes; advance fake clock past TransferIdleTimeout (60s).
		synctest.Wait()
		time.Sleep(60 * time.Second)
		synctest.Wait()

		if err := <-errCh; err == nil {
			t.Fatal("expected stalled download to fail on TransferIdleTimeout")
		}
		got, _ := mgr.Get(snap.ID)
		if got.State != StateQueued || got.Err == "" {
			t.Fatalf("expected stalled download queued for retry with error, got %+v", got)
		}
	})
}

func TestTruncatedDownloadFailsWithError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		mgr := newTestManager(t, tmp, nil, Dependencies{})
		ctx := context.Background()
		defer func() { _ = mgr.Close(ctx) }()

		snap, peerConn, errCh := startPipeDownload(t, ctx, mgr, "alice", `music\trunc_dl.flac`, 21, 1000)

		// Send only 128 of 1000 expected bytes and close.
		_, _ = peerConn.Write(make([]byte, 128))
		_ = peerConn.Close()

		if err := <-errCh; err == nil {
			t.Fatal("expected truncated download to return error")
		}
		got, _ := mgr.Get(snap.ID)
		if got.State != StateQueued || got.Err == "" {
			t.Fatalf("expected truncated download queued for retry with error, got %+v", got)
		}
	})
}

func TestTruncatedUploadErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		truncPath := filepath.Join(shareDir, "trunc.flac")
		if err := os.WriteFile(truncPath, make([]byte, 512), 0o644); err != nil {
			t.Fatal(err)
		}
		sender := newFakeSender()
		dialer := &fakeDialer{conns: make(map[string]net.Conn)}
		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Dialer: dialer,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\trunc.flac`: "trunc.flac"}},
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
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, "wait.flac"), make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}
		sender := newFakeSender()
		mgr := newTestManager(t, tmp, func(cfg *Config) {
			cfg.AwaitingTimeout = 45 * time.Second
		}, Dependencies{
			Sender: sender,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\wait.flac`: "wait.flac"}},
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
		if gotDL.State != StateQueued || gotDL.Err != "connection timeout" {
			t.Fatalf("expected download queued for retry after AwaitingTimeout, got %+v", gotDL)
		}
		uls := mgr.ListUploads()
		if len(uls) != 1 || uls[0].State != StateErrored || uls[0].Err == "" {
			t.Fatalf("expected upload StateErrored after AwaitingTimeout, got %+v", uls)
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

func TestSetOnlineNonBlockingAndResumesUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, "u.flac"), make([]byte, 128), 0o644); err != nil {
			t.Fatal(err)
		}

		gate := make(chan struct{})
		sentCh := make(chan sentMessage, 4)
		blockSender := &blockingFakeSender{gate: gate, sentCh: sentCh}

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: blockSender,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\u.flac`: "u.flac"}},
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
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, "track.flac"), make([]byte, 256), 0o644); err != nil {
			t.Fatal(err)
		}

		gate := make(chan struct{})
		sentCh := make(chan sentMessage, 4)
		blockSender := &blockingFakeSender{gate: gate, sentCh: sentCh}
		pol := &fakePolicy{offline: map[string]bool{"bob": true}}

		mgr := newTestManager(t, tmp, nil, Dependencies{
			Sender: blockSender,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\track.flac`: "track.flac"}},
			Policy: pol,
		})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()
		defer close(gate)

		// Queue an upload offline so it stays queued without a session, then verify BanUser is non-blocking.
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

func TestColdHistoryRestoreEvictionAndStats(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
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

type hookMemStore struct {
	*memStore
	onProgress func(id string, state State)
}

func (s *hookMemStore) UpdateTransferProgress(ctx context.Context, id string, state State, bytesDone uint64, localPath, errMsg string, updatedAt time.Time) error {
	err := s.memStore.UpdateTransferProgress(ctx, id, state, bytesDone, localPath, errMsg, updatedAt)
	if s.onProgress != nil {
		s.onProgress(id, state)
	}
	return err
}

func TestHandleTransferResponseConcurrentRetryAndCloseRaceFree(t *testing.T) {
	ctx := context.Background()

	// Case 1: HandleTransferResponse(allowed=false) vs concurrent RetryUpload using deterministic synctest barriers.
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, "track.flac"), make([]byte, 256), 0o644); err != nil {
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
				})
			},
		}
		mgr = newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Store:  st,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\track.flac`: "track.flac"}},
		})
		mgr.Start(ctx)
		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\track.flac`)
		synctest.Wait()

		req, ok := findSentMessage(sender.all(), "transfer_req", "bob")
		if !ok || req.token == 0 {
			t.Fatalf("expected TransferRequest, got %+v", sender.all())
		}
		mgr.HandleTransferResponse(ctx, "bob", req.token, false, "denied")
		retryWG.Wait()
		synctest.Wait()

		// DB state must reflect the final StateQueued from RetryUpload, not stale StateErrored.
		uls := mgr.ListUploads()
		if len(uls) != 1 || uls[0].State != StateQueued {
			t.Fatalf("expected StateQueued after RetryUpload, got %+v", uls)
		}
		st.mu.Lock()
		saved := st.recs[uls[0].ID]
		st.mu.Unlock()
		if saved.State != StateQueued {
			t.Fatalf("expected persisted StateQueued, got %s", saved.State.String())
		}
		_ = mgr.Close(ctx)
	})

	// Case 2: HandleTransferResponse(allowed=true) vs concurrent Close while runWG.Wait is active.
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		shareDir := filepath.Join(tmp, "shares")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shareDir, "track2.flac"), make([]byte, 256), 0o644); err != nil {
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
				})
			},
		}
		mgr = newTestManager(t, tmp, nil, Dependencies{
			Sender: sender,
			Dialer: dialer,
			Store:  st,
			Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\track2.flac`: "track2.flac"}},
		})
		mgr.Start(ctx)
		mgr.spawnAsync(func(_ context.Context) {
			close(holdReady)
			<-releaseHold
		})
		<-holdReady

		mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\track2.flac`)
		synctest.Wait()
		req, ok := findSentMessage(sender.all(), "transfer_req", "bob")
		if !ok || req.token == 0 {
			t.Fatalf("expected TransferRequest, got %+v", sender.all())
		}

		cPeer, cOur := net.Pipe()
		dialer.mu.Lock()
		dialer.conns["bob"] = cOur
		dialer.mu.Unlock()
		_ = cPeer.Close()

		mgr.HandleTransferResponse(ctx, "bob", req.token, true, "")
		synctest.Wait()
		close(releaseHold)
		closeWG.Wait()
	})
}

type countingDeadlineConn struct {
	net.Conn
	mu         sync.Mutex
	readCalls  int
	writeCalls int
}

func (c *countingDeadlineConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readCalls++
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *countingDeadlineConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeCalls++
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

type netConnWrapper struct {
	net.Conn
}

func (w *netConnWrapper) NetConn() net.Conn {
	return w.Conn
}

type countingReaderFromConn struct {
	net.Conn
	readFromCalls atomic.Int64
}

func (c *countingReaderFromConn) ReadFrom(r io.Reader) (int64, error) {
	c.readFromCalls.Add(1)
	return io.Copy(c.Conn, r)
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

func TestUploadSendfilePathUnthrottledAndThrottled(t *testing.T) {
	cases := []struct {
		name      string
		limitKBps uint64
		size      int
	}{
		{name: "unthrottled", limitKBps: 0, size: 640 * 1024},
		{name: "throttled", limitKBps: 2048, size: 128 * 1024},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			shareDir := filepath.Join(tmp, "shares")
			if err := os.MkdirAll(shareDir, 0o755); err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte("solly-sendfile-chunk-0123456789!"), tc.size/32)
			if err := os.WriteFile(filepath.Join(shareDir, "file.flac"), payload, 0o644); err != nil {
				t.Fatal(err)
			}

			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()

			acceptCh := make(chan net.Conn, 1)
			go func() {
				if c, err := ln.Accept(); err == nil {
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

			rfConn := &countingReaderFromConn{Conn: serverConn}
			sender := newFakeSender()
			dialer := &fakeDialer{conns: map[string]net.Conn{"bob": rfConn}}
			mgr := newTestManager(t, tmp, func(cfg *Config) {
				cfg.UploadLimitKBps = tc.limitKBps
			}, Dependencies{
				Sender: sender,
				Dialer: dialer,
				Shares: &fakeShares{rootDir: shareDir, files: map[string]string{`music\file.flac`: "file.flac"}},
			})
			ctx := context.Background()
			mgr.Start(ctx)
			defer func() { _ = mgr.Close(ctx) }()

			mgr.HandleQueueUpload(ctx, "bob", "1.2.3.4", `music\file.flac`)
			<-sender.notify
			req, ok := findSentMessage(sender.all(), "transfer_req", "bob")
			if !ok || req.token == 0 {
				t.Fatalf("expected TransferRequest to bob, got %+v", sender.all())
			}
			mgr.HandleTransferResponse(ctx, "bob", req.token, true, "")

			var gotTok [4]byte
			if _, err := io.ReadFull(clientConn, gotTok[:]); err != nil {
				t.Fatal(err)
			}
			if binary.LittleEndian.Uint32(gotTok[:]) != req.token {
				t.Fatalf("unexpected token: got %d want %d", binary.LittleEndian.Uint32(gotTok[:]), req.token)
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
			if rfConn.readFromCalls.Load() == 0 {
				t.Fatal("expected upload to use io.ReaderFrom sendfile path")
			}
		})
	}
}

func TestDownloadFlushOnPausePreservesResumeOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tmp := t.TempDir()
		mgr := newTestManager(t, tmp, nil, Dependencies{})
		ctx := context.Background()
		mgr.Start(ctx)
		defer func() { _ = mgr.Close(ctx) }()

		dlSnap, pPeer, dlDone := startPipeDownload(t, ctx, mgr, "alice", `music\partial.flac`, 77, 100000)
		defer func() { _ = pPeer.Close() }()

		part := bytes.Repeat([]byte("z"), 4096)
		if _, err := pPeer.Write(part); err != nil {
			t.Fatal(err)
		}
		// Wait until streamDownload buffers the 4096 bytes and blocks on the next Read.
		synctest.Wait()

		if err := mgr.PauseDownload(ctx, dlSnap.ID); err != nil {
			t.Fatal(err)
		}
		if err := <-dlDone; err == nil {
			t.Fatal("expected paused download stream to return error")
		}

		incPath := filepath.Join(tmp, "inc", incompleteRelName(dlSnap.ID))
		info, err := os.Stat(incPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != int64(len(part)) {
			t.Fatalf("expected flushed incomplete file size %d after pause, got %d", len(part), info.Size())
		}
	})
}

func TestDownloadStorageRootOpsAndCopyFallback(t *testing.T) {
	tmp := t.TempDir()
	st := newDownloadStorage(filepath.Join(tmp, "dl"), filepath.Join(tmp, "inc"))

	incRoot, err := openOrCreateRoot(st.incDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = incRoot.Close() }()

	dlRoot, err := openOrCreateRoot(st.dlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dlRoot.Close() }()

	if err := incRoot.WriteFile("part1.dat", []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstRel := filepath.Join("Album", "track.flac")
	if _, err := st.commit("part1.dat", dstRel, 5); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if ok, err := st.existsWithSize(dstRel, 5); err != nil || !ok {
		t.Fatalf("existsWithSize = (%v, %v), want (true, nil)", ok, err)
	}

	// Different size on same destination resolves conflict to "track (1).flac" via copyToRoot.
	if err := incRoot.WriteFile("part2.dat", []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyToRoot(incRoot, "part2.dat", dlRoot, resolveConflictInRoot(dlRoot, dstRel, 11)); err != nil {
		t.Fatalf("copyToRoot: %v", err)
	}
	wantAlt := filepath.Join("Album", "track (1).flac")
	if ok, err := st.existsWithSize(wantAlt, 11); err != nil || !ok {
		t.Fatalf("conflict file existsWithSize(%q) = (%v, %v), want (true, nil)", wantAlt, ok, err)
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

func TestMemoryStoreQueryTransfersPageSorting(t *testing.T) {
	st := NewMemoryStore()
	ctx := context.Background()
	recs := []PersistenceRecord{
		{ID: "dl-a", Dir: DirDownload, State: StateCompleted, Username: "carol", VirtPath: `x\1.flac`, CreatedAt: time.UnixMilli(1000), UpdatedAt: time.UnixMilli(4000)},
		{ID: "dl-b", Dir: DirDownload, State: StateTransferring, Username: "alice", VirtPath: `x\2.flac`, CreatedAt: time.UnixMilli(2000), UpdatedAt: time.UnixMilli(2000)},
		{ID: "dl-c", Dir: DirDownload, State: StateQueued, Username: "bob", VirtPath: `x\3.flac`, CreatedAt: time.UnixMilli(3000), UpdatedAt: time.UnixMilli(3000)},
	}
	for _, r := range recs {
		if err := st.UpsertTransfer(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	createdAsc, _, _, _, err := st.QueryTransfersPage(ctx, DirDownload, HistoryQuery{Sort: "created", Dir: "asc", Limit: 10})
	if err != nil || len(createdAsc) != 3 || createdAsc[0].ID != "dl-a" || createdAsc[2].ID != "dl-c" {
		t.Fatalf("unexpected created asc: %+v err=%v", createdAsc, err)
	}
	recentDesc, _, _, _, err := st.QueryTransfersPage(ctx, DirDownload, HistoryQuery{Sort: "recent", Dir: "desc", Limit: 10})
	if err != nil || len(recentDesc) != 3 || recentDesc[0].ID != "dl-a" || recentDesc[2].ID != "dl-b" {
		t.Fatalf("unexpected recent desc: %+v err=%v", recentDesc, err)
	}
	groupedUserDesc, _, _, _, err := st.QueryTransfersPage(ctx, DirDownload, HistoryQuery{Grouped: true, Sort: "user", Dir: "desc", Limit: 10})
	if err != nil || len(groupedUserDesc) != 3 || groupedUserDesc[0].Username != "carol" || groupedUserDesc[2].Username != "alice" {
		t.Fatalf("unexpected grouped user desc: %+v err=%v", groupedUserDesc, err)
	}
}

type failingQueueSender struct {
	fakeSender
	mu    sync.Mutex
	calls int
	err   error
}

func (s *failingQueueSender) SendQueueUpload(_ context.Context, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.err
}

func (s *failingQueueSender) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestDownloadOfflineWaitsAndResumesOnUserStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		watched := make(chan string, 2)
		sender := &failingQueueSender{err: ErrUserOffline}
		mgr := NewManager(
			WithConfig(DefaultConfig()),
			WithDependencies(Dependencies{
				Sender: sender,
				OnWatchUser: func(_ context.Context, username string) {
					watched <- username
				},
			}),
		)
		mgr.SetOnline(ctx, true)
		defer func() { _ = mgr.Close(ctx) }()

		snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "offlinepeer", VirtPath: `music\a.m4a`, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		select {
		case u := <-watched:
			if u != "offlinepeer" {
				t.Fatalf("watched %q, want offlinepeer", u)
			}
		default:
			t.Fatal("expected OnWatchUser to be called")
		}

		got, ok := mgr.Get(snap.ID)
		if !ok || got.State != StatePaused || got.Err != "user offline" {
			t.Fatalf("expected paused/user offline, got %+v ok=%v", got, ok)
		}
		if waiting := mgr.OfflineWaitingUsers(); len(waiting) != 1 || waiting[0] != "offlinepeer" {
			t.Fatalf("OfflineWaitingUsers = %v, want [offlinepeer]", waiting)
		}

		// Peer comes back online -> auto-resumes via HandleUserStatus.
		sender.mu.Lock()
		sender.err = nil
		sender.mu.Unlock()
		mgr.HandleUserStatus(ctx, "offlinepeer", true)
		synctest.Wait()

		got, _ = mgr.Get(snap.ID)
		if got.State != StateQueued || got.Err != "" {
			t.Fatalf("expected auto-resume to queued, got %+v", got)
		}
	})
}

func TestDownloadTransientRetryBoundedAndTerminalNoRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		sender := &failingQueueSender{err: context.DeadlineExceeded}
		mgr := NewManager(
			WithConfig(DefaultConfig()),
			WithDependencies(Dependencies{Sender: sender}),
		)
		mgr.SetOnline(ctx, true)
		defer func() { _ = mgr.Close(ctx) }()

		// Transient timeout retries twice (15s, 60s -> 3 total calls), then stops in StateErrored.
		snap, err := mgr.EnqueueDownload(ctx, DownloadRequest{Username: "flaky", VirtPath: `music\b.flac`, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got, _ := mgr.Get(snap.ID); got.State != StateQueued || sender.callCount() != 1 {
			t.Fatalf("after initial failure got state=%s calls=%d, want queued/1", got.State, sender.callCount())
		}
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if got, _ := mgr.Get(snap.ID); got.State != StateQueued || sender.callCount() != 2 {
			t.Fatalf("after first retry got state=%s calls=%d, want queued/2", got.State, sender.callCount())
		}
		time.Sleep(60 * time.Second)
		synctest.Wait()
		got, _ := mgr.Get(snap.ID)
		if got.State != StateErrored || sender.callCount() != 3 {
			t.Fatalf("transient retry got state=%s calls=%d, want errored/3", got.State, sender.callCount())
		}

		// Terminal reject (File not shared.) must go straight to StateErrored without retrying.
		sender2 := &failingQueueSender{}
		mgr2 := NewManager(
			WithConfig(DefaultConfig()),
			WithDependencies(Dependencies{Sender: sender2}),
		)
		mgr2.SetOnline(ctx, true)
		defer func() { _ = mgr2.Close(ctx) }()

		snap2, err := mgr2.EnqueueDownload(ctx, DownloadRequest{Username: "missing", VirtPath: `music\c.flac`, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		mgr2.HandleUploadDenied(ctx, "missing", `music\c.flac`, ReasonFileNotShared)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		got2, _ := mgr2.Get(snap2.ID)
		if got2.State != StateErrored || sender2.callCount() != 1 {
			t.Fatalf("terminal reject got state=%s calls=%d, want errored/1", got2.State, sender2.callCount())
		}
	})
}
