// Package metadata extracts Soulseek-relevant audio properties via header-only parsers.
package metadata

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsupported indicates a file format without a Soulseek audio header parser.
var ErrUnsupported = errors.New("unsupported audio format")

// ErrMalformed indicates a corrupt or truncated audio header.
var ErrMalformed = errors.New("malformed audio header")

// AudioInfo holds the subset of audio metadata transmitted over the Soulseek protocol.
type AudioInfo struct {
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	BitDepth   uint8
	IsVBR      bool
	IsLossless bool
}

type rawInfo struct {
	duration   float64
	bitrate    float64
	sampleRate uint32
	bitDepth   uint8
	isVBR      bool
	isLossless bool
}

func (r rawInfo) finalize() AudioInfo {
	var info AudioInfo
	info.IsVBR = r.isVBR
	info.IsLossless = r.isLossless

	if !math.IsNaN(r.bitrate) && !math.IsInf(r.bitrate, 0) && r.bitrate > 0 {
		rounded := math.Floor(r.bitrate + 0.5)
		if rounded > 0 && rounded < float64(math.MaxUint32) {
			info.Bitrate = uint32(rounded)
		}
	}

	if r.sampleRate > 0 {
		info.SampleRate = r.sampleRate
	}

	if r.isLossless && r.bitDepth > 0 {
		info.BitDepth = r.bitDepth
	}

	if !math.IsNaN(r.duration) && !math.IsInf(r.duration, 0) && r.duration >= 0 {
		dur := math.Floor(r.duration)
		if dur < float64(math.MaxUint32) {
			info.Duration = uint32(dur)
		}
	}

	return info
}

type formatKind uint8

const (
	formatUnknown formatKind = iota
	formatID3OrAudio
	formatMPEG
	formatFLAC
	formatOgg
	formatMP4
	formatWAV
	formatAIFF
	formatASF
)

var extFormats = map[string]formatKind{
	".mp1":  formatID3OrAudio,
	".mp2":  formatID3OrAudio,
	".mp3":  formatID3OrAudio,
	".flac": formatID3OrAudio,
	".oga":  formatOgg,
	".ogv":  formatOgg,
	".ogg":  formatOgg,
	".opus": formatOgg,
	".spx":  formatOgg,
	".wav":  formatWAV,
	".wma":  formatASF,
	".wmv":  formatASF,
	".asf":  formatASF,
	".m4b":  formatMP4,
	".m4a":  formatMP4,
	".m4r":  formatMP4,
	".m4v":  formatMP4,
	".mp4":  formatMP4,
	".aax":  formatMP4,
	".aaxc": formatMP4,
	".aiff": formatAIFF,
	".aifc": formatAIFF,
	".aif":  formatAIFF,
	".afc":  formatAIFF,
}

// ParseFile opens path and extracts Soulseek-relevant audio properties from its headers.
func ParseFile(path string) (AudioInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return AudioInfo{}, err
	}
	defer func() {
		_ = f.Close()
	}()

	fi, err := f.Stat()
	if err != nil {
		return AudioInfo{}, err
	}

	return Parse(f, filepath.Ext(path), fi.Size())
}

// Parse extracts Soulseek-relevant audio properties from r using ext (if non-empty) or magic bytes.
func Parse(r io.ReadSeeker, ext string, size int64) (AudioInfo, error) {
	if r == nil {
		return AudioInfo{}, errors.New("metadata: nil reader")
	}

	if size < 0 {
		end, err := r.Seek(0, io.SeekEnd)
		if err != nil {
			return AudioInfo{}, fmt.Errorf("metadata: seek end: %w", err)
		}
		size = end
	}

	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return AudioInfo{}, fmt.Errorf("metadata: seek start: %w", err)
	}

	normExt := normalizeExt(ext)
	var kind formatKind
	if normExt != "" {
		var ok bool
		kind, ok = extFormats[normExt]
		if !ok {
			return AudioInfo{}, ErrUnsupported
		}
	} else {
		var err error
		kind, err = sniffFormat(r)
		if err != nil {
			return AudioInfo{}, err
		}
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return AudioInfo{}, fmt.Errorf("metadata: seek start: %w", err)
		}
	}

	if size == 0 {
		return AudioInfo{}, nil
	}

	var (
		raw rawInfo
		err error
	)
	switch kind {
	case formatUnknown:
	case formatID3OrAudio:
		raw, err = parseID3Container(r, normExt, size)
	case formatMPEG:
		raw, err = parseMPEG(r, 0, size, 0)
	case formatFLAC:
		raw, err = parseFLAC(r, 0, size)
	case formatOgg:
		raw, err = parseOgg(r, size)
	case formatMP4:
		raw, err = parseMP4(r, size)
	case formatWAV:
		raw, err = parseWAV(r)
	case formatAIFF:
		raw, err = parseAIFF(r)
	case formatASF:
		raw, err = parseASF(r, size)
	default:
		return AudioInfo{}, ErrUnsupported
	}
	if err != nil {
		return AudioInfo{}, err
	}
	return raw.finalize(), nil
}

func normalizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		return "." + ext
	}
	return ext
}

func sniffFormat(r io.ReadSeeker) (formatKind, error) {
	var hdr [30]byte
	n, err := io.ReadFull(r, hdr[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return formatUnknown, err
	}
	b := hdr[:n]
	switch {
	case bytes.HasPrefix(b, []byte("ID3")):
		return formatID3OrAudio, nil
	case len(b) >= 2 && b[0] == 0xFF && (b[1]&0xE0) == 0xE0:
		return formatID3OrAudio, nil
	case bytes.HasPrefix(b, []byte("fLaC")):
		return formatFLAC, nil
	case len(b) >= 8 && bytes.Equal(b[4:8], []byte("ftyp")):
		return formatMP4, nil
	case bytes.HasPrefix(b, []byte("OggS")):
		return formatOgg, nil
	case len(b) >= 12 && bytes.Equal(b[0:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WAVE")):
		return formatWAV, nil
	case len(b) >= 30 && bytes.Equal(b[0:16], asfHeaderGUID[:]) && b[29] == 0x02:
		return formatASF, nil
	case len(b) >= 12 && bytes.Equal(b[0:4], []byte("FORM")) &&
		(bytes.Equal(b[8:12], []byte("AIFF")) || bytes.Equal(b[8:12], []byte("AIFC"))):
		return formatAIFF, nil
	default:
		return formatUnknown, ErrUnsupported
	}
}

func readExact(r io.Reader, buf []byte) (int, error) {
	n, err := io.ReadFull(r, buf)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, io.EOF
	}
	return n, err
}

func skipBytes(r io.ReadSeeker, n int64) error {
	if n <= 0 {
		return nil
	}
	_, err := r.Seek(n, io.SeekCurrent)
	return err
}
