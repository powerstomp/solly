package browse_test

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"sync"
	"testing"

	"github.com/powerstomp/sovlseek/internal/browse"
	"github.com/powerstomp/sovlseek/internal/shares"
)

func TestParseSharedFileListAndTreeOps(t *testing.T) {
	pub := []shares.FolderFiles{
		{
			Path: `Music\Miles Davis`,
			Files: []shares.FileEntry{
				{
					VirtPath: `Music\Miles Davis\02 - Freddie.mp3`,
					Size:     8_000_000,
					Duration: 300,
					Bitrate:  320,
					Flags:    shares.FlagVBR,
				},
				{
					VirtPath:   `Music\Miles Davis\01 - So What.flac`,
					Size:       45_000_000,
					Duration:   562,
					SampleRate: 96000,
					BitDepth:   24,
					Flags:      shares.FlagLossless,
				},
			},
		},
		{
			Path:  `Music`,
			Files: nil,
		},
	}
	priv := []shares.FolderFiles{
		{
			Path: `Secrets\Live`,
			Files: []shares.FileEntry{
				{
					VirtPath: `Secrets\Live\bootleg.ogg`,
					Size:     12_000_000,
					Duration: 420,
					Bitrate:  192,
				},
			},
		},
	}

	blob, err := shares.PackBrowseResponse(pub, priv)
	if err != nil {
		t.Fatalf("PackBrowseResponse: %v", err)
	}

	tree, err := browse.ParseSharedFileList("milesfan", blob)
	if err != nil {
		t.Fatalf("ParseSharedFileList: %v", err)
	}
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

func TestParseSharedFileListMalformedAndBombGuard(t *testing.T) {
	// Invalid zlib.
	if _, err := browse.ParseSharedFileList("u", []byte("not-zlib")); err == nil {
		t.Fatal("expected error for invalid zlib")
	}

	// Huge folder count claiming more bytes than present -> ErrMalformed.
	var bad [8]byte
	binary.LittleEndian.PutUint32(bad[0:4], 1_000_000)
	binary.LittleEndian.PutUint32(bad[4:8], 0)
	if _, err := browse.ParseSharedFileListUncompressed("u", bad[:]); !errors.Is(err, browse.ErrMalformed) {
		t.Fatalf("expected ErrMalformed, got %v", err)
	}

	// 128 MiB decompression bomb guard: stream 129 MiB of zeros compressed with zlib.
	var compressed bytes.Buffer
	zw, err := zlib.NewWriterLevel(&compressed, zlib.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20) // 1 MiB zeros
	for range 129 {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := browse.ParseSharedFileList("attacker", compressed.Bytes()); !errors.Is(err, browse.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
}

func TestParseSharedFileListNSLargeSizeQuirk(t *testing.T) {
	// Soulseek NS encodes >2 GiB (<= 4 GiB) files with 0xFFFFFFFF in the high 4 bytes.
	const wantSize uint32 = 3_000_000_000 // ~2.79 GiB
	var raw []byte
	raw = binary.LittleEndian.AppendUint32(raw, 1) // 1 public folder
	raw = shares.AppendPackedString(raw, `Movies`)
	raw = binary.LittleEndian.AppendUint32(raw, 1) // 1 file
	raw = append(raw, 1)                           // code
	raw = shares.AppendPackedString(raw, `movie.mkv`)
	raw = binary.LittleEndian.AppendUint32(raw, wantSize)
	raw = binary.LittleEndian.AppendUint32(raw, 0xffffffff)
	raw = binary.LittleEndian.AppendUint32(raw, 0) // obsolete ext
	raw = binary.LittleEndian.AppendUint32(raw, 0) // num attrs

	tree, err := browse.ParseSharedFileListUncompressed("nspeer", raw)
	if err != nil {
		t.Fatalf("ParseSharedFileListUncompressed: %v", err)
	}
	if len(tree.Folders) != 1 || len(tree.Folders[0].Files) != 1 {
		t.Fatalf("unexpected tree: %+v", tree)
	}
	if got := tree.Folders[0].Files[0].Size; got != uint64(wantSize) {
		t.Fatalf("Size = %d, want %d", got, wantSize)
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
