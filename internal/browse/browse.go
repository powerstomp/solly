// Package browse models remote users' shared folder trees in compact byte arenas.
package browse

import (
	"bytes"
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/powerstomp/sovlseek/internal/shares"
)

// RemoteFile describes a single file in a remote peer's shared list.
type RemoteFile struct {
	Name       string `json:"name"`
	Ext        string `json:"ext"`
	Size       uint64 `json:"size"`
	Duration   uint32 `json:"duration"`
	Bitrate    uint32 `json:"bitrate"`
	SampleRate uint32 `json:"sample_rate"`
	BitDepth   uint8  `json:"bit_depth"`
	IsVBR      bool   `json:"is_vbr"`
}

// Folder groups remote files under a shared virtual directory.
type Folder struct {
	Path      string       `json:"path"`
	IsPrivate bool         `json:"is_private"`
	Files     []RemoteFile `json:"files"`
}

const browseFlagVBR uint8 = 1 << 0

type compactFolder struct {
	pathOff   uint32
	pathLen   uint32
	fileStart uint32
	fileCount uint32
	isPrivate bool
}

// compactFile is a pointer-free 32-byte record skipped by Go GC.
type compactFile struct {
	size       uint64
	nameOff    uint32
	duration   uint32
	bitrate    uint32
	sampleRate uint32
	nameLen    uint16
	extID      uint16
	bitDepth   uint8
	flags      uint8
}

// Tree holds the parsed SharedFileListResponse for a remote user.
type Tree struct {
	Username  string
	FetchedAt time.Time

	folders   []compactFolder
	files     []compactFile
	dirArena  []byte
	nameArena []byte
	exts      []string
}

// Builder incrementally packs a remote peer's browse tree straight into compact arenas.
type Builder struct {
	username  string
	folders   []compactFolder
	files     []compactFile
	dirArena  []byte
	nameArena []byte
	exts      []string
	extByName map[string]uint16
}

// NewBuilder prepares an arena-backed browse tree builder with an optional folder capacity hint.
func NewBuilder(username string, folderCap int) *Builder {
	return &Builder{
		username:  username,
		folders:   make([]compactFolder, 0, max(folderCap, 0)),
		exts:      []string{""},
		extByName: map[string]uint16{"": 0},
	}
}

// BeginFolder reserves a folder entry and returns its index for subsequent AddFile calls.
func (b *Builder) BeginFolder(path string, isPrivate bool, fileCap int) int {
	return b.BeginFolderBytes(unsafe.Slice(unsafe.StringData(path), len(path)), isPrivate, fileCap)
}

// BeginFolderBytes reserves a folder entry from raw UTF-8 path bytes without copying path.
func (b *Builder) BeginFolderBytes(path []byte, isPrivate bool, fileCap int) int {
	if fileCap > 0 && cap(b.files)-len(b.files) < fileCap {
		b.files = slices.Grow(b.files, fileCap)
	}
	pathOff := uint32(len(b.dirArena))
	b.dirArena = append(b.dirArena, path...)
	idx := len(b.folders)
	b.folders = append(b.folders, compactFolder{
		pathOff:   pathOff,
		pathLen:   uint32(len(path)),
		fileStart: uint32(len(b.files)),
		isPrivate: isPrivate,
	})
	return idx
}

// AddFile appends one remote file into folderIdx (must be the active folder from BeginFolder).
func (b *Builder) AddFile(folderIdx int, name, ext string, size uint64, duration, bitrate, sampleRate uint32, bitDepth uint8, isVBR bool) {
	b.addFileCore(
		folderIdx,
		unsafe.Slice(unsafe.StringData(name), len(name)),
		unsafe.Slice(unsafe.StringData(ext), len(ext)),
		size, duration, bitrate, sampleRate, bitDepth, isVBR,
	)
}

// AddFileBytes appends one remote file from borrowed UTF-8 name bytes into folderIdx.
func (b *Builder) AddFileBytes(folderIdx int, name []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth uint8, isVBR bool) {
	b.addFileCore(folderIdx, name, nil, size, duration, bitrate, sampleRate, bitDepth, isVBR)
}

func (b *Builder) addFileCore(folderIdx int, name, ext []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth uint8, isVBR bool) {
	if folderIdx < 0 || folderIdx >= len(b.folders) {
		return
	}
	if len(ext) == 0 {
		if dot := bytes.LastIndexByte(name, '.'); dot >= 0 && dot+1 < len(name) {
			ext = name[dot+1:]
		}
	}
	if len(name) > 0xffff {
		name = name[:0xffff]
	}
	nameOff := uint32(len(b.nameArena))
	b.nameArena = append(b.nameArena, name...)
	var flags uint8
	if isVBR {
		flags |= browseFlagVBR
	}
	b.files = append(b.files, compactFile{
		size:       size,
		nameOff:    nameOff,
		duration:   duration,
		bitrate:    bitrate,
		sampleRate: sampleRate,
		nameLen:    uint16(len(name)),
		extID:      b.internExtBytes(ext),
		bitDepth:   bitDepth,
		flags:      flags,
	})
	b.folders[folderIdx].fileCount++
}

func (b *Builder) internExtBytes(ext []byte) uint16 {
	if len(ext) == 0 {
		return 0
	}
	var stack [32]byte
	if len(ext) <= len(stack) {
		ascii := true
		for i, c := range ext {
			if c >= utf8.RuneSelf {
				ascii = false
				break
			}
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			stack[i] = c
		}
		if ascii {
			lower := stack[:len(ext)]
			if id, ok := b.extByName[string(lower)]; ok {
				return id
			}
			if len(b.exts) >= 0xffff {
				return 0
			}
			id := uint16(len(b.exts))
			s := string(lower)
			b.exts = append(b.exts, s)
			b.extByName[s] = id
			return id
		}
	}
	lowerStr := strings.ToLower(string(ext))
	if id, ok := b.extByName[lowerStr]; ok {
		return id
	}
	if len(b.exts) >= 0xffff {
		return 0
	}
	id := uint16(len(b.exts))
	b.exts = append(b.exts, lowerStr)
	b.extByName[lowerStr] = id
	return id
}

// Build finalizes folder and per-folder file sorting and returns the immutable compact Tree.
func (b *Builder) Build() *Tree {
	for i := range b.folders {
		f := b.folders[i]
		if f.fileCount > 1 {
			sub := b.files[f.fileStart : f.fileStart+f.fileCount]
			slices.SortFunc(sub, func(x, y compactFile) int {
				nx := b.nameArena[x.nameOff : x.nameOff+uint32(x.nameLen)]
				ny := b.nameArena[y.nameOff : y.nameOff+uint32(y.nameLen)]
				return bytes.Compare(nx, ny)
			})
		}
	}
	slices.SortFunc(b.folders, func(x, y compactFolder) int {
		px := b.dirArena[x.pathOff : x.pathOff+x.pathLen]
		py := b.dirArena[y.pathOff : y.pathOff+y.pathLen]
		if c := bytes.Compare(px, py); c != 0 {
			return c
		}
		if x.isPrivate == y.isPrivate {
			return 0
		}
		if x.isPrivate {
			return 1
		}
		return -1
	})
	return &Tree{
		Username:  b.username,
		FetchedAt: time.Now().UTC(),
		folders:   slices.Clip(b.folders),
		files:     slices.Clip(b.files),
		dirArena:  slices.Clip(b.dirArena),
		nameArena: slices.Clip(b.nameArena),
		exts:      slices.Clip(b.exts),
	}
}

// NewTree constructs a sorted compact Tree from folders.
func NewTree(username string, folders []Folder) *Tree {
	b := NewBuilder(username, len(folders))
	for _, f := range folders {
		fi := b.BeginFolder(f.Path, f.IsPrivate, len(f.Files))
		for _, rf := range f.Files {
			b.AddFile(fi, rf.Name, rf.Ext, rf.Size, rf.Duration, rf.Bitrate, rf.SampleRate, rf.BitDepth, rf.IsVBR)
		}
	}
	return b.Build()
}

// TreeStats summarizes folder, file, and byte totals in a Browse Tree.
type TreeStats struct {
	NumFolders        int    `json:"num_folders"`
	NumPublicFolders  int    `json:"num_public_folders"`
	NumPrivateFolders int    `json:"num_private_folders"`
	NumFiles          int    `json:"num_files"`
	TotalSize         uint64 `json:"total_size"`
}

// SearchMatch pairs a matching RemoteFile with its containing folder path and privacy flag.
type SearchMatch struct {
	FolderPath string     `json:"folder_path"`
	IsPrivate  bool       `json:"is_private"`
	File       RemoteFile `json:"file"`
}

// FolderCount returns the number of folders in t.
func (t *Tree) FolderCount() int {
	if t == nil {
		return 0
	}
	return len(t.folders)
}

func (t *Tree) dirBytes(f compactFolder) []byte {
	return t.dirArena[f.pathOff : f.pathOff+f.pathLen]
}

func (t *Tree) nameBytes(cf compactFile) []byte {
	return t.nameArena[cf.nameOff : cf.nameOff+uint32(cf.nameLen)]
}

func (t *Tree) extString(extID uint16) string {
	if int(extID) >= len(t.exts) {
		return ""
	}
	return t.exts[extID]
}

func (t *Tree) materializeFile(cf compactFile) RemoteFile {
	return RemoteFile{
		Name:       string(t.nameBytes(cf)),
		Ext:        t.extString(cf.extID),
		Size:       cf.size,
		Duration:   cf.duration,
		Bitrate:    cf.bitrate,
		SampleRate: cf.sampleRate,
		BitDepth:   cf.bitDepth,
		IsVBR:      cf.flags&browseFlagVBR != 0,
	}
}

func (t *Tree) materializeFolderFiles(f compactFolder) []RemoteFile {
	if f.fileCount == 0 {
		return []RemoteFile{}
	}
	slice := t.files[f.fileStart : f.fileStart+f.fileCount]
	out := make([]RemoteFile, len(slice))
	for i, cf := range slice {
		out[i] = t.materializeFile(cf)
	}
	return out
}

func (t *Tree) materializeFolder(f compactFolder) Folder {
	return Folder{
		Path:      string(t.dirBytes(f)),
		IsPrivate: f.isPrivate,
		Files:     t.materializeFolderFiles(f),
	}
}

func (t *Tree) lowerBoundPath(path string) int {
	target := unsafe.Slice(unsafe.StringData(path), len(path))
	lo, hi := 0, len(t.folders)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if bytes.Compare(t.dirBytes(t.folders[mid]), target) < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// Stats computes folder, file, and byte totals for t without heap allocations.
func (t *Tree) Stats() TreeStats {
	if t == nil {
		return TreeStats{}
	}
	var s TreeStats
	s.NumFolders = len(t.folders)
	for _, f := range t.folders {
		if f.isPrivate {
			s.NumPrivateFolders++
		} else {
			s.NumPublicFolders++
		}
		s.NumFiles += int(f.fileCount)
	}
	for _, cf := range t.files {
		s.TotalSize += cf.size
	}
	return s
}

// GetFolder returns the folder matching path, if present, via O(log F) binary search.
func (t *Tree) GetFolder(path string) (Folder, bool) {
	if t == nil {
		return Folder{}, false
	}
	idx := t.lowerBoundPath(path)
	if idx < len(t.folders) && string(t.dirBytes(t.folders[idx])) == path {
		return t.materializeFolder(t.folders[idx]), true
	}
	return Folder{}, false
}

// ListFolders returns folders matching path, optionally including descendant subfolders.
// An empty path with recursive=true returns all folders; with recursive=false it returns root folders.
func (t *Tree) ListFolders(path string, recursive bool) []Folder {
	if t == nil {
		return nil
	}
	if path == "" {
		if recursive {
			out := make([]Folder, len(t.folders))
			for i, f := range t.folders {
				out[i] = t.materializeFolder(f)
			}
			return out
		}
		var roots []Folder
		for _, f := range t.folders {
			if bytes.IndexByte(t.dirBytes(f), '\\') < 0 {
				roots = append(roots, t.materializeFolder(f))
			}
		}
		return roots
	}

	var out []Folder
	idx := t.lowerBoundPath(path)
	for i := idx; i < len(t.folders); i++ {
		d := t.dirBytes(t.folders[i])
		if len(d) != len(path) || string(d) != path {
			break
		}
		out = append(out, t.materializeFolder(t.folders[i]))
	}
	if !recursive {
		return out
	}

	prefix := path + `\`
	prefixBytes := unsafe.Slice(unsafe.StringData(prefix), len(prefix))
	pIdx := t.lowerBoundPath(prefix)
	for i := pIdx; i < len(t.folders); i++ {
		d := t.dirBytes(t.folders[i])
		if !bytes.HasPrefix(d, prefixBytes) {
			break
		}
		out = append(out, t.materializeFolder(t.folders[i]))
	}
	return out
}

// DirectChildren returns immediate child folder paths and direct files under parentPath.
// When parentPath is "", it returns unique top-level root folder names.
func (t *Tree) DirectChildren(parentPath string) (subfolders []string, files []RemoteFile) {
	if t == nil {
		return nil, nil
	}

	seenDirs := make(map[string]struct{})
	if parentPath == "" {
		for _, f := range t.folders {
			d := t.dirBytes(f)
			if len(d) == 0 {
				files = append(files, t.materializeFolderFiles(f)...)
				continue
			}
			top, _, _ := bytes.Cut(d, []byte{'\\'})
			seenDirs[string(top)] = struct{}{}
		}
		subfolders = slices.Collect(maps.Keys(seenDirs))
		slices.Sort(subfolders)
		return subfolders, files
	}

	idx := t.lowerBoundPath(parentPath)
	for i := idx; i < len(t.folders); i++ {
		d := t.dirBytes(t.folders[i])
		if len(d) != len(parentPath) || string(d) != parentPath {
			break
		}
		files = append(files, t.materializeFolderFiles(t.folders[i])...)
	}

	prefix := parentPath + `\`
	prefixBytes := unsafe.Slice(unsafe.StringData(prefix), len(prefix))
	pIdx := t.lowerBoundPath(prefix)
	for i := pIdx; i < len(t.folders); i++ {
		d := t.dirBytes(t.folders[i])
		if !bytes.HasPrefix(d, prefixBytes) {
			break
		}
		rest := d[len(prefixBytes):]
		if len(rest) == 0 {
			continue
		}
		var child string
		if subSep := bytes.IndexByte(rest, '\\'); subSep >= 0 {
			child = string(d[:len(prefixBytes)+subSep])
		} else {
			child = string(d)
		}
		seenDirs[child] = struct{}{}
	}
	subfolders = slices.Collect(maps.Keys(seenDirs))
	slices.Sort(subfolders)
	return subfolders, files
}

// Search searches t for files matching query (supporting -exclude and *suffix terms).
// A limit <= 0 returns all matches.
func (t *Tree) Search(query string, limit int) []SearchMatch {
	if t == nil {
		return nil
	}
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}

	var includes, excludes, suffixes []string
	for _, w := range words {
		switch {
		case strings.HasPrefix(w, "-") && len(w) > 1:
			excludes = append(excludes, w[1:])
		case strings.HasPrefix(w, "*") && len(w) > 1:
			suffixes = append(suffixes, w[1:])
		default:
			includes = append(includes, w)
		}
	}
	if len(includes) == 0 && len(suffixes) == 0 {
		return nil
	}
	// Check longer/more selective include terms first so non-matching folders & files reject early.
	slices.SortFunc(includes, func(a, b string) int {
		return cmp.Compare(len(b), len(a))
	})

	var (
		matches      []SearchMatch
		tokenBuf     []string
		scratch      []byte
		dirLower     []byte
		joinedBuf    []byte
		nameLowerBuf []byte
	)
	for _, folder := range t.folders {
		dir := t.dirBytes(folder)
		dirLowerReady := false
		dirMatches := func(needleLower string) bool {
			return containsFoldBytesScratch(dir, needleLower, &dirLower, &dirLowerReady)
		}
		if dirContainsAnyFoldScratch(excludes, dirMatches) {
			continue
		}

		// Evaluate folder-level include/exclude hits once per folder instead of per file.
		var folderIncMask uint64
		if len(includes) <= 64 {
			for idx, inc := range includes {
				if !strings.ContainsRune(inc, '\\') && dirMatches(inc) {
					folderIncMask |= uint64(1) << idx
				}
			}
		}

		end := folder.fileStart + folder.fileCount
		for _, cf := range t.files[folder.fileStart:end] {
			name := t.nameBytes(cf)
			if !matchesBrowseArenaFast(dir, name, excludes, includes, folderIncMask, suffixes, &tokenBuf, &scratch, &dirLower, &dirLowerReady, &joinedBuf, &nameLowerBuf) {
				continue
			}
			matches = append(matches, SearchMatch{
				FolderPath: string(dir),
				IsPrivate:  folder.isPrivate,
				File:       t.materializeFile(cf),
			})
			if limit > 0 && len(matches) >= limit {
				return matches
			}
		}
	}
	return matches
}

func dirContainsAnyFoldScratch(excludes []string, dirMatches func(string) bool) bool {
	for _, exc := range excludes {
		if !strings.ContainsRune(exc, '\\') && dirMatches(exc) {
			return true
		}
	}
	return false
}

func matchesBrowseArenaFast(
	dir, name []byte,
	excludes, includes []string,
	folderIncMask uint64,
	suffixes []string,
	tokBuf *[]string,
	scratch, dirLower *[]byte,
	dirLowerReady *bool,
	joinedBuf, nameLowerBuf *[]byte,
) bool {
	nameLowerReady := false
	for _, exc := range excludes {
		if strings.ContainsRune(exc, '\\') {
			if containsFoldJoinedScratch(dir, '\\', name, exc, dirLower, dirLowerReady, joinedBuf) {
				return false
			}
		} else if containsFoldBytesScratch(name, exc, nameLowerBuf, &nameLowerReady) {
			return false
		}
	}

	for idx, inc := range includes {
		if idx < 64 && folderIncMask&(uint64(1)<<idx) != 0 {
			continue
		}
		if strings.ContainsRune(inc, '\\') {
			if !containsFoldJoinedScratch(dir, '\\', name, inc, dirLower, dirLowerReady, joinedBuf) {
				return false
			}
		} else if !containsFoldBytesScratch(name, inc, nameLowerBuf, &nameLowerReady) {
			// Skip re-checking dir when folderIncMask already checked idx < 64.
			if idx < 64 || !containsFoldBytesScratch(dir, inc, dirLower, dirLowerReady) {
				return false
			}
		}
	}

	if len(suffixes) > 0 {
		*scratch = append((*scratch)[:0], dir...)
		*scratch = append(*scratch, '\\')
		*scratch = append(*scratch, name...)
		appendLowerBytes(joinedBuf, *scratch)
		*tokBuf = shares.AppendTokens((*tokBuf)[:0], bytesStringRO(*joinedBuf))
		for _, suf := range suffixes {
			found := false
			for _, tok := range *tokBuf {
				if strings.HasSuffix(tok, suf) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func appendLowerBytes(dst *[]byte, src []byte) {
	buf := (*dst)[:0]
	if cap(buf) < len(src) {
		buf = make([]byte, 0, len(src))
	}
	for i := 0; i < len(src); {
		b := src[i]
		if b < utf8.RuneSelf {
			buf = append(buf, asciiLower(b))
			i++
			continue
		}
		r, sz := utf8.DecodeRune(src[i:])
		buf = utf8.AppendRune(buf, unicode.ToLower(r))
		i += sz
	}
	*dst = buf
}

func bytesStringRO(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func containsFoldBytesScratch(s []byte, needleLower string, lowerCache *[]byte, lowerReady *bool) bool {
	if needleLower == "" {
		return true
	}
	if len(s) < len(needleLower) && !hasNonASCIIBytes(s) {
		return false
	}
	if hasNonASCII(needleLower) || hasNonASCIIBytes(s) {
		if !*lowerReady {
			appendLowerBytes(lowerCache, s)
			*lowerReady = true
		}
		return bytes.Contains(*lowerCache, unsafe.Slice(unsafe.StringData(needleLower), len(needleLower)))
	}
	first := needleLower[0]
	limit := len(s) - len(needleLower)
	for i := 0; i <= limit; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		match := true
		for j := 1; j < len(needleLower); j++ {
			if asciiLower(s[i+j]) != needleLower[j] {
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

func containsFoldJoinedScratch(a []byte, sep byte, b []byte, needleLower string, _ *[]byte, _ *bool, scratch *[]byte) bool {
	if needleLower == "" {
		return true
	}
	*scratch = append((*scratch)[:0], a...)
	*scratch = append(*scratch, sep)
	*scratch = append(*scratch, b...)
	ready := false
	var lowered []byte
	if hasNonASCII(needleLower) || hasNonASCIIBytes(*scratch) {
		appendLowerBytes(&lowered, *scratch)
		return bytes.Contains(lowered, unsafe.Slice(unsafe.StringData(needleLower), len(needleLower)))
	}
	return containsFoldBytesScratch(*scratch, needleLower, &lowered, &ready)
}

func hasNonASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func hasNonASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// ApproxBytes returns the approximate heap memory held by t's backing slices and arenas.
func (t *Tree) ApproxBytes() int64 {
	if t == nil {
		return 0
	}
	total := int64(cap(t.folders))*int64(unsafe.Sizeof(compactFolder{})) +
		int64(cap(t.files))*int64(unsafe.Sizeof(compactFile{})) +
		int64(cap(t.dirArena)) +
		int64(cap(t.nameArena)) +
		int64(cap(t.exts))*int64(unsafe.Sizeof(""))
	for _, s := range t.exts {
		total += int64(len(s))
	}
	return total
}

// ManagerConfig bounds in-memory browse cache capacity and idle lifetime.
type ManagerConfig struct {
	MaxTrees int
	MaxBytes int64
	IdleTTL  time.Duration
	Now      func() time.Time
}

// CachedUser describes one cached browse tree and its resource footprint.
type CachedUser struct {
	Username    string    `json:"username"`
	FetchedAt   time.Time `json:"fetched_at"`
	LastUsedAt  time.Time `json:"last_used_at"`
	NumFolders  int       `json:"num_folders"`
	NumFiles    int       `json:"num_files"`
	TotalSize   uint64    `json:"total_size"`
	ApproxBytes int64     `json:"approx_bytes"`
}

type cacheEntry struct {
	tree        *Tree
	stats       TreeStats
	approxBytes int64
	lastUsed    time.Time
}

// Manager caches parsed remote browse trees keyed by username with optional LRU and idle TTL eviction.
type Manager struct {
	mu    sync.Mutex
	cfg   ManagerConfig
	trees map[string]*cacheEntry
	total int64
}

// NewManager creates an unbounded browse tree manager.
func NewManager() *Manager {
	return NewManagerWithConfig(ManagerConfig{})
}

// NewManagerWithConfig creates a browse tree manager with bounded LRU, byte budget, and idle TTL eviction.
func NewManagerWithConfig(cfg ManagerConfig) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Manager{
		cfg:   cfg,
		trees: make(map[string]*cacheEntry),
	}
}

func (m *Manager) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now()
	}
	return time.Now()
}

func (m *Manager) isExpired(entry *cacheEntry, now time.Time) bool {
	return m.cfg.IdleTTL > 0 && now.Sub(entry.lastUsed) >= m.cfg.IdleTTL
}

func (m *Manager) deleteLocked(username string) bool {
	entry, ok := m.trees[username]
	if !ok {
		return false
	}
	m.total -= entry.approxBytes
	delete(m.trees, username)
	return true
}

func (m *Manager) pruneExpiredLocked(now time.Time) int {
	if m.cfg.IdleTTL <= 0 {
		return 0
	}
	removed := 0
	for user, entry := range m.trees {
		if m.isExpired(entry, now) {
			m.total -= entry.approxBytes
			delete(m.trees, user)
			removed++
		}
	}
	return removed
}

func (m *Manager) evictOverBudgetLocked(keepUser string) {
	for {
		overCount := m.cfg.MaxTrees > 0 && len(m.trees) > m.cfg.MaxTrees
		overBytes := m.cfg.MaxBytes > 0 && m.total > m.cfg.MaxBytes && len(m.trees) > 1
		if !overCount && !overBytes {
			return
		}
		var oldestUser string
		var oldestTime time.Time
		for user, entry := range m.trees {
			if user == keepUser && len(m.trees) > 1 {
				continue
			}
			if oldestUser == "" || entry.lastUsed.Before(oldestTime) {
				oldestUser = user
				oldestTime = entry.lastUsed
			}
		}
		if oldestUser == "" {
			return
		}
		m.deleteLocked(oldestUser)
	}
}

// Set stores or replaces the cached browse tree for tree.Username and enforces cache bounds.
func (m *Manager) Set(tree *Tree) {
	if tree == nil || tree.Username == "" {
		return
	}
	now := m.now()
	entry := &cacheEntry{
		tree:        tree,
		stats:       tree.Stats(),
		approxBytes: tree.ApproxBytes(),
		lastUsed:    now,
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	if prev, ok := m.trees[tree.Username]; ok {
		m.total -= prev.approxBytes
	}
	m.trees[tree.Username] = entry
	m.total += entry.approxBytes
	m.evictOverBudgetLocked(tree.Username)
}

// Get retrieves the cached browse tree for username and refreshes its LRU timestamp.
func (m *Manager) Get(username string) (*Tree, bool) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.trees[username]
	if !ok {
		return nil, false
	}
	if m.isExpired(entry, now) {
		m.deleteLocked(username)
		return nil, false
	}
	entry.lastUsed = now
	return entry.tree, true
}

// Remove deletes the cached browse tree for username.
func (m *Manager) Remove(username string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteLocked(username)
}

// Clear removes all cached browse trees.
func (m *Manager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.trees)
	m.total = 0
}

// PruneExpired drops all cached browse trees that have exceeded IdleTTL.
func (m *Manager) PruneExpired() int {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pruneExpiredLocked(now)
}

// ListCached returns cached browse tree metadata ordered most-recently-used first.
func (m *Manager) ListCached() []CachedUser {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	out := make([]CachedUser, 0, len(m.trees))
	for user, entry := range m.trees {
		out = append(out, CachedUser{
			Username:    user,
			FetchedAt:   entry.tree.FetchedAt,
			LastUsedAt:  entry.lastUsed,
			NumFolders:  entry.stats.NumFolders,
			NumFiles:    entry.stats.NumFiles,
			TotalSize:   entry.stats.TotalSize,
			ApproxBytes: entry.approxBytes,
		})
	}
	slices.SortFunc(out, func(a, b CachedUser) int {
		if c := b.LastUsedAt.Compare(a.LastUsedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Username, b.Username)
	})
	return out
}

// ListUsers returns sorted usernames currently cached in the manager.
func (m *Manager) ListUsers() []string {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	users := make([]string, 0, len(m.trees))
	for user := range m.trees {
		users = append(users, user)
	}
	slices.Sort(users)
	return users
}
