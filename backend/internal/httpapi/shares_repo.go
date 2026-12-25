package httpapi

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

const (
	shareKindFile          = "file"
	shareKindDir           = "dir"
	shareKindNote          = "note"
	shareKindBookmarkGroup = "bookmark_group"
	shareKindPlaylist      = "playlist"
	shareKindNotebook      = "notebook"
)

const shareColumns = `id, user_id, kind, target_id, token, title, password_hash,
	allow_private_tracks, expires_at, created_at, revoked_at, last_access_at, views, downloads`

type shareQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type shareRow struct {
	ID                 string
	UserID             string
	Kind               string
	TargetID           string
	Token              string
	Title              string
	PasswordHash       string
	AllowPrivateTracks int
	ExpiresAt          *int64
	CreatedAt          int64
	RevokedAt          *int64
	LastAccessAt       *int64
	Views              int64
	Downloads          int64
}

type shareScanner interface {
	Scan(dest ...any) error
}

func shareScanRow(sc shareScanner) (*shareRow, error) {
	var row shareRow
	var expiresAt, revokedAt, lastAccessAt sql.NullInt64
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Kind, &row.TargetID, &row.Token, &row.Title,
		&row.PasswordHash, &row.AllowPrivateTracks, &expiresAt, &row.CreatedAt,
		&revokedAt, &lastAccessAt, &row.Views, &row.Downloads,
	)
	if err != nil {
		return nil, err
	}
	if expiresAt.Valid {
		v := expiresAt.Int64
		row.ExpiresAt = &v
	}
	if revokedAt.Valid {
		v := revokedAt.Int64
		row.RevokedAt = &v
	}
	if lastAccessAt.Valid {
		v := lastAccessAt.Int64
		row.LastAccessAt = &v
	}
	return &row, nil
}

func shareScanRows(rows *sql.Rows, err error) ([]*shareRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*shareRow, 0)
	for rows.Next() {
		row, scanErr := shareScanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func shareKindSet(kinds []string) []string {
	seen := make(map[string]struct{}, len(kinds))
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

func shareListByUser(ctx context.Context, q shareQuerier, userID string, kinds []string, limit, offset int) ([]*shareRow, error) {
	if len(kinds) > 0 {
		placeholders := notePlaceholders(len(kinds))
		args := make([]any, 0, len(kinds)+3)
		args = append(args, userID)
		for _, k := range kinds {
			args = append(args, k)
		}
		args = append(args, limit, offset)
		rows, err := q.QueryContext(ctx,
			`SELECT `+shareColumns+` FROM share
			 WHERE user_id = ? AND revoked_at IS NULL AND kind IN (`+placeholders+`)
			 ORDER BY created_at DESC, id DESC
			 LIMIT ? OFFSET ?`, args...)
		return shareScanRows(rows, err)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+shareColumns+` FROM share
		 WHERE user_id = ? AND revoked_at IS NULL
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
	return shareScanRows(rows, err)
}

func shareListAfter(ctx context.Context, q shareQuerier, userID string, kinds []string, createdAt int64, idValue string, limit int) ([]*shareRow, error) {
	if len(kinds) > 0 {
		placeholders := notePlaceholders(len(kinds))
		args := make([]any, 0, len(kinds)+5)
		args = append(args, userID)
		for _, k := range kinds {
			args = append(args, k)
		}
		args = append(args, createdAt, createdAt, idValue, limit)
		rows, err := q.QueryContext(ctx,
			`SELECT `+shareColumns+` FROM share
			 WHERE user_id = ? AND revoked_at IS NULL AND kind IN (`+placeholders+`)
			   AND (created_at < ? OR (created_at = ? AND id < ?))
			 ORDER BY created_at DESC, id DESC
			 LIMIT ?`, args...)
		return shareScanRows(rows, err)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+shareColumns+` FROM share
		 WHERE user_id = ? AND revoked_at IS NULL
		   AND (created_at < ? OR (created_at = ? AND id < ?))
		 ORDER BY created_at DESC, id DESC
		 LIMIT ?`, userID, createdAt, createdAt, idValue, limit)
	return shareScanRows(rows, err)
}

func shareCountByUser(ctx context.Context, q shareQuerier, userID string, kinds []string) (int64, error) {
	var total int64
	if len(kinds) > 0 {
		placeholders := notePlaceholders(len(kinds))
		args := make([]any, 0, len(kinds)+1)
		args = append(args, userID)
		for _, k := range kinds {
			args = append(args, k)
		}
		err := q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM share WHERE user_id = ? AND revoked_at IS NULL AND kind IN (`+placeholders+`)`,
			args...).Scan(&total)
		return total, err
	}
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM share WHERE user_id = ? AND revoked_at IS NULL`, userID).Scan(&total)
	return total, err
}

func shareCountCreatedSince(ctx context.Context, q shareQuerier, userID string, since int64) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM share WHERE user_id = ? AND created_at >= ?`, userID, since).Scan(&total)
	return total, err
}

func shareFindOwned(ctx context.Context, q shareQuerier, userID, idValue string) (*shareRow, error) {
	row, err := shareScanRow(q.QueryRowContext(ctx,
		`SELECT `+shareColumns+` FROM share WHERE user_id = ? AND id = ? AND revoked_at IS NULL`,
		userID, idValue))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareFindByToken(ctx context.Context, q shareQuerier, token string) (*shareRow, error) {
	row, err := shareScanRow(q.QueryRowContext(ctx,
		`SELECT `+shareColumns+` FROM share WHERE token = ? AND revoked_at IS NULL`, token))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareFindByIDAny(ctx context.Context, q shareQuerier, idValue string) (*shareRow, error) {
	row, err := shareScanRow(q.QueryRowContext(ctx,
		`SELECT `+shareColumns+` FROM share WHERE id = ?`, idValue))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareInsert(ctx context.Context, q shareQuerier, row *shareRow) (*shareRow, error) {
	var expiresArg any
	if row.ExpiresAt != nil {
		expiresArg = *row.ExpiresAt
	}
	created, err := shareScanRow(q.QueryRowContext(ctx,
		`INSERT INTO share
		   (id, user_id, kind, target_id, token, title, password_hash,
		    allow_private_tracks, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+shareColumns,
		row.ID, row.UserID, row.Kind, row.TargetID, row.Token, row.Title, row.PasswordHash,
		row.AllowPrivateTracks, expiresArg, row.CreatedAt))
	if err != nil {
		return nil, err
	}
	return created, nil
}

func shareUpdate(ctx context.Context, q shareQuerier, userID, idValue, passwordHash string, allowPrivateTracks bool, expiresAt *int64) (*shareRow, error) {
	allow := 0
	if allowPrivateTracks {
		allow = 1
	}
	var expiresArg any
	if expiresAt != nil {
		expiresArg = *expiresAt
	}
	row, err := shareScanRow(q.QueryRowContext(ctx,
		`UPDATE share
		 SET password_hash = ?, allow_private_tracks = ?, expires_at = ?
		 WHERE user_id = ? AND id = ? AND revoked_at IS NULL
		 RETURNING `+shareColumns,
		passwordHash, allow, expiresArg, userID, idValue))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareTouch(ctx context.Context, q shareQuerier, idValue string, now int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE share SET last_access_at = ?, views = views + 1 WHERE id = ?`, now, idValue)
	return err
}

func shareCountDownload(ctx context.Context, q shareQuerier, idValue string, now int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE share SET last_access_at = ?, downloads = downloads + 1 WHERE id = ?`, now, idValue)
	return err
}

func shareRemove(ctx context.Context, q shareQuerier, userID, idValue string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE share SET revoked_at = ? WHERE user_id = ? AND id = ? AND revoked_at IS NULL`,
		now, userID, idValue)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func shareRemoveByTarget(ctx context.Context, q shareQuerier, userID, kind, targetID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE share SET revoked_at = ? WHERE user_id = ? AND kind = ? AND target_id = ? AND revoked_at IS NULL`,
		now, userID, kind, targetID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func shareRemoveByTargets(ctx context.Context, q shareQuerier, userID, kind string, targetIDs []string, now int64) (int64, error) {
	unique := make([]string, 0, len(targetIDs))
	seen := make(map[string]struct{}, len(targetIDs))
	for _, target := range targetIDs {
		if target == "" {
			continue
		}
		if _, ok := seen[target]; ok {
			continue
		}
		seen[target] = struct{}{}
		unique = append(unique, target)
	}
	if len(unique) == 0 {
		return 0, nil
	}
	var total int64
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+3)
		args = append(args, now, userID, kind)
		for _, v := range chunk {
			args = append(args, v)
		}
		res, err := q.ExecContext(ctx,
			`UPDATE share SET revoked_at = ?
			 WHERE user_id = ? AND kind = ? AND revoked_at IS NULL
			   AND target_id IN (`+notePlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func shareListActiveFileTargets(ctx context.Context, q shareQuerier, userID string) ([]*shareRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+shareColumns+` FROM share
		 WHERE user_id = ? AND revoked_at IS NULL AND kind IN ('file', 'dir')`, userID)
	return shareScanRows(rows, err)
}

func sharePruneRevoked(ctx context.Context, q shareQuerier, createdBefore int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`DELETE FROM share WHERE revoked_at IS NOT NULL AND created_at < ?`, createdBefore)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func sharePruneExpired(ctx context.Context, q shareQuerier, expiredBefore int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`DELETE FROM share WHERE expires_at IS NOT NULL AND revoked_at IS NULL AND expires_at <= ?`, expiredBefore)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* ------------------------------ 分享游标辅助 ------------------------------ */

func shareCursorNumber(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if v != float64(int64(v)) {
			return 0, false
		}
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

func shareInvalidCursor() error {
	return apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
}

func shareKindsScope(kinds []string, present bool) string {
	if !present {
		return "shares:list:all"
	}
	copied := append([]string(nil), kinds...)
	sort.Strings(copied)
	return "shares:list:" + strings.Join(copied, ",")
}

func shareTokenPatternValid(token string) bool {
	if len(token) < 16 || len(token) > 64 {
		return false
	}
	for i := 0; i < len(token); i++ {
		ch := token[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') ||
			(ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func shareNewToken() string {
	return id.RandomToken(18)
}

func shareHashPassword(plain string) (string, error) {
	return password.Hash(plain)
}

func shareDecodeCursor(raw, scope string) ([]cursor.Value, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	return values, nil
}
