package browse

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

// MaxDecompressedSize caps uncompressed SharedFileListResponse payloads at 128 MiB.
const MaxDecompressedSize = 128 << 20

var (
	// ErrTooLarge indicates the zlib payload exceeds MaxDecompressedSize.
	ErrTooLarge = errors.New("compressed share list exceeds 128 MiB limit")
	// ErrMalformed indicates truncated or invalid SharedFileListResponse wire framing.
	ErrMalformed = errors.New("malformed share list payload")
)

// ParseSharedFileList decompresses (with a 128 MiB bomb guard) and decodes a
// Soulseek SharedFileListResponse (peer code 5) body into a Browse Tree.
func ParseSharedFileList(username string, compressed []byte) (*Tree, error) {
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()

	raw, err := io.ReadAll(io.LimitReader(zr, MaxDecompressedSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxDecompressedSize {
		return nil, ErrTooLarge
	}
	return ParseSharedFileListUncompressed(username, raw)
}

// ParseSharedFileListUncompressed decodes an uncompressed SharedFileListResponse body.
func ParseSharedFileListUncompressed(username string, raw []byte) (*Tree, error) {
	r := &wireReader{buf: raw}

	numPublic, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	// Minimum per-folder encoding is 4B path length + 4B file count = 8 bytes.
	if uint64(numPublic)*8 > uint64(r.remaining()) {
		return nil, ErrMalformed
	}

	folders := make([]Folder, 0, numPublic)
	for range numPublic {
		folder, err := r.readFolder(false)
		if err != nil {
			return nil, err
		}
		folders = append(folders, folder)
	}

	// Optional trailing unknown uint32 + private folders list.
	if r.remaining() >= 4 {
		if _, err := r.readUint32(); err != nil {
			return nil, err
		}
	}
	if r.remaining() >= 4 {
		numPrivate, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		if uint64(numPrivate)*8 > uint64(r.remaining()) {
			return nil, ErrMalformed
		}
		for range numPrivate {
			folder, err := r.readFolder(true)
			if err != nil {
				return nil, err
			}
			folders = append(folders, folder)
		}
	}

	tree := NewTree(username, folders)
	return tree, nil
}

// NewTree constructs a sorted Tree from pre-parsed folders.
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

type wireReader struct {
	buf []byte
	off int
}

func (r *wireReader) remaining() int {
	return len(r.buf) - r.off
}

func (r *wireReader) readUint8() (uint8, error) {
	if r.remaining() < 1 {
		return 0, ErrMalformed
	}
	v := r.buf[r.off]
	r.off++
	return v, nil
}

func (r *wireReader) readUint32() (uint32, error) {
	if r.remaining() < 4 {
		return 0, ErrMalformed
	}
	v := binary.LittleEndian.Uint32(r.buf[r.off : r.off+4])
	r.off += 4
	return v, nil
}

func (r *wireReader) readUint64() (uint64, error) {
	if r.remaining() < 8 {
		return 0, ErrMalformed
	}
	v := binary.LittleEndian.Uint64(r.buf[r.off : r.off+8])
	r.off += 8
	return v, nil
}

func (r *wireReader) readFileSize() (uint64, error) {
	if r.remaining() < 8 {
		return 0, ErrMalformed
	}
	// Soulseek NS quirk: >2 GiB file sizes pack uint32 size in the low 4 bytes and
	// 0xFFFFFFFF in the high 4 bytes, which would otherwise decode as ~16 EiB.
	if r.buf[r.off+7] == 0xff {
		size := uint64(binary.LittleEndian.Uint32(r.buf[r.off : r.off+4]))
		r.off += 8
		return size, nil
	}
	return r.readUint64()
}

func (r *wireReader) readString() (string, error) {
	n, err := r.readUint32()
	if err != nil {
		return "", err
	}
	if uint64(n) > uint64(r.remaining()) {
		return "", ErrMalformed
	}
	s := string(r.buf[r.off : r.off+int(n)])
	r.off += int(n)
	return s, nil
}

func (r *wireReader) readFolder(isPrivate bool) (Folder, error) {
	path, err := r.readString()
	if err != nil {
		return Folder{}, err
	}
	numFiles, err := r.readUint32()
	if err != nil {
		return Folder{}, err
	}
	// Minimum per-file encoding is 1B code + 4B nameLen + 8B size + 4B extLen + 4B attrCount = 21 bytes.
	if uint64(numFiles)*21 > uint64(r.remaining()) {
		return Folder{}, ErrMalformed
	}

	files := make([]RemoteFile, 0, numFiles)
	for range numFiles {
		f, err := r.readFile()
		if err != nil {
			return Folder{}, err
		}
		files = append(files, f)
	}
	return Folder{
		Path:      path,
		IsPrivate: isPrivate,
		Files:     files,
	}, nil
}

func (r *wireReader) readFile() (RemoteFile, error) {
	if _, err := r.readUint8(); err != nil {
		return RemoteFile{}, err
	}
	name, err := r.readString()
	if err != nil {
		return RemoteFile{}, err
	}
	size, err := r.readFileSize()
	if err != nil {
		return RemoteFile{}, err
	}
	wireExt, err := r.readString()
	if err != nil {
		return RemoteFile{}, err
	}
	numAttrs, err := r.readUint32()
	if err != nil {
		return RemoteFile{}, err
	}
	if uint64(numAttrs)*8 > uint64(r.remaining()) {
		return RemoteFile{}, ErrMalformed
	}

	ext := strings.ToLower(strings.TrimPrefix(wireExt, "."))
	if ext == "" {
		ext = extractExt(name)
	}

	rf := RemoteFile{
		Name: name,
		Ext:  ext,
		Size: size,
	}
	for range numAttrs {
		key, err := r.readUint32()
		if err != nil {
			return RemoteFile{}, err
		}
		val, err := r.readUint32()
		if err != nil {
			return RemoteFile{}, err
		}
		switch key {
		case 0:
			rf.Bitrate = val
		case 1:
			rf.Duration = val
		case 2:
			rf.IsVBR = val != 0
		case 4:
			rf.SampleRate = val
		case 5:
			rf.BitDepth = uint8(min(val, 255))
		}
	}
	return rf, nil
}

func extractExt(name string) string {
	if dot := strings.LastIndexByte(name, '.'); dot > 0 && dot < len(name)-1 {
		return strings.ToLower(name[dot+1:])
	}
	return ""
}
