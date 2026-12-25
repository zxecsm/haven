package db

import (
	"context"
	"database/sql"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const sessionColumns = `id, user_id, token_hash, created_at, last_seen_at, expires_at, user_agent, ip`

func scanSession(row rowScanner) (*SessionRow, error) {
	var s SessionRow
	err := row.Scan(&s.ID, &s.UserID, &s.TokenHash, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt, &s.UserAgent, &s.IP)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func findSession(row rowScanner) (*SessionRow, error) {
	s, err := scanSession(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

// CreateSessionInput 是插入会话所需字段。
type CreateSessionInput struct {
	ID        string
	UserID    string
	TokenHash string
	ExpiresAt int64
	UserAgent string
	IP        string
}

// SessionRepo 封装 session 表访问。
type SessionRepo struct{ db *DB }

// Insert 写入会话（created_at / last_seen_at 取当前时间）。
func (r *SessionRepo) Insert(ctx context.Context, input CreateSessionInput) error {
	now := timeutil.NowMs()
	_, err := r.db.SQL.ExecContext(ctx,
		`INSERT INTO session (id, user_id, token_hash, created_at, last_seen_at, expires_at, user_agent, ip)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		input.ID, input.UserID, input.TokenHash, now, now, input.ExpiresAt, input.UserAgent, input.IP)
	return err
}

// FindByTokenHash 按 token 哈希查会话。
func (r *SessionRepo) FindByTokenHash(ctx context.Context, tokenHash string) (*SessionRow, error) {
	return findSession(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+sessionColumns+" FROM session WHERE token_hash = ?", tokenHash))
}

// FindByID 按会话 ID 查会话。
func (r *SessionRepo) FindByID(ctx context.Context, id string) (*SessionRow, error) {
	return findSession(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+sessionColumns+" FROM session WHERE id = ?", id))
}

// ListByUser 列出用户未过期会话。
func (r *SessionRepo) ListByUser(ctx context.Context, userID string, now int64) ([]*SessionRow, error) {
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+sessionColumns+` FROM session
		 WHERE user_id = ? AND expires_at > ?
		 ORDER BY last_seen_at DESC`, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SessionRow
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FindOwned 查用户拥有的会话。
func (r *SessionRepo) FindOwned(ctx context.Context, userID, id string) (*SessionRow, error) {
	return findSession(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+sessionColumns+" FROM session WHERE user_id = ? AND id = ?", userID, id))
}

// DeleteOwned 删除用户拥有的指定会话。
func (r *SessionRepo) DeleteOwned(ctx context.Context, userID, id string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Touch 滑动续期（由调用方控制写库频率）。
func (r *SessionRepo) Touch(ctx context.Context, id string, lastSeenAt, expiresAt int64) error {
	_, err := r.db.SQL.ExecContext(ctx,
		"UPDATE session SET last_seen_at = ?, expires_at = ? WHERE id = ?", lastSeenAt, expiresAt, id)
	return err
}

// DeleteByTokenHash 按 token 哈希删除会话。
func (r *SessionRepo) DeleteByTokenHash(ctx context.Context, tokenHash string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE token_hash = ?", tokenHash)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteByUser 删除用户全部会话。
func (r *SessionRepo) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE user_id = ?", userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteByUserExcept 删除用户除 keepID 外的会话（改密后踢其他设备）。
func (r *SessionRepo) DeleteByUserExcept(ctx context.Context, userID, keepID string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE user_id = ? AND id != ?", userID, keepID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeExpired 删除在 before 之前到期的会话。
func (r *SessionRepo) PurgeExpired(ctx context.Context, before int64) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE expires_at <= ?", before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeOlderThan 删除创建时间不晚于 before 的会话（绝对生命周期）。
func (r *SessionRepo) PurgeOlderThan(ctx context.Context, before int64) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM session WHERE created_at <= ?", before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountByUser 统计用户会话数（含过期）。
func (r *SessionRepo) CountByUser(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := r.db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM session WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

// CountActiveByUser 统计用户未过期会话数。
func (r *SessionRepo) CountActiveByUser(ctx context.Context, userID string, now int64) (int64, error) {
	var total int64
	err := r.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM session WHERE user_id = ? AND expires_at > ?", userID, now).Scan(&total)
	return total, err
}

// Trim 单用户最多保留 keep 个有效会话，优先删除最久未使用的；返回被删除的会话 ID。
func (r *SessionRepo) Trim(ctx context.Context, userID string, keep int, now int64) ([]string, error) {
	total, err := r.CountActiveByUser(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	excess := int(total) - keep
	if excess <= 0 {
		return nil, nil
	}
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT id FROM session
		 WHERE user_id = ? AND expires_at > ?
		 ORDER BY last_seen_at ASC, created_at ASC
		 LIMIT ?`, userID, now, excess)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	for _, chunk := range batch.Chunk(ids, 0) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if _, err := r.db.SQL.ExecContext(ctx,
			"DELETE FROM session WHERE id IN ("+placeholders+")", args...); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
