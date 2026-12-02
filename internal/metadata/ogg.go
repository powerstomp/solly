package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const (
	oggPageHeaderSize  = 27
	maxOggHeaderPacket = 256
)

func parseOgg(r io.ReadSeeker, fileSize int64) (rawInfo, error) {
	var hdr [oggPageHeaderSize]byte
	n, err := readExact(r, hdr[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}
	if n < oggPageHeaderSize || !bytes.HasPrefix(hdr[:], []byte("OggS")) || hdr[4] != 0 {
		return rawInfo{}, ErrMalformed
	}

	var (
		raw                rawInfo
		isOggFLAC          bool
		hasGranuleSerial   bool
		granuleSerial      uint32
		hasAudioSizeSerial bool
		audioSizeSerial    uint32
		waitingOpusTags    bool
		headersDone        = make(map[uint32]bool)
		packets            = make(map[uint32][]byte)
		preskip            uint16
		sawEOS             bool
		finalGranule       int64
		lastGranule        int64
		audioSize          int64
		segBuf             [255]byte
	)

	for {
		headerType := hdr[5]
		eos := (headerType & 0x04) != 0
		granulePos := int64(binary.LittleEndian.Uint64(hdr[6:14]))
		serial := binary.LittleEndian.Uint32(hdr[14:18])
		segments := int(hdr[26])

		segN, segErr := readExact(r, segBuf[:segments])
		if segErr != nil && !errors.Is(segErr, io.EOF) {
			return rawInfo{}, segErr
		}
		if segN < segments {
			break
		}
		segSizes := segBuf[:segments]

		audioSizeMatch := hasAudioSizeSerial && serial == audioSizeSerial

		if hasGranuleSerial && serial == granuleSerial && granulePos >= 0 {
			if eos {
				finalGranule = granulePos
				sawEOS = true
			} else if !sawEOS {
				lastGranule = granulePos
			}
		}

		if headersDone[serial] {
			var pagePayload int64
			for _, seg := range segSizes {
				pagePayload += int64(seg)
			}
			if audioSizeMatch {
				audioSize += pagePayload
			}
			if err := skipBytes(r, pagePayload); err != nil {
				return rawInfo{}, err
			}
		} else {
			var readSize int64
			var pageAudioSize int64
			pkt := packets[serial]

			for _, seg := range segSizes {
				readSize += int64(seg)
				if audioSizeMatch {
					pageAudioSize += int64(seg)
				}
				if seg < 255 {
					var rerr error
					pkt, rerr = appendCappedPacket(r, pkt, readSize, maxOggHeaderPacket)
					if rerr != nil {
						return rawInfo{}, rerr
					}
					readSize = 0

					switch {
					case bytes.HasPrefix(pkt, []byte("\x01vorbis")) && len(pkt) >= 24:
						sr := int32(binary.LittleEndian.Uint32(pkt[12:16]))
						br := int32(binary.LittleEndian.Uint32(pkt[20:24]))
						if sr > 0 {
							raw.sampleRate = uint32(sr)
						}
						if br > 0 {
							raw.bitrate = float64(br) / 1000
						}
						raw.isLossless = false
						granuleSerial = serial
						hasGranuleSerial = true
						headersDone[serial] = true
						delete(packets, serial)
					case bytes.HasPrefix(pkt, []byte("OpusHead")) && len(pkt) >= 12:
						version := pkt[8]
						preskip = binary.LittleEndian.Uint16(pkt[10:12])
						if (version & 0xF0) == 0 {
							raw.sampleRate = 48000
						}
						raw.isLossless = false
						granuleSerial = serial
						hasGranuleSerial = true
						waitingOpusTags = true
					case waitingOpusTags && serial == granuleSerial && bytes.HasPrefix(pkt, []byte("OpusTags")):
						audioSizeSerial = serial
						hasAudioSizeSerial = true
						waitingOpusTags = false
						headersDone[serial] = true
						delete(packets, serial)
					case bytes.HasPrefix(pkt, []byte("\x7fFLAC")) && len(pkt) >= 9+4+4+18:
						flacRaw, ferr := parseFLAC(bytes.NewReader(pkt[9:]), 0, fileSize)
						if ferr == nil {
							raw = flacRaw
							isOggFLAC = true
						}
						headersDone[serial] = true
						delete(packets, serial)
					case bytes.HasPrefix(pkt, []byte("Speex   ")) && len(pkt) >= 56:
						sr := int32(binary.LittleEndian.Uint32(pkt[36:40]))
						br := int32(binary.LittleEndian.Uint32(pkt[52:56]))
						if sr > 0 {
							raw.sampleRate = uint32(sr)
						}
						if br > 0 {
							raw.bitrate = float64(br) / 1000
						}
						raw.isLossless = false
						granuleSerial = serial
						hasGranuleSerial = true
						headersDone[serial] = true
						delete(packets, serial)
					}
					pkt = pkt[:0]
				}
			}

			if readSize > 0 {
				var rerr error
				pkt, rerr = appendCappedPacket(r, pkt, readSize, maxOggHeaderPacket)
				if rerr != nil {
					return rawInfo{}, rerr
				}
				packets[serial] = pkt
			}
			if audioSizeMatch {
				audioSize += pageAudioSize
			}
		}

		n, err = readExact(r, hdr[:])
		if err != nil && !errors.Is(err, io.EOF) {
			return rawInfo{}, err
		}
		if n < oggPageHeaderSize || !bytes.HasPrefix(hdr[:], []byte("OggS")) || hdr[4] != 0 {
			break
		}
	}

	if isOggFLAC || raw.sampleRate == 0 {
		return raw, nil
	}

	granule := lastGranule
	if sawEOS {
		granule = finalGranule
	}
	if granule > int64(preskip) {
		raw.duration = float64(granule-int64(preskip)) / float64(raw.sampleRate)
	}
	if audioSize > 0 && raw.duration > 0 {
		raw.bitrate = float64(audioSize) * 8 / raw.duration / 1000
	}
	return raw, nil
}

func appendCappedPacket(r io.ReadSeeker, pkt []byte, n int64, capLimit int) ([]byte, error) {
	if n <= 0 {
		return pkt, nil
	}
	rem := capLimit - len(pkt)
	if rem > 0 {
		toRead := min(int(n), rem)
		start := len(pkt)
		pkt = append(pkt, make([]byte, toRead)...)
		rn, err := readExact(r, pkt[start:start+toRead])
		pkt = pkt[:start+rn]
		if err != nil && !errors.Is(err, io.EOF) {
			return pkt, err
		}
		n -= int64(rn)
	}
	if n > 0 {
		if err := skipBytes(r, n); err != nil {
			return pkt, err
		}
	}
	return pkt, nil
}
