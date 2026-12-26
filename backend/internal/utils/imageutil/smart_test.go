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

func testOrientationAPP1(orientation uint16) []byte {
	tiff := []byte{
		'I', 'I', 42, 0, 8, 0, 0, 0,
		1, 0,
		0x12, 0x01,
		3, 0,
		1, 0, 0, 0,
		byte(orientation), byte(orientation >> 8), 0, 0,
		0, 0, 0, 0,
	}
	seg := []byte{0xff, 0xe1, 0, 0, 'E', 'x', 'i', 'f', 0, 0}
	length := 2 + 6 + len(tiff)
	seg[2] = byte(length >> 8)
	seg[3] = byte(length)
	return append(seg, tiff...)
}

func TestEnsureSmartThumbnailAppliesEXIFOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			if x < 20 {
				img.SetRGBA(x, y, color.RGBA{R: 220, G: 20, B: 20, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 220, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	orientedJPEG := append([]byte{0xff, 0xd8}, testOrientationAPP1(6)...)
	orientedJPEG = append(orientedJPEG, raw[2:]...)

	if got := jpegOrientationFromReader(bytes.NewReader(orientedJPEG)); got != 6 {
		t.Fatalf("stream orientation=%d want 6", got)
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "rotated.jpg")
	if err := os.WriteFile(source, orientedJPEG, 0o600); err != nil {
		t.Fatal(err)
	}
	ResetThumbnailState()
	path, err := EnsureSmartThumbnail(ThumbnailTask{
		Source: source, Target: filepath.Join(dir, "thumbs", "rotated"), Size: 20, Fit: "inside", Quality: 85, FailMessage: "失败",
	})
	if err != nil {
		t.Fatalf("oriented thumbnail: %v", err)
	}
	out, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	thumb, _, err := image.Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	if b := thumb.Bounds(); b.Dx() != 10 || b.Dy() != 20 {
		t.Fatalf("oriented thumb dims=%dx%d want 10x20", b.Dx(), b.Dy())
	}
	topR, topG, topB, _ := thumb.At(5, 2).RGBA()
	if topR>>8 < 150 || topB>>8 > 100 || topG>>8 > 100 {
		t.Fatalf("top should be red, got r=%d g=%d b=%d", topR>>8, topG>>8, topB>>8)
	}
	bottomR, bottomG, bottomB, _ := thumb.At(5, 17).RGBA()
	if bottomB>>8 < 150 || bottomR>>8 > 100 || bottomG>>8 > 100 {
		t.Fatalf("bottom should be blue, got r=%d g=%d b=%d", bottomR>>8, bottomG>>8, bottomB>>8)
	}
}

func TestResizeThumbOrientationMatchesRotateFirst(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 40, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 40; x++ {
			src.SetRGBA(x, y, color.RGBA{
				R: uint8(x * 6),
				G: uint8(y * 10),
				B: uint8((x + y) * 3),
				A: 255,
			})
		}
	}
	for orientation := 2; orientation <= 8; orientation++ {
		for _, fit := range []string{"inside", "cover"} {
			got := resizeThumb(src, 16, fit, orientation)
			want := resizeThumb(applyOrientation(src, orientation), 16, fit, 0)
			if got.Bounds() != want.Bounds() {
				t.Fatalf("orientation=%d fit=%s bounds=%v want %v", orientation, fit, got.Bounds(), want.Bounds())
			}
			b := got.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					r1, g1, b1, _ := got.At(x, y).RGBA()
					r2, g2, b2, _ := want.At(x, y).RGBA()
					diff := func(a, c uint32) int {
						d := int(a>>8) - int(c>>8)
						if d < 0 {
							return -d
						}
						return d
					}
					if diff(r1, r2) > 24 || diff(g1, g2) > 24 || diff(b1, b2) > 24 {
						t.Fatalf("orientation=%d fit=%s pixel(%d,%d) got=(%d,%d,%d) want=(%d,%d,%d)",
							orientation, fit, x, y, r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8)
					}
				}
			}
		}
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
