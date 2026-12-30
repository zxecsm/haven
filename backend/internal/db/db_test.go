package db

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "haven.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOpenPragmasAndMigrate(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "haven.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var journal string
	if err := d.SQL.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journal, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}
	var fk int
	if err := d.SQL.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	applied, err := d.Migrate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 4 {
		t.Fatalf("applied %d migrations, want 4", len(applied))
	}
	if applied[0].Version != 1 || applied[0].Name != "init" {
		t.Fatalf("unexpected migrations: %+v", applied)
	}
	if applied[1].Version != 2 || applied[1].Name != "twofa-recovery-code" {
		t.Fatalf("unexpected migrations: %+v", applied)
	}
	if applied[2].Version != 3 || applied[2].Name != "reminder-drop-legacy-remind-at" {
		t.Fatalf("unexpected migrations: %+v", applied)
	}
	if applied[3].Version != 4 || applied[3].Name != "notification-unread-dedupe-unique" {
		t.Fatalf("unexpected migrations: %+v", applied)
	}

	// 重复启动迁移幂等
	again, err := d.Migrate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second migrate applied %d, want 0", len(again))
	}

	if ok, err := d.hasTable(ctx, "schema_version"); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("legacy schema_version table should not be created")
	}

	for _, table := range []string{"file_draft", "file_revision"} {
		var contentCols, hashCols int
		if err := d.SQL.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'content'`, table).Scan(&contentCols); err != nil {
			t.Fatal(err)
		}
		if err := d.SQL.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'hash'`, table).Scan(&hashCols); err != nil {
			t.Fatal(err)
		}
		if contentCols != 0 || hashCols != 1 {
			t.Fatalf("%s columns unexpected: content=%d hash=%d", table, contentCols, hashCols)
		}
	}
}

func TestNotificationUnreadDedupeUniqueIndex(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	now := int64(1700000000000)
	if _, err := d.SQL.ExecContext(ctx,
		`INSERT INTO user (id, username, display_name, password_hash, role, is_superadmin, created_at, updated_at)
		 VALUES ('u1', 'alice', 'Alice', 'x', 'member', 0, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	insert := func(id, dedupe string, readAt any, updatedAt int64) error {
		_, err := d.SQL.ExecContext(ctx,
			`INSERT INTO notification (id, user_id, kind, title, dedupe_key, read_at, created_at, updated_at)
			 VALUES (?, 'u1', 'system', 't', ?, ?, ?, ?)`,
			id, dedupe, readAt, updatedAt, updatedAt)
		return err
	}
	if err := insert("n1", "k", nil, now); err != nil {
		t.Fatal(err)
	}
	if err := insert("n2", "k", nil, now+1); err == nil {
		t.Fatal("expected duplicate unread dedupe_key to violate unique index")
	}
	if err := insert("n3", "", nil, now); err != nil {
		t.Fatalf("empty dedupe_key should not be constrained: %v", err)
	}
	if err := insert("n4", "", nil, now+1); err != nil {
		t.Fatalf("empty dedupe_key duplicate should be allowed: %v", err)
	}
	if _, err := d.SQL.ExecContext(ctx, "UPDATE notification SET read_at = ? WHERE id = 'n1'", now+2); err != nil {
		t.Fatal(err)
	}
	if err := insert("n5", "k", now+2, now+2); err != nil {
		t.Fatalf("read row with same dedupe_key should be allowed: %v", err)
	}
	if err := insert("n6", "k", nil, now+3); err != nil {
		t.Fatalf("new unread row after previous read should be allowed: %v", err)
	}
}

func TestFTS5Smoke(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	now := int64(1700000000000)
	if _, err := d.SQL.ExecContext(ctx,
		`INSERT INTO user (id, username, display_name, password_hash, role, is_superadmin, created_at, updated_at)
		 VALUES ('u1', 'alice', 'Alice', 'x', 'member', 0, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.ExecContext(ctx,
		`INSERT INTO note (id, user_id, title, content, created_at, updated_at)
		 VALUES ('n1', 'u1', 'hello world', 'haven fts search content', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	var title string
	if err := d.SQL.QueryRowContext(ctx,
		`SELECT note.title FROM note_fts JOIN note ON note.rowid = note_fts.rowid WHERE note_fts MATCH 'hello'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "hello world" {
		t.Fatalf("fts title = %q", title)
	}
	// 更新触发器同步
	if _, err := d.SQL.ExecContext(ctx,
		`UPDATE note SET title = 'changed title' WHERE id = 'n1'`); err != nil {
		t.Fatal(err)
	}
	var c int
	if err := d.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM note_fts WHERE note_fts MATCH 'changed'`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c != 1 {
		t.Fatalf("updated fts rows = %d, want 1", c)
	}
}

func TestSuperadminTriggers(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	if _, err := d.Users.Create(ctx, CreateUserInput{
		ID: "sa", Username: "root", DisplayName: "Root", PasswordHash: "x",
		Role: "admin", IsSuperadmin: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Users.Remove(ctx, "sa"); err == nil {
		t.Fatal("expected superadmin delete trigger to fail")
	}
	if _, err := d.Users.SetStatus(ctx, "sa", "disabled"); err == nil {
		t.Fatal("expected superadmin disable trigger to fail")
	}
}

func TestSeedInitialUser(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	var buf bytes.Buffer
	envPw := "test-admin-pass-123"
	created, err := EnsureInitialUser(ctx, d, envPw, &buf, true)
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if buf.Len() != 0 {
		t.Fatalf("env password should not print card: %q", buf.String())
	}
	u, err := d.Users.FindByUsername(ctx, "admin")
	if err != nil || u == nil {
		t.Fatalf("admin not found: %v", err)
	}
	if u.Role != "admin" || u.IsSuperadmin != 1 || u.DisplayName != "管理员" || u.Status != "active" {
		t.Fatalf("unexpected admin row: %+v", u)
	}
	ok, err := password.Verify(envPw, u.PasswordHash)
	if err != nil || !ok {
		t.Fatalf("password verify ok=%v err=%v", ok, err)
	}

	// 再次调用不应重复创建
	created, err = EnsureInitialUser(ctx, d, envPw, &buf, true)
	if err != nil || created {
		t.Fatalf("second seed created=%v err=%v", created, err)
	}
}

func TestSeedGeneratesRandomPasswordAndPrintsOnce(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	var buf bytes.Buffer
	created, err := EnsureInitialUser(ctx, d, "", &buf, true)
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	out := buf.String()
	if !strings.Contains(out, "初始管理员") || !strings.Contains(out, "password") {
		t.Fatalf("credential card missing: %q", out)
	}
	// 提取卡片中的密码并验证
	idx := strings.Index(out, "password  ")
	if idx < 0 {
		t.Fatalf("password label missing: %q", out)
	}
	rest := out[idx+len("password  "):]
	line := rest
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		line = rest[:nl]
	}
	u, err := d.Users.FindByUsername(ctx, "admin")
	if err != nil || u == nil {
		t.Fatal(err)
	}
	ok, err := password.Verify(line, u.PasswordHash)
	if err != nil || !ok {
		t.Fatalf("extracted password %q did not verify: ok=%v err=%v", line, ok, err)
	}
	// 二次调用不打印
	buf.Reset()
	if _, err := EnsureInitialUser(ctx, d, "", &buf, true); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("second seed printed: %q", buf.String())
	}
}

func TestUserRepoCRUD(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	u, err := d.Users.Create(ctx, CreateUserInput{
		ID: "u1", Username: "Alice", DisplayName: "Alice", PasswordHash: "hash",
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != "member" || u.Status != "active" || u.AllowRemoteLogin != 1 || u.Stealth != 0 || u.Avatar != "" {
		t.Fatalf("unexpected defaults: %+v", u)
	}

	// 用户名大小写不敏感
	got, err := d.Users.FindByUsername(ctx, "alice")
	if err != nil || got == nil || got.ID != "u1" {
		t.Fatalf("find case-insensitive: %+v %v", got, err)
	}
	missing, err := d.Users.FindByID(ctx, "nope")
	if err != nil || missing != nil {
		t.Fatalf("find missing: %+v %v", missing, err)
	}

	display := "  Alice Smith  "
	stealth := true
	updated, err := d.Users.UpdateProfile(ctx, "u1", UserPatch{DisplayName: &display, Stealth: &stealth})
	if err != nil {
		t.Fatal(err)
	}
	if updated.DisplayName != display || updated.Stealth != 1 {
		t.Fatalf("profile not updated: %+v", updated)
	}

	if _, err := d.Users.Create(ctx, CreateUserInput{
		ID: "u2", Username: "alice", DisplayName: "Alice 2", PasswordHash: "hash",
	}); err == nil {
		t.Fatal("expected duplicate username to fail")
	}

	admins, err := d.Users.CountActiveAdmins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if admins != 0 {
		t.Fatalf("active admins = %d", admins)
	}
	if _, err := d.Users.SetRole(ctx, "u1", "admin"); err != nil {
		t.Fatal(err)
	}
	admins, _ = d.Users.CountActiveAdmins(ctx)
	if admins != 1 {
		t.Fatalf("active admins = %d, want 1", admins)
	}
	if _, err := d.Users.SetStatus(ctx, "u1", "disabled"); err != nil {
		t.Fatal(err)
	}
	admins, _ = d.Users.CountActiveAdmins(ctx)
	if admins != 0 {
		t.Fatalf("disabled admin counted: %d", admins)
	}

	// 删除用户会级联删除会话
	if _, err := d.Users.SetStatus(ctx, "u1", "active"); err != nil {
		t.Fatal(err)
	}
	if err := d.Sessions.Insert(ctx, CreateSessionInput{
		ID: "s1", UserID: "u1", TokenHash: "th1", ExpiresAt: 4102444800000, UserAgent: "ua", IP: "1.2.3.4",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Users.Remove(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	n, err := d.Sessions.CountByUser(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("sessions not cascade deleted: %d", n)
	}
}

func TestAdminQueries(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	_, _ = d.Users.Create(ctx, CreateUserInput{ID: "a", Username: "admin", DisplayName: "Admin", PasswordHash: "x", Role: "admin", IsSuperadmin: true})
	_, _ = d.Users.Create(ctx, CreateUserInput{ID: "b", Username: "bob", DisplayName: "Bob", PasswordHash: "x"})
	_, _ = d.Users.Create(ctx, CreateUserInput{ID: "c", Username: "carol", DisplayName: "Carol_%", PasswordHash: "x"})

	list, err := d.Users.AdminList(ctx, AdminUserQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("admin list len = %d", len(list))
	}
	summary, err := d.Users.AdminSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 3 || summary.Active != 3 || summary.Disabled != 0 || summary.Admins != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	// LIKE 转义 % 和 _
	found, err := d.Users.AdminList(ctx, AdminUserQuery{Q: "_", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Username != "carol" {
		t.Fatalf("escape search result = %+v", found)
	}
	admins, err := d.Users.AdminList(ctx, AdminUserQuery{Role: "superadmin", Limit: 10})
	if err != nil || len(admins) != 1 || admins[0].ID != "a" {
		t.Fatalf("superadmin filter: %+v %v", admins, err)
	}
	members, err := d.Users.AdminList(ctx, AdminUserQuery{Role: "member", Limit: 10})
	if err != nil || len(members) != 2 {
		t.Fatalf("member filter: %d %v", len(members), err)
	}
}

func TestSessionRepo(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	if _, err := d.Users.Create(ctx, CreateUserInput{
		ID: "u1", Username: "alice", DisplayName: "Alice", PasswordHash: "x",
	}); err != nil {
		t.Fatal(err)
	}
	now := int64(1000000)
	for i, id := range []string{"s1", "s2", "s3"} {
		if err := d.Sessions.Insert(ctx, CreateSessionInput{
			ID: id, UserID: "u1", TokenHash: "th-" + id, ExpiresAt: now + 100000,
			UserAgent: "ua", IP: "127.0.0.1",
		}); err != nil {
			t.Fatal(err)
		}
		// 让 last_seen_at 不同
		if _, err := d.SQL.ExecContext(ctx,
			"UPDATE session SET last_seen_at = ? WHERE id = ?", now+int64(i), id); err != nil {
			t.Fatal(err)
		}
	}
	s, err := d.Sessions.FindByTokenHash(ctx, "th-s1")
	if err != nil || s == nil || s.ID != "s1" {
		t.Fatalf("find by token: %+v %v", s, err)
	}
	if err := d.Sessions.Touch(ctx, "s1", now+5000, now+200000); err != nil {
		t.Fatal(err)
	}
	s, _ = d.Sessions.FindByID(ctx, "s1")
	if s.LastSeenAt != now+5000 || s.ExpiresAt != now+200000 {
		t.Fatalf("touch not applied: %+v", s)
	}

	// 保留最近使用的 1 个，其余按 last_seen_at 升序删除
	removed, err := d.Sessions.Trim(ctx, "u1", 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Fatalf("trim removed %v", removed)
	}
	remaining, _ := d.Sessions.ListByUser(ctx, "u1", now)
	if len(remaining) != 1 || remaining[0].ID != "s1" {
		t.Fatalf("remaining sessions: %+v", remaining)
	}

	if err := d.Sessions.Insert(ctx, CreateSessionInput{
		ID: "s4", UserID: "u1", TokenHash: "th-s4", ExpiresAt: now + 300000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.Sessions.Insert(ctx, CreateSessionInput{
		ID: "s5", UserID: "u1", TokenHash: "th-s5", ExpiresAt: now + 300000,
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := d.Sessions.DeleteByUserExcept(ctx, "u1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("delete except = %d, want 2", deleted)
	}
	if err := d.Sessions.Insert(ctx, CreateSessionInput{
		ID: "s6", UserID: "u1", TokenHash: "th-s6", ExpiresAt: now + 100,
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := d.Sessions.PurgeExpired(ctx, now+200); err != nil || n != 1 {
		t.Fatalf("purge expired n=%d err=%v", n, err)
	}
	if n, _ := d.Sessions.CountActiveByUser(ctx, "u1", now); n != 1 {
		t.Fatalf("active after purge = %d, want 1", n)
	}
	if _, err := d.Sessions.PurgeOlderThan(ctx, timeutil.NowMs()+10000000); err != nil {
		t.Fatal(err)
	}
	if n, _ := d.Sessions.CountByUser(ctx, "u1"); n != 0 {
		t.Fatalf("count after purge older = %d, want 0", n)
	}
	if gone, err := d.Sessions.FindByID(ctx, "gone"); err != nil || gone != nil {
		t.Fatalf("find gone = %+v, %v", gone, err)
	}
}
