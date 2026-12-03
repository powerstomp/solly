package shares

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
)

// FolderFiles pairs a virtual folder path with its direct files for browse packing.
type FolderFiles struct {
	Path  string
	Files []FileEntry
}

func appendUint32(dst []byte, v uint32) []byte {
	return binary.LittleEndian.AppendUint32(dst, v)
}

// AppendPackedString appends a Soulseek length-prefixed UTF-8 string to dst.
func AppendPackedString(dst []byte, s string) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(s)))
	return append(dst, s...)
}

// AppendPackedFileInfo appends a single Soulseek FileInfo structure (wire code 1, path,
// size, empty ext, and attributes 0/1/2/4/5) to dst.
func AppendPackedFileInfo(dst []byte, wirePath string, e FileEntry) []byte {
	dst = append(dst, 1)
	dst = AppendPackedString(dst, wirePath)
	dst = binary.LittleEndian.AppendUint64(dst, e.Size)
	dst = binary.LittleEndian.AppendUint32(dst, 0) // obsolete extension string

	if e.IsLossless() || e.BitDepth > 0 {
		var numAttrs uint32
		hasDuration := e.Duration > 0 || e.SampleRate > 0 || e.BitDepth > 0
		if hasDuration {
			numAttrs++
		}
		if e.SampleRate > 0 {
			numAttrs++
		}
		if e.BitDepth > 0 {
			numAttrs++
		}
		dst = appendUint32(dst, numAttrs)
		if hasDuration {
			dst = appendUint32(dst, 1) // FileAttribute.LENGTH
			dst = appendUint32(dst, e.Duration)
		}
		if e.SampleRate > 0 {
			dst = appendUint32(dst, 4) // FileAttribute.SAMPLE_RATE
			dst = appendUint32(dst, e.SampleRate)
		}
		if e.BitDepth > 0 {
			dst = appendUint32(dst, 5) // FileAttribute.BIT_DEPTH
			dst = appendUint32(dst, uint32(e.BitDepth))
		}
		return dst
	}

	var numAttrs uint32
	hasBitrate := e.Bitrate > 0
	hasDuration := e.Duration > 0 || hasBitrate
	if hasBitrate {
		numAttrs += 2 // bitrate (0) + vbr (2)
	}
	if hasDuration {
		numAttrs++
	}
	dst = appendUint32(dst, numAttrs)
	if hasBitrate {
		dst = appendUint32(dst, 0) // FileAttribute.BITRATE
		dst = appendUint32(dst, e.Bitrate)
	}
	if hasDuration {
		dst = appendUint32(dst, 1) // FileAttribute.LENGTH
		dst = appendUint32(dst, e.Duration)
	}
	if hasBitrate {
		var vbr uint32
		if e.IsVBR() {
			vbr = 1
		}
		dst = appendUint32(dst, 2) // FileAttribute.VBR
		dst = appendUint32(dst, vbr)
	}
	return dst
}

// PackBrowseResponse encodes and zlib-compresses a SharedFileListResponse (peer code 5) body.
func PackBrowseResponse(publicFolders, privateFolders []FolderFiles) ([]byte, error) {
	var raw []byte
	raw = appendUint32(raw, uint32(len(publicFolders)))
	for _, folder := range publicFolders {
		raw = AppendPackedString(raw, folder.Path)
		raw = appendUint32(raw, uint32(len(folder.Files)))
		for _, f := range folder.Files {
			raw = AppendPackedFileInfo(raw, virtBase(f.VirtPath), f)
		}
	}

	raw = appendUint32(raw, 0) // unknown uint32
	raw = appendUint32(raw, uint32(len(privateFolders)))
	for _, folder := range privateFolders {
		raw = AppendPackedString(raw, folder.Path)
		raw = appendUint32(raw, uint32(len(folder.Files)))
		for _, f := range folder.Files {
			raw = AppendPackedFileInfo(raw, virtBase(f.VirtPath), f)
		}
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

func encodeBrowseFrame(zlibBody []byte) []byte {
	const codeSharedFileListResponse uint32 = 5
	out := make([]byte, 8+len(zlibBody))
	binary.LittleEndian.PutUint32(out[0:4], uint32(4+len(zlibBody)))
	binary.LittleEndian.PutUint32(out[4:8], codeSharedFileListResponse)
	copy(out[8:], zlibBody)
	return out
}
