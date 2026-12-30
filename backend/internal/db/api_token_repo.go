package db

import (
	"context"
	"database/sql"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const apiTokenColumns = `id, user_id, name, token_hash, token_prefix, scopes, created_at, last_used_at, expires_at`

func scanAPIToken(row rowScanner) (*APITokenRow, error) {
	var t APITokenRow
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.TokenPrefix, &t.Scopes, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func findAPIToken(row rowScanner) (*APITokenRow, error) {
	t, err := scanAPIToken(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return t, err
}

// CreateAPITokenInput 是插入访问 Token 所需字段。
type CreateAPITokenInput struct {
	ID          string
	UserID      string
	Name        string
	TokenHash   string
	TokenPrefix string
	Scopes      string
	ExpiresAt   int64
}

// APITokenRepo 封装 api_token 表访问。
type APITokenRepo struct{ db *DB }

// Insert 写入访问 Token。
func (r *APITokenRepo) Insert(ctx context.Context, input CreateAPITokenInput) error {
	now := timeutil.NowMs()
	_, err := r.db.SQL.ExecContext(ctx,
		`INSERT INTO api_token (id, user_id, name, token_hash, token_prefix, scopes, created_at, last_used_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		input.ID, input.UserID, input.Name, input.TokenHash, input.TokenPrefix, input.Scopes, now, input.ExpiresAt)
	return err
}

// FindByTokenHash 按 token 哈希查访问 Token。
func (r *APITokenRepo) FindByTokenHash(ctx context.Context, tokenHash string) (*APITokenRow, error) {
	return findAPIToken(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+apiTokenColumns+" FROM api_token WHERE token_hash = ?", tokenHash))
}

// FindOwned 查用户拥有的访问 Token。
func (r *APITokenRepo) FindOwned(ctx context.Context, userID, id string) (*APITokenRow, error) {
	return findAPIToken(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+apiTokenColumns+" FROM api_token WHERE user_id = ? AND id = ?", userID, id))
}

// ListByUser 列出用户全部访问 Token（含已过期，最新的在前）。
func (r *APITokenRepo) ListByUser(ctx context.Context, userID string) ([]*APITokenRow, error) {
	rows, err := r.db.SQL.QueryContext(ctx,
		"SELECT "+apiTokenColumns+" FROM api_token WHERE user_id = ? ORDER BY created_at DESC", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*APITokenRow
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteOwned 删除用户拥有的指定访问 Token。
func (r *APITokenRepo) DeleteOwned(ctx context.Context, userID, id string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM api_token WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteManyOwned 删除用户拥有的多个访问 Token，返回实际删除数量。
func (r *APITokenRepo) DeleteManyOwned(ctx context.Context, userID string, ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var affected int64
	for _, chunk := range batch.Chunk(ids, 0) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, id := range chunk {
			args = append(args, id)
		}
		res, err := r.db.SQL.ExecContext(ctx,
			"DELETE FROM api_token WHERE user_id = ? AND id IN ("+placeholders+")", args...)
		if err != nil {
			return affected, err
		}
		n, _ := res.RowsAffected()
		affected += n
	}
	return affected, nil
}

// DeleteByUser 删除用户全部访问 Token。
func (r *APITokenRepo) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM api_token WHERE user_id = ?", userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountByUser 统计用户访问 Token 总数。
func (r *APITokenRepo) CountByUser(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := r.db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_token WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

// TouchLastUsed 更新最近使用时间。
func (r *APITokenRepo) TouchLastUsed(ctx context.Context, id string, at int64) error {
	_, err := r.db.SQL.ExecContext(ctx, "UPDATE api_token SET last_used_at = ? WHERE id = ?", at, id)
	return err
}
