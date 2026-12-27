package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/multipart"
)

const maxAvatarPixels = 40_000_000

var avatarMimeExt = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/gif":  "gif",
	"image/webp": "webp",
	"image/bmp":  "bmp",
}

func isUnsupportedImage(buf []byte) bool {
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

func (s *serverState) avatarSave(ctx context.Context, userID string, buffer []byte, mime string) (*PublicUser, error) {
	if len(buffer) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	cfg := s.config.Get()
	if int64(len(buffer)) > cfg.Uploads.Avatar {
		return nil, apperr.BadRequest("头像大小超过系统限制")
	}
	if isUnsupportedImage(buffer) {
		return nil, apperr.BadRequestCode("只支持 PNG/JPG/GIF/WebP/BMP", "UNSUPPORTED_IMAGE_FORMAT")
	}
	meta, err := imageutil.ReadImageMeta(buffer)
	if err != nil {
		return nil, apperr.BadRequest("无法识别图片格式")
	}
	if meta.Width <= 0 || meta.Height <= 0 {
		return nil, apperr.BadRequest("图片尺寸不合法")
	}
	if int64(meta.Width)*int64(meta.Height) > maxAvatarPixels {
		return nil, apperr.BadRequest("图片尺寸过大")
	}
	declared := imageutil.NormalizeImageMime(mime)
	detected := meta.Type
	if detected == "jpeg" {
		detected = "jpg"
	}
	ext := avatarMimeExt[declared]
	if ext == "" {
		if hosted, ok := imageutil.HostedMime(detected); ok {
			ext = hosted.Ext
		} else {
			ext = ""
		}
	}
	if ext == "" {
		return nil, apperr.BadRequestCode("只支持 PNG/JPG/GIF/WebP/BMP", "UNSUPPORTED_IMAGE_FORMAT")
	}
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	mimeType := ""
	if _, ok := avatarMimeExt[declared]; ok {
		mimeType = declared
	} else if ext == "jpg" {
		mimeType = "image/jpeg"
	} else {
		mimeType = "image/" + ext
	}
	stored, err := s.lib.StoreBuffer(ctx, buffer, mimeType)
	if err != nil {
		return nil, err
	}
	if err := s.lib.SetRef(ctx, "avatar", userID, userID, stored.Hash); err != nil {
		return nil, err
	}
	updated, err := s.setAvatar(ctx, userID, stored.Hash)
	if err != nil {
		return nil, err
	}
	clearUserAvatarThumbnails(s.paths.AvatarsThumbDir, userID)
	return updated, nil
}

func (s *serverState) avatarRemove(ctx context.Context, userID string) (*PublicUser, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	if row.Avatar != "" && library.IsBlobHash(row.Avatar) {
		if err := s.lib.RemoveRef(ctx, "avatar", userID); err != nil {
			return nil, err
		}
	}
	updated, err := s.setAvatar(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	clearUserAvatarThumbnails(s.paths.AvatarsThumbDir, userID)
	return updated, nil
}

func (s *serverState) avatarFileInfo(ctx context.Context, userID string) (int64, string, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return 0, "", err
	}
	if row == nil || row.Avatar == "" || !library.IsBlobHash(row.Avatar) {
		return 0, "", apperr.NotFound("头像不存在")
	}
	return row.UpdatedAt, row.Avatar, nil
}

func (s *serverState) serveAvatarOriginal(c *gin.Context, userID string) bool {
	_, hash, err := s.avatarFileInfo(c.Request.Context(), userID)
	if err != nil {
		abortWithError(c, err)
		return false
	}
	data, err := os.ReadFile(s.paths.BlobPath(hash))
	if err != nil {
		abortWithError(c, apperr.NotFound("头像不存在"))
		return false
	}
	mime := s.lib.BlobMime(c.Request.Context(), hash)
	c.Header("Cache-Control", "private, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	if mime != "" {
		c.Header("Content-Type", mime)
	}
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
	return true
}

func (s *serverState) handleGetAvatar(c *gin.Context) {
	userID := c.Param("userId")
	if !id.IsUlid(userID) {
		abortWithError(c, fieldError("", "用户标识不正确"))
		return
	}
	original, err := parseAvatarOriginalQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if original {
		s.serveAvatarOriginal(c, userID)
		return
	}
	updatedAt, hash, err := s.avatarFileInfo(c.Request.Context(), userID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetBase := filepath.Join(s.paths.AvatarsThumbDir, fmt.Sprintf("%s-%d", userID, updatedAt))
	thumbPath, thumbErr := imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:      s.paths.BlobPath(hash),
		Target:      targetBase,
		Size:        thumbnailSizeAvatar,
		Fit:         "cover",
		Quality:     85,
		FailMessage: "无法生成头像缩略图",
	})
	if thumbErr == nil {
		if data, readErr := os.ReadFile(thumbPath); readErr == nil {
			c.Header("Cache-Control", "private, max-age=86400")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Content-Type", mediaMimeFromExt(thumbPath))
			c.Status(http.StatusOK)
			_, _ = c.Writer.Write(data)
			return
		}
	}
	// 缩略图失败时回退原图
	s.serveAvatarOriginal(c, userID)
}

func (s *serverState) handleUploadAvatar(c *gin.Context) {
	cfg := s.config.Get()
	form, err := multipart.ReadSingleFile(c.Request, multipart.Options{
		FileSize:    cfg.Uploads.Avatar,
		MaxFields:   2,
		SizeMessage: "头像大小超过系统限制",
	})
	if errors.Is(err, multipart.ErrAborted) {
		c.Abort()
		return
	}
	if err != nil {
		abortWithError(c, err)
		return
	}
	if form == nil || form.File == nil {
		abortWithError(c, apperr.BadRequest("请选择图片"))
		return
	}
	user := currentUserFrom(c)
	updated, err := s.avatarSave(c.Request.Context(), user.ID, form.File.Buffer, form.File.Mime)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, updated)
}

func (s *serverState) handleRemoveAvatar(c *gin.Context) {
	user := currentUserFrom(c)
	updated, err := s.avatarRemove(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}
