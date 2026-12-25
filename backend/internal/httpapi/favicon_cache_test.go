package httpapi

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFaviconCacheReadWriteMissAndSweep(t *testing.T) {
	dir := t.TempDir()
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	if err := writeFaviconCache(dir, "Example.COM", png); err != nil {
		t.Fatal(err)
	}
	entry := readFaviconCache(dir, "example.com")
	if entry == nil || entry.Mime != "image/png" || !bytes.Equal(entry.Data, png) {
		t.Fatalf("cache entry=%+v", entry)
	}
	// 成功写入会清掉旧 miss
	if err := rememberFaviconMiss(dir, "example.com"); err != nil {
		t.Fatal(err)
	}
	if !isFaviconMissRecent(dir, "example.com") {
		t.Fatal("miss should be recent")
	}
	// 过期 miss 自动清理
	missPath := faviconMissFile(dir, "example.com")
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(missPath, old, old); err != nil {
		t.Fatal(err)
	}
	if isFaviconMissRecent(dir, "example.com") {
		t.Fatal("expired miss should not be recent")
	}
	if _, err := os.Stat(missPath); !os.IsNotExist(err) {
		t.Fatal("expired miss file should be removed")
	}
	// 非图片内容按未命中处理并清理
	badPath := faviconIconFile(dir, "bad.example")
	if err := os.WriteFile(badPath, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	if readFaviconCache(dir, "bad.example") != nil {
		t.Fatal("invalid image should miss")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatal("invalid image cache should be removed")
	}
	// 过期 icon 清理
	old = time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(faviconIconFile(dir, "example.com"), old, old); err != nil {
		t.Fatal(err)
	}
	if readFaviconCache(dir, "example.com") != nil {
		t.Fatal("expired icon should miss")
	}
	// sweep 淘汰超出数量上限的旧文件
	if err := writeFaviconCache(dir, "a.example", png); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := writeFaviconCache(dir, "b.example", png); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := writeFaviconCache(dir, "c.example", png); err != nil {
		t.Fatal(err)
	}
	if err := sweepFaviconCache(dir, faviconSweepLimits{MaxIconFiles: 1, MaxMissFiles: 1, MaxTotalBytes: 1024 * 1024}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	imgCount := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".img" {
			imgCount++
		}
	}
	if imgCount != 1 {
		t.Fatalf("sweep left %d icons, want 1", imgCount)
	}
	if readFaviconCache(dir, "c.example") == nil {
		t.Fatal("newest icon should remain after sweep")
	}
}
