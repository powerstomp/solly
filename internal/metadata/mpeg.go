package metadata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

const (
	id3v2HeaderSize       = 10
	id3v1TagSize          = 128
	mpegMaxEstimationSec  = 30
	mpegCBRDetectionCount = 5
	mpegXingProbeBytes    = 50
)

var (
	mpegSampleRates = [4][3]int{
		{11025, 12000, 8000},  // MPEG 2.5
		{0, 0, 0},             // reserved
		{22050, 24000, 16000}, // MPEG 2
		{44100, 48000, 32000}, // MPEG 1
	}

	mpegV1L1 = [16]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
	mpegV1L2 = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
	mpegV1L3 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mpegV2L1 = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}
	mpegV2L2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mpegNone = [16]int{}

	mpegBitrates = [4][4][16]int{
		{mpegNone, mpegV2L2, mpegV2L2, mpegV2L1}, // MPEG 2.5
		{mpegNone, mpegNone, mpegNone, mpegNone}, // reserved
		{mpegNone, mpegV2L2, mpegV2L2, mpegV2L1}, // MPEG 2
		{mpegNone, mpegV1L3, mpegV1L2, mpegV1L1}, // MPEG 1
	}

	mpegSamplesPerFrame = [4][4]int{
		{0, 576, 1152, 384},  // MPEG 2.5
		{0, 0, 0, 0},         // reserved
		{0, 576, 1152, 384},  // MPEG 2
		{0, 1152, 1152, 384}, // MPEG 1
	}

	mpegSlotSizes = [4]int{0, 1, 1, 4}
)

func parseID3Container(r io.ReadSeeker, ext string, size int64) (rawInfo, error) {
	var audioOffset int64
	var id3Hdr [id3v2HeaderSize]byte
	n, err := readExact(r, id3Hdr[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}
	if n == id3v2HeaderSize && bytes.HasPrefix(id3Hdr[:], []byte("ID3")) {
		tagSize := unsynchsafe(id3Hdr[6:10])
		if tagSize > 0 {
			audioOffset = int64(id3v2HeaderSize) + int64(tagSize)
		}
	}

	if _, err := r.Seek(audioOffset, io.SeekStart); err != nil {
		return rawInfo{}, err
	}

	var magic [4]byte
	mn, err := readExact(r, magic[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return rawInfo{}, err
	}

	if ext == ".flac" || (mn == 4 && bytes.Equal(magic[:], []byte("fLaC"))) {
		if _, err := r.Seek(audioOffset, io.SeekStart); err != nil {
			return rawInfo{}, err
		}
		return parseFLAC(r, audioOffset, size)
	}

	var endPadding int64
	if size >= id3v1TagSize {
		if _, err := r.Seek(size-id3v1TagSize, io.SeekStart); err == nil {
			var footer [3]byte
			fn, ferr := readExact(r, footer[:])
			if ferr == nil && fn == 3 && bytes.Equal(footer[:], []byte("TAG")) {
				endPadding = id3v1TagSize
			}
		}
	}

	if _, err := r.Seek(audioOffset, io.SeekStart); err != nil {
		return rawInfo{}, err
	}
	return parseMPEG(r, audioOffset, size, endPadding)
}

func unsynchsafe(b []byte) uint32 {
	return (uint32(b[0]&0x7F) << 21) |
		(uint32(b[1]&0x7F) << 14) |
		(uint32(b[2]&0x7F) << 7) |
		uint32(b[3]&0x7F)
}

func parseMPEG(r io.ReadSeeker, audioOffset, size, endPadding int64) (rawInfo, error) {
	var (
		raw                 rawInfo
		hasFirstID          bool
		firstID             byte
		samplesPF           int
		maxEstimationFrames int
		frameSizeAccu       int64
		frames              int
		bitrateAccu         int64
		firstBitrate        int
		allSameBitrate      = true
	)

	var hdr [4]byte
	for {
		n, err := readExact(r, hdr[:])
		if err != nil && !errors.Is(err, io.EOF) {
			return rawInfo{}, err
		}
		if n < 4 {
			if frames > 0 {
				raw.bitrate = float64(bitrateAccu) / float64(frames)
			}
			break
		}

		idByte := hdr[1]
		brSRByte := hdr[2]
		brID := (brSRByte >> 4) & 0x0F
		srID := (brSRByte >> 2) & 0x03
		padding := int((brSRByte >> 1) & 0x01)
		mpegID := (idByte >> 3) & 0x03
		layerID := (idByte >> 1) & 0x03
		versionID := (idByte >> 1) & 0x0F

		if hdr[0] != 0xFF || (idByte&0xE0) != 0xE0 ||
			(hasFirstID && firstID != versionID) ||
			brID > 14 || brID == 0 || srID == 3 || layerID == 0 || mpegID == 1 {
			advance := int64(n)
			if idx := bytes.IndexByte(hdr[1:n], 0xFF); idx >= 0 {
				advance = int64(idx + 1)
				if _, serr := r.Seek(advance-int64(n), io.SeekCurrent); serr != nil {
					return rawInfo{}, serr
				}
			}
			if frames == 0 {
				audioOffset += advance
			}
			continue
		}

		frameBR := mpegBitrates[mpegID][layerID][brID]
		sampleRate := mpegSampleRates[mpegID][srID]
		if frameBR <= 0 || sampleRate <= 0 {
			break
		}
		raw.sampleRate = uint32(sampleRate)
		samplesPF = mpegSamplesPerFrame[mpegID][layerID]
		slotSize := mpegSlotSizes[layerID]
		coefficient := (samplesPF / 8 / slotSize) * 1000
		frameLength := max(((coefficient*frameBR)/sampleRate+padding)*slotSize, 4)

		if !hasFirstID {
			firstID = versionID
			hasFirstID = true
			maxEstimationFrames = (mpegMaxEstimationSec * sampleRate) / samplesPF
		}

		if frames == 0 {
			probeLen := min(mpegXingProbeBytes, frameLength)
			probeBuf := make([]byte, probeLen)
			pn, perr := readExact(r, probeBuf)
			if perr != nil && !errors.Is(perr, io.EOF) {
				return rawInfo{}, perr
			}
			probe := probeBuf[:pn]

			var (
				xframes   uint32
				byteCount uint32
				isVBR     bool
				foundHdr  bool
			)
			if xoff := bytes.Index(probe, []byte("Xing")); xoff >= 0 {
				xframes, byteCount = parseXingHeader(probe[xoff:])
				isVBR = true
				foundHdr = true
			} else if ioff := bytes.Index(probe, []byte("Info")); ioff >= 0 {
				xframes, byteCount = parseXingHeader(probe[ioff:])
				isVBR = false
				foundHdr = true
			} else if voff := bytes.Index(probe, []byte("VBRI")); voff >= 0 {
				xframes, byteCount = parseVBRIHeader(probe[voff:])
				isVBR = true
			}

			if foundHdr {
				if byteCount > uint32(frameLength) {
					byteCount -= uint32(frameLength)
				} else {
					byteCount = 0
				}
			}

			if xframes > 0 && byteCount > 0 {
				dur := float64(xframes) * float64(samplesPF) / float64(sampleRate)
				raw.duration = dur
				raw.bitrate = float64(byteCount) * 8 / dur / 1000
				raw.isVBR = isVBR
				return raw, nil
			}

			if _, serr := r.Seek(audioOffset+4, io.SeekStart); serr != nil {
				return rawInfo{}, serr
			}
		}

		frames++
		bitrateAccu += int64(frameBR)
		if frames == 1 {
			firstBitrate = frameBR
		} else if frames <= mpegCBRDetectionCount && frameBR != firstBitrate {
			allSameBitrate = false
		}
		frameSizeAccu += int64(frameLength)

		isCBR := frames == mpegCBRDetectionCount && allSameBitrate
		if frames == maxEstimationFrames || isCBR {
			streamSize := max(size-audioOffset-endPadding, 0)
			avgFrameSize := float64(frameSizeAccu) / float64(frames)
			estFrames := math.Floor(float64(streamSize)/avgFrameSize + 0.5)
			raw.duration = estFrames * float64(samplesPF) / float64(sampleRate)
			raw.bitrate = float64(bitrateAccu) / float64(frames)
			return raw, nil
		}

		if frameLength > 4 {
			if err := skipBytes(r, int64(frameLength)-4); err != nil {
				return rawInfo{}, err
			}
		}
	}

	if raw.sampleRate > 0 && frames > 0 {
		raw.duration = float64(frames) * float64(samplesPF) / float64(raw.sampleRate)
	}
	return raw, nil
}

func parseXingHeader(b []byte) (frames, byteCount uint32) {
	if len(b) < 8 {
		return 0, 0
	}
	flags := binary.BigEndian.Uint32(b[4:8])
	off := 8
	if flags&1 != 0 {
		if len(b) < off+4 {
			return 0, 0
		}
		frames = binary.BigEndian.Uint32(b[off : off+4])
		off += 4
	}
	if flags&2 != 0 {
		if len(b) < off+4 {
			return frames, 0
		}
		byteCount = binary.BigEndian.Uint32(b[off : off+4])
	}
	return frames, byteCount
}

func parseVBRIHeader(b []byte) (frames, byteCount uint32) {
	if len(b) < 18 {
		return 0, 0
	}
	byteCount = binary.BigEndian.Uint32(b[10:14])
	frames = binary.BigEndian.Uint32(b[14:18])
	return frames, byteCount
}
