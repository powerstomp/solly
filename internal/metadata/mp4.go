package metadata

import (
	"encoding/binary"
	"errors"
	"io"
)

const maxMP4LeafRead = 64 * 1024

var mp4LosslessCodecs = map[string]bool{
	"mp4a.40.35": true, // DST
	"mp4a.40.36": true, // ALS
	"mp4a.40.37": true, // SLS
	"mp4a.40.38": true, // SLS non-core
}

type mp4State struct {
	raw           rawInfo
	hasMvhd       bool
	trakDuration  float64
	trakHasAudio  bool
	audioDuration float64
	mdatSize      int64
}

func parseMP4(r io.ReadSeeker, size int64) (rawInfo, error) {
	st := &mp4State{}
	if err := st.traverse(r, 0, size, 0, ""); err != nil {
		return rawInfo{}, err
	}
	if !st.hasMvhd || st.raw.duration <= 0 {
		if st.audioDuration > 0 {
			st.raw.duration = st.audioDuration
		}
	}
	if st.raw.isLossless && st.raw.bitrate == 0 && st.raw.duration > 0 {
		audioBytes := st.mdatSize
		if audioBytes <= 0 {
			audioBytes = size
		}
		if audioBytes > 0 {
			st.raw.bitrate = float64(audioBytes) * 8 / st.raw.duration / 1000
		}
	}
	return st.raw, nil
}

func isASCII4CC(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if c > 0x7F {
			return false
		}
	}
	return true
}

func readMP4AtomHeader(r io.ReadSeeker, limit int64) (atomType string, headerSize, payloadSize int64, ok bool, err error) {
	var hdr [8]byte
	n, rerr := readExact(r, hdr[:])
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return "", 0, 0, false, rerr
	}
	if n < 8 {
		return "", 0, 0, false, nil
	}
	headerSize = 8
	boxSize := binary.BigEndian.Uint32(hdr[0:4])
	atomType = string(hdr[4:8])

	var totalSize uint64
	switch boxSize {
	case 0:
		if limit <= 0 {
			return atomType, headerSize, 0, false, nil
		}
		cur, serr := r.Seek(0, io.SeekCurrent)
		if serr != nil {
			return "", 0, 0, false, serr
		}
		if limit < cur {
			return atomType, headerSize, 0, false, nil
		}
		return atomType, headerSize, limit - cur, true, nil
	case 1:
		var ext [8]byte
		en, eerr := readExact(r, ext[:])
		if eerr != nil && !errors.Is(eerr, io.EOF) {
			return "", 0, 0, false, eerr
		}
		if en < 8 {
			return "", 0, 0, false, nil
		}
		headerSize = 16
		totalSize = binary.BigEndian.Uint64(ext[:])
	default:
		totalSize = uint64(boxSize)
	}

	if totalSize < uint64(headerSize) {
		return atomType, headerSize, 0, false, nil
	}
	payload := totalSize - uint64(headerSize)
	if payload > uint64(1<<62) {
		return atomType, headerSize, 0, false, nil
	}
	return atomType, headerSize, int64(payload), true, nil
}

func (st *mp4State) traverse(r io.ReadSeeker, startPos, stopPos int64, depth int, parent string) error {
	if depth > 16 {
		return nil
	}
	pos := startPos
	firstTop := depth == 0

	for stopPos <= 0 || pos < stopPos {
		atomType, hdrSize, payloadSize, ok, err := readMP4AtomHeader(r, stopPos)
		if err != nil {
			return err
		}
		if firstTop {
			firstTop = false
			if !ok || !isASCII4CC([]byte(atomType)) {
				return ErrMalformed
			}
		}
		if !ok {
			return nil
		}
		pos += hdrSize

		if stopPos > 0 && pos+payloadSize > stopPos {
			payloadSize = max(stopPos-pos, 0)
		}

		// Versioned/flagged container atoms (stsd has version/flags + entry_count = 8 bytes).
		if atomType == "stsd" && payloadSize >= 8 {
			if err := skipBytes(r, 8); err != nil {
				return err
			}
			pos += 8
			payloadSize -= 8
		}

		switch {
		case isMP4Container(depth, parent, atomType):
			if atomType == "trak" {
				st.trakDuration = 0
				st.trakHasAudio = false
			}
			childEnd := pos + payloadSize
			if err := st.traverse(r, pos, childEnd, depth+1, atomType); err != nil {
				return err
			}
			if atomType == "trak" && st.trakHasAudio && st.trakDuration > 0 && st.audioDuration == 0 {
				st.audioDuration = st.trakDuration
			}
			pos = childEnd
			if _, serr := r.Seek(pos, io.SeekStart); serr != nil {
				return serr
			}
		case isMP4Leaf(parent, atomType):
			readLen := min(payloadSize, maxMP4LeafRead)
			buf := make([]byte, readLen)
			n, rerr := readExact(r, buf)
			if rerr != nil && !errors.Is(rerr, io.EOF) {
				return rerr
			}
			if payloadSize > int64(n) {
				if err := skipBytes(r, payloadSize-int64(n)); err != nil {
					return err
				}
			}
			pos += payloadSize
			st.handleLeaf(atomType, buf[:n])
		default:
			if atomType == "mdat" && depth == 0 {
				st.mdatSize += payloadSize
			}
			if err := skipBytes(r, payloadSize); err != nil {
				return err
			}
			pos += payloadSize
		}
	}
	return nil
}

func isMP4Container(depth int, parent, atomType string) bool {
	switch atomType {
	case "moov":
		return depth == 0
	case "trak":
		return parent == "moov"
	case "mdia":
		return parent == "trak"
	case "minf":
		return parent == "mdia"
	case "stbl":
		return parent == "minf"
	case "stsd":
		return parent == "stbl"
	default:
		return false
	}
}

func isMP4Leaf(parent, atomType string) bool {
	switch atomType {
	case "mvhd":
		return parent == "moov"
	case "mdhd":
		return parent == "mdia"
	case "mp4a", "alac", "fLaC":
		return parent == "stsd"
	default:
		return false
	}
}

func (st *mp4State) handleLeaf(atomType string, data []byte) {
	switch atomType {
	case "mvhd":
		if dur, ok := parseMP4HeaderBoxDuration(data); ok {
			st.raw.duration = dur
			st.hasMvhd = true
		}
	case "mdhd":
		if dur, ok := parseMP4HeaderBoxDuration(data); ok {
			st.trakDuration = dur
		}
	case "mp4a":
		st.trakHasAudio = true
		st.parseMP4A(data)
	case "alac":
		st.trakHasAudio = true
		st.parseALAC(data)
	case "fLaC":
		st.trakHasAudio = true
		st.parseMP4FLAC(data)
	}
}

func parseMP4HeaderBoxDuration(data []byte) (float64, bool) {
	if len(data) < 1 {
		return 0, false
	}
	switch data[0] {
	case 0:
		if len(data) < 20 {
			return 0, false
		}
		timeScale := binary.BigEndian.Uint32(data[12:16])
		duration := binary.BigEndian.Uint32(data[16:20])
		if timeScale == 0 {
			return 0, false
		}
		return float64(duration) / float64(timeScale), true
	case 1:
		if len(data) < 32 {
			return 0, false
		}
		timeScale := binary.BigEndian.Uint32(data[20:24])
		duration := binary.BigEndian.Uint64(data[24:32])
		if timeScale == 0 {
			return 0, false
		}
		return float64(duration) / float64(timeScale), true
	default:
		return 0, false
	}
}

func audioSampleEntryChildOffset(data []byte) int {
	if len(data) < 28 {
		return len(data)
	}
	version := binary.BigEndian.Uint16(data[8:10])
	switch version {
	case 1:
		return 28 + 16
	case 2:
		return 28 + 36
	default:
		return 28
	}
}

func findMP4ChildBox(data []byte, start int, target string) ([]byte, bool) {
	off := start
	for off+8 <= len(data) {
		boxSize := int(binary.BigEndian.Uint32(data[off : off+4]))
		boxType := string(data[off+4 : off+8])
		if boxSize < 8 || off+boxSize > len(data) {
			break
		}
		if boxType == target {
			return data[off+8 : off+boxSize], true
		}
		off += boxSize
	}
	return nil, false
}

func (st *mp4State) parseMP4A(data []byte) {
	if len(data) < 28 {
		return
	}
	sr := binary.BigEndian.Uint32(data[22:26])
	if sr == 0 {
		sr = binary.BigEndian.Uint32(data[24:28]) >> 16
	}
	if sr > 0 {
		st.raw.sampleRate = sr
	}

	childStart := audioSampleEntryChildOffset(data)
	esds, ok := findMP4ChildBox(data, childStart, "esds")
	if !ok {
		if wave, wOk := findMP4ChildBox(data, childStart, "wave"); wOk {
			esds, ok = findMP4ChildBox(wave, 0, "esds")
		}
	}
	if !ok || len(esds) < 5 {
		return
	}

	// Skip FullBox version/flags (4 bytes) + ES_DescrTag (1 byte).
	off := 5
	_, off = readMP4DescriptorSize(esds, off)
	// Skip ES_ID (2), flags (1), DecoderConfigDescrTag (1).
	off += 4
	_, off = readMP4DescriptorSize(esds, off)
	if off+13 > len(esds) {
		return
	}
	objectType := esds[off]
	avgBR := binary.BigEndian.Uint32(esds[off+9 : off+13])
	if avgBR > 0 {
		st.raw.bitrate = float64(avgBR) / 1000
	}
	off += 13

	codec := ""
	if objectType != 0 {
		codec = "mp4a." + formatHexUpperByte(objectType)
	}

	if off < len(esds) && esds[off] == 0x05 {
		off++
		_, off = readMP4DescriptorSize(esds, off)
		if off < len(esds) {
			first := esds[off]
			audioObjType := first >> 3
			if audioObjType == 31 && off+1 < len(esds) {
				ext := ((first & 0x07) << 3) | (esds[off+1] >> 5)
				audioObjType = 32 + ext
			}
			if codec != "" {
				codec += "." + formatUint8Dec(audioObjType)
			}
		}
	}

	if codec != "" {
		st.raw.isLossless = mp4LosslessCodecs[codec]
	}
}

func (st *mp4State) parseALAC(data []byte) {
	st.raw.isLossless = true

	childStart := audioSampleEntryChildOffset(data)
	if alacBox, ok := findMP4ChildBox(data, childStart, "alac"); ok && len(alacBox) >= 28 {
		// 4 bytes version/flags + 24 bytes ALACSpecificConfig.
		cfg := alacBox[4:]
		if cfg[5] > 0 {
			st.raw.bitDepth = cfg[5]
		}
		avgBR := binary.BigEndian.Uint32(cfg[16:20])
		if avgBR > 0 {
			st.raw.bitrate = float64(avgBR) / 1000
		}
		sr := binary.BigEndian.Uint32(cfg[20:24])
		if sr > 0 {
			st.raw.sampleRate = sr
		}
		return
	}

	if len(data) < 64 {
		return
	}
	if data[45] > 0 {
		st.raw.bitDepth = data[45]
	}
	avgBR := binary.BigEndian.Uint32(data[56:60])
	if avgBR > 0 {
		st.raw.bitrate = float64(avgBR) / 1000
	}
	sr := binary.BigEndian.Uint32(data[60:64])
	if sr > 0 {
		st.raw.sampleRate = sr
	}
}

func (st *mp4State) parseMP4FLAC(data []byte) {
	if len(data) < 28 {
		return
	}
	st.raw.isLossless = true
	if bd := binary.BigEndian.Uint16(data[18:20]); bd > 0 && bd <= 255 {
		st.raw.bitDepth = uint8(bd)
	}
	if sr := binary.BigEndian.Uint32(data[22:26]); sr > 0 {
		st.raw.sampleRate = sr
	} else if sr = binary.BigEndian.Uint32(data[24:28]) >> 16; sr > 0 {
		st.raw.sampleRate = sr
	}

	childStart := audioSampleEntryChildOffset(data)
	if dfLa, ok := findMP4ChildBox(data, childStart, "dfLa"); ok && len(dfLa) >= 4+4+18 {
		// Skip 4-byte FullBox version/flags + 4-byte FLAC metadata block header.
		info := parseFLACStreamInfo(dfLa[8:])
		if info.sampleRate > 0 {
			st.raw.sampleRate = info.sampleRate
		}
		if info.bitDepth > 0 {
			st.raw.bitDepth = info.bitDepth
		}
		if info.sampleRate > 0 && info.totalSamples > 0 && st.trakDuration == 0 {
			st.trakDuration = float64(info.totalSamples) / float64(info.sampleRate)
		}
	}
	if btrt, ok := findMP4ChildBox(data, childStart, "btrt"); ok && len(btrt) >= 12 {
		avgBR := binary.BigEndian.Uint32(btrt[8:12])
		if avgBR > 0 {
			st.raw.bitrate = float64(avgBR) / 1000
		}
	}
}

func readMP4DescriptorSize(data []byte, offset int) (int, int) {
	size := 0
	for range 4 {
		if offset >= len(data) {
			return size, offset
		}
		b := data[offset]
		offset++
		size = (size << 7) | int(b&0x7F)
		if b&0x80 == 0 {
			break
		}
	}
	return size, offset
}

func formatHexUpperByte(v byte) string {
	const hexDigits = "0123456789ABCDEF"
	if v < 16 {
		return string(hexDigits[v])
	}
	return string([]byte{hexDigits[v>>4], hexDigits[v&0x0F]})
}

func formatUint8Dec(v uint8) string {
	if v == 0 {
		return "0"
	}
	var buf [3]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = '0' + v%10
		v /= 10
	}
	return string(buf[i:])
}
