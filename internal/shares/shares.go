// Package shares manages local share scanning, Roaring search indexing, and catalog lookups.
package shares

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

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

// folderRecord indexes a single virtual folder and its contiguous range in ShareCatalog.Files.
type folderRecord struct {
	tier  PermTier
	start uint32
	count uint32
}

func (r folderRecord) slice(files []FileEntry) []FileEntry {
	if r.count == 0 {
		return nil
	}
	end := int(r.start) + int(r.count)
	if int(r.start) > len(files) || end > len(files) {
		return nil
	}
	return files[r.start:end]
}

// FolderFiles pairs a virtual folder path with its direct files.
type FolderFiles struct {
	Path  string
	Files []FileEntry
}

// ShareCatalog is an immutable snapshot of all shared files and search bitmaps.
type ShareCatalog struct {
	Files     []FileEntry
	Postings  map[string]*roaring.Bitmap
	BuddyMask *roaring.Bitmap
	Roots     []ShareRoot

	byLowerVirt      map[string]uint32
	caseCollisions   map[string]uint32
	folders          map[string]folderRecord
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
		Postings:    make(map[string]*roaring.Bitmap),
		byLowerVirt: make(map[string]uint32),
		folders:     make(map[string]folderRecord),
	}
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
	if c == nil || tier == PermBanned || virtPath == "" {
		return "", FileEntry{}, false
	}

	var id uint32
	var found bool
	if c.caseCollisions != nil {
		id, found = c.caseCollisions[virtPath]
	}
	if !found {
		id, found = c.byLowerVirt[strings.ToLower(virtPath)]
		if !found {
			return "", FileEntry{}, false
		}
	}

	if int(id) >= len(c.Files) {
		return "", FileEntry{}, false
	}

	// Only buddies may download buddy-tier files (even when reveal_buddy_shares is enabled).
	if tier != PermBuddy && c.BuddyMask != nil && c.BuddyMask.Contains(id) {
		return "", FileEntry{}, false
	}

	entry = c.Files[id]
	realPath = c.realPathFor(entry.VirtPath)
	if realPath == "" {
		return "", FileEntry{}, false
	}
	return realPath, entry, true
}

func (c *ShareCatalog) realPathFor(virtPath string) string {
	for _, r := range c.Roots {
		if rel, ok := strings.CutPrefix(virtPath, r.VirtualPrefix); ok {
			parts := strings.Split(rel, `\`)
			for i, part := range parts {
				if strings.Contains(part, BackslashSentinel) {
					parts[i] = strings.ReplaceAll(part, BackslashSentinel, `\`)
				}
			}
			elem := make([]string, 0, 1+len(parts))
			elem = append(elem, r.RealPath)
			elem = append(elem, parts...)
			return filepath.Join(elem...)
		}
	}
	return ""
}

// FolderContents returns the files directly inside folderPath if accessible to tier.
func (c *ShareCatalog) FolderContents(folderPath string, tier PermTier, revealBuddy bool) ([]FileEntry, bool) {
	if c == nil || tier == PermBanned || folderPath == "" {
		return nil, false
	}

	rec, found := c.folders[folderPath]
	if !found {
		return nil, false
	}
	if rec.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
		return nil, false
	}

	return slices.Clone(rec.slice(c.Files)), true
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

	paths := slices.Collect(maps.Keys(c.folders))
	slices.Sort(paths)

	for _, p := range paths {
		rec := c.folders[p]
		if rec.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
			continue
		}
		ff := FolderFiles{Path: p, Files: rec.slice(c.Files)}
		if rec.tier == PermBuddy && tier != PermBuddy {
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
	out := make([]string, 0, len(c.folders))
	for p, rec := range c.folders {
		if rec.tier == PermBuddy && tier != PermBuddy && !revealBuddy {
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
