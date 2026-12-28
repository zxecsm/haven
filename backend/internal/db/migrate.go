package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migration 描述一个内嵌迁移。
type Migration struct {
	Version int64
	Name    string
	SQL     string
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
		out = append(out, Migration{
			Version: version,
			Name:    strings.ReplaceAll(base[idx+1:], "_", "-"),
			SQL:     string(raw),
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

func (d *DB) gooseAppliedVersions(ctx context.Context) (map[int64]bool, error) {
	applied := map[int64]bool{}
	if ok, err := d.hasTable(ctx, "goose_db_version"); err != nil || !ok {
		return applied, err
	}
	rows, err := d.SQL.QueryContext(ctx,
		"SELECT version_id FROM goose_db_version WHERE is_applied = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

// Migrate 使用 goose 执行内嵌迁移，返回本次新应用的迁移列表。
func (d *DB) Migrate(ctx context.Context) ([]Migration, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return nil, err
	}
	applied, err := d.gooseAppliedVersions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read goose versions: %w", err)
	}
	var pending []Migration
	for _, m := range migrations {
		if !applied[m.Version] {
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
	// 0002 丢弃了数据库里的文件草稿/历史正文，回收旧页占用的空间。
	for _, m := range pending {
		if m.Version == 2 {
			_, _ = d.SQL.ExecContext(ctx, "VACUUM")
			break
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
