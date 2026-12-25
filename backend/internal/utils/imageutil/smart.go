package imageutil

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

type smartInflightEntry struct {
	done chan struct{}
	path string
	err  error
}

var (
	smartInflightMu sync.Mutex
	smartInflight   = map[string]*smartInflightEntry{}
)

func smartThumbnailBase(target string) string {
	ext := filepath.Ext(target)
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp":
		return strings.TrimSuffix(target, ext)
	}
	return target
}

func existingSmartThumbnail(base string) (string, bool) {
	for _, ext := range []string{".png", ".jpg"} {
		candidate := base + ext
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

func imageHasAlpha(img image.Image) bool {
	if opaque, ok := img.(interface{ Opaque() bool }); ok {
		return !opaque.Opaque()
	}
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0xffff {
				return true
			}
		}
	}
	return false
}

// EnsureSmartThumbnail 生成缩略图：原图含透明通道输出 PNG，否则输出 JPEG（质量 85）。
// Task.Target 为目标基础路径（可带或不带图片扩展名）；函数按内容决定输出 .png 或 .jpg，
// 已存在任一缓存文件直接返回对应路径；返回实际输出路径。保留 EXIF 方向、尺寸/像素/长宽比限制、
// single-flight、并发信号量、失败负缓存（沿用现有 imageutil 逻辑/常量；错误按 Task.FailMessage/OversizeMessage）。
func EnsureSmartThumbnail(task ThumbnailTask) (string, error) {
	if task.Size <= 0 {
		task.Size = 128
	}
	if task.Fit == "" {
		task.Fit = "cover"
	}
	if task.FailMessage == "" {
		task.FailMessage = "无法生成缩略图"
	}
	base := smartThumbnailBase(task.Target)
	if path, ok := existingSmartThumbnail(base); ok {
		return path, nil
	}
	key := "smart:" + base
	now := time.Now().UnixMilli()
	failMu.Lock()
	if exp, ok := failures[key]; ok {
		if exp > now {
			failMu.Unlock()
			return "", apperr.BadRequest(task.FailMessage)
		}
		delete(failures, key)
	}
	failMu.Unlock()

	smartInflightMu.Lock()
	if entry, ok := smartInflight[key]; ok {
		smartInflightMu.Unlock()
		<-entry.done
		return entry.path, entry.err
	}
	entry := &smartInflightEntry{done: make(chan struct{})}
	smartInflight[key] = entry
	smartInflightMu.Unlock()

	path, err := runSmartThumbnail(task, base)
	if err != nil {
		message := task.FailMessage
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Detail != "" {
			message = ae.Detail
		}
		err = apperr.BadRequest(message)
		rememberFailure(key, time.Now().UnixMilli())
	}
	entry.path = path
	entry.err = err
	close(entry.done)
	smartInflightMu.Lock()
	delete(smartInflight, key)
	smartInflightMu.Unlock()
	return path, err
}

func runSmartThumbnail(task ThumbnailTask, base string) (string, error) {
	sem <- struct{}{}
	defer func() { <-sem }()
	if path, ok := existingSmartThumbnail(base); ok {
		return path, nil
	}
	data, err := os.ReadFile(task.Source)
	if err != nil {
		return "", errors.New("read source")
	}
	oversize := task.OversizeMessage
	if oversize == "" {
		oversize = task.FailMessage
	}
	sniffed := Sniff(data)
	if sniffed == nil {
		return "", errors.New("unrecognized")
	}
	format, ok := FormatFromSniff(sniffed)
	if !ok || format.Ext == "avif" || format.Ext == "ico" || format.Ext == "svg" {
		return "", errors.New("unsupported")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", errors.New("decode config")
	}
	w, h := cfg.Width, cfg.Height
	if w*h > MaxInputPixels || w > MaxEdge || h > MaxEdge {
		return "", apperr.BadRequest(oversize)
	}
	if max(w, h) > 0 && max(w, h)/min(w, h) > MaxAspectRatio {
		return "", apperr.BadRequest(oversize)
	}
	orientation := 0
	if format.Ext == "jpg" {
		orientation = jpegOrientation(data)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("decode")
	}
	transparent := imageHasAlpha(img)
	if orientation >= 2 && orientation <= 8 {
		img = applyOrientation(img, orientation)
	}
	thumb := resizeThumb(img, task.Size, task.Fit)

	ext := ".jpg"
	if transparent {
		ext = ".png"
	}
	output := base + ext
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		return "", err
	}
	temp := fmt.Sprintf("%s/.%s-%d.tmp", filepath.Dir(output), filepath.Base(output), time.Now().UnixNano())
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	var encErr error
	if transparent {
		encErr = png.Encode(f, thumb)
	} else {
		quality := task.Quality
		if quality <= 0 {
			quality = 85
		}
		encErr = jpeg.Encode(f, thumb, &jpeg.Options{Quality: quality})
	}
	closeErr := f.Close()
	if encErr != nil || closeErr != nil {
		_ = os.Remove(temp)
		return "", errors.New("encode")
	}
	if err := os.Rename(temp, output); err != nil {
		if removeErr := os.Remove(output); removeErr == nil {
			if retryErr := os.Rename(temp, output); retryErr == nil {
				return output, nil
			}
		}
		_ = os.Remove(temp)
		return "", err
	}
	return output, nil
}
