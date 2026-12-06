// Package browse models remote users' shared folder trees in compact byte arenas.
package browse

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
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
	if folderIdx < 0 || folderIdx >= len(b.folders) {
		return
	}
	if ext == "" {
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 && dot+1 < len(name) {
			ext = strings.ToLower(name[dot+1:])
		}
	} else {
		ext = strings.ToLower(ext)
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
		extID:      b.internExt(ext),
		bitDepth:   bitDepth,
		flags:      flags,
	})
	b.folders[folderIdx].fileCount++
}

func (b *Builder) internExt(ext string) uint16 {
	if id, ok := b.extByName[ext]; ok {
		return id
	}
	if len(b.exts) >= 0xffff {
		return 0
	}
	id := uint16(len(b.exts))
	b.exts = append(b.exts, strings.Clone(ext))
	b.extByName[b.exts[id]] = id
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

	var matches []SearchMatch
	var tokenBuf []string
	for _, folder := range t.folders {
		dir := t.dirBytes(folder)
		if dirContainsAnyFold(dir, excludes) {
			continue
		}
		end := folder.fileStart + folder.fileCount
		for _, cf := range t.files[folder.fileStart:end] {
			name := t.nameBytes(cf)
			if !matchesBrowseArena(dir, name, excludes, includes, suffixes, &tokenBuf) {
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

func dirContainsAnyFold(dir []byte, excludes []string) bool {
	if len(excludes) == 0 {
		return false
	}
	for _, exc := range excludes {
		if containsFoldBytes(dir, exc) {
			return true
		}
	}
	return false
}

func matchesBrowseArena(dir, name []byte, excludes, includes, suffixes []string, tokBuf *[]string) bool {
	for _, exc := range excludes {
		if containsFoldJoined(dir, '\\', name, exc) {
			return false
		}
	}
	for _, inc := range includes {
		if !containsFoldJoined(dir, '\\', name, inc) {
			return false
		}
	}
	if len(suffixes) > 0 {
		full := make([]byte, 0, len(dir)+1+len(name))
		full = append(full, dir...)
		full = append(full, '\\')
		full = append(full, name...)
		*tokBuf = shares.AppendTokens((*tokBuf)[:0], strings.ToLower(string(full)))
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

func containsFoldBytes(s []byte, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	if len(s) < len(needleLower) {
		return false
	}
	if hasNonASCII(needleLower) || hasNonASCIIBytes(s) {
		return strings.Contains(strings.ToLower(string(s)), needleLower)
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

func containsFoldJoined(a []byte, sep byte, b []byte, needleLower string) bool {
	if needleLower == "" {
		return true
	}
	totalLen := len(a) + 1 + len(b)
	if totalLen < len(needleLower) {
		return false
	}
	if hasNonASCII(needleLower) || hasNonASCIIBytes(a) || hasNonASCIIBytes(b) {
		return strings.Contains(strings.ToLower(string(a)+string(sep)+string(b)), needleLower)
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
		if asciiLower(byteAt(i)) != first {
			continue
		}
		match := true
		for j := 1; j < len(needleLower); j++ {
			if asciiLower(byteAt(i+j)) != needleLower[j] {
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

// Manager caches parsed remote browse trees keyed by username.
type Manager struct {
	mu    sync.RWMutex
	trees map[string]*Tree
}

// NewManager creates an empty browse tree manager.
func NewManager() *Manager {
	return &Manager{
		trees: make(map[string]*Tree),
	}
}

// Set stores or replaces the cached browse tree for tree.Username.
func (m *Manager) Set(tree *Tree) {
	if tree == nil || tree.Username == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trees[tree.Username] = tree
}

// Get retrieves the cached browse tree for username.
func (m *Manager) Get(username string) (*Tree, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.trees[username]
	return t, ok
}

// Remove deletes the cached browse tree for username.
func (m *Manager) Remove(username string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.trees[username]; !ok {
		return false
	}
	delete(m.trees, username)
	return true
}

// ListUsers returns sorted usernames currently cached in the manager.
func (m *Manager) ListUsers() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	users := slices.Collect(maps.Keys(m.trees))
	slices.Sort(users)
	return users
}
