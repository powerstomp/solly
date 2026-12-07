package daemon

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/powerstomp/solly/internal/browse"
	"github.com/powerstomp/solly/internal/search"
	"github.com/powerstomp/solly/internal/shares"
	"github.com/powerstomp/solly/internal/slsk"
)

const defaultSyntheticFiles = 100_000

var (
	synthOnce sync.Once
	synthZlib []byte
	synthTree *browse.Tree
	synthCat  *shares.ShareCatalog
)

func syntheticFileCount() int {
	if raw := os.Getenv("SOLLY_BENCH_FILES"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return defaultSyntheticFiles
}

// loadSyntheticDataset builds a deterministic, self-contained browse fixture
// (packed zlib SharedFileListResponse, browse.Tree, and shares.ShareCatalog)
// without relying on external files or local machine paths.
func loadSyntheticDataset(tb testing.TB) ([]byte, *browse.Tree, *shares.ShareCatalog) {
	tb.Helper()
	synthOnce.Do(func() {
		totalFiles := syntheticFileCount()
		const filesPerFolder = 20
		numFolders := max(1, (totalFiles+filesPerFolder-1)/filesPerFolder)

		rng := rand.New(rand.NewPCG(0x5011_5EED, 0xCA7A_1060))
		genres := []string{"ambient", "electronic", "shoegaze", "trance", "jazz", "rock", "synth", "dub"}
		adjs := []string{"midnight", "cobalt", "velvet", "neon", "glass", "static", "lunar", "silver"}

		pubFolders := make([]slsk.ShareFolder, 0, numFolders)
		privFolders := make([]slsk.ShareFolder, 0, numFolders/20+1)
		entries := make([]shares.FileEntry, 0, totalFiles)
		buddyIDs := make([]uint32, 0, totalFiles/20)
		builder := browse.NewBuilder("synthetic-peer", numFolders)

		created := 0
		for f := 0; f < numFolders && created < totalFiles; f++ {
			genre := genres[f%len(genres)]
			adj := adjs[(f/len(genres))%len(adjs)]
			artistID := f / 4
			year := 1995 + (f % 32)
			isPriv := f%20 == 19
			folderPath := fmt.Sprintf(`Music\%s\Artist-%04d\%s-Album-%04d (%d)`, genre, artistID, adj, f, year)

			n := min(filesPerFolder, totalFiles-created)
			sfFiles := make([]slsk.SharedFile, 0, n)
			fi := builder.BeginFolder(folderPath, isPriv, n)

			for tr := range n {
				ext := "flac"
				var bd uint8 = 16
				var br uint32
				var sr uint32 = 44100
				var vbr bool
				flags := shares.FlagLossless
				size := uint64(18_000_000 + rng.IntN(25_000_000))
				if tr%5 == 4 {
					ext = "mp3"
					bd = 0
					br = 320
					sr = 0
					flags = 0
					if tr%10 == 9 {
						vbr = true
						flags |= shares.FlagVBR
					}
					size = uint64(6_000_000 + rng.IntN(7_000_000))
				}
				dur := uint32(140 + rng.IntN(260))
				name := fmt.Sprintf(`%02d - %s track %02d.%s`, tr+1, adj, tr+1, ext)

				attrs := slsk.FileAttributes{
					Length:     dur,
					Bitrate:    br,
					SampleRate: sr,
					BitDepth:   uint32(bd),
					Present:    slsk.AttrPresentLength,
				}
				if bd > 0 {
					attrs.Present |= slsk.AttrPresentBitDepth | slsk.AttrPresentSampleRate
				} else if br > 0 {
					attrs.Present |= slsk.AttrPresentBitrate
					if vbr {
						attrs.VBR = 1
						attrs.Present |= slsk.AttrPresentVBR
					}
				}

				sfFiles = append(sfFiles, slsk.SharedFile{
					Code:  1,
					Path:  name,
					Size:  size,
					Attrs: attrs,
				})
				builder.AddFile(fi, name, ext, size, dur, br, sr, bd, vbr)

				if isPriv {
					buddyIDs = append(buddyIDs, uint32(len(entries)))
				}
				entries = append(entries, shares.FileEntry{
					VirtPath:   folderPath + `\` + name,
					Size:       size,
					Duration:   dur,
					Bitrate:    br,
					SampleRate: sr,
					BitDepth:   bd,
					Flags:      flags,
				})
				created++
			}

			sf := slsk.ShareFolder{Path: folderPath, Files: sfFiles}
			if isPriv {
				privFolders = append(privFolders, sf)
			} else {
				pubFolders = append(pubFolders, sf)
			}
		}

		msg := &slsk.SharedFileListResponse{
			PublicFolders:  pubFolders,
			PrivateFolders: privFolders,
		}
		raw, err := msg.Pack()
		if err != nil {
			tb.Fatalf("pack synthetic browse fixture: %v", err)
		}
		synthZlib = raw
		synthTree = builder.Build()
		synthCat = shares.NewCatalogFromEntries(entries, buddyIDs)
	})
	return synthZlib, synthTree, synthCat
}

func snapshotMem(stage string) string {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rss, peakRSS := readOSProcessMem()
	return fmt.Sprintf("%-28s heap_alloc=%6.1f MiB heap_inuse=%6.1f MiB rss=%6.1f MiB peak_rss=%6.1f MiB",
		stage,
		float64(ms.HeapAlloc)/(1024*1024),
		float64(ms.HeapInuse)/(1024*1024),
		float64(rss)/(1024*1024),
		float64(peakRSS)/(1024*1024),
	)
}

// TestScale_MemoryProfile measures RSS, PeakRSS, HeapAlloc, and HeapInuse
// across synthetic large-scale structures when SOLLY_SCALE_PROFILE=1.
func TestScale_MemoryProfile(t *testing.T) {
	if os.Getenv("SOLLY_SCALE_PROFILE") != "1" {
		t.Skip("set SOLLY_SCALE_PROFILE=1 to run RSS/heap scale profile")
	}
	raw, _, _ := loadSyntheticDataset(t)
	t.Log(snapshotMem("0_baseline"))

	t0 := time.Now()
	msg, err := slsk.UnpackSharedFileListResponseReader(bytes.NewReader(raw), 512<<20)
	if err != nil {
		t.Fatalf("unpack synthetic fixture: %v", err)
	}
	builder := browse.NewBuilder("synthetic-peer", len(msg.PublicFolders)+len(msg.PrivateFolders))
	entries := make([]shares.FileEntry, 0, syntheticFileCount())
	appendFolder := func(f slsk.ShareFolder, priv bool) {
		fi := builder.BeginFolder(f.Path, priv, len(f.Files))
		for _, sf := range f.Files {
			builder.AddFile(fi, sf.Path, "", sf.Size, sf.Attrs.Length, sf.Attrs.Bitrate, sf.Attrs.SampleRate, uint8(sf.Attrs.BitDepth), sf.Attrs.VBR != 0)
			var flags uint8
			if sf.Attrs.VBR != 0 {
				flags |= shares.FlagVBR
			}
			if sf.Attrs.BitDepth > 0 {
				flags |= shares.FlagLossless
			}
			entries = append(entries, shares.FileEntry{
				VirtPath:   f.Path + `\` + sf.Path,
				Size:       sf.Size,
				Duration:   sf.Attrs.Length,
				Bitrate:    sf.Attrs.Bitrate,
				SampleRate: sf.Attrs.SampleRate,
				BitDepth:   uint8(sf.Attrs.BitDepth),
				Flags:      flags,
			})
		}
	}
	for _, f := range msg.PublicFolders {
		appendFolder(f, false)
	}
	for _, f := range msg.PrivateFolders {
		appendFolder(f, true)
	}
	tree := builder.Build()
	t.Logf("%s (extract+tree=%v, folders=%d files=%d tree_approx=%.1f MiB)",
		snapshotMem("1_after_browse_tree"),
		time.Since(t0).Round(time.Millisecond),
		tree.Stats().NumFolders,
		tree.Stats().NumFiles,
		float64(tree.ApproxBytes())/(1024*1024),
	)

	tree = nil
	msg = nil
	t.Log(snapshotMem("2_dropped_browse_tree"))

	t1 := time.Now()
	cat := shares.NewCatalogFromEntries(entries, nil)
	entries = nil
	_ = entries
	t.Logf("%s (build_catalog=%v postings_tokens=%d cat_files=%d)",
		snapshotMem("3_share_catalog_live"),
		time.Since(t1).Round(time.Millisecond),
		len(cat.Postings),
		cat.NumFiles(),
	)

	t2 := time.Now()
	pubZlib, err := packCatalogBrowseZlib(cat, shares.PermPublic, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s (stream_pack_browse_cache=%v zlib_mib=%.1f)",
		snapshotMem("4_with_browse_cache_zlib"),
		time.Since(t2).Round(time.Millisecond),
		float64(len(pubZlib))/(1024*1024),
	)
	runtime.KeepAlive(pubZlib)
	runtime.KeepAlive(cat)
}

func BenchmarkScale_StreamUnpackAndBuild(b *testing.B) {
	raw, _, _ := loadSyntheticDataset(b)
	b.ReportAllocs()
	for b.Loop() {
		builder := browse.NewBuilder("synthetic-peer", 0)
		if err := slsk.UnpackSharedFileListResponseInto(bytes.NewReader(raw), 512<<20, builder, nil); err != nil {
			b.Fatal(err)
		}
		tree := builder.Build()
		b.ReportMetric(float64(tree.ApproxBytes())/(1024*1024), "tree_MiB")
	}
}

func BenchmarkScale_LegacyUnpackAndBuild(b *testing.B) {
	raw, _, _ := loadSyntheticDataset(b)
	b.ReportAllocs()
	for b.Loop() {
		msg, err := slsk.UnpackSharedFileListResponseReader(bytes.NewReader(raw), 512<<20)
		if err != nil {
			b.Fatal(err)
		}
		builder := browse.NewBuilder("synthetic-peer", len(msg.PublicFolders)+len(msg.PrivateFolders))
		for _, f := range msg.PublicFolders {
			fi := builder.BeginFolder(f.Path, false, len(f.Files))
			for _, sf := range f.Files {
				builder.AddFile(fi, sf.Path, "", sf.Size, sf.Attrs.Length, sf.Attrs.Bitrate, sf.Attrs.SampleRate, uint8(sf.Attrs.BitDepth), sf.Attrs.VBR != 0)
			}
		}
		for _, f := range msg.PrivateFolders {
			fi := builder.BeginFolder(f.Path, true, len(f.Files))
			for _, sf := range f.Files {
				builder.AddFile(fi, sf.Path, "", sf.Size, sf.Attrs.Length, sf.Attrs.Bitrate, sf.Attrs.SampleRate, uint8(sf.Attrs.BitDepth), sf.Attrs.VBR != 0)
			}
		}
		_ = builder.Build()
	}
}

func BenchmarkScale_BuildCatalogAndBrowseCache(b *testing.B) {
	_, _, cat := loadSyntheticDataset(b)

	b.Run("LegacyBuildBrowseCachePack", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			pub, priv := cat.BrowseFolders(shares.PermPublic, false)
			blob, err := (&slsk.SharedFileListResponse{
				PublicFolders:  folderFilesToShareFolders(pub),
				PrivateFolders: folderFilesToShareFolders(priv),
			}).Pack()
			if err != nil || len(blob) == 0 {
				b.Fatalf("pack err=%v len=%d", err, len(blob))
			}
		}
	})

	b.Run("StreamBuildBrowseCachePack", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			blob, err := packCatalogBrowseZlib(cat, shares.PermPublic, false)
			if err != nil || len(blob) == 0 {
				b.Fatalf("pack err=%v len=%d", err, len(blob))
			}
		}
	})
}

func BenchmarkScale_BrowseOps(b *testing.B) {
	_, tree, _ := loadSyntheticDataset(b)

	b.Run("DirectChildren_Root", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			subs, files := tree.DirectChildren("")
			if len(subs) == 0 && len(files) == 0 {
				b.Fatal("expected root children")
			}
		}
	})

	b.Run("DirectChildren_GenreSubdir", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			subs, _ := tree.DirectChildren(`Music\ambient`)
			if len(subs) == 0 {
				b.Fatal("expected ambient children")
			}
		}
	})

	b.Run("Search_EarlyHit100", func(b *testing.B) {
		b.ReportAllocs()
		var total int
		for b.Loop() {
			hits := tree.Search("artist 0001 flac", 100)
			total += len(hits)
		}
		b.ReportMetric(float64(total)/float64(b.N), "hits/op")
	})

	b.Run("Search_CommonHit100", func(b *testing.B) {
		b.ReportAllocs()
		var total int
		for b.Loop() {
			hits := tree.Search("ambient flac", 100)
			total += len(hits)
		}
		b.ReportMetric(float64(total)/float64(b.N), "hits/op")
	})

	b.Run("Search_MissFullScan", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tree.Search("nonexistent artist xyzzy flac -mp3", 100)
		}
	})
}

func BenchmarkScale_InboundSearch(b *testing.B) {
	_, _, cat := loadSyntheticDataset(b)
	phrases := []string{"promo", "bootleg", "karaoke", "ringtone", "sample"}
	opts := search.EvalOptions{
		Tier:            shares.PermPublic,
		MaxResults:      100,
		ExcludedPhrases: phrases,
	}

	cases := []struct {
		name  string
		query string
	}{
		{"SelectiveHit", "artist 0001 flac"},
		{"BroadMultiToken", "ambient flac"},
		{"HugeSingleToken_flac", "flac"},
		{"WildcardSmall_Suffix", "ambient *flac"},
		{"WildcardBroad_Suffix", "flac *flac"},
		{"Miss", "nonexistent artist xyzzy"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var total int
			for b.Loop() {
				res := search.EvaluateInbound(cat, tc.query, opts)
				total += len(res.Public)
			}
			b.ReportMetric(float64(total)/float64(b.N), "results/op")
		})
	}

	b.Run("InboundPlusPackWire_Broad", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			res := search.EvaluateInbound(cat, "ambient flac", opts)
			msg := &slsk.FileSearchResponse{
				SearchUsername:   "synthetic-peer",
				Token:            12345,
				SlotAvailable:    true,
				UploadSpeed:      1_000_000,
				NumQueuedUploads: 2,
				PublicFiles:      entriesToSharedFiles(res.Public),
			}
			packed, err := msg.Pack()
			if err != nil || len(packed) == 0 {
				b.Fatalf("pack err=%v", err)
			}
		}
	})
}
