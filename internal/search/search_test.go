package search_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/shares"
)

func buildTestCatalog(entries []shares.FileEntry, buddyIDs []uint32) *shares.ShareCatalog {
	return shares.NewCatalogFromEntries(entries, buddyIDs)
}

func TestParseInboundQuery(t *testing.T) {
	pq := search.ParseInboundQuery(`Miles Davis *lac -mp3 -demo+live don't`)
	if !slices.Equal(pq.Included, []string{"davis", "don", "miles", "t"}) {
		t.Fatalf("Included = %#v", pq.Included)
	}
	if !slices.Equal(pq.Partial, []string{"lac"}) {
		t.Fatalf("Partial = %#v", pq.Partial)
	}
	if !slices.Equal(pq.Excluded, []string{"demo", "live", "mp3"}) {
		t.Fatalf("Excluded = %#v", pq.Excluded)
	}

	// Only partial/excluded without included word -> Included empty.
	pq2 := search.ParseInboundQuery(`*lac -mp3`)
	if len(pq2.Included) != 0 {
		t.Fatalf("expected empty Included for query without full word, got %#v", pq2.Included)
	}
}

func TestEvaluateInboundRoaringAndBuddyMask(t *testing.T) {
	entries := []shares.FileEntry{
		{VirtPath: `Music\Linux\ubuntu-desktop.iso`, Size: 1000},
		{VirtPath: `Music\Linux\debian-system.iso`, Size: 2000},
		{VirtPath: `Music\Linux\arch-system.iso`, Size: 3000},
		{VirtPath: `Music\BSD\freebsd.iso`, Size: 4000},
		{VirtPath: `Music\Banned\linux distro.iso`, Size: 5000},
		{VirtPath: `Buddy\Secret\arch-system.flac`, Size: 6000, SampleRate: 44100, BitDepth: 16, Flags: shares.FlagLossless},
	}
	cat := buildTestCatalog(entries, []uint32{5})

	// Require at least one included word.
	if res := search.EvaluateInbound(cat, "*stem -linux", search.EvalOptions{
		Tier:       shares.PermPublic,
		MaxResults: 100,
	}); res.Total() != 0 {
		t.Fatalf("expected 0 results when no complete included word, got %d", res.Total())
	}

	// MinSearchChars check.
	if res := search.EvaluateInbound(cat, "ab", search.EvalOptions{
		Tier:           shares.PermPublic,
		MaxResults:     100,
		MinSearchChars: 3,
	}); res.Total() != 0 {
		t.Fatalf("expected 0 results below MinSearchChars, got %d", res.Total())
	}

	// Banned peer gets nothing.
	if res := search.EvaluateInbound(cat, "iso", search.EvalOptions{
		Tier:       shares.PermBanned,
		MaxResults: 100,
	}); res.Total() != 0 {
		t.Fatalf("expected 0 results for PermBanned, got %d", res.Total())
	}

	// Wildcard *stem + exclusion -debian + excluded phrase "linux distro".
	res := search.EvaluateInbound(cat, "iso *stem -debian", search.EvalOptions{
		Tier:            shares.PermPublic,
		MaxResults:      100,
		ExcludedPhrases: []string{"Linux Distro"},
	})
	if len(res.Public) != 1 || res.Public[0].VirtPath != `Music\Linux\arch-system.iso` || len(res.Private) != 0 {
		t.Fatalf("unexpected wild+excl result: %+v", res)
	}

	// Public requester with RevealBuddyShares=false vs true vs PermBuddy.
	resNoReveal := search.EvaluateInbound(cat, "arch", search.EvalOptions{
		Tier:              shares.PermPublic,
		RevealBuddyShares: false,
		MaxResults:        100,
	})
	if len(resNoReveal.Public) != 1 || len(resNoReveal.Private) != 0 {
		t.Fatalf("RevealBuddyShares=false unexpected: %+v", resNoReveal)
	}

	resReveal := search.EvaluateInbound(cat, "arch", search.EvalOptions{
		Tier:              shares.PermPublic,
		RevealBuddyShares: true,
		MaxResults:        100,
	})
	if len(resReveal.Public) != 1 || len(resReveal.Private) != 1 || resReveal.Private[0].VirtPath != `Buddy\Secret\arch-system.flac` {
		t.Fatalf("RevealBuddyShares=true unexpected: %+v", resReveal)
	}

	resBuddy := search.EvaluateInbound(cat, "arch", search.EvalOptions{
		Tier:              shares.PermBuddy,
		RevealBuddyShares: false,
		MaxResults:        100,
	})
	if len(resBuddy.Public) != 2 || len(resBuddy.Private) != 0 {
		t.Fatalf("PermBuddy unexpected: %+v", resBuddy)
	}

	// Query-time ExcludedPhrases filters matching virtual paths cleanly.
	resEx := search.EvaluateInbound(cat, "iso *stem -debian", search.EvalOptions{
		Tier:            shares.PermPublic,
		MaxResults:      100,
		ExcludedPhrases: []string{"Linux Distro"},
	})
	if len(resEx.Public) != 1 || resEx.Public[0].VirtPath != `Music\Linux\arch-system.iso` {
		t.Fatalf("ExcludedPhrases mismatch: %+v", resEx)
	}
}

func TestEvaluateInboundBounds(t *testing.T) {
	entries := []shares.FileEntry{
		{VirtPath: `Music\Alpha\beta-gamma-delta.flac`, Size: 1000},
	}
	cat := buildTestCatalog(entries, nil)
	opts := search.EvalOptions{Tier: shares.PermPublic, MaxResults: 100, MinSearchChars: 3}

	// Oversized query rejected.
	longQ := "alpha " + strings.Repeat("a", search.MaxInboundQueryBytes)
	if res := search.EvaluateInbound(cat, longQ, opts); res.Total() != 0 {
		t.Fatalf("expected 0 hits for oversized query, got %d", res.Total())
	}

	// Too many partial wildcards rejected.
	if res := search.EvaluateInbound(cat, "alpha *ta *ma *ta2 *ta3", opts); res.Total() != 0 {
		t.Fatalf("expected 0 hits for >MaxPartialTokens, got %d", res.Total())
	}

	// Single-char partial suffix is ignored during parsing (matches nicotine-plus len>1).
	pq := search.ParseInboundQuery("alpha *a *ta")
	if !slices.Equal(pq.Partial, []string{"ta"}) {
		t.Fatalf("Partial = %#v, want [ta]", pq.Partial)
	}
}

func TestEvaluateInboundMaxResultsCap(t *testing.T) {
	entries := make([]shares.FileEntry, 250)
	for i := range entries {
		entries[i] = shares.FileEntry{
			VirtPath: fmt.Sprintf(`Music\Album\track-%03d.flac`, i),
			Size:     uint64(1000 + i),
		}
	}
	cat := buildTestCatalog(entries, nil)

	res := search.EvaluateInbound(cat, "flac", search.EvalOptions{
		Tier:       shares.PermPublic,
		MaxResults: 40,
	})
	if res.Total() != 40 {
		t.Fatalf("Total = %d, want 40", res.Total())
	}
	// Verify results are sorted and deduplicated.
	for i := 1; i < len(res.Public); i++ {
		if res.Public[i-1].VirtPath >= res.Public[i].VirtPath {
			t.Fatalf("results not strictly sorted/distinct at %d: %q >= %q", i, res.Public[i-1].VirtPath, res.Public[i].VirtPath)
		}
	}
}

func TestOutboundManagerTickerAndIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broker := events.NewBroker()
		defer broker.Close()
		ch, unsub := broker.Subscribe(16)
		defer unsub()

		mgr := search.NewManagerWithOptions(search.ManagerOptions{
			Publisher:   broker,
			TickPeriod:  500 * time.Millisecond,
			IdleTimeout: 2 * time.Second,
		})

		sess, err := mgr.StartSession("miles davis", search.ModeGlobal)
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		var runWG sync.WaitGroup
		runWG.Go(func() { mgr.Run(ctx) })
		defer func() {
			cancel()
			runWG.Wait()
		}()

		ok := mgr.AddResponse(sess.Token, search.PeerResponse{
			Username:      "peer1",
			Country:       "US",
			UploadSpeed:   100000,
			SlotAvailable: true,
			Files: []search.ResponseFile{
				{VirtPath: `Music\Miles\01.flac`, Size: 50000, SampleRate: 44100, BitDepth: 16},
			},
		})
		if !ok {
			t.Fatal("AddResponse returned false")
		}

		// Advance fake clock to emit dirty tick event.
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		ev := <-ch
		if ev.Type != events.TypeSearchUpdated {
			t.Fatalf("event type = %q, want %q", ev.Type, events.TypeSearchUpdated)
		}
		payload, ok := ev.Payload.(search.UpdatedEvent)
		if !ok || payload.SessionID != sess.ID || payload.HitCount != 1 || payload.Idle {
			t.Fatalf("unexpected payload: %+v", ev.Payload)
		}

		// Advance fake clock past IdleTimeout to emit idle transition event.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		ev2 := <-ch
		payload2, ok := ev2.Payload.(search.UpdatedEvent)
		if !ok || !payload2.Idle {
			t.Fatalf("expected Idle=true event, got %+v", ev2.Payload)
		}

		if !mgr.Remove(sess.ID) || mgr.Count() != 0 {
			t.Fatalf("Remove failed, count=%d", mgr.Count())
		}
	})
}

func TestOutboundQueryFilterSortPaginateAndNoCap(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("jazz", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	// Verify no arbitrary hit cap: add 2500 hits.
	files := make([]search.ResponseFile, 2500)
	for i := range files {
		files[i] = search.ResponseFile{
			VirtPath: fmt.Sprintf(`Bulk\Album\track-%04d.mp3`, i),
			Size:     uint64(1000 + i),
			Bitrate:  192,
			Duration: 180,
		}
	}
	sess.AddResponse(search.PeerResponse{
		Username:    "bulkpeer",
		Country:     "DE",
		UploadSpeed: 50000,
		Files:       files,
	})
	if sess.HitCount() != 2500 {
		t.Fatalf("HitCount = %d, want 2500 (no arbitrary cap)", sess.HitCount())
	}

	// Add specialized hits from multiple peers for sorting/filtering tests.
	sess.AddResponse(search.PeerResponse{
		Username:      "alice",
		Country:       "US",
		UploadSpeed:   900000,
		QueueLen:      0,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Jazz\Miles\01 - So What.flac`, Size: 40_000_000, Duration: 562, SampleRate: 96000, BitDepth: 24},
			{VirtPath: `Jazz\Miles\02 - Blue in Green (Live).mp3`, Size: 8_000_000, Duration: 327, Bitrate: 320, IsVBR: false, IsPrivate: true},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "bob",
		Country:       "GB",
		UploadSpeed:   200000,
		QueueLen:      5,
		SlotAvailable: false,
		Files: []search.ResponseFile{
			{VirtPath: `Jazz\Coltrane\01 - Giant Steps.flac`, Size: 30_000_000, Duration: 283, SampleRate: 44100, BitDepth: 16},
		},
	})

	// Filter: lossless, slot available, public only, exclude "live".
	res := sess.QueryResults(search.QueryParams{
		Include:      "jazz",
		Exclude:      "live",
		Exts:         []string{".FLAC"},
		LosslessOnly: true,
		SlotOnly:     true,
		PublicOnly:   true,
		MinBitDepth:  24,
	})
	if res.FilteredHits != 1 || res.Items[0].Username != "alice" || res.Items[0].Filename != "01 - So What.flac" {
		t.Fatalf("filtered query unexpected: %+v", res)
	}

	// Sort by quality descending across non-bulk items.
	resSorted := sess.QueryResults(search.QueryParams{
		Include: "jazz",
		Sort:    search.SortQuality,
		Dir:     search.OrderDesc,
		Offset:  1,
		Limit:   1,
	})
	if resSorted.FilteredHits != 3 || len(resSorted.Items) != 1 || resSorted.Items[0].Username != "bob" {
		t.Fatalf("sorted paginated query unexpected: %+v", resSorted)
	}

	// Out of range offset returns empty slice without panic.
	emptyPage := sess.QueryResults(search.QueryParams{Offset: 99999, Limit: 10})
	if len(emptyPage.Items) != 0 {
		t.Fatalf("expected 0 items for high offset, got %d", len(emptyPage.Items))
	}
}

func TestOutboundConcurrentAccess(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("ambient", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				mgr.AddResponse(sess.Token, search.PeerResponse{
					Username:      fmt.Sprintf("user-%d", id),
					UploadSpeed:   uint32(1000 * (i + 1)),
					SlotAvailable: i%2 == 0,
					Files: []search.ResponseFile{
						{VirtPath: fmt.Sprintf(`Ambient\Track-%d-%d.flac`, id, i), Size: uint64(1000 + i), BitDepth: 16, SampleRate: 44100},
					},
				})
				_ = sess.QueryResults(search.QueryParams{Sort: search.SortSpeed, Dir: search.OrderDesc, Limit: 10})
				_ = mgr.Tick(time.Now().UTC())
			}
		}(g)
	}
	wg.Wait()

	if sess.HitCount() != 200 {
		t.Fatalf("HitCount = %d, want 200", sess.HitCount())
	}
}

func TestEnsureWishlistSession(t *testing.T) {
	mgr := search.NewManager()

	s1, prev, err := mgr.EnsureWishlistSession("wishlist-w1", "autechre amber")
	if err != nil || prev != 0 {
		t.Fatalf("first EnsureWishlistSession failed: prev=%d err=%v", prev, err)
	}
	if s1.Mode != search.ModeWishlist || s1.Query != "autechre amber" {
		t.Fatalf("unexpected session: %+v", s1)
	}

	// Same query reuses session and token.
	s2, prev, err := mgr.EnsureWishlistSession("wishlist-w1", "  autechre amber ")
	if err != nil || prev != 0 || s2 != s1 || s2.Token != s1.Token {
		t.Fatalf("expected session reuse, got s2=%p prev=%d err=%v", s2, prev, err)
	}

	// Changed query replaces session and returns previous token.
	s3, prev, err := mgr.EnsureWishlistSession("wishlist-w1", "autechre tri repetae")
	if err != nil || prev != s1.Token || s3 == s1 || s3.Token == s1.Token {
		t.Fatalf("expected replaced session: s3=%p prev=%d oldTok=%d err=%v", s3, prev, s1.Token, err)
	}
	if _, ok := mgr.GetByToken(s1.Token); ok {
		t.Fatal("expected old wishlist token to be unregistered")
	}
}

func TestOutboundQueryGroupedByUserAndFolder(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("private music", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	sess.AddResponse(search.PeerResponse{
		Username:      "bob",
		Country:       "DE",
		UploadSpeed:   100_000,
		QueueLen:      2,
		SlotAvailable: false,
		Files: []search.ResponseFile{
			{VirtPath: `Lossy\Album\02 - Track B.mp3`, Size: 5_000_000, Bitrate: 320},
			{VirtPath: `Lossy\Album\01 - Track A.mp3`, Size: 4_000_000, Bitrate: 320},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "alice",
		Country:       "US",
		UploadSpeed:   500_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Artist\02 - Second.flac`, Size: 25_000_000, BitDepth: 24, SampleRate: 48000},
			{VirtPath: `Music\Artist\01 - First.flac`, Size: 20_000_000, BitDepth: 24, SampleRate: 48000},
			{VirtPath: `Music\Bonus\cover.flac`, Size: 15_000_000, BitDepth: 16, SampleRate: 44100},
		},
	})

	grouped := sess.QueryGroupedResults(search.QueryParams{
		Sort:  search.SortQuality,
		Dir:   search.OrderDesc,
		Limit: 10,
	})
	if grouped.TotalHits != 5 || grouped.TotalUsers != 2 || grouped.TotalFolders != 3 {
		t.Fatalf("unexpected totals: %+v", grouped)
	}
	if len(grouped.Users) != 2 || grouped.Users[0].Username != "alice" || grouped.Users[1].Username != "bob" {
		t.Fatalf("unexpected user order: %+v", grouped.Users)
	}
	alice := grouped.Users[0]
	if alice.FolderCount != 2 || alice.FileCount != 3 || alice.TotalSize != 60_000_000 {
		t.Fatalf("unexpected alice summary: %+v", alice)
	}
	// Best folder (24-bit) comes first, with tracks sorted alphabetically.
	if alice.Folders[0].Dir != `Music\Artist` || len(alice.Folders[0].Files) != 2 {
		t.Fatalf("unexpected alice top folder: %+v", alice.Folders[0])
	}
	if alice.Folders[0].Files[0].Filename != "01 - First.flac" {
		t.Fatalf("files not sorted by filename: %+v", alice.Folders[0].Files)
	}

	// Verify pagination slices complete users cleanly without splitting folders.
	page2 := sess.QueryGroupedResults(search.QueryParams{
		Sort:   search.SortQuality,
		Dir:    search.OrderDesc,
		Offset: 1,
		Limit:  1,
	})
	if len(page2.Users) != 1 || page2.Users[0].Username != "bob" || page2.Users[0].FileCount != 2 {
		t.Fatalf("unexpected page2: %+v", page2)
	}
}

func BenchmarkQueryResults130k(b *testing.B) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("private music", search.ModeGlobal)
	if err != nil {
		b.Fatal(err)
	}
	const peersCount = 2000
	for p := range peersCount {
		files := make([]search.ResponseFile, 65)
		for f := range files {
			files[f] = search.ResponseFile{
				VirtPath:   fmt.Sprintf(`Music\Deftones - private music (2025)\track-%02d.flac`, f+1),
				Size:       uint64(20_000_000 + f),
				BitDepth:   16,
				SampleRate: 44100,
			}
		}
		sess.AddResponse(search.PeerResponse{
			Username:      fmt.Sprintf("peer-%04d", p),
			Country:       "US",
			UploadSpeed:   uint32(100_000 + p*100),
			SlotAvailable: p%2 == 0,
			Files:         files,
		})
	}

	b.ResetTimer()
	b.Run("FlatTop100Quality", func(b *testing.B) {
		for b.Loop() {
			res := sess.QueryResults(search.QueryParams{
				Sort:  search.SortQuality,
				Dir:   search.OrderDesc,
				Limit: 100,
			})
			if len(res.Items) != 100 {
				b.Fatalf("len=%d", len(res.Items))
			}
		}
	})
	b.Run("GroupedTop30Quality", func(b *testing.B) {
		for b.Loop() {
			res := sess.QueryGroupedResults(search.QueryParams{
				Sort:  search.SortQuality,
				Dir:   search.OrderDesc,
				Limit: 30,
			})
			if len(res.Users) != 30 {
				b.Fatalf("len=%d", len(res.Users))
			}
		}
	})
}

func BenchmarkQueryGrouped40kFolders(b *testing.B) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("private music", search.ModeGlobal)
	if err != nil {
		b.Fatal(err)
	}
	const peersCount = 4700
	for p := range peersCount {
		files := make([]search.ResponseFile, 28)
		for f := range files {
			files[f] = search.ResponseFile{
				VirtPath:   fmt.Sprintf(`Music\Folder-%02d\track-%02d.flac`, f%9, f+1),
				Size:       uint64(20_000_000 + f),
				BitDepth:   16,
				SampleRate: 44100,
			}
		}
		sess.AddResponse(search.PeerResponse{
			Username:      fmt.Sprintf("peer-%04d", p),
			Country:       "US",
			UploadSpeed:   uint32(100_000 + p*100),
			SlotAvailable: p%2 == 0,
			Files:         files,
		})
	}

	b.ResetTimer()
	for b.Loop() {
		res := sess.QueryGroupedResults(search.QueryParams{
			Sort:  search.SortQuality,
			Dir:   search.OrderDesc,
			Limit: 30,
		})
		if len(res.Users) != 30 || res.TotalFolders < 40000 {
			b.Fatalf("unexpected res: users=%d folders=%d", len(res.Users), res.TotalFolders)
		}
	}
}

func TestCompactSearchArenaAndJoinedMatch(t *testing.T) {
	ht := reflect.TypeFor[search.Hit]()
	if ht.Size() > 40 {
		t.Fatalf("Hit size = %d bytes, want <= 40", ht.Size())
	}
	for f := range ht.Fields() {
		if k := f.Type.Kind(); k == reflect.String || k == reflect.Pointer || k == reflect.Slice || k == reflect.Map {
			t.Fatalf("Hit field %s has GC-scannable kind %v", f.Name, k)
		}
	}

	mgr := search.NewManager()
	sess, err := mgr.StartSession("deftones", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	sess.AddResponse(search.PeerResponse{
		Username: "alice",
		Files: []search.ResponseFile{
			{VirtPath: `Music\Deftones\Private Music\01 - mountain.flac`, Size: 1000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\Deftones\Private Music\02 - locked.flac`, Size: 1000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\Deftones\White Pony\01 - feiticeira.flac`, Size: 1000, BitDepth: 16, SampleRate: 44100},
		},
	})
	if len(sess.Folders) != 2 {
		t.Fatalf("Folders = %d, want 2 deduplicated folders", len(sess.Folders))
	}

	joined := sess.QueryResults(search.QueryParams{
		Include: `Music\02`,
	})
	if joined.FilteredHits != 1 || joined.Items[0].Filename != "02 - locked.flac" {
		t.Fatalf("expected cross-boundary dir\\file match, got %+v", joined.Items)
	}
}

func TestEvaluateInboundSelectJumpAndHeavyExclusionFallback(t *testing.T) {
	entries := make([]shares.FileEntry, 0, 1200)
	for i := range 1200 {
		prefix := "Blocked"
		if i < 60 {
			prefix = "Keep"
		}
		entries = append(entries, shares.FileEntry{
			VirtPath: fmt.Sprintf(`Music\%s\track-%04d.flac`, prefix, i),
			Size:     1000,
			BitDepth: 16,
		})
	}
	cat := buildTestCatalog(entries, nil)

	// Select()-jump path without exclusions on > 4*limit hits.
	resJump := search.EvaluateInbound(cat, "flac", search.EvalOptions{
		Tier:       shares.PermPublic,
		MaxResults: 30,
	})
	if resJump.Total() != 30 {
		t.Fatalf("jump Total = %d, want 30", resJump.Total())
	}

	// Heavy exclusion (95% blocked): random Select() batch falls back cleanly to return all 25 valid hits.
	resFallback := search.EvaluateInbound(cat, "flac", search.EvalOptions{
		Tier:            shares.PermPublic,
		MaxResults:      25,
		ExcludedPhrases: []string{"blocked"},
	})
	if resFallback.Total() != 25 {
		t.Fatalf("heavy-exclusion Total = %d, want 25", resFallback.Total())
	}
	for _, it := range resFallback.Public {
		if strings.Contains(strings.ToLower(it.VirtPath), "blocked") {
			t.Fatalf("leaked excluded entry: %q", it.VirtPath)
		}
	}

	// Medium-card branch (limit < card <= 4*limit) with heavy exclusion triggers sorted refill cleanly.
	resMedium := search.EvaluateInbound(cat, "flac", search.EvalOptions{
		Tier:            shares.PermPublic,
		MaxResults:      350,
		ExcludedPhrases: []string{"blocked"},
	})
	if resMedium.Total() != 60 {
		t.Fatalf("medium-card heavy-exclusion Total = %d, want 60", resMedium.Total())
	}
	for _, it := range resMedium.Public {
		if strings.Contains(strings.ToLower(it.VirtPath), "blocked") {
			t.Fatalf("leaked excluded entry in medium branch: %q", it.VirtPath)
		}
	}
}

func BenchmarkOutboundSession_50kRankBuddy(b *testing.B) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("artist-042 flac", search.ModeGlobal)
	if err != nil {
		b.Fatal(err)
	}
	const peersCount = 2500
	filesTemplate := make([]search.ResponseFile, 20)
	for f := range filesTemplate {
		ext := "flac"
		bd := uint8(16)
		br := uint32(0)
		if f >= 16 {
			ext = "mp3"
			bd = 0
			br = 320
		}
		filesTemplate[f] = search.ResponseFile{
			VirtPath:   fmt.Sprintf(`Music\Artist-042 [2024]\%02d - Track.%s`, f+1, ext),
			Size:       uint64(25_000_000 + f),
			BitDepth:   bd,
			Bitrate:    br,
			SampleRate: 44100,
		}
	}
	for p := range peersCount {
		sess.AddResponse(search.PeerResponse{
			Username:      fmt.Sprintf("peer-%04d", p),
			Country:       "JP",
			UploadSpeed:   uint32(500_000 + p*200),
			QueueLen:      uint32(p % 10),
			SlotAvailable: p%2 == 0,
			Files:         filesTemplate,
		})
	}
	isBuddy := func(u string) bool { return u == "peer-0042" || u == "peer-1234" }

	b.Run("AddResponse_1000Files", func(b *testing.B) {
		b.ReportAllocs()
		bigBatch := make([]search.ResponseFile, 1000)
		for i := range bigBatch {
			bigBatch[i] = search.ResponseFile{
				VirtPath:   fmt.Sprintf(`Music\Batch-%02d\%02d.flac`, i/20, i%20),
				Size:       30_000_000,
				BitDepth:   16,
				SampleRate: 44100,
			}
		}
		for i := 0; b.Loop(); i++ {
			sess2, _ := mgr.StartSession("q", search.ModeGlobal)
			sess2.AddResponse(search.PeerResponse{
				Username:      fmt.Sprintf("u-%d", i),
				UploadSpeed:   1_000_000,
				SlotAvailable: true,
				Files:         bigBatch,
			})
			mgr.Remove(sess2.ID)
		}
	})

	b.Run("GroupedTop30_SortRankBuddy", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			res := sess.QueryGroupedResults(search.QueryParams{
				Sort:    search.SortRank,
				Limit:   30,
				IsBuddy: isBuddy,
			})
			if len(res.Users) != 30 {
				b.Fatalf("len=%d", len(res.Users))
			}
		}
	})

	b.Run("FlatTop100_SortRankBuddy", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			res := sess.QueryResults(search.QueryParams{
				Sort:    search.SortRank,
				Limit:   100,
				IsBuddy: isBuddy,
			})
			if len(res.Items) != 100 {
				b.Fatalf("len=%d", len(res.Items))
			}
		}
	})
}

func TestSessionDeduplicatesHitsAndUpdatesInPlace(t *testing.T) {
	mgr := search.NewManager()
	sess, prev, err := mgr.EnsureWishlistSession("wishlist-w1", "overtkill genestealer")
	if err != nil || prev != 0 {
		t.Fatalf("EnsureWishlistSession err=%v prev=%d", err, prev)
	}

	firstAdded := sess.AddResponse(search.PeerResponse{
		Username:      "delightful",
		Country:       "NL",
		UploadSpeed:   1_000_000,
		QueueLen:      5,
		SlotAvailable: false,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_000, Bitrate: 320, Duration: 253, IsPrivate: true},
			{VirtPath: `Music\DEL 04 alt\A2.mp3`, Size: 7_000_000, Bitrate: 320, Duration: 253},
		},
	})
	if firstAdded != 2 || sess.HitCount() != 2 {
		t.Fatalf("firstAdded=%d HitCount=%d, want 2/2", firstAdded, sess.HitCount())
	}
	revAfterFirst := sess.Summary().Revision

	// Exact repeat on a subsequent wishlist tick: no new hits and no spurious revision bump.
	dupAdded := sess.AddResponse(search.PeerResponse{
		Username:      "delightful",
		Country:       "NL",
		UploadSpeed:   1_000_000,
		QueueLen:      5,
		SlotAvailable: false,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_000, Bitrate: 320, Duration: 253, IsPrivate: true},
		},
	})
	if dupAdded != 0 || sess.HitCount() != 2 {
		t.Fatalf("dupAdded=%d HitCount=%d, want 0/2", dupAdded, sess.HitCount())
	}
	if gotRev := sess.Summary().Revision; gotRev != revAfterFirst {
		t.Fatalf("Revision bumped on identical duplicate: got %d want %d", gotRev, revAfterFirst)
	}

	// Same path from a different peer stays distinct; updated peer/file state mutates existing hit in place.
	secondPeerAdded := sess.AddResponse(search.PeerResponse{
		Username:      "judge_dance",
		UploadSpeed:   2_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_000, Bitrate: 320},
		},
	})
	if secondPeerAdded != 1 || sess.HitCount() != 3 {
		t.Fatalf("secondPeerAdded=%d HitCount=%d, want 1/3", secondPeerAdded, sess.HitCount())
	}

	updateAdded := sess.AddResponse(search.PeerResponse{
		Username:      "delightful",
		UploadSpeed:   1_500_000,
		QueueLen:      0,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\DEL 04\A2.mp3`, Size: 7_000_001, Bitrate: 320, Duration: 253, IsPrivate: false},
		},
	})
	if updateAdded != 0 || sess.HitCount() != 3 {
		t.Fatalf("updateAdded=%d HitCount=%d, want 0/3", updateAdded, sess.HitCount())
	}

	grouped := sess.QueryGroupedResults(search.QueryParams{Sort: search.SortUser, Limit: 10})
	if grouped.TotalHits != 3 || grouped.TotalUsers != 2 || grouped.TotalFolders != 3 {
		t.Fatalf("grouped totals mismatch: %+v", grouped)
	}
	delightful := grouped.Users[0]
	if delightful.Username != "delightful" || !delightful.SlotAvailable || delightful.UploadSpeed != 1_500_000 {
		t.Fatalf("expected updated peer state on delightful, got %+v", delightful)
	}
	for _, fg := range delightful.Folders {
		if fg.Dir == `Music\DEL 04` {
			if len(fg.Files) != 1 || fg.Files[0].Size != 7_000_001 || fg.Files[0].IsPrivate {
				t.Fatalf("expected updated non-duplicate file in DEL 04, got %+v", fg.Files)
			}
		}
	}
}
