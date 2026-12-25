package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPathsConvergeUnderHiddenDir(t *testing.T) {
	root := t.TempDir()
	p := NewPaths(root)
	if p.HiddenDir != filepath.Join(root, HiddenDirName) {
		t.Fatalf("hidden dir = %s", p.HiddenDir)
	}
	if err := p.Ensure(); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	dirs := []string{
		p.HiddenDir, p.DBDir, p.SecretsDir, p.UploadsDir, p.TmpDir,
		p.LibraryDir, p.BlobsDir, p.UsersDir, p.TrashDir,
		p.TrashLibraryDir, p.TrashFilesDir, p.CacheDir, p.ThumbnailsDir, p.LogsDir,
	}
	files := []string{p.DBFile, p.ConfigFile, p.MasterKeyFile}
	for _, path := range append(dirs, files...) {
		rel, err := filepath.Rel(p.HiddenDir, path)
		if err != nil || rel == ".." || len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator) {
			t.Fatalf("path %s escapes hidden dir %s (rel=%s)", path, p.HiddenDir, rel)
		}
	}
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("directory %s not created: %v", dir, err)
		}
	}
}

func TestConfigStoreRoundTrip(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := Env{LogLevel: "info", CookieSecure: "auto", TrustProxy: "off", AllowRestart: false}
	store, err := NewStore(paths, env)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if store.Get().AllowRegister {
		t.Fatal("allowRegister should default false")
	}
	updated, err := store.Update(func(c *FileConfig) error {
		c.AllowRegister = true
		c.Runtime.LogLevel = "debug"
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !updated.AllowRegister || updated.Runtime.LogLevel != "debug" {
		t.Fatalf("unexpected update: %+v", updated)
	}
	reloaded, err := NewStore(paths, env)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !reloaded.Get().AllowRegister || reloaded.Get().Runtime.LogLevel != "debug" {
		t.Fatalf("config not persisted: %+v", reloaded.Get())
	}
}

func TestConfigUnknownFieldDroppedAndPersisted(t *testing.T) {
	root := t.TempDir()
	paths := NewPaths(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	raw := `{"limits":{"music":{"playlistTracks":1234,"queue":777}}}`
	if err := os.WriteFile(paths.ConfigFile, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{LogLevel: "info", CookieSecure: "auto", TrustProxy: "off"}
	store, err := NewStore(paths, env)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	cfg := store.Get()
	if cfg.Limits.Music.PlaylistTracks != 1234 {
		t.Fatalf("playlistTracks = %d, want 1234", cfg.Limits.Music.PlaylistTracks)
	}
	if cfg.Limits.Music.Tracks != 10000 || cfg.Limits.Music.Playlists != 500 {
		t.Fatalf("defaults not preserved in nested object: %+v", cfg.Limits.Music)
	}
	saved := map[string]any{}
	data, err := os.ReadFile(paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	music := saved["limits"].(map[string]any)["music"].(map[string]any)
	if _, exists := music["queue"]; exists {
		t.Fatal("unknown field queue was not stripped from saved config")
	}
	if music["playlistTracks"].(float64) != 1234 {
		t.Fatalf("saved playlistTracks = %v", music["playlistTracks"])
	}
}

func TestConfigDefaultsAndValidation(t *testing.T) {
	root := t.TempDir()
	paths := NewPaths(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := Env{LogLevel: "debug", CookieSecure: "auto", TrustProxy: "off"}
	store, err := NewStore(paths, env)
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	if cfg.AllowRegister || cfg.Files.AllowConfigDir {
		t.Fatal("register/config dir should default false")
	}
	if cfg.Uploads.Avatar != 5*MB || cfg.Uploads.FileManager != 10*GB || cfg.Uploads.MusicVideo != 200*MB {
		t.Fatalf("unexpected upload defaults: %+v", cfg.Uploads)
	}
	if cfg.Sessions.TTLDays != 7 || cfg.Sessions.MaxPerUser != 100 || cfg.Sessions.MaxLifetimeDays != 60 {
		t.Fatalf("unexpected session defaults: %+v", cfg.Sessions)
	}
	if cfg.Security.LoginWindowMinutes != 30 || cfg.Security.LoginMaxAttempts != 30 {
		t.Fatalf("unexpected security defaults: %+v", cfg.Security)
	}
	if cfg.Logs.RetentionDays != 14 || cfg.Logs.MaxFileMb != 10 {
		t.Fatalf("unexpected log defaults: %+v", cfg.Logs)
	}
	if cfg.Limits.Bulk != 5000 || cfg.Limits.PageSize != 200 {
		t.Fatalf("unexpected limit defaults: %+v", cfg.Limits)
	}
	if cfg.RateLimits.APIPerMinute != 600 || cfg.RateLimits.AuthPasswordlessPerMinute != 20 {
		t.Fatalf("unexpected rate defaults: %+v", cfg.RateLimits)
	}
	if cfg.PublicAPI.RateLimitPerMinute != 60 || !cfg.PublicAPI.RandomWallpaper || !cfg.PublicAPI.Favicon {
		t.Fatalf("unexpected publicApi defaults: %+v", cfg.PublicAPI)
	}
	if cfg.SecretKeys.Current != "default" || len(cfg.SecretKeys.Keys["default"]) < 32 {
		t.Fatalf("unexpected secret keys: %+v", cfg.SecretKeys)
	}
	if cfg.Runtime.LogLevel != "debug" || cfg.Runtime.CookieSecure != "auto" || cfg.Runtime.TrustProxy != "off" {
		t.Fatalf("unexpected runtime: %+v", cfg.Runtime)
	}
	// runtime JSON 不应包含阶段 0 遗留的 allowRestart
	data, _ := os.ReadFile(paths.ConfigFile)
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	rt := raw["runtime"].(map[string]any)
	if _, exists := rt["allowRestart"]; exists {
		t.Fatal("runtime.allowRestart must not be persisted")
	}
	// 范围校验失败
	if err := os.WriteFile(paths.ConfigFile, []byte(`{"limits":{"bulk":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(paths, env); err == nil {
		t.Fatal("expected validation failure for limits.bulk=0")
	}
	// 损坏 JSON 拒绝启动且不覆盖原文件，避免丢失加密密钥
	if err := os.WriteFile(paths.ConfigFile, []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(paths, env); err == nil {
		t.Fatal("expected corrupt config json to fail")
	}
	if raw, err := os.ReadFile(paths.ConfigFile); err != nil || string(raw) != `{broken` {
		t.Fatalf("corrupt config should be kept untouched, got %q err=%v", string(raw), err)
	}
}

func TestMasterKeyPersisted(t *testing.T) {
	paths := NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	k1, err := EnsureMasterKey(paths)
	if err != nil || len(k1) != 32 {
		t.Fatalf("ensure key: %v len=%d", err, len(k1))
	}
	k2, err := EnsureMasterKey(paths)
	if err != nil || string(k1) != string(k2) {
		t.Fatalf("master key not stable: %v", err)
	}
}

func TestTrustProxyMode(t *testing.T) {
	cases := []struct {
		in   string
		hops int
		list int
	}{
		{"off", 0, 0},
		{"1", 1, 0},
		{"2", 2, 0},
		{"true", 1, 0},
		{"loopback", 0, 2},
		{"10.0.0.0/8, 192.168.1.1", 0, 2},
	}
	for _, tc := range cases {
		hops, list := TrustProxyMode(tc.in)
		if hops != tc.hops || len(list) != tc.list {
			t.Errorf("TrustProxyMode(%q) = %d,%v", tc.in, hops, list)
		}
	}
}
