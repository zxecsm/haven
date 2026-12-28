package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

const (
	faviconIconTTLMs     int64 = 7 * 24 * 3600 * 1000
	faviconMissTTLMs     int64 = 60_000
	faviconMaxIconBytes        = 512 * 1024
	faviconMaxIconFiles        = 1000
	faviconMaxMissFiles        = 1000
	faviconMaxTotalBytes int64 = 64 * 1024 * 1024
	faviconSweepInterval       = 10 * 60 * 1000
)

type faviconCacheEntry struct {
	Data []byte
	Mime string
}

type faviconSweepLimits struct {
	MaxIconFiles  int
	MaxMissFiles  int
	MaxTotalBytes int64
}

var defaultFaviconSweepLimits = faviconSweepLimits{
	MaxIconFiles:  faviconMaxIconFiles,
	MaxMissFiles:  faviconMaxMissFiles,
	MaxTotalBytes: faviconMaxTotalBytes,
}

var (
	faviconSweepMu     sync.Mutex
	faviconSweeping    bool
	faviconLastSweepAt int64
)

func faviconCacheKey(host string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(host))))
	return hex.EncodeToString(sum[:])
}

func faviconIconFile(dir, host string) string {
	return filepath.Join(dir, faviconCacheKey(host)+".img")
}

func faviconMissFile(dir, host string) string {
	return filepath.Join(dir, faviconCacheKey(host)+".miss")
}

func removeQuietly(file string) {
	_ = os.Remove(file)
}

func scheduleFaviconSweep(dir string, opts faviconCacheOptions) {
	now := time.Now().UnixMilli()
	faviconSweepMu.Lock()
	if faviconSweeping || now-faviconLastSweepAt < faviconSweepInterval {
		faviconSweepMu.Unlock()
		return
	}
	faviconLastSweepAt = now
	faviconSweeping = true
	faviconSweepMu.Unlock()
	go func() {
		_ = sweepFaviconCacheWith(dir, defaultFaviconSweepLimits, opts)
		faviconSweepMu.Lock()
		faviconSweeping = false
		faviconSweepMu.Unlock()
	}()
}

type faviconCacheFile struct {
	path  string
	kind  string
	mtime int64
	size  int64
}

type faviconCacheOptions struct {
	IconTTLMs    int64
	MissTTLMs    int64
	MaxIconBytes int64
}

func defaultFaviconCacheOptions() faviconCacheOptions {
	return faviconCacheOptions{
		IconTTLMs:    faviconIconTTLMs,
		MissTTLMs:    faviconMissTTLMs,
		MaxIconBytes: faviconMaxIconBytes,
	}
}

func (s *serverState) faviconCacheOptions() faviconCacheOptions {
	out := defaultFaviconCacheOptions()
	if s == nil || s.config == nil {
		return out
	}
	bmkCfg := s.bookmarkSettings()
	out.IconTTLMs = int64(bmkCfg.FaviconCacheDays) * 24 * 3600 * 1000
	out.MaxIconBytes = int64(bmkCfg.MaxIconKb) * 1024
	return out
}

// sweepFaviconCache 清理过期/损坏缓存，并按写入时间从旧到新淘汰到限额内。
func sweepFaviconCache(dir string, limits faviconSweepLimits) error {
	return sweepFaviconCacheWith(dir, limits, defaultFaviconCacheOptions())
}

func sweepFaviconCacheWith(dir string, limits faviconSweepLimits, opts faviconCacheOptions) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	now := time.Now().UnixMilli()
	var icons, misses, toDelete []faviconCacheFile
	for _, entry := range entries {
		name := entry.Name()
		kind := ""
		switch {
		case strings.HasSuffix(name, ".img"):
			kind = "icon"
		case strings.HasSuffix(name, ".miss"):
			kind = "miss"
		default:
			continue
		}
		info, err := entry.Info()
		if err != nil || info.IsDir() {
			continue
		}
		file := faviconCacheFile{
			path:  filepath.Join(dir, name),
			kind:  kind,
			mtime: info.ModTime().UnixMilli(),
			size:  info.Size(),
		}
		if kind == "icon" {
			invalid := file.size == 0 || file.size > opts.MaxIconBytes
			if invalid || now-file.mtime > opts.IconTTLMs {
				toDelete = append(toDelete, file)
			} else {
				icons = append(icons, file)
			}
		} else {
			if now-file.mtime > opts.MissTTLMs {
				toDelete = append(toDelete, file)
			} else {
				misses = append(misses, file)
			}
		}
	}
	sort.SliceStable(icons, func(i, j int) bool { return icons[i].mtime < icons[j].mtime })
	var iconBytes int64
	for _, item := range icons {
		iconBytes += item.size
	}
	keepIcons := len(icons)
	for i := 0; i < len(icons); i++ {
		if keepIcons <= limits.MaxIconFiles && iconBytes <= limits.MaxTotalBytes {
			break
		}
		toDelete = append(toDelete, icons[i])
		iconBytes -= icons[i].size
		keepIcons--
	}
	sort.SliceStable(misses, func(i, j int) bool { return misses[i].mtime < misses[j].mtime })
	if excess := len(misses) - limits.MaxMissFiles; excess > 0 {
		for i := 0; i < excess; i++ {
			toDelete = append(toDelete, misses[i])
		}
	}
	for _, item := range toDelete {
		removeQuietly(item.path)
	}
	return nil
}

func readFaviconCache(dir, host string) *faviconCacheEntry {
	return readFaviconCacheWith(dir, host, defaultFaviconCacheOptions())
}

func readFaviconCacheWith(dir, host string, opts faviconCacheOptions) *faviconCacheEntry {
	file := faviconIconFile(dir, host)
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return nil
	}
	now := time.Now().UnixMilli()
	expired := now-info.ModTime().UnixMilli() > opts.IconTTLMs
	invalidSize := info.Size() <= 0 || info.Size() > opts.MaxIconBytes
	if expired || invalidSize {
		removeQuietly(file)
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		removeQuietly(file)
		return nil
	}
	sniffed := imageutil.Sniff(data)
	if sniffed == nil || sniffed.Mime == "image/svg+xml" {
		removeQuietly(file)
		return nil
	}
	return &faviconCacheEntry{Data: data, Mime: sniffed.Mime}
}

func writeFaviconCache(dir, host string, data []byte) error {
	return writeFaviconCacheWith(dir, host, data, defaultFaviconCacheOptions())
}

func writeFaviconCacheWith(dir, host string, data []byte, opts faviconCacheOptions) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	temp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(suffix[:]))
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		removeQuietly(temp)
		return err
	}
	if err := os.Rename(temp, faviconIconFile(dir, host)); err != nil {
		removeQuietly(temp)
		return err
	}
	removeQuietly(faviconMissFile(dir, host))
	scheduleFaviconSweep(dir, opts)
	return nil
}

func isFaviconMissRecent(dir, host string) bool {
	return isFaviconMissRecentWith(dir, host, defaultFaviconCacheOptions())
}

func isFaviconMissRecentWith(dir, host string, opts faviconCacheOptions) bool {
	file := faviconMissFile(dir, host)
	info, err := os.Stat(file)
	if err != nil {
		return false
	}
	if time.Now().UnixMilli()-info.ModTime().UnixMilli() < opts.MissTTLMs {
		return true
	}
	removeQuietly(file)
	return false
}

func rememberFaviconMiss(dir, host string) error {
	return rememberFaviconMissWith(dir, host, defaultFaviconCacheOptions())
}

func rememberFaviconMissWith(dir, host string, opts faviconCacheOptions) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(faviconMissFile(dir, host), nil, 0o600); err != nil {
		return err
	}
	scheduleFaviconSweep(dir, opts)
	return nil
}
