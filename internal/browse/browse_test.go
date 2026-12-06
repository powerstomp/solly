package browse_test

import (
	"sync"
	"testing"
	"time"

	"github.com/powerstomp/sovlseek/internal/browse"
)

func TestBrowseTreeOpsAndSearch(t *testing.T) {
	tree := browse.NewTree("milesfan", []browse.Folder{
		{
			Path: `Music\Miles Davis`,
			Files: []browse.RemoteFile{
				{
					Name:     "02 - Freddie.mp3",
					Ext:      "mp3",
					Size:     8_000_000,
					Duration: 300,
					Bitrate:  320,
					IsVBR:    true,
				},
				{
					Name:       "01 - So What.flac",
					Ext:        "flac",
					Size:       45_000_000,
					Duration:   562,
					SampleRate: 96000,
					BitDepth:   24,
				},
			},
		},
		{
			Path:  `Music`,
			Files: nil,
		},
		{
			Path:      `Secrets\Live`,
			IsPrivate: true,
			Files: []browse.RemoteFile{
				{
					Name:     "bootleg.ogg",
					Ext:      "ogg",
					Size:     12_000_000,
					Duration: 420,
					Bitrate:  192,
				},
			},
		},
	})

	if tree.Username != "milesfan" {
		t.Fatalf("Username = %q", tree.Username)
	}

	stats := tree.Stats()
	if stats.NumFolders != 3 || stats.NumPublicFolders != 2 || stats.NumPrivateFolders != 1 || stats.NumFiles != 3 {
		t.Fatalf("unexpected Stats: %+v", stats)
	}
	if stats.TotalSize != 65_000_000 {
		t.Fatalf("TotalSize = %d, want 65000000", stats.TotalSize)
	}

	// Verify folder and file sorting + attributes.
	f, ok := tree.GetFolder(`Music\Miles Davis`)
	if !ok || len(f.Files) != 2 {
		t.Fatalf("GetFolder failed: ok=%v len=%d", ok, len(f.Files))
	}
	if f.Files[0].Name != "01 - So What.flac" || f.Files[0].Ext != "flac" || f.Files[0].SampleRate != 96000 || f.Files[0].BitDepth != 24 {
		t.Fatalf("unexpected first file: %+v", f.Files[0])
	}
	if f.Files[1].Name != "02 - Freddie.mp3" || f.Files[1].Ext != "mp3" || f.Files[1].Bitrate != 320 || !f.Files[1].IsVBR {
		t.Fatalf("unexpected second file: %+v", f.Files[1])
	}

	// DirectChildren at root and nested levels.
	roots, rootFiles := tree.DirectChildren("")
	if len(roots) != 2 || roots[0] != "Music" || roots[1] != "Secrets" || len(rootFiles) != 0 {
		t.Fatalf("DirectChildren('') = (%v, %v)", roots, rootFiles)
	}
	sub, files := tree.DirectChildren("Music")
	if len(sub) != 1 || sub[0] != `Music\Miles Davis` || len(files) != 0 {
		t.Fatalf("DirectChildren('Music') = (%v, %v)", sub, files)
	}

	// Recursive vs non-recursive ListFolders.
	if got := tree.ListFolders("Music", false); len(got) != 1 {
		t.Fatalf("ListFolders non-recursive = %d, want 1", len(got))
	}
	if got := tree.ListFolders("Music", true); len(got) != 2 {
		t.Fatalf("ListFolders recursive = %d, want 2", len(got))
	}

	// Tree.Search with includes, -excludes, and *suffix.
	matches := tree.Search("miles *lac -freddie", 10)
	if len(matches) != 1 || matches[0].File.Name != "01 - So What.flac" {
		t.Fatalf("Search unexpected: %+v", matches)
	}

	privMatches := tree.Search("bootleg", 10)
	if len(privMatches) != 1 || !privMatches[0].IsPrivate {
		t.Fatalf("private Search unexpected: %+v", privMatches)
	}
}

func TestBrowseManagerConcurrent(t *testing.T) {
	mgr := browse.NewManager()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			user := string(rune('a' + n))
			mgr.Set(browse.NewTree(user, []browse.Folder{{Path: "Music"}}))
			_, _ = mgr.Get(user)
			_ = mgr.ListUsers()
		}(i)
	}
	wg.Wait()

	if users := mgr.ListUsers(); len(users) != 8 {
		t.Fatalf("ListUsers len = %d, want 8", len(users))
	}
	if !mgr.Remove("a") || mgr.Remove("a") {
		t.Fatal("Remove behavior unexpected")
	}
}

func TestBrowseManagerLRUBudgetAndIdleTTL(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	mgr := browse.NewManagerWithConfig(browse.ManagerConfig{
		MaxTrees: 2,
		MaxBytes: 1024,
		IdleTTL:  10 * time.Minute,
		Now:      func() time.Time { return now },
	})

	t1 := browse.NewTree("alice", []browse.Folder{{
		Path:  `Music\Album1`,
		Files: []browse.RemoteFile{{Name: "01.flac", Ext: "flac", Size: 100}},
	}})
	t2 := browse.NewTree("bob", []browse.Folder{{
		Path:  `Music\Album2`,
		Files: []browse.RemoteFile{{Name: "02.flac", Ext: "flac", Size: 100}},
	}})
	t3 := browse.NewTree("carol", []browse.Folder{{
		Path:  `Music\Album3`,
		Files: []browse.RemoteFile{{Name: "03.flac", Ext: "flac", Size: 100}},
	}})

	mgr.Set(t1)
	now = now.Add(time.Minute)
	mgr.Set(t2)

	// Touch alice so bob becomes the least-recently-used tree.
	now = now.Add(time.Minute)
	if got, ok := mgr.Get("alice"); !ok || got != t1 {
		t.Fatalf("expected alice cached, got ok=%v", ok)
	}

	// Inserting carol must evict bob (LRU) while keeping alice and carol.
	now = now.Add(time.Minute)
	mgr.Set(t3)
	if _, ok := mgr.Get("bob"); ok {
		t.Fatal("expected bob evicted by LRU MaxTrees")
	}
	if _, ok := mgr.Get("alice"); !ok {
		t.Fatal("expected alice retained after LRU touch")
	}

	// Advancing past IdleTTL expires entries on read/prune.
	now = now.Add(11 * time.Minute)
	if removed := mgr.PruneExpired(); removed != 2 {
		t.Fatalf("PruneExpired = %d, want 2", removed)
	}
	if len(mgr.ListCached()) != 0 {
		t.Fatalf("expected empty cache after TTL expiry")
	}

	// Inserting one tree larger than MaxBytes still keeps that 1 active tree instead of self-evicting.
	if t1.ApproxBytes() <= 1024 {
		// Create a multi-file tree exceeding MaxBytes=1024.
		var many []browse.RemoteFile
		for i := range 64 {
			many = append(many, browse.RemoteFile{Name: string(rune('a'+i%26)) + "-track-name-padding.flac", Ext: "flac", Size: 100})
		}
		big := browse.NewTree("giant", []browse.Folder{{Path: `Music\Big`, Files: many}})
		if big.ApproxBytes() <= 1024 {
			t.Fatalf("expected big.ApproxBytes() > 1024, got %d", big.ApproxBytes())
		}
		mgr.Set(big)
		if _, ok := mgr.Get("giant"); !ok {
			t.Fatal("expected active oversized single tree to remain cached until idle or replaced")
		}
	}
}
