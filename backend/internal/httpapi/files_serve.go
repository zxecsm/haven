package httpapi

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

var fileNeverInlineExt = map[string]bool{
	"html": true, "htm": true, "xhtml": true, "xht": true, "shtml": true,
	"xml": true, "xsl": true, "xslt": true, "js": true, "mjs": true, "cjs": true, "hta": true,
}

func fileCanInline(name, mime string) bool {
	if fileNeverInlineExt[fileExtensionOf(name)] {
		return false
	}
	if mime != "" && fileDangerousMIMERegex.MatchString(mime) {
		return false
	}
	return true
}

// fileEncodeURIComponent 对齐 JS encodeURIComponent 的保留字符集合。
func fileEncodeURIComponent(value string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == '.' || ch == '!' || ch == '~' || ch == '*' || ch == '\'' ||
			ch == '(' || ch == ')' {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[ch>>4])
		b.WriteByte(hexDigits[ch&0x0f])
	}
	return b.String()
}

func fileResponseError(c *gin.Context, err error, mode string) {
	if err == nil {
		return
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, syscall.ENOTDIR) {
		abortWithError(c, apperr.New("FILE_NOT_FOUND", "文件不存在", 404, "文件不存在或已被删除"))
		return
	}
	if mode == "download" {
		abortWithError(c, apperr.New("DOWNLOAD_FAILED", "下载失败", 500, ""))
		return
	}
	abortWithError(c, apperr.New("FILE_SEND_FAILED", "文件发送失败", 500, ""))
}

func fileWeakETag(info os.FileInfo) string {
	return fmt.Sprintf(`W/"%s-%s"`, strconv.FormatInt(info.Size(), 16), strconv.FormatInt(info.ModTime().UnixMilli(), 16))
}

func fileServeOpen(c *gin.Context, abs, name string, inline bool, mime, cacheControl, mode string) {
	f, err := os.Open(abs)
	if err != nil {
		fileResponseError(c, err, mode)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		fileResponseError(c, err, mode)
		return
	}
	if info.IsDir() {
		abortWithError(c, apperr.BadRequest("不是文件"))
		return
	}
	if !fileCanInline(name, mime) {
		inline = false
	}
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	filename := name
	if filename == "" {
		filename = "download"
	}
	if cacheControl != "" {
		c.Header("Cache-Control", cacheControl)
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", mime)
	c.Header("Content-Disposition", disposition+"; filename*=UTF-8''"+fileEncodeURIComponent(filename))
	if inline && (fileExtensionOf(filename) == "svg" || strings.Contains(strings.ToLower(mime), "image/svg+xml")) {
		c.Header("Content-Security-Policy", "sandbox")
	}
	etag := fileWeakETag(info)
	c.Header("ETag", etag)
	if inm := c.GetHeader("If-None-Match"); inm != "" {
		for _, part := range strings.Split(inm, ",") {
			p := strings.TrimSpace(part)
			if p == etag || p == "*" {
				c.Status(http.StatusNotModified)
				return
			}
		}
	}
	http.ServeContent(c.Writer, c.Request, filename, info.ModTime(), f)
}

func (s *serverState) handleFileRaw(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.fileResolveDownload(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	inline := c.Query("download") != "1"
	fileServeOpen(c, target.Abs, target.Name, inline, fileMimeOf(target.Name), "private, no-store", "raw")
}

func (s *serverState) handleFileDownload(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.fileResolveDownload(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, target.Abs, target.Name, false, fileMimeOf(target.Name), "private, no-store", "download")
}

var fileThumbImageExt = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true,
	"avif": true, "bmp": true, "ico": true, "svg": true,
}

func (s *serverState) handleFileThumb(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	resolved, err := s.fileResolveExisting(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		abortWithError(c, apperr.BadRequest("不是文件"))
		return
	}
	if !fileThumbImageExt[fileExtensionOf(resolved.Real)] {
		abortWithError(c, apperr.BadRequest("不是图片文件"))
		return
	}
	mtime := resolved.TargetStat.ModTime().UnixMilli()
	size := resolved.TargetStat.Size()
	key := fileSHA256Hex(fmt.Sprintf("%s:%d:%d:thumb-v1", resolved.Rel, mtime, size))[:32]
	targetBase := filepath.Join(s.paths.ThumbnailsDir, user.ID, key)
	thumbPath, err := imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:          resolved.Real,
		Target:          targetBase,
		Size:            thumbnailSizeList,
		Fit:             "inside",
		Quality:         78,
		FailMessage:     "无法生成缩略图",
		OversizeMessage: "图片尺寸过大，无法生成缩略图",
	})
	if err != nil {
		// 缩略图失败时回退原图（缩略图只是优化，不应让图片在列表里直接裂掉）。
		s.serveFileThumbFallback(c, resolved)
		return
	}
	ext := fileExtensionOf(thumbPath)
	contentType := "application/octet-stream"
	switch ext {
	case "png":
		contentType = "image/png"
	case "jpg", "jpeg":
		contentType = "image/jpeg"
	case "webp":
		contentType = "image/webp"
	}
	f, err := os.Open(thumbPath)
	if err != nil {
		s.serveFileThumbFallback(c, resolved)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.serveFileThumbFallback(c, resolved)
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", contentType)
	c.Header("ETag", fileWeakETag(info))
	http.ServeContent(c.Writer, c.Request, filepath.Base(thumbPath), info.ModTime(), f)
}

func (s *serverState) serveFileThumbFallback(c *gin.Context, resolved *fileResolved) {
	if resolved == nil || resolved.Real == "" {
		abortWithError(c, apperr.NotFound("文件不存在"))
		return
	}
	name := fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir)
	if name == "" {
		name = filepath.Base(resolved.Real)
	}
	fileServeOpen(c, resolved.Real, name, true, fileMimeOf(name), "private, max-age=31536000, immutable", "raw")
}
