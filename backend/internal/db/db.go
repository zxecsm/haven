// Package db 封装 SQLite 连接、迁移、种子与仓储。
package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// DB 持有 SQLite 连接与仓储；单连接以保持 PRAGMA 对所有查询生效。
type DB struct {
	SQL       *sql.DB
	path      string
	Users     *UserRepo
	Sessions  *SessionRepo
	APITokens *APITokenRepo
}

// Open 打开（必要时创建）SQLite 数据库并应用调优 PRAGMA。
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	raw.SetMaxOpenConns(1)
	raw.SetMaxIdleConns(1)

	var mode string
	if err := raw.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("sqlite journal_mode: %w", err)
	}
	pragmas := []string{
		"PRAGMA synchronous = NORMAL",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
		"PRAGMA cache_size = -64000",
		"PRAGMA mmap_size = 268435456",
		"PRAGMA temp_store = MEMORY",
	}
	for _, p := range pragmas {
		if _, err := raw.Exec(p); err != nil {
			_ = raw.Close()
			return nil, fmt.Errorf("sqlite %s: %w", p, err)
		}
	}
	d := &DB{SQL: raw, path: path}
	d.Users = &UserRepo{db: d}
	d.Sessions = &SessionRepo{db: d}
	d.APITokens = &APITokenRepo{db: d}
	return d, nil
}

// Path 返回数据库文件路径。
func (d *DB) Path() string { return d.path }

// Ping 检查连接可用。
func (d *DB) Ping(ctx context.Context) error { return d.SQL.PingContext(ctx) }

// WithTx 在事务中执行 fn；失败回滚。
func (d *DB) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Close 关闭前尽力执行 optimize，然后关闭连接。
func (d *DB) Close() error {
	if d == nil || d.SQL == nil {
		return nil
	}
	_, _ = d.SQL.Exec("PRAGMA optimize")
	return d.SQL.Close()
}
