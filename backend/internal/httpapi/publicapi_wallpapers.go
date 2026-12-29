package httpapi

import (
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

// 公开壁纸可能被改为私有或删除，使用可重新验证的短缓存，不能标记 immutable。
const publicAPIWallpaperCacheSuffix = ", max-age=300, stale-while-revalidate=60"

func (s *serverState) registerPublicAPIWallpaperRoutes(group *gin.RouterGroup, limiter *publicAPILimiter) {
	group.GET("/wallpapers/random", s.requirePublicAPIFeature(limiter, "randomWallpaper"), s.handlePublicAPIWallpaperRandom)
	group.GET("/wallpapers/:id/file", s.requirePublicAPIFeature(limiter, "randomWallpaper"), s.handlePublicAPIWallpaperFile)
}

func (s *serverState) mediaSendPublicWallpaperFile(c *gin.Context, idValue, cacheControl string) {
	filePath, mime, err := s.mediaWallpaperPublicFile(c.Request.Context(), idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if mime == "" {
		mime = "image/jpeg"
	}
	f, info, err := mediaOpenFileWithInfo(filePath)
	if err != nil {
		abortWithError(c, apperr.NotFound("壁纸不存在"))
		return
	}
	c.Header("Cache-Control", cacheControl)
	c.Header("ETag", fileWeakETag(info))
	c.Header("X-Content-Type-Options", "nosniff")
	mediaServeOpened(c, f, info, filepath.Base(filePath), mime)
}

func (s *serverState) handlePublicAPIWallpaperRandom(c *gin.Context) {
	wallType := ""
	if raw, ok := mediaQueryFirst(c, "type"); ok {
		value, err := mediaParseEnumStrict(raw, "type", "desktop", "mobile")
		if err != nil {
			abortWithError(c, err)
			return
		}
		wallType = value
	}
	format := "image"
	if raw, ok := mediaQueryFirst(c, "format"); ok {
		value, err := mediaParseEnumStrict(raw, "format", "image", "json")
		if err != nil {
			abortWithError(c, err)
			return
		}
		format = value
	}
	item, err := s.mediaWallpaperPublicRandom(c.Request.Context(), wallType)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if item == nil {
		abortWithError(c, apperr.NotFound("还没有公开壁纸"))
		return
	}
	if format == "image" {
		s.mediaSendPublicWallpaperFile(c, item.ID, "no-store")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, item)
}

func (s *serverState) handlePublicAPIWallpaperFile(c *gin.Context) {
	idValue := c.Param("id")
	if !id.IsUlid(idValue) {
		abortWithError(c, fieldError("", "壁纸 ID 不正确"))
		return
	}
	s.mediaSendPublicWallpaperFile(c, idValue, s.publicAPICacheScope()+publicAPIWallpaperCacheSuffix)
}
