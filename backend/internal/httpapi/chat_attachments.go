package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

func (s *serverState) chatThumbnailPath(ctx context.Context, key string) (string, string, error) {
	targetBase := filepath.Join(s.paths.ThumbnailsDir, "chat", fmt.Sprintf("%s-%d", key, thumbnailSizeList))
	thumbPath, err := imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:          s.paths.BlobPath(key),
		Target:          targetBase,
		Size:            thumbnailSizeList,
		Fit:             "inside",
		Quality:         78,
		FailMessage:     "无法生成缩略图",
		OversizeMessage: "图片尺寸过大，无法生成缩略图",
	})
	if err != nil {
		return "", "", err
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(thumbPath), "."))
	contentType := "application/octet-stream"
	switch ext {
	case "png":
		contentType = "image/png"
	case "jpg", "jpeg":
		contentType = "image/jpeg"
	case "webp":
		contentType = "image/webp"
	}
	return thumbPath, contentType, nil
}

func (s *serverState) chatAttachmentMime(ctx context.Context, key string) string {
	if s.lib != nil {
		mimeValue := s.lib.BlobMime(ctx, key)
		if mimeValue != "" {
			return mimeValue
		}
	}
	blob, _ := s.chatRepo().findBlob(ctx, key)
	if blob != nil && blob.Mime != "" {
		return blob.Mime
	}
	return "application/octet-stream"
}

func (s *serverState) serveChatThumb(c *gin.Context) {
	user := currentUserFrom(c)
	key := c.Param("key")
	if !library.IsBlobHash(key) {
		abortWithError(c, fieldError("", "图片名称不合法"))
		return
	}
	ok, err := s.chatRepo().userCanAccessContent(c.Request.Context(), user.ID, key)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !ok {
		abortWithError(c, apperr.NotFound("图片不存在"))
		return
	}
	thumbPath, contentType, err := s.chatThumbnailPath(c.Request.Context(), key)
	if err != nil {
		s.serveChatFile(c)
		return
	}
	f, err := os.Open(thumbPath)
	if err != nil {
		s.serveChatFile(c)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.serveChatFile(c)
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", contentType)
	http.ServeContent(c.Writer, c.Request, filepath.Base(thumbPath), info.ModTime(), f)
}

func (s *serverState) serveChatAvatar(c *gin.Context) {
	user := currentUserFrom(c)
	key := c.Param("key")
	if !chatBlobHashPattern(key) {
		abortWithError(c, fieldError("", "头像名称不合法"))
		return
	}
	ok, err := s.chatRepo().userCanAccessAvatar(c.Request.Context(), user.ID, key)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !ok {
		abortWithError(c, apperr.NotFound("头像不存在"))
		return
	}
	filePath := s.paths.BlobPath(key)
	f, err := os.Open(filePath)
	if err != nil {
		abortWithError(c, apperr.NotFound("头像不存在"))
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		abortWithError(c, apperr.NotFound("头像不存在"))
		return
	}
	mimeValue := s.chatAttachmentMime(c.Request.Context(), key)
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox")
	c.Header("Content-Type", mimeValue)
	http.ServeContent(c.Writer, c.Request, "", info.ModTime(), f)
}

func (s *serverState) serveChatFile(c *gin.Context) {
	user := currentUserFrom(c)
	key := c.Param("key")
	if !chatBlobHashPattern(key) {
		abortWithError(c, fieldError("", "附件名称不合法"))
		return
	}
	ok, err := s.chatRepo().userCanAccessContent(c.Request.Context(), user.ID, key)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !ok {
		abortWithError(c, apperr.NotFound("附件不存在"))
		return
	}
	filePath := s.paths.BlobPath(key)
	if info, statErr := os.Stat(filePath); statErr != nil || info.IsDir() {
		abortWithError(c, apperr.NotFound("附件不存在"))
		return
	}
	displayName := key
	if name, ok := c.GetQuery("name"); ok {
		displayName = name
	}
	inline := c.Query("download") != "1"
	mimeValue := s.chatAttachmentMime(c.Request.Context(), key)
	fileServeOpen(c, filePath, displayName, inline, mimeValue, "private, max-age=31536000, immutable", "raw")
}
