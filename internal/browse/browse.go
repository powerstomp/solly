// Package browse models remote users' shared folder trees.
package browse

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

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

// Tree holds the parsed SharedFileListResponse for a remote user.
type Tree struct {
	Username  string    `json:"username"`
	FetchedAt time.Time `json:"fetched_at"`
	Folders   []Folder  `json:"folders"`
}

// NewTree constructs a sorted Tree from folders.
func NewTree(username string, folders []Folder) *Tree {
	copied := make([]Folder, len(folders))
	for i, f := range folders {
		files := slices.Clone(f.Files)
		slices.SortFunc(files, func(a, b RemoteFile) int {
			return strings.Compare(a.Name, b.Name)
		})
		copied[i] = Folder{
			Path:      f.Path,
			IsPrivate: f.IsPrivate,
			Files:     files,
		}
	}
	slices.SortFunc(copied, func(a, b Folder) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.IsPrivate == b.IsPrivate {
			return 0
		}
		if a.IsPrivate {
			return 1
		}
		return -1
	})
	return &Tree{
		Username:  username,
		FetchedAt: time.Now().UTC(),
		Folders:   copied,
	}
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

// Stats computes folder, file, and byte totals for t.
func (t *Tree) Stats() TreeStats {
	if t == nil {
		return TreeStats{}
	}
	var s TreeStats
	s.NumFolders = len(t.Folders)
	for _, f := range t.Folders {
		if f.IsPrivate {
			s.NumPrivateFolders++
		} else {
			s.NumPublicFolders++
		}
		s.NumFiles += len(f.Files)
		for _, rf := range f.Files {
			s.TotalSize += rf.Size
		}
	}
	return s
}

// GetFolder returns the folder matching path, if present.
func (t *Tree) GetFolder(path string) (Folder, bool) {
	if t == nil {
		return Folder{}, false
	}
	for _, f := range t.Folders {
		if f.Path == path {
			return f, true
		}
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
			return slices.Clone(t.Folders)
		}
		var roots []Folder
		for _, f := range t.Folders {
			if !strings.ContainsRune(f.Path, '\\') {
				roots = append(roots, f)
			}
		}
		return roots
	}

	prefix := path + `\`
	var out []Folder
	for _, f := range t.Folders {
		if f.Path == path || (recursive && strings.HasPrefix(f.Path, prefix)) {
			out = append(out, f)
		}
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
		for _, f := range t.Folders {
			if f.Path == "" {
				files = append(files, f.Files...)
				continue
			}
			top := f.Path
			if idx := strings.IndexByte(top, '\\'); idx >= 0 {
				top = top[:idx]
			}
			seenDirs[top] = struct{}{}
		}
		subfolders = slices.Collect(maps.Keys(seenDirs))
		slices.Sort(subfolders)
		return subfolders, files
	}

	prefix := parentPath + `\`
	for _, f := range t.Folders {
		if f.Path == parentPath {
			files = append(files, f.Files...)
			continue
		}
		if !strings.HasPrefix(f.Path, prefix) {
			continue
		}
		rest := f.Path[len(prefix):]
		if rest == "" {
			continue
		}
		child := f.Path
		if sub, _, ok := strings.Cut(rest, `\`); ok {
			child = prefix + sub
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
	for _, folder := range t.Folders {
		for _, file := range folder.Files {
			fullLower := strings.ToLower(folder.Path + `\` + file.Name)
			if !matchesBrowseQuery(fullLower, includes, excludes, suffixes) {
				continue
			}
			matches = append(matches, SearchMatch{
				FolderPath: folder.Path,
				IsPrivate:  folder.IsPrivate,
				File:       file,
			})
			if limit > 0 && len(matches) >= limit {
				return matches
			}
		}
	}
	return matches
}

func matchesBrowseQuery(fullLower string, includes, excludes, suffixes []string) bool {
	for _, exc := range excludes {
		if strings.Contains(fullLower, exc) {
			return false
		}
	}
	for _, inc := range includes {
		if !strings.Contains(fullLower, inc) {
			return false
		}
	}
	if len(suffixes) > 0 {
		tokens := shares.Tokenize(fullLower)
		for _, suf := range suffixes {
			found := false
			for _, tok := range tokens {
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
