package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestParseErrorsAndEdgeCases(t *testing.T) {
	t.Parallel()

	if _, err := Parse(nil, ".mp3", 0); err == nil {
		t.Fatal("expected error for nil reader")
	}

	if _, err := Parse(bytes.NewReader([]byte("hello")), ".txt", 5); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for .txt, got %v", err)
	}

	if _, err := Parse(bytes.NewReader([]byte("not audio")), "", 9); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for unknown magic bytes, got %v", err)
	}

	info, err := Parse(bytes.NewReader(nil), ".mp3", 0)
	if err != nil {
		t.Fatalf("expected nil error for 0-byte mp3, got %v", err)
	}
	if info != (AudioInfo{}) {
		t.Fatalf("expected zero AudioInfo for 0-byte file, got %+v", info)
	}

	for _, tc := range []struct {
		ext  string
		data []byte
	}{
		{".flac", []byte("NOPE")},
		{".ogg", []byte("NOPE")},
		{".wav", []byte("NOPE12345678")},
		{".aiff", []byte("NOPE12345678")},
		{".wma", []byte("NOPE12345678901234567890123456")},
		{".m4a", []byte{0, 0, 0, 8, 0xFF, 0xFF, 0xFF, 0xFF}},
	} {
		if _, err := Parse(bytes.NewReader(tc.data), tc.ext, int64(len(tc.data))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("ext %s: expected ErrMalformed, got %v", tc.ext, err)
		}
	}
}

func makeMPEGFrame(mpegID, layerID, brID, srID, padding, channelMode byte, payload []byte) []byte {
	hdr := [4]byte{
		0xFF,
		0xE0 | (mpegID << 3) | (layerID << 1) | 0x01,
		(brID << 4) | (srID << 2) | (padding << 1),
		channelMode << 6,
	}
	sr := mpegSampleRates[mpegID][srID]
	br := mpegBitrates[mpegID][layerID][brID]
	spf := mpegSamplesPerFrame[mpegID][layerID]
	slot := mpegSlotSizes[layerID]
	coeff := (spf / 8 / slot) * 1000
	frameLen := ((coeff*br)/sr + int(padding)) * slot

	frame := make([]byte, frameLen)
	copy(frame[:4], hdr[:])
	if len(payload) > 0 && len(frame) > 4 {
		copy(frame[4:], payload)
	}
	return frame
}

func makeID3v2Header(tagSize uint32) []byte {
	var b [10]byte
	copy(b[0:3], "ID3")
	b[3] = 3
	b[6] = byte((tagSize >> 21) & 0x7F)
	b[7] = byte((tagSize >> 14) & 0x7F)
	b[8] = byte((tagSize >> 7) & 0x7F)
	b[9] = byte(tagSize & 0x7F)
	out := make([]byte, 10+int(tagSize))
	copy(out[:10], b[:])
	return out
}

func TestParseMPEG(t *testing.T) {
	t.Parallel()

	t.Run("CBR_with_ID3v2_and_ID3v1", func(t *testing.T) {
		// MPEG1 Layer 3, 128 kbps (brID=9), 44100 Hz (srID=0), stereo (0).
		// Frame length = 144000 * 128 / 44100 = 417 bytes.
		// 100 frames => 100 * 1152 / 44100 = 2.6122s -> Duration=2.
		var buf bytes.Buffer
		buf.Write(makeID3v2Header(50))
		frame := makeMPEGFrame(3, 1, 9, 0, 0, 0, nil)
		for range 100 {
			buf.Write(frame)
		}
		id3v1 := make([]byte, 128)
		copy(id3v1[:3], "TAG")
		buf.Write(id3v1)

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), "mp3", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		want := AudioInfo{Duration: 2, Bitrate: 128, SampleRate: 44100}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("Xing_VBR", func(t *testing.T) {
		// Xing at offset 32 after 4-byte header (bytes 32..48 of frame payload).
		payload := make([]byte, 64)
		copy(payload[32:36], "Xing")
		binary.BigEndian.PutUint32(payload[36:40], 3) // FRAMES | BYTES
		binary.BigEndian.PutUint32(payload[40:44], 1000)
		// 417 frame + 417000 audio bytes => byte_count=417417
		binary.BigEndian.PutUint32(payload[44:48], 417417)

		frame := makeMPEGFrame(3, 1, 9, 0, 0, 0, payload)
		info, err := Parse(bytes.NewReader(frame), "", -1)
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		// dur = 1000 * 1152 / 44100 = 26.1224s -> 26; bitrate = 417000*8/26.1224/1000 = 127.7 -> 128.
		want := AudioInfo{Duration: 26, Bitrate: 128, SampleRate: 44100, IsVBR: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("Info_CBR", func(t *testing.T) {
		payload := make([]byte, 64)
		copy(payload[32:36], "Info")
		binary.BigEndian.PutUint32(payload[36:40], 3)
		binary.BigEndian.PutUint32(payload[40:44], 500)
		binary.BigEndian.PutUint32(payload[44:48], 500*626+626)

		frame := makeMPEGFrame(3, 1, 11, 0, 0, 0, payload) // 192 kbps (brID=11)
		info, err := Parse(bytes.NewReader(frame), ".mp3", int64(len(frame)))
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		if info.IsVBR {
			t.Fatalf("expected IsVBR=false for Info header, got true")
		}
		if info.Duration != 13 || info.SampleRate != 44100 {
			t.Fatalf("unexpected info: %+v", info)
		}
	})

	t.Run("VBRI_VBR", func(t *testing.T) {
		payload := make([]byte, 64)
		copy(payload[32:36], "VBRI")
		binary.BigEndian.PutUint32(payload[42:46], 320000) // byte_count
		binary.BigEndian.PutUint32(payload[46:50], 500)    // frames

		frame := makeMPEGFrame(3, 1, 9, 0, 0, 0, payload)
		info, err := Parse(bytes.NewReader(frame), ".mp3", int64(len(frame)))
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		// dur = 500 * 1152 / 44100 = 13.0612s -> 13; bitrate = 320000*8/13.0612/1000 = 196.0
		want := AudioInfo{Duration: 13, Bitrate: 196, SampleRate: 44100, IsVBR: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("MP1_MP2_and_short_EOF_and_garbage", func(t *testing.T) {
		// MP1 (MPEG1 Layer 1): 384 samples/frame, 384 kbps (brID=12), 48000 Hz (srID=1).
		mp1Frame := makeMPEGFrame(3, 3, 12, 1, 0, 0, nil)
		var buf bytes.Buffer
		buf.Write([]byte("junk_bytes_before_sync"))
		for range 3 { // fewer than CBRDetectionCount (5) -> hits EOF path
			buf.Write(mp1Frame)
		}
		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".mp1", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse MP1 failed: %v", err)
		}
		if info.Bitrate != 384 || info.SampleRate != 48000 {
			t.Fatalf("unexpected MP1 info: %+v", info)
		}

		// MP2 (MPEG1 Layer 2): 1152 samples/frame, 320 kbps (brID=13), 48000 Hz (srID=1).
		mp2Frame := makeMPEGFrame(3, 2, 13, 1, 0, 0, nil)
		var buf2 bytes.Buffer
		for range 100 {
			buf2.Write(mp2Frame)
		}
		data2 := buf2.Bytes()
		info2, err := Parse(bytes.NewReader(data2), ".mp2", int64(len(data2)))
		if err != nil {
			t.Fatalf("Parse MP2 failed: %v", err)
		}
		if info2.Bitrate != 320 || info2.SampleRate != 48000 || info2.Duration != 2 {
			t.Fatalf("unexpected MP2 info: %+v", info2)
		}
	})
}

func makeFLACStream(sampleRate uint32, channels, bitDepth uint8, totalSamples uint64, audioBytes int) []byte {
	var buf bytes.Buffer
	buf.WriteString("fLaC")
	// Block 0: STREAMINFO (not last), 34 bytes.
	buf.Write([]byte{0x00, 0x00, 0x00, 34})
	si := make([]byte, 34)
	word := (uint64(sampleRate) << 44) |
		(uint64(channels-1) << 41) |
		(uint64(bitDepth-1) << 36) |
		(totalSamples & ((1 << 36) - 1))
	binary.BigEndian.PutUint64(si[10:18], word)
	buf.Write(si)

	// Block 1: PADDING (last), 16 bytes.
	buf.Write([]byte{0x81, 0x00, 0x00, 16})
	buf.Write(make([]byte, 16))
	buf.Write(make([]byte, audioBytes))
	return buf.Bytes()
}

func TestParseFLAC(t *testing.T) {
	t.Parallel()

	// 96kHz, 2ch, 24-bit, 10s = 960000 samples, 1_500_000 audio bytes => bitrate = 1200 kbps.
	flacData := makeFLACStream(96000, 2, 24, 960000, 1_500_000)
	info, err := Parse(bytes.NewReader(flacData), "", int64(len(flacData)))
	if err != nil {
		t.Fatalf("Parse FLAC failed: %v", err)
	}
	want := AudioInfo{
		Duration:   10,
		Bitrate:    1200,
		SampleRate: 96000,
		BitDepth:   24,
		IsLossless: true,
	}
	if info != want {
		t.Fatalf("got %+v, want %+v", info, want)
	}

	// ID3v2-wrapped FLAC (with .mp3 or .flac extension).
	wrapped := append(makeID3v2Header(20), flacData...)
	for _, ext := range []string{".flac", ".mp3", ""} {
		got, err := Parse(bytes.NewReader(wrapped), ext, int64(len(wrapped)))
		if err != nil {
			t.Fatalf("ext %q: Parse ID3+FLAC failed: %v", ext, err)
		}
		if got != want {
			t.Fatalf("ext %q: got %+v, want %+v", ext, got, want)
		}
	}
}

func makeOggPage(headerType byte, granulePos int64, serial uint32, segments ...[]byte) []byte {
	var lacing []byte
	var payload bytes.Buffer
	for _, pkt := range segments {
		rem := len(pkt)
		for rem >= 255 {
			lacing = append(lacing, 255)
			rem -= 255
		}
		lacing = append(lacing, byte(rem))
		payload.Write(pkt)
	}

	var hdr [27]byte
	copy(hdr[0:4], "OggS")
	hdr[4] = 0
	hdr[5] = headerType
	binary.LittleEndian.PutUint64(hdr[6:14], uint64(granulePos))
	binary.LittleEndian.PutUint32(hdr[14:18], serial)
	hdr[26] = byte(len(lacing))

	var out bytes.Buffer
	out.Write(hdr[:])
	out.Write(lacing)
	out.Write(payload.Bytes())
	return out.Bytes()
}

func TestParseOgg(t *testing.T) {
	t.Parallel()

	t.Run("Vorbis", func(t *testing.T) {
		idPkt := make([]byte, 30)
		copy(idPkt[0:7], "\x01vorbis")
		idPkt[11] = 2
		binary.LittleEndian.PutUint32(idPkt[12:16], 44100)
		binary.LittleEndian.PutUint32(idPkt[20:24], 192000)

		commentPkt := []byte("\x03vorbis\x00\x00\x00\x00")
		var buf bytes.Buffer
		buf.Write(makeOggPage(0x02, 0, 100, idPkt))
		buf.Write(makeOggPage(0x00, -1, 100, commentPkt))
		buf.Write(makeOggPage(0x04, 441000, 100, make([]byte, 100))) // 10s

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), "", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse Vorbis failed: %v", err)
		}
		want := AudioInfo{Duration: 10, Bitrate: 192, SampleRate: 44100}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("Opus_48kHz_preskip_large_OpusTags", func(t *testing.T) {
		headPkt := make([]byte, 19)
		copy(headPkt[0:8], "OpusHead")
		headPkt[8] = 1
		headPkt[9] = 2
		binary.LittleEndian.PutUint16(headPkt[10:12], 4800)  // 0.1s preskip
		binary.LittleEndian.PutUint32(headPkt[12:16], 44100) // input sample rate (must be ignored; Opus uses 48000)

		tagsPkt := make([]byte, 600) // multi-segment packet > maxOggHeaderPacket
		copy(tagsPkt[0:8], "OpusTags")

		// 10.1s total granule = 484800 -> (484800 - 4800)/48000 = 10.0s.
		// Audio payload = 160000 bytes => 160000*8/10/1000 = 128 kbps.
		var buf bytes.Buffer
		buf.Write(makeOggPage(0x02, 0, 200, headPkt))
		buf.Write(makeOggPage(0x00, 0, 200, tagsPkt))
		buf.Write(makeOggPage(0x00, 244800, 200, make([]byte, 60000)))
		buf.Write(makeOggPage(0x00, 244800, 200, make([]byte, 60000)))
		buf.Write(makeOggPage(0x04, 484800, 200, make([]byte, 40000)))

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".opus", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse Opus failed: %v", err)
		}
		want := AudioInfo{Duration: 10, Bitrate: 128, SampleRate: 48000}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("Speex", func(t *testing.T) {
		spxPkt := make([]byte, 80)
		copy(spxPkt[0:8], "Speex   ")
		binary.LittleEndian.PutUint32(spxPkt[36:40], 16000)
		binary.LittleEndian.PutUint32(spxPkt[48:52], 1)
		binary.LittleEndian.PutUint32(spxPkt[52:56], 24000)

		var buf bytes.Buffer
		buf.Write(makeOggPage(0x02, 0, 300, spxPkt))
		buf.Write(makeOggPage(0x04, 160000, 300, make([]byte, 50)))

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".spx", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse Speex failed: %v", err)
		}
		want := AudioInfo{Duration: 10, Bitrate: 24, SampleRate: 16000}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("OggFLAC", func(t *testing.T) {
		flacStream := makeFLACStream(44100, 2, 16, 441000, 0)
		var oggFlacPkt bytes.Buffer
		oggFlacPkt.WriteString("\x7fFLAC")
		oggFlacPkt.Write([]byte{1, 0, 0, 1})
		oggFlacPkt.Write(flacStream[:4+4+34]) // fLaC + STREAMINFO

		var buf bytes.Buffer
		buf.Write(makeOggPage(0x02, 0, 400, oggFlacPkt.Bytes()))
		buf.Write(makeOggPage(0x04, 441000, 400, make([]byte, 500000)))

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".oga", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse OggFLAC failed: %v", err)
		}
		if !info.IsLossless || info.SampleRate != 44100 || info.BitDepth != 16 || info.Duration != 10 {
			t.Fatalf("unexpected OggFLAC info: %+v", info)
		}
	})

	t.Run("Opus_large_tail_seek", func(t *testing.T) {
		headPkt := make([]byte, 19)
		copy(headPkt[0:8], "OpusHead")
		headPkt[8] = 1
		headPkt[9] = 2
		binary.LittleEndian.PutUint16(headPkt[10:12], 312)

		tagsPkt := make([]byte, 48)
		copy(tagsPkt[0:8], "OpusTags")

		var buf bytes.Buffer
		buf.Write(makeOggPage(0x02, 0, 500, headPkt))
		buf.Write(makeOggPage(0x00, 0, 500, tagsPkt))
		// 100 pages * 4000 bytes = 400,000 audio payload bytes (~401 KB > 256 KB threshold).
		// 10.0s duration (480000 + 312 = 480312) => 400000*8/10/1000 = 320 kbps.
		for i := range 99 {
			buf.Write(makeOggPage(0x00, int64((i+1)*4800), 500, make([]byte, 4000)))
		}
		buf.Write(makeOggPage(0x04, 480312, 500, make([]byte, 4000)))

		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".opus", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse large Opus failed: %v", err)
		}
		if info.Duration != 10 || info.SampleRate != 48000 || info.Bitrate < 319 || info.Bitrate > 321 {
			t.Fatalf("unexpected large Opus info: %+v", info)
		}
	})
}

func makeMP4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func makeMP4FullBox(boxType string, version byte, flags uint32, payload []byte) []byte {
	full := make([]byte, 4+len(payload))
	full[0] = version
	full[1] = byte(flags >> 16)
	full[2] = byte(flags >> 8)
	full[3] = byte(flags)
	copy(full[4:], payload)
	return makeMP4Box(boxType, full)
}

func makeMP4HeaderPayload(version byte, timescale uint32, duration uint64) []byte {
	if version == 1 {
		b := make([]byte, 32)
		b[0] = 1
		binary.BigEndian.PutUint32(b[20:24], timescale)
		binary.BigEndian.PutUint64(b[24:32], duration)
		return b
	}
	b := make([]byte, 20)
	b[0] = 0
	binary.BigEndian.PutUint32(b[12:16], timescale)
	binary.BigEndian.PutUint32(b[16:20], uint32(duration))
	return b
}

func makeESDSBox(objectType, audioObjType byte, avgBitrate uint32) []byte {
	// ES_Descr (0x03) -> DecoderConfigDescr (0x04) -> DecoderSpecificInfo (0x05)
	decSpec := []byte{0x05, 0x02, audioObjType << 3, 0x00}
	decCfg := make([]byte, 2+13+len(decSpec))
	decCfg[0] = 0x04
	decCfg[1] = byte(13 + len(decSpec))
	decCfg[2] = objectType
	binary.BigEndian.PutUint32(decCfg[11:15], avgBitrate)
	copy(decCfg[15:], decSpec)

	esDescr := make([]byte, 2+3+len(decCfg))
	esDescr[0] = 0x03
	esDescr[1] = byte(3 + len(decCfg))
	copy(esDescr[5:], decCfg)
	return makeMP4FullBox("esds", 0, 0, esDescr)
}

func TestParseMP4(t *testing.T) {
	t.Parallel()

	t.Run("M4A_mp4a_mvhd_v0", func(t *testing.T) {
		mp4aPayload := make([]byte, 28)
		binary.BigEndian.PutUint16(mp4aPayload[16:18], 2)
		binary.BigEndian.PutUint16(mp4aPayload[18:20], 16)
		binary.BigEndian.PutUint32(mp4aPayload[22:26], 44100)
		mp4aPayload = append(mp4aPayload, makeESDSBox(0x40, 2, 256000)...)

		stsdPayload := make([]byte, 4) // entry_count = 1
		binary.BigEndian.PutUint32(stsdPayload, 1)
		stsdPayload = append(stsdPayload, makeMP4Box("mp4a", mp4aPayload)...)

		trak := makeMP4Box("trak", makeMP4Box("mdia",
			makeMP4Box("minf", makeMP4Box("stbl", makeMP4FullBox("stsd", 0, 0, stsdPayload)))))
		mvhd := makeMP4Box("mvhd", makeMP4HeaderPayload(0, 1000, 125000))
		moov := makeMP4Box("moov", append(mvhd, trak...))
		ftyp := makeMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00"))

		var buf bytes.Buffer
		buf.Write(ftyp)
		buf.Write(moov)
		data := buf.Bytes()

		info, err := Parse(bytes.NewReader(data), ".m4a", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse M4A failed: %v", err)
		}
		want := AudioInfo{Duration: 125, Bitrate: 256, SampleRate: 44100}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("ALAC_mvhd_v1_64bit_box", func(t *testing.T) {
		alacCfg := make([]byte, 24)
		alacCfg[5] = 24 // bitDepth
		alacCfg[9] = 2  // channels
		binary.BigEndian.PutUint32(alacCfg[16:20], 1411200)
		binary.BigEndian.PutUint32(alacCfg[20:24], 96000)

		alacSample := make([]byte, 28)
		alacSample = append(alacSample, makeMP4FullBox("alac", 0, 0, alacCfg)...)

		stsdPayload := make([]byte, 4)
		binary.BigEndian.PutUint32(stsdPayload, 1)
		stsdPayload = append(stsdPayload, makeMP4Box("alac", alacSample)...)

		trak := makeMP4Box("trak", makeMP4Box("mdia",
			makeMP4Box("minf", makeMP4Box("stbl", makeMP4FullBox("stsd", 0, 0, stsdPayload)))))
		mvhd := makeMP4Box("mvhd", makeMP4HeaderPayload(1, 96000, 96000*200))
		moov := makeMP4Box("moov", append(mvhd, trak...))

		// Wrap ftyp with 64-bit extended size (boxSize == 1).
		ftypExt := make([]byte, 24)
		binary.BigEndian.PutUint32(ftypExt[0:4], 1)
		copy(ftypExt[4:8], "ftyp")
		binary.BigEndian.PutUint64(ftypExt[8:16], 24)
		copy(ftypExt[16:24], "M4B \x00\x00\x00\x00")

		var buf bytes.Buffer
		buf.Write(ftypExt)
		buf.Write(moov)
		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), "", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse ALAC failed: %v", err)
		}
		want := AudioInfo{Duration: 200, Bitrate: 1411, SampleRate: 96000, BitDepth: 24, IsLossless: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("MP4_FLAC_with_mdhd_v1_fallback", func(t *testing.T) {
		flacStream := makeFLACStream(48000, 2, 24, 48000*15, 0)
		// dfLa contains FullBox header + STREAMINFO metadata block (4 + 34 bytes).
		dfLa := makeMP4FullBox("dfLa", 0, 0, flacStream[4:4+4+34])
		btrtPayload := make([]byte, 12)
		binary.BigEndian.PutUint32(btrtPayload[8:12], 1200000)
		btrt := makeMP4Box("btrt", btrtPayload)

		flacSample := make([]byte, 28)
		flacSample = append(flacSample, dfLa...)
		flacSample = append(flacSample, btrt...)

		stsdPayload := make([]byte, 4)
		binary.BigEndian.PutUint32(stsdPayload, 1)
		stsdPayload = append(stsdPayload, makeMP4Box("fLaC", flacSample)...)

		mdhd := makeMP4Box("mdhd", makeMP4HeaderPayload(1, 48000, 48000*15))
		mdia := makeMP4Box("mdia", append(mdhd,
			makeMP4Box("minf", makeMP4Box("stbl", makeMP4FullBox("stsd", 0, 0, stsdPayload)))...))
		trak := makeMP4Box("trak", mdia)
		mvhdZero := makeMP4Box("mvhd", makeMP4HeaderPayload(0, 1000, 0))
		moov := makeMP4Box("moov", append(mvhdZero, trak...))
		ftyp := makeMP4Box("ftyp", []byte("mp42\x00\x00\x00\x00"))

		var buf bytes.Buffer
		buf.Write(ftyp)
		buf.Write(moov)
		data := buf.Bytes()
		info, err := Parse(bytes.NewReader(data), ".mp4", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse MP4 FLAC failed: %v", err)
		}
		want := AudioInfo{Duration: 15, Bitrate: 1200, SampleRate: 48000, BitDepth: 24, IsLossless: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})
}

func makeRIFFChunk(id string, payload []byte) []byte {
	var out bytes.Buffer
	out.WriteString(id)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
	out.Write(sz[:])
	out.Write(payload)
	if len(payload)%2 != 0 {
		out.WriteByte(0)
	}
	return out.Bytes()
}

func TestParseWAV(t *testing.T) {
	t.Parallel()

	t.Run("PCM_16bit", func(t *testing.T) {
		fmtPayload := make([]byte, 16)
		binary.LittleEndian.PutUint16(fmtPayload[0:2], 1)     // PCM
		binary.LittleEndian.PutUint16(fmtPayload[2:4], 2)     // channels
		binary.LittleEndian.PutUint32(fmtPayload[4:8], 44100) // samplerate
		binary.LittleEndian.PutUint16(fmtPayload[12:14], 4)   // blockAlign
		binary.LittleEndian.PutUint16(fmtPayload[14:16], 16)  // bitdepth

		// 5 seconds of stereo 16-bit 44100Hz = 882000 bytes.
		var body bytes.Buffer
		body.WriteString("WAVE")
		body.Write(makeRIFFChunk("JUNK", []byte{1, 2, 3})) // odd-sized chunk padding check
		body.Write(makeRIFFChunk("fmt ", fmtPayload))
		body.Write(makeRIFFChunk("data", make([]byte, 882000)))

		var wav bytes.Buffer
		wav.WriteString("RIFF")
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(body.Len()))
		wav.Write(sz[:])
		wav.Write(body.Bytes())

		data := wav.Bytes()
		info, err := Parse(bytes.NewReader(data), "", int64(len(data)))
		if err != nil {
			t.Fatalf("Parse WAV PCM failed: %v", err)
		}
		want := AudioInfo{Duration: 5, Bitrate: 1411, SampleRate: 44100, BitDepth: 16, IsLossless: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}
	})

	t.Run("Extensible_24bit_and_Lossy_fact", func(t *testing.T) {
		// Extensible PCM 24-bit @ 48kHz, 2ch (blockAlign=6).
		fmtExt := make([]byte, 40)
		binary.LittleEndian.PutUint16(fmtExt[0:2], 0xFFFE)
		binary.LittleEndian.PutUint16(fmtExt[2:4], 2)
		binary.LittleEndian.PutUint32(fmtExt[4:8], 48000)
		binary.LittleEndian.PutUint16(fmtExt[12:14], 6)
		binary.LittleEndian.PutUint16(fmtExt[14:16], 24)
		binary.LittleEndian.PutUint16(fmtExt[24:26], 0x0001)

		var body bytes.Buffer
		body.WriteString("WAVE")
		body.Write(makeRIFFChunk("fmt ", fmtExt))
		body.Write(makeRIFFChunk("data", make([]byte, 48000*6*4))) // 4s
		var wav bytes.Buffer
		wav.WriteString("RIFF\x00\x00\x00\x00")
		wav.Write(body.Bytes())
		info, err := Parse(bytes.NewReader(wav.Bytes()), ".wav", int64(wav.Len()))
		if err != nil {
			t.Fatalf("Parse Extensible WAV failed: %v", err)
		}
		want := AudioInfo{Duration: 4, Bitrate: 2304, SampleRate: 48000, BitDepth: 24, IsLossless: true}
		if info != want {
			t.Fatalf("got %+v, want %+v", info, want)
		}

		// Lossy WAV (formatTag 0x0055 MP3-in-WAV) with fact chunk -> BitDepth must be 0.
		fmtLossy := make([]byte, 16)
		binary.LittleEndian.PutUint16(fmtLossy[0:2], 0x0055)
		binary.LittleEndian.PutUint16(fmtLossy[2:4], 2)
		binary.LittleEndian.PutUint32(fmtLossy[4:8], 44100)
		binary.LittleEndian.PutUint16(fmtLossy[14:16], 16)
		fact := make([]byte, 4)
		binary.LittleEndian.PutUint32(fact, 44100*10) // 10s

		var lossyBody bytes.Buffer
		lossyBody.WriteString("WAVE")
		lossyBody.Write(makeRIFFChunk("fmt ", fmtLossy))
		lossyBody.Write(makeRIFFChunk("fact", fact))
		lossyBody.Write(makeRIFFChunk("data", make([]byte, 160000))) // 128 kbps
		var wavLossy bytes.Buffer
		wavLossy.WriteString("RIFF\x00\x00\x00\x00")
		wavLossy.Write(lossyBody.Bytes())
		infoLossy, err := Parse(bytes.NewReader(wavLossy.Bytes()), ".wav", int64(wavLossy.Len()))
		if err != nil {
			t.Fatalf("Parse lossy WAV failed: %v", err)
		}
		wantLossy := AudioInfo{Duration: 10, Bitrate: 128, SampleRate: 44100, BitDepth: 0, IsLossless: false}
		if infoLossy != wantLossy {
			t.Fatalf("got %+v, want %+v", infoLossy, wantLossy)
		}
	})
}

func encodeIEEE80(val float64) (exp uint16, mantissa uint64) {
	f, e := math.Frexp(val)
	mantissa = uint64(f * (1 << 64))
	if f != 0 {
		// Frexp returns f in [0.5, 1), so f * 2^64 puts MSB at bit 63.
		exp = uint16(e - 1 + 0x3FFF)
	}
	return exp, mantissa
}

func TestParseAIFF(t *testing.T) {
	t.Parallel()

	makeAIFF := func(formType string, channels int16, frames uint32, bitDepth int16, sr float64, comp string) []byte {
		comm := make([]byte, 18)
		binary.BigEndian.PutUint16(comm[0:2], uint16(channels))
		binary.BigEndian.PutUint32(comm[2:6], frames)
		binary.BigEndian.PutUint16(comm[6:8], uint16(bitDepth))
		exp, mant := encodeIEEE80(sr)
		binary.BigEndian.PutUint16(comm[8:10], exp)
		binary.BigEndian.PutUint64(comm[10:18], mant)
		if comp != "" {
			comm = append(comm, comp...)
		}

		var body bytes.Buffer
		body.WriteString(formType)
		body.WriteString("COMM")
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(len(comm)))
		body.Write(sz[:])
		body.Write(comm)

		var out bytes.Buffer
		out.WriteString("FORM")
		binary.BigEndian.PutUint32(sz[:], uint32(body.Len()))
		out.Write(sz[:])
		out.Write(body.Bytes())
		return out.Bytes()
	}

	aiff := makeAIFF("AIFF", 2, 44100*8, 16, 44100, "")
	info, err := Parse(bytes.NewReader(aiff), "", int64(len(aiff)))
	if err != nil {
		t.Fatalf("Parse AIFF failed: %v", err)
	}
	want := AudioInfo{Duration: 8, Bitrate: 1411, SampleRate: 44100, BitDepth: 16, IsLossless: true}
	if info != want {
		t.Fatalf("got %+v, want %+v", info, want)
	}

	aifcLossy := makeAIFF("AIFC", 2, 48000*6, 16, 48000, "ulaw")
	infoLossy, err := Parse(bytes.NewReader(aifcLossy), ".aifc", int64(len(aifcLossy)))
	if err != nil {
		t.Fatalf("Parse AIFC failed: %v", err)
	}
	if infoLossy.IsLossless || infoLossy.BitDepth != 0 || infoLossy.Duration != 6 || infoLossy.SampleRate != 48000 {
		t.Fatalf("unexpected AIFC lossy info: %+v", infoLossy)
	}
}

func makeASFObject(guid [16]byte, payload []byte) []byte {
	out := make([]byte, 24+len(payload))
	copy(out[0:16], guid[:])
	binary.LittleEndian.PutUint64(out[16:24], uint64(len(out)))
	copy(out[24:], payload)
	return out
}

func TestParseASF(t *testing.T) {
	t.Parallel()

	fileProp := make([]byte, 64)
	// play_duration = 15s in 100ns units = 150_000_000, preroll = 3000 ms (3s) -> 12s.
	binary.LittleEndian.PutUint64(fileProp[40:48], 150_000_000)
	binary.LittleEndian.PutUint64(fileProp[56:64], 3000)

	streamProp := make([]byte, 70)
	copy(streamProp[0:16], asfAudioMediaGUID[:])
	binary.LittleEndian.PutUint16(streamProp[54:56], 0x0163) // WMA Lossless
	binary.LittleEndian.PutUint16(streamProp[56:58], 2)
	binary.LittleEndian.PutUint32(streamProp[58:62], 44100)
	binary.LittleEndian.PutUint32(streamProp[62:66], 112500) // 900 kbps
	binary.LittleEndian.PutUint16(streamProp[68:70], 24)

	objs := append(makeASFObject(asfFilePropGUID, fileProp), makeASFObject(asfStreamPropsGUID, streamProp)...)
	hdr := make([]byte, 30+len(objs))
	copy(hdr[0:16], asfHeaderGUID[:])
	binary.LittleEndian.PutUint64(hdr[16:24], uint64(len(hdr)))
	binary.LittleEndian.PutUint32(hdr[24:28], 2)
	hdr[28] = 0x01
	hdr[29] = 0x02
	copy(hdr[30:], objs)

	info, err := Parse(bytes.NewReader(hdr), "", int64(len(hdr)))
	if err != nil {
		t.Fatalf("Parse ASF failed: %v", err)
	}
	want := AudioInfo{Duration: 12, Bitrate: 900, SampleRate: 44100, BitDepth: 24, IsLossless: true}
	if info != want {
		t.Fatalf("got %+v, want %+v", info, want)
	}
}

func TestParseFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "track.flac")
	flacData := makeFLACStream(44100, 2, 16, 44100*5, 441000)
	if err := os.WriteFile(path, flacData, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	info, err := ParseFile(path)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	if !info.IsLossless || info.Duration != 5 || info.SampleRate != 44100 || info.BitDepth != 16 {
		t.Fatalf("unexpected ParseFile info: %+v", info)
	}

	if _, err := ParseFile(filepath.Join(dir, "missing.mp3")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("fLaC\x80\x00\x00\x22"), ".flac")
	f.Add([]byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x02\x00\x44\xac\x00\x00\x10\xb1\x02\x00\x04\x00\x10\x00data\x00\x00\x00\x00"), ".wav")
	f.Add([]byte("FORM\x00\x00\x00\x1eAIFFCOMM\x00\x00\x00\x12\x00\x02\x00\x00\xac\x44\x00\x10\x40\x0e\xac\x44\x00\x00\x00\x00\x00\x00"), ".aiff")
	f.Add([]byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x13OpusHead\x01\x02\x00\x00\x80\xbb\x00\x00\x00\x00\x00"), ".opus")
	f.Add([]byte("\x00\x00\x00\x14ftypM4A \x00\x00\x00\x00M4A "), ".m4a")
	f.Add(makeMPEGFrame(3, 1, 9, 0, 0, 0, nil), ".mp3")
	f.Add([]byte("ID3\x03\x00\x00\x00\x00\x00\x0a"), "")

	f.Fuzz(func(_ *testing.T, data []byte, ext string) {
		_, _ = Parse(bytes.NewReader(data), ext, int64(len(data)))
	})
}
