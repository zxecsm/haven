package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

/*
媒体阶段 4 公共辅助：数据库查询接口、批量分片、文件 MIME/响应。
所有新标识符统一使用 media 前缀，避免与其他阶段模块冲突。
*/

type mediaDB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type mediaRowScanner interface {
	Scan(dest ...any) error
}

func mediaPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func mediaStringArgs(ids []string) []any {
	out := make([]any, 0, len(ids))
	for _, v := range ids {
		out = append(out, v)
	}
	return out
}

func mediaUniqueStrings(ids []string) []string {
	seen := make(map[string]bool, len(ids))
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

func mediaUniqueAppend(base []string, extra ...string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, v := range base {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, v := range extra {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func mediaScanImageRow(sc mediaRowScanner) (*mediaImageRow, error) {
	var row mediaImageRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Path, &row.Mime,
		&row.Width, &row.Height, &row.Size, &row.CreatedAt, &row.DeletedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func mediaScanImageRows(rows *sql.Rows, err error) ([]mediaImageRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]mediaImageRow, 0)
	for rows.Next() {
		row, scanErr := mediaScanImageRow(rows)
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

func mediaEscapeHtml(value string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	).Replace(value)
}

func mediaEscapeMarkdownAlt(value string) string {
	return strings.NewReplacer(
		`\`, `\\`,
		`[`, `\[`,
		`]`, `\]`,
	).Replace(value)
}

func mediaMimeFromExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".avif":
		return "image/avif"
	default:
		return "application/octet-stream"
	}
}

func mediaOpenFileWithInfo(path string) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, errors.New("not a file")
	}
	return f, info, nil
}

func mediaServeOpened(c *gin.Context, f *os.File, info os.FileInfo, name, contentType string) {
	defer f.Close()
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), f)
}

// mediaDetectBlobMime 按 blob 实际内容识别 MIME，失败时回退到给定值或 library_blob 记录。
func (s *serverState) mediaDetectBlobMime(ctx context.Context, blobHash, fallback string) string {
	if library.IsBlobHash(blobHash) {
		if f, err := os.Open(s.paths.BlobPath(blobHash)); err == nil {
			buf := make([]byte, 4096)
			n, _ := f.Read(buf)
			_ = f.Close()
			if n > 0 {
				if sniffed := imageutil.Sniff(buf[:n]); sniffed != nil {
					return sniffed.Mime
				}
			}
		}
	}
	if fallback != "" && fallback != "application/octet-stream" {
		return fallback
	}
	if s.lib != nil {
		if mime := s.lib.BlobMime(ctx, blobHash); mime != "" && mime != "application/octet-stream" {
			return mime
		}
	}
	if fallback != "" {
		return fallback
	}
	return "application/octet-stream"
}

func mediaIsUnsupportedImage(buf []byte) bool {
	if sniffed := imageutil.Sniff(buf); sniffed != nil {
		switch sniffed.Mime {
		case "image/avif", "image/x-icon", "image/svg+xml":
			return true
		}
	}
	if len(buf) >= 12 && string(buf[4:8]) == "ftyp" {
		switch string(buf[8:12]) {
		case "heic", "heix", "hevc", "hevx", "mif1", "msf1":
			return true
		}
	}
	return false
}

func (s *serverState) mediaBulkLimit() int {
	if s != nil && s.config != nil {
		if limit := s.config.Get().Limits.Bulk; limit > 0 {
			return limit
		}
	}
	return batch.DefaultBulkLimit
}

func (s *serverState) mediaAssertBulkSize(count int, unit string) error {
	limit := s.mediaBulkLimit()
	if count > limit {
		return apperr.BadRequest(fmt.Sprintf("一次最多操作 %d %s", limit, unit))
	}
	return nil
}

func (s *serverState) mediaPageSizeLimit() int {
	if s != nil && s.config != nil {
		if limit := s.config.Get().Limits.PageSize; limit > 0 {
			return limit
		}
	}
	return 200
}

func (s *serverState) mediaEffectivePageSize(pageSize int) int {
	if pageSize <= 0 {
		pageSize = 60
	}
	limit := s.mediaPageSizeLimit()
	if pageSize > limit {
		pageSize = limit
	}
	if pageSize < 1 {
		pageSize = 1
	}
	return pageSize
}

func mediaCursorIntString(raw, scope string) (int64, string, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return 0, "", err
	}
	if len(values) < 2 {
		return 0, "", apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	var ts int64
	switch v := values[0].(type) {
	case float64:
		if v != v || v > 9e15 || v < -9e15 {
			return 0, "", apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		ts = int64(v)
	case int64:
		ts = v
	case int:
		ts = int64(v)
	default:
		return 0, "", apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	idValue, ok := values[1].(string)
	if !ok {
		return 0, "", apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return ts, idValue, nil
}

/* --------------------------------- 图床数据 --------------------------------- */

type mediaImageRow struct {
	ID        string
	UserID    string
	Title     string
	Path      string
	Mime      string
	Width     int
	Height    int
	Size      int64
	CreatedAt int64
	DeletedAt sql.NullInt64
}

type mediaHostedImage struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Size      int64  `json:"size"`
	Mime      string `json:"mime"`
	CreatedAt int64  `json:"createdAt"`
	URL       string `json:"url"`
	ThumbURL  string `json:"thumbUrl"`
	Markdown  string `json:"markdown"`
	HTML      string `json:"html"`
}

type mediaHostedImageSaveResult struct {
	mediaHostedImage
	Duplicate bool `json:"duplicate"`
	Restored  bool `json:"restored"`
}

type mediaImagePage struct {
	Items      []mediaHostedImage `json:"items"`
	Total      int64              `json:"total"`
	Page       int                `json:"page"`
	PageSize   int                `json:"pageSize"`
	NextCursor *string            `json:"nextCursor"`
}

type mediaImageCounts struct {
	Active int64 `json:"active"`
	Trash  int64 `json:"trash"`
}

func mediaImageToPublic(row *mediaImageRow) mediaHostedImage {
	url := "/i/" + row.ID
	return mediaHostedImage{
		ID:        row.ID,
		Title:     row.Title,
		Width:     row.Width,
		Height:    row.Height,
		Size:      row.Size,
		Mime:      row.Mime,
		CreatedAt: row.CreatedAt,
		URL:       url,
		ThumbURL:  "/api/images/thumb/" + row.ID,
		Markdown:  "![" + mediaEscapeMarkdownAlt(row.Title) + "](" + url + ")",
		HTML:      `<img src="` + url + `" alt="` + mediaEscapeHtml(row.Title) + `" />`,
	}
}

const mediaImageColumns = "id, user_id, title, path, mime, width, height, size, created_at, deleted_at"

func mediaImageListPage(ctx context.Context, q mediaDB, userID string, limit, offset int) ([]mediaImageRow, int64, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
	items, err := mediaScanImageRows(rows, err)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_host WHERE user_id = ? AND deleted_at IS NULL", userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func mediaImageListAfter(ctx context.Context, q mediaDB, userID string, createdAt int64, idValue string, limit int) ([]mediaImageRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND deleted_at IS NULL
		   AND (created_at < ? OR (created_at = ? AND id < ?))
		 ORDER BY created_at DESC, id DESC
		 LIMIT ?`, userID, createdAt, createdAt, idValue, limit)
	return mediaScanImageRows(rows, err)
}

func mediaImageTrashPage(ctx context.Context, q mediaDB, userID string, limit, offset int) ([]mediaImageRow, int64, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		 ORDER BY deleted_at DESC, id DESC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
	items, err := mediaScanImageRows(rows, err)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL", userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func mediaImageTrashAfter(ctx context.Context, q mediaDB, userID string, deletedAt int64, idValue string, limit int) ([]mediaImageRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		   AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
		 ORDER BY deleted_at DESC, id DESC
		 LIMIT ?`, userID, deletedAt, deletedAt, idValue, limit)
	return mediaScanImageRows(rows, err)
}

func mediaImageCountActive(ctx context.Context, q mediaDB, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_host WHERE user_id = ? AND deleted_at IS NULL", userID).Scan(&total)
	return total, err
}

func mediaImageCountTrash(ctx context.Context, q mediaDB, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL", userID).Scan(&total)
	return total, err
}

func mediaImageCountByOwner(ctx context.Context, q mediaDB, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM image_host WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func mediaImageFindActive(ctx context.Context, q mediaDB, idValue string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		"SELECT "+mediaImageColumns+" FROM image_host WHERE id = ? AND deleted_at IS NULL", idValue))
}

func mediaImageFindAny(ctx context.Context, q mediaDB, idValue string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		"SELECT "+mediaImageColumns+" FROM image_host WHERE id = ?", idValue))
}

func mediaImageFindOwned(ctx context.Context, q mediaDB, userID, idValue string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		"SELECT "+mediaImageColumns+" FROM image_host WHERE user_id = ? AND id = ? AND deleted_at IS NULL", userID, idValue))
}

func mediaImageFindAnyOwned(ctx context.Context, q mediaDB, userID, idValue string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		"SELECT "+mediaImageColumns+" FROM image_host WHERE user_id = ? AND id = ?", userID, idValue))
}

func mediaImageFindByOwnerAndPath(ctx context.Context, q mediaDB, userID, path string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND path = ? AND deleted_at IS NULL
		 ORDER BY created_at LIMIT 1`, userID, path))
}

func mediaImageFindAnyByOwnerAndPath(ctx context.Context, q mediaDB, userID, path string) (*mediaImageRow, error) {
	return mediaScanImageRow(q.QueryRowContext(ctx,
		`SELECT `+mediaImageColumns+` FROM image_host
		 WHERE user_id = ? AND path = ?
		 ORDER BY created_at DESC, id DESC LIMIT 1`, userID, path))
}

func mediaImageCreate(ctx context.Context, q mediaDB, row mediaImageRow) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO image_host (id, user_id, title, path, mime, width, height, size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.UserID, row.Title, row.Path, row.Mime, row.Width, row.Height, row.Size, row.CreatedAt)
	return err
}

func mediaImageFindOwnedMany(ctx context.Context, q mediaDB, userID string, ids []string) ([]string, error) {
	found := make([]string, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		args = append(args, mediaStringArgs(chunk)...)
		rows, err := q.QueryContext(ctx,
			`SELECT id FROM image_host
			 WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var idValue string
			if err := rows.Scan(&idValue); err != nil {
				_ = rows.Close()
				return nil, err
			}
			found = append(found, idValue)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return found, nil
}

func mediaImageFindAnyOwnedMany(ctx context.Context, q mediaDB, userID string, ids []string) ([]string, error) {
	found := make([]string, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		args = append(args, mediaStringArgs(chunk)...)
		rows, err := q.QueryContext(ctx,
			`SELECT id FROM image_host WHERE user_id = ? AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var idValue string
			if err := rows.Scan(&idValue); err != nil {
				_ = rows.Close()
				return nil, err
			}
			found = append(found, idValue)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return found, nil
}

func mediaImageSoftDeleteMany(ctx context.Context, q mediaDB, userID string, ids []string, now int64) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+2)
		args = append(args, now, userID)
		args = append(args, mediaStringArgs(chunk)...)
		res, err := q.ExecContext(ctx,
			`UPDATE image_host SET deleted_at = ?
			 WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func mediaImageRestoreMany(ctx context.Context, q mediaDB, userID string, ids []string) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		args = append(args, mediaStringArgs(chunk)...)
		res, err := q.ExecContext(ctx,
			`UPDATE image_host SET deleted_at = NULL
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func mediaImagePurgeMany(ctx context.Context, q mediaDB, userID string, ids []string) ([]mediaImageRow, error) {
	removed := make([]mediaImageRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		args = append(args, mediaStringArgs(chunk)...)
		rows, err := q.QueryContext(ctx,
			`DELETE FROM image_host
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+mediaPlaceholders(len(chunk))+`)
			 RETURNING `+mediaImageColumns, args...)
		items, err := mediaScanImageRows(rows, err)
		if err != nil {
			return nil, err
		}
		removed = append(removed, items...)
	}
	return removed, nil
}

func mediaImageSoftDelete(ctx context.Context, q mediaDB, userID, idValue string, now int64) error {
	_, err := q.ExecContext(ctx,
		"UPDATE image_host SET deleted_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL",
		now, userID, idValue)
	return err
}

func mediaImageRevive(ctx context.Context, q mediaDB, userID, idValue, title, mime string, width, height int, size int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE image_host
		 SET deleted_at = NULL, title = ?, mime = ?, width = ?, height = ?, size = ?
		 WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL`,
		title, mime, width, height, size, userID, idValue)
	return err
}

func mediaImageEmptyTrash(ctx context.Context, q mediaDB, userID string) ([]mediaImageRow, error) {
	rows, err := q.QueryContext(ctx,
		`DELETE FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL
		 RETURNING `+mediaImageColumns, userID)
	return mediaScanImageRows(rows, err)
}

/* --------------------------------- 图床服务 --------------------------------- */

func (s *serverState) mediaImageCounts(ctx context.Context, userID string) (*mediaImageCounts, error) {
	active, err := mediaImageCountActive(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	trash, err := mediaImageCountTrash(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	return &mediaImageCounts{Active: active, Trash: trash}, nil
}

func (s *serverState) mediaImageList(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*mediaImagePage, error) {
	size := s.mediaEffectivePageSize(pageSize)
	if rawCursor != "" {
		createdAt, idValue, err := mediaCursorIntString(rawCursor, "images:list")
		if err != nil {
			return nil, err
		}
		rows, err := mediaImageListAfter(ctx, s.db.SQL, userID, createdAt, idValue, size+1)
		if err != nil {
			return nil, err
		}
		pageResult, err := cursor.ToCursorPage(rows, size, func(row mediaImageRow) (string, error) {
			return cursor.Encode("images:list", []cursor.Value{row.CreatedAt, row.ID})
		})
		if err != nil {
			return nil, err
		}
		total, err := mediaImageCountActive(ctx, s.db.SQL, userID)
		if err != nil {
			return nil, err
		}
		items := make([]mediaHostedImage, 0, len(pageResult.Items))
		for i := range pageResult.Items {
			items = append(items, mediaImageToPublic(&pageResult.Items[i]))
		}
		return &mediaImagePage{Items: items, Total: total, Page: 1, PageSize: size, NextCursor: pageResult.NextCursor}, nil
	}
	if page < 1 {
		page = 1
	}
	rows, total, err := mediaImageListPage(ctx, s.db.SQL, userID, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	items := make([]mediaHostedImage, 0, len(rows))
	for i := range rows {
		items = append(items, mediaImageToPublic(&rows[i]))
	}
	var next *string
	if int64(page*size) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode("images:list", []cursor.Value{last.CreatedAt, last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	return &mediaImagePage{Items: items, Total: total, Page: page, PageSize: size, NextCursor: next}, nil
}

func (s *serverState) mediaImageSave(ctx context.Context, userID string, buffer []byte, mime, title string) (*mediaHostedImageSaveResult, error) {
	if len(buffer) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	cfg := s.config.Get()
	if int64(len(buffer)) > cfg.Uploads.ImageHost {
		return nil, apperr.BadRequest("图片大小超过系统限制")
	}
	declared := mime
	if i := strings.IndexByte(declared, ';'); i >= 0 {
		declared = declared[:i]
	}
	declared = strings.ToLower(strings.TrimSpace(declared))
	if declared != "" && !strings.HasPrefix(declared, "image/") && declared != "application/octet-stream" {
		return nil, apperr.BadRequest("只支持图片文件")
	}
	if mediaIsUnsupportedImage(buffer) {
		return nil, apperr.BadRequestCode("只支持 PNG/JPG/GIF/WebP/BMP", "UNSUPPORTED_IMAGE_FORMAT")
	}
	dimensions, err := imageutil.ReadImageMeta(buffer)
	if err != nil || dimensions == nil {
		return nil, apperr.BadRequest("无法识别图片格式")
	}
	if dimensions.Width <= 0 || dimensions.Height <= 0 {
		return nil, apperr.BadRequest("图片尺寸不合法")
	}
	if int64(dimensions.Width)*int64(dimensions.Height) > 80_000_000 {
		return nil, apperr.BadRequest("图片尺寸过大")
	}
	format, ok := imageutil.HostedMime(dimensions.Type)
	if !ok {
		return nil, apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 等格式")
	}

	hash := library.HashBuffer(buffer)
	existing, err := mediaImageFindByOwnerAndPath(ctx, s.db.SQL, userID, hash)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return &mediaHostedImageSaveResult{
			mediaHostedImage: mediaImageToPublic(existing),
			Duplicate:        true,
			Restored:         false,
		}, nil
	}

	itemTitle := truncateString(strings.TrimSpace(title), 120)
	if itemTitle == "" {
		generated := id.New()
		itemTitle = generated[len(generated)-6:] + "." + format.Ext
	}
	trashed, err := mediaImageFindAnyByOwnerAndPath(ctx, s.db.SQL, userID, hash)
	if err != nil {
		return nil, err
	}
	if trashed != nil {
		if err := mediaImageRevive(ctx, s.db.SQL, userID, trashed.ID, itemTitle, format.Mime, dimensions.Width, dimensions.Height, int64(len(buffer))); err != nil {
			return nil, err
		}
		row, err := mediaImageFindOwned(ctx, s.db.SQL, userID, trashed.ID)
		if err != nil {
			return nil, err
		}
		if row == nil {
			trashed.Title = itemTitle
			trashed.Mime = format.Mime
			trashed.Width = dimensions.Width
			trashed.Height = dimensions.Height
			trashed.Size = int64(len(buffer))
			trashed.DeletedAt = sql.NullInt64{}
			row = trashed
		}
		return &mediaHostedImageSaveResult{
			mediaHostedImage: mediaImageToPublic(row),
			Duplicate:        true,
			Restored:         true,
		}, nil
	}

	if err := s.mediaImageAssertCanCreate(ctx, userID, 1); err != nil {
		return nil, err
	}
	stored, err := s.lib.StoreBuffer(ctx, buffer, format.Mime)
	if err != nil {
		return nil, err
	}
	newID := id.New()
	now := timeutil.NowMs()
	if err := s.lib.SetRef(ctx, "image", newID, userID, stored.Hash); err != nil {
		return nil, err
	}
	if err := s.mediaImageAssertCanCreate(ctx, userID, 1); err != nil {
		_ = s.lib.RemoveRef(ctx, "image", newID)
		return nil, err
	}
	row := mediaImageRow{
		ID: newID, UserID: userID, Title: itemTitle, Path: stored.Hash, Mime: format.Mime,
		Width: dimensions.Width, Height: dimensions.Height, Size: int64(len(buffer)), CreatedAt: now,
	}
	if err := mediaImageCreate(ctx, s.db.SQL, row); err != nil {
		_ = s.lib.RemoveRef(ctx, "image", newID)
		raced, findErr := mediaImageFindByOwnerAndPath(ctx, s.db.SQL, userID, stored.Hash)
		if findErr == nil && raced != nil {
			return &mediaHostedImageSaveResult{
				mediaHostedImage: mediaImageToPublic(raced),
				Duplicate:        true,
				Restored:         false,
			}, nil
		}
		return nil, err
	}
	return &mediaHostedImageSaveResult{
		mediaHostedImage: mediaImageToPublic(&row),
		Duplicate:        false,
		Restored:         false,
	}, nil
}

func (s *serverState) mediaImageAssertCanCreate(ctx context.Context, userID string, count int) error {
	if count <= 0 {
		return nil
	}
	cfg := s.config.Get()
	existing, err := mediaImageCountByOwner(ctx, s.db.SQL, userID)
	if err != nil {
		return err
	}
	if existing+int64(count) > int64(cfg.Limits.Images.Count) {
		return apperr.BadRequest(fmt.Sprintf("图片数量已达上限（%d 张），回收站中的图片也占用配额，请清空回收站或彻底删除旧图片", cfg.Limits.Images.Count))
	}
	return nil
}

func (s *serverState) mediaImageRemove(ctx context.Context, userID, idValue string) error {
	row, err := mediaImageFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("图片不存在")
	}
	return mediaImageSoftDelete(ctx, s.db.SQL, userID, idValue, timeutil.NowMs())
}

func (s *serverState) mediaImageRemoveMany(ctx context.Context, userID string, ids []string) (int, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张图片"); err != nil {
		return 0, err
	}
	now := timeutil.NowMs()
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		// 只处理当前仍属于本人且活跃的图片；多端并发下已进回收站/已清空/非本人的条目跳过，
		// 避免一条失效记录导致整批删除失败。
		found, err := mediaImageFindOwnedMany(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return nil
		}
		changes, err := mediaImageSoftDeleteMany(ctx, tx, userID, found, now)
		if err != nil {
			return err
		}
		removed = int(changes)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

func (s *serverState) mediaImageTrashList(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*mediaImagePage, error) {
	size := s.mediaEffectivePageSize(pageSize)
	if rawCursor != "" {
		deletedAt, idValue, err := mediaCursorIntString(rawCursor, "images:trash")
		if err != nil {
			return nil, err
		}
		rows, err := mediaImageTrashAfter(ctx, s.db.SQL, userID, deletedAt, idValue, size+1)
		if err != nil {
			return nil, err
		}
		pageResult, err := cursor.ToCursorPage(rows, size, func(row mediaImageRow) (string, error) {
			return cursor.Encode("images:trash", []cursor.Value{row.DeletedAt.Int64, row.ID})
		})
		if err != nil {
			return nil, err
		}
		total, err := mediaImageCountTrash(ctx, s.db.SQL, userID)
		if err != nil {
			return nil, err
		}
		items := make([]mediaHostedImage, 0, len(pageResult.Items))
		for i := range pageResult.Items {
			items = append(items, mediaImageToPublic(&pageResult.Items[i]))
		}
		return &mediaImagePage{Items: items, Total: total, Page: 1, PageSize: size, NextCursor: pageResult.NextCursor}, nil
	}
	if page < 1 {
		page = 1
	}
	rows, total, err := mediaImageTrashPage(ctx, s.db.SQL, userID, size, (page-1)*size)
	if err != nil {
		return nil, err
	}
	items := make([]mediaHostedImage, 0, len(rows))
	for i := range rows {
		items = append(items, mediaImageToPublic(&rows[i]))
	}
	var next *string
	if int64(page*size) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode("images:trash", []cursor.Value{last.DeletedAt.Int64, last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	return &mediaImagePage{Items: items, Total: total, Page: page, PageSize: size, NextCursor: next}, nil
}

func (s *serverState) mediaImageRestore(ctx context.Context, userID string, ids []string) (int64, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张图片"); err != nil {
		return 0, err
	}
	var restored int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		found, err := mediaImageFindAnyOwnedMany(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		if len(found) != len(unique) {
			return apperr.NotFound("图片不存在")
		}
		restored, err = mediaImageRestoreMany(ctx, tx, userID, unique)
		return err
	})
	if err != nil {
		return 0, err
	}
	return restored, nil
}

func (s *serverState) mediaImagePurge(ctx context.Context, userID string, ids []string) (int, error) {
	unique := mediaUniqueStrings(ids)
	if err := s.mediaAssertBulkSize(len(unique), "张图片"); err != nil {
		return 0, err
	}
	var removed []mediaImageRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		removed, err = mediaImagePurgeMany(ctx, tx, userID, unique)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, row := range removed {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "image", row.ID)
		}
	}
	return len(removed), nil
}

func (s *serverState) mediaImageEmptyTrash(ctx context.Context, userID string) (int, error) {
	var rows []mediaImageRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		rows, err = mediaImageEmptyTrash(ctx, tx, userID)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "image", row.ID)
		}
	}
	return len(rows), nil
}

func (s *serverState) mediaImageSourceFor(row *mediaImageRow) (string, error) {
	if !library.IsBlobHash(row.Path) {
		return "", apperr.NotFound("图片不存在")
	}
	return s.paths.BlobPath(row.Path), nil
}

func (s *serverState) mediaImageHostThumbnail(sourcePath, key string) (string, error) {
	target := filepath.Join(s.paths.ThumbnailsDir, "image-host", fmt.Sprintf("%s-%d.webp", key, thumbnailSizeList))
	return imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:          sourcePath,
		Target:          target,
		Size:            thumbnailSizeList,
		Fit:             "inside",
		Quality:         78,
		FailMessage:     "无法生成缩略图",
		OversizeMessage: "图片尺寸过大，无法生成缩略图",
	})
}

func (s *serverState) mediaImageThumbnail(ctx context.Context, userID, idValue string) (string, error) {
	row, err := mediaImageFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		row, err = mediaImageFindAnyOwned(ctx, s.db.SQL, userID, idValue)
		if err != nil {
			return "", err
		}
		if row == nil {
			return "", apperr.NotFound("图片不存在")
		}
	}
	source, err := s.mediaImageSourceFor(row)
	if err != nil {
		return "", err
	}
	return s.mediaImageHostThumbnail(source, row.Path)
}

func (s *serverState) mediaImageFile(ctx context.Context, userID, idValue string) (string, string, error) {
	row, err := mediaImageFindAnyOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return "", "", err
	}
	if row == nil {
		return "", "", apperr.NotFound("图片不存在")
	}
	source, err := s.mediaImageSourceFor(row)
	if err != nil {
		return "", "", err
	}
	return source, s.mediaDetectBlobMime(ctx, row.Path, row.Mime), nil
}

var mediaImagePublicIDRe = regexp.MustCompile(`^[0-9A-Za-z]{20,32}$`)

func (s *serverState) mediaImagePublicThumbnail(ctx context.Context, idValue string) (string, error) {
	if !mediaImagePublicIDRe.MatchString(idValue) {
		return "", apperr.NotFound("图片不存在")
	}
	row, err := mediaImageFindActive(ctx, s.db.SQL, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", apperr.NotFound("图片不存在")
	}
	source, err := s.mediaImageSourceFor(row)
	if err != nil {
		return "", err
	}
	return s.mediaImageHostThumbnail(source, row.Path)
}

func (s *serverState) mediaImagePublicFile(ctx context.Context, idValue string) (string, string, error) {
	if !mediaImagePublicIDRe.MatchString(idValue) {
		return "", "", apperr.NotFound("图片不存在")
	}
	row, err := mediaImageFindActive(ctx, s.db.SQL, idValue)
	if err != nil {
		return "", "", err
	}
	if row == nil || !library.IsBlobHash(row.Path) {
		return "", "", apperr.NotFound("图片不存在")
	}
	return s.paths.BlobPath(row.Path), s.mediaDetectBlobMime(ctx, row.Path, row.Mime), nil
}
