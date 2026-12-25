package config

import (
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
	updated, err := store.Update(func(c *FileConfig) {
		c.AllowRegister = true
		c.Runtime.LogLevel = "debug"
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
