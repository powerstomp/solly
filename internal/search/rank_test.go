package search_test

import (
	"testing"

	"github.com/powerstomp/solly/internal/search"
)

func TestSearchRankPriorityAndLogCompanion(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("koi no yokan", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	// User 1: 24-bit FLAC without log (fast, free slot)
	sess.AddResponse(search.PeerResponse{
		Username:      "hires_nolog",
		UploadSpeed:   2_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Koi No Yokan\01.flac`, Size: 90_000_000, BitDepth: 24, SampleRate: 96000},
		},
	})
	// User 2: 16-bit FLAC WITH .log + queued
	sess.AddResponse(search.PeerResponse{
		Username:      "cd_log_queued",
		UploadSpeed:   500_000,
		QueueLen:      3,
		SlotAvailable: false,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Koi No Yokan\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\Koi No Yokan\rip.log`, Size: 4_000},
		},
	})
	// User 3: 16-bit FLAC without .log (free slot)
	sess.AddResponse(search.PeerResponse{
		Username:      "cd_nolog_free",
		UploadSpeed:   1_500_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Koi No Yokan\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
		},
	})
	// User 4: MP3 320 WITH .log (free slot, ultra fast)
	sess.AddResponse(search.PeerResponse{
		Username:      "mp3_log",
		UploadSpeed:   9_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Koi No Yokan\01.mp3`, Size: 9_000_000, Bitrate: 320},
			{VirtPath: `Music\Koi No Yokan\rip.log`, Size: 3_000},
		},
	})

	// Default rank: format:flac|lossless, bitdepth:16, log, slot, speed
	// Also filter to Exts: ["flac"] to verify HasLog still detects rip.log before filtering!
	res := sess.QueryGroupedResults(search.QueryParams{
		Sort:  search.SortRank,
		Exts:  []string{"flac"},
		Limit: 10,
	})
	if len(res.Users) != 3 {
		t.Fatalf("got %d users, want 3 FLAC peers: %+v", len(res.Users), res.Users)
	}
	wantOrder := []string{"cd_log_queued", "cd_nolog_free", "hires_nolog"}
	for i, want := range wantOrder {
		if res.Users[i].Username != want {
			t.Fatalf("rank[%d] = %q, want %q (all: %+v)", i, res.Users[i].Username, want, res.Users)
		}
	}
	if !res.Users[0].Folders[0].HasLog || res.Users[0].Folders[0].Ext != "flac" {
		t.Fatalf("expected HasLog=true and Ext=flac on top folder: %+v", res.Users[0].Folders[0])
	}
	if res.Users[1].Folders[0].HasLog {
		t.Fatalf("expected HasLog=false on cd_nolog_free")
	}

	// Hard filter RequireExts: ["log"] with no Ext filter keeps mp3_log & cd_log_queued only.
	logOnly := sess.QueryGroupedResults(search.QueryParams{
		Sort:        search.SortRank,
		RequireExts: []string{"log"},
		Limit:       10,
	})
	if len(logOnly.Users) != 2 {
		t.Fatalf("log-only got %d users, want 2", len(logOnly.Users))
	}
	// FLAC + .log still beats MP3 + .log!
	if logOnly.Users[0].Username != "cd_log_queued" || logOnly.Users[1].Username != "mp3_log" {
		t.Fatalf("unexpected log-only ranking: %+v", logOnly.Users)
	}
}

func TestSearchRankCustomOpusAndOrderSwap(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("test", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	sess.AddResponse(search.PeerResponse{
		Username:      "opus_peer",
		UploadSpeed:   300_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Album\01.opus`, Size: 4_000_000, Bitrate: 160},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "flac24_log",
		UploadSpeed:   900_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Album\01.flac`, Size: 50_000_000, BitDepth: 24, SampleRate: 96000},
			{VirtPath: `Album\01.log`, Size: 2_000},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "flac16_nolog",
		UploadSpeed:   900_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Album\01.flac`, Size: 25_000_000, BitDepth: 16, SampleRate: 44100},
		},
	})

	// Put log above bitdepth:16 -> flac24_log beats flac16_nolog.
	swapRes := sess.QueryGroupedResults(search.QueryParams{
		Sort:  search.SortRank,
		Rank:  "format:flac,log,bitdepth:16,slot,speed",
		Limit: 10,
	})
	if len(swapRes.Users) != 3 || swapRes.Users[0].Username != "flac24_log" || swapRes.Users[1].Username != "flac16_nolog" {
		t.Fatalf("unexpected swapped rank order: %+v", swapRes.Users)
	}

	// Custom format preference: opus first! Verify flat mode respects SortRank too.
	opusFlat := sess.QueryResults(search.QueryParams{
		Sort:  search.SortRank,
		Rank:  "format:opus|flac,slot,speed",
		Dir:   search.OrderAsc, // SortRank ignores dir and stays best-first
		Limit: 10,
	})
	if len(opusFlat.Items) == 0 || opusFlat.Items[0].Ext != "opus" {
		t.Fatalf("expected opus first in flat custom rank, got: %+v", opusFlat.Items)
	}
}

func TestSearchUserBestFolderFollowsRank(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("album", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	// One user sharing BOTH 24-bit (no log) and 16-bit (with log).
	sess.AddResponse(search.PeerResponse{
		Username:      "collector",
		UploadSpeed:   500_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `HiRes\Album\01.flac`, Size: 80_000_000, BitDepth: 24, SampleRate: 96000},
			{VirtPath: `CD\Album\01.flac`, Size: 25_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `CD\Album\eac.log`, Size: 4_000},
		},
	})

	res := sess.QueryGroupedResults(search.QueryParams{
		Sort:  search.SortRank,
		Limit: 10,
	})
	if len(res.Users) != 1 || len(res.Users[0].Folders) != 2 {
		t.Fatalf("unexpected groups: %+v", res.Users)
	}
	// Top folder for collector should be the 16-bit CD rip with .log, and user summary mirrors it.
	if res.Users[0].Folders[0].Dir != `CD\Album` || res.Users[0].BitDepth != 16 {
		t.Fatalf("expected CD\\Album (16b) first, got top folder %q, user bit_depth=%d",
			res.Users[0].Folders[0].Dir, res.Users[0].BitDepth)
	}
}

func TestSearchRankBuddyRuleAndMixedFormats(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("album", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	// Stranger is faster with identical 16-bit FLAC + .log.
	sess.AddResponse(search.PeerResponse{
		Username:      "stranger_fast",
		UploadSpeed:   5_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\LP\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\LP\rip.log`, Size: 4_000},
		},
	})
	// Buddy is slower, mixed FLAC + MP3 in same folder.
	sess.AddResponse(search.PeerResponse{
		Username:      "my_buddy",
		UploadSpeed:   500_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\LP\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\LP\01.mp3`, Size: 8_000_000, Bitrate: 320},
			{VirtPath: `Music\LP\rip.log`, Size: 4_000},
		},
	})

	res := sess.QueryGroupedResults(search.QueryParams{
		Sort:    search.SortRank,
		Limit:   10,
		IsBuddy: func(u string) bool { return u == "my_buddy" },
	})
	if len(res.Users) != 2 || res.Users[0].Username != "my_buddy" || !res.Users[0].IsBuddy {
		t.Fatalf("expected my_buddy ranked first under DefaultRankSpec: %+v", res.Users)
	}
	if !res.Users[0].Folders[0].HasMixedFormats {
		t.Fatalf("expected HasMixedFormats=true on mixed FLAC+MP3 folder")
	}
	if res.Users[1].IsBuddy || res.Users[1].Folders[0].HasMixedFormats {
		t.Fatalf("unexpected buddy/mixed flags on stranger_fast: %+v", res.Users[1])
	}

	// Disabling buddy from rank spec lets faster speed win.
	noBuddyRank := sess.QueryGroupedResults(search.QueryParams{
		Sort:    search.SortRank,
		Rank:    "format:flac|lossless,bitdepth:16,log,slot,speed",
		Limit:   10,
		IsBuddy: func(u string) bool { return u == "my_buddy" },
	})
	if noBuddyRank.Users[0].Username != "stranger_fast" {
		t.Fatalf("expected stranger_fast first when buddy rule omitted, got %+v", noBuddyRank.Users)
	}
}

func TestSearchLossyBitrateBeatsSpeedAndCutoffHighlights(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("track", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	// Fast 128 kbps MP3 peer vs slightly slower 320 kbps MP3 peer vs 16-bit FLAC peer.
	sess.AddResponse(search.PeerResponse{
		Username:      "mp3_128_fast",
		UploadSpeed:   900_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Singles\01.mp3`, Size: 4_000_000, Bitrate: 128},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "mp3_320_slower",
		UploadSpeed:   500_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Singles\01.mp3`, Size: 9_000_000, Bitrate: 320},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "flac16_free",
		UploadSpeed:   400_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Album\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Album\01.mp3`, Size: 8_000_000, Bitrate: 320},
		},
	})

	// Under DefaultRankSpec, flac16_free > mp3_320_slower > mp3_128_fast (320 beats 128 before speed).
	res := sess.QueryGroupedResults(search.QueryParams{
		Sort:       search.SortRank,
		RankCutoff: 1,
		Limit:      10,
	})
	if len(res.Users) != 3 {
		t.Fatalf("got %d users, want 3", len(res.Users))
	}
	want := []string{"flac16_free", "mp3_320_slower", "mp3_128_fast"}
	for i, w := range want {
		if res.Users[i].Username != w {
			t.Fatalf("rank[%d] = %q, want %q", i, res.Users[i].Username, w)
		}
	}
	if !res.Users[0].IsPreferred || !res.Users[0].Folders[0].IsPreferred {
		t.Fatalf("expected flac16_free marked IsPreferred at cutoff=1")
	}
	if res.Users[1].IsPreferred || res.Users[2].IsPreferred {
		t.Fatalf("expected mp3 peers not marked IsPreferred at cutoff=1")
	}
	if pref := sess.PreferredMatchCount(search.DefaultRankSpec, 1, nil); pref != 1 {
		t.Fatalf("PreferredMatchCount = %d, want 1", pref)
	}

	// Filtering to Exts=["flac"] clears HasMixedFormats because only FLAC matched the filter.
	flacOnly := sess.QueryGroupedResults(search.QueryParams{
		Sort:       search.SortRank,
		Exts:       []string{"flac"},
		RankCutoff: 2,
		Limit:      10,
	})
	if len(flacOnly.Users) != 1 || flacOnly.Users[0].Folders[0].HasMixedFormats {
		t.Fatalf("expected HasMixedFormats=false when filtered to flac only: %+v", flacOnly.Users)
	}
	if !flacOnly.Users[0].IsPreferred {
		t.Fatalf("expected 16-bit FLAC to pass cutoff=2 (format + bitdepth:16)")
	}
	if prefOff := sess.PreferredMatchCount(search.DefaultRankSpec, 0, nil); prefOff != 0 {
		t.Fatalf("expected PreferredMatchCount=0 when cutoff=0, got %d", prefOff)
	}
}

func TestSearchIgnoresNonRipLogsForHasLog(t *testing.T) {
	mgr := search.NewManager()
	sess, err := mgr.StartSession("dreaming", search.ModeGlobal)
	if err != nil {
		t.Fatal(err)
	}

	sess.AddResponse(search.PeerResponse{
		Username:      "fake_log_fast",
		UploadSpeed:   5_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Dreaming\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\Dreaming\audiochecker.log`, Size: 800},
			{VirtPath: `Music\Dreaming\foo_dr.log`, Size: 1200},
		},
	})
	sess.AddResponse(search.PeerResponse{
		Username:      "real_log_slower",
		UploadSpeed:   1_000_000,
		SlotAvailable: true,
		Files: []search.ResponseFile{
			{VirtPath: `Music\Dreaming\01.flac`, Size: 30_000_000, BitDepth: 16, SampleRate: 44100},
			{VirtPath: `Music\Dreaming\Dreaming.log`, Size: 4_000},
		},
	})

	res := sess.QueryGroupedResults(search.QueryParams{
		Sort:  search.SortRank,
		Limit: 10,
	})
	if len(res.Users) != 2 {
		t.Fatalf("got %d users, want 2", len(res.Users))
	}
	if res.Users[0].Username != "real_log_slower" || !res.Users[0].Folders[0].HasLog {
		t.Fatalf("expected real_log_slower (Dreaming.log) ranked first with HasLog=true, got %+v", res.Users[0])
	}
	if res.Users[1].Username != "fake_log_fast" || res.Users[1].Folders[0].HasLog {
		t.Fatalf("expected fake_log_fast with HasLog=false, got %+v", res.Users[1])
	}
}
