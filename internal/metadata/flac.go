package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const flacBlockStreamInfo = 0

func parseFLAC(r io.ReadSeeker, baseOffset, size int64) (rawInfo, error) {
	var magic [4]byte
	if n, err := readExact(r, magic[:]); err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	} else if n < 4 || !bytes.Equal(magic[:], []byte("fLaC")) {
		return rawInfo{}, ErrMalformed
	}

	var (
		raw             rawInfo
		foundStreamInfo bool
		blockHdr        [4]byte
	)
	pos := baseOffset + 4

	for {
		n, err := readExact(r, blockHdr[:])
		if err != nil && !errors.Is(err, io.EOF) {
			return rawInfo{}, err
		}
		if n < 4 {
			break
		}
		pos += 4

		blockType := blockHdr[0] & 0x7F
		isLast := (blockHdr[0] & 0x80) != 0
		blockSize := int64(blockHdr[1])<<16 | int64(blockHdr[2])<<8 | int64(blockHdr[3])

		if blockType == flacBlockStreamInfo && !foundStreamInfo {
			readLen := min(blockSize, 34)
			if readLen < 18 {
				return rawInfo{}, ErrMalformed
			}
			buf := make([]byte, readLen)
			bn, berr := readExact(r, buf)
			if berr != nil && !errors.Is(berr, io.EOF) {
				return rawInfo{}, berr
			}
			if bn < 18 {
				return rawInfo{}, ErrMalformed
			}
			if blockSize > readLen {
				if serr := skipBytes(r, blockSize-readLen); serr != nil {
					return rawInfo{}, serr
				}
			}
			pos += blockSize
			foundStreamInfo = true

			info := parseFLACStreamInfo(buf[:bn])
			raw.sampleRate = info.sampleRate
			raw.bitDepth = info.bitDepth
			raw.isLossless = true
			if info.sampleRate > 0 {
				raw.duration = float64(info.totalSamples) / float64(info.sampleRate)
				if raw.duration > 0 && size > 0 {
					raw.bitrate = float64(size) * 8 / raw.duration / 1000
				}
			}
		} else {
			if err := skipBytes(r, blockSize); err != nil {
				return rawInfo{}, err
			}
			pos += blockSize
		}

		if isLast {
			break
		}
		if size > 0 && pos >= size {
			break
		}
	}

	if !foundStreamInfo {
		return rawInfo{}, ErrMalformed
	}

	if raw.duration > 0 && size > pos {
		bitrate := float64(size-pos) * 8 / raw.duration / 1000
		if bitrate > 0 {
			raw.bitrate = bitrate
		}
	}

	return raw, nil
}

type flacStreamInfo struct {
	sampleRate   uint32
	channels     uint8
	bitDepth     uint8
	totalSamples uint64
}

func parseFLACStreamInfo(b []byte) flacStreamInfo {
	infoWord := binary.BigEndian.Uint64(b[10:18])
	return flacStreamInfo{
		sampleRate:   uint32((infoWord >> 44) & ((1 << 20) - 1)),
		channels:     uint8(((infoWord >> 41) & 0x7) + 1),
		bitDepth:     uint8(((infoWord >> 36) & 0x1F) + 1),
		totalSamples: infoWord & ((1 << 36) - 1),
	}
}
