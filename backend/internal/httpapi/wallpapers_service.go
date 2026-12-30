package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type mediaWallpaperRow struct {
	ID            string
	UserID        string
	Title         string
	Path          string
	Type          string
	Width         int
	Height        int
	Size          int64
	Visibility    string
	CreatedAt     int64
	UpdatedAt     int64
	DeletedAt     sql.NullInt64
	OwnerName     string
	OwnerUsername string
	Favorite      bool
	FavoriteCount int64
	FavoriteAt    sql.NullInt64
}

type mediaWallpaperPublic struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Type          string `json:"type"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Size          int64  `json:"size"`
	Visibility    string `json:"visibility"`
	OwnerID       string `json:"ownerId"`
	OwnerName     string `json:"ownerName"`
	OwnerUsername string `json:"ownerUsername"`
	Favorite      bool   `json:"favorite"`
	FavoriteCount int    `json:"favoriteCount"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
	URL           string `json:"url"`
	ThumbURL      string `json:"thumbUrl"`
}

type mediaWallpaperSaveResult struct {
	mediaWallpaperPublic
	Duplicate bool `json:"duplicate"`
	Restored  bool `json:"restored"`
}

type mediaWallpaperPage struct {
	Items      []mediaWallpaperPublic `json:"items"`
	Total      int64                  `json:"total"`
	Page       int                    `json:"page"`
	PageSize   int                    `json:"pageSize"`
	NextCursor *string                `json:"nextCursor"`
}

type mediaWallpaperSlots struct {
	Desktop *mediaWallpaperPublic `json:"desktop"`
	Mobile  *mediaWallpaperPublic `json:"mobile"`
}

type mediaWallpaperCopyResult struct {
	Wallpaper mediaWallpaperPublic `json:"wallpaper"`
	Duplicate bool                 `json:"duplicate"`
	Restored  bool                 `json:"restored"`
}

type mediaWallpaperCopyToOwnResult struct {
	Row       *mediaWallpaperRow
	Duplicate bool
	Restored  bool
}

type mediaWallpaperFavoriteResult struct {
	Wallpaper mediaWallpaperPublic `json:"wallpaper"`
	Copied    bool                 `json:"copied"`
}

type mediaWallpaperFavoriteManyResult struct {
	Updated int `json:"updated"`
	Copied  int `json:"copied"`
}

type mediaWallpaperRemoveManyResult struct {
	Removed  int
	OwnerIDs []string
}

type mediaWallpaperRestoreResult struct {
	Restored int64
	OwnerIDs []string
}

type mediaWallpaperPurgeResult struct {
	Purged      int
	OwnerIDs    []string
	SlotUserIDs []string
}

type mediaWallpaperEmptyTrashResult struct {
	Purged      int
	SlotUserIDs []string
}

type mediaWallpaperVisibilityResult struct {
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
}

type mediaWallpaperPatch struct {
	Title      *string
	Type       *string
	Visibility *string
}

type mediaWallpaperPublicRandomItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Type   string `json:"type"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
}

func mediaWallpaperToPublic(row *mediaWallpaperRow) mediaWallpaperPublic {
	return mediaWallpaperPublic{
		ID:            row.ID,
		Title:         row.Title,
		Type:          row.Type,
		Width:         row.Width,
		Height:        row.Height,
		Size:          row.Size,
		Visibility:    row.Visibility,
		OwnerID:       row.UserID,
		OwnerName:     row.OwnerName,
		OwnerUsername: row.OwnerUsername,
		Favorite:      row.Favorite,
		FavoriteCount: int(row.FavoriteCount),
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
		URL:           "/api/wallpapers/file/" + row.ID,
		ThumbURL:      "/api/wallpapers/thumb/" + row.ID + "?v=3",
	}
}

const mediaWallpaperBaseColumns = "id, user_id, title, path, type, width, height, size, visibility, created_at, updated_at, deleted_at"

const mediaWallpaperFavoriteAtExpr = `(SELECT wf.created_at FROM wallpaper_favorite wf WHERE wf.wallpaper_id = w.id AND wf.user_id = ?)`

const mediaWallpaperSelect = `SELECT w.id, w.user_id, w.title, w.path, w.type, w.width, w.height, w.size,
	w.visibility, w.created_at, w.updated_at, w.deleted_at,
	COALESCE(NULLIF(u.display_name, ''), u.username),
	u.username,
	(SELECT COUNT(*) FROM wallpaper_favorite wf WHERE wf.wallpaper_id = w.id),
	EXISTS(SELECT 1 FROM wallpaper_favorite wf WHERE wf.wallpaper_id = w.id AND wf.user_id = ?),
	(SELECT wf.created_at FROM wallpaper_favorite wf WHERE wf.wallpaper_id = w.id AND wf.user_id = ?) AS favorite_at
	FROM wallpaper w
	JOIN user u ON u.id = w.user_id`

func mediaScanWallpaperBase(sc mediaRowScanner) (*mediaWallpaperRow, error) {
	var row mediaWallpaperRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Path, &row.Type,
		&row.Width, &row.Height, &row.Size, &row.Visibility,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func mediaScanWallpaperFull(sc mediaRowScanner) (*mediaWallpaperRow, error) {
	var row mediaWallpaperRow
	var favorite int64
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Path, &row.Type,
		&row.Width, &row.Height, &row.Size, &row.Visibility,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
		&row.OwnerName, &row.OwnerUsername, &row.FavoriteCount,
		&favorite, &row.FavoriteAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.Favorite = favorite != 0
	return &row, nil
}

func mediaScanWallpaperBaseRows(rows *sql.Rows, err error) ([]mediaWallpaperRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]mediaWallpaperRow, 0)
	for rows.Next() {
		row, scanErr := mediaScanWallpaperBase(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func mediaScanWallpaperFullRows(rows *sql.Rows, err error) ([]mediaWallpaperRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]mediaWallpaperRow, 0)
	for rows.Next() {
		row, scanErr := mediaScanWallpaperFull(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func mediaWallpaperFilter(viewerID, scope, wallType string) (string, []any) {
	clauses := []string{"w.deleted_at IS NULL"}
	args := make([]any, 0, 4)
	switch scope {
	case "mine":
		clauses = append(clauses, "w.user_id = ?")
		args = append(args, viewerID)
	case "public":
		clauses = append(clauses, "w.visibility = 'public'")
	case "favorites":
		clauses = append(clauses, "EXISTS(SELECT 1 FROM wallpaper_favorite mine WHERE mine.wallpaper_id = w.id AND mine.user_id = ?)")
		args = append(args, viewerID)
		clauses = append(clauses, "(w.visibility = 'public' OR w.user_id = ?)")
		args = append(args, viewerID)
	}
	if wallType != "" {
		clauses = append(clauses, "w.type = ?")
		args = append(args, wallType)
	}
	return strings.Join(clauses, " AND "), args
}

func mediaWallpaperOrderClause(scope string) string {
	if scope == "favorites" {
		return "ORDER BY favorite_at DESC, w.id DESC"
	}
	return "ORDER BY w.created_at DESC, w.id DESC"
}

func mediaWallpaperListPage(ctx context.Context, q mediaDB, viewerID, scope, wallType string, limit, offset int) ([]mediaWallpaperRow, int64, error) {
	where, filterArgs := mediaWallpaperFilter(viewerID, scope, wallType)
	args := make([]any, 0, len(filterArgs)+4)
	args = append(args, viewerID, viewerID)
	args = append(args, filterArgs...)
	args = append(args, limit, offset)
	rows, err := q.QueryContext(ctx,
		mediaWallpaperSelect+` WHERE `+where+` `+mediaWallpaperOrderClause(scope)+` LIMIT ? OFFSET ?`, args...)
	items, err := mediaScanWallpaperFullRows(rows, err)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM wallpaper w WHERE "+where, filterArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func mediaWallpaperListAfter(ctx context.Context, q mediaDB, viewerID, scope, wallType string, limit int, sortAt int64, cursorID string) ([]mediaWallpaperRow, error) {
	where, filterArgs := mediaWallpaperFilter(viewerID, scope, wallType)
	args := make([]any, 0, len(filterArgs)+5)
	if scope == "favorites" {
		where += ` AND (` + mediaWallpaperFavoriteAtExpr + `, w.id) < (?, ?)`
		args = append(args, filterArgs...)
		args = append(args, viewerID, sortAt, cursorID)
	} else {
		where += ` AND (w.created_at, w.id) < (?, ?)`
		args = append(args, filterArgs...)
		args = append(args, sortAt, cursorID)
	}
	queryArgs := make([]any, 0, len(args)+3)
	queryArgs = append(queryArgs, viewerID, viewerID)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit)
	rows, err := q.QueryContext(ctx,
		mediaWallpaperSelect+` WHERE `+where+` `+mediaWallpaperOrderClause(scope)+` LIMIT ?`, queryArgs...)
	return mediaScanWallpaperFullRows(rows, err)
}

func mediaWallpaperCount(ctx context.Context, q mediaDB, viewerID, scope, wallType string) (int64, error) {
	where, args := mediaWallpaperFilter(viewerID, scope, wallType)
	var total int64
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM wallpaper w WHERE "+where, args...).Scan(&total)
	return total, err
}

func mediaWallpaperCountByOwner(ctx context.Context, q mediaDB, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM wallpaper WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func mediaWallpaperFindForViewer(ctx context.Context, q mediaDB, viewerID, idValue string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperFull(q.QueryRowContext(ctx,
		mediaWallpaperSelect+` WHERE w.id = ? AND w.deleted_at IS NULL`, viewerID, viewerID, idValue))
}

func mediaWallpaperFindOwned(ctx context.Context, q mediaDB, userID, idValue string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperFull(q.QueryRowContext(ctx,
		mediaWallpaperSelect+` WHERE w.user_id = ? AND w.id = ? AND w.deleted_at IS NULL`,
		userID, userID, userID, idValue))
}

func mediaWallpaperFindById(ctx context.Context, q mediaDB, idValue string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		"SELECT "+mediaWallpaperBaseColumns+" FROM wallpaper WHERE id = ? AND deleted_at IS NULL", idValue))
}

func mediaWallpaperFindAnyById(ctx context.Context, q mediaDB, idValue string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		"SELECT "+mediaWallpaperBaseColumns+" FROM wallpaper WHERE id = ?", idValue))
}

func mediaWallpaperFindByOwnerAndPath(ctx context.Context, q mediaDB, userID, path string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND path = ? AND deleted_at IS NULL LIMIT 1`, userID, path))
}

func mediaWallpaperFindAnyByOwnerAndPath(ctx context.Context, q mediaDB, userID, path string) (*mediaWallpaperRow, error) {
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND path = ?
		 ORDER BY created_at DESC, id DESC LIMIT 1`, userID, path))
}

func mediaWallpaperFindAnyByIds(ctx context.Context, q mediaDB, ids []string) ([]mediaWallpaperRow, error) {
	out := make([]mediaWallpaperRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		rows, err := q.QueryContext(ctx,
			"SELECT "+mediaWallpaperBaseColumns+" FROM wallpaper WHERE id IN ("+mediaPlaceholders(len(chunk))+")",
			mediaStringArgs(chunk)...)
		items, err := mediaScanWallpaperBaseRows(rows, err)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	return out, nil
}

func mediaWallpaperRandomOwn(ctx context.Context, q mediaDB, userID, wallType string) (*mediaWallpaperRow, error) {
	if wallType != "" {
		return mediaScanWallpaperBase(q.QueryRowContext(ctx,
			`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
			 WHERE user_id = ? AND type = ? AND deleted_at IS NULL
			 ORDER BY RANDOM() LIMIT 1`, userID, wallType))
	}
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY RANDOM() LIMIT 1`, userID))
}

func mediaWallpaperRandomPublic(ctx context.Context, q mediaDB, wallType string) (*mediaWallpaperRow, error) {
	if wallType != "" {
		return mediaScanWallpaperBase(q.QueryRowContext(ctx,
			`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
			 WHERE visibility = 'public' AND type = ? AND deleted_at IS NULL
			 ORDER BY RANDOM() LIMIT 1`, wallType))
	}
	return mediaScanWallpaperBase(q.QueryRowContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE visibility = 'public' AND deleted_at IS NULL
		 ORDER BY RANDOM() LIMIT 1`))
}

func mediaWallpaperCreate(ctx context.Context, q mediaDB, row mediaWallpaperRow) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO wallpaper
		   (id, user_id, title, path, type, width, height, size, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.UserID, row.Title, row.Path, row.Type, row.Width, row.Height,
		row.Size, row.Visibility, row.CreatedAt, row.UpdatedAt)
	return err
}

func mediaWallpaperRepoUpdate(ctx context.Context, q mediaDB, idValue string, patch mediaWallpaperPatch, now int64) error {
	sets := make([]string, 0, 4)
	args := make([]any, 0, 5)
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		args = append(args, *patch.Title)
	}
	if patch.Type != nil {
		sets = append(sets, "type = ?")
		args = append(args, *patch.Type)
	}
	if patch.Visibility != nil {
		sets = append(sets, "visibility = ?")
		args = append(args, *patch.Visibility)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now, idValue)
	_, err := q.ExecContext(ctx,
		"UPDATE wallpaper SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	return err
}

func mediaWallpaperUpdateManySoftDelete(ctx context.Context, q mediaDB, ownerID string, ids []string, now int64) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+3)
		args = append(args, now, now, ownerID)
		args = append(args, mediaStringArgs(chunk)...)
		res, err := q.ExecContext(ctx,
			`UPDATE wallpaper SET deleted_at = ?, updated_at = ?
			 WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func mediaWallpaperRestoreMany(ctx context.Context, q mediaDB, ownerID string, ids []string) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, ownerID)
		args = append(args, mediaStringArgs(chunk)...)
		res, err := q.ExecContext(ctx,
			`UPDATE wallpaper SET deleted_at = NULL
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func mediaWallpaperPurgeMany(ctx context.Context, q mediaDB, ownerID string, ids []string) ([]mediaWallpaperRow, error) {
	removed := make([]mediaWallpaperRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, ownerID)
		args = append(args, mediaStringArgs(chunk)...)
		rows, err := q.QueryContext(ctx,
			`DELETE FROM wallpaper
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)
			 RETURNING `+mediaWallpaperBaseColumns, args...)
		items, err := mediaScanWallpaperBaseRows(rows, err)
		if err != nil {
			return nil, err
		}
		removed = append(removed, items...)
	}
	return removed, nil
}

func mediaWallpaperSoftDelete(ctx context.Context, q mediaDB, ownerID, idValue string, now int64) error {
	_, err := q.ExecContext(ctx,
		"UPDATE wallpaper SET deleted_at = ?, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL",
		now, now, ownerID, idValue)
	return err
}

func mediaWallpaperRestoreSingle(ctx context.Context, q mediaDB, ownerID, idValue string, now int64) error {
	_, err := q.ExecContext(ctx,
		"UPDATE wallpaper SET deleted_at = NULL, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL",
		now, ownerID, idValue)
	return err
}

func mediaWallpaperListTrashPage(ctx context.Context, q mediaDB, userID string, limit, offset int) ([]mediaWallpaperRow, int64, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		 ORDER BY deleted_at DESC, id DESC LIMIT ? OFFSET ?`, userID, limit, offset)
	items, err := mediaScanWallpaperBaseRows(rows, err)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL", userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func mediaWallpaperListTrashAfter(ctx context.Context, q mediaDB, userID string, deletedAt int64, idValue string, limit int) ([]mediaWallpaperRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		   AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
		 ORDER BY deleted_at DESC, id DESC LIMIT ?`, userID, deletedAt, deletedAt, idValue, limit)
	return mediaScanWallpaperBaseRows(rows, err)
}

func mediaWallpaperCountTrash(ctx context.Context, q mediaDB, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL", userID).Scan(&total)
	return total, err
}

func mediaWallpaperFindAllTrash(ctx context.Context, q mediaDB, userID string) ([]mediaWallpaperRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaWallpaperBaseColumns+` FROM wallpaper
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		 ORDER BY deleted_at DESC, id DESC`, userID)
	return mediaScanWallpaperBaseRows(rows, err)
}

func mediaWallpaperEmptyTrash(ctx context.Context, q mediaDB, userID string) ([]mediaWallpaperRow, error) {
	rows, err := q.QueryContext(ctx,
		`DELETE FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL
		 RETURNING `+mediaWallpaperBaseColumns, userID)
	return mediaScanWallpaperBaseRows(rows, err)
}

func mediaWallpaperFindSlotUsersMany(ctx context.Context, q mediaDB, wallpaperIDs []string) (map[string][]string, error) {
	result := make(map[string]map[string]bool)
	for _, chunk := range batch.Chunk(wallpaperIDs, batch.InternalBatchSize) {
		placeholders := mediaPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)*2)
		args = append(args, mediaStringArgs(chunk)...)
		args = append(args, mediaStringArgs(chunk)...)
		rows, err := q.QueryContext(ctx,
			`SELECT id, desktop_wallpaper_id, mobile_wallpaper_id FROM user
			 WHERE desktop_wallpaper_id IN (`+placeholders+`)
			    OR mobile_wallpaper_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid string
			var desktop, mobile sql.NullString
			if err := rows.Scan(&uid, &desktop, &mobile); err != nil {
				_ = rows.Close()
				return nil, err
			}
			for _, slot := range []sql.NullString{desktop, mobile} {
				if !slot.Valid || slot.String == "" {
					continue
				}
				if result[slot.String] == nil {
					result[slot.String] = make(map[string]bool)
				}
				result[slot.String][uid] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	out := make(map[string][]string, len(result))
	for idValue, users := range result {
		list := make([]string, 0, len(users))
		for uid := range users {
			list = append(list, uid)
		}
		out[idValue] = list
	}
	return out, nil
}

func (s *serverState) mediaWallpaperSlotUsers(ctx context.Context, idValue string) ([]string, error) {
	m, err := mediaWallpaperFindSlotUsersMany(ctx, s.db.SQL, []string{idValue})
	if err != nil {
		return nil, err
	}
	return m[idValue], nil
}

func mediaWallpaperCanView(ctx context.Context, q mediaDB, row *mediaWallpaperRow, viewerID string) (bool, error) {
	return row.UserID == viewerID || row.Visibility == "public", nil
}

func (s *serverState) mediaWallpaperFullFallback(ctx context.Context, q mediaDB, viewerID string, row *mediaWallpaperRow) (*mediaWallpaperRow, error) {
	if row == nil {
		return nil, nil
	}
	full, err := mediaWallpaperFindForViewer(ctx, q, viewerID, row.ID)
	if err != nil {
		return nil, err
	}
	if full != nil {
		return full, nil
	}
	copyRow := *row
	var username, displayName string
	err = q.QueryRowContext(ctx, "SELECT username, display_name FROM user WHERE id = ?", row.UserID).
		Scan(&username, &displayName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if strings.TrimSpace(displayName) == "" {
		copyRow.OwnerName = username
	} else {
		copyRow.OwnerName = displayName
	}
	copyRow.OwnerUsername = username
	return &copyRow, nil
}

func (s *serverState) mediaWallpaperRequireOwned(ctx context.Context, userID, idValue string) (*mediaWallpaperRow, error) {
	row, err := mediaWallpaperFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("壁纸不存在")
	}
	return row, nil
}

func (s *serverState) mediaWallpaperRequireVisibleQ(ctx context.Context, q mediaDB, userID, idValue string) (*mediaWallpaperRow, error) {
	row, err := mediaWallpaperFindForViewer(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("壁纸不存在")
	}
	ok, err := mediaWallpaperCanView(ctx, q, row, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.NotFound("壁纸不存在")
	}
	return row, nil
}

func (s *serverState) mediaWallpaperRequireVisible(ctx context.Context, userID, idValue string) (*mediaWallpaperRow, error) {
	return s.mediaWallpaperRequireVisibleQ(ctx, s.db.SQL, userID, idValue)
}

func mediaValidateWallpaperType(value string) (string, error) {
	if value != "desktop" && value != "mobile" {
		return "", apperr.BadRequest("壁纸类型不正确")
	}
	return value, nil
}

func mediaValidateWallpaperVisibility(value string) (string, error) {
	if value != "public" && value != "private" {
		return "", apperr.BadRequest("壁纸可见性不正确")
	}
	return value, nil
}

func (s *serverState) mediaWallpaperAssertCanCreate(ctx context.Context, q mediaDB, userID string, count int) error {
	if count <= 0 {
		return nil
	}
	cfg := s.config.Get()
	existing, err := mediaWallpaperCountByOwner(ctx, q, userID)
	if err != nil {
		return err
	}
	if existing+int64(count) > int64(cfg.Limits.Wallpapers.Count) {
		return apperr.BadRequest(fmt.Sprintf("壁纸数量已达上限（%d 张），回收站中的壁纸也占用配额，请清空回收站或彻底删除旧壁纸", cfg.Limits.Wallpapers.Count))
	}
	return nil
}

/* --------------------------------- 壁纸服务 --------------------------------- */

func (s *serverState) mediaWallpaperCounts(ctx context.Context, userID string) (int64, error) {
	return mediaWallpaperCountTrash(ctx, s.db.SQL, userID)
}

func (s *serverState) mediaWallpaperList(ctx context.Context, userID, scope, wallType string, page, pageSize int, rawCursor string) (*mediaWallpaperPage, error) {
	if scope == "" {
		scope = "mine"
	}
	if scope != "mine" && scope != "public" && scope != "favorites" {
		return nil, apperr.BadRequest("壁纸筛选范围不正确")
	}
	size := s.mediaEffectivePageSize(pageSize)
	typeScope := wallType
	if typeScope == "" {
		typeScope = "all"
	}
	cursorScope := "wallpapers:v2:" + scope + ":" + typeScope
	sortAt := func(row mediaWallpaperRow) int64 {
		if scope == "favorites" {
			if row.FavoriteAt.Valid {
				return row.FavoriteAt.Int64
			}
			return 0
		}
		return row.CreatedAt
	}
	if rawCursor != "" {
		curSortAt, curID, err := mediaCursorIntString(rawCursor, cursorScope)
		if err != nil {
			return nil, err
		}
		rows, err := mediaWallpaperListAfter(ctx, s.db.SQL, userID, scope, wallType, size+1, curSortAt, curID)
		if err != nil {
			return nil, err
		}
		pageResult, err := cursor.ToCursorPage(rows, size, func(row mediaWallpaperRow) (string, error) {
			return cursor.Encode(cursorScope, []cursor.Value{sortAt(row), row.ID})
		})
		if err != nil {
			return nil, err
		}
		total, err := mediaWallpaperCount(ctx, s.db.SQL, userID, scope, wallType)
		if err != nil {
			return nil, err
		}
		items := make([]mediaWallpaperPublic, 0, len(pageResult.Items))
		for i := range pageResult.Items {
			items = append(items, mediaWallpaperToPublic(&pageResult.Items[i]))
		}
		return &mediaWallpaperPage{Items: items, Total: total, Page: 1, PageSize: size, NextCursor: pageResult.NextCursor}, nil
	}
	if page < 1 {
		page = 1
	}
	rows, total, err := mediaWallpaperListPage(ctx, s.db.SQL, userID, scope, wallType, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	items := make([]mediaWallpaperPublic, 0, len(rows))
	for i := range rows {
		items = append(items, mediaWallpaperToPublic(&rows[i]))
	}
	var next *string
	if int64(page*size) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(cursorScope, []cursor.Value{sortAt(last), last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	return &mediaWallpaperPage{Items: items, Total: total, Page: page, PageSize: size, NextCursor: next}, nil
}

// mediaWallpaperClearSlot 只在槽位仍指向预期壁纸时清空，避免读路径自愈与
// 并发的设置槽位请求交错时误清掉刚写入的新壁纸。
func mediaWallpaperClearSlot(ctx context.Context, q mediaDB, userID, typ, expectedID string) error {
	column := "desktop_wallpaper_id"
	if typ == "mobile" {
		column = "mobile_wallpaper_id"
	}
	_, err := q.ExecContext(ctx,
		"UPDATE user SET "+column+" = NULL WHERE id = ? AND "+column+" = ?", userID, expectedID)
	return err
}

func mediaWallpaperSetSlotValue(ctx context.Context, q mediaDB, userID, typ string, wallpaperID *string) error {
	column := "desktop_wallpaper_id"
	if typ == "mobile" {
		column = "mobile_wallpaper_id"
	}
	var value any
	if wallpaperID != nil {
		value = *wallpaperID
	}
	_, err := q.ExecContext(ctx, "UPDATE user SET "+column+" = ? WHERE id = ?", value, userID)
	return err
}

func (s *serverState) mediaWallpaperSlotsFor(ctx context.Context, q mediaDB, userID string) (*mediaWallpaperSlots, error) {
	var desktopID, mobileID sql.NullString
	err := q.QueryRowContext(ctx,
		"SELECT desktop_wallpaper_id, mobile_wallpaper_id FROM user WHERE id = ?", userID).
		Scan(&desktopID, &mobileID)
	if errors.Is(err, sql.ErrNoRows) {
		return &mediaWallpaperSlots{}, nil
	}
	if err != nil {
		return nil, err
	}
	resolve := func(raw sql.NullString, typ string) (*mediaWallpaperPublic, error) {
		if !raw.Valid || raw.String == "" {
			return nil, nil
		}
		row, err := mediaWallpaperFindForViewer(ctx, q, userID, raw.String)
		if err != nil {
			return nil, err
		}
		if row == nil {
			if err := mediaWallpaperClearSlot(ctx, q, userID, typ, raw.String); err != nil {
				return nil, err
			}
			return nil, nil
		}
		ok, err := mediaWallpaperCanView(ctx, q, row, userID)
		if err != nil {
			return nil, err
		}
		if !ok || row.Type != typ {
			if err := mediaWallpaperClearSlot(ctx, q, userID, typ, raw.String); err != nil {
				return nil, err
			}
			return nil, nil
		}
		pub := mediaWallpaperToPublic(row)
		return &pub, nil
	}
	desktop, err := resolve(desktopID, "desktop")
	if err != nil {
		return nil, err
	}
	mobile, err := resolve(mobileID, "mobile")
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperSlots{Desktop: desktop, Mobile: mobile}, nil
}

func (s *serverState) mediaWallpaperSlots(ctx context.Context, userID string) (*mediaWallpaperSlots, error) {
	return s.mediaWallpaperSlotsFor(ctx, s.db.SQL, userID)
}

func (s *serverState) mediaWallpaperNotifySlots(ctx context.Context, userID string) (*mediaWallpaperSlots, error) {
	slots, err := s.mediaWallpaperSlots(ctx, userID)
	if err != nil {
		return nil, err
	}
	s.pushToUser(userID, "user", map[string]any{"kind": "wallpaper-slots", "slots": slots})
	return slots, nil
}

func (s *serverState) mediaWallpaperSetSlot(ctx context.Context, userID, typ string, wallpaperID *string) (*mediaWallpaperSlots, error) {
	if wallpaperID != nil {
		row, err := s.mediaWallpaperRequireVisible(ctx, userID, *wallpaperID)
		if err != nil {
			return nil, err
		}
		if row.Type != typ {
			return nil, apperr.BadRequest("壁纸类型不匹配")
		}
	}
	if err := mediaWallpaperSetSlotValue(ctx, s.db.SQL, userID, typ, wallpaperID); err != nil {
		return nil, err
	}
	slots, err := s.mediaWallpaperSlots(ctx, userID)
	if err != nil {
		return nil, err
	}
	s.pushToUser(userID, "user", map[string]any{"kind": "wallpaper-slots", "slots": slots})
	return slots, nil
}

func (s *serverState) mediaWallpaperRandom(ctx context.Context, userID, wallType string) (*mediaWallpaperPublic, error) {
	row, err := mediaWallpaperRandomOwn(ctx, s.db.SQL, userID, wallType)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	full, err := s.mediaWallpaperFullFallback(ctx, s.db.SQL, userID, row)
	if err != nil {
		return nil, err
	}
	pub := mediaWallpaperToPublic(full)
	return &pub, nil
}

func (s *serverState) mediaWallpaperPublicRandom(ctx context.Context, wallType string) (*mediaWallpaperPublicRandomItem, error) {
	row, err := mediaWallpaperRandomPublic(ctx, s.db.SQL, wallType)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	return &mediaWallpaperPublicRandomItem{
		ID:     row.ID,
		Title:  row.Title,
		Type:   row.Type,
		Width:  row.Width,
		Height: row.Height,
		Size:   row.Size,
		URL:    "/api/public/wallpapers/" + row.ID + "/file",
	}, nil
}

func (s *serverState) mediaWallpaperPublicFile(ctx context.Context, idValue string) (string, string, error) {
	row, err := mediaWallpaperFindById(ctx, s.db.SQL, idValue)
	if err != nil {
		return "", "", err
	}
	if row == nil || row.Visibility != "public" || !library.IsBlobHash(row.Path) {
		return "", "", apperr.NotFound("壁纸不存在")
	}
	filePath := s.paths.BlobPath(row.Path)
	return filePath, s.mediaDetectBlobMime(ctx, row.Path, ""), nil
}

func (s *serverState) mediaWallpaperSave(ctx context.Context, userID string, buffer []byte, contentType, title string, typeArg *string, visibility string) (*mediaWallpaperSaveResult, error) {
	if len(buffer) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	cfg := s.config.Get()
	if int64(len(buffer)) > cfg.Uploads.Wallpaper {
		return nil, apperr.BadRequest("图片大小超过系统限制")
	}
	declared := contentType
	if i := strings.IndexByte(declared, ';'); i >= 0 {
		declared = declared[:i]
	}
	declared = strings.ToLower(strings.TrimSpace(declared))
	if declared != "" && !strings.HasPrefix(declared, "image/") && declared != "application/octet-stream" {
		return nil, apperr.BadRequest("只支持图片文件")
	}
	wallVisibility, err := mediaValidateWallpaperVisibility(visibility)
	if err != nil {
		return nil, err
	}
	if mediaIsUnsupportedImage(buffer) {
		return nil, apperr.BadRequestCode("只支持 PNG/JPG/GIF/WebP/BMP", "UNSUPPORTED_IMAGE_FORMAT")
	}
	dimensions, err := imageutil.ReadImageMeta(buffer)
	if err != nil || dimensions == nil {
		return nil, apperr.BadRequest("无法识别图片，请上传 JPG/PNG/WebP 等格式")
	}
	if dimensions.Width <= 0 || dimensions.Height <= 0 {
		return nil, apperr.BadRequest("图片尺寸不正确")
	}
	if int64(dimensions.Width)*int64(dimensions.Height) > 80_000_000 {
		return nil, apperr.BadRequest("图片尺寸过大")
	}
	format, ok := imageutil.HostedMime(dimensions.Type)
	if !ok {
		return nil, apperr.BadRequest("不支持的图片格式")
	}
	wallType := ""
	if typeArg != nil && *typeArg != "" {
		wallType, err = mediaValidateWallpaperType(*typeArg)
		if err != nil {
			return nil, err
		}
	} else if dimensions.Width >= dimensions.Height {
		wallType = "desktop"
	} else {
		wallType = "mobile"
	}
	itemTitle := truncateString(strings.TrimSpace(title), 100)
	fallbackTitle := itemTitle
	if fallbackTitle == "" {
		fallbackTitle = "未命名壁纸"
	}

	hash := library.HashBuffer(buffer)
	existing, err := mediaWallpaperFindByOwnerAndPath(ctx, s.db.SQL, userID, hash)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		full, err := s.mediaWallpaperFullFallback(ctx, s.db.SQL, userID, existing)
		if err != nil {
			return nil, err
		}
		return &mediaWallpaperSaveResult{mediaWallpaperPublic: mediaWallpaperToPublic(full), Duplicate: true, Restored: false}, nil
	}

	trashed, err := mediaWallpaperFindAnyByOwnerAndPath(ctx, s.db.SQL, userID, hash)
	if err != nil {
		return nil, err
	}
	if trashed != nil {
		now := timeutil.NowMs()
		if err := mediaWallpaperRestoreSingle(ctx, s.db.SQL, userID, trashed.ID, now); err != nil {
			return nil, err
		}
		patch := mediaWallpaperPatch{Title: &fallbackTitle, Type: &wallType, Visibility: &wallVisibility}
		if err := mediaWallpaperRepoUpdate(ctx, s.db.SQL, trashed.ID, patch, now); err != nil {
			return nil, err
		}
		full, err := s.mediaWallpaperFullFallback(ctx, s.db.SQL, userID, trashed)
		if err != nil {
			return nil, err
		}
		return &mediaWallpaperSaveResult{mediaWallpaperPublic: mediaWallpaperToPublic(full), Duplicate: true, Restored: true}, nil
	}

	if err := s.mediaWallpaperAssertCanCreate(ctx, s.db.SQL, userID, 1); err != nil {
		return nil, err
	}
	stored, err := s.lib.StoreBuffer(ctx, buffer, format.Mime)
	if err != nil {
		return nil, err
	}
	newID := id.New()
	now := timeutil.NowMs()
	if err := s.lib.SetRef(ctx, "wallpaper", newID, userID, stored.Hash); err != nil {
		return nil, err
	}
	if err := s.mediaWallpaperAssertCanCreate(ctx, s.db.SQL, userID, 1); err != nil {
		_ = s.lib.RemoveRef(ctx, "wallpaper", newID)
		return nil, err
	}
	row := mediaWallpaperRow{
		ID: newID, UserID: userID, Title: fallbackTitle, Path: stored.Hash, Type: wallType,
		Width: dimensions.Width, Height: dimensions.Height, Size: int64(len(buffer)),
		Visibility: wallVisibility, CreatedAt: now, UpdatedAt: now,
	}
	if err := mediaWallpaperCreate(ctx, s.db.SQL, row); err != nil {
		_ = s.lib.RemoveRef(ctx, "wallpaper", newID)
		raced, findErr := mediaWallpaperFindByOwnerAndPath(ctx, s.db.SQL, userID, stored.Hash)
		if findErr == nil && raced != nil {
			full, fullErr := s.mediaWallpaperFullFallback(ctx, s.db.SQL, userID, raced)
			if fullErr == nil && full != nil {
				return &mediaWallpaperSaveResult{mediaWallpaperPublic: mediaWallpaperToPublic(full), Duplicate: true, Restored: false}, nil
			}
		}
		return nil, err
	}
	full, err := s.mediaWallpaperFullFallback(ctx, s.db.SQL, userID, &row)
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperSaveResult{mediaWallpaperPublic: mediaWallpaperToPublic(full), Duplicate: false, Restored: false}, nil
}

func (s *serverState) mediaWallpaperCopyToOwnTx(ctx context.Context, tx *sql.Tx, userID string, source *mediaWallpaperRow) (*mediaWallpaperCopyToOwnResult, error) {
	existing, err := mediaWallpaperFindByOwnerAndPath(ctx, tx, userID, source.Path)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		// 已有同内容副本时，把类型对齐到本次复制的来源，避免“复制并应用”落到错误的槽位。
		if existing.Type != source.Type {
			now := timeutil.NowMs()
			typ := source.Type
			if err := mediaWallpaperRepoUpdate(ctx, tx, existing.ID, mediaWallpaperPatch{Type: &typ}, now); err != nil {
				return nil, err
			}
			existing.Type = typ
			existing.UpdatedAt = now
		}
		full, err := s.mediaWallpaperFullFallback(ctx, tx, userID, existing)
		if err != nil {
			return nil, err
		}
		return &mediaWallpaperCopyToOwnResult{Row: full, Duplicate: true, Restored: false}, nil
	}
	trashed, err := mediaWallpaperFindAnyByOwnerAndPath(ctx, tx, userID, source.Path)
	if err != nil {
		return nil, err
	}
	if trashed != nil {
		now := timeutil.NowMs()
		if err := mediaWallpaperRestoreSingle(ctx, tx, userID, trashed.ID, now); err != nil {
			return nil, err
		}
		title := source.Title
		typ := source.Type
		visibility := "private"
		patch := mediaWallpaperPatch{Title: &title, Type: &typ, Visibility: &visibility}
		if err := mediaWallpaperRepoUpdate(ctx, tx, trashed.ID, patch, now); err != nil {
			return nil, err
		}
		full, err := s.mediaWallpaperFullFallback(ctx, tx, userID, trashed)
		if err != nil {
			return nil, err
		}
		return &mediaWallpaperCopyToOwnResult{Row: full, Duplicate: false, Restored: true}, nil
	}
	if err := s.mediaWallpaperAssertCanCreate(ctx, tx, userID, 1); err != nil {
		return nil, err
	}
	newID := id.New()
	if err := s.lib.SetRefTx(ctx, tx, "wallpaper", newID, userID, source.Path); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	row := mediaWallpaperRow{
		ID: newID, UserID: userID, Title: source.Title, Path: source.Path, Type: source.Type,
		Width: source.Width, Height: source.Height, Size: source.Size,
		Visibility: "private", CreatedAt: now, UpdatedAt: now,
	}
	if err := mediaWallpaperCreate(ctx, tx, row); err != nil {
		return nil, err
	}
	full, err := s.mediaWallpaperFullFallback(ctx, tx, userID, &row)
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperCopyToOwnResult{Row: full, Duplicate: false, Restored: false}, nil
}

func (s *serverState) mediaWallpaperCopyToOwn(ctx context.Context, userID string, source *mediaWallpaperRow) (*mediaWallpaperCopyToOwnResult, error) {
	var res *mediaWallpaperCopyToOwnResult
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = s.mediaWallpaperCopyToOwnTx(ctx, tx, userID, source)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *serverState) mediaWallpaperUpdate(ctx context.Context, userID, idValue string, input mediaWallpaperPatch) (*mediaWallpaperPublic, error) {
	if _, err := s.mediaWallpaperRequireOwned(ctx, userID, idValue); err != nil {
		return nil, err
	}
	next := mediaWallpaperPatch{}
	if input.Title != nil {
		title := truncateString(strings.TrimSpace(*input.Title), 100)
		if title == "" {
			return nil, apperr.BadRequest("标题不能为空")
		}
		next.Title = &title
	}
	if input.Type != nil {
		typ, err := mediaValidateWallpaperType(*input.Type)
		if err != nil {
			return nil, err
		}
		next.Type = &typ
	}
	if input.Visibility != nil {
		visibility, err := mediaValidateWallpaperVisibility(*input.Visibility)
		if err != nil {
			return nil, err
		}
		next.Visibility = &visibility
	}
	if next.Title == nil && next.Type == nil && next.Visibility == nil {
		return nil, apperr.BadRequest("没有需要修改的内容")
	}
	now := timeutil.NowMs()
	if err := mediaWallpaperRepoUpdate(ctx, s.db.SQL, idValue, next, now); err != nil {
		return nil, err
	}
	full, err := mediaWallpaperFindForViewer(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return nil, err
	}
	if full == nil {
		return nil, apperr.NotFound("壁纸不存在")
	}
	pub := mediaWallpaperToPublic(full)
	return &pub, nil
}

func (s *serverState) mediaWallpaperRemove(ctx context.Context, userID, idValue string) (string, error) {
	row, err := mediaWallpaperFindAnyById(ctx, s.db.SQL, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", apperr.NotFound("壁纸不存在")
	}
	if row.UserID != userID {
		return "", apperr.Forbidden("只能删除自己的壁纸")
	}
	if err := mediaWallpaperSoftDelete(ctx, s.db.SQL, row.UserID, idValue, timeutil.NowMs()); err != nil {
		return "", err
	}
	return row.UserID, nil
}

func (s *serverState) mediaWallpaperFile(ctx context.Context, userID, idValue string) (string, string, string, error) {
	row, err := mediaWallpaperFindForViewer(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return "", "", "", err
	}
	canViewRow := false
	if row != nil {
		canViewRow, err = mediaWallpaperCanView(ctx, s.db.SQL, row, userID)
		if err != nil {
			return "", "", "", err
		}
	}
	if row == nil || !canViewRow {
		anyRow, err := mediaWallpaperFindAnyById(ctx, s.db.SQL, idValue)
		if err != nil {
			return "", "", "", err
		}
		if anyRow == nil || anyRow.UserID != userID {
			return "", "", "", apperr.NotFound("壁纸不存在")
		}
		row = anyRow
	}
	if !library.IsBlobHash(row.Path) {
		return "", "", "", apperr.NotFound("壁纸文件不存在")
	}
	filePath := s.paths.BlobPath(row.Path)
	mime := s.mediaDetectBlobMime(ctx, row.Path, "")
	return filePath, row.Path, mime, nil
}

func (s *serverState) mediaWallpaperThumbnail(ctx context.Context, userID, idValue string) (string, error) {
	row, err := mediaWallpaperFindForViewer(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return "", err
	}
	canViewRow := false
	if row != nil {
		canViewRow, err = mediaWallpaperCanView(ctx, s.db.SQL, row, userID)
		if err != nil {
			return "", err
		}
	}
	if row == nil || !canViewRow {
		anyRow, err := mediaWallpaperFindAnyById(ctx, s.db.SQL, idValue)
		if err != nil {
			return "", err
		}
		if anyRow == nil || anyRow.UserID != userID {
			return "", apperr.NotFound("壁纸不存在")
		}
		row = anyRow
	}
	if !library.IsBlobHash(row.Path) {
		return "", apperr.NotFound("壁纸文件不存在")
	}
	target := filepath.Join(s.paths.ThumbnailsDir, "wallpapers", row.Path+"-v3.webp")
	return imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:          s.paths.BlobPath(row.Path),
		Target:          target,
		Size:            thumbnailSizeWallpaper,
		Fit:             "inside",
		Quality:         82,
		FailMessage:     "无法生成缩略图",
		OversizeMessage: "图片尺寸过大，无法生成缩略图",
	})
}

func (s *serverState) mediaWallpaperFavoriteTx(ctx context.Context, tx *sql.Tx, userID, idValue string, favorite bool) (*mediaWallpaperFavoriteResult, bool, error) {
	if !favorite {
		// 取消收藏不应依赖对方壁纸仍然可见：对方设为私密后用户也要能清掉自己的收藏记录。
		row, err := mediaWallpaperFindAnyById(ctx, tx, idValue)
		if err != nil {
			return nil, false, err
		}
		if row == nil {
			return nil, false, apperr.NotFound("壁纸不存在")
		}
		// 收藏记录指向本人的副本；同时兼容旧调用仍用原壁纸 ID 取消收藏，
		// 因此一并清理该内容对应本人副本的收藏记录。
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM wallpaper_favorite
			 WHERE user_id = ?
			   AND (wallpaper_id = ? OR wallpaper_id IN (
			       SELECT id FROM wallpaper WHERE user_id = ? AND path = ?
			   ))`,
			userID, idValue, userID, row.Path); err != nil {
			return nil, false, err
		}
		full, err := s.mediaWallpaperFullFallback(ctx, tx, userID, row)
		if err != nil {
			return nil, false, err
		}
		return &mediaWallpaperFavoriteResult{Wallpaper: mediaWallpaperToPublic(full), Copied: false}, false, nil
	}
	row, err := s.mediaWallpaperRequireVisibleQ(ctx, tx, userID, idValue)
	if err != nil {
		return nil, false, err
	}
	copied := false
	favoriteRow := row
	if row.UserID != userID {
		res, err := s.mediaWallpaperCopyToOwnTx(ctx, tx, userID, row)
		if err != nil {
			return nil, false, err
		}
		copied = !res.Duplicate
		favoriteRow = res.Row
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO wallpaper_favorite (user_id, wallpaper_id, created_at)
		 VALUES (?, ?, ?) ON CONFLICT (user_id, wallpaper_id) DO NOTHING`,
		userID, favoriteRow.ID, timeutil.NowMs()); err != nil {
		return nil, false, err
	}
	full, err := s.mediaWallpaperFullFallback(ctx, tx, userID, favoriteRow)
	if err != nil {
		return nil, false, err
	}
	return &mediaWallpaperFavoriteResult{Wallpaper: mediaWallpaperToPublic(full), Copied: copied}, copied, nil
}

func (s *serverState) mediaWallpaperFavorite(ctx context.Context, userID, idValue string, favorite bool) (*mediaWallpaperFavoriteResult, error) {
	var result *mediaWallpaperFavoriteResult
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		res, _, err := s.mediaWallpaperFavoriteTx(ctx, tx, userID, idValue, favorite)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *serverState) mediaWallpaperCopy(ctx context.Context, userID, idValue string) (*mediaWallpaperCopyResult, error) {
	row, err := s.mediaWallpaperRequireVisible(ctx, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row.UserID == userID {
		return &mediaWallpaperCopyResult{Wallpaper: mediaWallpaperToPublic(row), Duplicate: true, Restored: false}, nil
	}
	res, err := s.mediaWallpaperCopyToOwn(ctx, userID, row)
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperCopyResult{Wallpaper: mediaWallpaperToPublic(res.Row), Duplicate: res.Duplicate, Restored: res.Restored}, nil
}

func (s *serverState) mediaWallpaperFavoriteMany(ctx context.Context, userID string, ids []string, favorite bool) (*mediaWallpaperFavoriteManyResult, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张壁纸"); err != nil {
		return nil, err
	}
	copied := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, idValue := range unique {
			_, didCopy, err := s.mediaWallpaperFavoriteTx(ctx, tx, userID, idValue, favorite)
			if err != nil {
				return err
			}
			if didCopy {
				copied++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperFavoriteManyResult{Updated: len(unique), Copied: copied}, nil
}

func (s *serverState) mediaWallpaperRemoveMany(ctx context.Context, userID string, ids []string) (*mediaWallpaperRemoveManyResult, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张壁纸"); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	var ownerIDs []string
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := mediaWallpaperFindAnyByIds(ctx, tx, unique)
		if err != nil {
			return err
		}
		byID := make(map[string]*mediaWallpaperRow, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}
		idsByOwner := make(map[string][]string)
		ownerSeen := make(map[string]bool)
		for _, idValue := range unique {
			row := byID[idValue]
			// 多端并发下部分条目可能已被删除或彻底清空：跳过失效/非本人/已在回收站的条目，
			// 其余正常删除，避免一条失效导致整批失败。
			if row == nil || row.UserID != userID || row.DeletedAt.Valid {
				continue
			}
			if !ownerSeen[row.UserID] {
				ownerSeen[row.UserID] = true
				ownerIDs = append(ownerIDs, row.UserID)
			}
			idsByOwner[row.UserID] = append(idsByOwner[row.UserID], idValue)
		}
		for _, owner := range ownerIDs {
			changed, err := mediaWallpaperUpdateManySoftDelete(ctx, tx, owner, idsByOwner[owner], now)
			if err != nil {
				return err
			}
			removed += int(changed)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperRemoveManyResult{Removed: removed, OwnerIDs: ownerIDs}, nil
}

func (s *serverState) mediaWallpaperTrashList(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*mediaWallpaperPage, error) {
	size := s.mediaEffectivePageSize(pageSize)
	if rawCursor != "" {
		deletedAt, idValue, err := mediaCursorIntString(rawCursor, "wallpapers:trash")
		if err != nil {
			return nil, err
		}
		rows, err := mediaWallpaperListTrashAfter(ctx, s.db.SQL, userID, deletedAt, idValue, size+1)
		if err != nil {
			return nil, err
		}
		pageResult, err := cursor.ToCursorPage(rows, size, func(row mediaWallpaperRow) (string, error) {
			return cursor.Encode("wallpapers:trash", []cursor.Value{row.DeletedAt.Int64, row.ID})
		})
		if err != nil {
			return nil, err
		}
		total, err := mediaWallpaperCountTrash(ctx, s.db.SQL, userID)
		if err != nil {
			return nil, err
		}
		items := make([]mediaWallpaperPublic, 0, len(pageResult.Items))
		for i := range pageResult.Items {
			items = append(items, mediaWallpaperToPublic(&pageResult.Items[i]))
		}
		return &mediaWallpaperPage{Items: items, Total: total, Page: 1, PageSize: size, NextCursor: pageResult.NextCursor}, nil
	}
	if page < 1 {
		page = 1
	}
	rows, total, err := mediaWallpaperListTrashPage(ctx, s.db.SQL, userID, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	items := make([]mediaWallpaperPublic, 0, len(rows))
	for i := range rows {
		items = append(items, mediaWallpaperToPublic(&rows[i]))
	}
	var next *string
	if int64(page*size) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode("wallpapers:trash", []cursor.Value{last.DeletedAt.Int64, last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	return &mediaWallpaperPage{Items: items, Total: total, Page: page, PageSize: size, NextCursor: next}, nil
}

func (s *serverState) mediaWallpaperRestore(ctx context.Context, userID string, ids []string) (*mediaWallpaperRestoreResult, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张壁纸"); err != nil {
		return nil, err
	}
	var restored int64
	var ownerIDs []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := mediaWallpaperFindAnyByIds(ctx, tx, unique)
		if err != nil {
			return err
		}
		byID := make(map[string]*mediaWallpaperRow, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}
		idsByOwner := make(map[string][]string)
		ownerSeen := make(map[string]bool)
		for _, idValue := range unique {
			row := byID[idValue]
			if row == nil || row.UserID != userID {
				return apperr.NotFound("壁纸不存在")
			}
			if !ownerSeen[row.UserID] {
				ownerSeen[row.UserID] = true
				ownerIDs = append(ownerIDs, row.UserID)
			}
			idsByOwner[row.UserID] = append(idsByOwner[row.UserID], idValue)
		}
		for _, owner := range ownerIDs {
			changed, err := mediaWallpaperRestoreMany(ctx, tx, owner, idsByOwner[owner])
			if err != nil {
				return err
			}
			restored += changed
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperRestoreResult{Restored: restored, OwnerIDs: ownerIDs}, nil
}

func (s *serverState) mediaWallpaperPurge(ctx context.Context, userID string, ids []string) (*mediaWallpaperPurgeResult, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张壁纸"); err != nil {
		return nil, err
	}
	var removedRows []mediaWallpaperRow
	var ownerIDs []string
	var slotUserIDs []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := mediaWallpaperFindAnyByIds(ctx, tx, unique)
		if err != nil {
			return err
		}
		byID := make(map[string]*mediaWallpaperRow, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}
		eligibleIDs := make([]string, 0, len(unique))
		idsByOwner := make(map[string][]string)
		ownerOrder := make([]string, 0)
		ownerSeen := make(map[string]bool)
		for _, idValue := range unique {
			row := byID[idValue]
			if row == nil || row.UserID != userID {
				continue
			}
			if !row.DeletedAt.Valid {
				continue
			}
			eligibleIDs = append(eligibleIDs, row.ID)
			if !ownerSeen[row.UserID] {
				ownerSeen[row.UserID] = true
				ownerOrder = append(ownerOrder, row.UserID)
			}
			idsByOwner[row.UserID] = append(idsByOwner[row.UserID], idValue)
		}
		slotMap, err := mediaWallpaperFindSlotUsersMany(ctx, tx, eligibleIDs)
		if err != nil {
			return err
		}
		slotSet := make(map[string]bool)
		for _, idsList := range slotMap {
			for _, uid := range idsList {
				if !slotSet[uid] {
					slotSet[uid] = true
					slotUserIDs = append(slotUserIDs, uid)
				}
			}
		}
		ownerSet := make(map[string]bool)
		for _, owner := range ownerOrder {
			deletedRows, err := mediaWallpaperPurgeMany(ctx, tx, owner, idsByOwner[owner])
			if err != nil {
				return err
			}
			for _, row := range deletedRows {
				removedRows = append(removedRows, row)
				if !ownerSet[row.UserID] {
					ownerSet[row.UserID] = true
					ownerIDs = append(ownerIDs, row.UserID)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, row := range removedRows {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "wallpaper", row.ID)
		}
	}
	return &mediaWallpaperPurgeResult{Purged: len(removedRows), OwnerIDs: ownerIDs, SlotUserIDs: slotUserIDs}, nil
}

func (s *serverState) mediaWallpaperEmptyTrash(ctx context.Context, userID string) (*mediaWallpaperEmptyTrashResult, error) {
	pending, err := mediaWallpaperFindAllTrash(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	pendingIDs := make([]string, 0, len(pending))
	for _, row := range pending {
		pendingIDs = append(pendingIDs, row.ID)
	}
	slotMap, err := mediaWallpaperFindSlotUsersMany(ctx, s.db.SQL, pendingIDs)
	if err != nil {
		return nil, err
	}
	slotSet := make(map[string]bool)
	var slotUserIDs []string
	for _, users := range slotMap {
		for _, uid := range users {
			if !slotSet[uid] {
				slotSet[uid] = true
				slotUserIDs = append(slotUserIDs, uid)
			}
		}
	}
	var rows []mediaWallpaperRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		rows, err = mediaWallpaperEmptyTrash(ctx, tx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "wallpaper", row.ID)
		}
	}
	return &mediaWallpaperEmptyTrashResult{Purged: len(rows), SlotUserIDs: slotUserIDs}, nil
}

func (s *serverState) mediaWallpaperSetVisibilityMany(ctx context.Context, userID string, ids []string, visibility string) (*mediaWallpaperVisibilityResult, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张壁纸"); err != nil {
		return nil, err
	}
	next, err := mediaValidateWallpaperVisibility(visibility)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	updated := 0
	skipped := 0
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, idValue := range unique {
			row, err := mediaWallpaperFindById(ctx, tx, idValue)
			if err != nil {
				return err
			}
			if row == nil || row.UserID != userID {
				skipped++
				continue
			}
			patch := mediaWallpaperPatch{Visibility: &next}
			if err := mediaWallpaperRepoUpdate(ctx, tx, idValue, patch, now); err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &mediaWallpaperVisibilityResult{Updated: updated, Skipped: skipped}, nil
}
