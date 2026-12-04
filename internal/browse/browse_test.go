package browse_test

import (
	"sync"
	"testing"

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
