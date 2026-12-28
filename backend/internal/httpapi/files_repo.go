package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
)

/* --------------------------------- 回收站仓储 --------------------------------- */

type fileTrashRow struct {
	ID           string
	UserID       string
	OriginalPath string
	TrashPath    string
	Name         string
	Kind         string
	Size         int64
	DeletedAt    int64
}

func fileRequireDB(s *serverState) error {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return errors.New("database not configured")
	}
	return nil
}

func fileScanTrash(scanner interface{ Scan(dest ...any) error }) (*fileTrashRow, error) {
	var row fileTrashRow
	err := scanner.Scan(&row.ID, &row.UserID, &row.OriginalPath, &row.TrashPath, &row.Name, &row.Kind, &row.Size, &row.DeletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func fileTrashInsert(ctx context.Context, s *serverState, row fileTrashRow) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx, `INSERT INTO file_trash
		(id, user_id, original_path, trash_path, name, kind, size, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.UserID, row.OriginalPath, row.TrashPath, row.Name, row.Kind, row.Size, row.DeletedAt)
	return err
}

func fileTrashListByUser(ctx context.Context, s *serverState, userID string) ([]fileTrashRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, original_path, trash_path, name, kind, size, deleted_at
		 FROM file_trash WHERE user_id = ? ORDER BY deleted_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileTrashRow, 0)
	for rows.Next() {
		row, err := fileScanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func fileTrashListPage(ctx context.Context, s *serverState, userID string, limit, offset int) ([]fileTrashRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, original_path, trash_path, name, kind, size, deleted_at
		 FROM file_trash WHERE user_id = ? ORDER BY deleted_at DESC, id DESC LIMIT ? OFFSET ?`,
		userID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileTrashRow, 0)
	for rows.Next() {
		row, err := fileScanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func fileTrashListAfter(ctx context.Context, s *serverState, userID string, limit int, deletedAt int64, idValue string) ([]fileTrashRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, original_path, trash_path, name, kind, size, deleted_at
		 FROM file_trash
		 WHERE user_id = ? AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
		 ORDER BY deleted_at DESC, id DESC LIMIT ?`,
		userID, deletedAt, deletedAt, idValue, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileTrashRow, 0)
	for rows.Next() {
		row, err := fileScanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func fileTrashCount(ctx context.Context, s *serverState, userID string) (int, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	var total int
	err := s.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_trash WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func fileTrashFindOwned(ctx context.Context, s *serverState, userID, idValue string) (*fileTrashRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	return fileScanTrash(s.db.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, original_path, trash_path, name, kind, size, deleted_at
		 FROM file_trash WHERE user_id = ? AND id = ?`, userID, idValue))
}

func fileTrashDeleteById(ctx context.Context, s *serverState, userID, idValue string) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_trash WHERE user_id = ? AND id = ?`, userID, idValue)
	return err
}

func fileTrashDeleteAllByUser(ctx context.Context, s *serverState, userID string) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_trash WHERE user_id = ?`, userID)
	return err
}

/* --------------------------------- 收藏仓储 --------------------------------- */

type fileFavoriteRow struct {
	ID        string
	UserID    string
	Path      string
	Name      string
	Kind      string
	CreatedAt int64
}

func fileScanFavorite(scanner interface{ Scan(dest ...any) error }) (*fileFavoriteRow, error) {
	var row fileFavoriteRow
	err := scanner.Scan(&row.ID, &row.UserID, &row.Path, &row.Name, &row.Kind, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func fileFavoritesList(ctx context.Context, s *serverState, userID string) ([]fileFavoriteRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, path, name, kind, created_at
		 FROM file_favorite WHERE user_id = ? ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileFavoriteRow, 0)
	for rows.Next() {
		row, err := fileScanFavorite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func fileFavoriteFindByPath(ctx context.Context, s *serverState, userID, path string) (*fileFavoriteRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	return fileScanFavorite(s.db.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, path, name, kind, created_at
		 FROM file_favorite WHERE user_id = ? AND path = ?`, userID, path))
}

func fileFavoriteCount(ctx context.Context, s *serverState, userID string) (int, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	var total int
	err := s.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_favorite WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func fileFavoriteInsert(ctx context.Context, s *serverState, row fileFavoriteRow) (*fileFavoriteRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	_, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO file_favorite (id, user_id, path, name, kind, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, path) DO UPDATE SET name = excluded.name, kind = excluded.kind`,
		row.ID, row.UserID, row.Path, row.Name, row.Kind, row.CreatedAt)
	if err != nil {
		return nil, err
	}
	return fileFavoriteFindByPath(ctx, s, row.UserID, row.Path)
}

func fileFavoriteRemovePath(ctx context.Context, s *serverState, userID, path string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_favorite WHERE user_id = ? AND path = ?`, userID, path)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func fileUniqueStrings(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, v := range ids {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func fileDeleteByIds(ctx context.Context, s *serverState, table, userID string, ids []string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	unique := fileUniqueStrings(ids)
	var changes int64
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		res, err := s.db.SQL.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE user_id = ? AND id IN (`+placeholders+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func fileFavoritesRemove(ctx context.Context, s *serverState, userID string, ids []string) (int64, error) {
	return fileDeleteByIds(ctx, s, "file_favorite", userID, ids)
}

func fileFavoritesClear(ctx context.Context, s *serverState, userID string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_favorite WHERE user_id = ?`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* --------------------------------- 历史仓储 --------------------------------- */

type fileHistoryRow struct {
	ID       string
	UserID   string
	Path     string
	Name     string
	Kind     string
	OpenedAt int64
}

func fileScanHistory(scanner interface{ Scan(dest ...any) error }) (*fileHistoryRow, error) {
	var row fileHistoryRow
	err := scanner.Scan(&row.ID, &row.UserID, &row.Path, &row.Name, &row.Kind, &row.OpenedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func fileHistoryList(ctx context.Context, s *serverState, userID string, limit int) ([]fileHistoryRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, path, name, kind, opened_at
		 FROM file_history WHERE user_id = ? ORDER BY opened_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileHistoryRow, 0)
	for rows.Next() {
		row, err := fileScanHistory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func fileHistoryUpsert(ctx context.Context, s *serverState, row fileHistoryRow, limit int) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	if limit < 1 {
		limit = 100
	}
	if _, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO file_history (id, user_id, path, name, kind, opened_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, path)
		 DO UPDATE SET name = excluded.name, kind = excluded.kind, opened_at = excluded.opened_at`,
		row.ID, row.UserID, row.Path, row.Name, row.Kind, row.OpenedAt); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx,
		`DELETE FROM file_history
		 WHERE user_id = ?
		   AND id NOT IN (
		     SELECT id FROM file_history WHERE user_id = ? ORDER BY opened_at DESC, id DESC LIMIT ?
		   )`, row.UserID, row.UserID, limit)
	return err
}

func fileHistoryRemove(ctx context.Context, s *serverState, userID string, ids []string) (int64, error) {
	return fileDeleteByIds(ctx, s, "file_history", userID, ids)
}

func fileHistoryClear(ctx context.Context, s *serverState, userID string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_history WHERE user_id = ?`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* --------------------------------- 草稿仓储 --------------------------------- */

type fileDraftRow struct {
	UserID    string
	Path      string
	Hash      string
	Size      int64
	UpdatedAt int64
}

func fileDraftFind(ctx context.Context, s *serverState, userID, path string) (*fileDraftRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	var row fileDraftRow
	err := s.db.SQL.QueryRowContext(ctx,
		`SELECT user_id, path, hash, size, updated_at FROM file_draft WHERE user_id = ? AND path = ?`,
		userID, path).Scan(&row.UserID, &row.Path, &row.Hash, &row.Size, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func fileDraftUpsert(ctx context.Context, s *serverState, row fileDraftRow) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO file_draft (user_id, path, hash, size, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, path)
		 DO UPDATE SET hash = excluded.hash, size = excluded.size, updated_at = excluded.updated_at`,
		row.UserID, row.Path, row.Hash, row.Size, row.UpdatedAt)
	return err
}

func fileDraftRemove(ctx context.Context, s *serverState, userID, path string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_draft WHERE user_id = ? AND path = ?`, userID, path)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func fileDraftRemoveByPathTree(ctx context.Context, s *serverState, userID, path string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx,
		`DELETE FROM file_draft
		 WHERE user_id = ? AND (path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`,
		userID, path, path, path)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* --------------------------------- 历史版本仓储 --------------------------------- */

type fileRevisionRow struct {
	ID        string
	UserID    string
	Path      string
	Name      string
	Hash      string
	Size      int64
	CreatedAt int64
}

func fileUserContentBytesTx(ctx context.Context, tx *sql.Tx, userID string) (int64, error) {
	var total int64
	err := tx.QueryRowContext(ctx,
		`SELECT
		   COALESCE((SELECT SUM(size) FROM file_draft WHERE user_id = ?), 0) +
		   COALESCE((SELECT SUM(size) FROM file_revision WHERE user_id = ?), 0)`,
		userID, userID).Scan(&total)
	return total, err
}

func fileRevisionDeleteIDsTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	for _, idValue := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM file_revision WHERE id = ?`, idValue); err != nil {
			return err
		}
	}
	return nil
}

// fileRevisionPrunePathTx 按单文件保留数量与总字节数淘汰最旧版本。
func fileRevisionPrunePathTx(ctx context.Context, tx *sql.Tx, userID, path string, maxCount int, maxBytes int64) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, size FROM file_revision WHERE user_id = ? AND path = ?
		 ORDER BY created_at DESC, id DESC`, userID, path)
	if err != nil {
		return err
	}
	var remove []string
	kept := 0
	var keptBytes int64
	for rows.Next() {
		var idValue string
		var size int64
		if err := rows.Scan(&idValue, &size); err != nil {
			_ = rows.Close()
			return err
		}
		if kept < maxCount && keptBytes+size <= maxBytes {
			kept++
			keptBytes += size
			continue
		}
		remove = append(remove, idValue)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return fileRevisionDeleteIDsTx(ctx, tx, remove)
}

// fileRevisionPruneUserTx 把单用户草稿 + 历史总占用压到配额以内；extra 表示尚未写入数据库的增量。
func fileRevisionPruneUserTx(ctx context.Context, tx *sql.Tx, userID string, extra int64, maxBytes int64) error {
	total, err := fileUserContentBytesTx(ctx, tx, userID)
	if err != nil {
		return err
	}
	total += extra
	if total <= maxBytes {
		return nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, size FROM file_revision WHERE user_id = ?
		 ORDER BY created_at ASC, id ASC`, userID)
	if err != nil {
		return err
	}
	var remove []string
	for rows.Next() {
		if total <= maxBytes {
			break
		}
		var idValue string
		var size int64
		if err := rows.Scan(&idValue, &size); err != nil {
			_ = rows.Close()
			return err
		}
		remove = append(remove, idValue)
		total -= size
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return fileRevisionDeleteIDsTx(ctx, tx, remove)
}

// fileDraftPrepareQuota 在写入草稿正文前淘汰旧历史版本，并确认单用户配额可容纳新草稿。
func fileDraftPrepareQuota(ctx context.Context, s *serverState, userID, path string, newSize int64) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, _, maxUserBytes := s.fileRevisionLimits()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var oldSize int64
		err := tx.QueryRowContext(ctx,
			`SELECT size FROM file_draft WHERE user_id = ? AND path = ?`, userID, path).Scan(&oldSize)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		delta := newSize - oldSize
		if err := fileRevisionPruneUserTx(ctx, tx, userID, delta, maxUserBytes); err != nil {
			return err
		}
		total, err := fileUserContentBytesTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if total+delta > maxUserBytes {
			return apperr.BadRequest("草稿和历史总空间已满，请先清理部分文件历史")
		}
		return nil
	})
}

func fileRevisionInsert(ctx context.Context, s *serverState, row fileRevisionRow) (bool, error) {
	if err := fileRequireDB(s); err != nil {
		return false, err
	}
	maxCount, maxFileBytes, maxUserBytes := s.fileRevisionLimits()
	if row.Size > maxFileBytes || row.Size > maxUserBytes {
		return false, nil
	}
	stored := false
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO file_revision (id, user_id, path, name, hash, size, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			row.ID, row.UserID, row.Path, row.Name, row.Hash, row.Size, row.CreatedAt); err != nil {
			return err
		}
		if err := fileRevisionPrunePathTx(ctx, tx, row.UserID, row.Path, maxCount, maxFileBytes); err != nil {
			return err
		}
		if err := fileRevisionPruneUserTx(ctx, tx, row.UserID, 0, maxUserBytes); err != nil {
			return err
		}
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM file_revision WHERE id = ?`, row.ID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			stored = false
			return nil
		}
		if err != nil {
			return err
		}
		stored = true
		return nil
	})
	return stored, err
}

func fileRevisionList(ctx context.Context, s *serverState, userID, path string) ([]fileRevisionRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, user_id, path, name, hash, size, created_at
		 FROM file_revision WHERE user_id = ? AND path = ? ORDER BY created_at DESC, id DESC`,
		userID, path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]fileRevisionRow, 0)
	for rows.Next() {
		var row fileRevisionRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.Path, &row.Name, &row.Hash, &row.Size, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func fileRevisionFindOwned(ctx context.Context, s *serverState, userID, idValue string) (*fileRevisionRow, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	var row fileRevisionRow
	err := s.db.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, path, name, hash, size, created_at
		 FROM file_revision WHERE user_id = ? AND id = ?`, userID, idValue).
		Scan(&row.ID, &row.UserID, &row.Path, &row.Name, &row.Hash, &row.Size, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func fileRevisionPaths(ctx context.Context, s *serverState, userID string) ([]string, error) {
	if err := fileRequireDB(s); err != nil {
		return nil, err
	}
	rows, err := s.db.SQL.QueryContext(ctx, `SELECT DISTINCT path FROM file_revision WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out = append(out, path)
	}
	return out, rows.Err()
}

func fileRevisionDeleteById(ctx context.Context, s *serverState, userID, idValue string) error {
	if err := fileRequireDB(s); err != nil {
		return err
	}
	_, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_revision WHERE user_id = ? AND id = ?`, userID, idValue)
	return err
}

func fileRevisionRemoveByPath(ctx context.Context, s *serverState, userID, path string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx, `DELETE FROM file_revision WHERE user_id = ? AND path = ?`, userID, path)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func fileRevisionRemoveByPathTree(ctx context.Context, s *serverState, userID, path string) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx,
		`DELETE FROM file_revision
		 WHERE user_id = ? AND (path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`,
		userID, path, path, path)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const fileMetaTreeSQL = `(path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`

func fileMetaCleanPath(raw string) string {
	raw = strings.TrimRight(raw, "/")
	if raw == "" {
		return "/"
	}
	if !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	if raw == "/" {
		return "/"
	}
	return raw
}

func fileMetaTreeReplace(path, oldPrefix, newPrefix string) string {
	if path == oldPrefix {
		return newPrefix
	}
	return newPrefix + path[len(oldPrefix):]
}

// fileRemoveMetadataForPath 清理指定路径（含目录树）关联的收藏、历史、草稿和历史版本记录及草稿正文。
func (s *serverState) fileRemoveMetadataForPath(ctx context.Context, userID, rawPath string) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return
	}
	path := fileMetaCleanPath(rawPath)
	if path == "/" {
		return
	}
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()
	for _, table := range []string{"file_favorite", "file_history"} {
		_, _ = s.db.SQL.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE user_id = ? AND `+fileMetaTreeSQL,
			userID, path, path, path)
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT path FROM file_draft WHERE user_id = ? AND `+fileMetaTreeSQL,
		userID, path, path, path)
	if err == nil {
		var draftPaths []string
		for rows.Next() {
			var draftPath string
			if rows.Scan(&draftPath) == nil {
				draftPaths = append(draftPaths, draftPath)
			}
		}
		_ = rows.Close()
		for _, draftPath := range draftPaths {
			_ = os.Remove(s.fileDraftContentPath(fileDraftContentKey(userID, draftPath)))
		}
	}
	_, _ = fileDraftRemoveByPathTree(ctx, s, userID, path)
	_, _ = fileRevisionRemoveByPathTree(ctx, s, userID, path)
}

// fileMoveMetadataForPath 把路径（含目录树）关联的元数据迁移到新位置。
func (s *serverState) fileMoveMetadataForPath(ctx context.Context, userID, rawOld, rawNew string) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return
	}
	oldPath := fileMetaCleanPath(rawOld)
	newPath := fileMetaCleanPath(rawNew)
	if oldPath == newPath || oldPath == "/" || newPath == "/" {
		return
	}
	// 防止新路径位于旧路径内部时出现无限/覆盖迁移。
	if fileRelWithin(oldPath, newPath) {
		return
	}
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()

	// 目标位置若存在旧元数据，覆盖语义下应丢弃目标旧记录，避免唯一键冲突。
	for _, table := range []string{"file_favorite", "file_history", "file_draft"} {
		_, _ = s.db.SQL.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE user_id = ? AND `+fileMetaTreeSQL,
			userID, newPath, newPath, newPath)
	}
	_, _ = fileRevisionRemoveByPathTree(ctx, s, userID, newPath)

	// 收藏
	if rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, path, name FROM file_favorite WHERE user_id = ? AND `+fileMetaTreeSQL,
		userID, oldPath, oldPath, oldPath); err == nil {
		type metaRow struct{ id, path, name string }
		var items []metaRow
		for rows.Next() {
			var it metaRow
			if rows.Scan(&it.id, &it.path, &it.name) == nil {
				items = append(items, it)
			}
		}
		_ = rows.Close()
		for _, it := range items {
			next := fileMetaTreeReplace(it.path, oldPath, newPath)
			name := it.name
			if it.path == oldPath {
				name = fileBaseName(next)
			}
			_, _ = s.db.SQL.ExecContext(ctx,
				`UPDATE file_favorite SET path = ?, name = ? WHERE id = ? AND user_id = ?`,
				next, name, it.id, userID)
		}
	}
	// 历史
	if rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, path, name FROM file_history WHERE user_id = ? AND `+fileMetaTreeSQL,
		userID, oldPath, oldPath, oldPath); err == nil {
		type histRow struct{ id, path, name string }
		var items []histRow
		for rows.Next() {
			var it histRow
			if rows.Scan(&it.id, &it.path, &it.name) == nil {
				items = append(items, it)
			}
		}
		_ = rows.Close()
		for _, it := range items {
			next := fileMetaTreeReplace(it.path, oldPath, newPath)
			name := it.name
			if it.path == oldPath {
				name = fileBaseName(next)
			}
			_, _ = s.db.SQL.ExecContext(ctx,
				`UPDATE file_history SET path = ?, name = ? WHERE id = ? AND user_id = ?`,
				next, name, it.id, userID)
		}
	}
	// 草稿：先移动正文文件，再迁移数据库记录
	if rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT path, hash, size, updated_at FROM file_draft WHERE user_id = ? AND `+fileMetaTreeSQL,
		userID, oldPath, oldPath, oldPath); err == nil {
		type draftRow struct {
			path, hash string
			size       int64
			updatedAt  int64
		}
		var items []draftRow
		for rows.Next() {
			var it draftRow
			if rows.Scan(&it.path, &it.hash, &it.size, &it.updatedAt) == nil {
				items = append(items, it)
			}
		}
		_ = rows.Close()
		for _, it := range items {
			next := fileMetaTreeReplace(it.path, oldPath, newPath)
			oldFile := s.fileDraftContentPath(fileDraftContentKey(userID, it.path))
			newFile := s.fileDraftContentPath(fileDraftContentKey(userID, next))
			if data, readErr := os.ReadFile(oldFile); readErr == nil {
				if writeErr := fileContentWriteAtomic(newFile, data); writeErr == nil {
					_ = os.Remove(oldFile)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			_, _ = s.db.SQL.ExecContext(ctx, `DELETE FROM file_draft WHERE user_id = ? AND path = ?`, userID, it.path)
			if _, insertErr := fileDraftInsert(ctx, s, fileDraftRow{
				UserID: userID, Path: next, Hash: it.hash, Size: it.size, UpdatedAt: it.updatedAt,
			}); insertErr != nil {
				// 目标记录已存在时更新为迁移后的草稿
				_ = fileDraftUpsert(ctx, s, fileDraftRow{
					UserID: userID, Path: next, Hash: it.hash, Size: it.size, UpdatedAt: it.updatedAt,
				})
			}
		}
	}
	// 历史版本：仅路径变更，正文按内容哈希共享
	if rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT id, path FROM file_revision WHERE user_id = ? AND `+fileMetaTreeSQL,
		userID, oldPath, oldPath, oldPath); err == nil {
		type revRow struct{ id, path string }
		var items []revRow
		for rows.Next() {
			var it revRow
			if rows.Scan(&it.id, &it.path) == nil {
				items = append(items, it)
			}
		}
		_ = rows.Close()
		for _, it := range items {
			next := fileMetaTreeReplace(it.path, oldPath, newPath)
			_, _ = s.db.SQL.ExecContext(ctx, `UPDATE file_revision SET path = ? WHERE id = ? AND user_id = ?`,
				next, it.id, userID)
		}
	}
}

func fileDraftInsert(ctx context.Context, s *serverState, row fileDraftRow) (int64, error) {
	if err := fileRequireDB(s); err != nil {
		return 0, err
	}
	res, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO file_draft (user_id, path, hash, size, updated_at) VALUES (?, ?, ?, ?, ?)`,
		row.UserID, row.Path, row.Hash, row.Size, row.UpdatedAt)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func fileRemoveExtrasForPath(ctx context.Context, s *serverState, userID, path string) {
	s.fileRemoveMetadataForPath(ctx, userID, path)
}
