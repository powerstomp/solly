package shares

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/RoaringBitmap/roaring/v2"
)

// AudioMeta holds the Soulseek-relevant audio attributes for a single file.
type AudioMeta struct {
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	BitDepth   uint8
	Flags      uint8
}

// CachedMetadata represents one row in file_metadata_cache.
type CachedMetadata struct {
	RealPath string
	MtimeNs  int64
	Size     uint64
	AudioMeta
}

// MetadataCache provides cached audio metadata lookups and batch persistence.
type MetadataCache interface {
	GetMetadata(ctx context.Context, realPath string) (CachedMetadata, bool, error)
	PutMetadataBatch(ctx context.Context, items []CachedMetadata) error
}

// MetadataBulkLoader is an optional extension of MetadataCache for single-query preloading.
type MetadataBulkLoader interface {
	LoadAllMetadata(ctx context.Context) (map[string]CachedMetadata, error)
}

// MetadataParser extracts Soulseek audio metadata from a local file path.
type MetadataParser interface {
	ParseAudio(path string) (AudioMeta, error)
}

// ScanOptions configures a share scan.
type ScanOptions struct {
	Roots []ShareRoot
	// Filters uses nicotine-plus share_filters syntax (e.g. ".*", ".*\\", "Thumbs.db").
	// If nil, DefaultShareFilters() is used; pass an empty non-nil slice to disable filtering.
	Filters       []string
	IncludeHidden bool
}

// DefaultShareFilters returns the default nicotine-plus share exclusion patterns.
func DefaultShareFilters() []string {
	return []string{
		".*",
		`.*\`,
		`@eaDir\`,
		`#recycle\`,
		`#snapshot\`,
		"desktop.ini",
		"Thumbs.db",
	}
}

// NormalizeVirtualName sanitizes a virtual share root name for Soulseek paths.
func NormalizeVirtualName(name string) string {
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.Trim(name, ` "`)
	if name == "" {
		return "Shared"
	}
	if name == "." || name == ".." {
		return strings.ReplaceAll(name, ".", "_")
	}
	return name
}

// Scanner walks configured ShareRoots and builds immutable ShareCatalog snapshots.
type Scanner struct {
	cache  MetadataCache
	parser MetadataParser
}

// NewScanner creates a share scanner backed by optional MetadataCache and MetadataParser.
func NewScanner(cache MetadataCache, parser MetadataParser) *Scanner {
	return &Scanner{
		cache:  cache,
		parser: parser,
	}
}

// RescanAndSwap scans opts and atomically swaps the resulting catalog into store.
func (s *Scanner) RescanAndSwap(ctx context.Context, store *Store, opts ScanOptions) (*ShareCatalog, error) {
	cat, err := s.Scan(ctx, opts)
	if err != nil {
		return nil, err
	}
	store.Swap(cat)
	cat.files = slices.Clip(cat.files)
	cat.folders = slices.Clip(cat.folders)
	cat.dirArena = slices.Clip(cat.dirArena)
	cat.nameArena = slices.Clip(cat.nameArena)

	return cat, nil
}

// Scan walks opts.Roots, checks metadata cache hits, parses misses, builds Roaring postings
// and folder indexes, and returns the immutable ShareCatalog.
func (s *Scanner) Scan(ctx context.Context, opts ScanOptions) (*ShareCatalog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	filters := opts.Filters
	if filters == nil {
		filters = DefaultShareFilters()
	}
	fileRe, folderRe := compileShareFilters(filters)

	var preloaded map[string]CachedMetadata
	if bulk, ok := s.cache.(MetadataBulkLoader); ok && s.cache != nil {
		loaded, err := bulk.LoadAllMetadata(ctx)
		if err != nil {
			return nil, err
		}
		preloaded = loaded
	}

	cat := emptyCatalog()

	type pendingMeta struct {
		fileID   uint32
		realPath string
		mtimeNs  int64
		size     uint64
	}
	var pendingParse []pendingMeta
	var dirtyCache []CachedMetadata
	tokBuf := make([]string, 0, 32)

	seenNames := make(map[string]struct{})
	visitedDirs := make(map[string]struct{})
	seenFiles := make(map[string]struct{})

	orderedRoots := orderRoots(opts.Roots)

	for _, root := range orderedRoots {
		if root.Tier == PermBanned || root.RealPath == "" {
			continue
		}
		cleanReal := filepath.Clean(root.RealPath)
		info, err := os.Stat(cleanReal)
		if err != nil || !info.IsDir() {
			continue
		}
		if _, dupDir := visitedDirs[cleanReal]; dupDir {
			continue
		}

		vName := root.VirtualName
		if vName == "" {
			vName = filepath.Base(cleanReal)
		}
		vName = NormalizeVirtualName(vName)
		if _, dupName := seenNames[vName]; dupName {
			continue
		}
		seenNames[vName] = struct{}{}

		normalizedRoot := ShareRoot{
			VirtualName:   vName,
			VirtualPrefix: vName + `\`,
			RealPath:      cleanReal,
			Tier:          root.Tier,
		}
		cat.Roots = append(cat.Roots, normalizedRoot)

		type dirWork struct {
			realPath string
			virtPath string
		}
		stack := []dirWork{{realPath: cleanReal, virtPath: vName}}

		for len(stack) > 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]

			if _, seen := visitedDirs[cur.realPath]; seen {
				continue
			}
			visitedDirs[cur.realPath] = struct{}{}

			if _, seen := cat.folderByPath[cur.virtPath]; seen {
				continue
			}

			entries, err := os.ReadDir(cur.realPath)
			if err != nil {
				continue
			}

			type pendingFile struct {
				realPath    string
				escapedName string
				virtPath    string
				info        fs.FileInfo
			}
			var subdirs []dirWork
			var files []pendingFile

			for _, de := range entries {
				name := de.Name()
				if name == "" {
					continue
				}
				typ := de.Type()

				// Skip symlinks to match filepath.WalkDir safety and prevent cycles.
				if typ&fs.ModeSymlink != 0 {
					continue
				}

				escapedName := name
				if strings.IndexByte(name, '\\') >= 0 {
					escapedName = strings.ReplaceAll(name, `\`, BackslashSentinel)
				}
				virtChild := cur.virtPath + `\` + escapedName

				if typ.IsDir() {
					if folderRe != nil && folderRe.MatchString(`\`+virtChild+`\`) {
						continue
					}
					if !opts.IncludeHidden && isHiddenDirEntry(de) {
						continue
					}
					subdirs = append(subdirs, dirWork{realPath: filepath.Join(cur.realPath, name), virtPath: virtChild})
					continue
				}
				if typ != 0 && !typ.IsRegular() {
					continue
				}
				if typ.IsRegular() && fileRe != nil && fileRe.MatchString(`\`+virtChild) {
					continue
				}

				entryInfo, err := de.Info()
				if err != nil {
					continue
				}
				if !opts.IncludeHidden && isHiddenEntry(entryInfo) {
					continue
				}
				if typ == 0 && entryInfo.IsDir() {
					if folderRe != nil && folderRe.MatchString(`\`+virtChild+`\`) {
						continue
					}
					subdirs = append(subdirs, dirWork{realPath: filepath.Join(cur.realPath, name), virtPath: virtChild})
					continue
				}
				if !entryInfo.Mode().IsRegular() {
					continue
				}
				if typ == 0 && fileRe != nil && fileRe.MatchString(`\`+virtChild) {
					continue
				}

				fullPath := filepath.Join(cur.realPath, name)
				if _, dup := seenFiles[fullPath]; dup {
					continue
				}
				seenFiles[fullPath] = struct{}{}
				files = append(files, pendingFile{
					realPath:    fullPath,
					escapedName: escapedName,
					virtPath:    virtChild,
					info:        entryInfo,
				})
			}

			// Push subdirs in reverse order so stack pops alphabetically.
			slices.SortFunc(subdirs, func(a, b dirWork) int {
				return strings.Compare(b.virtPath, a.virtPath)
			})
			stack = append(stack, subdirs...)

			slices.SortFunc(files, func(a, b pendingFile) int {
				return strings.Compare(a.escapedName, b.escapedName)
			})

			startID := uint32(len(cat.files))
			folderID := cat.addFolder(cur.virtPath, normalizedRoot.Tier, startID, uint32(len(files)))
			dirTokens := AppendTokens(nil, strings.ToLower(cur.virtPath))

			for _, pf := range files {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				size := uint64(max(0, pf.info.Size()))
				mtimeNs := pf.info.ModTime().UnixNano()

				meta, hit := s.lookupCache(ctx, preloaded, pf.realPath, mtimeNs, size)
				fileID := uint32(len(cat.files))
				if !hit {
					if s.parser != nil && size > 0 {
						pendingParse = append(pendingParse, pendingMeta{
							fileID:   fileID,
							realPath: pf.realPath,
							mtimeNs:  mtimeNs,
							size:     size,
						})
					} else if s.cache != nil {
						dirtyCache = append(dirtyCache, CachedMetadata{
							RealPath: pf.realPath,
							MtimeNs:  mtimeNs,
							Size:     size,
						})
					}
				}
				base := pf.escapedName
				if len(base) > 0xffff {
					base = base[:0xffff]
				}
				nameOff := uint32(len(cat.nameArena))
				cat.nameArena = append(cat.nameArena, base...)
				cat.files = append(cat.files, fileRecord{
					size:       size,
					folderID:   folderID,
					nameOff:    nameOff,
					duration:   meta.Duration,
					bitrate:    meta.Bitrate,
					sampleRate: meta.SampleRate,
					nameLen:    uint16(len(base)),
					bitDepth:   meta.BitDepth,
					flags:      meta.Flags,
				})

				if normalizedRoot.Tier == PermBuddy {
					if cat.BuddyMask == nil {
						cat.BuddyMask = roaring.New()
					}
					cat.BuddyMask.Add(fileID)
				}

				for _, tok := range dirTokens {
					bm := cat.Postings[tok]
					if bm == nil {
						bm = roaring.New()
						cat.Postings[strings.Clone(tok)] = bm
					}
					bm.Add(fileID)
				}
				tokBuf = AppendTokens(tokBuf[:0], strings.ToLower(base))
				for _, tok := range tokBuf {
					bm := cat.Postings[tok]
					if bm == nil {
						bm = roaring.New()
						cat.Postings[strings.Clone(tok)] = bm
					}
					bm.Add(fileID)
				}
			}

			count := uint32(len(cat.files)) - startID
			cat.folders[folderID].count = count
			if normalizedRoot.Tier == PermBuddy {
				cat.numBuddyFolders++
				cat.numBuddyFiles += count
			} else {
				cat.numPublicFolders++
				cat.numPublicFiles += count
			}
		}
	}

	if len(pendingParse) > 0 && s.parser != nil {
		parsedMetas := make([]AudioMeta, len(pendingParse))
		workers := min(max(1, runtime.GOMAXPROCS(0)), len(pendingParse), 8)
		if workers == 1 {
			for i, p := range pendingParse {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if meta, err := s.parser.ParseAudio(p.realPath); err == nil {
					parsedMetas[i] = meta
				}
			}
		} else {
			var nextIdx atomic.Int64
			var wg sync.WaitGroup
			for range workers {
				wg.Go(func() {
					for {
						if ctx.Err() != nil {
							return
						}
						idx := int(nextIdx.Add(1) - 1)
						if idx >= len(pendingParse) {
							return
						}
						if meta, err := s.parser.ParseAudio(pendingParse[idx].realPath); err == nil {
							parsedMetas[idx] = meta
						}
					}
				})
			}
			wg.Wait()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}

		for i, p := range pendingParse {
			meta := parsedMetas[i]
			e := &cat.files[p.fileID]
			e.duration = meta.Duration
			e.bitrate = meta.Bitrate
			e.sampleRate = meta.SampleRate
			e.bitDepth = meta.BitDepth
			e.flags = meta.Flags
			if s.cache != nil {
				dirtyCache = append(dirtyCache, CachedMetadata{
					RealPath:  p.realPath,
					MtimeNs:   p.mtimeNs,
					Size:      p.size,
					AudioMeta: meta,
				})
			}
		}
	}

	for _, bm := range cat.Postings {
		bm.RunOptimize()
	}
	if cat.BuddyMask != nil {
		cat.BuddyMask.RunOptimize()
	}

	if len(dirtyCache) > 0 && s.cache != nil {
		if err := s.cache.PutMetadataBatch(ctx, dirtyCache); err != nil {
			return nil, err
		}
	}

	cat.files = slices.Clip(cat.files)
	cat.folders = slices.Clip(cat.folders)
	cat.dirArena = slices.Clip(cat.dirArena)
	cat.nameArena = slices.Clip(cat.nameArena)

	return cat, nil
}

func (s *Scanner) lookupCache(ctx context.Context, preloaded map[string]CachedMetadata, realPath string, mtimeNs int64, size uint64) (AudioMeta, bool) {
	if preloaded != nil {
		if item, ok := preloaded[realPath]; ok && item.MtimeNs == mtimeNs && item.Size == size {
			return item.AudioMeta, true
		}
		return AudioMeta{}, false
	}
	if s.cache == nil {
		return AudioMeta{}, false
	}
	item, ok, err := s.cache.GetMetadata(ctx, realPath)
	if err != nil || !ok {
		return AudioMeta{}, false
	}
	if item.MtimeNs != mtimeNs || item.Size != size {
		return AudioMeta{}, false
	}
	return item.AudioMeta, true
}

func orderRoots(roots []ShareRoot) []ShareRoot {
	pub := make([]ShareRoot, 0, len(roots))
	bud := make([]ShareRoot, 0)
	for _, r := range roots {
		switch r.Tier {
		case PermPublic:
			pub = append(pub, r)
		case PermBuddy:
			bud = append(bud, r)
		}
	}
	sortByPathLen := func(a, b ShareRoot) int {
		ca := filepath.Clean(a.RealPath)
		cb := filepath.Clean(b.RealPath)
		if len(ca) != len(cb) {
			return len(ca) - len(cb)
		}
		return strings.Compare(ca, cb)
	}
	slices.SortFunc(pub, sortByPathLen)
	slices.SortFunc(bud, sortByPathLen)
	// Scan buddy roots first so a buddy-only subfolder inside a public root stays private.
	return append(bud, pub...)
}

func compileShareFilters(filters []string) (fileRe, folderRe *regexp.Regexp) {
	if len(filters) == 0 {
		return nil, nil
	}
	sorted := slices.Clone(filters)
	slices.Sort(sorted)

	var filePatterns []string
	var folderPatterns []string
	for _, f := range sorted {
		if f == "" {
			continue
		}
		escaped := regexp.QuoteMeta(f)
		escaped = strings.ReplaceAll(escaped, `\*`, `.*`)
		if strings.HasSuffix(escaped, `\\`) || strings.HasSuffix(escaped, `\\.*`) {
			folderPatterns = append(folderPatterns, escaped)
			continue
		}
		filePatterns = append(filePatterns, escaped)
	}
	if len(filePatterns) > 0 {
		fileRe = regexp.MustCompile(`(?i)(\\(` + strings.Join(filePatterns, "|") + `)$)`)
	}
	if len(folderPatterns) > 0 {
		folderRe = regexp.MustCompile(`(?i)(\\(` + strings.Join(folderPatterns, "|") + `)$)`)
	}
	return fileRe, folderRe
}
