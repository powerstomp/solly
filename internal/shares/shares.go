// Package shares manages local share scanning, Roaring search indexing, and catalog lookups.
package shares

import (
	"bytes"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"

	"github.com/RoaringBitmap/roaring/v2"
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
	tokBuf := make([]string, 0, 16)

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

		tokBuf = AppendTokens(tokBuf[:0], strings.ToLower(it.entry.VirtPath))
		for _, tok := range tokBuf {
			bm := cat.Postings[tok]
			if bm == nil {
				bm = roaring.New()
				cat.Postings[strings.Clone(tok)] = bm
			}
			bm.Add(fileID)
		}
	}
	if hasCur {
		cat.folders[curFid].count = uint32(len(cat.files)) - cat.folders[curFid].start
	}

	for _, bm := range cat.Postings {
		bm.RunOptimize()
	}
	if cat.BuddyMask != nil {
		cat.BuddyMask.RunOptimize()
	}
	cat.files = slices.Clip(cat.files)
	cat.folders = slices.Clip(cat.folders)
	cat.dirArena = slices.Clip(cat.dirArena)
	cat.nameArena = slices.Clip(cat.nameArena)
	return cat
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

// HasSuffixToken reports whether fileID's virtual path contains any token ending with suffixLower.
func (c *ShareCatalog) HasSuffixToken(fileID uint32, suffixLower string) bool {
	if c == nil || int(fileID) >= len(c.files) || suffixLower == "" {
		return false
	}
	rec := c.files[fileID]
	dir := c.dirBytes(rec.folderID)
	name := c.nameBytes(rec)
	if hasSuffixTokensFold(dir, suffixLower) {
		return true
	}
	return hasSuffixTokensFold(name, suffixLower)
}

func hasSuffixTokensFold(b []byte, suffixLower string) bool {
	if len(b) < len(suffixLower) {
		return false
	}
	s := strings.ToLower(bytesStringRO(b))
	start := -1
	for i, r := range s {
		if IsSeparator(r) {
			if start >= 0 && len(s[start:i]) >= len(suffixLower) && strings.HasSuffix(s[start:i], suffixLower) {
				return true
			}
			start = -1
			continue
		}
		if start < 0 {
			start = i
		}
	}
	return start >= 0 && len(s[start:]) >= len(suffixLower) && strings.HasSuffix(s[start:], suffixLower)
}

// ContainsAnyPhraseFold reports whether fileID's virtual path contains any phrase in phrasesLower.
func (c *ShareCatalog) ContainsAnyPhraseFold(fileID uint32, phrasesLower []string) bool {
	if c == nil || int(fileID) >= len(c.files) || len(phrasesLower) == 0 {
		return false
	}
	rec := c.files[fileID]
	dir := c.dirBytes(rec.folderID)
	name := c.nameBytes(rec)
	for _, phrase := range phrasesLower {
		if containsFoldJoined(dir, '\\', name, phrase) {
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

// BrowseFolders returns sorted public and private (buddy-only) folder views visible to tier.
// Each FolderFiles.Files entry retains its full VirtPath; callers formatting wire responses
// use VirtBase when a relative filename is expected.
func (c *ShareCatalog) BrowseFolders(tier PermTier, revealBuddy bool) (publicFolders, privateFolders []FolderFiles) {
	if c == nil || tier == PermBanned {
		return nil, nil
	}

	paths := slices.Collect(maps.Keys(c.folderByPath))
	slices.Sort(paths)

	for _, p := range paths {
		fid := c.folderByPath[p]
		f := c.folders[fid]
		if f.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
			continue
		}
		ff := FolderFiles{Path: p, Files: c.materializeFolderEntries(f)}
		if f.tier == PermBuddy && tier != PermBuddy {
			privateFolders = append(privateFolders, ff)
		} else {
			publicFolders = append(publicFolders, ff)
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

func containsFoldJoined(a []byte, sep byte, b []byte, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	totalLen := len(a) + 1 + len(b)
	if totalLen < len(needleLower) {
		return false
	}
	for i := range len(needleLower) {
		if needleLower[i] >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(string(a)+string(sep)+string(b)), needleLower)
		}
	}
	for _, c := range a {
		if c >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(string(a)+string(sep)+string(b)), needleLower)
		}
	}
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return strings.Contains(strings.ToLower(string(a)+string(sep)+string(b)), needleLower)
		}
	}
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
