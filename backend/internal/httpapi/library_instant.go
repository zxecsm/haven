package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type libraryInstantResponse struct {
	Matched bool `json:"matched"`
	Result  any  `json:"result,omitempty"`
}

func (s *serverState) handleLibraryInstantUpload(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	challengeID, _, err := zString(obj, "challengeId", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryChallengeIDRegexp.MatchString(challengeID) {
		abortWithError(c, fieldError("challengeId", "挑战 ID 格式不正确"))
		return
	}
	fullHash, _, err := zString(obj, "fullHash", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryHashPattern.MatchString(fullHash) {
		abortWithError(c, fieldError("fullHash", "完整哈希格式不正确"))
		return
	}
	purpose, err := libInstantParseEnum(obj, "purpose", true, []string{
		"file", "chat", "music", "wallpaper", "image", "avatar", "bookmark-icon",
	}, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	blob, err := s.lib.ConsumeChallenge(ctx, user.ID, challengeID, fullHash)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if blob == nil {
		c.JSON(http.StatusOK, libraryInstantResponse{Matched: false})
		return
	}

	var result any
	switch purpose {
	case "file":
		result, err = s.libraryInstantFileTarget(ctx, user.ID, blob, obj)
	case "chat":
		result, err = s.libraryInstantChatTarget(ctx, user.ID, blob, obj)
	case "music":
		result, err = s.libraryInstantMusicTarget(ctx, user.ID, blob, obj)
	case "wallpaper":
		result, err = s.libraryInstantWallpaperTarget(ctx, user.ID, blob, obj)
	case "image":
		result, err = s.libraryInstantImageTarget(ctx, user.ID, blob, obj)
	case "avatar":
		result, err = s.libraryInstantAvatarTarget(ctx, user.ID, blob, obj)
	case "bookmark-icon":
		result, err = s.libraryInstantBookmarkIconTarget(ctx, user.ID, blob, obj)
	default:
		err = apperr.BadRequest("不支持的上传目标")
	}
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, libraryInstantResponse{Matched: true, Result: result})
}

func libInstantParseMetaObject(obj map[string]any) (map[string]any, error) {
	raw, present := obj["meta"]
	if !present || raw == nil {
		return map[string]any{}, nil
	}
	meta, ok := raw.(map[string]any)
	if !ok {
		return nil, invalidTypeError("meta", "object", raw, true)
	}
	return meta, nil
}

func libInstantParseEnum(obj map[string]any, field string, required bool, allowed []string, fallback string) (string, error) {
	value, present, err := zString(obj, field, required)
	if err != nil {
		return "", err
	}
	if !present {
		if fallback != "" {
			return fallback, nil
		}
		return "", nil
	}
	for _, candidate := range allowed {
		if value == candidate {
			return value, nil
		}
	}
	quoted := make([]string, len(allowed))
	for i, candidate := range allowed {
		quoted[i] = `"` + candidate + `"`
	}
	return "", fieldError(field, "无效选项：期望以下之一 "+strings.Join(quoted, "|"))
}

func libInstantRequiredTrimmed(meta map[string]any, field string, maxLen int) (string, error) {
	value, _, err := zString(meta, field, true)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(value)
	if err := checkStringRange(trimmed, field, 1, maxLen, "", ""); err != nil {
		return "", err
	}
	return trimmed, nil
}

func libInstantOptionalString(meta map[string]any, field string, maxLen int, trim bool) (*string, error) {
	value, present, err := zString(meta, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if trim {
		value = strings.TrimSpace(value)
	}
	if err := checkStringRange(value, field, 0, maxLen, "", ""); err != nil {
		return nil, err
	}
	return &value, nil
}

func libInstantOptionalInt(meta map[string]any, field string, min int64, max int64, hasMax bool) (int64, error) {
	value, _, err := libParseZodInt(meta, field, false, min, false, max, hasMax)
	return value, err
}

/* ---------------------------------- 文件管理器 ---------------------------------- */

const libInstantCopyAsyncBytes int64 = 64 * 1024 * 1024

type libInstantPendingCopy struct {
	Pending bool   `json:"pending"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
}

func (s *serverState) libraryInstantFileTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	destRel := "/"
	if raw, present := meta["path"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, invalidTypeError("path", "string", raw, true)
		}
		destRel = value
	}
	if err := checkStringRange(destRel, "path", 0, 1024, "", ""); err != nil {
		return nil, err
	}
	name, err := libInstantRequiredTrimmed(meta, "name", 255)
	if err != nil {
		return nil, err
	}
	conflict := "rename"
	if raw, present := meta["conflict"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, invalidTypeError("conflict", "string", raw, true)
		}
		switch value {
		case "error", "overwrite", "rename", "skip":
			conflict = value
		default:
			return nil, fieldError("conflict", `无效选项：期望以下之一 "error"|"overwrite"|"rename"|"skip"`)
		}
	}

	if err := fileAssertValidName(name); err != nil {
		return nil, err
	}
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
		return nil, err
	}
	targetRel, err := fileJoinRelWith(dest.Rel, name, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTarget(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	existing, _ := os.Lstat(target.Abs)
	overwrite := false
	if existing != nil {
		switch conflict {
		case "error":
			return nil, apperr.Conflict("同名文件已存在：" + name)
		case "skip":
			resolved, descErr := s.fileDescribeEntry(ctx, userID, targetRel)
			if descErr != nil {
				return nil, descErr
			}
			entry := s.fileToEntry(resolved, name, true)
			if entry == nil {
				return nil, apperr.Conflict("同名文件已存在：" + name)
			}
			entry.WasSkipped = true
			return entry, nil
		case "rename":
			name = fileUniqueNameIn(dest.Abs, name)
			targetRel, err = fileJoinRelWith(dest.Rel, name, dest.AllowConfigDir)
			if err != nil {
				return nil, err
			}
			target, err = s.fileResolveNewTarget(ctx, userID, targetRel)
			if err != nil {
				return nil, err
			}
		case "overwrite":
			if existing.IsDir() {
				return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
			}
			overwrite = true
		}
	}

	source := s.paths.BlobPath(blob.Hash)
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size >= libInstantCopyAsyncBytes {
		pending := &libInstantPendingCopy{Pending: true, Path: dest.Rel, Name: name, Size: size}
		go s.libraryInstantFileBackgroundCopy(userID, source, target.Abs, targetRel, dest.Rel, name, overwrite)
		return pending, nil
	}
	if err := s.libraryInstantCopyBlob(ctx, userID, source, target.Abs, overwrite); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, apperr.Conflict("同名文件已存在：" + name)
		}
		return nil, err
	}
	return s.libraryInstantDescribeFile(ctx, userID, targetRel, name)
}

func (s *serverState) libraryInstantFileBackgroundCopy(userID, source, targetAbs, targetRel, destRel, name string, overwrite bool) {
	ctx := context.Background()
	err := s.libraryInstantCopyBlob(ctx, userID, source, targetAbs, overwrite)
	if err != nil {
		message := err.Error()
		if message == "" {
			message = "后台复制失败"
		}
		s.pushToUser(userID, "files", map[string]any{
			"type": "file-copy-failed", "path": destRel, "name": name, "message": message,
		})
		return
	}
	entry, err := s.libraryInstantDescribeFile(ctx, userID, targetRel, name)
	if err != nil {
		s.pushToUser(userID, "files", map[string]any{
			"type": "file-copy-failed", "path": destRel, "name": name, "message": err.Error(),
		})
		return
	}
	var size int64
	if fe, ok := entry.(*fileEntry); ok && fe != nil {
		size = fe.Size
	}
	s.pushToUser(userID, "files", map[string]any{
		"type": "file-ready", "path": destRel, "name": name, "size": size, "entry": entry,
	})
}

func (s *serverState) libraryInstantDescribeFile(ctx context.Context, userID, targetRel, name string) (any, error) {
	resolved, err := s.fileDescribeEntry(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(resolved, name, true)
	if entry == nil {
		return nil, errors.New("复制秒传文件失败")
	}
	return entry, nil
}

func (s *serverState) libraryInstantCopyBlob(ctx context.Context, userID, sourceAbs, targetAbs string, overwrite bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tempDir := filepath.Join(s.paths.UploadsDir, userID)
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return err
	}
	temp := filepath.Join(tempDir, "copy-"+id.New()+".tmp")
	in, err := os.Open(sourceAbs)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, copyErr := io.Copy(out, in); copyErr != nil {
		_ = out.Close()
		_ = os.Remove(temp)
		return copyErr
	}
	if closeErr := out.Close(); closeErr != nil {
		_ = os.Remove(temp)
		return closeErr
	}
	defer os.Remove(temp)
	if overwrite {
		if err := os.Rename(temp, targetAbs); err != nil {
			_ = os.Remove(targetAbs)
			if retryErr := os.Rename(temp, targetAbs); retryErr != nil {
				return retryErr
			}
		}
		return nil
	}
	if err := os.Link(temp, targetAbs); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return os.ErrExist
	}
	if _, statErr := os.Lstat(targetAbs); statErr == nil {
		return os.ErrExist
	}
	if err := os.Rename(temp, targetAbs); err != nil {
		if _, statErr := os.Lstat(targetAbs); statErr == nil {
			return os.ErrExist
		}
		return err
	}
	return nil
}

/* ----------------------------------- 头像 ----------------------------------- */

func (s *serverState) libraryInstantAvatarTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	if _, err := libInstantParseMetaObject(obj); err != nil {
		return nil, err
	}
	buffer, err := os.ReadFile(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	return s.avatarSave(ctx, userID, buffer, blob.Mime)
}

/* ---------------------------------- 书签图标 ---------------------------------- */

func (s *serverState) libraryInstantBookmarkIconTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	if _, err := libInstantParseMetaObject(obj); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.ToLower(blob.Mime), "image/") {
		return nil, apperr.BadRequest("图标必须是图片")
	}
	if blob.Size > 512*1024 {
		return nil, apperr.BadRequest("图标不能超过 512KB")
	}
	if err := s.bmkClaimIconPreview(ctx, userID, blob.Hash); err != nil {
		return nil, err
	}
	return gin.H{"file": blob.Hash}, nil
}

/* ----------------------------------- 图床 ----------------------------------- */

type libInstantImageResult struct {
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
	Duplicate bool   `json:"duplicate"`
	Restored  bool   `json:"restored"`
}

func (r *libInstantImageResult) public() *libInstantImageResult {
	r.URL = "/i/" + r.ID
	r.ThumbURL = "/api/images/thumb/" + r.ID
	r.Markdown = "![" + strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`).Replace(r.Title) + "](" + r.URL + ")"
	r.HTML = `<img src="` + r.URL + `" alt="` + html.EscapeString(r.Title) + `" />`
	return r
}

func (s *serverState) libraryInstantImageTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	title := ""
	if value, err := libInstantOptionalString(meta, "title", 120, false); err != nil {
		return nil, err
	} else if value != nil {
		title = *value
	}
	buffer, err := os.ReadFile(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	cfg := s.config.Get()
	if len(buffer) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	if int64(len(buffer)) > cfg.Uploads.ImageHost {
		return nil, apperr.BadRequest("图片大小超过系统限制")
	}
	declared := strings.ToLower(strings.TrimSpace(strings.Split(blob.Mime, ";")[0]))
	if declared != "" && !strings.HasPrefix(declared, "image/") && declared != "application/octet-stream" {
		return nil, apperr.BadRequest("只支持图片文件")
	}
	imgMeta, err := imageutil.ReadImageMeta(buffer)
	if err != nil {
		return nil, apperr.BadRequest("无法识别图片格式")
	}
	if imgMeta.Width <= 0 || imgMeta.Height <= 0 {
		return nil, apperr.BadRequest("图片尺寸不合法")
	}
	if int64(imgMeta.Width)*int64(imgMeta.Height) > 80_000_000 {
		return nil, apperr.BadRequest("图片尺寸过大")
	}
	format, ok := imageutil.HostedMime(imgMeta.Type)
	if !ok {
		return nil, apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 等格式")
	}
	newID := id.New()
	itemTitle := truncateString(strings.TrimSpace(title), 120)
	if itemTitle == "" {
		itemTitle = newID[len(newID)-6:] + "." + format.Ext
	}

	findActive := func() (*libInstantImageResult, error) {
		var row libInstantImageResult
		scanErr := s.db.SQL.QueryRowContext(ctx,
			`SELECT id, title, width, height, size, mime, created_at FROM image_host
			 WHERE user_id = ? AND path = ? AND deleted_at IS NULL
			 ORDER BY created_at LIMIT 1`, userID, blob.Hash).
			Scan(&row.ID, &row.Title, &row.Width, &row.Height, &row.Size, &row.Mime, &row.CreatedAt)
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, nil
		}
		if scanErr != nil {
			return nil, scanErr
		}
		return row.public(), nil
	}
	if existing, err := findActive(); err != nil {
		return nil, err
	} else if existing != nil {
		existing.Duplicate = true
		return existing, nil
	}

	var trashedID string
	scanErr := s.db.SQL.QueryRowContext(ctx,
		`SELECT id FROM image_host
		 WHERE user_id = ? AND path = ?
		 ORDER BY created_at DESC, id DESC LIMIT 1`, userID, blob.Hash).Scan(&trashedID)
	if scanErr == nil {
		if _, err := s.db.SQL.ExecContext(ctx,
			`UPDATE image_host SET title = ?, mime = ?, width = ?, height = ?, size = ?, deleted_at = NULL
			 WHERE id = ? AND user_id = ?`,
			itemTitle, format.Mime, imgMeta.Width, imgMeta.Height, len(buffer), trashedID, userID); err != nil {
			return nil, err
		}
		res := &libInstantImageResult{
			ID: trashedID, Title: itemTitle, Width: imgMeta.Width, Height: imgMeta.Height,
			Size: int64(len(buffer)), Mime: format.Mime, CreatedAt: timeutil.NowMs(),
			Duplicate: true, Restored: true,
		}
		return res.public(), nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}

	var count int64
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM image_host WHERE user_id = ?", userID).Scan(&count); err != nil {
		return nil, err
	}
	if count+1 > int64(cfg.Limits.Images.Count) {
		return nil, apperr.BadRequest(fmt.Sprintf("图片数量已达上限（%d 张），请先删除旧图片", cfg.Limits.Images.Count))
	}

	stored, err := s.lib.StoreBuffer(ctx, buffer, format.Mime)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	if err := s.lib.SetRef(ctx, "image", newID, userID, stored.Hash); err != nil {
		return nil, err
	}
	if _, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO image_host (id, user_id, title, path, mime, width, height, size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newID, userID, itemTitle, stored.Hash, format.Mime, imgMeta.Width, imgMeta.Height, len(buffer), now); err != nil {
		_ = s.lib.RemoveRef(ctx, "image", newID)
		if raced, _ := findActive(); raced != nil {
			raced.Duplicate = true
			return raced, nil
		}
		return nil, err
	}
	s.pushToUser(userID, "images", gin.H{"type": "library"})
	res := &libInstantImageResult{
		ID: newID, Title: itemTitle, Width: imgMeta.Width, Height: imgMeta.Height,
		Size: int64(len(buffer)), Mime: format.Mime, CreatedAt: now,
	}
	return res.public(), nil
}

/* ----------------------------------- 壁纸 ----------------------------------- */

type libInstantWallpaperResult struct {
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
	Duplicate     bool   `json:"duplicate"`
	Restored      bool   `json:"restored"`
}

func (s *serverState) libraryInstantWallpaperTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	wallType, err := libInstantParseEnum(meta, "type", true, []string{"desktop", "mobile"}, "")
	if err != nil {
		return nil, err
	}
	title := ""
	if value, err := libInstantOptionalString(meta, "title", 100, false); err != nil {
		return nil, err
	} else if value != nil {
		title = *value
	}
	visibility, err := libInstantParseEnum(meta, "visibility", false, []string{"public", "private"}, "private")
	if err != nil {
		return nil, err
	}
	buffer, err := os.ReadFile(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	cfg := s.config.Get()
	if len(buffer) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	if int64(len(buffer)) > cfg.Uploads.Wallpaper {
		return nil, apperr.BadRequest("图片大小超过系统限制")
	}
	declared := strings.ToLower(strings.TrimSpace(strings.Split(blob.Mime, ";")[0]))
	if declared != "" && !strings.HasPrefix(declared, "image/") && declared != "application/octet-stream" {
		return nil, apperr.BadRequest("只支持图片文件")
	}
	imgMeta, err := imageutil.ReadImageMeta(buffer)
	if err != nil {
		return nil, apperr.BadRequest("无法识别图片，请上传 JPG/PNG/WebP 等格式")
	}
	if imgMeta.Width <= 0 || imgMeta.Height <= 0 {
		return nil, apperr.BadRequest("图片尺寸不合法")
	}
	if int64(imgMeta.Width)*int64(imgMeta.Height) > 80_000_000 {
		return nil, apperr.BadRequest("图片尺寸过大")
	}
	format, ok := imageutil.HostedMime(imgMeta.Type)
	if !ok {
		return nil, apperr.BadRequest("不支持的图片格式")
	}
	itemTitle := truncateString(strings.TrimSpace(title), 100)
	if itemTitle == "" {
		itemTitle = "未命名壁纸"
	}
	ownerName, ownerUsername := s.libraryInstantOwnerNames(ctx, userID)
	build := func(rowID, rowTitle, rowPath, rowType, rowVisibility string, width, height int, size int64, createdAt, updatedAt int64) *libInstantWallpaperResult {
		return &libInstantWallpaperResult{
			ID: rowID, Title: rowTitle, Type: rowType, Width: width, Height: height, Size: size,
			Visibility: rowVisibility, OwnerID: userID, OwnerName: ownerName, OwnerUsername: ownerUsername,
			Favorite: false, FavoriteCount: 0, CreatedAt: createdAt, UpdatedAt: updatedAt,
			URL: "/api/wallpapers/file/" + rowID, ThumbURL: "/api/wallpapers/thumb/" + rowID + "?v=3",
		}
	}

	var existing *libInstantWallpaperResult
	var row libInstantWallpaperResult
	scanErr := s.db.SQL.QueryRowContext(ctx,
		`SELECT id, title, type, width, height, size, visibility, created_at, updated_at
		 FROM wallpaper WHERE user_id = ? AND path = ? AND deleted_at IS NULL
		 ORDER BY created_at LIMIT 1`, userID, blob.Hash).
		Scan(&row.ID, &row.Title, &row.Type, &row.Width, &row.Height, &row.Size, &row.Visibility, &row.CreatedAt, &row.UpdatedAt)
	if scanErr == nil {
		existing = build(row.ID, row.Title, blob.Hash, row.Type, row.Visibility, row.Width, row.Height, row.Size, row.CreatedAt, row.UpdatedAt)
		existing.Duplicate = true
		return existing, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}

	scanErr = s.db.SQL.QueryRowContext(ctx,
		`SELECT id, type, width, height, size, created_at FROM wallpaper
		 WHERE user_id = ? AND path = ? ORDER BY created_at DESC, id DESC LIMIT 1`, userID, blob.Hash).
		Scan(&row.ID, &row.Type, &row.Width, &row.Height, &row.Size, &row.CreatedAt)
	if scanErr == nil {
		now := timeutil.NowMs()
		if _, err := s.db.SQL.ExecContext(ctx,
			`UPDATE wallpaper SET deleted_at = NULL, title = ?, type = ?, visibility = ?, updated_at = ?
			 WHERE id = ? AND user_id = ?`,
			itemTitle, wallType, visibility, now, row.ID, userID); err != nil {
			return nil, err
		}
		restored := build(row.ID, itemTitle, blob.Hash, wallType, visibility, row.Width, row.Height, row.Size, row.CreatedAt, now)
		restored.Duplicate = true
		restored.Restored = true
		return restored, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}

	var count int64
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM wallpaper WHERE user_id = ?", userID).Scan(&count); err != nil {
		return nil, err
	}
	if count+1 > int64(cfg.Limits.Wallpapers.Count) {
		return nil, apperr.BadRequest(fmt.Sprintf("壁纸数量已达上限（%d 张），请先删除旧壁纸", cfg.Limits.Wallpapers.Count))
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
	if _, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO wallpaper (id, user_id, title, path, type, width, height, size, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newID, userID, itemTitle, stored.Hash, wallType, imgMeta.Width, imgMeta.Height, len(buffer), visibility, now, now); err != nil {
		_ = s.lib.RemoveRef(ctx, "wallpaper", newID)
		return nil, err
	}
	s.pushToUser(userID, "wallpapers", gin.H{"type": "library"})
	return build(newID, itemTitle, stored.Hash, wallType, visibility, imgMeta.Width, imgMeta.Height, int64(len(buffer)), now, now), nil
}

func (s *serverState) libraryInstantOwnerNames(ctx context.Context, userID string) (string, string) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil || row == nil {
		return "", ""
	}
	name := row.DisplayName
	if name == "" {
		name = row.Username
	}
	return name, row.Username
}

/* ----------------------------------- 聊天 ----------------------------------- */

type libInstantChatAttachment struct {
	Key  string `json:"key"`
	URL  string `json:"url"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
	Type string `json:"type"`
}

var libInstantChatInvalidNameChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
var libInstantChatWhitespace = regexp.MustCompile(`\s+`)

func libInstantSanitizeChatName(value, fallback string) string {
	name := libInstantChatInvalidNameChars.ReplaceAllString(value, "")
	name = libInstantChatWhitespace.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	name = truncateString(name, 120)
	if name == "" {
		return fallback
	}
	return name
}

var libInstantImageMimeExt = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif",
	"image/webp": "webp", "image/avif": "avif",
}

var libInstantVoiceMimeExt = map[string]string{
	"audio/webm": "webm", "audio/ogg": "ogg", "audio/mpeg": "mp3",
	"audio/wav": "wav", "audio/mp4": "m4a",
}

var libInstantExtMime = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif",
	"webm": "audio/webm", "ogg": "audio/ogg", "mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4",
}

func libInstantAttachmentSpec(kind, rawMime, originalName string) (string, string, error) {
	normalized := imageutil.NormalizeImageMime(rawMime)
	ext := ""
	switch kind {
	case "image":
		ext = libInstantImageMimeExt[normalized]
		if ext == "" {
			return "", "", apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 图片")
		}
	case "voice":
		ext = libInstantVoiceMimeExt[normalized]
		if ext == "" {
			return "", "", apperr.BadRequest("不支持的语音格式")
		}
	default:
		if dot := strings.LastIndexByte(originalName, '.'); dot >= 0 && dot < len(originalName)-1 {
			rawExt := strings.ToLower(originalName[dot+1:])
			var b strings.Builder
			for _, r := range rawExt {
				if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
					b.WriteRune(r)
				}
			}
			ext = truncateString(b.String(), 10)
		}
		if ext == "" {
			ext = "bin"
		}
	}
	mime := libInstantExtMime[ext]
	if mime == "" {
		mime = "application/octet-stream"
	}
	return ext, mime, nil
}

func (s *serverState) libraryInstantChatTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	kind, err := libInstantParseEnum(meta, "kind", true, []string{"image", "voice", "file"}, "")
	if err != nil {
		return nil, err
	}
	name, err := libInstantRequiredTrimmed(meta, "name", 255)
	if err != nil {
		return nil, err
	}
	mimeOverride, err := libInstantOptionalString(meta, "mime", 200, false)
	if err != nil {
		return nil, err
	}
	conversationID, err := libInstantOptionalString(meta, "conversationId", 64, false)
	if err != nil {
		return nil, err
	}
	replyToID, err := libInstantOptionalString(meta, "replyToId", 64, false)
	if err != nil {
		return nil, err
	}
	duration, err := libInstantOptionalInt(meta, "duration", 0, 3600, true)
	if err != nil {
		return nil, err
	}
	rawMime := blob.Mime
	if mimeOverride != nil && *mimeOverride != "" {
		rawMime = *mimeOverride
	}
	if _, specMime, err := libInstantAttachmentSpec(kind, rawMime, name); err != nil {
		return nil, err
	} else {
		cfg := s.config.Get()
		var limit int64
		limitMsg := ""
		switch kind {
		case "image":
			limit = cfg.Uploads.ChatImage
			limitMsg = "图片不能超过 20MB"
		case "voice":
			limit = cfg.Uploads.ChatVoice
			limitMsg = "语音不能超过 50MB"
		default:
			limit = cfg.Uploads.ChatFile
			limitMsg = "文件不能超过 10GB"
		}
		if blob.Size > limit {
			return nil, apperr.BadRequest(limitMsg)
		}
		if err := s.lib.SetRef(ctx, "chat", userID+":"+blob.Hash, userID, blob.Hash); err != nil {
			return nil, err
		}
		spec := libInstantChatAttachment{
			Key: blob.Hash, URL: "/api/chat/file/" + blob.Hash,
			Name: libInstantSanitizeChatName(name, map[bool]string{true: "图片", false: "文件"}[kind == "image"]),
			Size: blob.Size, Mime: specMime, Type: kind,
		}
		if conversationID == nil || *conversationID == "" {
			return spec, nil
		}
		message, err := s.libraryInstantSendChatMessage(ctx, userID, blob, spec, kind, duration, replyToID, *conversationID)
		if err != nil {
			return nil, err
		}
		return struct {
			libInstantChatAttachment
			Message any `json:"message"`
		}{spec, message}, nil
	}
}

func (s *serverState) libraryInstantSendChatMessage(ctx context.Context, userID string, blob *library.BlobInfo, spec libInstantChatAttachment, kind string, duration int64, replyToID *string, conversationID string) (any, error) {
	var convType string
	err := s.db.SQL.QueryRowContext(ctx, "SELECT type FROM chat_conversation WHERE id = ?", conversationID).Scan(&convType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("会话不存在")
	}
	if err != nil {
		return nil, err
	}
	var one int
	err = s.db.SQL.QueryRowContext(ctx,
		"SELECT 1 FROM chat_member WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL",
		conversationID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("会话不存在")
	}
	if err != nil {
		return nil, err
	}
	if convType == "direct" {
		var peerID string
		_ = s.db.SQL.QueryRowContext(ctx,
			"SELECT user_id FROM chat_member WHERE conversation_id = ? AND user_id <> ? AND left_at IS NULL LIMIT 1",
			conversationID, userID).Scan(&peerID)
		if peerID != "" && peerID != userID {
			var friendCount int
			_ = s.db.SQL.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM friendship WHERE user_id = ? AND friend_id = ?", userID, peerID).Scan(&friendCount)
			if friendCount == 0 {
				return nil, apperr.Forbidden("你们还不是朋友，请先发送好友申请")
			}
		}
	}
	messageID := id.New()
	now := timeutil.NowMs()
	var replyTo any
	if replyToID != nil && *replyToID != "" {
		replyTo = *replyToID
	}
	if _, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO chat_message (id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		messageID, conversationID, userID, kind, blob.Hash, spec.Name, duration, replyTo, now); err != nil {
		return nil, err
	}
	_, _ = s.db.SQL.ExecContext(ctx, "UPDATE chat_conversation SET updated_at = ? WHERE id = ?", now, conversationID)
	userRow, _ := s.db.Users.FindByID(ctx, userID)
	fromName := ""
	fromAvatar := ""
	if userRow != nil {
		fromName = userRow.DisplayName
		if fromName == "" {
			fromName = userRow.Username
		}
		fromAvatar = toPublicUser(userRow).Avatar
	}
	thumbURL := ""
	if kind == "image" {
		if blob.Size >= 100*1024 {
			thumbURL = "/api/chat/thumb/" + blob.Hash
		} else {
			thumbURL = spec.URL
		}
	}
	return gin.H{
		"id": messageID, "conversationId": conversationID, "fromId": userID,
		"fromName": fromName, "fromAvatar": fromAvatar, "type": kind, "content": "",
		"fileUrl": spec.URL, "thumbUrl": thumbURL, "size": blob.Size, "name": spec.Name,
		"duration": duration, "replyTo": nil, "createdAt": now, "mine": true,
	}, nil
}

/* ----------------------------------- 音乐 ----------------------------------- */

type libInstantMusicResult struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist"`
	Album         string  `json:"album"`
	Duration      float64 `json:"duration"`
	Favorite      bool    `json:"favorite"`
	Visibility    string  `json:"visibility"`
	OwnerID       string  `json:"ownerId"`
	OwnerName     string  `json:"ownerName"`
	OwnerUsername string  `json:"ownerUsername"`
	Size          int64   `json:"size"`
	CreatedAt     int64   `json:"createdAt"`
	HasLyrics     bool    `json:"hasLyrics"`
	HasVideo      bool    `json:"hasVideo"`
	VideoSize     int64   `json:"videoSize"`
	StreamURL     string  `json:"streamUrl"`
	VideoURL      string  `json:"videoUrl"`
	CoverURL      string  `json:"coverUrl"`
	Lyrics        string  `json:"lyrics"`
	Duplicate     bool    `json:"duplicate"`
	Restored      bool    `json:"restored"`
}

var libInstantAudioExtMime = map[string]string{
	"mp3": "audio/mpeg", "flac": "audio/flac", "wav": "audio/wav", "ogg": "audio/ogg",
	"m4a": "audio/mp4", "aac": "audio/aac", "opus": "audio/opus", "webm": "audio/webm",
}

var libInstantAudioMimeExt = map[string]string{
	"audio/mpeg": "mp3", "audio/mp3": "mp3", "audio/flac": "flac", "audio/x-flac": "flac",
	"audio/wav": "wav", "audio/x-wav": "wav", "audio/ogg": "ogg", "audio/mp4": "m4a",
	"audio/aac": "aac", "audio/webm": "webm", "audio/opus": "opus",
}

func (s *serverState) libraryInstantMusicTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	filename, err := libInstantRequiredTrimmed(meta, "filename", 255)
	if err != nil {
		return nil, err
	}
	visibility, err := libInstantParseEnum(meta, "visibility", false, []string{"public", "private"}, "private")
	if err != nil {
		return nil, err
	}
	playlistRaw, err := libInstantOptionalString(meta, "playlistId", 64, true)
	if err != nil {
		return nil, err
	}
	playlistID := ""
	if playlistRaw != nil {
		playlistID = strings.TrimSpace(*playlistRaw)
	}
	if playlistID != "" {
		var one int
		scanErr := s.db.SQL.QueryRowContext(ctx,
			"SELECT 1 FROM music_playlist WHERE id = ? AND user_id = ? AND deleted_at IS NULL",
			playlistID, userID).Scan(&one)
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, apperr.NotFound("歌单不存在")
		}
		if scanErr != nil {
			return nil, scanErr
		}
	}

	ext := ""
	if dot := strings.LastIndexByte(filename, '.'); dot >= 0 && dot < len(filename)-1 {
		candidate := strings.ToLower(filename[dot+1:])
		if _, ok := libInstantAudioExtMime[candidate]; ok {
			ext = candidate
		}
	}
	if ext == "" {
		rawMime := strings.ToLower(strings.TrimSpace(strings.Split(blob.Mime, ";")[0]))
		ext = libInstantAudioMimeExt[rawMime]
	}
	if ext == "" {
		return nil, apperr.BadRequest("只支持 mp3/flac/wav/ogg/m4a 等音频格式")
	}
	safeMime := libInstantAudioExtMime[ext]
	if s.lib.BlobMime(ctx, blob.Hash) != safeMime {
		_ = s.lib.UpdateBlobMime(ctx, blob.Hash, safeMime)
	}
	title := filename
	if dot := strings.LastIndexByte(title, '.'); dot > 0 {
		title = title[:dot]
	}
	title = truncateString(strings.TrimSpace(title), 200)
	if title == "" {
		title = "未命名歌曲"
	}
	ownerName, ownerUsername := s.libraryInstantOwnerNames(ctx, userID)
	build := func(rowID, rowTitle, rowVisibility string, size int64, createdAt, updatedAt int64) *libInstantMusicResult {
		return &libInstantMusicResult{
			ID: rowID, Title: rowTitle, Artist: "", Album: "", Duration: 0, Favorite: false,
			Visibility: rowVisibility, OwnerID: userID, OwnerName: ownerName, OwnerUsername: ownerUsername,
			Size: size, CreatedAt: createdAt, HasLyrics: false, HasVideo: false, VideoSize: 0,
			StreamURL: "/api/music/stream/" + rowID, VideoURL: "", CoverURL: "", Lyrics: "",
		}
	}

	var rowID, rowVisibility string
	var rowSize, rowCreated int64
	scanErr := s.db.SQL.QueryRowContext(ctx,
		`SELECT id, visibility, size, created_at FROM music_track
		 WHERE user_id = ? AND path = ? AND deleted_at IS NULL ORDER BY created_at LIMIT 1`,
		userID, blob.Hash).Scan(&rowID, &rowVisibility, &rowSize, &rowCreated)
	if scanErr == nil {
		result := build(rowID, title, rowVisibility, rowSize, rowCreated, rowCreated)
		s.libraryInstantAttachPlaylist(ctx, userID, playlistID, rowID)
		result.Duplicate = true
		return result, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}

	scanErr = s.db.SQL.QueryRowContext(ctx,
		`SELECT id, visibility, size, created_at FROM music_track
		 WHERE user_id = ? AND path = ? ORDER BY created_at DESC, id DESC LIMIT 1`,
		userID, blob.Hash).Scan(&rowID, &rowVisibility, &rowSize, &rowCreated)
	if scanErr == nil {
		now := timeutil.NowMs()
		if _, err := s.db.SQL.ExecContext(ctx,
			`UPDATE music_track SET deleted_at = NULL, title = ?, artist = '', album = '',
			 lyrics = '', visibility = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
			title, visibility, now, rowID, userID); err != nil {
			return nil, err
		}
		s.libraryInstantAttachPlaylist(ctx, userID, playlistID, rowID)
		result := build(rowID, title, visibility, rowSize, rowCreated, now)
		result.Duplicate = true
		result.Restored = true
		return result, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}

	cfg := s.config.Get()
	var count int64
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_track WHERE user_id = ?", userID).Scan(&count); err != nil {
		return nil, err
	}
	if count+1 > int64(cfg.Limits.Music.Tracks) {
		return nil, apperr.BadRequest(fmt.Sprintf("音乐数量已达上限（%d 首），请先删除旧歌曲", cfg.Limits.Music.Tracks))
	}
	newID := id.New()
	now := timeutil.NowMs()
	if err := s.lib.SetRef(ctx, "music", newID, userID, blob.Hash); err != nil {
		return nil, err
	}
	if _, err := s.db.SQL.ExecContext(ctx,
		`INSERT INTO music_track
		 (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
		  lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
		 VALUES (?, ?, ?, '', '', 0, ?, '', '', 0, '', ?, ?, '', '', '', ?, ?)`,
		newID, userID, title, blob.Hash, visibility, blob.Size, now, now); err != nil {
		_ = s.lib.RemoveRef(ctx, "music", newID)
		return nil, err
	}
	s.libraryInstantAttachPlaylist(ctx, userID, playlistID, newID)
	return build(newID, title, visibility, blob.Size, now, now), nil
}

func (s *serverState) libraryInstantAttachPlaylist(ctx context.Context, userID, playlistID, trackID string) {
	if playlistID == "" {
		return
	}
	cfg := s.config.Get()
	var count int64
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_playlist_item WHERE playlist_id = ?", playlistID).Scan(&count); err != nil {
		return
	}
	var exists int
	_ = s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?",
		playlistID, trackID).Scan(&exists)
	if exists == 0 && count+1 > int64(cfg.Limits.Music.PlaylistTracks) {
		return
	}
	res, err := s.db.SQL.ExecContext(ctx,
		`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
		 VALUES (?, ?, (SELECT COALESCE(MIN(sort_order), 1024) - 1024 FROM music_playlist_item WHERE playlist_id = ?))`,
		playlistID, trackID, playlistID)
	if err != nil {
		return
	}
	if affected, _ := res.RowsAffected(); affected > 0 {
		_, _ = s.db.SQL.ExecContext(ctx, "UPDATE music_playlist SET updated_at = ? WHERE id = ?", timeutil.NowMs(), playlistID)
		s.pushToUser(userID, "music", gin.H{"type": "playlists", "userId": userID})
	}
}
