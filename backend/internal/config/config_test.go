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
		p.HiddenDir, p.DBDir, p.UploadsDir, p.TmpDir,
		p.LibraryDir, p.BlobsDir, p.UsersDir, p.TrashDir,
		p.TrashLibraryDir, p.TrashFilesDir, p.FileDraftsDir, p.FileRevisionsDir, p.CacheDir, p.ThumbnailsDir, p.LogsDir,
	}
	files := []string{p.DBFile, p.ConfigFile}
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
	if cfg.Sessions.TTLDays != 7 || cfg.Sessions.MaxPerUser != 100 || cfg.Sessions.MaxLifetimeDays != 60 || cfg.Sessions.TokenMaxPerUser != 50 {
		t.Fatalf("unexpected session defaults: %+v", cfg.Sessions)
	}
	if cfg.Security.LoginWindowMinutes != 30 || cfg.Security.LoginMaxAttempts != 30 ||
		!cfg.Security.LoginCaptchaEnabled || cfg.Security.LoginCaptchaThreshold != 5 ||
		cfg.Security.LoginCaptchaWindowMinutes != 15 || cfg.Security.LoginCaptchaDurationMinutes != 30 {
		t.Fatalf("unexpected security defaults: %+v", cfg.Security)
	}
	if cfg.Logs.RetentionDays != 14 || cfg.Logs.MaxFileMb != 10 {
		t.Fatalf("unexpected log defaults: %+v", cfg.Logs)
	}
	if cfg.Limits.Bulk != 5000 || cfg.Limits.PageSize != 200 {
		t.Fatalf("unexpected limit defaults: %+v", cfg.Limits)
	}
	if cfg.RateLimits.APIPerMinute != 600 || cfg.RateLimits.AuthPasswordlessPerMinute != 20 || cfg.RateLimits.AuthCaptchaPerMinute != 30 {
		t.Fatalf("unexpected rate defaults: %+v", cfg.RateLimits)
	}
	if cfg.Uploads.MaxFileSize != 10*GB || cfg.Uploads.ChunkMinSize != 4*MB || cfg.Uploads.ChunkMaxSize != 50*MB {
		t.Fatalf("unexpected upload transfer defaults: %+v", cfg.Uploads)
	}
	if cfg.Uploads.MaxSessionsPerUser != 20 || cfg.Uploads.MaxStagingBytesPerUser != 20*GB || cfg.Uploads.MaxStagingBytesTotal != 100*GB || cfg.Uploads.MinFreeDiskBytes != 5*GB || cfg.Uploads.MaxSessionLifetimeHours != 24 {
		t.Fatalf("unexpected upload staging defaults: %+v", cfg.Uploads)
	}
	if cfg.Files.RevisionMaxCount != 20 || cfg.Files.RevisionMaxFileMb != 100 || cfg.Files.RevisionMaxUserMb != 500 {
		t.Fatalf("unexpected file revision defaults: %+v", cfg.Files)
	}
	if cfg.Limits.Files.UnzipMaxFiles != 20000 || cfg.Limits.Files.UnzipMaxGb != 20 || cfg.Limits.Files.UnzipMaxRatio != 200 {
		t.Fatalf("unexpected unzip defaults: %+v", cfg.Limits.Files)
	}
	if cfg.Retention.LibraryTrashDays != 7 || cfg.Retention.FileTrashOrphanDays != 7 || cfg.Retention.DraftOrphanGraceMinutes != 60 || cfg.Retention.StaleUploadDays != 7 || cfg.Retention.RevokedShareDays != 30 {
		t.Fatalf("unexpected retention defaults: %+v", cfg.Retention)
	}
	if cfg.Bookmarks.MetadataTimeoutMs != 9000 || cfg.Bookmarks.IconTimeoutMs != 6000 || cfg.Bookmarks.MaxPageKb != 1024 || cfg.Bookmarks.MaxIconKb != 512 || cfg.Bookmarks.IconCacheSuccessMinutes != 30 || cfg.Bookmarks.IconCacheFailureMinutes != 60 || cfg.Bookmarks.FaviconCacheDays != 7 {
		t.Fatalf("unexpected bookmark defaults: %+v", cfg.Bookmarks)
	}
	if cfg.Chat.FriendRequestTtlDays != 30 || cfg.Chat.FriendRequestRetentionDays != 90 || cfg.Chat.NudgeCooldownSeconds != 30 || cfg.Chat.PresenceOfflineDelaySeconds != 15 {
		t.Fatalf("unexpected chat defaults: %+v", cfg.Chat)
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

func TestConfigNewDynamicGroupsValidation(t *testing.T) {
	cfg := DefaultFileConfig(Env{LogLevel: "info", CookieSecure: "auto", TrustProxy: "off"})
	valid := cfg
	valid.Uploads.MaxFileSize = 2 * GB
	valid.Uploads.ChunkMinSize = 8 * MB
	valid.Uploads.ChunkMaxSize = 16 * MB
	valid.Files.RevisionMaxCount = 5
	valid.Files.RevisionMaxFileMb = 50
	valid.Files.RevisionMaxUserMb = 100
	valid.Limits.Files.UnzipMaxFiles = 100
	valid.Limits.Files.UnzipMaxGb = 1
	valid.Limits.Files.UnzipMaxRatio = 10
	valid.Retention.LibraryTrashDays = 30
	valid.Bookmarks.MaxPageKb = 2048
	valid.Chat.NudgeCooldownSeconds = 5
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid config: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*FileConfig)
	}{
		{"chunk max below min", func(c *FileConfig) { c.Uploads.ChunkMaxSize = c.Uploads.ChunkMinSize - 1 }},
		{"chunk min too small", func(c *FileConfig) { c.Uploads.ChunkMinSize = 1 }},
		{"max file too large", func(c *FileConfig) { c.Uploads.MaxFileSize = 101 * GB }},
		{"music video too large", func(c *FileConfig) { c.Uploads.MusicVideo = 100*GB + 1 }},
		{"music video not positive", func(c *FileConfig) { c.Uploads.MusicVideo = 0 }},
		{"max file below chunk max", func(c *FileConfig) { c.Uploads.MaxFileSize = c.Uploads.ChunkMaxSize - 1 }},
		{"upload sessions zero", func(c *FileConfig) { c.Uploads.MaxSessionsPerUser = 0 }},
		{"upload user staging too small", func(c *FileConfig) { c.Uploads.MaxStagingBytesPerUser = 1 }},
		{"upload total staging below user", func(c *FileConfig) { c.Uploads.MaxStagingBytesTotal = c.Uploads.MaxStagingBytesPerUser - 1 }},
		{"upload min free disk negative", func(c *FileConfig) { c.Uploads.MinFreeDiskBytes = -1 }},
		{"upload lifetime zero", func(c *FileConfig) { c.Uploads.MaxSessionLifetimeHours = 0 }},
		{"revision user below file", func(c *FileConfig) { c.Files.RevisionMaxUserMb = c.Files.RevisionMaxFileMb - 1 }},
		{"unzip ratio zero", func(c *FileConfig) { c.Limits.Files.UnzipMaxRatio = 0 }},
		{"retention zero", func(c *FileConfig) { c.Retention.StaleUploadDays = 0 }},
		{"bookmark timeout low", func(c *FileConfig) { c.Bookmarks.MetadataTimeoutMs = 100 }},
		{"chat ttl zero", func(c *FileConfig) { c.Chat.FriendRequestTtlDays = 0 }},
		{"chat retention below ttl", func(c *FileConfig) { c.Chat.FriendRequestRetentionDays = c.Chat.FriendRequestTtlDays - 1 }},
		{"captcha threshold zero", func(c *FileConfig) { c.Security.LoginCaptchaThreshold = 0 }},
		{"captcha window too large", func(c *FileConfig) { c.Security.LoginCaptchaWindowMinutes = 1441 }},
		{"captcha duration zero", func(c *FileConfig) { c.Security.LoginCaptchaDurationMinutes = 0 }},
		{"captcha rate zero", func(c *FileConfig) { c.RateLimits.AuthCaptchaPerMinute = 0 }},
	}
	for _, tc := range cases {
		next := valid
		tc.mutate(&next)
		if err := next.Validate(); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}
}

func TestConfigTightenedQuotaLimitsClampOnLoad(t *testing.T) {
	root := t.TempDir()
	paths := NewPaths(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	raw := `{"limits":{"notes":{"folders":50000},"bookmarks":{"groups":50000},"ssh":{"hosts":90000,"groups":9000,"quickGroups":9000,"quickCommandsPerGroup":9000,"quickCommandsTotal":90000},"search":{"engines":800,"history":8000},"files":{"favorites":50000,"history":9000},"chat":{"groupMembers":9000},"tasks":{"history":9000},"music":{"playlistTracks":90000}}}`
	if err := os.WriteFile(paths.ConfigFile, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{LogLevel: "info", CookieSecure: "auto", TrustProxy: "off"}
	store, err := NewStore(paths, env)
	if err != nil {
		t.Fatalf("legacy over-limit config should clamp on load: %v", err)
	}
	cfg := store.Get()
	if cfg.Limits.Notes.Folders != 2000 || cfg.Limits.Bookmarks.Groups != 2000 {
		t.Fatalf("folders/groups not clamped: %+v", cfg.Limits)
	}
	if cfg.Limits.SSH.Hosts != 2000 || cfg.Limits.SSH.Groups != 500 || cfg.Limits.SSH.QuickGroups != 200 ||
		cfg.Limits.SSH.QuickCommandsPerGroup != 500 || cfg.Limits.SSH.QuickCommandsTotal != 5000 {
		t.Fatalf("ssh limits not clamped: %+v", cfg.Limits.SSH)
	}
	if cfg.Limits.Search.Engines != 200 || cfg.Limits.Search.History != 1000 {
		t.Fatalf("search limits not clamped: %+v", cfg.Limits.Search)
	}
	if cfg.Limits.Files.Favorites != 1000 || cfg.Limits.Files.History != 1000 {
		t.Fatalf("files limits not clamped: %+v", cfg.Limits.Files)
	}
	if cfg.Limits.Chat.GroupMembers != 1000 || cfg.Limits.Tasks.History != 1000 {
		t.Fatalf("chat/tasks limits not clamped: %+v %+v", cfg.Limits.Chat, cfg.Limits.Tasks)
	}
	if cfg.Limits.Music.PlaylistTracks != 5000 {
		t.Fatalf("music playlist tracks not clamped: %+v", cfg.Limits.Music)
	}
	// 新保存的值仍然按新上限校验
	if _, err := store.Update(func(c *FileConfig) error {
		c.Limits.Notes.Folders = 2001
		return nil
	}); err == nil {
		t.Fatal("expected validation failure for folders above new cap")
	}
}
