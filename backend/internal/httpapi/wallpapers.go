package httpapi

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/multipart"
)

func (s *serverState) registerWallpaperRoutes(api *gin.RouterGroup) {
	wallpapers := api.Group("/wallpapers", s.session.requireAuth())
	wallpapers.GET("", s.handleWallpaperList)
	wallpapers.GET("/", s.handleWallpaperList)
	wallpapers.GET("/counts", s.handleWallpaperCounts)
	wallpapers.GET("/random", s.handleWallpaperRandom)
	wallpapers.GET("/slots", s.handleWallpaperSlots)
	wallpapers.PUT("/slots/:type", s.handleWallpaperSetSlot)
	wallpapers.GET("/file/:id", s.handleWallpaperFile)
	wallpapers.GET("/thumb/:id", s.handleWallpaperThumb)
	wallpapers.GET("/trash", s.handleWallpaperTrashList)
	wallpapers.POST("/trash/restore", s.handleWallpaperRestore)
	wallpapers.POST("/trash/purge", s.handleWallpaperPurge)
	wallpapers.DELETE("/trash", s.handleWallpaperEmptyTrash)
	wallpapers.POST("/batch/favorite", s.handleWallpaperBatchFavorite)
	wallpapers.POST("/batch/delete", s.handleWallpaperBatchDelete)
	wallpapers.POST("/batch/visibility", s.handleWallpaperBatchVisibility)
	wallpapers.PATCH("/:id", s.handleWallpaperPatch)
	wallpapers.POST("/:id/favorite", s.handleWallpaperFavorite)
	wallpapers.POST("/:id/copy", s.handleWallpaperCopy)
	wallpapers.DELETE("/:id", s.handleWallpaperDelete)
	wallpapers.POST("/upload", s.handleWallpaperUpload)
}

func (s *serverState) notifyWallpaperLibrary(userID string) {
	s.pushToUser(userID, "wallpapers", map[string]any{"type": "library"})
}

func (s *serverState) mediaWallpaperNotifyChange(ctx *gin.Context, actorID string, ownerIDs, slotUserIDs []string) {
	slotList := mediaUniqueStrings(slotUserIDs)
	combined := make([]string, 0, 1+len(ownerIDs)+len(slotList))
	combined = append(combined, actorID)
	combined = append(combined, ownerIDs...)
	combined = append(combined, slotList...)
	libraryUsers := mediaUniqueStrings(combined)
	for _, userID := range libraryUsers {
		s.notifyWallpaperLibrary(userID)
	}
	for _, userID := range slotList {
		_, _ = s.mediaWallpaperNotifySlots(ctx.Request.Context(), userID)
	}
}

func (s *serverState) mediaWallpaperCollectSlotUsers(c *gin.Context, ids []string) ([]string, error) {
	out := make([]string, 0)
	for _, idValue := range mediaUniqueStrings(ids) {
		users, err := s.mediaWallpaperSlotUsers(c.Request.Context(), idValue)
		if err != nil {
			return nil, err
		}
		out = append(out, users...)
	}
	return mediaUniqueStrings(out), nil
}

func mediaParseWallpaperPatchInput(c *gin.Context) (mediaWallpaperPatch, error) {
	obj, err := readObject(c)
	if err != nil {
		return mediaWallpaperPatch{}, err
	}
	var patch mediaWallpaperPatch
	hasAny := false
	if raw, present := obj["title"]; present {
		value, ok := raw.(string)
		if !ok {
			return mediaWallpaperPatch{}, invalidTypeError("title", "string", raw, true)
		}
		if err := checkStringRange(value, "title", 1, 100, "", ""); err != nil {
			return mediaWallpaperPatch{}, err
		}
		patch.Title = &value
		hasAny = true
	}
	if raw, present := obj["type"]; present {
		value, ok := raw.(string)
		if !ok {
			return mediaWallpaperPatch{}, invalidTypeError("type", "string", raw, true)
		}
		if _, err := mediaParseEnumStrict(value, "type", "desktop", "mobile"); err != nil {
			return mediaWallpaperPatch{}, err
		}
		patch.Type = &value
		hasAny = true
	}
	if raw, present := obj["visibility"]; present {
		value, ok := raw.(string)
		if !ok {
			return mediaWallpaperPatch{}, invalidTypeError("visibility", "string", raw, true)
		}
		if _, err := mediaParseEnumStrict(value, "visibility", "public", "private"); err != nil {
			return mediaWallpaperPatch{}, err
		}
		patch.Visibility = &value
		hasAny = true
	}
	if !hasAny {
		return mediaWallpaperPatch{}, fieldError("", "至少提供一个字段")
	}
	return patch, nil
}

func (s *serverState) handleWallpaperList(c *gin.Context) {
	wallType := ""
	if raw, ok := mediaQueryFirst(c, "type"); ok {
		value, err := mediaParseEnumStrict(raw, "type", "desktop", "mobile")
		if err != nil {
			abortWithError(c, err)
			return
		}
		wallType = value
	}
	scope := "mine"
	if raw, ok := mediaQueryFirst(c, "scope"); ok {
		value, err := mediaParseEnumStrict(raw, "scope", "mine", "public", "favorites")
		if err != nil {
			abortWithError(c, err)
			return
		}
		scope = value
	}
	page, pageSize, rawCursor, err := mediaParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperList(c.Request.Context(), user.ID, scope, wallType, page, pageSize, rawCursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperCounts(c *gin.Context) {
	user := currentUserFrom(c)
	trash, err := s.mediaWallpaperCounts(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"trash": trash})
}

func (s *serverState) handleWallpaperRandom(c *gin.Context) {
	wallType := ""
	if raw, ok := mediaQueryFirst(c, "type"); ok {
		value, err := mediaParseEnumStrict(raw, "type", "desktop", "mobile")
		if err != nil {
			abortWithError(c, err)
			return
		}
		wallType = value
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperRandom(c.Request.Context(), user.ID, wallType)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperSlots(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperSlots(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperSetSlot(c *gin.Context) {
	typ, err := mediaParseEnumStrict(c.Param("type"), "", "desktop", "mobile")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	wallpaperID, err := mediaParseNullableULID(obj, "wallpaperId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperSetSlot(c.Request.Context(), user.ID, typ, wallpaperID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperFile(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	filePath, filename, mime, err := s.mediaWallpaperFile(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if mime == "" {
		ext := "jpg"
		if i := strings.LastIndex(filename, "."); i >= 0 && i < len(filename)-1 {
			ext = filename[i+1:]
		}
		if ext == "jpg" || ext == "jpeg" {
			mime = "image/jpeg"
		} else if ext == "png" || ext == "gif" || ext == "webp" || ext == "bmp" {
			mime = "image/" + ext
		}
	}
	f, info, err := mediaOpenFileWithInfo(filePath)
	if err != nil {
		abortWithError(c, apperr.NotFound("壁纸文件不存在"))
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	mediaServeOpened(c, f, info, filepath.Base(filePath), mime)
}

func (s *serverState) handleWallpaperThumb(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	thumbPath, err := s.mediaWallpaperThumbnail(c.Request.Context(), user.ID, idValue)
	if err != nil {
		s.handleWallpaperFile(c)
		return
	}
	f, info, err := mediaOpenFileWithInfo(thumbPath)
	if err != nil {
		s.handleWallpaperFile(c)
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	mediaServeOpened(c, f, info, filepath.Base(thumbPath), mediaMimeFromExt(thumbPath))
}

func (s *serverState) handleWallpaperTrashList(c *gin.Context) {
	page, pageSize, rawCursor, err := mediaParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperTrashList(c.Request.Context(), user.ID, page, pageSize, rawCursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperRestore(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperRestore(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	slotUsers, err := s.mediaWallpaperCollectSlotUsers(c, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, result.OwnerIDs, slotUsers)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.JSON(http.StatusOK, map[string]any{"restored": result.Restored})
}

func (s *serverState) handleWallpaperPurge(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperPurge(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, result.OwnerIDs, result.SlotUserIDs)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.JSON(http.StatusOK, map[string]any{"purged": result.Purged})
}

func (s *serverState) handleWallpaperEmptyTrash(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperEmptyTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, nil, result.SlotUserIDs)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.JSON(http.StatusOK, map[string]any{"purged": result.Purged})
}

func (s *serverState) handleWallpaperBatchFavorite(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := mediaParseIDsFromObject(obj, "ids", s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	favorite, err := mediaParseRequiredBool(obj, "favorite")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperFavoriteMany(c.Request.Context(), user.ID, ids, favorite)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyWallpaperLibrary(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperBatchDelete(c *gin.Context) {
	ids, err := mediaParseIDsInput(c, s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperRemoveMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	slotUsers, err := s.mediaWallpaperCollectSlotUsers(c, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, result.OwnerIDs, slotUsers)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.JSON(http.StatusOK, map[string]any{"removed": result.Removed})
}

func (s *serverState) handleWallpaperBatchVisibility(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := mediaParseIDsFromObject(obj, "ids", s.mediaBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	visibility, err := mediaParseRequiredEnum(obj, "visibility", "public", "private")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperSetVisibilityMany(c.Request.Context(), user.ID, ids, visibility)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if result.Updated > 0 {
		slotUsers, err := s.mediaWallpaperCollectSlotUsers(c, ids)
		if err != nil {
			abortWithError(c, err)
			return
		}
		s.mediaWallpaperNotifyChange(c, user.ID, nil, slotUsers)
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperPatch(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	patch, err := mediaParseWallpaperPatchInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperUpdate(c.Request.Context(), user.ID, idValue, patch)
	if err != nil {
		abortWithError(c, err)
		return
	}
	slotUsers, err := s.mediaWallpaperSlotUsers(c.Request.Context(), idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, []string{result.OwnerID}, slotUsers)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperFavorite(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	favorite, err := mediaParseRequiredBool(obj, "favorite")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperFavorite(c.Request.Context(), user.ID, idValue, favorite)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyWallpaperLibrary(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperCopy(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.mediaWallpaperCopy(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.notifyWallpaperLibrary(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleWallpaperDelete(c *gin.Context) {
	idValue := c.Param("id")
	if err := mediaParseFieldID("id", idValue); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	ownerID, err := s.mediaWallpaperRemove(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	slotUsers, err := s.mediaWallpaperSlotUsers(c.Request.Context(), idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, []string{ownerID}, slotUsers)
	_, _ = s.mediaWallpaperNotifySlots(c.Request.Context(), user.ID)
	c.Status(http.StatusNoContent)
}

func mediaWallpaperStripExtension(filename string) string {
	idx := strings.LastIndex(filename, ".")
	if idx >= 0 && idx < len(filename)-1 {
		return filename[:idx]
	}
	return filename
}

func (s *serverState) handleWallpaperUpload(c *gin.Context) {
	cfg := s.config.Get()
	form, err := multipart.ReadSingleFile(c.Request, multipart.Options{
		FileSize:    cfg.Uploads.Wallpaper,
		MaxFields:   10,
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
		abortWithError(c, apperr.BadRequest("请选择图片文件"))
		return
	}
	var typeArg *string
	if rawType := form.Fields["type"]; rawType != "" {
		value, err := mediaValidateWallpaperType(rawType)
		if err != nil {
			abortWithError(c, err)
			return
		}
		typeArg = &value
	}
	visibility := "private"
	if rawVisibility := form.Fields["visibility"]; rawVisibility != "" {
		value, err := mediaValidateWallpaperVisibility(rawVisibility)
		if err != nil {
			abortWithError(c, err)
			return
		}
		visibility = value
	}
	title := form.Fields["title"]
	if title == "" {
		title = mediaWallpaperStripExtension(form.File.Filename)
	}
	user := currentUserFrom(c)
	item, err := s.mediaWallpaperSave(c.Request.Context(), user.ID, form.File.Buffer, form.File.Mime, title, typeArg, visibility)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.mediaWallpaperNotifyChange(c, user.ID, nil, nil)
	c.JSON(http.StatusCreated, item)
}
