package metadata

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const (
	oggPageHeaderSize  = 27
	maxOggHeaderPacket = 256
	oggTailThreshold   = 256 * 1024
	oggTailWindow      = 128 * 1024
)

func parseOgg(r io.ReadSeeker, fileSize int64) (rawInfo, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var off int64

	var hdr [oggPageHeaderSize]byte
	n, err := readExactBuf(br, hdr[:], &off)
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
		audioStartOffset   int64
		audioStartRecorded bool
		segBuf             [255]byte
	)

	for {
		headerType := hdr[5]
		eos := (headerType & 0x04) != 0
		granulePos := int64(binary.LittleEndian.Uint64(hdr[6:14]))
		serial := binary.LittleEndian.Uint32(hdr[14:18])
		segments := int(hdr[26])

		segN, segErr := readExactBuf(br, segBuf[:segments], &off)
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
			if err := skipBytesBuf(br, pagePayload, &off); err != nil {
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
					pkt, rerr = appendCappedPacketBuf(br, pkt, readSize, maxOggHeaderPacket, &off)
					if rerr != nil {
						return rawInfo{}, rerr
					}
					readSize = 0

					switch {
					case bytes.HasPrefix(pkt, []byte("\x01vorbis")) && len(pkt) >= 24:
						sr := int32(binary.LittleEndian.Uint32(pkt[12:16]))
						brRate := int32(binary.LittleEndian.Uint32(pkt[20:24]))
						if sr > 0 {
							raw.sampleRate = uint32(sr)
						}
						if brRate > 0 {
							raw.bitrate = float64(brRate) / 1000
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
						brRate := int32(binary.LittleEndian.Uint32(pkt[52:56]))
						if sr > 0 {
							raw.sampleRate = uint32(sr)
						}
						if brRate > 0 {
							raw.bitrate = float64(brRate) / 1000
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
				pkt, rerr = appendCappedPacketBuf(br, pkt, readSize, maxOggHeaderPacket, &off)
				if rerr != nil {
					return rawInfo{}, rerr
				}
				packets[serial] = pkt
			}
			if audioSizeMatch {
				audioSize += pageAudioSize
			}
		}

		if isOggFLAC {
			break
		}

		if !audioStartRecorded && hasGranuleSerial && headersDone[granuleSerial] {
			audioStartOffset = off
			audioStartRecorded = true
			if fileSize > oggTailThreshold && fileSize-audioStartOffset > oggTailWindow {
				if parseOggTail(r, fileSize, audioStartOffset, granuleSerial, hasAudioSizeSerial, &lastGranule, &finalGranule, &sawEOS, &audioSize) {
					break
				}
				// Tail scan missed a valid trailing page; rewind buffered reader cleanly to continue scanning.
				if _, serr := r.Seek(off, io.SeekStart); serr != nil {
					return rawInfo{}, serr
				}
				br.Reset(r)
			}
		}

		n, err = readExactBuf(br, hdr[:], &off)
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

func parseOggTail(
	r io.ReadSeeker,
	fileSize, audioStart int64,
	granuleSerial uint32,
	wantAudioSize bool,
	lastGranule, finalGranule *int64,
	sawEOS *bool,
	audioSize *int64,
) bool {
	tailStart := max(audioStart, fileSize-oggTailWindow)
	if _, err := r.Seek(tailStart, io.SeekStart); err != nil {
		return false
	}
	tailBuf := make([]byte, fileSize-tailStart)
	n, err := io.ReadFull(r, tailBuf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	tailBuf = tailBuf[:n]
	if len(tailBuf) < oggPageHeaderSize {
		return false
	}

	var (
		found       bool
		tailSpan    int64
		tailPayload int64
		lastG, eosG int64
		gotEOS      bool
	)

	for i := 0; i <= len(tailBuf)-oggPageHeaderSize; i++ {
		if !isValidOggPageChain(tailBuf, i) {
			continue
		}
		pos := i
		for pos <= len(tailBuf)-oggPageHeaderSize && bytes.HasPrefix(tailBuf[pos:], []byte("OggS")) && tailBuf[pos+4] == 0 {
			segments := int(tailBuf[pos+26])
			if pos+oggPageHeaderSize+segments > len(tailBuf) {
				break
			}
			var payload int64
			for _, seg := range tailBuf[pos+oggPageHeaderSize : pos+oggPageHeaderSize+segments] {
				payload += int64(seg)
			}
			pageLen := oggPageHeaderSize + segments + int(payload)
			if pos+pageLen > len(tailBuf) {
				break
			}
			serial := binary.LittleEndian.Uint32(tailBuf[pos+14 : pos+18])
			headerType := tailBuf[pos+5]
			granulePos := int64(binary.LittleEndian.Uint64(tailBuf[pos+6 : pos+14]))
			if serial == granuleSerial {
				found = true
				tailSpan += int64(pageLen)
				tailPayload += payload
				if granulePos >= 0 {
					if (headerType & 0x04) != 0 {
						eosG = granulePos
						gotEOS = true
					} else if !gotEOS {
						lastG = granulePos
					}
				}
			}
			pos += pageLen
		}
		if found {
			break
		}
	}
	if !found {
		return false
	}
	if gotEOS {
		*finalGranule = eosG
		*sawEOS = true
	} else {
		*lastGranule = lastG
	}
	if wantAudioSize && tailSpan > 0 {
		totalStreamBytes := max(int64(0), fileSize-audioStart)
		*audioSize = (totalStreamBytes * tailPayload) / tailSpan
	}
	return true
}

func isValidOggPageChain(buf []byte, pos int) bool {
	if pos+oggPageHeaderSize > len(buf) {
		return false
	}
	if !bytes.HasPrefix(buf[pos:], []byte("OggS")) || buf[pos+4] != 0 || (buf[pos+5]&^0x07) != 0 {
		return false
	}
	segments := int(buf[pos+26])
	if pos+oggPageHeaderSize+segments > len(buf) {
		return false
	}
	var payload int64
	for _, seg := range buf[pos+oggPageHeaderSize : pos+oggPageHeaderSize+segments] {
		payload += int64(seg)
	}
	nextPos := pos + oggPageHeaderSize + segments + int(payload)
	if nextPos > len(buf) {
		return false
	}
	if nextPos == len(buf) {
		return true
	}
	return nextPos+5 <= len(buf) && bytes.HasPrefix(buf[nextPos:], []byte("OggS")) && buf[nextPos+4] == 0
}

func readExactBuf(br *bufio.Reader, buf []byte, off *int64) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	n, err := io.ReadFull(br, buf)
	*off += int64(n)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, io.EOF
	}
	return n, err
}

func skipBytesBuf(br *bufio.Reader, n int64, off *int64) error {
	for n > 0 {
		step := int(min(n, 64*1024))
		discarded, err := br.Discard(step)
		*off += int64(discarded)
		n -= int64(discarded)
		if err != nil {
			return err
		}
	}
	return nil
}

func appendCappedPacketBuf(br *bufio.Reader, pkt []byte, n int64, capLimit int, off *int64) ([]byte, error) {
	if n <= 0 {
		return pkt, nil
	}
	rem := capLimit - len(pkt)
	if rem > 0 {
		toRead := min(int(n), rem)
		start := len(pkt)
		pkt = append(pkt, make([]byte, toRead)...)
		rn, err := readExactBuf(br, pkt[start:start+toRead], off)
		pkt = pkt[:start+rn]
		if err != nil && !errors.Is(err, io.EOF) {
			return pkt, err
		}
		n -= int64(rn)
	}
	if n > 0 {
		if err := skipBytesBuf(br, n, off); err != nil {
			return pkt, err
		}
	}
	return pkt, nil
}
