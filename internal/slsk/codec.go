// Package slsk implements Soulseek wire protocol framing, message codecs,
// and server/peer/distributed connection management.
package slsk

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// ServerUsername is reserved and cannot be used by peers.
	ServerUsername = "server"

	// ZlibCompressionLevel matches nicotine-plus ZLIB_COMPRESSION_LEVEL.
	ZlibCompressionLevel = 4

	// MaxDecompressedSize caps zlib decompression at 128 MiB to guard against zip bombs.
	MaxDecompressedSize = 128 << 20

	// MaxUsernameSize caps accepted peer/branch-root usernames (256 bytes).
	MaxUsernameSize = 256
)

var (
	// ErrUnexpectedEOF indicates a truncated frame or field.
	ErrUnexpectedEOF = errors.New("slsk: unexpected end of data")
	// ErrInvalidCode indicates an invalid or zero wire code where disallowed.
	ErrInvalidCode = errors.New("slsk: invalid wire code")
	// ErrInvalidIP indicates an invalid or non-IPv4 address.
	ErrInvalidIP = errors.New("slsk: invalid IPv4 address")
	// ErrFrameTooLarge indicates a frame exceeding the protocol size limit.
	ErrFrameTooLarge = errors.New("slsk: frame exceeds maximum allowed size")
	// ErrFrameTooSmall indicates a frame shorter than its header size.
	ErrFrameTooSmall = errors.New("slsk: frame smaller than header size")
	// ErrDecompressedTooLarge indicates a zlib payload exceeding the 128 MiB guard.
	ErrDecompressedTooLarge = errors.New("slsk: decompressed payload exceeds 128 MiB limit")
	// ErrInvalidCount indicates a wire count larger than remaining payload bytes allow.
	ErrInvalidCount = errors.New("slsk: element count exceeds remaining bytes")
)

// MessageType identifies the Soulseek wire channel/namespace.
type MessageType string

const (
	MsgTypeInit        MessageType = "I"
	MsgTypeServer      MessageType = "S"
	MsgTypePeer        MessageType = "P"
	MsgTypeFile        MessageType = "F"
	MsgTypeDistributed MessageType = "D"
)

// UserStatus represents a Soulseek user's presence status.
type UserStatus uint32

const (
	StatusOffline UserStatus = 0
	StatusAway    UserStatus = 1
	StatusOnline  UserStatus = 2
)

// RoomType represents public vs private chatrooms.
type RoomType uint32

const (
	RoomPublic  RoomType = 0
	RoomPrivate RoomType = 1
)

// TransferDirection identifies download vs upload in TransferRequest.
type TransferDirection uint32

const (
	TransferDownload TransferDirection = 0
	TransferUpload   TransferDirection = 1
)

// FileAttribute identifies Soulseek file metadata keys in FileInfo.
type FileAttribute uint32

const (
	AttrBitrate    FileAttribute = 0
	AttrLength     FileAttribute = 1
	AttrVBR        FileAttribute = 2
	AttrEncoder    FileAttribute = 3 // Obsolete
	AttrSampleRate FileAttribute = 4
	AttrBitDepth   FileAttribute = 5
)

// Presence bitmask bits for FileAttributes.Present.
const (
	AttrPresentBitrate uint8 = 1 << iota
	AttrPresentLength
	AttrPresentVBR
	AttrPresentSampleRate
	AttrPresentBitDepth
)

// Standard Login rejection reasons.
const (
	RejectInvalidUsername = "INVALIDUSERNAME"
	RejectEmptyPassword   = "EMPTYPASSWORD"
	RejectInvalidPassword = "INVALIDPASS"
	RejectInvalidVersion  = "INVALIDVERSION"
	RejectServerFull      = "SVRFULL"
	RejectServerPrivate   = "SVRPRIVATE"
)

// Standard TransferResponse rejection reasons.
const (
	TransferRejectQueued           = "Queued"
	TransferRejectComplete         = "Complete"
	TransferRejectCancelled        = "Cancelled"
	TransferRejectFileReadError    = "File read error."
	TransferRejectFileNotShared    = "File not shared."
	TransferRejectBanned           = "Banned"
	TransferRejectPendingShutdown  = "Pending shutdown."
	TransferRejectTooManyFiles     = "Too many files"
	TransferRejectTooManyMegabytes = "Too many megabytes"
	TransferRejectDisallowedExt    = "Disallowed extension"
)

// Writer encodes Soulseek little-endian wire primitives into a byte buffer.
type Writer struct {
	buf []byte
}

// NewWriter returns a Writer pre-sized to capacity capHint.
func NewWriter(capHint int) *Writer {
	return &Writer{buf: make([]byte, 0, capHint)}
}

// Bytes returns the underlying encoded bytes.
func (w *Writer) Bytes() []byte { return w.buf }

// Len returns the number of bytes written so far.
func (w *Writer) Len() int { return len(w.buf) }

// Reset clears the buffer while retaining capacity.
func (w *Writer) Reset() { w.buf = w.buf[:0] }

// WriteUint8 appends an unsigned 8-bit integer.
func (w *Writer) WriteUint8(v uint8) {
	w.buf = append(w.buf, v)
}

// WriteBool appends a 1-byte boolean (1 for true, 0 for false).
func (w *Writer) WriteBool(v bool) {
	if v {
		w.buf = append(w.buf, 1)
		return
	}
	w.buf = append(w.buf, 0)
}

// WriteUint16 appends a little-endian uint16.
func (w *Writer) WriteUint16(v uint16) {
	w.buf = binary.LittleEndian.AppendUint16(w.buf, v)
}

// WriteInt32 appends a little-endian int32.
func (w *Writer) WriteInt32(v int32) {
	w.buf = binary.LittleEndian.AppendUint32(w.buf, uint32(v))
}

// WriteUint32 appends a little-endian uint32.
func (w *Writer) WriteUint32(v uint32) {
	w.buf = binary.LittleEndian.AppendUint32(w.buf, v)
}

// WriteUint64 appends a little-endian uint64.
func (w *Writer) WriteUint64(v uint64) {
	w.buf = binary.LittleEndian.AppendUint64(w.buf, v)
}

// WriteRaw appends raw bytes without a length prefix.
func (w *Writer) WriteRaw(b []byte) {
	w.buf = append(w.buf, b...)
}

// WriteBytes appends a uint32-length-prefixed byte slice.
func (w *Writer) WriteBytes(b []byte) {
	w.WriteUint32(uint32(len(b)))
	w.buf = append(w.buf, b...)
}

// WriteString appends a uint32-length-prefixed UTF-8 string.
func (w *Writer) WriteString(s string) {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	w.WriteUint32(uint32(len(s)))
	w.buf = append(w.buf, s...)
}

// WriteValidUTF8Bytes appends a uint32-length-prefixed UTF-8 byte slice without copying
// on valid UTF-8, sanitizing invalid sequences identically to WriteString.
func (w *Writer) WriteValidUTF8Bytes(b []byte) {
	if utf8.Valid(b) {
		w.WriteBytes(b)
		return
	}
	w.WriteString(strings.ToValidUTF8(string(b), "\uFFFD"))
}

// WriteLegacyString encodes s as ISO-8859-1 (latin-1) if all runes fit in 0..255,
// falling back to UTF-8 otherwise (matching nicotine-plus pack_string is_legacy).
func (w *Writer) WriteLegacyString(s string) {
	var latin1 []byte
	canLatin1 := true
	for _, r := range s {
		if r > 0xFF || r == utf8.RuneError {
			canLatin1 = false
			break
		}
		latin1 = append(latin1, byte(r))
	}
	if canLatin1 {
		w.WriteBytes(latin1)
		return
	}
	w.WriteString(s)
}

// WriteStrings writes a uint32 count followed by each string.
func (w *Writer) WriteStrings(ss []string) {
	w.WriteUint32(uint32(len(ss)))
	for _, s := range ss {
		w.WriteString(s)
	}
}

// WriteIP encodes an IPv4 address in Soulseek's reversed 4-byte wire order.
func (w *Writer) WriteIP(ip netip.Addr) error {
	ip = ip.Unmap()
	if !ip.Is4() {
		return ErrInvalidIP
	}
	a := ip.As4()
	w.buf = append(w.buf, a[3], a[2], a[1], a[0])
	return nil
}

// Reader decodes Soulseek little-endian wire primitives from a byte slice.
type Reader struct {
	buf    []byte
	offset int
}

// NewReader creates a Reader over buf.
func NewReader(buf []byte) *Reader {
	return &Reader{buf: buf}
}

// Offset returns the current read cursor position.
func (r *Reader) Offset() int { return r.offset }

// SetOffset sets the read cursor position, clamped within bounds.
func (r *Reader) SetOffset(off int) error {
	if off < 0 || off > len(r.buf) {
		return ErrUnexpectedEOF
	}
	r.offset = off
	return nil
}

// Remaining returns the number of unread bytes.
func (r *Reader) Remaining() int { return len(r.buf) - r.offset }

// HasRemaining reports whether any unread bytes remain.
func (r *Reader) HasRemaining() bool { return r.offset < len(r.buf) }

// RemainingBytes returns a slice of the unread portion of the buffer.
func (r *Reader) RemainingBytes() []byte { return r.buf[r.offset:] }

// ReadUint8 reads an unsigned 8-bit integer.
func (r *Reader) ReadUint8() (uint8, error) {
	if r.Remaining() < 1 {
		return 0, ErrUnexpectedEOF
	}
	v := r.buf[r.offset]
	r.offset++
	return v, nil
}

// ReadBool reads a 1-byte boolean (non-zero is true).
func (r *Reader) ReadBool() (bool, error) {
	v, err := r.ReadUint8()
	return v != 0, err
}

// ReadUint16 reads a little-endian uint16.
func (r *Reader) ReadUint16() (uint16, error) {
	if r.Remaining() < 2 {
		return 0, ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint16(r.buf[r.offset : r.offset+2])
	r.offset += 2
	return v, nil
}

// ReadInt32 reads a little-endian int32.
func (r *Reader) ReadInt32() (int32, error) {
	v, err := r.ReadUint32()
	return int32(v), err
}

// ReadUint32 reads a little-endian uint32.
func (r *Reader) ReadUint32() (uint32, error) {
	if r.Remaining() < 4 {
		return 0, ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint32(r.buf[r.offset : r.offset+4])
	r.offset += 4
	return v, nil
}

// ReadUint64 reads a little-endian uint64.
func (r *Reader) ReadUint64() (uint64, error) {
	if r.Remaining() < 8 {
		return 0, ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint64(r.buf[r.offset : r.offset+8])
	r.offset += 8
	return v, nil
}

// ReadBytes reads a uint32-length-prefixed byte slice (copied from the buffer).
func (r *Reader) ReadBytes() ([]byte, error) {
	length, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(length) > uint64(r.Remaining()) {
		return nil, ErrUnexpectedEOF
	}
	n := int(length)
	out := make([]byte, n)
	copy(out, r.buf[r.offset:r.offset+n])
	r.offset += n
	return out, nil
}

// ReadString reads a uint32-length-prefixed string, decoding UTF-8 or falling
// back to ISO-8859-1 (latin-1) for legacy clients.
func (r *Reader) ReadString() (string, error) {
	length, err := r.ReadUint32()
	if err != nil {
		return "", err
	}
	if uint64(length) > uint64(r.Remaining()) {
		return "", ErrUnexpectedEOF
	}
	n := int(length)
	raw := r.buf[r.offset : r.offset+n]
	r.offset += n
	if utf8.Valid(raw) {
		return string(raw), nil
	}
	return decodeLatin1(raw), nil
}

func decodeLatin1(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b) * 2)
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return sb.String()
}

// SkipString skips a uint32-length-prefixed string without allocating.
func (r *Reader) SkipString() error {
	length, err := r.ReadUint32()
	if err != nil {
		return err
	}
	if uint64(length) > uint64(r.Remaining()) {
		return ErrUnexpectedEOF
	}
	r.offset += int(length)
	return nil
}

// ReadStrings reads a uint32 count followed by that many strings.
func (r *Reader) ReadStrings() ([]string, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	out := make([]string, count)
	for i := range out {
		s, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

// ReadIP reads 4 bytes in Soulseek's reversed order into an IPv4 netip.Addr.
func (r *Reader) ReadIP() (netip.Addr, error) {
	if r.Remaining() < 4 {
		return netip.Addr{}, ErrUnexpectedEOF
	}
	b := r.buf[r.offset : r.offset+4]
	r.offset += 4
	return netip.AddrFrom4([4]byte{b[3], b[2], b[1], b[0]}), nil
}

// ReadCode reads a 1-byte non-zero code (used in SharedFile entries).
func (r *Reader) ReadCode() (uint8, error) {
	code, err := r.ReadUint8()
	if err != nil {
		return 0, err
	}
	if code == 0 {
		return 0, ErrInvalidCode
	}
	return code, nil
}

// ReadFileSize reads an 8-byte file size with the Soulseek NS >2 GiB bug workaround:
// if byte 7 is 0xFF, only the lower 4 bytes hold the actual size.
func (r *Reader) ReadFileSize() (uint64, error) {
	if r.Remaining() < 8 {
		return 0, ErrUnexpectedEOF
	}
	if r.buf[r.offset+7] == 0xFF {
		sz, err := r.ReadUint32()
		if err != nil {
			return 0, err
		}
		r.offset += 4
		return uint64(sz), nil
	}
	return r.ReadUint64()
}

var zlibWriterPool = sync.Pool{
	New: func() any {
		zw, _ := zlib.NewWriterLevel(io.Discard, ZlibCompressionLevel)
		return zw
	},
}

// CompressZlib compresses data at ZlibCompressionLevel (4).
func CompressZlib(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zlibWriterPool.Get().(*zlib.Writer)
	zw.Reset(&buf)
	if _, err := zw.Write(data); err != nil {
		_ = zw.Close()
		zw.Reset(io.Discard)
		zlibWriterPool.Put(zw)
		return nil, err
	}
	if err := zw.Close(); err != nil {
		zw.Reset(io.Discard)
		zlibWriterPool.Put(zw)
		return nil, err
	}
	zw.Reset(io.Discard)
	zlibWriterPool.Put(zw)
	return buf.Bytes(), nil
}

// DecompressZlib decompresses zlib-framed data while enforcing maxSize bytes
// (if maxSize <= 0, MaxDecompressedSize = 128 MiB is used).
func DecompressZlib(data []byte, maxSize int64) ([]byte, error) {
	if maxSize <= 0 {
		maxSize = MaxDecompressedSize
	}
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("slsk: invalid zlib stream: %w", err)
	}
	defer func() { _ = zr.Close() }()

	out, err := io.ReadAll(io.LimitReader(zr, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("slsk: zlib decompress: %w", err)
	}
	if int64(len(out)) > maxSize {
		return nil, ErrDecompressedTooLarge
	}
	return out, nil
}

// FileAttributes holds Soulseek audio metadata attributes (keys 0, 1, 2, 4, 5).
type FileAttributes struct {
	Bitrate    uint32
	Length     uint32
	VBR        uint32
	SampleRate uint32
	BitDepth   uint32
	Present    uint8
}

// Has reports whether attribute key was explicitly present on the wire or set.
func (a FileAttributes) Has(attr FileAttribute) bool {
	switch attr {
	case AttrBitrate:
		return a.Present&AttrPresentBitrate != 0
	case AttrLength:
		return a.Present&AttrPresentLength != 0
	case AttrVBR:
		return a.Present&AttrPresentVBR != 0
	case AttrSampleRate:
		return a.Present&AttrPresentSampleRate != 0
	case AttrBitDepth:
		return a.Present&AttrPresentBitDepth != 0
	case AttrEncoder:
		return false
	default:
		return false
	}
}

// SharedFile represents one file entry in SharedFileListResponse, FolderContentsResponse,
// or FileSearchResponse.
type SharedFile struct {
	Code  uint8 // Wire code, normally 1
	Path  string
	Size  uint64
	Attrs FileAttributes
}

// ShareFolder groups SharedFile entries under a virtual directory path.
type ShareFolder struct {
	Path  string
	Files []SharedFile
}

// PackFileInfo encodes a SharedFile in the Soulseek FileInfo wire format.
// When Attrs.Present is non-zero, only attributes marked in Present are emitted;
// otherwise lossy (Bitrate/Length/VBR) vs lossless (Length/SampleRate/BitDepth)
// attributes are inferred from non-zero fields, matching nicotine-plus pack_file_info.
func PackFileInfo(w *Writer, f SharedFile) {
	PackFileInfoBytes(w, f.Code, []byte(f.Path), f.Size, f.Attrs)
}

// PackFileInfoBytes encodes a file record in the Soulseek FileInfo wire format without
// requiring string conversion of path.
func PackFileInfoBytes(w *Writer, code uint8, path []byte, size uint64, a FileAttributes) {
	if code == 0 {
		code = 1
	}
	w.WriteUint8(code)
	w.WriteValidUTF8Bytes(path)
	w.WriteUint64(size)
	w.WriteUint32(0) // obsolete extension string (empty)
	if a.Present != 0 {
		var count uint32
		if a.Present&AttrPresentBitrate != 0 {
			count++
		}
		if a.Present&AttrPresentLength != 0 {
			count++
		}
		if a.Present&AttrPresentVBR != 0 {
			count++
		}
		if a.Present&AttrPresentSampleRate != 0 {
			count++
		}
		if a.Present&AttrPresentBitDepth != 0 {
			count++
		}
		w.WriteUint32(count)
		if a.Present&AttrPresentBitrate != 0 {
			w.WriteUint32(uint32(AttrBitrate))
			w.WriteUint32(a.Bitrate)
		}
		if a.Present&AttrPresentLength != 0 {
			w.WriteUint32(uint32(AttrLength))
			w.WriteUint32(a.Length)
		}
		if a.Present&AttrPresentVBR != 0 {
			w.WriteUint32(uint32(AttrVBR))
			w.WriteUint32(a.VBR)
		}
		if a.Present&AttrPresentSampleRate != 0 {
			w.WriteUint32(uint32(AttrSampleRate))
			w.WriteUint32(a.SampleRate)
		}
		if a.Present&AttrPresentBitDepth != 0 {
			w.WriteUint32(uint32(AttrBitDepth))
			w.WriteUint32(a.BitDepth)
		}
		return
	}

	isLossless := a.BitDepth > 0
	if isLossless {
		var count uint32
		if a.Length > 0 {
			count++
		}
		if a.SampleRate > 0 {
			count++
		}
		if a.BitDepth > 0 {
			count++
		}
		w.WriteUint32(count)
		if a.Length > 0 {
			w.WriteUint32(uint32(AttrLength))
			w.WriteUint32(a.Length)
		}
		if a.SampleRate > 0 {
			w.WriteUint32(uint32(AttrSampleRate))
			w.WriteUint32(a.SampleRate)
		}
		if a.BitDepth > 0 {
			w.WriteUint32(uint32(AttrBitDepth))
			w.WriteUint32(a.BitDepth)
		}
		return
	}

	var count uint32
	if a.Bitrate > 0 {
		count++
	}
	if a.Length > 0 {
		count++
	}
	if a.Bitrate > 0 {
		count++ // VBR attribute accompanies bitrate in lossy files
	}
	w.WriteUint32(count)
	if a.Bitrate > 0 {
		w.WriteUint32(uint32(AttrBitrate))
		w.WriteUint32(a.Bitrate)
	}
	if a.Length > 0 {
		w.WriteUint32(uint32(AttrLength))
		w.WriteUint32(a.Length)
	}
	if a.Bitrate > 0 {
		w.WriteUint32(uint32(AttrVBR))
		w.WriteUint32(a.VBR)
	}
}

// ReadFileAttributes decodes a FileInfo attribute map.
func (r *Reader) ReadFileAttributes() (FileAttributes, error) {
	var attrs FileAttributes
	count, err := r.ReadUint32()
	if err != nil {
		return attrs, err
	}
	if uint64(count)*8 > uint64(r.Remaining()) {
		return attrs, ErrInvalidCount
	}
	for range count {
		key, err := r.ReadUint32()
		if err != nil {
			return attrs, err
		}
		val, err := r.ReadUint32()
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

// ReadFiles decodes a uint32-counted list of SharedFile entries and sorts by Path
// when len > 1 (matching nicotine-plus unpack_files).
func (r *Reader) ReadFiles() ([]SharedFile, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	// Minimum size per file entry: 1 (code) + 4 (path len) + 8 (size) + 4 (ext len) + 4 (attr count) = 21 bytes.
	if uint64(count)*21 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	files := make([]SharedFile, count)
	for i := range files {
		code, err := r.ReadCode()
		if err != nil {
			return nil, err
		}
		path, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		size, err := r.ReadFileSize()
		if err != nil {
			return nil, err
		}
		if err := r.SkipString(); err != nil {
			return nil, err
		}
		attrs, err := r.ReadFileAttributes()
		if err != nil {
			return nil, err
		}
		files[i] = SharedFile{
			Code:  code,
			Path:  path,
			Size:  size,
			Attrs: attrs,
		}
	}
	if len(files) > 1 {
		slices.SortFunc(files, func(a, b SharedFile) int {
			return strings.Compare(a.Path, b.Path)
		})
	}
	return files, nil
}

// UserStats holds per-user Soulseek status and share statistics.
type UserStats struct {
	Username     string
	Status       UserStatus
	HasStatus    bool
	UploadSpeed  uint32
	UploadNumber uint32
	Unknown      uint32
	NumFiles     uint32
	NumFolders   uint32
	SlotsFull    uint32
	CountryCode  string
}

func (r *Reader) readUserStatsList() ([]UserStats, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	users := make([]UserStats, count)
	for i := range users {
		name, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		users[i].Username = name
	}

	numStatuses, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(numStatuses)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	for i := range numStatuses {
		st, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		if int(i) < len(users) {
			users[i].Status = UserStatus(st)
			users[i].HasStatus = true
		}
	}

	numStats, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(numStats)*20 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	for i := range numStats {
		speed, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		upNum, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		unk, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		nFiles, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		nFolders, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		if int(i) < len(users) {
			users[i].UploadSpeed = speed
			users[i].UploadNumber = upNum
			users[i].Unknown = unk
			users[i].NumFiles = nFiles
			users[i].NumFolders = nFolders
		}
	}

	numSlots, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(numSlots)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	for i := range numSlots {
		slots, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		if int(i) < len(users) {
			users[i].SlotsFull = slots
		}
	}

	numCountries, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(numCountries)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	for i := range numCountries {
		cc, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		if int(i) < len(users) {
			users[i].CountryCode = cc
		}
	}

	return users, nil
}

// RoomStats holds a chatroom name and user count.
type RoomStats struct {
	Name     string
	NumUsers uint32
}

func (r *Reader) readRoomStatsList() ([]RoomStats, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	rooms := make([]RoomStats, count)
	for i := range rooms {
		name, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		rooms[i].Name = name
	}

	numStats, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(numStats)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	for i := range numStats {
		n, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		if int(i) < len(rooms) {
			rooms[i].NumUsers = n
		}
	}
	return rooms, nil
}

// Recommendation holds a recommended/unrecommended item and score.
type Recommendation struct {
	Item   string
	Rating int32
}

func (r *Reader) readRecommendations() (recs, unrecs []Recommendation, err error) {
	readBatch := func() error {
		count, err := r.ReadUint32()
		if err != nil {
			return err
		}
		if uint64(count)*8 > uint64(r.Remaining()) {
			return ErrInvalidCount
		}
		for range count {
			item, err := r.ReadString()
			if err != nil {
				return err
			}
			rating, err := r.ReadInt32()
			if err != nil {
				return err
			}
			rec := Recommendation{Item: item, Rating: rating}
			if rating >= 0 {
				if !slices.Contains(recs, rec) {
					recs = append(recs, rec)
				}
			} else {
				if !slices.Contains(unrecs, rec) {
					unrecs = append(unrecs, rec)
				}
			}
		}
		return nil
	}

	if err := readBatch(); err != nil {
		return nil, nil, err
	}
	if r.HasRemaining() {
		if err := readBatch(); err != nil {
			return nil, nil, err
		}
	}
	return recs, unrecs, nil
}

// RoomTicker holds a user's ticker message in a chatroom.
type RoomTicker struct {
	Username string
	Message  string
}

// SimilarUser holds a username and similarity rating.
type SimilarUser struct {
	Username string
	Rating   uint32
}

// RelatedSearchTerm holds a related search term and score.
type RelatedSearchTerm struct {
	Term  string
	Score uint32
}

// ParentCandidate holds a distributed parent candidate returned by PossibleParents.
type ParentCandidate struct {
	Username string
	Addr     netip.AddrPort
}
