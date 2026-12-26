package slsk

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// Peer Init wire codes (uint8).
const (
	CodePierceFireWall uint8 = 0
	CodePeerInit       uint8 = 1
)

// Peer ("P") message wire codes (uint32).
const (
	CodeSharedFileListRequest   uint32 = 4
	CodeSharedFileListResponse  uint32 = 5
	CodeFileSearchRequest       uint32 = 8
	CodeFileSearchResponse      uint32 = 9
	CodeUserInfoRequest         uint32 = 15
	CodeUserInfoResponse        uint32 = 16
	CodeFolderContentsRequest   uint32 = 36
	CodeFolderContentsResponse  uint32 = 37
	CodeTransferRequest         uint32 = 40
	CodeTransferResponse        uint32 = 41
	CodePlaceholdUpload         uint32 = 42
	CodeQueueUpload             uint32 = 43
	CodePlaceInQueueResponse    uint32 = 44
	CodeUploadFailed            uint32 = 46
	CodeUploadDenied            uint32 = 50
	CodePlaceInQueueRequest     uint32 = 51
	CodeUploadQueueNotification uint32 = 52
	CodeUnknownPeerMessage      uint32 = 12547
)

// PeerInitMessage is implemented by PierceFireWall and PeerInit.
type PeerInitMessage interface {
	InitCode() uint8
	Pack() ([]byte, error)
}

// PierceFireWall responds to an indirect ConnectToPeer request (init code 0).
type PierceFireWall struct {
	Token uint32
}

func (m *PierceFireWall) InitCode() uint8 { return CodePierceFireWall }
func (m *PierceFireWall) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Token)
	return w.Bytes(), nil
}

// PeerInit initiates a direct peer connection of type "P", "F", or "D" (init code 1).
type PeerInit struct {
	InitUsername string // our username when packing
	Username     string // remote peer's username when unpacking
	ConnType     ConnType
	Token        uint32
}

func (m *PeerInit) InitCode() uint8 { return CodePeerInit }
func (m *PeerInit) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.InitUsername) + len(m.ConnType))
	w.WriteString(m.InitUsername)
	w.WriteString(string(m.ConnType))
	w.WriteUint32(m.Token)
	return w.Bytes(), nil
}

// UnpackPeerInitMessage decodes a PeerInit ("I") wire payload by uint8 code.
func UnpackPeerInitMessage(code uint8, payload []byte) (PeerInitMessage, error) {
	r := NewReader(payload)
	switch code {
	case CodePierceFireWall:
		tok, err := r.ReadUint32()
		return &PierceFireWall{Token: tok}, err
	case CodePeerInit:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		ct, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		var tok uint32
		if r.Remaining() >= 4 {
			tok, err = r.ReadUint32()
			if err != nil {
				return nil, err
			}
		}
		return &PeerInit{
			Username: user,
			ConnType: ConnType(ct),
			Token:    tok,
		}, nil
	default:
		return nil, fmt.Errorf("%w: peer init code %d", ErrInvalidCode, code)
	}
}

// PeerMessage is implemented by all peer ("P") wire messages.
type PeerMessage interface {
	Code() uint32
	Pack() ([]byte, error)
}

// SharedFileListRequest asks a peer for their shared file list (code 4).
type SharedFileListRequest struct{}

func (m *SharedFileListRequest) Code() uint32          { return CodeSharedFileListRequest }
func (m *SharedFileListRequest) Pack() ([]byte, error) { return nil, nil }

// SharedFileListResponse carries a peer's zlib-compressed shared file list (code 5).
// When RawZlib is non-nil, Pack returns RawZlib directly without re-compressing.
type SharedFileListResponse struct {
	PublicFolders  []ShareFolder
	Unknown        uint32
	PrivateFolders []ShareFolder
	RawZlib        []byte
}

func (m *SharedFileListResponse) Code() uint32 { return CodeSharedFileListResponse }
func (m *SharedFileListResponse) Pack() ([]byte, error) {
	if m.RawZlib != nil {
		return m.RawZlib, nil
	}
	w := NewWriter(256)
	w.WriteUint32(uint32(len(m.PublicFolders)))
	for _, folder := range m.PublicFolders {
		w.WriteString(folder.Path)
		w.WriteUint32(uint32(len(folder.Files)))
		for _, f := range folder.Files {
			PackFileInfo(w, f)
		}
	}
	w.WriteUint32(m.Unknown)
	w.WriteUint32(uint32(len(m.PrivateFolders)))
	for _, folder := range m.PrivateFolders {
		w.WriteString(folder.Path)
		w.WriteUint32(uint32(len(folder.Files)))
		for _, f := range folder.Files {
			PackFileInfo(w, f)
		}
	}
	return CompressZlib(w.Bytes())
}

// BrowseZlibEncoder streams a SharedFileListResponse straight into zlib without
// materializing intermediate folder/file slices or a large uncompressed buffer.
type BrowseZlibEncoder struct {
	buf bytes.Buffer
	zw  *zlib.Writer
	w   *Writer
}

// NewBrowseZlibEncoder returns a streaming zlib encoder for SharedFileListResponse payloads.
func NewBrowseZlibEncoder() *BrowseZlibEncoder {
	e := &BrowseZlibEncoder{
		w: NewWriter(16 * 1024),
	}
	e.zw = zlib.NewWriter(&e.buf)
	return e
}

func (e *BrowseZlibEncoder) flushChunk() error {
	if e.w.Len() == 0 {
		return nil
	}
	_, err := e.zw.Write(e.w.Bytes())
	e.w.Reset()
	return err
}

// WriteSectionCount writes a folder section count header (public or private folders).
func (e *BrowseZlibEncoder) WriteSectionCount(count uint32) error {
	e.w.WriteUint32(count)
	if e.w.Len() >= 12*1024 {
		return e.flushChunk()
	}
	return nil
}

// WriteUnknown writes the trailing uint32 unknown header between public and private sections.
func (e *BrowseZlibEncoder) WriteUnknown(v uint32) error {
	e.w.WriteUint32(v)
	if e.w.Len() >= 12*1024 {
		return e.flushChunk()
	}
	return nil
}

// BeginFolder writes one folder header and its file count.
func (e *BrowseZlibEncoder) BeginFolder(path []byte, fileCount uint32) error {
	e.w.WriteValidUTF8Bytes(path)
	e.w.WriteUint32(fileCount)
	if e.w.Len() >= 12*1024 {
		return e.flushChunk()
	}
	return nil
}

// WriteFile writes one file entry in Soulseek FileInfo wire format.
func (e *BrowseZlibEncoder) WriteFile(name []byte, size uint64, attrs FileAttributes) error {
	PackFileInfoBytes(e.w, 1, name, size, attrs)
	if e.w.Len() >= 12*1024 {
		return e.flushChunk()
	}
	return nil
}

// Finish flushes remaining buffered data, closes the zlib stream, and returns compressed bytes.
func (e *BrowseZlibEncoder) Finish() ([]byte, error) {
	if err := e.flushChunk(); err != nil {
		_ = e.zw.Close()
		return nil, err
	}
	if err := e.zw.Close(); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}

// BrowseStreamSink receives folders and files directly while streaming a SharedFileListResponse.
// Slice arguments are borrowed from internal scratch buffers and must not be retained after return.
type BrowseStreamSink interface {
	BeginFolderBytes(path []byte, isPrivate bool, fileCap int) int
	AddFileBytes(folderIdx int, name []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth uint8, isVBR bool)
}

// UnpackSharedFileListResponseInto streams, decompresses, and parses a SharedFileListResponse
// directly into sink without intermediate folder/file slice allocations or extra sorts.
func UnpackSharedFileListResponseInto(
	r io.Reader,
	maxDecompressed int64,
	sink BrowseStreamSink,
	onProgress func(consumed int64),
) error {
	if sink == nil {
		return errors.New("slsk: browse stream sink must not be nil")
	}
	sr, closeZlib, err := newZlibStreamReader(r, maxDecompressed)
	if err != nil {
		return err
	}
	defer closeZlib()

	if err := sr.streamFoldersToSink(false, sink, onProgress); err != nil {
		return err
	}
	hasMore, err := sr.hasRemaining()
	if err != nil {
		return err
	}
	if hasMore {
		if _, err := sr.readUint32(); err != nil {
			return err
		}
	}
	hasMore, err = sr.hasRemaining()
	if err != nil {
		return err
	}
	if hasMore {
		if err := sr.streamFoldersToSink(true, sink, onProgress); err != nil {
			return err
		}
	}
	if _, err := sr.hasRemaining(); err != nil {
		return err
	}
	return nil
}

// UnpackSharedFileListResponse decompresses and parses a SharedFileListResponse body
// subject to the 128 MiB decompression bomb guard.
func UnpackSharedFileListResponse(zlibBody []byte) (*SharedFileListResponse, error) {
	return UnpackSharedFileListResponseReader(bytes.NewReader(zlibBody), MaxDecompressedSize)
}

// UnpackSharedFileListResponseReader streams, decompresses, and parses a SharedFileListResponse
// body from r without buffering the full compressed or uncompressed payload in memory.
func UnpackSharedFileListResponseReader(r io.Reader, maxDecompressed int64) (*SharedFileListResponse, error) {
	sr, closeZlib, err := newZlibStreamReader(r, maxDecompressed)
	if err != nil {
		return nil, err
	}
	defer closeZlib()

	pub, err := sr.readShareFolders(true)
	if err != nil {
		return nil, err
	}
	msg := &SharedFileListResponse{
		PublicFolders: pub,
	}
	hasMore, err := sr.hasRemaining()
	if err != nil {
		return nil, err
	}
	if hasMore {
		unk, err := sr.readUint32()
		if err != nil {
			return nil, err
		}
		msg.Unknown = unk
	}
	hasMore, err = sr.hasRemaining()
	if err != nil {
		return nil, err
	}
	if hasMore {
		priv, err := sr.readShareFolders(true)
		if err != nil {
			return nil, err
		}
		msg.PrivateFolders = priv
	}
	// Trigger final check in case trailing bytes after PrivateFolders pushed past maxDecompressed.
	if _, err := sr.hasRemaining(); err != nil {
		return nil, err
	}
	return msg, nil
}

func newZlibStreamReader(r io.Reader, maxDecompressed int64) (*streamReader, func(), error) {
	if maxDecompressed <= 0 {
		maxDecompressed = MaxDecompressedSize
	}
	zr, err := zlib.NewReader(r)
	if err != nil {
		return nil, nil, fmt.Errorf("slsk: invalid zlib stream: %w", err)
	}
	lr := &io.LimitedReader{R: zr, N: maxDecompressed + 1}
	sr := &streamReader{
		br:  bufio.NewReaderSize(lr, 32*1024),
		lr:  lr,
		max: maxDecompressed,
	}
	return sr, func() { _ = zr.Close() }, nil
}

type streamReader struct {
	br           *bufio.Reader
	lr           *io.LimitedReader
	max          int64
	consumed     int64
	scratch8     [8]byte
	strScratch   []byte
	latinScratch []byte
}

func (sr *streamReader) readExact(dst []byte) error {
	for len(dst) > 0 {
		n, err := sr.br.Read(dst)
		sr.consumed += int64(n)
		dst = dst[n:]
		if err != nil {
			return sr.mapErr(err)
		}
	}
	return nil
}

func (sr *streamReader) account(n int64) error {
	sr.consumed += n
	if sr.consumed > sr.max {
		return ErrDecompressedTooLarge
	}
	return nil
}

func (sr *streamReader) mapErr(err error) error {
	if sr.consumed > sr.max || sr.lr.N <= 0 {
		return ErrDecompressedTooLarge
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrUnexpectedEOF
	}
	return err
}

func (sr *streamReader) hasRemaining() (bool, error) {
	if sr.consumed > sr.max {
		return false, ErrDecompressedTooLarge
	}
	_, err := sr.br.Peek(1)
	if err == nil {
		if sr.consumed >= sr.max {
			return false, ErrDecompressedTooLarge
		}
		return true, nil
	}
	if sr.lr.N <= 0 {
		return false, ErrDecompressedTooLarge
	}
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return false, err
}

func (sr *streamReader) readUint8() (uint8, error) {
	b, err := sr.br.ReadByte()
	if err != nil {
		return 0, sr.mapErr(err)
	}
	if err := sr.account(1); err != nil {
		return 0, err
	}
	return b, nil
}

func (sr *streamReader) readBool() (bool, error) {
	b, err := sr.readUint8()
	return b != 0, err
}

func (sr *streamReader) readUint32() (uint32, error) {
	b := sr.scratch8[:4]
	if err := sr.readExact(b); err != nil {
		return 0, err
	}
	if sr.consumed > sr.max {
		return 0, ErrDecompressedTooLarge
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (sr *streamReader) readFileSize() (uint64, error) {
	b := sr.scratch8[:8]
	if err := sr.readExact(b); err != nil {
		return 0, err
	}
	if sr.consumed > sr.max {
		return 0, ErrDecompressedTooLarge
	}
	if b[7] == 0xFF {
		return uint64(binary.LittleEndian.Uint32(b[:4])), nil
	}
	return binary.LittleEndian.Uint64(b), nil
}

func (sr *streamReader) readStringBytes() ([]byte, error) {
	n, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	const streamChunk = 32 * 1024
	total := int(n)
	if total < 0 {
		return nil, ErrUnexpectedEOF
	}
	buf := sr.strScratch[:0]
	for len(buf) < total {
		step := min(total-len(buf), streamChunk)
		off := len(buf)
		if cap(buf) < off+step {
			growCap := max(off+step, min(total, off*2+step))
			grown := make([]byte, off, growCap)
			copy(grown, buf)
			buf = grown
		}
		buf = buf[:off+step]
		rn, err := sr.br.Read(buf[off:])
		sr.consumed += int64(rn)
		if err != nil && !errors.Is(err, io.EOF) {
			sr.strScratch = buf[:0]
			return nil, sr.mapErr(err)
		}
		if rn == 0 && len(buf) < total {
			sr.strScratch = buf[:0]
			return nil, sr.mapErr(io.EOF)
		}
		if rn < step {
			// Finish remaining bytes in this step if Read returned a partial chunk.
			if err := sr.readExact(buf[off+rn:]); err != nil {
				sr.strScratch = buf[:0]
				return nil, err
			}
		}
		if sr.consumed > sr.max {
			sr.strScratch = buf[:0]
			return nil, ErrDecompressedTooLarge
		}
	}
	sr.strScratch = buf
	if utf8.Valid(buf) {
		return buf, nil
	}
	return sr.decodeLatin1Scratch(buf), nil
}

func (sr *streamReader) decodeLatin1Scratch(b []byte) []byte {
	dst := sr.latinScratch[:0]
	if need := len(b) * 2; cap(dst) < need {
		dst = make([]byte, 0, need)
	}
	for _, c := range b {
		dst = utf8.AppendRune(dst, rune(c))
	}
	sr.latinScratch = dst
	return dst
}

func (sr *streamReader) readString() (string, error) {
	b, err := sr.readStringBytes()
	if err != nil || len(b) == 0 {
		return "", err
	}
	return string(b), nil
}

func (sr *streamReader) skipString() error {
	n, err := sr.readUint32()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	copied, err := io.CopyN(io.Discard, sr.br, int64(n))
	sr.consumed += copied
	if err != nil {
		return sr.mapErr(err)
	}
	if sr.consumed > sr.max {
		return ErrDecompressedTooLarge
	}
	return nil
}

func (sr *streamReader) readFileAttributes() (FileAttributes, error) {
	var attrs FileAttributes
	count, err := sr.readUint32()
	if err != nil {
		return attrs, err
	}
	for range count {
		key, err := sr.readUint32()
		if err != nil {
			return attrs, err
		}
		val, err := sr.readUint32()
		if err != nil {
			return attrs, err
		}
		switch FileAttribute(key) {
		case AttrBitrate:
			attrs.Bitrate = val
			attrs.Present |= AttrPresentBitrate
		case AttrLength:
			attrs.Length = val
			attrs.Present |= AttrPresentLength
		case AttrVBR:
			attrs.VBR = val
			attrs.Present |= AttrPresentVBR
		case AttrSampleRate:
			attrs.SampleRate = val
			attrs.Present |= AttrPresentSampleRate
		case AttrBitDepth:
			attrs.BitDepth = val
			attrs.Present |= AttrPresentBitDepth
		case AttrEncoder:
		}
	}
	return attrs, nil
}

func (sr *streamReader) readOneFileBytes() (code uint8, name []byte, size uint64, attrs FileAttributes, err error) {
	code, err = sr.readUint8()
	if err != nil {
		return 0, nil, 0, attrs, err
	}
	if code == 0 {
		return 0, nil, 0, attrs, ErrInvalidCode
	}
	name, err = sr.readStringBytes()
	if err != nil {
		return 0, nil, 0, attrs, err
	}
	size, err = sr.readFileSize()
	if err != nil {
		return 0, nil, 0, attrs, err
	}
	if err := sr.skipString(); err != nil {
		return 0, nil, 0, attrs, err
	}
	attrs, err = sr.readFileAttributes()
	if err != nil {
		return 0, nil, 0, attrs, err
	}
	return code, name, size, attrs, nil
}

func (sr *streamReader) readOneFile() (SharedFile, error) {
	code, name, size, attrs, err := sr.readOneFileBytes()
	if err != nil {
		return SharedFile{}, err
	}
	return SharedFile{
		Code:  code,
		Path:  string(name),
		Size:  size,
		Attrs: attrs,
	}, nil
}

func (sr *streamReader) streamFoldersToSink(isPrivate bool, sink BrowseStreamSink, onProgress func(int64)) error {
	count, err := sr.readUint32()
	if err != nil {
		return err
	}
	var lastReported int64
	for range count {
		dir, err := sr.readStringBytes()
		if err != nil {
			return err
		}
		fileCount, err := sr.readUint32()
		if err != nil {
			return err
		}
		folderIdx := sink.BeginFolderBytes(dir, isPrivate, min(int(fileCount), 4096))
		for range fileCount {
			_, name, size, attrs, err := sr.readOneFileBytes()
			if err != nil {
				return err
			}
			sink.AddFileBytes(
				folderIdx,
				name,
				size,
				attrs.Length,
				attrs.Bitrate,
				attrs.SampleRate,
				uint8(attrs.BitDepth),
				attrs.VBR != 0,
			)
			if onProgress != nil && sr.consumed-lastReported >= 1<<20 {
				lastReported = sr.consumed
				onProgress(sr.consumed)
			}
		}
	}
	if onProgress != nil && sr.consumed != lastReported {
		onProgress(sr.consumed)
	}
	return nil
}

func (sr *streamReader) readFiles() ([]SharedFile, error) {
	count, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	files := make([]SharedFile, 0, min(int(count), 256))
	for range count {
		sf, err := sr.readOneFile()
		if err != nil {
			return nil, err
		}
		files = append(files, sf)
	}
	if len(files) > 1 {
		slices.SortFunc(files, func(a, b SharedFile) int {
			return strings.Compare(a.Path, b.Path)
		})
	}
	return files, nil
}

func (sr *streamReader) readShareFolders(sortFolders bool) ([]ShareFolder, error) {
	count, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	folders := make([]ShareFolder, 0, min(int(count), 1024))
	for range count {
		dir, err := sr.readString()
		if err != nil {
			return nil, err
		}
		files, err := sr.readFiles()
		if err != nil {
			return nil, err
		}
		folders = append(folders, ShareFolder{Path: dir, Files: files})
	}
	if sortFolders && len(folders) > 1 {
		slices.SortFunc(folders, func(a, b ShareFolder) int {
			return strings.Compare(a.Path, b.Path)
		})
	}
	return folders, nil
}

// FileSearchRequest is the direct peer search message (code 8, obsolete).
type FileSearchRequest struct {
	Token      uint32
	SearchTerm string
}

func (m *FileSearchRequest) Code() uint32 { return CodeFileSearchRequest }
func (m *FileSearchRequest) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.SearchTerm))
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// FileSearchResponse carries zlib-compressed search hits from a peer (code 9).
type FileSearchResponse struct {
	SearchUsername   string
	Token            uint32
	PublicFiles      []SharedFile
	SlotAvailable    bool
	UploadSpeed      uint32
	NumQueuedUploads uint32
	Unknown          uint32
	PrivateFiles     []SharedFile
	Rejected         bool // set when filtered out before full decompression
}

func (m *FileSearchResponse) Code() uint32 { return CodeFileSearchResponse }
func (m *FileSearchResponse) Pack() ([]byte, error) {
	w := NewWriter(256)
	w.WriteString(m.SearchUsername)
	w.WriteUint32(m.Token)
	w.WriteUint32(uint32(len(m.PublicFiles)))
	for _, f := range m.PublicFiles {
		PackFileInfo(w, f)
	}
	w.WriteBool(m.SlotAvailable)
	w.WriteUint32(m.UploadSpeed)
	w.WriteUint32(m.NumQueuedUploads)
	w.WriteUint32(m.Unknown)
	w.WriteUint32(uint32(len(m.PrivateFiles)))
	for _, f := range m.PrivateFiles {
		PackFileInfo(w, f)
	}
	return CompressZlib(w.Bytes())
}

// UnpackFileSearchResponseWithFilter peeks search_username and token first, invokes allow
// (if non-nil), and only decompresses the remaining payload up to 128 MiB if allowed.
func UnpackFileSearchResponseWithFilter(zlibBody []byte, allow func(token uint32) bool) (*FileSearchResponse, error) {
	return UnpackFileSearchResponseWithLimit(zlibBody, MaxDecompressedSize, allow)
}

// UnpackFileSearchResponseWithLimit behaves like UnpackFileSearchResponseWithFilter with a configurable maxDecompressed cap.
func UnpackFileSearchResponseWithLimit(zlibBody []byte, maxDecompressed int64, allow func(token uint32) bool) (*FileSearchResponse, error) {
	return UnpackFileSearchResponseReader(bytes.NewReader(zlibBody), maxDecompressed, allow)
}

// UnpackFileSearchResponseReader streams, decompresses, and parses a FileSearchResponse from r
// without buffering the full compressed or uncompressed payload in memory.
func UnpackFileSearchResponseReader(r io.Reader, maxDecompressed int64, allow func(token uint32) bool) (*FileSearchResponse, error) {
	sr, closeZlib, err := newZlibStreamReader(r, maxDecompressed)
	if err != nil {
		return nil, err
	}
	defer closeZlib()

	username, err := sr.readString()
	if err != nil {
		return nil, err
	}
	token, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	if allow != nil && !allow(token) {
		return &FileSearchResponse{
			SearchUsername: username,
			Token:          token,
			Rejected:       true,
		}, nil
	}

	pub, err := sr.readFiles()
	if err != nil {
		return nil, err
	}
	slotAvail, err := sr.readBool()
	if err != nil {
		return nil, err
	}
	speed, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	queued, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	msg := &FileSearchResponse{
		SearchUsername:   username,
		Token:            token,
		PublicFiles:      pub,
		SlotAvailable:    slotAvail,
		UploadSpeed:      speed,
		NumQueuedUploads: queued,
	}
	hasMore, err := sr.hasRemaining()
	if err != nil {
		return nil, err
	}
	if hasMore {
		unk, err := sr.readUint32()
		if err != nil {
			return nil, err
		}
		msg.Unknown = unk
	}
	hasMore, err = sr.hasRemaining()
	if err != nil {
		return nil, err
	}
	if hasMore {
		priv, err := sr.readFiles()
		if err != nil {
			return nil, err
		}
		msg.PrivateFiles = priv
	}
	if _, err := sr.hasRemaining(); err != nil {
		return nil, err
	}
	return msg, nil
}

// UserInfoRequest requests a peer's profile description, picture, and queue info (code 15).
type UserInfoRequest struct{}

func (m *UserInfoRequest) Code() uint32          { return CodeUserInfoRequest }
func (m *UserInfoRequest) Pack() ([]byte, error) { return nil, nil }

// UserInfoResponse carries a peer's profile info and optional picture (code 16).
type UserInfoResponse struct {
	Description         string
	Picture             []byte
	NumUploadSlots      uint32
	NumQueuedUploads    uint32
	SlotAvailable       bool
	UploadPermission    uint32
	HasUploadPermission bool
}

func (m *UserInfoResponse) Code() uint32 { return CodeUserInfoResponse }
func (m *UserInfoResponse) Pack() ([]byte, error) {
	w := NewWriter(24 + len(m.Description) + len(m.Picture))
	w.WriteString(m.Description)
	if len(m.Picture) > 0 {
		w.WriteBool(true)
		w.WriteBytes(m.Picture)
	} else {
		w.WriteBool(false)
	}
	w.WriteUint32(m.NumUploadSlots)
	w.WriteUint32(m.NumQueuedUploads)
	w.WriteBool(m.SlotAvailable)
	w.WriteUint32(m.UploadPermission)
	return w.Bytes(), nil
}

func unpackUserInfoResponse(r *Reader) (*UserInfoResponse, error) {
	desc, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	hasPic, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	var pic []byte
	if hasPic {
		pic, err = r.ReadBytes()
		if err != nil {
			return nil, err
		}
	}
	slots, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	queued, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	slotAvail, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	msg := &UserInfoResponse{
		Description:      desc,
		Picture:          pic,
		NumUploadSlots:   slots,
		NumQueuedUploads: queued,
		SlotAvailable:    slotAvail,
	}
	// Museek+ sends slot_available as uint32, leaving 3 trailing garbage bytes before EOF.
	if r.Remaining() >= 4 {
		perm, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		msg.UploadPermission = perm
		msg.HasUploadPermission = true
	}
	return msg, nil
}

// FolderContentsRequest requests the contents of a single folder (code 36).
type FolderContentsRequest struct {
	Token        uint32
	FolderPath   string
	LegacyClient bool
}

func (m *FolderContentsRequest) Code() uint32 { return CodeFolderContentsRequest }
func (m *FolderContentsRequest) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.FolderPath))
	w.WriteUint32(m.Token)
	if m.LegacyClient {
		w.WriteLegacyString(m.FolderPath)
	} else {
		w.WriteString(m.FolderPath)
	}
	return w.Bytes(), nil
}

// FolderContentsResponse carries zlib-compressed folder contents (code 37).
type FolderContentsResponse struct {
	Token      uint32
	FolderPath string
	Folders    []ShareFolder
	Rejected   bool
}

func (m *FolderContentsResponse) Code() uint32 { return CodeFolderContentsResponse }
func (m *FolderContentsResponse) Pack() ([]byte, error) {
	w := NewWriter(64 + len(m.FolderPath))
	w.WriteUint32(m.Token)
	w.WriteString(m.FolderPath)
	if len(m.Folders) > 0 {
		w.WriteUint32(uint32(len(m.Folders)))
		for _, folder := range m.Folders {
			w.WriteString(folder.Path)
			w.WriteUint32(uint32(len(folder.Files)))
			for _, f := range folder.Files {
				PackFileInfo(w, f)
			}
		}
	} else {
		w.WriteUint32(0)
	}
	return CompressZlib(w.Bytes())
}

// UnpackFolderContentsResponseWithFilter peeks token and folder_path first, invokes allow
// (if non-nil), and only decompresses the remaining payload up to 128 MiB if allowed.
func UnpackFolderContentsResponseWithFilter(
	zlibBody []byte,
	allow func(token uint32, folderPath string) bool,
) (*FolderContentsResponse, error) {
	return UnpackFolderContentsResponseWithLimit(zlibBody, MaxDecompressedSize, allow)
}

// UnpackFolderContentsResponseWithLimit behaves like UnpackFolderContentsResponseWithFilter with a configurable maxDecompressed cap.
func UnpackFolderContentsResponseWithLimit(
	zlibBody []byte,
	maxDecompressed int64,
	allow func(token uint32, folderPath string) bool,
) (*FolderContentsResponse, error) {
	return UnpackFolderContentsResponseReader(bytes.NewReader(zlibBody), maxDecompressed, allow)
}

// UnpackFolderContentsResponseReader streams, decompresses, and parses a FolderContentsResponse from r
// without buffering the full compressed or uncompressed payload in memory.
func UnpackFolderContentsResponseReader(
	r io.Reader,
	maxDecompressed int64,
	allow func(token uint32, folderPath string) bool,
) (*FolderContentsResponse, error) {
	sr, closeZlib, err := newZlibStreamReader(r, maxDecompressed)
	if err != nil {
		return nil, err
	}
	defer closeZlib()

	token, err := sr.readUint32()
	if err != nil {
		return nil, err
	}
	folderPath, err := sr.readString()
	if err != nil {
		return nil, err
	}
	if allow != nil && !allow(token, folderPath) {
		return &FolderContentsResponse{
			Token:      token,
			FolderPath: folderPath,
			Rejected:   true,
		}, nil
	}

	folders, err := sr.readShareFolders(false)
	if err != nil {
		return nil, err
	}
	if _, err := sr.hasRemaining(); err != nil {
		return nil, err
	}
	return &FolderContentsResponse{
		Token:      token,
		FolderPath: folderPath,
		Folders:    folders,
	}, nil
}

// TransferRequest proposes a file upload or download transfer (code 40).
type TransferRequest struct {
	Direction TransferDirection
	Token     uint32
	FilePath  string
	FileSize  uint64
}

func (m *TransferRequest) Code() uint32 { return CodeTransferRequest }
func (m *TransferRequest) Pack() ([]byte, error) {
	w := NewWriter(20 + len(m.FilePath))
	w.WriteUint32(uint32(m.Direction))
	w.WriteUint32(m.Token)
	w.WriteString(m.FilePath)
	if m.Direction == TransferUpload {
		w.WriteUint64(m.FileSize)
	}
	return w.Bytes(), nil
}

func unpackTransferRequest(r *Reader) (*TransferRequest, error) {
	dir, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	fp, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	msg := &TransferRequest{
		Direction: TransferDirection(dir),
		Token:     tok,
		FilePath:  fp,
	}
	if msg.Direction == TransferUpload {
		sz, err := r.ReadUint64()
		if err != nil {
			return nil, err
		}
		msg.FileSize = sz
	}
	return msg, nil
}

// TransferResponse accepts or rejects a TransferRequest (code 41).
type TransferResponse struct {
	Token       uint32
	Allowed     bool
	Reason      string
	FileSize    uint64
	HasFileSize bool
}

func (m *TransferResponse) Code() uint32 { return CodeTransferResponse }
func (m *TransferResponse) Pack() ([]byte, error) {
	w := NewWriter(16 + len(m.Reason))
	w.WriteUint32(m.Token)
	w.WriteBool(m.Allowed)
	if !m.Allowed {
		if m.Reason == "" {
			return nil, errors.New("slsk: TransferResponse rejection requires Reason")
		}
		w.WriteString(m.Reason)
	} else if m.HasFileSize || m.FileSize > 0 {
		w.WriteUint64(m.FileSize)
	}
	return w.Bytes(), nil
}

func unpackTransferResponse(r *Reader) (*TransferResponse, error) {
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	allowed, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	msg := &TransferResponse{Token: tok, Allowed: allowed}
	if !allowed {
		reason, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		msg.Reason = reason
	} else if r.HasRemaining() {
		sz, err := r.ReadUint64()
		if err != nil {
			return nil, err
		}
		msg.FileSize = sz
		msg.HasFileSize = true
	}
	return msg, nil
}

// PlaceholdUpload (code 42, obsolete).
type PlaceholdUpload struct{ FilePath string }

func (m *PlaceholdUpload) Code() uint32 { return CodePlaceholdUpload }
func (m *PlaceholdUpload) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.FilePath))
	w.WriteString(m.FilePath)
	return w.Bytes(), nil
}

// QueueUpload requests a peer to enqueue a file upload to us (code 43).
type QueueUpload struct {
	FilePath     string
	LegacyClient bool
}

func (m *QueueUpload) Code() uint32 { return CodeQueueUpload }
func (m *QueueUpload) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.FilePath))
	if m.LegacyClient {
		w.WriteLegacyString(m.FilePath)
	} else {
		w.WriteString(m.FilePath)
	}
	return w.Bytes(), nil
}

// PlaceInQueueResponse reports our queue position for a file (code 44).
type PlaceInQueueResponse struct {
	FilePath string
	Place    uint32
}

func (m *PlaceInQueueResponse) Code() uint32 { return CodePlaceInQueueResponse }
func (m *PlaceInQueueResponse) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.FilePath))
	w.WriteString(m.FilePath)
	w.WriteUint32(m.Place)
	return w.Bytes(), nil
}

// UploadFailed notifies that an upload failed or its file connection dropped (code 46).
type UploadFailed struct{ FilePath string }

func (m *UploadFailed) Code() uint32 { return CodeUploadFailed }
func (m *UploadFailed) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.FilePath))
	w.WriteString(m.FilePath)
	return w.Bytes(), nil
}

// UploadDenied rejects a QueueUpload request with a reason (code 50).
type UploadDenied struct {
	FilePath string
	Reason   string
}

func (m *UploadDenied) Code() uint32 { return CodeUploadDenied }
func (m *UploadDenied) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.FilePath) + len(m.Reason))
	w.WriteString(m.FilePath)
	w.WriteString(m.Reason)
	return w.Bytes(), nil
}

// PlaceInQueueRequest asks a peer for our queue position for a file (code 51).
type PlaceInQueueRequest struct {
	FilePath     string
	LegacyClient bool
}

func (m *PlaceInQueueRequest) Code() uint32 { return CodePlaceInQueueRequest }
func (m *PlaceInQueueRequest) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.FilePath))
	if m.LegacyClient {
		w.WriteLegacyString(m.FilePath)
	} else {
		w.WriteString(m.FilePath)
	}
	return w.Bytes(), nil
}

// UploadQueueNotification (code 52, deprecated).
type UploadQueueNotification struct{}

func (m *UploadQueueNotification) Code() uint32          { return CodeUploadQueueNotification }
func (m *UploadQueueNotification) Pack() ([]byte, error) { return nil, nil }

// UnknownPeerMessage (code 12547).
type UnknownPeerMessage struct{}

func (m *UnknownPeerMessage) Code() uint32          { return CodeUnknownPeerMessage }
func (m *UnknownPeerMessage) Pack() ([]byte, error) { return nil, nil }

// UnpackPeerMessage decodes a Peer ("P") wire payload by uint32 code.
// Unknown codes return (nil, nil).
func UnpackPeerMessage(code uint32, payload []byte) (PeerMessage, error) {
	r := NewReader(payload)
	switch code {
	case CodeSharedFileListRequest:
		return &SharedFileListRequest{}, nil
	case CodeSharedFileListResponse:
		return UnpackSharedFileListResponse(payload)
	case CodeFileSearchRequest:
		tok, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		term, err := r.ReadString()
		return &FileSearchRequest{Token: tok, SearchTerm: term}, err
	case CodeFileSearchResponse:
		return UnpackFileSearchResponseWithFilter(payload, nil)
	case CodeUserInfoRequest:
		return &UserInfoRequest{}, nil
	case CodeUserInfoResponse:
		return unpackUserInfoResponse(r)
	case CodeFolderContentsRequest:
		tok, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		dir, err := r.ReadString()
		return &FolderContentsRequest{Token: tok, FolderPath: dir}, err
	case CodeFolderContentsResponse:
		return UnpackFolderContentsResponseWithFilter(payload, nil)
	case CodeTransferRequest:
		return unpackTransferRequest(r)
	case CodeTransferResponse:
		return unpackTransferResponse(r)
	case CodePlaceholdUpload:
		fp, err := r.ReadString()
		return &PlaceholdUpload{FilePath: fp}, err
	case CodeQueueUpload:
		fp, err := r.ReadString()
		return &QueueUpload{FilePath: fp}, err
	case CodePlaceInQueueResponse:
		fp, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		place, err := r.ReadUint32()
		return &PlaceInQueueResponse{FilePath: fp, Place: place}, err
	case CodeUploadFailed:
		fp, err := r.ReadString()
		return &UploadFailed{FilePath: fp}, err
	case CodeUploadDenied:
		fp, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		reason, err := r.ReadString()
		return &UploadDenied{FilePath: fp, Reason: reason}, err
	case CodePlaceInQueueRequest:
		fp, err := r.ReadString()
		return &PlaceInQueueRequest{FilePath: fp}, err
	case CodeUploadQueueNotification:
		return &UploadQueueNotification{}, nil
	case CodeUnknownPeerMessage:
		return &UnknownPeerMessage{}, nil
	default:
		return nil, nil
	}
}

// FileTransferInit is the 4-byte unframed handshake sent by the uploader on an "F" socket.
type FileTransferInit struct {
	Token uint32
}

// Pack encodes FileTransferInit as 4 little-endian bytes.
func (m FileTransferInit) Pack() []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], m.Token)
	return b[:]
}

// ReadFileTransferInit reads the 4-byte FileTransferInit from r.
func ReadFileTransferInit(r io.Reader) (FileTransferInit, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return FileTransferInit{}, err
	}
	return FileTransferInit{Token: binary.LittleEndian.Uint32(b[:])}, nil
}

// FileOffset is the 8-byte unframed resume offset sent by the downloader on an "F" socket.
type FileOffset struct {
	Offset uint64
}

// Pack encodes FileOffset as 8 little-endian bytes.
func (m FileOffset) Pack() []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], m.Offset)
	return b[:]
}

// ReadFileOffset reads the 8-byte FileOffset from r.
func ReadFileOffset(r io.Reader) (FileOffset, error) {
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return FileOffset{}, err
	}
	return FileOffset{Offset: binary.LittleEndian.Uint64(b[:])}, nil
}
