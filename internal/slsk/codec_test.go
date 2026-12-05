package slsk

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestNicotinePackPrimitives(t *testing.T) {
	t.Run("bool", func(t *testing.T) {
		w := NewWriter(1)
		w.WriteBool(true)
		if !bytes.Equal(w.Bytes(), []byte{0x01}) {
			t.Fatalf("got %x, want 01", w.Bytes())
		}
	})
	t.Run("uint8", func(t *testing.T) {
		w := NewWriter(1)
		w.WriteUint8(123)
		if !bytes.Equal(w.Bytes(), []byte{0x7b}) {
			t.Fatalf("got %x, want 7b", w.Bytes())
		}
	})
	t.Run("uint32", func(t *testing.T) {
		w := NewWriter(4)
		w.WriteUint32(123)
		if !bytes.Equal(w.Bytes(), []byte{0x7b, 0x00, 0x00, 0x00}) {
			t.Fatalf("got %x, want 7b000000", w.Bytes())
		}
	})
	t.Run("int32", func(t *testing.T) {
		w := NewWriter(4)
		w.WriteInt32(123)
		if !bytes.Equal(w.Bytes(), []byte{0x7b, 0x00, 0x00, 0x00}) {
			t.Fatalf("got %x, want 7b000000", w.Bytes())
		}
	})
	t.Run("uint64", func(t *testing.T) {
		w := NewWriter(8)
		w.WriteUint64(123)
		if !bytes.Equal(w.Bytes(), []byte{0x7b, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}) {
			t.Fatalf("got %x", w.Bytes())
		}
	})
	t.Run("string", func(t *testing.T) {
		w := NewWriter(16)
		w.WriteString("teststring")
		want := append([]byte{0x0a, 0x00, 0x00, 0x00}, []byte("teststring")...)
		if !bytes.Equal(w.Bytes(), want) {
			t.Fatalf("got %x, want %x", w.Bytes(), want)
		}
	})
	t.Run("ip", func(t *testing.T) {
		w := NewWriter(4)
		if err := w.WriteIP(netip.MustParseAddr("1.2.3.4")); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(w.Bytes(), []byte{0x04, 0x03, 0x02, 0x01}) {
			t.Fatalf("got %x, want 04030201", w.Bytes())
		}
		ip, err := NewReader(w.Bytes()).ReadIP()
		if err != nil {
			t.Fatal(err)
		}
		if ip != netip.MustParseAddr("1.2.3.4") {
			t.Fatalf("roundtrip ip = %v", ip)
		}
	})
}

func TestLegacyLatin1StringRoundTrip(t *testing.T) {
	w := NewWriter(32)
	w.WriteLegacyString("café")
	// Latin-1 encodes 'é' as 0xe9 (1 byte), not valid UTF-8.
	got, err := NewReader(w.Bytes()).ReadString()
	if err != nil {
		t.Fatal(err)
	}
	if got != "café" {
		t.Fatalf("got %q, want %q", got, "café")
	}

	// Non-latin-1 runes fall back to UTF-8.
	w.Reset()
	w.WriteLegacyString("日本語")
	got, err = NewReader(w.Bytes()).ReadString()
	if err != nil {
		t.Fatal(err)
	}
	if got != "日本語" {
		t.Fatalf("got %q, want %q", got, "日本語")
	}
}

func TestReadFileSizeNSBug(t *testing.T) {
	// Soulseek NS sets upper 4 bytes to 0xFFFFFFFF for >2 GiB files.
	buf := []byte{0x00, 0x00, 0x00, 0x90, 0xff, 0xff, 0xff, 0xff}
	sz, err := NewReader(buf).ReadFileSize()
	if err != nil {
		t.Fatal(err)
	}
	if sz != 0x90000000 {
		t.Fatalf("got %#x, want 0x90000000", sz)
	}

	// Normal 64-bit size (>4 GiB).
	w := NewWriter(8)
	w.WriteUint64(5 << 30)
	sz, err = NewReader(w.Bytes()).ReadFileSize()
	if err != nil {
		t.Fatal(err)
	}
	if sz != 5<<30 {
		t.Fatalf("got %d, want %d", sz, uint64(5<<30))
	}
}

func TestZlibRoundTripAndDefaultLimit(t *testing.T) {
	plain := bytes.Repeat([]byte("soulseek"), 128) // 1024 bytes
	z, err := CompressZlib(plain)
	if err != nil {
		t.Fatal(err)
	}

	for _, maxSize := range []int64{MaxDecompressedSize, 0} {
		out, err := DecompressZlib(z, maxSize)
		if err != nil {
			t.Fatalf("DecompressZlib(maxSize=%d) failed: %v", maxSize, err)
		}
		if !bytes.Equal(out, plain) {
			t.Fatalf("zlib round-trip mismatch for maxSize=%d", maxSize)
		}
	}
}

func TestZlibDecompressSizeGuard(t *testing.T) {
	plain := bytes.Repeat([]byte("soulseek"), 128) // 1024 bytes
	z, err := CompressZlib(plain)
	if err != nil {
		t.Fatal(err)
	}

	// Exact boundary: len(plain) succeeds, len(plain)-1 rejects.
	if out, err := DecompressZlib(z, int64(len(plain))); err != nil || !bytes.Equal(out, plain) {
		t.Fatalf("exact limit failed: len=%d err=%v", len(out), err)
	}
	if _, err := DecompressZlib(z, int64(len(plain)-1)); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("got %v, want ErrDecompressedTooLarge at len-1", err)
	}

	// Highly compressible 16 KiB zero payload must stop early at a 4 KiB limit.
	bomb, err := CompressZlib(make([]byte, 16<<10))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecompressZlib(bomb, 4096); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("got %v, want ErrDecompressedTooLarge on compressed bomb", err)
	}
}

func TestFramingAndBufferedConn(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteUint32Frame(&buf, 26, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	code32, payload, err := ReadUint32Frame(&buf, MaxMsgSize1M)
	if err != nil {
		t.Fatal(err)
	}
	if code32 != 26 || string(payload) != "hello" {
		t.Fatalf("got (%d, %q)", code32, payload)
	}

	buf.Reset()
	if err := WriteUint8Frame(&buf, 1, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	code8, payload, err := ReadUint8Frame(&buf, MaxMsgSize16K)
	if err != nil {
		t.Fatal(err)
	}
	if code8 != 1 || string(payload) != "abc" {
		t.Fatalf("got (%d, %q)", code8, payload)
	}

	// Oversized frame rejected before reading body.
	big := EncodeUint32Frame(9, make([]byte, 200))
	if _, _, err := ReadUint32Frame(bytes.NewReader(big), 100); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("got %v, want ErrFrameTooLarge", err)
	}

	// Undersized frame rejected.
	tiny := []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	if _, _, err := ReadUint32Frame(bytes.NewReader(tiny), MaxMsgSize1M); !errors.Is(err, ErrFrameTooSmall) {
		t.Fatalf("got %v, want ErrFrameTooSmall", err)
	}

	// BufferedConn preserves bytes coalesced after framed handshake.
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	go func() {
		f := EncodeUint8Frame(CodePeerInit, []byte("init"))
		f = append(f, FileTransferInit{Token: 42}.Pack()...)
		f = append(f, []byte("STREAMDATA")...)
		_, _ = c1.Write(f)
	}()

	bc := NewBufferedConn(c2)
	c8, p8, err := ReadUint8Frame(bc.Reader(), MaxMsgSize16K)
	if err != nil || c8 != CodePeerInit || string(p8) != "init" {
		t.Fatalf("init read failed: %d %q %v", c8, p8, err)
	}
	fti, err := ReadFileTransferInit(bc.Reader())
	if err != nil || fti.Token != 42 {
		t.Fatalf("fti read failed: %+v %v", fti, err)
	}
	rest := make([]byte, 10)
	if _, err := readFull(bc, rest); err != nil {
		t.Fatal(err)
	}
	if string(rest) != "STREAMDATA" {
		t.Fatalf("got %q, want STREAMDATA", rest)
	}
}
