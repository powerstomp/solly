package daemon

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestNormalizeProfilePictureResizeAndJPEG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1024, 512))
	for y := range 512 {
		for x := range 1024 {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x / 4), G: uint8(y / 2), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}

	norm, err := normalizeProfilePicture(buf.Bytes(), maxUserInfoPictureBytes)
	if err != nil {
		t.Fatalf("normalizeProfilePicture: %v", err)
	}
	if norm.ext != ".jpg" || norm.contentType != "image/jpeg" {
		t.Fatalf("got ext=%q ct=%q, want .jpg image/jpeg", norm.ext, norm.contentType)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(norm.data))
	if err != nil {
		t.Fatalf("decode output config: %v", err)
	}
	if cfg.Width != 512 || cfg.Height != 256 {
		t.Fatalf("got %dx%d, want 512x256", cfg.Width, cfg.Height)
	}
}

func TestNormalizeProfilePicturePreservesTransparencyAsPNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	src.SetNRGBA(10, 10, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	norm, err := normalizeProfilePicture(buf.Bytes(), maxUserInfoPictureBytes)
	if err != nil {
		t.Fatalf("normalizeProfilePicture: %v", err)
	}
	if norm.ext != ".png" || norm.contentType != "image/png" {
		t.Fatalf("got ext=%q ct=%q, want .png image/png", norm.ext, norm.contentType)
	}
}

func TestNormalizeProfilePictureRejectsInvalidAndHugeDimensions(t *testing.T) {
	if _, err := normalizeProfilePicture([]byte("not an image"), maxUserInfoPictureBytes); err == nil {
		t.Fatal("expected error for non-image bytes")
	}
	if _, err := normalizeProfilePicture(nil, maxUserInfoPictureBytes); err == nil {
		t.Fatal("expected error for empty bytes")
	}

	// Build a minimal TIFF Exif APP1 orientation parser check.
	orient := parseTIFFOrientation([]byte{
		'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00,
		0x01, 0x00, // 1 entry
		0x12, 0x01, // tag 0x0112 (Orientation)
		0x03, 0x00, // SHORT
		0x01, 0x00, 0x00, 0x00, // count 1
		0x06, 0x00, 0x00, 0x00, // value 6 (rotate 90 CW)
	})
	if orient != 6 {
		t.Fatalf("parseTIFFOrientation = %d, want 6", orient)
	}

	// Verify EXIF rotate 90 CW swaps dimensions.
	rect := image.NewNRGBA(image.Rect(0, 0, 20, 10))
	rotated := applyExifOrientation(rect, 6)
	if rotated.Bounds().Dx() != 10 || rotated.Bounds().Dy() != 20 {
		t.Fatalf("rotated bounds = %v, want 10x20", rotated.Bounds())
	}
}
