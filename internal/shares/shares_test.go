package shares_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/powerstomp/sovlseek/internal/shares"
)

type memCache struct {
	mu       sync.Mutex
	items    map[string]shares.CachedMetadata
	puts     int
	bulkLoad bool
}

func newMemCache(bulk bool) *memCache {
	return &memCache{
		items:    make(map[string]shares.CachedMetadata),
		bulkLoad: bulk,
	}
}

func (c *memCache) GetMetadata(_ context.Context, realPath string) (shares.CachedMetadata, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.items[realPath]
	return m, ok, nil
}

func (c *memCache) PutMetadataBatch(_ context.Context, items []shares.CachedMetadata) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.puts += len(items)
	for _, it := range items {
		c.items[it.RealPath] = it
	}
	return nil
}

type bulkMemCache struct {
	*memCache
}

func (c *bulkMemCache) LoadAllMetadata(_ context.Context) (map[string]shares.CachedMetadata, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]shares.CachedMetadata, len(c.items))
	maps.Copy(out, c.items)
	return out, nil
}

type mockParser struct {
	mu    sync.Mutex
	calls map[string]int
	meta  map[string]shares.AudioMeta
}

func newMockParser() *mockParser {
	return &mockParser{
		calls: make(map[string]int),
		meta:  make(map[string]shares.AudioMeta),
	}
}

func (p *mockParser) ParseAudio(path string) (shares.AudioMeta, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[path]++
	if m, ok := p.meta[path]; ok {
		return m, nil
	}
	return shares.AudioMeta{}, errors.New("unsupported format")
}

func (p *mockParser) totalCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for _, n := range p.calls {
		total += n
	}
	return total
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestTokenizeParity(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"   \t\n ", nil},
		{
			`Music\Miles Davis\01 - So What (Live) [1959].flac`,
			[]string{"music", "miles", "davis", "01", "so", "what", "live", "1959", "flac"},
		},
		{
			`don't a:::b;c+d – — … ’ “ ” 「テスト」`,
			[]string{"don", "t", "a", "b", "c", "d", "テスト"},
		},
		{
			`Artist@@BACKSLASH@@Name\Track.mp3`,
			[]string{"artist", "backslash", "name", "track", "mp3"},
		},
	}

	for _, tc := range cases {
		got := shares.Tokenize(tc.in)
		if !slices.Equal(got, tc.want) {
			t.Errorf("Tokenize(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeVirtualName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "Shared"},
		{`  "foo" `, "foo"},
		{`a/b\c`, "a_b_c"},
		{".", "_"},
		{"..", "__"},
		{"Music", "Music"},
	}
	for _, tc := range cases {
		if got := shares.NormalizeVirtualName(tc.in); got != tc.want {
			t.Errorf("NormalizeVirtualName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestScannerCacheHitMissAndBrowseAndResolve(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "public")
	budDir := filepath.Join(tmp, "buddy")

	flacPath := filepath.Join(pubDir, "Miles Davis", "01 - So What.flac")
	mp3Path := filepath.Join(pubDir, "Miles Davis", "02 - Freddie Freeloader.mp3")
	txtPath := filepath.Join(pubDir, "notes.txt")
	emptySubdir := filepath.Join(pubDir, "EmptyFolder")
	budFlacPath := filepath.Join(budDir, "Rare", "Bootleg.flac")

	// Files that should be ignored by default filters.
	writeTestFile(t, filepath.Join(pubDir, ".hidden_file"), []byte("hidden"))
	writeTestFile(t, filepath.Join(pubDir, ".hidden_dir", "secret.mp3"), []byte("hidden"))
	writeTestFile(t, filepath.Join(pubDir, "Thumbs.db"), []byte("thumbs"))
	writeTestFile(t, filepath.Join(pubDir, "desktop.ini"), []byte("ini"))

	writeTestFile(t, flacPath, make([]byte, 200))
	writeTestFile(t, mp3Path, make([]byte, 300))
	writeTestFile(t, txtPath, []byte("liner notes"))
	if err := os.MkdirAll(emptySubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, budFlacPath, make([]byte, 400))

	parser := newMockParser()
	parser.meta[flacPath] = shares.AudioMeta{
		Duration:   562,
		SampleRate: 96000,
		BitDepth:   24,
		Flags:      shares.FlagLossless,
	}
	parser.meta[mp3Path] = shares.AudioMeta{
		Duration: 589,
		Bitrate:  320,
		Flags:    shares.FlagVBR,
	}
	parser.meta[budFlacPath] = shares.AudioMeta{
		Duration:   410,
		SampleRate: 44100,
		BitDepth:   16,
		Flags:      shares.FlagLossless,
	}

	cache := &bulkMemCache{memCache: newMemCache(true)}
	scanner := shares.NewScanner(cache, parser)
	store := shares.NewStore()

	opts := shares.ScanOptions{
		Roots: []shares.ShareRoot{
			{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic},
			{VirtualName: "Secrets", RealPath: budDir, Tier: shares.PermBuddy},
			{VirtualName: "Music", RealPath: filepath.Join(tmp, "dupname"), Tier: shares.PermPublic},
			{VirtualName: "Nested", RealPath: filepath.Join(pubDir, "Miles Davis"), Tier: shares.PermPublic},
			{VirtualName: "Missing", RealPath: filepath.Join(tmp, "does-not-exist"), Tier: shares.PermPublic},
			{VirtualName: "FileNotDir", RealPath: txtPath, Tier: shares.PermPublic},
		},
		RevealBuddyShares: true,
	}

	ctx := context.Background()
	cat1, err := scanner.RescanAndSwap(ctx, store, opts)
	if err != nil {
		t.Fatalf("first scan failed: %v", err)
	}

	if store.Current() != cat1 {
		t.Fatal("store.Current() did not return swapped catalog")
	}
	if len(cat1.Files) != 4 {
		t.Fatalf("len(Files) = %d, want 4", len(cat1.Files))
	}
	if got := parser.totalCalls(); got != 4 {
		t.Fatalf("parser calls on cold scan = %d, want 4", got)
	}
	if cache.puts != 4 {
		t.Fatalf("cache puts on cold scan = %d, want 4", cache.puts)
	}

	// Verify Stats with revealBuddy=false vs true.
	pubFolders, pubFiles := cat1.Stats(false)
	if pubFolders != 3 || pubFiles != 3 { // Music, Music\EmptyFolder, Music\Miles Davis
		t.Fatalf("Stats(false) = (%d, %d), want (3, 3)", pubFolders, pubFiles)
	}
	allFolders, allFiles := cat1.Stats(true)
	if allFolders != 5 || allFiles != 4 { // + Secrets, Secrets\Rare
		t.Fatalf("Stats(true) = (%d, %d), want (5, 4)", allFolders, allFiles)
	}

	// Verify Postings and BuddyMask.
	if bm := cat1.Postings["miles"]; bm == nil || bm.GetCardinality() != 2 {
		t.Fatalf("postings['miles'] cardinality = %v, want 2", bm)
	}
	if bm := cat1.Postings["flac"]; bm == nil || bm.GetCardinality() != 2 {
		t.Fatalf("postings['flac'] cardinality = %v, want 2", bm)
	}
	if cat1.BuddyMask == nil || cat1.BuddyMask.GetCardinality() != 1 {
		t.Fatalf("BuddyMask cardinality = %v, want 1", cat1.BuddyMask)
	}

	// Verify ResolveUpload permissions and lowercase fallback.
	if rp, entry, ok := cat1.ResolveUpload(`Music\Miles Davis\01 - So What.flac`, shares.PermPublic); !ok || rp != flacPath || entry.SampleRate != 96000 {
		t.Fatalf("ResolveUpload exact public failed: ok=%v rp=%q entry=%+v", ok, rp, entry)
	}
	if rp, _, ok := cat1.ResolveUpload(`music\miles davis\01 - so what.flac`, shares.PermPublic); !ok || rp != flacPath {
		t.Fatalf("ResolveUpload lowercase fallback failed: ok=%v rp=%q", ok, rp)
	}
	if _, _, ok := cat1.ResolveUpload(`Secrets\Rare\Bootleg.flac`, shares.PermPublic); ok {
		t.Fatal("PermPublic unexpectedly resolved buddy-only file")
	}
	if _, _, ok := cat1.ResolveUpload(`Music\Miles Davis\01 - So What.flac`, shares.PermBanned); ok {
		t.Fatal("PermBanned unexpectedly resolved public file")
	}
	if rp, _, ok := cat1.ResolveUpload(`secrets\rare\bootleg.flac`, shares.PermBuddy); !ok || rp != budFlacPath {
		t.Fatalf("PermBuddy failed to resolve buddy file via lowercase fallback: ok=%v rp=%q", ok, rp)
	}

	// Verify FolderContents and PackFolderContentsResponse.
	if files, ok := cat1.FolderContents(`Music\EmptyFolder`, shares.PermPublic, false); !ok || len(files) != 0 {
		t.Fatalf("FolderContents empty folder = (%d, %v), want (0, true)", len(files), ok)
	}
	if _, ok := cat1.FolderContents(`Secrets\Rare`, shares.PermPublic, false); ok {
		t.Fatal("FolderContents exposed buddy folder to public when revealBuddy=false")
	}
	if files, ok := cat1.FolderContents(`Secrets\Rare`, shares.PermPublic, true); !ok || len(files) != 1 {
		t.Fatalf("FolderContents with revealBuddy=true = (%d, %v), want (1, true)", len(files), ok)
	}
	if _, ok := cat1.FolderContents(`Secrets\Rare`, shares.PermBanned, true); ok {
		t.Fatal("FolderContents exposed folder to banned user")
	}

	packedFC, err := cat1.PackFolderContentsResponse(42, `Music\Miles Davis`, shares.PermPublic, false)
	if err != nil {
		t.Fatalf("PackFolderContentsResponse failed: %v", err)
	}
	verifyFolderContentsBlob(t, packedFC, 42, `Music\Miles Davis`, 2)

	// Verify BrowsePublic and BrowseBuddy zlib payloads.
	pubCount, privCount := verifyBrowseBlob(t, cat1.BrowsePublic)
	if pubCount != 3 || privCount != 2 {
		t.Fatalf("BrowsePublic folders = (%d, %d), want (3, 2)", pubCount, privCount)
	}
	budPubCount, budPrivCount := verifyBrowseBlob(t, cat1.BrowseBuddy)
	if budPubCount != 5 || budPrivCount != 0 {
		t.Fatalf("BrowseBuddy folders = (%d, %d), want (5, 0)", budPubCount, budPrivCount)
	}
	if len(cat1.BrowsePublicFrame) != 8+len(cat1.BrowsePublic) ||
		binary.LittleEndian.Uint32(cat1.BrowsePublicFrame[4:8]) != 5 ||
		!bytes.Equal(cat1.BrowsePublicFrame[8:], cat1.BrowsePublic) {
		t.Fatal("BrowsePublicFrame header/payload mismatch")
	}
	if len(cat1.BrowseBuddyFrame) != 8+len(cat1.BrowseBuddy) ||
		binary.LittleEndian.Uint32(cat1.BrowseBuddyFrame[4:8]) != 5 ||
		!bytes.Equal(cat1.BrowseBuddyFrame[8:], cat1.BrowseBuddy) {
		t.Fatal("BrowseBuddyFrame header/payload mismatch")
	}

	// Second scan with no changes: 0 parser calls, 0 new cache writes.
	cache.puts = 0
	cat2, err := scanner.RescanAndSwap(ctx, store, opts)
	if err != nil {
		t.Fatalf("second scan failed: %v", err)
	}
	if parser.totalCalls() != 4 {
		t.Fatalf("expected 0 new parser calls on warm cache, got total %d", parser.totalCalls())
	}
	if cache.puts != 0 {
		t.Fatalf("expected 0 cache puts on warm scan, got %d", cache.puts)
	}
	if len(cat2.Files) != 4 {
		t.Fatalf("len(cat2.Files) = %d, want 4", len(cat2.Files))
	}

	// Modify one file's mtime & size -> only that file should re-parse.
	newTime := time.Now().Add(2 * time.Minute)
	writeTestFile(t, mp3Path, make([]byte, 350))
	if err := os.Chtimes(mp3Path, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.RescanAndSwap(ctx, store, opts); err != nil {
		t.Fatalf("third scan failed: %v", err)
	}
	if parser.totalCalls() != 5 {
		t.Fatalf("expected exactly 1 re-parse after file modification, got total %d", parser.totalCalls())
	}
	if cache.puts != 1 {
		t.Fatalf("expected 1 cache put after modification, got %d", cache.puts)
	}
}

func TestNonBulkCacheAndNoBuddyShares(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "pub")
	f1 := filepath.Join(pubDir, "track.mp3")
	writeTestFile(t, f1, make([]byte, 150))

	cache := newMemCache(false) // implements MetadataCache only, not MetadataBulkLoader
	parser := newMockParser()
	parser.meta[f1] = shares.AudioMeta{Duration: 120, Bitrate: 192}

	scanner := shares.NewScanner(cache, parser)
	opts := shares.ScanOptions{
		Roots:   []shares.ShareRoot{{RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{}, // disable default filters
	}

	cat, err := scanner.Scan(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if cat.BuddyMask != nil {
		t.Fatal("expected nil BuddyMask when no buddy shares exist")
	}
	if len(cat.Files) != 1 || cat.Files[0].Bitrate != 192 {
		t.Fatalf("unexpected Files: %+v", cat.Files)
	}

	// Second scan hits per-file GetMetadata.
	if _, err := scanner.Scan(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if parser.totalCalls() != 1 {
		t.Fatalf("expected cache hit on second scan, total parser calls = %d", parser.totalCalls())
	}
}

func TestNestedBuddyRootInsidePublicRoot(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	privDir := filepath.Join(pubDir, "vip")
	pubFile := filepath.Join(pubDir, "public.mp3")
	privFile := filepath.Join(privDir, "secret.mp3")
	writeTestFile(t, pubFile, make([]byte, 100))
	writeTestFile(t, privFile, make([]byte, 200))

	scanner := shares.NewScanner(nil, nil)
	cat, err := scanner.Scan(context.Background(), shares.ScanOptions{
		Roots: []shares.ShareRoot{
			{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic},
			{VirtualName: "VIP", RealPath: privDir, Tier: shares.PermBuddy},
		},
		Filters: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, ok := cat.ResolveUpload(`Music\public.mp3`, shares.PermPublic); !ok {
		t.Fatal("expected public file under Music root")
	}
	if _, _, ok := cat.ResolveUpload(`Music\vip\secret.mp3`, shares.PermPublic); ok {
		t.Fatal("buddy subfolder leaked under public Music root")
	}
	if _, _, ok := cat.ResolveUpload(`VIP\secret.mp3`, shares.PermPublic); ok {
		t.Fatal("public user resolved buddy-only VIP file")
	}
	if rp, _, ok := cat.ResolveUpload(`VIP\secret.mp3`, shares.PermBuddy); !ok || rp != privFile {
		t.Fatalf("buddy failed to resolve VIP file: ok=%v rp=%q", ok, rp)
	}
}

func verifyBrowseBlob(t *testing.T, compressed []byte) (pubFolders, privFolders int) {
	t.Helper()
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("zlib reader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("zlib read: %v", err)
	}
	off := 0
	readU32 := func() uint32 {
		v := binary.LittleEndian.Uint32(raw[off : off+4])
		off += 4
		return v
	}
	skipStr := func() {
		n := int(readU32())
		off += n
	}
	skipFolder := func() {
		skipStr()
		nf := int(readU32())
		for range nf {
			off++ // code
			skipStr()
			off += 8 // size
			skipStr()
			na := int(readU32())
			off += na * 8
		}
	}

	pub := int(readU32())
	for range pub {
		skipFolder()
	}
	_ = readU32() // unknown
	priv := int(readU32())
	for range priv {
		skipFolder()
	}
	if off != len(raw) {
		t.Fatalf("unconsumed bytes in browse blob: off=%d len=%d", off, len(raw))
	}
	return pub, priv
}

func verifyFolderContentsBlob(t *testing.T, compressed []byte, wantToken uint32, wantFolder string, wantFiles int) {
	t.Helper()
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("zlib reader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("zlib read: %v", err)
	}
	off := 0
	readU32 := func() uint32 {
		v := binary.LittleEndian.Uint32(raw[off : off+4])
		off += 4
		return v
	}
	readStr := func() string {
		n := int(readU32())
		s := string(raw[off : off+n])
		off += n
		return s
	}

	tok := readU32()
	if tok != wantToken {
		t.Fatalf("token = %d, want %d", tok, wantToken)
	}
	fp := readStr()
	if fp != wantFolder {
		t.Fatalf("folderPath = %q, want %q", fp, wantFolder)
	}
	numFolders := readU32()
	if numFolders != 1 {
		t.Fatalf("numFolders = %d, want 1", numFolders)
	}
	fp2 := readStr()
	if fp2 != wantFolder {
		t.Fatalf("inner folderPath = %q, want %q", fp2, wantFolder)
	}
	nf := int(readU32())
	if nf != wantFiles {
		t.Fatalf("numFiles = %d, want %d", nf, wantFiles)
	}
}
