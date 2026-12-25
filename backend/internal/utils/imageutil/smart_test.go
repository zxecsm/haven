package imageutil

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func smartTestTransparentPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 30, B: 20, A: 128})
		}
	}
	img.SetNRGBA(0, 0, color.NRGBA{})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func smartTestOpaqueJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 10, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEnsureSmartThumbnailAlphaPNGAndOpaqueJPEG(t *testing.T) {
	dir := t.TempDir()

	pngSource := filepath.Join(dir, "alpha.png")
	if err := os.WriteFile(pngSource, smartTestTransparentPNG(t, 120, 80), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBase := filepath.Join(dir, "thumbs", "alpha")
	ResetThumbnailState()
	path, err := EnsureSmartThumbnail(ThumbnailTask{
		Source: pngSource, Target: pngBase, Size: 64, Fit: "cover", Quality: 85, FailMessage: "失败",
	})
	if err != nil {
		t.Fatalf("transparent thumbnail: %v", err)
	}
	if path != pngBase+".png" {
		t.Fatalf("transparent path=%q want %q", path, pngBase+".png")
	}
	pngData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pngData, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatal("transparent thumbnail should be PNG")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(pngData))
	if err != nil || cfg.Width != 64 || cfg.Height != 64 {
		t.Fatalf("png thumb dims=%+v err=%v", cfg, err)
	}

	jpegSource := filepath.Join(dir, "opaque.jpg")
	if err := os.WriteFile(jpegSource, smartTestOpaqueJPEG(t, 120, 80), 0o600); err != nil {
		t.Fatal(err)
	}
	// 目标路径带图片扩展名也应输出到基础路径 + 实际格式扩展名
	base := filepath.Join(dir, "thumbs", "opaque")
	ResetThumbnailState()
	path, err = EnsureSmartThumbnail(ThumbnailTask{
		Source: jpegSource, Target: base + ".webp", Size: 64, Fit: "inside", Quality: 85, FailMessage: "失败",
	})
	if err != nil {
		t.Fatalf("opaque thumbnail: %v", err)
	}
	if path != base+".jpg" {
		t.Fatalf("opaque path=%q want %q", path, base+".jpg")
	}
	jpgData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(jpgData, []byte{0xff, 0xd8, 0xff}) {
		t.Fatal("opaque thumbnail should be JPEG")
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(jpgData))
	if err != nil || cfg.Width != 64 || cfg.Height != 42 {
		t.Fatalf("jpg thumb dims=%+v err=%v", cfg, err)
	}

	// 已有任一缓存文件时直接返回，不再读源图
	existingBase := filepath.Join(dir, "existing")
	cached := existingBase + ".jpg"
	if err := os.WriteFile(cached, []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetThumbnailState()
	got, err := EnsureSmartThumbnail(ThumbnailTask{
		Source: filepath.Join(dir, "missing-source.png"), Target: existingBase, FailMessage: "失败",
	})
	if err != nil || got != cached {
		t.Fatalf("existing cache got=%q err=%v", got, err)
	}

	// 超长宽比按 OversizeMessage 报错
	tall := image.NewRGBA(image.Rect(0, 0, 1, 200))
	for y := 0; y < 200; y++ {
		tall.SetRGBA(0, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	}
	var tallBuf bytes.Buffer
	if err := png.Encode(&tallBuf, tall); err != nil {
		t.Fatal(err)
	}
	tallSource := filepath.Join(dir, "tall.png")
	if err := os.WriteFile(tallSource, tallBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetThumbnailState()
	_, err = EnsureSmartThumbnail(ThumbnailTask{
		Source: tallSource, Target: filepath.Join(dir, "thumbs", "tall"), Size: 64,
		FailMessage: "无法生成缩略图", OversizeMessage: "图片尺寸过大，无法生成缩略图",
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Detail != "图片尺寸过大，无法生成缩略图" {
		t.Fatalf("tall err=%v", err)
	}

	// 非图片按 FailMessage 报错
	badSource := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(badSource, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetThumbnailState()
	_, err = EnsureSmartThumbnail(ThumbnailTask{
		Source: badSource, Target: filepath.Join(dir, "thumbs", "bad"), FailMessage: "无法生成缩略图",
	})
	ae = nil
	if !errors.As(err, &ae) || ae.Detail != "无法生成缩略图" {
		t.Fatalf("bad err=%v", err)
	}
}

func TestEnsureThumbnailAvatarBehaviorStillPNG(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "avatar.jpg")
	if err := os.WriteFile(source, smartTestOpaqueJPEG(t, 40, 40), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "avatar.png")
	ResetThumbnailState()
	if err := EnsureThumbnail(ThumbnailTask{
		Source: source, Target: target, Size: 32, Fit: "cover", Quality: 85, FailMessage: "无法生成头像缩略图",
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatal("EnsureThumbnail must keep PNG output")
	}
}
