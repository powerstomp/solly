package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/store"
)

const (
	profilePicMaxDim    = 512
	profilePicMaxSrcDim = 8192
	profilePicMaxPixels = 25_000_000
	profilePicJPEGQual  = 85
	profilePicBaseName  = "profile_picture"
)

// ErrInvalidPicture indicates an unsupported, corrupt, or oversized image payload.
var ErrInvalidPicture = errors.New("invalid profile picture")

type normalizedPicture struct {
	data        []byte
	ext         string
	contentType string
}

// normalizeProfilePicture validates, EXIF-orients, downscales (max 512px),
// strips metadata, and re-encodes a JPEG, PNG, or GIF image.
// Images with non-opaque pixels are preserved as PNG; opaque images encode as JPEG.
func normalizeProfilePicture(raw []byte, maxBytes int) (normalizedPicture, error) {
	if len(raw) == 0 {
		return normalizedPicture{}, fmt.Errorf("%w: empty image", ErrInvalidPicture)
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return normalizedPicture{}, fmt.Errorf("%w: exceeds %d byte limit", ErrInvalidPicture, maxBytes)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return normalizedPicture{}, fmt.Errorf("%w: %w", ErrInvalidPicture, err)
	}
	switch format {
	case "jpeg", "png", "gif":
	default:
		return normalizedPicture{}, fmt.Errorf("%w: unsupported format %q (use JPEG, PNG, or GIF)", ErrInvalidPicture, format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > profilePicMaxSrcDim || cfg.Height > profilePicMaxSrcDim {
		return normalizedPicture{}, fmt.Errorf("%w: image dimensions %dx%d out of bounds", ErrInvalidPicture, cfg.Width, cfg.Height)
	}
	if int64(cfg.Width)*int64(cfg.Height) > profilePicMaxPixels {
		return normalizedPicture{}, fmt.Errorf("%w: image pixel count exceeds limit", ErrInvalidPicture)
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return normalizedPicture{}, fmt.Errorf("%w: %w", ErrInvalidPicture, err)
	}

	if format == "jpeg" {
		if orient := readJPEGExifOrientation(raw); orient > 1 && orient <= 8 {
			img = applyExifOrientation(img, orient)
		}
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > profilePicMaxDim || h > profilePicMaxDim {
		nw, nh := fitWithin(w, h, profilePicMaxDim)
		img = resizeBilinear(img, nw, nh)
	}

	var buf bytes.Buffer
	if hasTransparency(img) {
		if err := png.Encode(&buf, img); err != nil {
			return normalizedPicture{}, err
		}
		return normalizedPicture{
			data:        buf.Bytes(),
			ext:         ".png",
			contentType: "image/png",
		}, nil
	}

	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: profilePicJPEGQual}); err != nil {
		return normalizedPicture{}, err
	}
	return normalizedPicture{
		data:        buf.Bytes(),
		ext:         ".jpg",
		contentType: "image/jpeg",
	}, nil
}

func fitWithin(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := max(1, int(math.Round(float64(h)*float64(maxDim)/float64(w))))
		return maxDim, nh
	}
	nw := max(1, int(math.Round(float64(w)*float64(maxDim)/float64(h))))
	return nw, maxDim
}

func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok {
		return n
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := range b.Dy() {
		for x := range b.Dx() {
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

func resizeBilinear(src image.Image, dstW, dstH int) *image.NRGBA {
	in := toNRGBA(src)
	srcW := in.Bounds().Dx()
	srcH := in.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))

	if dstW == srcW && dstH == srcH {
		copy(out.Pix, in.Pix)
		return out
	}

	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)

	for y := range dstH {
		sy := (float64(y)+0.5)*scaleY - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		wy0 := 1.0 - fy

		for x := range dstW {
			sx := (float64(x)+0.5)*scaleX - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)
			wx0 := 1.0 - fx

			p00 := in.PixOffset(x0, y0)
			p10 := in.PixOffset(x1, y0)
			p01 := in.PixOffset(x0, y1)
			p11 := in.PixOffset(x1, y1)

			w00 := wx0 * wy0
			w10 := fx * wy0
			w01 := wx0 * fy
			w11 := fx * fy

			di := out.PixOffset(x, y)
			out.Pix[di+0] = uint8(math.Round(w00*float64(in.Pix[p00+0]) + w10*float64(in.Pix[p10+0]) + w01*float64(in.Pix[p01+0]) + w11*float64(in.Pix[p11+0])))
			out.Pix[di+1] = uint8(math.Round(w00*float64(in.Pix[p00+1]) + w10*float64(in.Pix[p10+1]) + w01*float64(in.Pix[p01+1]) + w11*float64(in.Pix[p11+1])))
			out.Pix[di+2] = uint8(math.Round(w00*float64(in.Pix[p00+2]) + w10*float64(in.Pix[p10+2]) + w01*float64(in.Pix[p01+2]) + w11*float64(in.Pix[p11+2])))
			out.Pix[di+3] = uint8(math.Round(w00*float64(in.Pix[p00+3]) + w10*float64(in.Pix[p10+3]) + w01*float64(in.Pix[p01+3]) + w11*float64(in.Pix[p11+3])))
		}
	}
	return out
}

func hasTransparency(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}

// readJPEGExifOrientation scans JPEG APP1 segments for TIFF tag 0x0112 (Orientation).
// Returns 1 if absent or unreadable.
func readJPEGExifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		for i < len(data) && data[i] == 0xFF {
			i++
		}
		if i >= len(data) {
			return 1
		}
		marker := data[i]
		i++
		if marker == 0xD9 || marker == 0xDA { // EOI or SOS
			return 1
		}
		if marker == 0x00 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			continue
		}
		if i+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > len(data) {
			return 1
		}
		payload := data[i+2 : i+segLen]
		i += segLen
		if marker == 0xE1 && len(payload) > 14 && string(payload[:6]) == "Exif\x00\x00" {
			return parseTIFFOrientation(payload[6:])
		}
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	numEntries := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	off := ifdOff + 2
	for range numEntries {
		if off+12 > len(tiff) {
			return 1
		}
		tag := bo.Uint16(tiff[off : off+2])
		if tag == 0x0112 {
			val := int(bo.Uint16(tiff[off+8 : off+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 1
		}
		off += 12
	}
	return 1
}

func applyExifOrientation(src image.Image, orient int) *image.NRGBA {
	in := toNRGBA(src)
	sw := in.Bounds().Dx()
	sh := in.Bounds().Dy()
	swap := orient >= 5 && orient <= 8
	dw, dh := sw, sh
	if swap {
		dw, dh = sh, sw
	}
	out := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := range sh {
		for x := range sw {
			var dx, dy int
			switch orient {
			case 2:
				dx, dy = sw-1-x, y
			case 3:
				dx, dy = sw-1-x, sh-1-y
			case 4:
				dx, dy = x, sh-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = sh-1-y, x
			case 7:
				dx, dy = sh-1-y, sw-1-x
			case 8:
				dx, dy = y, sw-1-x
			default:
				dx, dy = x, y
			}
			si := in.PixOffset(x, y)
			di := out.PixOffset(dx, dy)
			copy(out.Pix[di:di+4], in.Pix[si:si+4])
		}
	}
	return out
}

func (d *Daemon) publishPeerSnapshot(username string) {
	if d.broker == nil || d.broker.SubscriberCount() == 0 || username == "" {
		return
	}
	d.dispatchAsync(3*time.Second, func(ctx context.Context) {
		rec, ok, err := d.db.GetPeer(ctx, username)
		if err != nil {
			return
		}
		if !ok {
			rec = store.PeerRecord{Username: username}
		}
		dto := (peerService{d: d}).enrichPeer(rec)
		d.broker.Publish(events.TypePeerUpdated, dto)
	})
}

func (d *Daemon) ownProfilePictureBytes(path string) ([]byte, string, error) {
	if path == "" {
		return nil, "", nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	modTime := info.ModTime()

	d.ownPicMu.RLock()
	if d.ownPicPath == path && d.ownPicModTime.Equal(modTime) && len(d.ownPicData) > 0 {
		data := d.ownPicData
		ct := d.ownPicCT
		d.ownPicMu.RUnlock()
		return data, ct, nil
	}
	d.ownPicMu.RUnlock()

	raw, err := readUserInfoPicture(path, maxUserInfoPictureBytes)
	if err != nil {
		return nil, "", err
	}
	norm, err := normalizeProfilePicture(raw, maxUserInfoPictureBytes)
	if err != nil {
		return nil, "", err
	}

	d.ownPicMu.Lock()
	d.ownPicPath = path
	d.ownPicModTime = modTime
	d.ownPicData = norm.data
	d.ownPicCT = norm.contentType
	d.ownPicMu.Unlock()
	return norm.data, norm.contentType, nil
}

func (d *Daemon) clearOwnProfilePictureCache() {
	d.ownPicMu.Lock()
	d.ownPicPath = ""
	d.ownPicModTime = time.Time{}
	d.ownPicData = nil
	d.ownPicCT = ""
	d.ownPicMu.Unlock()
}

func (d *Daemon) saveUploadedProfilePicture(dataDir string, raw []byte) (string, normalizedPicture, error) {
	norm, err := normalizeProfilePicture(raw, maxUserInfoPictureBytes)
	if err != nil {
		return "", normalizedPicture{}, err
	}
	target := filepath.Join(dataDir, profilePicBaseName+norm.ext)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, norm.data, 0o600); err != nil {
		return "", normalizedPicture{}, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", normalizedPicture{}, err
	}
	// Remove stale uploaded picture with the other extension if present.
	for _, ext := range []string{".jpg", ".png"} {
		if ext == norm.ext {
			continue
		}
		_ = os.Remove(filepath.Join(dataDir, profilePicBaseName+ext))
	}
	info, err := os.Stat(target)
	if err == nil {
		d.ownPicMu.Lock()
		d.ownPicPath = target
		d.ownPicModTime = info.ModTime()
		d.ownPicData = norm.data
		d.ownPicCT = norm.contentType
		d.ownPicMu.Unlock()
	}
	return target, norm, nil
}
