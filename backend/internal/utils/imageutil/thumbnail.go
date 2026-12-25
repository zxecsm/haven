package imageutil

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

const (
	// MaxInputPixels 输入像素总量上限，用于拦截解压炸弹。
	MaxInputPixels = 80_000_000
	// MaxEdge 单边像素上限。
	MaxEdge = 32_768
	// MaxAspectRatio 长宽比上限。
	MaxAspectRatio = 50
	// MaxConcurrency 同时解码的缩略图任务上限。
	MaxConcurrency = 2
	failureTTLMs   = 60_000
	maxFailures    = 2000
)

// ThumbnailTask 是缩略图生成任务。
type ThumbnailTask struct {
	Source          string
	Target          string
	Size            int
	Fit             string // cover | inside
	Quality         int
	FailMessage     string
	OversizeMessage string
}

var (
	inflightMu sync.Mutex
	inflight   = map[string]*inflightEntry{}
	failMu     sync.Mutex
	failures   = map[string]int64{}
	sem        = make(chan struct{}, MaxConcurrency)
)

type inflightEntry struct {
	done chan struct{}
	err  error
}

func rememberFailure(target string, now int64) {
	failMu.Lock()
	defer failMu.Unlock()
	for k, exp := range failures {
		if exp <= now {
			delete(failures, k)
		}
	}
	if len(failures) >= maxFailures {
		var oldestKey string
		oldest := int64(1<<62 - 1)
		for k, exp := range failures {
			if exp < oldest {
				oldest = exp
				oldestKey = k
			}
		}
		if oldestKey != "" {
			delete(failures, oldestKey)
		}
	}
	failures[target] = now + failureTTLMs
}

// ResetThumbnailState 清空负缓存（测试用）。
func ResetThumbnailState() {
	failMu.Lock()
	failures = map[string]int64{}
	failMu.Unlock()
}

// EnsureThumbnail 生成缩略图（如不存在）：single-flight、有界并发、失败负缓存。
func EnsureThumbnail(task ThumbnailTask) error {
	if task.Size <= 0 {
		task.Size = 128
	}
	if task.Fit == "" {
		task.Fit = "cover"
	}
	if task.FailMessage == "" {
		task.FailMessage = "无法生成缩略图"
	}
	if _, err := os.Stat(task.Target); err == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	failMu.Lock()
	if exp, ok := failures[task.Target]; ok {
		if exp > now {
			failMu.Unlock()
			return apperr.BadRequest(task.FailMessage)
		}
		delete(failures, task.Target)
	}
	failMu.Unlock()

	inflightMu.Lock()
	if entry, ok := inflight[task.Target]; ok {
		inflightMu.Unlock()
		<-entry.done
		return entry.err
	}
	entry := &inflightEntry{done: make(chan struct{})}
	inflight[task.Target] = entry
	inflightMu.Unlock()

	err := runThumbnail(task)
	if err != nil {
		message := task.FailMessage
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Detail != "" {
			message = ae.Detail
		}
		err = apperr.BadRequest(message)
		rememberFailure(task.Target, time.Now().UnixMilli())
	}
	entry.err = err
	close(entry.done)
	inflightMu.Lock()
	delete(inflight, task.Target)
	inflightMu.Unlock()
	return err
}

func runThumbnail(task ThumbnailTask) error {
	sem <- struct{}{}
	defer func() { <-sem }()
	if _, err := os.Stat(task.Target); err == nil {
		return nil
	}
	data, err := os.ReadFile(task.Source)
	if err != nil {
		return errors.New("read source")
	}
	oversize := task.OversizeMessage
	if oversize == "" {
		oversize = task.FailMessage
	}
	sniffed := Sniff(data)
	if sniffed == nil {
		return errors.New("unrecognized")
	}
	format, ok := FormatFromSniff(sniffed)
	if !ok || format.Ext == "avif" || format.Ext == "ico" || format.Ext == "svg" {
		return errors.New("unsupported")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return errors.New("decode config")
	}
	w, h := cfg.Width, cfg.Height
	if w*h > MaxInputPixels || w > MaxEdge || h > MaxEdge {
		return apperr.BadRequest(oversize)
	}
	if max(w, h) > 0 && max(w, h)/min(w, h) > MaxAspectRatio {
		return apperr.BadRequest(oversize)
	}
	orientation := 0
	if format.Ext == "jpg" {
		orientation = jpegOrientation(data)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return errors.New("decode")
	}
	if orientation >= 2 && orientation <= 8 {
		img = applyOrientation(img, orientation)
	}
	thumb := resizeThumb(img, task.Size, task.Fit)

	if err := os.MkdirAll(filepath.Dir(task.Target), 0o700); err != nil {
		return err
	}
	temp := fmt.Sprintf("%s/.%s-%d.tmp", filepath.Dir(task.Target), filepath.Base(task.Target), time.Now().UnixNano())
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	encErr := png.Encode(f, thumb)
	closeErr := f.Close()
	if encErr != nil || closeErr != nil {
		_ = os.Remove(temp)
		return errors.New("encode")
	}
	if err := os.Rename(temp, task.Target); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func resizeThumb(src image.Image, size int, fit string) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var crop image.Image = src
	cropW, cropH := w, h
	if fit == "cover" {
		side := min(w, h)
		offX := (w - side) / 2
		offY := (h - side) / 2
		crop = cropSub(src, b.Min.X+offX, b.Min.Y+offY, side, side)
		cropW, cropH = side, side
	}
	dstW, dstH := size, size
	if fit == "inside" {
		if w <= size && h <= size {
			dstW, dstH = w, h
		} else if w >= h {
			dstW = size
			dstH = max(1, h*size/w)
		} else {
			dstH = size
			dstW = max(1, w*size/h)
		}
	} else if cropW != cropH {
		dstW, dstH = size, size
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), crop, image.Rect(0, 0, cropW, cropH), xdraw.Over, nil)
	return dst
}

type subImage struct {
	src  image.Image
	rect image.Rectangle
}

func cropSub(src image.Image, x, y, w, h int) image.Image {
	return &subImage{src: src, rect: image.Rect(x, y, x+w, y+h)}
}

func (s *subImage) ColorModel() color.Model { return s.src.ColorModel() }
func (s *subImage) Bounds() image.Rectangle { return s.rect }
func (s *subImage) At(x, y int) color.Color { return s.src.At(x, y) }
func (s *subImage) Opaque() bool {
	if o, ok := s.src.(interface{ Opaque() bool }); ok {
		if !o.Opaque() {
			return false
		}
	}
	for yy := s.rect.Min.Y; yy < s.rect.Max.Y; yy++ {
		for xx := s.rect.Min.X; xx < s.rect.Max.X; xx++ {
			if _, _, _, a := s.src.At(xx, yy).RGBA(); a != 0xffff {
				return false
			}
		}
	}
	return true
}

func applyOrientation(src image.Image, orientation int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dstW, dstH := w, h
	if orientation >= 5 && orientation <= 8 {
		dstW, dstH = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for dy := 0; dy < dstH; dy++ {
		for dx := 0; dx < dstW; dx++ {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-dx, dy
			case 3:
				sx, sy = w-1-dx, h-1-dy
			case 4:
				sx, sy = dx, h-1-dy
			case 5:
				sx, sy = dy, dx
			case 6:
				sx, sy = dy, h-1-dx
			case 7:
				sx, sy = w-1-dy, h-1-dx
			case 8:
				sx, sy = w-1-dy, dx
			default:
				sx, sy = dx, dy
			}
			dst.Set(dx, dy, src.At(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return dst
}
