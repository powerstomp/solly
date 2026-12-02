package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const (
	asfHeaderPrefixSize = 30
	asfObjectHeaderSize = 24
)

var (
	asfHeaderGUID = [16]byte{
		0x30, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11,
		0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C,
	}
	asfFilePropGUID = [16]byte{
		0xA1, 0xDC, 0xAB, 0x8C, 0x47, 0xA9, 0xCF, 0x11,
		0x8E, 0xE4, 0x00, 0xC0, 0x0C, 0x20, 0x53, 0x65,
	}
	asfStreamPropsGUID = [16]byte{
		0x91, 0x07, 0xDC, 0xB7, 0xB7, 0xA9, 0xCF, 0x11,
		0x8E, 0xE6, 0x00, 0xC0, 0x0C, 0x20, 0x53, 0x65,
	}
	asfAudioMediaGUID = [16]byte{
		0x40, 0x9E, 0x69, 0xF8, 0x4D, 0x5B, 0xCF, 0x11,
		0xA8, 0xFD, 0x00, 0x80, 0x5F, 0x5C, 0x44, 0x2B,
	}
)

func parseASF(r io.ReadSeeker, size int64) (rawInfo, error) {
	var hdr [asfHeaderPrefixSize]byte
	n, err := readExact(r, hdr[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}
	if n < asfHeaderPrefixSize || !bytes.Equal(hdr[0:16], asfHeaderGUID[:]) || hdr[29] != 0x02 {
		return rawInfo{}, ErrMalformed
	}

	headerObjSize := binary.LittleEndian.Uint64(hdr[16:24])
	pos := int64(asfHeaderPrefixSize)
	limit := size
	if headerObjSize >= asfHeaderPrefixSize && headerObjSize < uint64(limit) {
		limit = int64(headerObjSize)
	}

	var (
		raw    rawInfo
		objHdr [asfObjectHeaderSize]byte
	)

	for pos+asfObjectHeaderSize <= limit {
		on, oerr := readExact(r, objHdr[:])
		if oerr != nil && !errors.Is(oerr, io.EOF) {
			return rawInfo{}, oerr
		}
		if on < asfObjectHeaderSize {
			break
		}
		pos += asfObjectHeaderSize

		objSize := binary.LittleEndian.Uint64(objHdr[16:24])
		if objSize < asfObjectHeaderSize || objSize-asfObjectHeaderSize > uint64(limit-pos) {
			break
		}
		payloadSize := int64(objSize - asfObjectHeaderSize)

		switch {
		case bytes.Equal(objHdr[0:16], asfFilePropGUID[:]):
			readLen := min(payloadSize, 64)
			var buf [64]byte
			fn, ferr := readExact(r, buf[:readLen])
			if ferr != nil && !errors.Is(ferr, io.EOF) {
				return rawInfo{}, ferr
			}
			if payloadSize > int64(fn) {
				if err := skipBytes(r, payloadSize-int64(fn)); err != nil {
					return rawInfo{}, err
				}
			}
			if fn >= 64 {
				playDur := float64(binary.LittleEndian.Uint64(buf[40:48])) / 10_000_000
				preroll := float64(binary.LittleEndian.Uint64(buf[56:64])) / 1000
				raw.duration = max(playDur-preroll, 0)
			}
		case bytes.Equal(objHdr[0:16], asfStreamPropsGUID[:]):
			readLen := min(payloadSize, 72)
			var buf [72]byte
			fn, ferr := readExact(r, buf[:readLen])
			if ferr != nil && !errors.Is(ferr, io.EOF) {
				return rawInfo{}, ferr
			}
			if payloadSize > int64(fn) {
				if err := skipBytes(r, payloadSize-int64(fn)); err != nil {
					return rawInfo{}, err
				}
			}
			if fn >= 70 && bytes.Equal(buf[0:16], asfAudioMediaGUID[:]) {
				formatTag := binary.LittleEndian.Uint16(buf[54:56])
				sr := binary.LittleEndian.Uint32(buf[58:62])
				avgBytesPerSec := binary.LittleEndian.Uint32(buf[62:66])
				bd := binary.LittleEndian.Uint16(buf[68:70])

				if sr > 0 {
					raw.sampleRate = sr
				}
				if avgBytesPerSec > 0 {
					raw.bitrate = float64(avgBytesPerSec) * 8 / 1000
				}
				if formatTag != 0 {
					raw.isLossless = wavLosslessFormats[formatTag]
				}
				if bd > 0 && bd <= 255 {
					raw.bitDepth = uint8(bd)
				}
			}
		default:
			if err := skipBytes(r, payloadSize); err != nil {
				return rawInfo{}, err
			}
		}

		pos += payloadSize
	}

	return raw, nil
}
