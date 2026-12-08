package slsk

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"time"
)

// Incoming message size limits matching nicotine-plus slskproto.py.
const (
	MaxMsgSize16K  uint32 = 16384     // 16 KiB (PeerInit, Distributed)
	MaxMsgSize1M   uint32 = 1048576   // 1 MiB (default Peer)
	MaxMsgSize16M  uint32 = 16777216  // 16 MiB (FileSearchResponse, FolderContentsResponse, unknown Peer)
	MaxMsgSize448M uint32 = 469762048 // 448 MiB (Server, SharedFileListResponse, UserInfoResponse)
)

// WriteUint32Frame writes a length-prefixed frame with a uint32 message code
// (used for Server and Peer "P" connections):
// [4B len = 4 + len(payload)][4B code][payload].
func WriteUint32Frame(w io.Writer, code uint32, payload []byte) error {
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(4+len(payload)))
	binary.LittleEndian.PutUint32(hdr[4:8], code)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// WriteUint8Frame writes a length-prefixed frame with a uint8 message code
// (used for PeerInit and Distributed "D" connections):
// [4B len = 1 + len(payload)][1B code][payload].
func WriteUint8Frame(w io.Writer, code uint8, payload []byte) error {
	var hdr [5]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
	hdr[4] = code
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// EncodeUint32Frame returns a single buffer containing [4B len][4B code][payload].
func EncodeUint32Frame(code uint32, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint32(out[0:4], uint32(4+len(payload)))
	binary.LittleEndian.PutUint32(out[4:8], code)
	copy(out[8:], payload)
	return out
}

// EncodeUint8Frame returns a single buffer containing [4B len][1B code][payload].
func EncodeUint8Frame(code uint8, payload []byte) []byte {
	out := make([]byte, 5+len(payload))
	binary.LittleEndian.PutUint32(out[0:4], uint32(1+len(payload)))
	out[4] = code
	copy(out[5:], payload)
	return out
}

// ReadUint32FrameHeader reads the 8-byte header ([4B len][4B code]) of a Server or Peer frame.
// Callers may inspect code before reading payload via ReadFrameBody(r, msgLen-4, maxSize).
func ReadUint32FrameHeader(r io.Reader) (msgLen uint32, code uint32, err error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, err
	}
	msgLen = binary.LittleEndian.Uint32(hdr[0:4])
	code = binary.LittleEndian.Uint32(hdr[4:8])
	if msgLen < 4 {
		return 0, 0, ErrFrameTooSmall
	}
	return msgLen, code, nil
}

// ReadUint32Frame reads a complete Server or Peer frame subject to maxSize (measured against msgLen).
func ReadUint32Frame(r io.Reader, maxSize uint32) (code uint32, payload []byte, err error) {
	msgLen, code, err := ReadUint32FrameHeader(r)
	if err != nil {
		return 0, nil, err
	}
	if maxSize > 0 && msgLen > maxSize {
		return 0, nil, ErrFrameTooLarge
	}
	payloadLen := msgLen - 4
	if payloadLen == 0 {
		return code, nil, nil
	}
	payload = make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return code, payload, nil
}

func parseUint8FrameHeader(hdr []byte, maxSize uint32) (code uint8, payloadLen int, err error) {
	msgLen := binary.LittleEndian.Uint32(hdr[0:4])
	code = hdr[4]
	if msgLen < 1 {
		return 0, 0, ErrFrameTooSmall
	}
	if maxSize > 0 && msgLen > maxSize {
		return 0, 0, ErrFrameTooLarge
	}
	return code, int(msgLen - 1), nil
}

// ReadUint8Frame reads a complete PeerInit or Distributed frame subject to maxSize.
func ReadUint8Frame(r io.Reader, maxSize uint32) (code uint8, payload []byte, err error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	code, payloadLen, err := parseUint8FrameHeader(hdr[:], maxSize)
	if err != nil || payloadLen == 0 {
		return code, nil, err
	}
	payload = make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return code, payload, nil
}

// ReadUint8FrameInto reads a complete PeerInit or Distributed frame into buf
// (reusing its backing array when large enough) and returns the message code,
// payload slice backed by nextBuf, and updated buffer for subsequent calls.
// Callers must finish using payload before the next ReadUint8FrameInto call.
func ReadUint8FrameInto(r io.Reader, maxSize uint32, buf []byte) (code uint8, payload, nextBuf []byte, err error) {
	if cap(buf) < 5 {
		buf = make([]byte, 256)
	}
	hdr := buf[:5]
	if _, err := io.ReadFull(r, hdr); err != nil {
		return 0, nil, buf, err
	}
	code, payloadLen, err := parseUint8FrameHeader(hdr, maxSize)
	if err != nil || payloadLen == 0 {
		return code, nil, buf, err
	}
	if cap(buf) < payloadLen {
		buf = make([]byte, payloadLen)
	} else {
		buf = buf[:payloadLen]
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, buf, err
	}
	return code, buf, buf, nil
}

// BufferedConn wraps a net.Conn with a bufio.Reader so bytes buffered during
// framed header/handshake reads are not lost when handing off raw streams (e.g. "F").
type BufferedConn struct {
	net.Conn
	r *bufio.Reader
}

// NewBufferedConn wraps conn in a BufferedConn using a buffered reader.
func NewBufferedConn(conn net.Conn) *BufferedConn {
	return &BufferedConn{
		Conn: conn,
		r:    bufio.NewReaderSize(conn, 16*1024),
	}
}

// Read reads first from any buffered handshake bytes, then from the underlying net.Conn.
func (c *BufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

// Reader returns the underlying bufio.Reader for framed reads prior to raw streaming.
func (c *BufferedConn) Reader() *bufio.Reader {
	return c.r
}

// NetConn returns the underlying net.Conn.
func (c *BufferedConn) NetConn() net.Conn {
	return c.Conn
}

// SetReadDeadline sets the read deadline on the underlying connection.
func (c *BufferedConn) SetReadDeadline(t time.Time) error {
	return c.Conn.SetReadDeadline(t)
}

// SetWriteDeadline sets the write deadline on the underlying connection.
func (c *BufferedConn) SetWriteDeadline(t time.Time) error {
	return c.Conn.SetWriteDeadline(t)
}
