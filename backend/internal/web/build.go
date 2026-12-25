package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// WebBuild 描述当前前端 index.html 构建。
type WebBuild struct {
	ID      string
	HTML    string
	MtimeMs int64
	Size    int64
}

type buildCacheEntry struct {
	build *WebBuild
}

var (
	buildCacheMu sync.Mutex
	buildCache   = map[string]*buildCacheEntry{}
)

func buildCacheKey(publicDir string) string {
	if publicDir == "" {
		return "\x00embedded"
	}
	return filepath.Clean(publicDir)
}

func embeddedPublicFS() fs.FS {
	sub, err := fs.Sub(embedded, "public")
	if err != nil {
		return embedded
	}
	return sub
}

func loadBuild(publicDir string) *WebBuild {
	if publicDir == "" {
		data, err := fs.ReadFile(embeddedPublicFS(), "index.html")
		if err != nil {
			buildCacheMu.Lock()
			delete(buildCache, buildCacheKey(publicDir))
			buildCacheMu.Unlock()
			return nil
		}
		info, _ := fs.Stat(embeddedPublicFS(), "index.html")
		size := int64(len(data))
		mtime := int64(0)
		if info != nil {
			size = info.Size()
			mtime = info.ModTime().UnixMilli()
		}
		sum := sha256.Sum256(data)
		build := &WebBuild{
			ID:      hex.EncodeToString(sum[:])[:16],
			HTML:    string(data),
			MtimeMs: mtime,
			Size:    size,
		}
		buildCacheMu.Lock()
		buildCache[buildCacheKey(publicDir)] = &buildCacheEntry{build: build}
		buildCacheMu.Unlock()
		return build
	}

	indexPath := filepath.Join(publicDir, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil || !info.Mode().IsRegular() {
		buildCacheMu.Lock()
		delete(buildCache, buildCacheKey(publicDir))
		buildCacheMu.Unlock()
		return nil
	}
	mtimeMs := info.ModTime().UnixMilli()
	size := info.Size()

	key := buildCacheKey(publicDir)
	buildCacheMu.Lock()
	if entry := buildCache[key]; entry != nil && entry.build != nil &&
		entry.build.MtimeMs == mtimeMs && entry.build.Size == size {
		build := entry.build
		buildCacheMu.Unlock()
		return build
	}
	buildCacheMu.Unlock()

	data, err := os.ReadFile(indexPath)
	if err != nil {
		buildCacheMu.Lock()
		delete(buildCache, key)
		buildCacheMu.Unlock()
		return nil
	}
	sum := sha256.Sum256(data)
	build := &WebBuild{
		ID:      hex.EncodeToString(sum[:])[:16],
		HTML:    string(data),
		MtimeMs: mtimeMs,
		Size:    size,
	}
	buildCacheMu.Lock()
	buildCache[key] = &buildCacheEntry{build: build}
	buildCacheMu.Unlock()
	return build
}

// CurrentWebBuild 读取当前前端构建；文件未变化时复用缓存，变化后立即重读。
func CurrentWebBuild(publicDir string) *WebBuild {
	return loadBuild(publicDir)
}

// WatchWebBuild 轮询检测前端构建变化并在 ID 变化时回调，返回停止函数。
func WatchWebBuild(publicDir string, onChange func(WebBuild), interval time.Duration) func() {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	lastID := ""
	if build := loadBuild(publicDir); build != nil {
		lastID = build.ID
	}
	stopCh := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				build := loadBuild(publicDir)
				if build == nil || build.ID == lastID {
					continue
				}
				lastID = build.ID
				if onChange != nil {
					onChange(*build)
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(stopCh) })
	}
}
