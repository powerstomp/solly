package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

var wavLosslessFormats = map[uint16]bool{
	0x0001: true, // PCM
	0x0003: true, // IEEE Float
	0x0163: true, // WMA Lossless
	0x08AE: true, // ClearJump LiteWave
	0x1971: true, // Sonic Foundry LOSSLESS
	0xF1AC: true, // FLAC
}

func isAIFFUncompressed(compType string) bool {
	switch compType {
	case "NONE", "raw\x20", "twos", "sowt", "in24", "42ni", "in32", "23ni", "fl32", "FL32", "fl64", "FL64":
		return true
	default:
		return false
	}
}

func parseWAV(r io.ReadSeeker) (rawInfo, error) {
	var hdr [12]byte
	n, err := readExact(r, hdr[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}
	if n < 12 || !bytes.Equal(hdr[0:4], []byte("RIFF")) || !bytes.Equal(hdr[8:12], []byte("WAVE")) {
		return rawInfo{}, ErrMalformed
	}

	var (
		raw        rawInfo
		blockAlign uint16
		audioSize  uint32
		numSamples uint32
		chunkHdr   [8]byte
	)

	for {
		cn, cerr := readExact(r, chunkHdr[:])
		if cerr != nil && !errors.Is(cerr, io.EOF) {
			return rawInfo{}, cerr
		}
		if cn < 8 {
			break
		}

		subSizeUnpadded := binary.LittleEndian.Uint32(chunkHdr[4:8])
		subSize := int64(subSizeUnpadded) + int64(subSizeUnpadded&1)

		switch string(chunkHdr[0:4]) {
		case "fmt ":
			readLen := min(subSize, 64)
			buf := make([]byte, readLen)
			fn, ferr := readExact(r, buf)
			if ferr != nil && !errors.Is(ferr, io.EOF) {
				return rawInfo{}, ferr
			}
			if subSize > int64(fn) {
				if err := skipBytes(r, subSize-int64(fn)); err != nil {
					return rawInfo{}, err
				}
			}
			if fn >= 16 {
				fmtChunk := buf[:fn]
				formatTag := binary.LittleEndian.Uint16(fmtChunk[0:2])
				sr := binary.LittleEndian.Uint32(fmtChunk[4:8])
				blockAlign = binary.LittleEndian.Uint16(fmtChunk[12:14])
				bd := binary.LittleEndian.Uint16(fmtChunk[14:16])
				if formatTag == 0xFFFE && fn >= 26 {
					formatTag = binary.LittleEndian.Uint16(fmtChunk[24:26])
				}
				if sr > 0 {
					raw.sampleRate = sr
				}
				if bd > 0 && bd <= 255 {
					raw.bitDepth = uint8(bd)
				}
				if formatTag != 0 {
					raw.isLossless = wavLosslessFormats[formatTag]
				}
			}
		case "data":
			audioSize = subSizeUnpadded
			if err := skipBytes(r, subSize); err != nil {
				return rawInfo{}, err
			}
		case "fact":
			readLen := min(subSize, 4)
			var factBuf [4]byte
			fn, ferr := readExact(r, factBuf[:readLen])
			if ferr != nil && !errors.Is(ferr, io.EOF) {
				return rawInfo{}, ferr
			}
			if subSize > int64(fn) {
				if err := skipBytes(r, subSize-int64(fn)); err != nil {
					return rawInfo{}, err
				}
			}
			if fn == 4 {
				numSamples = binary.LittleEndian.Uint32(factBuf[:])
			}
		default:
			if err := skipBytes(r, subSize); err != nil {
				return rawInfo{}, err
			}
		}
	}

	if !raw.isLossless && raw.sampleRate > 0 {
		if audioSize == 0 {
			numSamples = 0
		}
		raw.duration = float64(numSamples) / float64(raw.sampleRate)
		if raw.duration > 0 {
			raw.bitrate = float64(audioSize) * 8 / raw.duration / 1000
		}
	} else if blockAlign > 0 && raw.sampleRate > 0 {
		bytesPerSec := float64(uint64(blockAlign) * uint64(raw.sampleRate))
		raw.duration = float64(audioSize) / bytesPerSec
		raw.bitrate = bytesPerSec * 8 / 1000
	}

	return raw, nil
}

func parseAIFF(r io.ReadSeeker) (rawInfo, error) {
	var hdr [12]byte
	n, err := readExact(r, hdr[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}
	if n < 12 || !bytes.Equal(hdr[0:4], []byte("FORM")) ||
		(!bytes.Equal(hdr[8:12], []byte("AIFF")) && !bytes.Equal(hdr[8:12], []byte("AIFC"))) {
		return rawInfo{}, ErrMalformed
	}

	var (
		raw      rawInfo
		chunkHdr [8]byte
	)

	for {
		cn, cerr := readExact(r, chunkHdr[:])
		if cerr != nil && !errors.Is(cerr, io.EOF) {
			return rawInfo{}, cerr
		}
		if cn < 8 {
			break
		}

		subSizeUnpadded := binary.BigEndian.Uint32(chunkHdr[4:8])
		subSize := int64(subSizeUnpadded) + int64(subSizeUnpadded&1)

		if bytes.Equal(chunkHdr[0:4], []byte("COMM")) {
			readLen := min(subSize, 64)
			buf := make([]byte, readLen)
			fn, ferr := readExact(r, buf)
			if ferr != nil && !errors.Is(ferr, io.EOF) {
				return rawInfo{}, ferr
			}
			if fn < 18 {
				return rawInfo{}, ErrMalformed
			}
			comm := buf[:fn]
			channels := int16(binary.BigEndian.Uint16(comm[0:2]))
			numFrames := binary.BigEndian.Uint32(comm[2:6])
			bitDepth := int16(binary.BigEndian.Uint16(comm[6:8]))
			if bitDepth > 0 && bitDepth <= 255 {
				raw.bitDepth = uint8(bitDepth)
			}

			exp := binary.BigEndian.Uint16(comm[8:10])
			mantissa := binary.BigEndian.Uint64(comm[10:18])
			if sr := decodeIEEE80(exp, mantissa); sr > 0 {
				raw.sampleRate = sr
				raw.duration = float64(numFrames) / float64(sr)
				if channels > 0 && bitDepth > 0 {
					br := float64(sr) * float64(channels) * float64(bitDepth) / 1000
					if br > 0 {
						raw.bitrate = br
					}
				}
			}

			compType := "NONE"
			if fn >= 22 {
				compType = string(comm[18:22])
			}
			raw.isLossless = isAIFFUncompressed(compType)
			return raw, nil
		}

		if err := skipBytes(r, subSize); err != nil {
			return rawInfo{}, err
		}
	}

	return raw, nil
}

func decodeIEEE80(exp uint16, mantissa uint64) uint32 {
	if exp&0x8000 != 0 {
		return 0
	}
	e := exp & 0x7FFF
	if e == 0 && mantissa == 0 {
		return 0
	}
	if e == 0x7FFF {
		return 0
	}
	val := math.Ldexp(float64(mantissa), int(e)-0x3FFF-63)
	if math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 || val > math.MaxUint32 {
		return 0
	}
	return uint32(val)
}
