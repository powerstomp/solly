package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func openTestDB(t *testing.T, memory bool) *DB {
	t.Helper()
	dsn := ":memory:"
	if !memory {
		dsn = filepath.Join(t.TempDir(), "test.db")
	}
	db, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatalf("Open(%q) failed: %v", dsn, err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close() failed: %v", err)
		}
	})
	return db
}

func TestOpenPragmasAndLifecycle(t *testing.T) {
	fileDB := openTestDB(t, false)
	mode, err := fileDB.JournalMode(t.Context())
	if err != nil {
		t.Fatalf("JournalMode failed: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", mode)
	}

	memDB := openTestDB(t, true)
	if err := memDB.Flush(t.Context()); err != nil {
		t.Fatalf("Flush on memory DB failed: %v", err)
	}

	// Close idempotently and verify writes fail with ErrClosed afterward.
	if err := memDB.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := memDB.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if err := memDB.RecordSearchHistory(t.Context(), "miles", time.Now()); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close, got %v", err)
	}
}

func TestMetadataCacheLookupAndBatchUpsert(t *testing.T) {
	db := openTestDB(t, false)
	ctx := t.Context()

	if _, ok, err := db.GetMetadata(ctx, "/missing.flac"); err != nil || ok {
		t.Fatalf("expected miss for unknown path, ok=%v err=%v", ok, err)
	}

	// Exceed sqliteBindChunk (500) to exercise chunked IN(...) lookups.
	const total = 620
	records := make([]MetadataRecord, total)
	paths := make([]string, total)
	for i := range total {
		p := fmt.Sprintf("/music/album/track-%04d.flac", i)
		paths[i] = p
		records[i] = MetadataRecord{
			RealPath:   p,
			MtimeNs:    int64(1700000000 + i),
			Size:       uint64(10_000_000 + i),
			Duration:   uint32(180 + i%60),
			Bitrate:    1024,
			SampleRate: 44100,
			BitDepth:   16,
			Flags:      0x02,
		}
	}

	if err := db.UpsertMetadataBatch(ctx, records); err != nil {
		t.Fatalf("UpsertMetadataBatch failed: %v", err)
	}

	gotOne, ok, err := db.GetMetadata(ctx, paths[42])
	if err != nil || !ok {
		t.Fatalf("GetMetadata failed: ok=%v err=%v", ok, err)
	}
	if gotOne != records[42] {
		t.Fatalf("GetMetadata mismatch: got %+v want %+v", gotOne, records[42])
	}

	gotBatch, err := db.GetMetadataBatch(ctx, paths)
	if err != nil {
		t.Fatalf("GetMetadataBatch failed: %v", err)
	}
	if len(gotBatch) != total {
		t.Fatalf("GetMetadataBatch len = %d, want %d", len(gotBatch), total)
	}

	// Update existing entry via upsert.
	updated := records[0]
	updated.MtimeNs++
	updated.Bitrate = 1411
	if err := db.UpsertMetadataBatch(ctx, []MetadataRecord{updated}); err != nil {
		t.Fatalf("UpsertMetadataBatch update failed: %v", err)
	}
	gotUpdated, ok, err := db.GetMetadata(ctx, updated.RealPath)
	if err != nil || !ok || gotUpdated != updated {
		t.Fatalf("updated record mismatch: ok=%v err=%v got=%+v want=%+v", ok, err, gotUpdated, updated)
	}

	if err := db.DeleteMetadataBatch(ctx, paths[:10]); err != nil {
		t.Fatalf("DeleteMetadataBatch failed: %v", err)
	}
	all, err := db.LoadAllMetadata(ctx)
	if err != nil {
		t.Fatalf("LoadAllMetadata failed: %v", err)
	}
	if len(all) != total-10 {
		t.Fatalf("LoadAllMetadata len = %d, want %d", len(all), total-10)
	}
}

func TestTransfersCRUDAndCheckpoints(t *testing.T) {
	db := openTestDB(t, true)
	ctx := t.Context()

	t1 := TransferRecord{
		ID:        "tx-1",
		Direction: 0,
		State:     0,
		Username:  "alice",
		VirtPath:  `music\01.flac`,
		LocalPath: "/dl/01.flac",
		Size:      2048,
		CreatedAt: time.UnixMilli(1000).UTC(),
		UpdatedAt: time.UnixMilli(1000).UTC(),
	}
	t2 := TransferRecord{
		ID:        "tx-2",
		Direction: 1,
		State:     4,
		Username:  "bob",
		VirtPath:  `music\02.mp3`,
		LocalPath: "/share/02.mp3",
		Size:      4096,
		BytesDone: 1024,
		CreatedAt: time.UnixMilli(2000).UTC(),
		UpdatedAt: time.UnixMilli(2000).UTC(),
	}

	if err := db.UpsertTransfer(ctx, t1); err != nil {
		t.Fatalf("UpsertTransfer t1 failed: %v", err)
	}
	if err := db.UpsertTransfer(ctx, t2); err != nil {
		t.Fatalf("UpsertTransfer t2 failed: %v", err)
	}

	// Conflict on (direction, username, virt_path) updates existing row cleanly.
	t1Updated := t1
	t1Updated.State = 4
	t1Updated.BytesDone = 512
	t1Updated.UpdatedAt = time.UnixMilli(3000).UTC()
	if err := db.UpsertTransfer(ctx, t1Updated); err != nil {
		t.Fatalf("UpsertTransfer conflict update failed: %v", err)
	}

	got, ok, err := db.GetTransfer(ctx, "tx-1")
	if err != nil || !ok {
		t.Fatalf("GetTransfer failed: ok=%v err=%v", ok, err)
	}
	if got.State != 4 || got.BytesDone != 512 {
		t.Fatalf("unexpected transfer after upsert: %+v", got)
	}

	if err := db.UpdateTransferState(ctx, TransferCheckpoint{
		ID:        "missing",
		State:     6,
		UpdatedAt: time.UnixMilli(4000),
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing transfer, got %v", err)
	}

	if err := db.UpdateTransferCheckpoints(ctx, []TransferCheckpoint{
		{ID: "tx-1", State: 6, BytesDone: 2048, UpdatedAt: time.UnixMilli(5000).UTC()},
		{ID: "tx-2", State: 7, BytesDone: 1024, Error: "connection reset", UpdatedAt: time.UnixMilli(5000).UTC()},
	}); err != nil {
		t.Fatalf("UpdateTransferCheckpoints failed: %v", err)
	}

	dlDir := uint8(0)
	dlCompleted := uint8(6)
	dls, err := db.ListTransfers(ctx, &dlDir, &dlCompleted)
	if err != nil {
		t.Fatalf("ListTransfers filtered failed: %v", err)
	}
	if len(dls) != 1 || dls[0].ID != "tx-1" || dls[0].BytesDone != 2048 {
		t.Fatalf("unexpected filtered downloads: %+v", dls)
	}

	deleted, err := db.DeleteCompletedTransfers(ctx, &dlDir, dlCompleted)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteCompletedTransfers got=%d err=%v", deleted, err)
	}
	if err := db.DeleteTransfer(ctx, "tx-2"); err != nil {
		t.Fatalf("DeleteTransfer failed: %v", err)
	}
	remaining, err := db.ListTransfers(ctx, nil, nil)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 transfers remaining, got %d err=%v", len(remaining), err)
	}
}

func TestTransferHistoryPagingAndUserFilter(t *testing.T) {
	db := openTestDB(t, false)
	ctx := t.Context()

	// Seed multiple users with mixed states (0=queued, 1=transferring, 2=paused, 3=completed, 4=errored).
	rows := []TransferRecord{
		{ID: "dl-1", Direction: 0, State: 3, Username: "carol", VirtPath: `a\1.flac`, Size: 10, BytesDone: 10, CreatedAt: time.UnixMilli(1000), UpdatedAt: time.UnixMilli(9000)},
		{ID: "dl-2", Direction: 0, State: 3, Username: "carol", VirtPath: `a\2.flac`, Size: 10, BytesDone: 10, CreatedAt: time.UnixMilli(2000), UpdatedAt: time.UnixMilli(8000)},
		{ID: "dl-3", Direction: 0, State: 1, Username: "alice", VirtPath: `b\1.flac`, Size: 20, BytesDone: 5, CreatedAt: time.UnixMilli(3000), UpdatedAt: time.UnixMilli(3000)},
		{ID: "dl-4", Direction: 0, State: 3, Username: "alice", VirtPath: `b\2.flac`, Size: 20, BytesDone: 20, CreatedAt: time.UnixMilli(3500), UpdatedAt: time.UnixMilli(2000)},
		{ID: "dl-5", Direction: 0, State: 0, Username: "bob", VirtPath: `c\1.flac`, Size: 30, CreatedAt: time.UnixMilli(4000), UpdatedAt: time.UnixMilli(4000)},
		{ID: "ul-1", Direction: 1, State: 3, Username: "alice", VirtPath: `up\1.flac`, Size: 10, BytesDone: 10, CreatedAt: time.UnixMilli(5000), UpdatedAt: time.UnixMilli(5000)},
	}
	for _, r := range rows {
		if err := db.UpsertTransfer(ctx, r); err != nil {
			t.Fatalf("UpsertTransfer(%s): %v", r.ID, err)
		}
	}

	// ListActiveTransfers excludes completed state (3).
	active, err := db.ListActiveTransfers(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].ID != "dl-3" || active[1].ID != "dl-5" {
		t.Fatalf("unexpected ListActiveTransfers: %+v", active)
	}

	// Grouped page 1 limit=2 orders transferring (alice) -> queued (bob) -> completed (carol), returning all rows per user.
	g1, err := db.QueryTransfersPage(ctx, TransferPageQuery{Direction: 0, Grouped: true, Limit: 2, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if g1.Total != 5 || g1.TotalUsers != 3 || g1.Counts.Completed != 3 || g1.Counts.Transferring != 1 || g1.Counts.Queued != 1 {
		t.Fatalf("unexpected grouped page1 metadata: %+v", g1)
	}
	if len(g1.Items) != 3 || g1.Items[0].Username != "alice" || g1.Items[2].Username != "bob" {
		t.Fatalf("unexpected grouped page1 items: %+v", g1.Items)
	}

	g2, err := db.QueryTransfersPage(ctx, TransferPageQuery{Direction: 0, Grouped: true, Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(g2.Items) != 2 || g2.Items[0].Username != "carol" {
		t.Fatalf("unexpected grouped page2 items: %+v", g2.Items)
	}

	// Flat mode with case-insensitive user filter.
	fFiltered, err := db.QueryTransfersPage(ctx, TransferPageQuery{Direction: 0, UserQuery: "AL", Grouped: false, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if fFiltered.Total != 2 || fFiltered.Counts.All != 2 || fFiltered.Counts.Completed != 1 || fFiltered.Counts.Transferring != 1 {
		t.Fatalf("unexpected flat filtered counts: %+v", fFiltered)
	}
	if len(fFiltered.Items) != 2 || fFiltered.Items[0].ID != "dl-3" {
		t.Fatalf("unexpected flat filtered order: %+v", fFiltered.Items)
	}

	// DeleteTransfersFiltered scoped to completed for alice only leaves carol completed intact.
	delCnt, err := db.DeleteTransfersFiltered(ctx, 0, []uint8{3}, "ali")
	if err != nil || delCnt != 1 {
		t.Fatalf("DeleteTransfersFiltered got=(%d, %v), want (1, nil)", delCnt, err)
	}
	if _, ok, _ := db.GetTransfer(ctx, "dl-4"); ok {
		t.Fatal("expected dl-4 deleted")
	}
	if _, ok, _ := db.GetTransfer(ctx, "dl-1"); !ok {
		t.Fatal("expected carol dl-1 preserved")
	}
}

func TestChatMessagesPaginationAndFTS5Triggers(t *testing.T) {
	db := openTestDB(t, false)
	ctx := t.Context()

	msgs := []ChatMessage{
		{Kind: ChatRoom, Channel: "jazz", Sender: "alice", Body: "spinning Miles Davis Kind of Blue", Timestamp: time.UnixMilli(1000).UTC()},
		{Kind: ChatRoom, Channel: "jazz", Sender: "bob", Body: "So What is a classic opener", Timestamp: time.UnixMilli(2000).UTC()},
		{Kind: ChatRoom, Channel: "jazz", Sender: "carol", Body: "Blue in Green sounds great on vinyl", Timestamp: time.UnixMilli(3000).UTC()},
		{Kind: ChatRoom, Channel: "ambient", Sender: "dave", Body: "Brian Eno Music for Airports", Timestamp: time.UnixMilli(4000).UTC()},
		{Kind: ChatPrivate, Channel: "alice", Sender: "me", Body: "hey alice do you have Miles FLAC?", IsOutgoing: true, Timestamp: time.UnixMilli(5000).UTC()},
	}

	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		id, err := db.InsertChatMessage(ctx, m)
		if err != nil {
			t.Fatalf("InsertChatMessage[%d] failed: %v", i, err)
		}
		ids[i] = id
	}

	// Pagination newest-first with BeforeID cursor.
	page1, err := db.ListChatMessages(ctx, ChatListQuery{Kind: ChatRoom, Channel: "jazz", Limit: 2})
	if err != nil {
		t.Fatalf("ListChatMessages page1 failed: %v", err)
	}
	if len(page1) != 2 || page1[0].ID != ids[2] || page1[1].ID != ids[1] {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	page2, err := db.ListChatMessages(ctx, ChatListQuery{Kind: ChatRoom, Channel: "jazz", BeforeID: page1[1].ID, Limit: 2})
	if err != nil {
		t.Fatalf("ListChatMessages page2 failed: %v", err)
	}
	if len(page2) != 1 || page2[0].ID != ids[0] {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	// FTS5 search across all messages vs scoped by Kind/Channel.
	hits, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "Miles"})
	if err != nil {
		t.Fatalf("SearchChatMessages failed: %v", err)
	}
	if len(hits) != 2 || hits[0].ID != ids[4] || hits[1].ID != ids[0] {
		t.Fatalf("unexpected FTS hits for Miles: %+v", hits)
	}

	peers, err := db.ListPrivateMessagePeers(ctx)
	if err != nil {
		t.Fatalf("ListPrivateMessagePeers failed: %v", err)
	}
	if len(peers) != 1 || peers[0] != "alice" {
		t.Fatalf("ListPrivateMessagePeers = %v, want [alice]", peers)
	}

	roomKind := ChatRoom
	roomHits, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "Miles", Kind: &roomKind, Channel: "jazz"})
	if err != nil {
		t.Fatalf("scoped SearchChatMessages failed: %v", err)
	}
	if len(roomHits) != 1 || roomHits[0].ID != ids[0] {
		t.Fatalf("unexpected scoped FTS hits: %+v", roomHits)
	}

	// Empty query should return nil without FTS syntax error.
	emptyHits, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "   "})
	if err != nil || len(emptyHits) != 0 {
		t.Fatalf("expected empty result for blank FTS query, got %+v err=%v", emptyHits, err)
	}

	// Verify AFTER DELETE trigger cleans up chat_messages_fts.
	if err := db.DeleteChatMessage(ctx, ids[0]); err != nil {
		t.Fatalf("DeleteChatMessage failed: %v", err)
	}
	afterDelete, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "Miles", Kind: &roomKind})
	if err != nil {
		t.Fatalf("SearchChatMessages after delete failed: %v", err)
	}
	if len(afterDelete) != 0 {
		t.Fatalf("expected deleted message to be removed from FTS index, got %+v", afterDelete)
	}

	removed, err := db.DeleteChannelMessages(ctx, ChatRoom, "jazz")
	if err != nil || removed != 2 {
		t.Fatalf("DeleteChannelMessages got=%d err=%v", removed, err)
	}
	afterChannelDel, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "vinyl"})
	if err != nil || len(afterChannelDel) != 0 {
		t.Fatalf("expected channel delete to clear FTS entries, got %+v err=%v", afterChannelDel, err)
	}
}

func TestSearchHistoryWishlistsAndPeers(t *testing.T) {
	db := openTestDB(t, true)
	ctx := t.Context()

	// Search history
	if err := db.RecordSearchHistory(ctx, "boards of canada", time.UnixMilli(1000)); err != nil {
		t.Fatalf("RecordSearchHistory 1 failed: %v", err)
	}
	if err := db.RecordSearchHistory(ctx, "aphex twin", time.UnixMilli(2000)); err != nil {
		t.Fatalf("RecordSearchHistory 2 failed: %v", err)
	}
	if err := db.RecordSearchHistory(ctx, "boards of canada", time.UnixMilli(3000)); err != nil {
		t.Fatalf("RecordSearchHistory update failed: %v", err)
	}
	hist, err := db.ListSearchHistory(ctx, 10)
	if err != nil {
		t.Fatalf("ListSearchHistory failed: %v", err)
	}
	if len(hist) != 2 || hist[0].Query != "boards of canada" || hist[1].Query != "aphex twin" {
		t.Fatalf("unexpected search history: %+v", hist)
	}
	if err := db.DeleteSearchHistory(ctx, "aphex twin"); err != nil {
		t.Fatalf("DeleteSearchHistory failed: %v", err)
	}
	if err := db.ClearSearchHistory(ctx); err != nil {
		t.Fatalf("ClearSearchHistory failed: %v", err)
	}
	histAfterClear, err := db.ListSearchHistory(ctx, 10)
	if err != nil || len(histAfterClear) != 0 {
		t.Fatalf("expected empty search history, got %+v err=%v", histAfterClear, err)
	}

	// Wishlists
	w1 := WishlistEntry{ID: "w1", Query: "autechre amber flac", AutoSearch: true, CreatedAt: time.UnixMilli(1000).UTC()}
	if err := db.UpsertWishlist(ctx, w1); err != nil {
		t.Fatalf("UpsertWishlist failed: %v", err)
	}
	gotW, ok, err := db.GetWishlist(ctx, "w1")
	if err != nil || !ok || gotW.FilterJSON != "{}" || !gotW.AutoSearch {
		t.Fatalf("GetWishlist mismatch: ok=%v err=%v got=%+v", ok, err, gotW)
	}
	// Duplicate query with a different ID violates UNIQUE(query).
	if err := db.UpsertWishlist(ctx, WishlistEntry{ID: "w2", Query: "autechre amber flac"}); err == nil {
		t.Fatal("expected unique constraint error on duplicate wishlist query")
	}
	w1.AutoSearch = false
	w1.FilterJSON = `{"ext":"flac"}`
	if err := db.UpsertWishlist(ctx, w1); err != nil {
		t.Fatalf("UpsertWishlist update failed: %v", err)
	}
	ws, err := db.ListWishlists(ctx)
	if err != nil || len(ws) != 1 || ws[0].AutoSearch || ws[0].FilterJSON != `{"ext":"flac"}` {
		t.Fatalf("ListWishlists mismatch: %+v err=%v", ws, err)
	}
	if err := db.DeleteWishlist(ctx, "w1"); err != nil {
		t.Fatalf("DeleteWishlist failed: %v", err)
	}
	if err := db.DeleteWishlist(ctx, "w1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing wishlist, got %v", err)
	}

	// Peers
	peers := []PeerRecord{
		{Username: "alice", IsBuddy: true, Note: "great flac shares"},
		{Username: "mallory", IsBanned: true, IsIgnored: true, Note: "leech"},
		{Username: "bob", IsIgnored: true},
	}
	for _, p := range peers {
		if err := db.UpsertPeer(ctx, p); err != nil {
			t.Fatalf("UpsertPeer %q failed: %v", p.Username, err)
		}
	}
	gotPeer, ok, err := db.GetPeer(ctx, "alice")
	if err != nil || !ok || !gotPeer.IsBuddy || gotPeer.Note != "great flac shares" {
		t.Fatalf("GetPeer mismatch: ok=%v err=%v got=%+v", ok, err, gotPeer)
	}
	buddies, err := db.ListBuddies(ctx)
	if err != nil || len(buddies) != 1 || buddies[0].Username != "alice" {
		t.Fatalf("ListBuddies mismatch: %+v err=%v", buddies, err)
	}
	banned, err := db.ListBannedPeers(ctx)
	if err != nil || len(banned) != 1 || banned[0].Username != "mallory" {
		t.Fatalf("ListBannedPeers mismatch: %+v err=%v", banned, err)
	}
	ignored, err := db.ListIgnoredPeers(ctx)
	if err != nil || len(ignored) != 2 {
		t.Fatalf("ListIgnoredPeers mismatch: %+v err=%v", ignored, err)
	}
	allPeers, err := db.ListPeers(ctx)
	if err != nil || len(allPeers) != 3 {
		t.Fatalf("ListPeers mismatch: %+v err=%v", allPeers, err)
	}
	if err := db.DeletePeer(ctx, "bob"); err != nil {
		t.Fatalf("DeletePeer failed: %v", err)
	}
	if err := db.DeletePeer(ctx, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing peer, got %v", err)
	}
}

func TestExecBatchErrorIsolation(t *testing.T) {
	db := openTestDB(t, true)
	ctx := t.Context()

	if err := db.UpsertWishlist(ctx, WishlistEntry{ID: "seed", Query: "unique-query"}); err != nil {
		t.Fatalf("seed wishlist failed: %v", err)
	}

	now := time.Now().UTC().UnixNano()
	newReq := func(id, query string) writeReq {
		return writeReq{
			ctx:  ctx,
			done: make(chan error, 1),
			fn: func(fnCtx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(fnCtx,
					`INSERT INTO wishlists (id, query, created_at) VALUES (?, ?, ?)`,
					id, query, now,
				)
				return err
			},
		}
	}

	reqOK1 := newReq("ok-1", "good-query-1")
	reqBad := newReq("dup", "unique-query")
	reqOK2 := newReq("ok-2", "good-query-2")

	db.execBatch([]writeReq{reqOK1, reqBad, reqOK2})

	if err := <-reqOK1.done; err != nil {
		t.Fatalf("reqOK1 failed: %v", err)
	}
	if err := <-reqBad.done; err == nil {
		t.Fatal("expected reqBad to fail on duplicate wishlist query")
	}
	if err := <-reqOK2.done; err != nil {
		t.Fatalf("reqOK2 failed: %v", err)
	}

	list, err := db.ListWishlists(ctx)
	if err != nil {
		t.Fatalf("ListWishlists failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 wishlists (seed, ok-1, ok-2), got %d", len(list))
	}
}

func TestConcurrentReadsAndBatchedWrites(t *testing.T) {
	for _, memory := range []bool{false, true} {
		name := "file-wal"
		if memory {
			name = "memory"
		}
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t, memory)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			const writers = 4
			const perWriter = 4
			const readers = 3

			var wg sync.WaitGroup
			errCh := make(chan error, writers*perWriter*2+readers*10)

			for w := range writers {
				wg.Go(func() {
					for i := range perWriter {
						if _, err := db.InsertChatMessage(ctx, ChatMessage{
							Kind:    ChatRoom,
							Channel: "concurrent",
							Sender:  fmt.Sprintf("user-%d", w),
							Body:    fmt.Sprintf("batched message %d-%d", w, i),
						}); err != nil {
							errCh <- err
							return
						}
						if err := db.UpsertMetadataBatch(ctx, []MetadataRecord{{
							RealPath: fmt.Sprintf("/track/%d/%d.mp3", w, i),
							MtimeNs:  int64(i + 1),
							Size:     1024,
							Bitrate:  320,
						}}); err != nil {
							errCh <- err
							return
						}
					}
				})
			}

			doneReading := make(chan struct{})
			var readerWG sync.WaitGroup
			for range readers {
				readerWG.Go(func() {
					for {
						select {
						case <-doneReading:
							return
						default:
							if _, err := db.ListChatMessages(ctx, ChatListQuery{Kind: ChatRoom, Channel: "concurrent", Limit: 20}); err != nil {
								errCh <- err
								return
							}
							if _, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "batched", Limit: 10}); err != nil {
								errCh <- err
								return
							}
							if _, err := db.LoadAllMetadata(ctx); err != nil {
								errCh <- err
								return
							}
							runtime.Gosched()
						}
					}
				})
			}

			wg.Wait()
			close(doneReading)
			readerWG.Wait()
			close(errCh)

			for err := range errCh {
				t.Fatalf("concurrent error: %v", err)
			}

			// Verify all valid writes persisted.
			allMeta, err := db.LoadAllMetadata(ctx)
			if err != nil {
				t.Fatalf("LoadAllMetadata failed: %v", err)
			}
			if len(allMeta) != writers*perWriter {
				t.Fatalf("expected %d metadata rows, got %d", writers*perWriter, len(allMeta))
			}

			hits, err := db.SearchChatMessages(ctx, ChatSearchQuery{Query: "batched", Limit: maxChatLimit})
			if err != nil {
				t.Fatalf("SearchChatMessages failed: %v", err)
			}
			if len(hits) != writers*perWriter {
				t.Fatalf("expected %d FTS hits, got %d", writers*perWriter, len(hits))
			}
		})
	}
}

func TestSubmitResultCancellationAndBatchReplayRaceFree(t *testing.T) {
	db := openTestDB(t, false)
	ctx := t.Context()

	if err := db.UpsertWishlist(ctx, WishlistEntry{ID: "seed", Query: "unique-wl"}); err != nil {
		t.Fatalf("seed wishlist failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, time.Duration(i%5)*time.Millisecond)
			defer cancel()

			_, _ = db.InsertChatMessage(cctx, ChatMessage{
				Kind:    ChatRoom,
				Channel: "cancel-test",
				Sender:  "tester",
				Body:    fmt.Sprintf("msg-%d", i),
			})
			_, _ = db.DeleteCompletedTransfers(cctx, nil, 6)
			_, _ = db.DeleteChannelMessages(cctx, ChatRoom, "nonexistent")
			if i%4 == 0 {
				_ = db.UpsertWishlist(ctx, WishlistEntry{ID: fmt.Sprintf("dup-%d", i), Query: "unique-wl"})
			}
		})
	}
	wg.Wait()

	// Ensure store remains healthy and consistent after concurrent cancellations & batch replays.
	id, err := db.InsertChatMessage(ctx, ChatMessage{
		Kind:    ChatRoom,
		Channel: "cancel-test",
		Sender:  "tester",
		Body:    "after-cancel",
	})
	if err != nil || id <= 0 {
		t.Fatalf("InsertChatMessage after cancellations failed: id=%d err=%v", id, err)
	}
}

func TestSchemaMigrationsAndUpgrades(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "migrate.db")

	// Simulate a legacy unversioned database (user_version=0) with existing tables and data.
	legacy, err := sql.Open("sqlite", buildDSN(dbPath, true, false))
	if err != nil {
		t.Fatal(err)
	}
	initSQL, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, string(initSQL)); err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO search_history(query, last_used_at) VALUES('boards of canada', 1234)`); err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	_ = legacy.Close()

	// Opening via store.Open must upgrade user_version to 1 while preserving existing rows.
	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open legacy DB failed: %v", err)
	}
	ver, err := db.SchemaVersion(ctx)
	if err != nil || ver != 1 {
		_ = db.Close()
		t.Fatalf("SchemaVersion = (%d, %v), want (1, nil)", ver, err)
	}
	history, err := db.ListSearchHistory(ctx, 10)
	if err != nil || len(history) != 1 || history[0].Query != "boards of canada" {
		_ = db.Close()
		t.Fatalf("legacy search_history lost: %+v err=%v", history, err)
	}

	// Simulate applying a v2 migration on top of v1.
	fsys := fstest.MapFS{
		"migrations/0001_init.sql":     {Data: initSQL},
		"migrations/0002_add_note.sql": {Data: []byte(`ALTER TABLE search_history ADD COLUMN tag TEXT NOT NULL DEFAULT '';`)},
	}
	if err := applyMigrationsFromFS(ctx, db.writer, fsys, "migrations"); err != nil {
		_ = db.Close()
		t.Fatalf("applyMigrationsFromFS v2 failed: %v", err)
	}
	if err := applyMigrationsFromFS(ctx, db.writer, fsys, "migrations"); err != nil {
		_ = db.Close()
		t.Fatalf("idempotent re-apply v2 failed: %v", err)
	}
	ver, err = db.SchemaVersion(ctx)
	if err != nil || ver != 2 {
		_ = db.Close()
		t.Fatalf("SchemaVersion after v2 = (%d, %v), want (2, nil)", ver, err)
	}

	// Opening with an older binary (only v1 known) against a v2 DB must fail safely.
	_ = db.Close()
	if _, err := Open(ctx, dbPath); err == nil {
		t.Fatal("expected Open to fail when DB schema version is newer than binary")
	}
}
