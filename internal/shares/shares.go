// Package shares manages local share scanning, Roaring search indexing, and catalog lookups.
package shares

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"

	"github.com/RoaringBitmap/roaring/v2"
)

var (
	// ErrFileNotShared indicates the requested virtual path is not shared with the requesting tier.
	ErrFileNotShared = errors.New("shares: file not shared")
	// ErrFileReadError indicates a shared file could not be accessed on disk.
	ErrFileReadError = errors.New("shares: file read error")
)

// PermTier defines who can see and download a share root.
type PermTier uint8

const (
	PermPublic PermTier = iota
	PermBuddy
	PermBanned
)

// FileEntry flag bits stored in FileEntry.Flags.
const (
	FlagVBR      uint8 = 1 << 0
	FlagLossless uint8 = 1 << 1
)

// BackslashSentinel replaces literal backslashes inside filenames on non-Windows hosts
// because Soulseek uses backslash as its virtual directory separator.
const BackslashSentinel = "@@BACKSLASH@@"

// ShareRoot maps a Soulseek virtual share prefix to a local directory.
type ShareRoot struct {
	VirtualName   string
	VirtualPrefix string
	RealPath      string
	Tier          PermTier
}

// FileEntry holds one shared file's wire path and Soulseek audio attributes.
type FileEntry struct {
	VirtPath   string
	Size       uint64
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	BitDepth   uint8
	Flags      uint8
}

// IsVBR reports whether the file uses variable bitrate encoding.
func (e FileEntry) IsVBR() bool {
	return e.Flags&FlagVBR != 0
}

// IsLossless reports whether the file uses a lossless audio codec.
func (e FileEntry) IsLossless() bool {
	return e.Flags&FlagLossless != 0
}

// fileRecord is a compact, pointer-free 32-byte entry skipped by Go GC.
type fileRecord struct {
	size       uint64
	folderID   uint32
	nameOff    uint32
	duration   uint32
	bitrate    uint32
	sampleRate uint32
	nameLen    uint16
	bitDepth   uint8
	flags      uint8
}

// folderRecord indexes a single virtual folder and its contiguous range in ShareCatalog.files.
type folderRecord struct {
	tier    PermTier
	pathOff uint32
	pathLen uint32
	start   uint32
	count   uint32
}

// FolderFiles pairs a virtual folder path with its direct files.
type FolderFiles struct {
	Path  string
	Files []FileEntry
}

// ShareCatalog is an immutable snapshot of all shared files and search bitmaps.
type ShareCatalog struct {
	Postings  map[string]*roaring.Bitmap
	BuddyMask *roaring.Bitmap
	Roots     []ShareRoot

	files            []fileRecord
	folders          []folderRecord
	dirArena         []byte
	nameArena        []byte
	folderByPath     map[string]uint32
	folderByLower    map[string]uint32
	folderLowerMulti map[string][]uint32
	numPublicFolders uint32
	numBuddyFolders  uint32
	numPublicFiles   uint32
	numBuddyFiles    uint32
}

// Store holds the active ShareCatalog behind an atomic pointer for lock-free reads.
type Store struct {
	current atomic.Pointer[ShareCatalog]
}

// NewStore creates a share store initialized with an empty catalog.
func NewStore() *Store {
	s := &Store{}
	s.current.Store(emptyCatalog())
	return s
}

func emptyCatalog() *ShareCatalog {
	return &ShareCatalog{
		Postings:      make(map[string]*roaring.Bitmap),
		folderByPath:  make(map[string]uint32),
		folderByLower: make(map[string]uint32),
	}
}

// NewCatalogFromEntries packs pre-built FileEntry items into a compact indexed ShareCatalog.
func NewCatalogFromEntries(entries []FileEntry, buddyIDs []uint32) *ShareCatalog {
	cat := emptyCatalog()
	cat.files = make([]fileRecord, 0, len(entries))

	buddySet := make(map[uint32]struct{}, len(buddyIDs))
	for _, id := range buddyIDs {
		buddySet[id] = struct{}{}
	}
	type indexedEntry struct {
		entry   FileEntry
		dir     string
		base    string
		isBuddy bool
	}
	items := make([]indexedEntry, len(entries))
	for i, e := range entries {
		dir, base, hasSep := strings.CutLast(e.VirtPath, `\`)
		if !hasSep {
			dir = ""
			base = e.VirtPath
		}
		_, isBuddy := buddySet[uint32(i)]
		items[i] = indexedEntry{entry: e, dir: dir, base: base, isBuddy: isBuddy}
	}
	slices.SortStableFunc(items, func(a, b indexedEntry) int {
		if c := strings.Compare(a.dir, b.dir); c != 0 {
			return c
		}
		return strings.Compare(a.base, b.base)
	})

	var curFid uint32
	hasCur := false
	for i, it := range items {
		if !hasCur || it.dir != string(cat.dirBytes(curFid)) {
			if hasCur {
				cat.folders[curFid].count = uint32(i) - cat.folders[curFid].start
			}
			curFid = cat.addFolder(it.dir, PermPublic, uint32(i), 0)
			hasCur = true
		}
		base := it.base
		if len(base) > 0xffff {
			base = base[:0xffff]
		}
		nameOff := uint32(len(cat.nameArena))
		cat.nameArena = append(cat.nameArena, base...)
		fileID := uint32(i)
		cat.files = append(cat.files, fileRecord{
			size:       it.entry.Size,
			folderID:   curFid,
			nameOff:    nameOff,
			duration:   it.entry.Duration,
			bitrate:    it.entry.Bitrate,
			sampleRate: it.entry.SampleRate,
			nameLen:    uint16(len(base)),
			bitDepth:   it.entry.BitDepth,
			flags:      it.entry.Flags,
		})
		if it.isBuddy {
			if cat.BuddyMask == nil {
				cat.BuddyMask = roaring.New()
			}
			cat.BuddyMask.Add(fileID)
		}
	}
	if hasCur {
		cat.folders[curFid].count = uint32(len(cat.files)) - cat.folders[curFid].start
	}

	cat.buildPostingsParallel()
	if cat.BuddyMask != nil {
		cat.BuddyMask.RunOptimize()
	}
	cat.files = slices.Clip(cat.files)
	cat.folders = slices.Clip(cat.folders)
	cat.dirArena = slices.Clip(cat.dirArena)
	cat.nameArena = slices.Clip(cat.nameArena)
	return cat
}

func (c *ShareCatalog) buildPostingsParallel() {
	if c == nil || len(c.files) == 0 {
		return
	}
	numFolders := len(c.folders)
	workers := min(max(1, runtime.GOMAXPROCS(0)), 8)
	if len(c.files) < 4096 || numFolders < workers*2 {
		workers = 1
	}

	if workers == 1 {
		c.indexFolderRange(c.Postings, 0, numFolders)
		for _, bm := range c.Postings {
			bm.RunOptimize()
		}
		return
	}

	shards := make([]map[string]*roaring.Bitmap, workers)
	var wg sync.WaitGroup
	for w := range workers {
		startF := (w * numFolders) / workers
		endF := ((w + 1) * numFolders) / workers
		wg.Go(func() {
			m := make(map[string]*roaring.Bitmap)
			c.indexFolderRange(m, startF, endF)
			shards[w] = m
		})
	}
	wg.Wait()

	// Reuse shard 0 as the base map, then merge remaining worker shards.
	merged := shards[0]
	for w := 1; w < workers; w++ {
		for tok, bm := range shards[w] {
			if existing := merged[tok]; existing == nil {
				merged[tok] = bm
			} else {
				existing.Or(bm)
			}
		}
		shards[w] = nil
	}
	c.Postings = merged

	// RunOptimize across bitmaps concurrently in chunks.
	batchCh := make(chan []*roaring.Bitmap, workers*2)
	var optWG sync.WaitGroup
	for range workers {
		optWG.Go(func() {
			for batch := range batchCh {
				for _, bm := range batch {
					bm.RunOptimize()
				}
			}
		})
	}
	batch := make([]*roaring.Bitmap, 0, 256)
	for _, bm := range merged {
		batch = append(batch, bm)
		if len(batch) == cap(batch) {
			batchCh <- batch
			batch = make([]*roaring.Bitmap, 0, 256)
		}
	}
	if len(batch) > 0 {
		batchCh <- batch
	}
	close(batchCh)
	optWG.Wait()
}

func (c *ShareCatalog) indexFolderRange(dst map[string]*roaring.Bitmap, startFolder, endFolder int) {
	tokBuf := make([]string, 0, 32)
	var lowerScratch []byte
	var isASCII bool

	addUnique := func(tokens []string) []string {
		n := 0
		for _, tok := range tokens {
			if !slices.Contains(tokens[:n], tok) {
				tokens[n] = tok
				n++
			}
		}
		return tokens[:n]
	}

	for fid := startFolder; fid < endFolder; fid++ {
		f := c.folders[fid]
		if f.count == 0 {
			continue
		}
		lowerScratch, isASCII = appendLowerScratch(lowerScratch, c.dirBytes(uint32(fid)))
		_ = isASCII
		tokBuf = AppendTokens(tokBuf[:0], bytesStringRO(lowerScratch))
		tokBuf = addUnique(tokBuf)
		rangeStart := uint64(f.start)
		rangeEnd := uint64(f.start + f.count)
		for _, tok := range tokBuf {
			bm := dst[tok]
			if bm == nil {
				bm = roaring.New()
				dst[strings.Clone(tok)] = bm
			}
			bm.AddRange(rangeStart, rangeEnd)
		}

		for off := range f.count {
			fileID := f.start + off
			lowerScratch, _ = appendLowerScratch(lowerScratch, c.nameBytes(c.files[fileID]))
			tokBuf = AppendTokens(tokBuf[:0], bytesStringRO(lowerScratch))
			for _, tok := range tokBuf {
				bm := dst[tok]
				if bm == nil {
					bm = roaring.New()
					dst[strings.Clone(tok)] = bm
				}
				bm.Add(fileID)
			}
		}
	}
}

func (c *ShareCatalog) addFolder(virtPath string, tier PermTier, start, count uint32) uint32 {
	fid := uint32(len(c.folders))
	off := uint32(len(c.dirArena))
	c.dirArena = append(c.dirArena, virtPath...)
	c.folders = append(c.folders, folderRecord{
		tier:    tier,
		pathOff: off,
		pathLen: uint32(len(virtPath)),
		start:   start,
		count:   count,
	})
	pathStr := string(c.dirArena[off : off+uint32(len(virtPath))])
	c.folderByPath[pathStr] = fid

	lower := strings.ToLower(pathStr)
	if existing, exists := c.folderByLower[lower]; !exists {
		c.folderByLower[lower] = fid
	} else {
		if c.folderLowerMulti == nil {
			c.folderLowerMulti = make(map[string][]uint32)
		}
		list := c.folderLowerMulti[lower]
		if len(list) == 0 {
			list = append(list, existing)
		}
		c.folderLowerMulti[lower] = append(list, fid)
	}
	return fid
}

// Current returns the active ShareCatalog snapshot.
func (s *Store) Current() *ShareCatalog {
	return s.current.Load()
}

// Swap atomically replaces the active ShareCatalog snapshot.
func (s *Store) Swap(cat *ShareCatalog) {
	if cat == nil {
		cat = emptyCatalog()
	}
	s.current.Store(cat)
}

// NumFiles returns the total number of indexed shared files.
func (c *ShareCatalog) NumFiles() int {
	if c == nil {
		return 0
	}
	return len(c.files)
}

// Summary returns total file count and byte size across all indexed files.
func (c *ShareCatalog) Summary() (fileCount int, totalSize uint64) {
	if c == nil {
		return 0, 0
	}
	fileCount = len(c.files)
	for i := range c.files {
		totalSize += c.files[i].size
	}
	return fileCount, totalSize
}

func (c *ShareCatalog) dirBytes(folderID uint32) []byte {
	f := c.folders[folderID]
	return c.dirArena[f.pathOff : f.pathOff+f.pathLen]
}

func (c *ShareCatalog) nameBytes(rec fileRecord) []byte {
	return c.nameArena[rec.nameOff : rec.nameOff+uint32(rec.nameLen)]
}

func (c *ShareCatalog) buildVirtPath(rec fileRecord) string {
	dir := c.dirBytes(rec.folderID)
	name := c.nameBytes(rec)
	if len(dir) == 0 {
		return string(name)
	}
	buf := make([]byte, len(dir)+1+len(name))
	copy(buf, dir)
	buf[len(dir)] = '\\'
	copy(buf[len(dir)+1:], name)
	return string(buf)
}

func (c *ShareCatalog) entryFromRecord(rec fileRecord) FileEntry {
	return FileEntry{
		VirtPath:   c.buildVirtPath(rec),
		Size:       rec.size,
		Duration:   rec.duration,
		Bitrate:    rec.bitrate,
		SampleRate: rec.sampleRate,
		BitDepth:   rec.bitDepth,
		Flags:      rec.flags,
	}
}

// Entry materializes the FileEntry for fileID.
func (c *ShareCatalog) Entry(fileID uint32) (FileEntry, bool) {
	if c == nil || int(fileID) >= len(c.files) {
		return FileEntry{}, false
	}
	return c.entryFromRecord(c.files[fileID]), true
}

// NumFolders returns the total number of indexed folders in c.
func (c *ShareCatalog) NumFolders() int {
	if c == nil {
		return 0
	}
	return len(c.folders)
}

// FolderRange returns the contiguous half-open fileID range [start, end) owned by folderID.
func (c *ShareCatalog) FolderRange(folderID uint32) (start, end uint32) {
	if c == nil || int(folderID) >= len(c.folders) {
		return 0, 0
	}
	f := c.folders[folderID]
	return f.start, f.start + f.count
}

// FileFolderID returns the folder index owning fileID.
func (c *ShareCatalog) FileFolderID(fileID uint32) uint32 {
	if c == nil || int(fileID) >= len(c.files) {
		return 0
	}
	return c.files[fileID].folderID
}

// HasSuffixToken reports whether fileID's virtual path contains any token ending with suffixLower.
func (c *ShareCatalog) HasSuffixToken(fileID uint32, suffixLower string) bool {
	if c == nil || int(fileID) >= len(c.files) || suffixLower == "" {
		return false
	}
	rec := c.files[fileID]
	dir := c.dirBytes(rec.folderID)
	name := c.nameBytes(rec)
	suffixASCII := isASCIIString(suffixLower)
	if hasSuffixTokensFold(dir, suffixLower, suffixASCII) {
		return true
	}
	return hasSuffixTokensFold(name, suffixLower, suffixASCII)
}

// FolderHasSuffixToken reports whether folderID's virtual directory contains any token ending with suffixLower.
func (c *ShareCatalog) FolderHasSuffixToken(folderID uint32, suffixLower string) bool {
	if c == nil || int(folderID) >= len(c.folders) || suffixLower == "" {
		return false
	}
	return hasSuffixTokensFold(c.dirBytes(folderID), suffixLower, isASCIIString(suffixLower))
}

// FileNameHasSuffixToken reports whether fileID's basename contains any token ending with suffixLower.
func (c *ShareCatalog) FileNameHasSuffixToken(fileID uint32, suffixLower string) bool {
	if c == nil || int(fileID) >= len(c.files) || suffixLower == "" {
		return false
	}
	return hasSuffixTokensFold(c.nameBytes(c.files[fileID]), suffixLower, isASCIIString(suffixLower))
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func matchSuffixTokenFold(tok []byte, suffixLower string, tokASCII, suffixASCII bool) bool {
	if tokASCII && suffixASCII {
		if len(tok) < len(suffixLower) {
			return false
		}
		tail := tok[len(tok)-len(suffixLower):]
		for i := range len(suffixLower) {
			cb := tail[i]
			if cb >= 'A' && cb <= 'Z' {
				cb += 'a' - 'A'
			}
			if cb != suffixLower[i] {
				return false
			}
		}
		return true
	}
	var stack [128]byte
	lower, _ := appendLowerInto(stack[:0], tok)
	return bytes.HasSuffix(lower, stringBytesRO(suffixLower))
}

func hasSuffixTokensFold(b []byte, suffixLower string, suffixASCII bool) bool {
	if suffixASCII && len(b) < len(suffixLower) {
		return false
	}
	start := -1
	tokASCII := true
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			if isASCIISeparator(c) {
				if start >= 0 && matchSuffixTokenFold(b[start:i], suffixLower, tokASCII, suffixASCII) {
					return true
				}
				start = -1
				tokASCII = true
			} else if start < 0 {
				start = i
				tokASCII = true
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if IsSeparator(r) {
			if start >= 0 && matchSuffixTokenFold(b[start:i], suffixLower, tokASCII, suffixASCII) {
				return true
			}
			start = -1
			tokASCII = true
		} else {
			if start < 0 {
				start = i
			}
			tokASCII = false
		}
		i += size
	}
	return start >= 0 && matchSuffixTokenFold(b[start:], suffixLower, tokASCII, suffixASCII)
}

// ContainsAnyPhraseFold reports whether fileID's virtual path contains any phrase in phrasesLower.
func (c *ShareCatalog) ContainsAnyPhraseFold(fileID uint32, phrasesLower []string) bool {
	var stack [256]byte
	scratch := stack[:0]
	return c.ContainsAnyPhraseFoldScratch(fileID, phrasesLower, &scratch)
}

// ContainsAnyPhraseFoldScratch reports whether fileID's virtual path contains any phrase
// in phrasesLower while reusing scratch across calls.
func (c *ShareCatalog) ContainsAnyPhraseFoldScratch(fileID uint32, phrasesLower []string, scratch *[]byte) bool {
	if c == nil || int(fileID) >= len(c.files) || len(phrasesLower) == 0 {
		return false
	}
	rec := c.files[fileID]
	return containsAnyPhraseJoinedScratch(c.dirBytes(rec.folderID), '\\', c.nameBytes(rec), phrasesLower, scratch)
}

// FolderContainsAnyPhraseFold reports whether folderID's directory path contains any phrase in phrasesLower.
func (c *ShareCatalog) FolderContainsAnyPhraseFold(folderID uint32, phrasesLower []string, scratch *[]byte) bool {
	if c == nil || int(folderID) >= len(c.folders) || len(phrasesLower) == 0 {
		return false
	}
	dir := c.dirBytes(folderID)
	if allASCIIPhrases(phrasesLower) && !hasASCIIFoldCollision(dir) {
		for _, phrase := range phrasesLower {
			if containsFoldBytesASCII(dir, phrase) {
				return true
			}
		}
		return false
	}
	folded, _ := appendLowerInto((*scratch)[:0], dir)
	*scratch = folded
	for _, phrase := range phrasesLower {
		if bytes.Contains(folded, stringBytesRO(phrase)) {
			return true
		}
	}
	return false
}

// FileTailContainsAnyPhraseFold checks whether fileID's basename (including any boundary overlap
// up to maxPhraseLen before '\') contains any phrase in phrasesLower.
func (c *ShareCatalog) FileTailContainsAnyPhraseFold(fileID uint32, maxPhraseLen int, phrasesLower []string, scratch *[]byte) bool {
	if c == nil || int(fileID) >= len(c.files) || len(phrasesLower) == 0 {
		return false
	}
	rec := c.files[fileID]
	dir := c.dirBytes(rec.folderID)
	name := c.nameBytes(rec)
	keepDir := maxPhraseLen * 3
	if keepDir < len(dir) {
		start := len(dir) - keepDir
		for start > 0 && !utf8.RuneStart(dir[start]) {
			start--
		}
		dir = dir[start:]
	}
	return containsAnyPhraseJoinedScratch(dir, '\\', name, phrasesLower, scratch)
}

func allASCIIPhrases(phrasesLower []string) bool {
	for _, phrase := range phrasesLower {
		if !isASCIIString(phrase) {
			return false
		}
	}
	return true
}

func containsAnyPhraseJoinedScratch(a []byte, sep byte, b []byte, phrasesLower []string, scratch *[]byte) bool {
	if allASCIIPhrases(phrasesLower) && !hasASCIIFoldCollision(a) && !hasASCIIFoldCollision(b) {
		for _, phrase := range phrasesLower {
			if containsFoldJoinedASCII(a, sep, b, phrase) {
				return true
			}
		}
		return false
	}
	buf := *scratch
	if needCap := len(a) + 1 + len(b) + 16; cap(buf) < needCap {
		buf = make([]byte, 0, needCap)
	}
	full, _ := appendLowerInto(buf[:0], a)
	full = append(full, sep)
	full, _ = appendLowerInto(full, b)
	*scratch = full
	for _, phrase := range phrasesLower {
		if bytes.Contains(full, stringBytesRO(phrase)) {
			return true
		}
	}
	return false
}

// Stats returns the visible folder and file counts to report to the Soulseek server.
func (c *ShareCatalog) Stats(revealBuddy bool) (numFolders, numFiles uint32) {
	if c == nil {
		return 0, 0
	}
	numFolders = c.numPublicFolders
	numFiles = c.numPublicFiles
	if revealBuddy {
		numFolders += c.numBuddyFolders
		numFiles += c.numBuddyFiles
	}
	return numFolders, numFiles
}

// ResolveUpload resolves a virtual file path to a local filesystem path and entry,
// enforcing permission tiers and falling back to case-insensitive matching for legacy clients.
func (c *ShareCatalog) ResolveUpload(virtPath string, tier PermTier) (realPath string, entry FileEntry, ok bool) {
	rootDir, relPath, entry, ok := c.ResolveUploadRoot(virtPath, tier)
	if !ok {
		return "", FileEntry{}, false
	}
	return filepath.Join(rootDir, relPath), entry, true
}

// StatUpload validates access and returns the live byte size of virtPath confined within its ShareRoot via os.Root.
func (c *ShareCatalog) StatUpload(virtPath string, tier PermTier) (uint64, error) {
	rootDir, relPath, _, ok := c.ResolveUploadRoot(virtPath, tier)
	if !ok {
		return 0, ErrFileNotShared
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return 0, fmtReadErr(err)
	}
	defer func() { _ = root.Close() }()

	info, err := root.Stat(relPath)
	if err != nil || info.IsDir() {
		return 0, ErrFileReadError
	}
	return uint64(max(info.Size(), 0)), nil
}

// OpenUpload validates access and opens virtPath confined within its ShareRoot via os.OpenInRoot.
func (c *ShareCatalog) OpenUpload(virtPath string, tier PermTier) (*os.File, uint64, error) {
	rootDir, relPath, _, ok := c.ResolveUploadRoot(virtPath, tier)
	if !ok {
		return nil, 0, ErrFileNotShared
	}
	f, err := os.OpenInRoot(rootDir, relPath)
	if err != nil {
		return nil, 0, fmtReadErr(err)
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		return nil, 0, ErrFileReadError
	}
	return f, uint64(max(info.Size(), 0)), nil
}

func fmtReadErr(err error) error {
	if err == nil {
		return ErrFileReadError
	}
	return errors.Join(ErrFileReadError, err)
}

// ResolveUploadRoot resolves a virtual file path to its ShareRoot directory, confined relative path, and entry.
func (c *ShareCatalog) ResolveUploadRoot(virtPath string, tier PermTier) (rootDir, relPath string, entry FileEntry, ok bool) {
	if c == nil || tier == PermBanned || virtPath == "" {
		return "", "", FileEntry{}, false
	}

	dir, base, hasSep := strings.CutLast(virtPath, `\`)
	if !hasSep {
		return "", "", FileEntry{}, false
	}

	id, found := c.lookupFileInFolders(dir, base)
	if !found || int(id) >= len(c.files) {
		return "", "", FileEntry{}, false
	}

	// Only buddies may download buddy-tier files (even when reveal_buddy_shares is enabled).
	if tier != PermBuddy && c.BuddyMask != nil && c.BuddyMask.Contains(id) {
		return "", "", FileEntry{}, false
	}

	rec := c.files[id]
	entry = c.entryFromRecord(rec)
	rootDir, relPath = c.rootAndRelFor(entry.VirtPath)
	if rootDir == "" || relPath == "" {
		return "", "", FileEntry{}, false
	}
	return rootDir, relPath, entry, true
}

func (c *ShareCatalog) lookupFileInFolders(dir, base string) (uint32, bool) {
	if fid, ok := c.folderByPath[dir]; ok {
		if id, found := c.findInFolderExact(fid, base); found {
			return id, true
		}
		if id, found := c.findInFolderFold(fid, base); found {
			return id, true
		}
	}

	lowerDir := strings.ToLower(dir)
	if multi := c.folderLowerMulti[lowerDir]; len(multi) > 0 {
		for _, fid := range multi {
			if id, found := c.findInFolderExact(fid, base); found {
				return id, true
			}
		}
		for _, fid := range multi {
			if id, found := c.findInFolderFold(fid, base); found {
				return id, true
			}
		}
		return 0, false
	}
	if fid, ok := c.folderByLower[lowerDir]; ok {
		if id, found := c.findInFolderExact(fid, base); found {
			return id, true
		}
		return c.findInFolderFold(fid, base)
	}
	return 0, false
}

func (c *ShareCatalog) findInFolderExact(fid uint32, base string) (uint32, bool) {
	f := c.folders[fid]
	if f.count == 0 {
		return 0, false
	}
	target := stringBytesRO(base)
	lo, hi := uint32(0), f.count
	for lo < hi {
		mid := (lo + hi) >> 1
		rec := c.files[f.start+mid]
		cmpVal := bytes.Compare(c.nameBytes(rec), target)
		switch {
		case cmpVal < 0:
			lo = mid + 1
		case cmpVal > 0:
			hi = mid
		default:
			return f.start + mid, true
		}
	}
	return 0, false
}

func (c *ShareCatalog) findInFolderFold(fid uint32, base string) (uint32, bool) {
	f := c.folders[fid]
	for off := range f.count {
		id := f.start + off
		if equalFoldBytes(c.nameBytes(c.files[id]), base) {
			return id, true
		}
	}
	return 0, false
}

func (c *ShareCatalog) rootAndRelFor(virtPath string) (rootDir, relPath string) {
	for _, r := range c.Roots {
		if rel, ok := strings.CutPrefix(virtPath, r.VirtualPrefix); ok {
			parts := strings.Split(rel, `\`)
			for i, part := range parts {
				if strings.Contains(part, BackslashSentinel) {
					parts[i] = strings.ReplaceAll(part, BackslashSentinel, `\`)
				}
			}
			relPath := filepath.Join(parts...)
			if !filepath.IsLocal(relPath) {
				return "", ""
			}
			return r.RealPath, relPath
		}
	}
	return "", ""
}

// FolderContents returns the files directly inside folderPath if accessible to tier.
func (c *ShareCatalog) FolderContents(folderPath string, tier PermTier, revealBuddy bool) ([]FileEntry, bool) {
	if c == nil || tier == PermBanned || folderPath == "" {
		return nil, false
	}

	fid, found := c.folderByPath[folderPath]
	if !found {
		return nil, false
	}
	f := c.folders[fid]
	if f.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
		return nil, false
	}

	return c.materializeFolderEntries(f), true
}

func (c *ShareCatalog) materializeFolderEntries(f folderRecord) []FileEntry {
	if f.count == 0 {
		return nil
	}
	end := int(f.start) + int(f.count)
	if int(f.start) > len(c.files) || end > len(c.files) {
		return nil
	}
	out := make([]FileEntry, f.count)
	for i := range f.count {
		out[i] = c.entryFromRecord(c.files[f.start+i])
	}
	return out
}

// HasBuddyShares reports whether the catalog contains any buddy-tier folders or files.
func (c *ShareCatalog) HasBuddyShares() bool {
	return c != nil && (c.numBuddyFolders > 0 || c.numBuddyFiles > 0)
}

// SortedBrowseFolderIDs returns sorted public and private folder indices visible to tier
// without allocating FileEntry or FolderFiles slices.
func (c *ShareCatalog) SortedBrowseFolderIDs(tier PermTier, revealBuddy bool) (pubIDs, privIDs []uint32) {
	if c == nil || tier == PermBanned || len(c.folders) == 0 {
		return nil, nil
	}
	pubIDs = make([]uint32, 0, c.numPublicFolders)
	if revealBuddy || tier == PermBuddy {
		privIDs = make([]uint32, 0, c.numBuddyFolders)
	}
	for i, f := range c.folders {
		fid := uint32(i)
		if f.tier == PermBuddy {
			if tier == PermBuddy {
				pubIDs = append(pubIDs, fid)
			} else if revealBuddy {
				privIDs = append(privIDs, fid)
			}
			continue
		}
		pubIDs = append(pubIDs, fid)
	}
	cmpDir := func(a, b uint32) int {
		return bytes.Compare(c.dirBytes(a), c.dirBytes(b))
	}
	slices.SortFunc(pubIDs, cmpDir)
	slices.SortFunc(privIDs, cmpDir)
	return pubIDs, privIDs
}

// FolderPathBytes returns the raw UTF-8 virtual path bytes for folderID.
func (c *ShareCatalog) FolderPathBytes(folderID uint32) []byte {
	if c == nil || int(folderID) >= len(c.folders) {
		return nil
	}
	return c.dirBytes(folderID)
}

// FolderFileCount returns the number of direct files in folderID.
func (c *ShareCatalog) FolderFileCount(folderID uint32) uint32 {
	if c == nil || int(folderID) >= len(c.folders) {
		return 0
	}
	return c.folders[folderID].count
}

// ForEachFolderFile invokes fn for every file in folderID without string/slice allocations.
func (c *ShareCatalog) ForEachFolderFile(folderID uint32, fn func(name []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth, flags uint8) error) error {
	if c == nil || int(folderID) >= len(c.folders) {
		return nil
	}
	f := c.folders[folderID]
	for i := range f.count {
		rec := c.files[f.start+i]
		if err := fn(c.nameBytes(rec), rec.size, rec.duration, rec.bitrate, rec.sampleRate, rec.bitDepth, rec.flags); err != nil {
			return err
		}
	}
	return nil
}

// BrowseFolders returns sorted public and private (buddy-only) folder views visible to tier.
// Each FolderFiles.Files entry retains its full VirtPath; callers formatting wire responses
// use VirtBase when a relative filename is expected.
func (c *ShareCatalog) BrowseFolders(tier PermTier, revealBuddy bool) (publicFolders, privateFolders []FolderFiles) {
	pubIDs, privIDs := c.SortedBrowseFolderIDs(tier, revealBuddy)
	if len(pubIDs) == 0 && len(privIDs) == 0 {
		return nil, nil
	}
	if len(pubIDs) > 0 {
		publicFolders = make([]FolderFiles, len(pubIDs))
		for i, fid := range pubIDs {
			f := c.folders[fid]
			publicFolders[i] = FolderFiles{Path: string(c.dirBytes(fid)), Files: c.materializeFolderEntries(f)}
		}
	}
	if len(privIDs) > 0 {
		privateFolders = make([]FolderFiles, len(privIDs))
		for i, fid := range privIDs {
			f := c.folders[fid]
			privateFolders[i] = FolderFiles{Path: string(c.dirBytes(fid)), Files: c.materializeFolderEntries(f)}
		}
	}
	return publicFolders, privateFolders
}

// FolderList returns all sorted virtual folder paths visible to tier.
func (c *ShareCatalog) FolderList(tier PermTier, revealBuddy bool) []string {
	if c == nil || tier == PermBanned {
		return nil
	}
	out := make([]string, 0, len(c.folderByPath))
	for p, fid := range c.folderByPath {
		f := c.folders[fid]
		if f.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
			continue
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// ClonePostingsKeys returns a snapshot of all token keys in Postings.
func (c *ShareCatalog) ClonePostingsKeys() []string {
	if c == nil {
		return nil
	}
	return slices.Collect(maps.Keys(c.Postings))
}

// VirtBase returns the filename component after the last Soulseek backslash separator.
func VirtBase(virtPath string) string {
	if _, base, ok := strings.CutLast(virtPath, `\`); ok {
		return base
	}
	return virtPath
}

func stringBytesRO(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

func bytesStringRO(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func equalFoldBytes(b []byte, s string) bool {
	if len(b) != len(s) {
		return strings.EqualFold(string(b), s)
	}
	for i := range len(b) {
		ba, bb := b[i], s[i]
		if ba >= utf8.RuneSelf || bb >= utf8.RuneSelf {
			return strings.EqualFold(string(b), s)
		}
		if ba >= 'A' && ba <= 'Z' {
			ba += 'a' - 'A'
		}
		if bb >= 'A' && bb <= 'Z' {
			bb += 'a' - 'A'
		}
		if ba != bb {
			return false
		}
	}
	return true
}

// hasASCIIFoldCollision reports whether UTF-8 bytes contain the only two non-ASCII runes
// whose simple Unicode lowercase folds to ASCII (< 0x80): U+0130 ('İ') or U+212A ('K').
// All other UTF-8 multi-byte sequences never share bytes with ASCII needle matches.
func hasASCIIFoldCollision(b []byte) bool {
	for i := range len(b) {
		switch b[i] {
		case 0xC4:
			if i+1 < len(b) && b[i+1] == 0xB0 {
				return true
			}
		case 0xE2:
			if i+2 < len(b) && b[i+1] == 0x84 && b[i+2] == 0xAA {
				return true
			}
		}
	}
	return false
}

func containsFoldBytesASCII(b []byte, needleLower string) bool {
	if len(needleLower) == 0 {
		return true
	}
	if len(b) < len(needleLower) {
		return false
	}
	first := needleLower[0]
	limit := len(b) - len(needleLower)
	for i := 0; i <= limit; i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < len(needleLower); j++ {
			cj := b[i+j]
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != needleLower[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func containsFoldJoinedASCII(a []byte, sep byte, b []byte, needleLower string) bool {
	totalLen := len(a) + 1 + len(b)
	byteAt := func(idx int) byte {
		if idx < len(a) {
			return a[idx]
		}
		if idx == len(a) {
			return sep
		}
		return b[idx-len(a)-1]
	}
	first := needleLower[0]
	limit := totalLen - len(needleLower)
	for i := 0; i <= limit; i++ {
		c := byteAt(i)
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < len(needleLower); j++ {
			cj := byteAt(i + j)
			if cj >= 'A' && cj <= 'Z' {
				cj += 'a' - 'A'
			}
			if cj != needleLower[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
