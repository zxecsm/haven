package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	secretutil "github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

func prepareScriptDB(t *testing.T) (string, config.Paths) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HAVEN_DATA_DIR", dir)
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, paths
}

func createTestUserInPaths(t *testing.T, paths config.Paths, username, role string, superadmin bool, status string) {
	t.Helper()
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	hash, err := password.Hash("script-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	row, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: username, DisplayName: username, PasswordHash: hash,
		Role: role, IsSuperadmin: superadmin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if status != "" && status != "active" {
		if _, err := database.Users.SetStatus(context.Background(), row.ID, status); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScriptSetSuperadminSubcommand(t *testing.T) {
	_, paths := prepareScriptDB(t)
	createTestUserInPaths(t, paths, "alice", "member", false, "active")
	createTestUserInPaths(t, paths, "bob", "member", false, "active")
	createTestUserInPaths(t, paths, "disabled_user", "member", false, "disabled")

	if code := runSetSuperadmin([]string{}); code != 1 {
		t.Fatalf("missing username code=%d", code)
	}
	if code := runSetSuperadmin([]string{"--help"}); code != 0 {
		t.Fatalf("help code=%d", code)
	}
	if code := runSetSuperadmin([]string{"nobody"}); code != 1 {
		t.Fatalf("missing user code=%d", code)
	}
	if code := runSetSuperadmin([]string{"disabled_user"}); code != 1 {
		t.Fatalf("disabled user code=%d", code)
	}
	if code := runSetSuperadmin([]string{"alice"}); code != 0 {
		t.Fatalf("set superadmin code=%d", code)
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := database.Users.FindByUsername(context.Background(), "alice")
	if err != nil || alice == nil {
		t.Fatalf("find alice=%v err=%v", alice, err)
	}
	if alice.IsSuperadmin != 1 || alice.Role != "admin" {
		t.Fatalf("alice not superadmin: %+v", alice)
	}
	_ = database.Close()
	// 已经是超级管理员
	if code := runSetSuperadmin([]string{"alice"}); code != 0 {
		t.Fatalf("already superadmin code=%d", code)
	}
	// 不允许转移
	if code := runSetSuperadmin([]string{"bob"}); code != 1 {
		t.Fatalf("transfer superadmin code=%d", code)
	}
}

func TestScriptResetTwoFactorSubcommand(t *testing.T) {
	_, paths := prepareScriptDB(t)
	createTestUserInPaths(t, paths, "alice", "member", false, "active")
	createTestUserInPaths(t, paths, "bob", "member", false, "active")

	if code := runResetTwoFactor([]string{}); code != 1 {
		t.Fatalf("missing username code=%d", code)
	}
	if code := runResetTwoFactor([]string{"--help"}); code != 0 {
		t.Fatalf("help code=%d", code)
	}
	if code := runResetTwoFactor([]string{"nobody", "--yes"}); code != 1 {
		t.Fatalf("missing user code=%d", code)
	}

	ctx := context.Background()
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := database.Users.FindByUsername(ctx, "alice")
	if err != nil || alice == nil {
		t.Fatalf("find alice=%v err=%v", alice, err)
	}
	if _, err := database.Users.EnableTwoFactorWithRecoveryCodes(ctx, alice.ID, "SECRET", []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	now := timeutil.NowMs()
	if _, err := database.SQL.ExecContext(ctx,
		`INSERT INTO session (id, user_id, token_hash, created_at, last_seen_at, expires_at) VALUES ('s1', ?, 'th', ?, ?, ?)`,
		alice.ID, now, now, now+60000); err != nil {
		t.Fatal(err)
	}
	_ = database.Close()

	if code := runResetTwoFactor([]string{"bob", "--yes"}); code != 0 {
		t.Fatalf("no-2fa user code=%d", code)
	}
	if code := runResetTwoFactor([]string{"alice", "--yes"}); code != 0 {
		t.Fatalf("reset 2fa code=%d", code)
	}
	database, err = db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	row, err := database.Users.FindByID(ctx, alice.ID)
	if err != nil || row == nil {
		t.Fatalf("reload alice=%v err=%v", row, err)
	}
	if row.TwoFAEnabled != 0 || row.TwoFASecret != "" {
		t.Fatalf("2fa not reset: %+v", row)
	}
	if n, err := database.Users.CountTwoFactorRecoveryCodes(ctx, alice.ID); err != nil || n != 0 {
		t.Fatalf("recovery codes remaining=%d err=%v", n, err)
	}
	var sessions int
	if err := database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE user_id = ?`, alice.ID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("sessions remaining=%d", sessions)
	}
}

func TestScriptSeedDemoSubcommand(t *testing.T) {
	dir, paths := prepareScriptDB(t)
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInitialUser(context.Background(), database, "admin-pass-123", io.Discard, true); err != nil {
		t.Fatal(err)
	}
	_ = database.Close()

	if code := runSeedDemo([]string{"--help"}); code != 0 {
		t.Fatalf("seed help code=%d", code)
	}
	if code := runSeedDemo([]string{}); code != 0 {
		t.Fatalf("seed demo code=%d", code)
	}
	marker := filepath.Join(paths.HiddenDir, "demo-seed.json")
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	var summary map[string]any
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("marker json: %v", err)
	}
	if summary["admin"] != "admin" || summary["password"] != demoPassword {
		t.Fatalf("marker summary=%+v", summary)
	}
	if summary["dataDir"] != dir {
		t.Fatalf("marker dataDir=%v want=%s", summary["dataDir"], dir)
	}

	checkSeedEffects := func() {
		database, err := db.Open(paths.DBFile)
		if err != nil {
			t.Fatal(err)
		}
		defer database.Close()
		ctx := context.Background()
		count := func(query string, args ...any) int64 {
			var n int64
			if err := database.SQL.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
				t.Fatalf("count query %q: %v", query, err)
			}
			return n
		}
		if n := count("SELECT COUNT(*) FROM user WHERE username LIKE 'demo_friend_%'"); n != 32 {
			t.Fatalf("demo friends=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM user WHERE username LIKE 'demo_stranger_%'"); n != 32 {
			t.Fatalf("demo strangers=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM user WHERE username LIKE 'demo_admin_%'"); n != 4 {
			t.Fatalf("demo admins=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM note WHERE title LIKE '测试数据%'"); n < 30 {
			t.Fatalf("demo notes=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM bookmark WHERE title LIKE '测试数据%'"); n != 30 {
			t.Fatalf("demo bookmarks=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM chat_message"); n == 0 {
			t.Fatalf("demo chat messages=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM reminder WHERE title LIKE '测试数据%'"); n != 15 {
			t.Fatalf("demo reminders=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM image_host WHERE title LIKE '测试数据%'"); n != 4 {
			t.Fatalf("demo images=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM wallpaper WHERE title LIKE '测试数据%'"); n != 4 {
			t.Fatalf("demo wallpapers=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM music_track WHERE title LIKE '测试数据%'"); n != 4 {
			t.Fatalf("demo tracks=%d", n)
		}
		if n := count("SELECT COUNT(*) FROM ssh_host WHERE title LIKE '测试数据%'"); n != 6 {
			t.Fatalf("demo ssh hosts=%d", n)
		}
		if _, err := os.Stat(filepath.Join(paths.UserFilesRoot("admin"), demoFileDir, "README.md")); err != nil {
			// admin ID 不一定是字面量 admin；通过 username 查
			var adminID string
			if err := database.SQL.QueryRowContext(ctx, "SELECT id FROM user WHERE username = 'admin'").Scan(&adminID); err == nil {
				if _, err2 := os.Stat(filepath.Join(paths.UserFilesRoot(adminID), demoFileDir, "README.md")); err2 != nil {
					t.Fatalf("demo files missing: %v", err2)
				}
			}
		}
		if _, err := os.Stat(filepath.Join(paths.LogsDir, "demo-seed.log")); err != nil {
			t.Fatalf("demo log missing: %v", err)
		}
		// 演示 SSH 密钥必须能用当前配置密钥解密
		store, err := config.NewStore(paths, config.LoadEnv())
		if err != nil {
			t.Fatal(err)
		}
		cfg := store.Get()
		var secretValue string
		if err := database.SQL.QueryRowContext(ctx, "SELECT secret FROM ssh_host WHERE title LIKE '测试数据%' LIMIT 1").Scan(&secretValue); err != nil {
			t.Fatal(err)
		}
		decrypted, err := secretutil.Decrypt[map[string]any](secretValue, cfg.SecretKeys.Keys)
		if err != nil || decrypted["password"] != demoPassword {
			t.Fatalf("demo ssh secret=%v err=%v", decrypted, err)
		}
	}
	checkSeedEffects()

	// 默认只执行一次
	if code := runSeedDemo([]string{}); code != 0 {
		t.Fatalf("seed demo second code=%d", code)
	}
	// --force 清理并重新生成，不重复累积
	if code := runSeedDemo([]string{"--force"}); code != 0 {
		t.Fatalf("seed demo force code=%d", code)
	}
	checkSeedEffects()
}
