package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/pressly/goose/v3"

	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migration 描述一个内嵌迁移。
type Migration struct {
	Version  int64
	Name     string
	SQL      string
	Checksum string
}

func migrationChecksum(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(sum[:])
}

// loadMigrations 读取内嵌迁移并按版本排序。
func loadMigrations() ([]Migration, error) {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return nil, err
	}
	out := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		base := strings.TrimSuffix(name, ".sql")
		idx := strings.IndexByte(base, '_')
		if idx <= 0 {
			return nil, fmt.Errorf("非法迁移文件名: %s", name)
		}
		version, err := strconv.ParseInt(base[:idx], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("非法迁移版本 %s: %w", name, err)
		}
		raw, err := fs.ReadFile(sub, path.Clean(name))
		if err != nil {
			return nil, err
		}
		content := string(raw)
		out = append(out, Migration{
			Version:  version,
			Name:     strings.ReplaceAll(base[idx+1:], "_", "-"),
			SQL:      content,
			Checksum: migrationChecksum(content),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i := 1; i < len(out); i++ {
		if out[i].Version == out[i-1].Version {
			return nil, fmt.Errorf("重复迁移版本: %d", out[i].Version)
		}
	}
	return out, nil
}

// Migrate 使用 goose 执行内嵌迁移，同时维护兼容旧实现的 schema_version（含 checksum 校验）。
// 返回本次新应用的迁移列表。
func (d *DB) Migrate(ctx context.Context) ([]Migration, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return nil, err
	}
	if _, err := d.SQL.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_version (
		  version    INTEGER PRIMARY KEY,
		  name       TEXT    NOT NULL,
		  checksum   TEXT    NOT NULL,
		  applied_at INTEGER NOT NULL
		)`); err != nil {
		return nil, fmt.Errorf("create schema_version: %w", err)
	}

	known := make(map[int64]Migration, len(migrations))
	for _, m := range migrations {
		known[m.Version] = m
	}

	type appliedRow struct {
		version  int64
		name     string
		checksum string
	}
	rows, err := d.SQL.QueryContext(ctx, "SELECT version, name, checksum FROM schema_version")
	if err != nil {
		return nil, fmt.Errorf("read schema_version: %w", err)
	}
	var applied []appliedRow
	for rows.Next() {
		var row appliedRow
		if err := rows.Scan(&row.version, &row.name, &row.checksum); err != nil {
			_ = rows.Close()
			return nil, err
		}
		applied = append(applied, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	appliedSet := make(map[int64]bool, len(applied))
	for _, row := range applied {
		appliedSet[row.version] = true
		if m, ok := known[row.version]; ok && m.Checksum != row.checksum {
			return nil, fmt.Errorf("迁移 %d (%s) 的 SQL 已被修改。请新增迁移而不是修改历史迁移。", row.version, row.name)
		}
	}

	var pending []Migration
	for _, m := range migrations {
		if !appliedSet[m.Version] {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}

	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, d.SQL, sub)
	if err != nil {
		return nil, fmt.Errorf("init goose: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	now := timeutil.NowMs()
	for _, m := range pending {
		if _, err := d.SQL.ExecContext(ctx,
			"INSERT OR IGNORE INTO schema_version (version, name, checksum, applied_at) VALUES (?, ?, ?, ?)",
			m.Version, m.Name, m.Checksum, now,
		); err != nil {
			return nil, fmt.Errorf("record schema_version %d: %w", m.Version, err)
		}
	}
	return pending, nil
}

// hasTable 用于测试/诊断。
func (d *DB) hasTable(ctx context.Context, name string) (bool, error) {
	var found sql.NullString
	err := d.SQL.QueryRowContext(ctx,
		"SELECT name FROM sqlite_master WHERE type IN ('table','view') AND name = ?", name,
	).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return found.Valid, nil
}
