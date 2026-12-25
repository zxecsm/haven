package imageutil

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSniffAndHostedFormats(t *testing.T) {
	pngData := makePNG(t, 1, 1)
	if s := Sniff(pngData); s == nil || s.Mime != "image/png" || s.Ext != "png" {
		t.Fatalf("png sniff=%+v", s)
	}
	cases := []struct {
		name string
		data []byte
		mime string
		ext  string
	}{
		{"jpeg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0}, "image/jpeg", "jpg"},
		{"gif", []byte("GIF89a...."), "image/gif", "gif"},
		{"webp", []byte("RIFF1234WEBP"), "image/webp", "webp"},
		{"bmp", []byte("BM1234"), "image/bmp", "bmp"},
		{"avif", append([]byte{0, 0, 0, 0x1c}, []byte("ftypavif")...), "image/avif", "avif"},
		{"ico", []byte{0, 0, 1, 0, 1, 0}, "image/x-icon", "ico"},
		{"svg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`), "image/svg+xml", "svg"},
	}
	for _, tc := range cases {
		s := Sniff(tc.data)
		if s == nil || s.Mime != tc.mime || s.Ext != tc.ext {
			t.Errorf("%s sniff=%+v want %s/%s", tc.name, s, tc.mime, tc.ext)
		}
	}
	if s := Sniff([]byte("not an image")); s != nil {
		t.Errorf("unexpected sniff: %+v", s)
	}
	if NormalizeImageMime("image/jpg") != "image/jpeg" || NormalizeImageMime("IMAGE/PJPEG; charset=x") != "image/jpeg" {
		t.Error("normalize jpeg mime failed")
	}
	for _, ext := range []string{"png", "jpg", "jpeg", "gif", "webp", "bmp"} {
		if _, ok := HostedMime(ext); !ok {
			t.Errorf("hosted mime %s should be allowed", ext)
		}
	}
	for _, ext := range []string{"avif", "svg", "ico", "heic", "tiff"} {
		if _, ok := HostedMime(ext); ok {
			t.Errorf("hosted mime %s should be rejected", ext)
		}
	}
}

func TestReadImageMetaAndThumbnail(t *testing.T) {
	pngData := makePNG(t, 2, 3)
	meta, err := ReadImageMeta(pngData)
	if err != nil || meta.Width != 2 || meta.Height != 3 || meta.Type != "png" {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}
	if _, err := ReadImageMeta([]byte("<svg></svg>")); !errors.Is(err, ErrUnrecognized) {
		t.Fatalf("svg should be unrecognized: %v", err)
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "src.png")
	target := filepath.Join(dir, "thumb.png")
	if err := os.WriteFile(source, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	ResetThumbnailState()
	if err := EnsureThumbnail(ThumbnailTask{Source: source, Target: target, Size: 128, Fit: "cover", FailMessage: "失败"}); err != nil {
		t.Fatalf("thumbnail: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("thumbnail is not PNG")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 128 || cfg.Height != 128 {
		t.Fatalf("thumb dims=%+v err=%v", cfg, err)
	}

	svgSource := filepath.Join(dir, "bad.svg")
	svgTarget := filepath.Join(dir, "bad.png")
	_ = os.WriteFile(svgSource, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0o600)
	ResetThumbnailState()
	err = EnsureThumbnail(ThumbnailTask{Source: svgSource, Target: svgTarget, Size: 128, FailMessage: "无法生成"})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Detail != "无法生成" {
		t.Fatalf("svg thumbnail err=%v", err)
	}
}
