// Package shares manages local share scanning, Roaring search indexing, and browse payloads.
package shares

import (
	"bytes"
	"compress/zlib"
	"maps"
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

// folderRecord indexes a single virtual folder and its direct files.
type folderRecord struct {
	tier    PermTier
	fileIDs []uint32
}

// ShareCatalog is an immutable snapshot of all shared files and search bitmaps.
type ShareCatalog struct {
	Files             []FileEntry
	Postings          map[string]*roaring.Bitmap
	BuddyMask         *roaring.Bitmap
	Roots             []ShareRoot
	BrowsePublicFrame []byte
	BrowseBuddyFrame  []byte

	realPaths         []string
	virtToID          map[string]uint32
	lowerVirtToID     map[string]uint32
	folders           map[string]folderRecord
	numPublicFolders  uint32
	numBuddyFolders   uint32
	numPublicFiles    uint32
	numBuddyFiles     uint32
	revealBuddyShares bool
}

// BrowsePublicZlib returns the zlib-compressed public SharedFileListResponse body.
func (c *ShareCatalog) BrowsePublicZlib() []byte {
	return browseBodyFromFrame(c.BrowsePublicFrame)
}

// BrowseBuddyZlib returns the zlib-compressed buddy SharedFileListResponse body.
func (c *ShareCatalog) BrowseBuddyZlib() []byte {
	return browseBodyFromFrame(c.BrowseBuddyFrame)
}

func browseBodyFromFrame(frame []byte) []byte {
	if len(frame) < 8 {
		return nil
	}
	return frame[8:]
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
	browse, _ := PackBrowseResponse(nil, nil)
	frame := encodeBrowseFrame(browse)
	return &ShareCatalog{
		Postings:          make(map[string]*roaring.Bitmap),
		virtToID:          make(map[string]uint32),
		lowerVirtToID:     make(map[string]uint32),
		folders:           make(map[string]folderRecord),
		BrowsePublicFrame: frame,
		BrowseBuddyFrame:  frame,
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

	id, found := c.virtToID[virtPath]
	if !found {
		id, found = c.lowerVirtToID[strings.ToLower(virtPath)]
		if !found {
			return "", FileEntry{}, false
		}
	}

	if int(id) >= len(c.Files) || int(id) >= len(c.realPaths) {
		return "", FileEntry{}, false
	}

	// Only buddies may download buddy-tier files (even when reveal_buddy_shares is enabled).
	if tier != PermBuddy && c.BuddyMask != nil && c.BuddyMask.Contains(id) {
		return "", FileEntry{}, false
	}

	return c.realPaths[id], c.Files[id], true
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

	out := make([]FileEntry, len(rec.fileIDs))
	for i, id := range rec.fileIDs {
		out[i] = c.Files[id]
	}
	return out, true
}

// FolderStream returns the uncompressed Soulseek folder stream ([uint32 count][FileInfo...])
// for folderPath if accessible to tier, matching slsk.FolderContentsResponse.RawFolderStream.
func (c *ShareCatalog) FolderStream(folderPath string, tier PermTier, revealBuddy bool) ([]byte, bool) {
	files, ok := c.FolderContents(folderPath, tier, revealBuddy)
	if !ok {
		return nil, false
	}
	raw := make([]byte, 0, 4+len(files)*48)
	raw = appendUint32(raw, uint32(len(files)))
	for _, f := range files {
		raw = AppendPackedFileInfo(raw, virtBase(f.VirtPath), f)
	}
	return raw, true
}

// PackFolderContentsResponse encodes and zlib-compresses a FolderContentsResponse (peer code 37) payload.
func (c *ShareCatalog) PackFolderContentsResponse(token uint32, folderPath string, tier PermTier, revealBuddy bool) ([]byte, error) {
	stream, ok := c.FolderStream(folderPath, tier, revealBuddy)

	var raw []byte
	raw = appendUint32(raw, token)
	raw = AppendPackedString(raw, folderPath)

	if ok {
		raw = appendUint32(raw, 1)
		raw = AppendPackedString(raw, folderPath)
		raw = append(raw, stream...)
	} else {
		raw = appendUint32(raw, 0)
	}

	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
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

func virtBase(virtPath string) string {
	if _, base, ok := strings.CutLast(virtPath, `\`); ok {
		return base
	}
	return virtPath
}
