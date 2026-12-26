package httpapi

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesImportMediaWallpaperAndKeepOriginal(t *testing.T) {
	e := filesTestNewEnv(t)
	srcDir := filepath.Join(e.dir, "import-src")
	if err := os.MkdirAll(filepath.Join(srcDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(srcDir, "a.png")
	second := filepath.Join(srcDir, "nested", "b.png")
	if err := os.WriteFile(first, filesTestPNG(t, 32, 24, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, filesTestPNG(t, 24, 32, true), 0o644); err != nil {
		t.Fatal(err)
	}

	// recursive=false：只扫描顶层，保留原文件
	res := e.jsonReq(http.MethodPost, "/api/files/import-media", e.adminCookie, map[string]any{
		"path": "/import-src", "kind": "wallpaper", "recursive": false,
		"visibility": "private", "wallpaperType": "auto", "keepOriginal": true,
	})
	taskDone := e.waitTask(e.adminCookie, filesTestStartTask(t, res))
	if taskDone["status"] != "done" {
		t.Fatalf("import media task failed: %+v", taskDone)
	}
	result := taskDone["result"].(map[string]any)
	if result["scanned"] != float64(1) || result["imported"] != float64(1) || result["failed"] != float64(0) {
		t.Fatalf("unexpected import result: %+v", result)
	}
	if pushes := e.pushesForTopic("wallpapers"); len(pushes) != 1 {
		t.Fatalf("wallpaper import should push one library event, got %d: %+v", len(pushes), pushes)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("keepOriginal should keep source file: %v", err)
	}

	// recursive=true 且 keepOriginal=false：递归导入并删除原文件
	res = e.jsonReq(http.MethodPost, "/api/files/import-media", e.adminCookie, map[string]any{
		"path": "/import-src", "kind": "wallpaper", "recursive": true,
		"visibility": "private", "wallpaperType": "auto", "keepOriginal": false,
	})
	taskDone = e.waitTask(e.adminCookie, filesTestStartTask(t, res))
	if taskDone["status"] != "done" {
		t.Fatalf("import media move task failed: %+v", taskDone)
	}
	result = taskDone["result"].(map[string]any)
	if result["scanned"] != float64(2) || result["imported"] != float64(1) || result["duplicates"] != float64(1) || result["moved"] != float64(2) {
		t.Fatalf("unexpected recursive import result: %+v", result)
	}
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatalf("keepOriginal=false should remove source file: %v", err)
	}

	var count int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM wallpaper WHERE user_id = ? AND deleted_at IS NULL", e.adminID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("wallpaper count=%d want 2", count)
	}

	// 非法 kind / 不存在的目录
	bad := e.jsonReq(http.MethodPost, "/api/files/import-media", e.adminCookie, map[string]any{
		"path": "/import-src", "kind": "video",
	})
	if bad.code != http.StatusBadRequest {
		t.Fatalf("invalid kind status=%d %s", bad.code, bad.body)
	}
	missing := e.jsonReq(http.MethodPost, "/api/files/import-media", e.adminCookie, map[string]any{
		"path": "/not-exists", "kind": "music",
	})
	if missing.code == http.StatusAccepted {
		t.Fatalf("missing directory should fail: %d %s", missing.code, missing.body)
	}
}

func TestFilesImportMediaMusicNotifiesLibraryOnce(t *testing.T) {
	e := filesTestNewEnv(t)
	srcDir := filepath.Join(e.dir, "music-import")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		name := filepath.Join(srcDir, fmt.Sprintf("track-%d.wav", i))
		if err := os.WriteFile(name, musicTestWAV(1, uint32(i+1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res := e.jsonReq(http.MethodPost, "/api/files/import-media", e.adminCookie, map[string]any{
		"path": "/music-import", "kind": "music", "recursive": true,
		"visibility": "private", "keepOriginal": true,
	})
	taskDone := e.waitTask(e.adminCookie, filesTestStartTask(t, res))
	if taskDone["status"] != "done" {
		t.Fatalf("import media task failed: %+v", taskDone)
	}
	result := taskDone["result"].(map[string]any)
	if result["scanned"] != float64(3) || result["imported"] != float64(3) || result["failed"] != float64(0) {
		t.Fatalf("unexpected import result: %+v", result)
	}
	pushes := e.pushesForTopic("music")
	if len(pushes) != 1 {
		t.Fatalf("music import should push one library event, got %d: %+v", len(pushes), pushes)
	}
	data, _ := pushes[0].Data.(map[string]any)
	if data["type"] != "library" {
		t.Fatalf("unexpected music push data: %+v", pushes[0].Data)
	}
}
