package httpapi

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/multipart"
)

/* ------------------------------- 通用参数解析 ------------------------------- */

func mediaQueryFirst(c *gin.Context, field string) (string, bool) {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return "", false
	}
	values, ok := c.Request.URL.Query()[field]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

func mediaParseCoerceInt(field, raw string, minVal, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	var n float64
	if trimmed == "" {
		n = 0
	} else {
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, fieldError(field, "无效输入：期望 number，实际接收 NaN")
		}
		n = parsed
	}
	if math.Trunc(n) != n || math.Abs(n) > 9007199254740991 {
		return 0, fieldError(field, "无效输入：期望 int，实际接收 数字")
	}
	if n < float64(minVal) {
		return 0, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", minVal))
	}
	if maxVal > 0 && n > float64(maxVal) {
		return 0, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", maxVal))
	}
	return int(n), nil
}

func mediaQueryIntDefault(c *gin.Context, field string, def, minVal, maxVal int) (int, error) {
	raw, ok := mediaQueryFirst(c, field)
	if !ok {
		return def, nil
	}
	return mediaParseCoerceInt(field, raw, minVal, maxVal)
}

func mediaQueryOptionalInt(c *gin.Context, field string, minVal, maxVal int) (*int, error) {
	raw, ok := mediaQueryFirst(c, field)
	if !ok {
		return nil, nil
	}
	value, err := mediaParseCoerceInt(field, raw, minVal, maxVal)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func mediaQueryOptionalString(c *gin.Context, field string, maxLen int) (string, error) {
	raw, ok := mediaQueryFirst(c, field)
	if !ok {
		return "", nil
	}
	if err := checkStringRange(raw, field, 0, maxLen, "", ""); err != nil {
		return "", err
	}
	return raw, nil
}

func mediaParsePageQuery(c *gin.Context) (int, int, string, error) {
	page, err := mediaQueryIntDefault(c, "page", 1, 1, 0)
	if err != nil {
		return 0, 0, "", err
	}
	pageSize, err := mediaQueryIntDefault(c, "pageSize", 60, 1, 200)
	if err != nil {
		return 0, 0, "", err
	}
	limit, err := mediaQueryOptionalInt(c, "limit", 1, 200)
	if err != nil {
		return 0, 0, "", err
	}
	if limit != nil {
		pageSize = *limit
	}
	rawCursor, err := mediaQueryOptionalString(c, "cursor", 4096)
	if err != nil {
		return 0, 0, "", err
	}
	return page, pageSize, rawCursor, nil
}

func mediaParseIDsFromObject(obj map[string]any, field string, bulkLimit int) ([]string, error) {
	raw, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "数组", nil, false)
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", raw, true)
	}
	if len(arr) < 1 {
		return nil, fieldError(field, "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		itemField := fmt.Sprintf("%s.%d", field, i)
		str, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(itemField, "string", item, true)
		}
		if !id.IsUlid(str) {
			return nil, fieldError(itemField, "ID 格式不正确")
		}
		ids = append(ids, str)
	}
	if bulkLimit <= 0 {
		bulkLimit = 5000
	}
	if len(ids) > bulkLimit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return ids, nil
}

func mediaParseIDsInput(c *gin.Context, bulkLimit int) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return mediaParseIDsFromObject(obj, "ids", bulkLimit)
}

func mediaParseRequiredBool(obj map[string]any, field string) (bool, error) {
	value, present, err := zBool(obj, field)
	if err != nil {
		return false, err
	}
	if !present {
		return false, invalidTypeError(field, "boolean", nil, false)
	}
	return value, nil
}

func mediaParseEnumStrict(value, field string, allowed ...string) (string, error) {
	for _, item := range allowed {
		if value == item {
			return value, nil
		}
	}
	quoted := make([]string, len(allowed))
	for i, item := range allowed {
		quoted[i] = `"` + item + `"`
	}
	return "", fieldError(field, "无效选项：期望以下之一 "+strings.Join(quoted, "|"))
}

func mediaParseRequiredEnum(obj map[string]any, field string, allowed ...string) (string, error) {
	value, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	return mediaParseEnumStrict(value, field, allowed...)
}

func mediaParseNullableULID(obj map[string]any, field string) (*string, error) {
	value, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "string", nil, false)
	}
	if value == nil {
		return nil, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, invalidTypeError(field, "string", value, true)
	}
	if !id.IsUlid(str) {
		return nil, fieldError(field, "ID 格式不正确")
	}
	return &str, nil
}

func mediaParseRootID(idValue string) error {
	if !id.IsUlid(idValue) {
		return fieldError("", "ID 格式不正确")
	}
	return nil
}

func mediaParseFieldID(field, idValue string) error {
	if !id.IsUlid(idValue) {
		return fieldError(field, "ID 格式不正确")
	}
	return nil
}

/* --------------------------------- 图床路由 --------------------------------- */

func (s *serverState) registerImageRoutes(api *gin.RouterGroup) {
	images := api.Group("/images", s.session.requireAuth())
	images.GET("", s.handleImageList)
	images.GET("/", s.handleImageList)
	images.GET("/counts", s.handleImageCounts)
	images.GET("/thumb/:id", s.handleImageThumb)
	images.GET("/file/:id", s.handleImageFile)
	images.POST("/batch/delete", s.handleImageBatchDelete)
	images.GET("/trash", s.handleImageTrashList)
	images.POST("/trash/restore", s.handleImageRestore)
	images.POST("/trash/purge", s.handleImagePurge)
	images.DELETE("/trash", s.handleImageEmptyTrash)
	images.DELETE("/:id", s.handleImageDelete)
	images.POST("/upload", s.handleImageUpload)
}

func (s *serverState) notifyImageLibrary(userID string) {
	s.pushToUser(userID, "images", map[string]any{"type": "library"})
}

func (s *serverState) handleImageList(c *gin.Context) {
	page, pageSize, rawCursor, err := mediaParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaImageList(c.Request.Context(), user.ID, page, pageSize, rawCursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleImageCounts(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.mediaImageCounts(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleImageThumb(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseRootID(idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	thumbPath, err := s.mediaImageThumbnail(c.Request.Context(), user.ID, idValue)
	if err != nil {
		s.handleImageFile(c)
		return
	}
	f, info, err := mediaOpenFileWithInfo(thumbPath)
	if err != nil {
		s.handleImageFile(c)
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	mediaServeOpened(c, f, info, filepath.Base(thumbPath), mediaMimeFromExt(thumbPath))
}

func (s *serverState) handleImageFile(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseRootID(idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	filePath, mime, err := s.mediaImageFile(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	f, info, err := mediaOpenFileWithInfo(filePath)
	if err != nil {
		abortWithError(c, apperr.NotFound("图片不存在"))
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	mediaServeOpened(c, f, info, filepath.Base(filePath), mime)
}

func (s *serverState) handleImageTrashList(c *gin.Context) {
	page, pageSize, rawCursor, err := mediaParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaImageTrashList(c.Request.Context(), user.ID, page, pageSize, rawCursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleImageRestore(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	restored, err := s.mediaImageRestore(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.JSON(http.StatusOK, map[string]any{"restored": restored})
}

func (s *serverState) handleImagePurge(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	purged, err := s.mediaImagePurge(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.JSON(http.StatusOK, map[string]any{"purged": purged})
}

func (s *serverState) handleImageEmptyTrash(c *gin.Context) {
	user := currentUserFrom(c)
	purged, err := s.mediaImageEmptyTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.JSON(http.StatusOK, map[string]any{"purged": purged})
}

func (s *serverState) handleImageBatchDelete(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.mediaImageRemoveMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleImageDelete(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseRootID(idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.mediaImageRemove(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleImageUpload(c *gin.Context) {
	cfg := s.config.Get()
	form, err := multipart.ReadSingleFile(c.Request, multipart.Options{
		FileSize:    cfg.Uploads.ImageHost,
		MaxFields:   5,
		SizeMessage: "图片大小超过系统限制",
	})
	if errors.Is(err, multipart.ErrAborted) {
		c.Abort()
		return
	}
	if err != nil {
		abortWithError(c, err)
		return
	}
	if form.File == nil {
		abortWithError(c, apperr.BadRequest("请选择图片"))
		return
	}
	title := form.Fields["title"]
	if title == "" {
		title = form.File.Filename
	}
	user := currentUserFrom(c)
	item, err := s.mediaImageSave(c.Request.Context(), user.ID, form.File.Buffer, form.File.Mime, title)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyImageLibrary(user.ID)
	c.JSON(http.StatusCreated, item)
}

/* ------------------------------- 公开图床 /i ------------------------------- */

// 公开图片内容可能因删除、缩略图补全而变化，使用可重新验证的短缓存，不能标记 immutable。
const (
	mediaPublicImageCache         = "public, max-age=300, stale-while-revalidate=60"
	mediaPublicImageFallbackCache = "public, max-age=60, stale-while-revalidate=30"
)

var mediaPublicImageLimiters sync.Map

func (s *serverState) mediaPublicImageLimiter() *memoryRateLimiter {
	if existing, ok := mediaPublicImageLimiters.Load(s); ok {
		return existing.(*memoryRateLimiter)
	}
	limiter := newMemoryRateLimiter(func() rateLimitConfig {
		limit := 120
		if s.config != nil {
			if configured := s.config.Get().RateLimits.APIPerMinute; configured > limit {
				limit = configured
			}
		}
		return rateLimitConfig{
			limit:    limit,
			windowMs: 60_000,
			detail:   "图片请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)
	actual, _ := mediaPublicImageLimiters.LoadOrStore(s, limiter)
	return actual.(*memoryRateLimiter)
}

func (s *serverState) registerPublicImageRoute(engine *gin.Engine) {
	group := engine.Group("/i", s.mediaPublicImageLimiter().Middleware(), func(c *gin.Context) {
		c.Header("Cross-Origin-Resource-Policy", "cross-origin")
		c.Next()
	})
	group.GET("/:id/thumb", s.handlePublicImageThumb)
	group.GET("/:id", s.handlePublicImage)
}

func (s *serverState) handlePublicImageThumb(c *gin.Context) {
	thumbPath, err := s.mediaImagePublicThumbnail(c.Request.Context(), c.Param("id"))
	if err != nil {
		s.handlePublicImageFallback(c)
		return
	}
	f, info, err := mediaOpenFileWithInfo(thumbPath)
	if err != nil {
		s.handlePublicImageFallback(c)
		return
	}
	c.Header("Cache-Control", mediaPublicImageCache)
	c.Header("ETag", fileWeakETag(info))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	mediaServeOpened(c, f, info, filepath.Base(thumbPath), mediaMimeFromExt(thumbPath))
}

func (s *serverState) handlePublicImage(c *gin.Context) {
	filePath, mime, err := s.mediaImagePublicFile(c.Request.Context(), c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.servePublicImageFile(c, filePath, mime, mediaPublicImageCache)
}

// 缩略图不可用时回退发送原图，使用更短的缓存，避免同一个缩略图 URL 长期缓存原图内容。
func (s *serverState) handlePublicImageFallback(c *gin.Context) {
	filePath, mime, err := s.mediaImagePublicFile(c.Request.Context(), c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.servePublicImageFile(c, filePath, mime, mediaPublicImageFallbackCache)
}

func (s *serverState) servePublicImageFile(c *gin.Context, filePath, mime, cacheControl string) {
	f, info, err := mediaOpenFileWithInfo(filePath)
	if err != nil {
		abortWithError(c, apperr.NotFound("图片不存在"))
		return
	}
	c.Header("Cache-Control", cacheControl)
	c.Header("ETag", fileWeakETag(info))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	mediaServeOpened(c, f, info, filepath.Base(filePath), mime)
}
