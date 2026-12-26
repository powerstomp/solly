package shares_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/powerstomp/solly/internal/shares"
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

type batchPruneMemCache struct {
	*memCache
	loadAllCalls int
	batchCalls   int
	deleted      int
}

func (c *batchPruneMemCache) LoadAllMetadata(ctx context.Context) (map[string]shares.CachedMetadata, error) {
	c.mu.Lock()
	c.loadAllCalls++
	c.mu.Unlock()
	return (&bulkMemCache{memCache: c.memCache}).LoadAllMetadata(ctx)
}

func (c *batchPruneMemCache) GetMetadataBatch(_ context.Context, realPaths []string) (map[string]shares.CachedMetadata, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.batchCalls++
	out := make(map[string]shares.CachedMetadata, len(realPaths))
	for _, p := range realPaths {
		if item, ok := c.items[p]; ok {
			out[p] = item
		}
	}
	return out, nil
}

func (c *batchPruneMemCache) ForEachCachedPath(_ context.Context, fn func(realPath string) error) error {
	c.mu.Lock()
	paths := make([]string, 0, len(c.items))
	for p := range c.items {
		paths = append(paths, p)
	}
	c.mu.Unlock()
	for _, p := range paths {
		if err := fn(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *batchPruneMemCache) DeleteMetadataBatch(_ context.Context, realPaths []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleted += len(realPaths)
	for _, p := range realPaths {
		delete(c.items, p)
	}
	return nil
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
	}

	ctx := context.Background()
	cat1, err := scanner.RescanAndSwap(ctx, store, opts)
	if err != nil {
		t.Fatalf("first scan failed: %v", err)
	}

	if store.Current() != cat1 {
		t.Fatal("store.Current() did not return swapped catalog")
	}
	if cat1.NumFiles() != 4 {
		t.Fatalf("NumFiles() = %d, want 4", cat1.NumFiles())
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

	// Verify FolderContents and BrowseFolders across tiers and revealBuddy.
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

	if !cat1.HasBuddyShares() {
		t.Fatal("expected HasBuddyShares=true")
	}
	pubOnly, privHidden := cat1.BrowseFolders(shares.PermPublic, false)
	if len(pubOnly) != 3 || len(privHidden) != 0 {
		t.Fatalf("BrowseFolders(Public, false) = (%d, %d), want (3, 0)", len(pubOnly), len(privHidden))
	}
	pubReveal, privReveal := cat1.BrowseFolders(shares.PermPublic, true)
	if len(pubReveal) != 3 || len(privReveal) != 2 {
		t.Fatalf("BrowseFolders(Public, true) = (%d, %d), want (3, 2)", len(pubReveal), len(privReveal))
	}
	budAll, budPriv := cat1.BrowseFolders(shares.PermBuddy, false)
	if len(budAll) != 5 || len(budPriv) != 0 {
		t.Fatalf("BrowseFolders(Buddy, false) = (%d, %d), want (5, 0)", len(budAll), len(budPriv))
	}
	banPub, banPriv := cat1.BrowseFolders(shares.PermBanned, true)
	if len(banPub) != 0 || len(banPriv) != 0 {
		t.Fatalf("BrowseFolders(Banned, true) = (%d, %d), want (0, 0)", len(banPub), len(banPriv))
	}
	if got := shares.VirtBase(`Music\Miles Davis\01 - So What.flac`); got != "01 - So What.flac" {
		t.Fatalf("VirtBase = %q", got)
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
	if cat2.NumFiles() != 4 {
		t.Fatalf("cat2.NumFiles() = %d, want 4", cat2.NumFiles())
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
	if cat.HasBuddyShares() {
		t.Fatal("expected HasBuddyShares=false when no buddy shares exist")
	}
	if f0, ok := cat.Entry(0); !ok || cat.NumFiles() != 1 || f0.Bitrate != 192 {
		t.Fatalf("unexpected compact entry: ok=%v entry=%+v", ok, f0)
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

func TestResolveUploadCaseCollisionAndBackslash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("NTFS is case-insensitive and treats backslashes as path separators")
	}
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	fUpper := filepath.Join(pubDir, "Track.flac")
	fLower := filepath.Join(pubDir, "track.flac")
	fBack := filepath.Join(pubDir, `a\b.mp3`)
	writeTestFile(t, fUpper, make([]byte, 100))
	writeTestFile(t, fLower, make([]byte, 200))
	writeTestFile(t, fBack, make([]byte, 300))

	scanner := shares.NewScanner(nil, nil)
	cat, err := scanner.Scan(context.Background(), shares.ScanOptions{
		Roots:   []shares.ShareRoot{{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rp, e, ok := cat.ResolveUpload(`Music\Track.flac`, shares.PermPublic); !ok || rp != fUpper || e.Size != 100 {
		t.Fatalf("exact upper failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
	if rp, e, ok := cat.ResolveUpload(`Music\track.flac`, shares.PermPublic); !ok || rp != fLower || e.Size != 200 {
		t.Fatalf("exact lower failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
	if rp, e, ok := cat.ResolveUpload(`Music\a`+shares.BackslashSentinel+`b.mp3`, shares.PermPublic); !ok || rp != fBack || e.Size != 300 {
		t.Fatalf("backslash roundtrip failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
}

func TestResolveUploadCaseCollisionAndBackslashCatalog(t *testing.T) {
	pubDir := filepath.Join(t.TempDir(), "music")
	cat := shares.NewCatalogFromEntries([]shares.FileEntry{
		{VirtPath: `Music\Track.flac`, Size: 100},
		{VirtPath: `Music\track.flac`, Size: 200},
		{VirtPath: `Music\a` + shares.BackslashSentinel + `b.mp3`, Size: 300},
	}, nil)
	cat.Roots = []shares.ShareRoot{{
		VirtualName:   "Music",
		VirtualPrefix: `Music\`,
		RealPath:      pubDir,
		Tier:          shares.PermPublic,
	}}

	wantUpper := filepath.Join(pubDir, "Track.flac")
	if rp, e, ok := cat.ResolveUpload(`Music\Track.flac`, shares.PermPublic); !ok || rp != wantUpper || e.Size != 100 {
		t.Fatalf("exact upper failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
	wantLower := filepath.Join(pubDir, "track.flac")
	if rp, e, ok := cat.ResolveUpload(`Music\track.flac`, shares.PermPublic); !ok || rp != wantLower || e.Size != 200 {
		t.Fatalf("exact lower failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
	wantFold := wantUpper
	if rp, _, ok := cat.ResolveUpload(`music\TRACK.FLAC`, shares.PermPublic); !ok || rp != wantFold {
		t.Fatalf("case-fold lookup failed: ok=%v rp=%q", ok, rp)
	}
	wantBack := filepath.Join(pubDir, `a\b.mp3`)
	if rp, e, ok := cat.ResolveUpload(`Music\a`+shares.BackslashSentinel+`b.mp3`, shares.PermPublic); !ok || rp != wantBack || e.Size != 300 {
		t.Fatalf("backslash roundtrip failed: ok=%v rp=%q size=%d", ok, rp, e.Size)
	}
}

func TestRescanAndSwapConcurrentReadsRaceFree(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	writeTestFile(t, filepath.Join(pubDir, "Artist", "01.flac"), make([]byte, 128))
	writeTestFile(t, filepath.Join(pubDir, "Artist", "02.flac"), make([]byte, 256))

	scanner := shares.NewScanner(nil, nil)
	store := shares.NewStore()
	opts := shares.ScanOptions{
		Roots:   []shares.ShareRoot{{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{},
	}
	if _, err := scanner.RescanAndSwap(context.Background(), store, opts); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					cat := store.Current()
					if cat != nil {
						_, _ = cat.Summary()
						for i := range cat.NumFiles() {
							_, _ = cat.Entry(uint32(i))
						}
						_, _ = cat.FolderContents(`Music\Artist`, shares.PermPublic, false)
						_, _, _ = cat.ResolveUpload(`Music\Artist\01.flac`, shares.PermPublic)
					}
				}
			}
		})
	}

	for range 40 {
		if _, err := scanner.RescanAndSwap(context.Background(), store, opts); err != nil {
			close(stop)
			wg.Wait()
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestUnicodeAndExcludedFolderHelpers(t *testing.T) {
	cat := shares.NewCatalogFromEntries([]shares.FileEntry{
		{VirtPath: `Music\AlbumPromo\02 - Track.flac`, Size: 1000, BitDepth: 16, Flags: shares.FlagLossless},
		{VirtPath: `Music\Clean\03 - Edge.flac`, Size: 1000, BitDepth: 16, Flags: shares.FlagLossless},
		{VirtPath: `Music\アニメーション\01 - テーマ.FLAC`, Size: 1000, BitDepth: 16, Flags: shares.FlagLossless},
	}, nil)

	const (
		promoID = 0
		cleanID = 1
		jpID    = 2
	)
	if !cat.HasSuffixToken(jpID, "flac") {
		t.Fatal("expected Unicode path .FLAC to match flac suffix")
	}
	if !cat.HasSuffixToken(jpID, "マ") {
		t.Fatal("expected Japanese katakana suffix token match")
	}
	if cat.HasSuffixToken(jpID, "mp3") {
		t.Fatal("unexpected mp3 suffix match on flac path")
	}

	var scratch []byte
	if !cat.ContainsAnyPhraseFoldScratch(jpID, []string{"anim", "テーマ"}, &scratch) {
		t.Fatal("expected Japanese phrase match")
	}
	if cat.ContainsAnyPhraseFoldScratch(jpID, []string{"promo", "bootleg"}, &scratch) {
		t.Fatal("unexpected phrase match on Unicode path")
	}
	if !cat.FolderContainsAnyPhraseFold(cat.FileFolderID(promoID), []string{"albumpromo"}, &scratch) {
		t.Fatal("expected folder-level phrase match")
	}
	// Straddling dir\name phrase ("clean\03") must match via FileTailContainsAnyPhraseFold even when dir alone doesn't match.
	if cat.FolderContainsAnyPhraseFold(cat.FileFolderID(cleanID), []string{`clean\03`}, &scratch) {
		t.Fatal("did not expect dir alone to match straddling phrase")
	}
	if !cat.FileTailContainsAnyPhraseFold(cleanID, len(`clean\03`), []string{`clean\03`}, &scratch) {
		t.Fatal("expected straddling dir\\file tail match")
	}
}

func TestBatchLookupAndStalePruning(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	f1 := filepath.Join(pubDir, "Artist", "01.flac")
	f2 := filepath.Join(pubDir, "Artist", "02.flac")
	writeTestFile(t, f1, []byte("audio-1"))
	writeTestFile(t, f2, []byte("audio-2"))

	parser := newMockParser()
	parser.meta[f1] = shares.AudioMeta{Bitrate: 900, BitDepth: 16, SampleRate: 44100, Flags: shares.FlagLossless}
	parser.meta[f2] = shares.AudioMeta{Bitrate: 950, BitDepth: 16, SampleRate: 44100, Flags: shares.FlagLossless}

	cache := &batchPruneMemCache{memCache: newMemCache(false)}
	scanner := shares.NewScanner(cache, parser)
	opts := shares.ScanOptions{
		Roots:   []shares.ShareRoot{{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{},
	}

	if _, err := scanner.Scan(context.Background(), opts); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if cache.loadAllCalls != 0 || cache.batchCalls == 0 {
		t.Fatalf("expected MetadataBatchLookup instead of LoadAllMetadata: loadAll=%d batch=%d", cache.loadAllCalls, cache.batchCalls)
	}
	if parser.totalCalls() != 2 {
		t.Fatalf("parser calls after first scan = %d, want 2", parser.totalCalls())
	}

	// Remove f2 and verify rescan hits cache for f1 and prunes f2 without invoking parser.
	if err := os.Remove(f2); err != nil {
		t.Fatal(err)
	}
	cat, err := scanner.Scan(context.Background(), opts)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if cat.NumFiles() != 1 || parser.totalCalls() != 2 {
		t.Fatalf("NumFiles=%d parserCalls=%d, want 1/2", cat.NumFiles(), parser.totalCalls())
	}
	if cache.deleted != 1 {
		t.Fatalf("pruned stale entries = %d, want 1", cache.deleted)
	}

	// If an enabled root is missing/unmounted, pruning must be skipped to preserve its cache.
	optsMissingRoot := shares.ScanOptions{
		Roots: []shares.ShareRoot{
			{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic},
			{VirtualName: "Offline", RealPath: filepath.Join(tmp, "unmounted"), Tier: shares.PermPublic},
		},
		Filters: []string{},
	}
	cache.items["/unmounted/keep.flac"] = shares.CachedMetadata{RealPath: "/unmounted/keep.flac", MtimeNs: 1, Size: 100}
	if _, err := scanner.Scan(context.Background(), optsMissingRoot); err != nil {
		t.Fatalf("missing-root scan: %v", err)
	}
	if _, ok := cache.items["/unmounted/keep.flac"]; !ok {
		t.Fatal("expected cache entry under unmounted root not to be pruned")
	}
}

func TestStatAndOpenUploadRooted(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	trackPath := filepath.Join(pubDir, "Artist", "01.flac")
	writeTestFile(t, trackPath, []byte("hello-flac"))

	scanner := shares.NewScanner(nil, nil)
	cat, err := scanner.Scan(context.Background(), shares.ScanOptions{
		Roots:   []shares.ShareRoot{{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}

	sz, err := cat.StatUpload(`Music\Artist\01.flac`, shares.PermPublic)
	if err != nil || sz != 10 {
		t.Fatalf("StatUpload = (%d, %v), want (10, nil)", sz, err)
	}
	f, osz, err := cat.OpenUpload(`Music\Artist\01.flac`, shares.PermPublic)
	if err != nil || osz != 10 {
		t.Fatalf("OpenUpload = (%v, %d, %v), want (file, 10, nil)", f, osz, err)
	}
	data, _ := io.ReadAll(f)
	_ = f.Close()
	if string(data) != "hello-flac" {
		t.Fatalf("OpenUpload content = %q, want hello-flac", string(data))
	}

	if _, err := cat.StatUpload(`Music\Artist\missing.flac`, shares.PermPublic); !errors.Is(err, shares.ErrFileNotShared) {
		t.Fatalf("missing virtual path error = %v, want ErrFileNotShared", err)
	}
	if _, err := cat.StatUpload(`Music\Artist\01.flac`, shares.PermBanned); !errors.Is(err, shares.ErrFileNotShared) {
		t.Fatalf("banned tier error = %v, want ErrFileNotShared", err)
	}

	// Remove backing file on disk and verify StatUpload/OpenUpload report ErrFileReadError.
	if err := os.Remove(trackPath); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.StatUpload(`Music\Artist\01.flac`, shares.PermPublic); !errors.Is(err, shares.ErrFileReadError) {
		t.Fatalf("deleted file StatUpload error = %v, want ErrFileReadError", err)
	}
	if f, _, err := cat.OpenUpload(`Music\Artist\01.flac`, shares.PermPublic); !errors.Is(err, shares.ErrFileReadError) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("deleted file OpenUpload error = %v, want ErrFileReadError", err)
	}
}

func TestMultiRootOverlapsAndDeduplication(t *testing.T) {
	tmp := t.TempDir()
	pubDir := filepath.Join(tmp, "music")
	privDir := filepath.Join(pubDir, "vip")
	privDeepDir := filepath.Join(privDir, "deep")
	hiddenDir := filepath.Join(pubDir, ".hidden")

	pubFile := filepath.Join(pubDir, "public.flac")
	deepFile := filepath.Join(privDeepDir, "deep.flac")
	hiddenFile := filepath.Join(hiddenDir, "explicit.flac")
	writeTestFile(t, pubFile, []byte("pub"))
	writeTestFile(t, deepFile, []byte("vip"))
	writeTestFile(t, hiddenFile, []byte("hid"))

	scanner := shares.NewScanner(nil, nil)
	cat, err := scanner.Scan(context.Background(), shares.ScanOptions{
		Roots: []shares.ShareRoot{
			{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic},
			{VirtualName: "MusicDup", RealPath: pubDir, Tier: shares.PermPublic},
			{VirtualName: "VIP", RealPath: privDir, Tier: shares.PermBuddy},
			{VirtualName: "LeakDeep", RealPath: privDeepDir, Tier: shares.PermPublic},
			{VirtualName: "HiddenShare", RealPath: hiddenDir, Tier: shares.PermPublic},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, ok := cat.ResolveUpload(`Music\public.flac`, shares.PermPublic); !ok {
		t.Fatal("expected public track under Music")
	}
	if _, _, ok := cat.ResolveUpload(`MusicDup\public.flac`, shares.PermPublic); ok {
		t.Fatal("duplicate root MusicDup should have been skipped")
	}
	if rp, _, ok := cat.ResolveUpload(`VIP\deep\deep.flac`, shares.PermBuddy); !ok || rp != deepFile {
		t.Fatalf("expected VIP deep track for buddy: ok=%v rp=%q", ok, rp)
	}
	if _, _, ok := cat.ResolveUpload(`VIP\deep\deep.flac`, shares.PermPublic); ok {
		t.Fatal("buddy deep track exposed to public tier")
	}
	for _, leaked := range []string{`Music\vip\deep\deep.flac`, `LeakDeep\deep.flac`} {
		if _, _, ok := cat.ResolveUpload(leaked, shares.PermBuddy); ok {
			t.Fatalf("overlapping root %q should not duplicate VIP subtree", leaked)
		}
	}
	if rp, _, ok := cat.ResolveUpload(`HiddenShare\explicit.flac`, shares.PermPublic); !ok || rp != hiddenFile {
		t.Fatalf("explicit root inside excluded dir should scan cleanly: ok=%v rp=%q", ok, rp)
	}
	if _, _, ok := cat.ResolveUpload(`Music\.hidden\explicit.flac`, shares.PermPublic); ok {
		t.Fatal("expected .hidden inside Music to remain excluded")
	}
	if _, files := cat.Stats(true); files != 3 {
		t.Fatalf("total unique files = %d, want 3", files)
	}
}

type checkpointTrackingCache struct {
	*batchPruneMemCache
	putBatches []int
}

func (c *checkpointTrackingCache) PutMetadataBatch(ctx context.Context, items []shares.CachedMetadata) error {
	c.mu.Lock()
	c.putBatches = append(c.putBatches, len(items))
	c.mu.Unlock()
	return c.batchPruneMemCache.PutMetadataBatch(ctx, items)
}

type cancelAfterCallsParser struct {
	*mockParser
	cancelAt int
	cancel   context.CancelFunc
}

func (p *cancelAfterCallsParser) ParseAudio(path string) (shares.AudioMeta, error) {
	meta, err := p.mockParser.ParseAudio(path)
	if p.cancel != nil && p.totalCalls() >= p.cancelAt {
		p.cancel()
	}
	return meta, err
}

func TestChunkedMetadataCheckpointingAcrossCancel(t *testing.T) {
	const (
		pubDir     = "music"
		totalFiles = 2600
	)
	artistDir := filepath.Join(pubDir, "Artist")
	mapFS := make(fstest.MapFS, totalFiles)
	baseParser := newMockParser()
	for i := range totalFiles {
		name := fmt.Sprintf("%04d.flac", i)
		mapFS[pubDir+"/Artist/"+name] = &fstest.MapFile{Data: []byte("x")}
		baseParser.meta[filepath.Join(artistDir, name)] = shares.AudioMeta{Bitrate: 1000, Flags: shares.FlagLossless}
	}

	cache := &checkpointTrackingCache{
		batchPruneMemCache: &batchPruneMemCache{memCache: newMemCache(false)},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Cancel during the second chunk after the first 2500-file batch has been parsed and checkpointed.
	cancelParser := &cancelAfterCallsParser{
		mockParser: baseParser,
		cancelAt:   2520,
		cancel:     cancel,
	}
	opts := shares.ScanOptions{
		Roots:   []shares.ShareRoot{{VirtualName: "Music", RealPath: pubDir, Tier: shares.PermPublic}},
		Filters: []string{},
		FS:      mapFS,
	}

	_, err := shares.NewScanner(cache, cancelParser).Scan(ctx, opts)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted scan error = %v, want context.Canceled", err)
	}
	if len(cache.putBatches) != 1 || cache.putBatches[0] != 2500 {
		t.Fatalf("checkpoint batches before cancel = %v, want [2500]", cache.putBatches)
	}

	// Resume scan: the 2500 checkpointed files must hit cache and never be re-parsed.
	resumeParser := newMockParser()
	resumeParser.meta = baseParser.meta
	cache.putBatches = nil

	cat, err := shares.NewScanner(cache, resumeParser).Scan(context.Background(), opts)
	if err != nil {
		t.Fatalf("resumed scan failed: %v", err)
	}
	if cat.NumFiles() != totalFiles {
		t.Fatalf("resumed NumFiles = %d, want %d", cat.NumFiles(), totalFiles)
	}
	if got := resumeParser.totalCalls(); got != 100 {
		t.Fatalf("resumed parser calls = %d, want 100 (2500 checkpointed hits)", got)
	}
	if len(cache.putBatches) != 1 || cache.putBatches[0] != 100 {
		t.Fatalf("resumed putBatches = %v, want [100]", cache.putBatches)
	}
}
