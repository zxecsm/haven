package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/multipart"
)

func (s *serverState) registerMusicRoutes(api *gin.RouterGroup) {
	music := api.Group("/music", s.session.requireAuth())

	music.GET("/subsonic", s.musicHandleSubsonicStatus)
	music.POST("/subsonic", s.musicHandleSubsonicRotate)
	music.PATCH("/subsonic", s.musicHandleSubsonicSetEnabled)
	music.DELETE("/subsonic", s.musicHandleSubsonicRemove)

	music.GET("/tracks", s.musicHandleTrackList)
	music.GET("/tracks/counts", s.musicHandleTrackCounts)
	music.POST("/tracks/batch/favorite", s.musicHandleTrackBatchFavorite)
	music.POST("/tracks/batch/visibility", s.musicHandleTrackBatchVisibility)
	music.POST("/tracks/batch/delete", s.musicHandleTrackBatchDelete)
	music.GET("/tracks/trash", s.musicHandleTrackTrash)
	music.POST("/tracks/trash/restore", s.musicHandleTrackTrashRestore)
	music.POST("/tracks/trash/purge", s.musicHandleTrackTrashPurge)
	music.DELETE("/tracks/trash", s.musicHandleTrackTrashEmpty)
	music.POST("/tracks/:id/save", s.musicHandleTrackSave)
	music.POST("/tracks/:id/edit", s.musicHandleTrackEdit)
	music.GET("/tracks/:id", s.musicHandleTrackGet)
	music.PATCH("/tracks/:id", s.musicHandleTrackPatch)
	music.PATCH("/tracks/:id/favorite", s.musicHandleTrackFavorite)
	music.DELETE("/tracks/:id", s.musicHandleTrackDelete)
	music.DELETE("/tracks/:id/video", s.musicHandleTrackVideoDelete)

	music.GET("/video-limit", s.musicHandleVideoLimit)
	music.GET("/video/:id", s.musicHandleVideoGet)
	music.GET("/stream/:id", s.musicHandleStreamGet)
	music.GET("/cover/:id", s.musicHandleCoverGet)

	music.GET("/devices", s.musicHandleDevices)
	music.POST("/remote", s.musicHandleRemote)
	music.GET("/playback", s.musicHandlePlaybackGet)
	music.PUT("/playback", s.musicHandlePlaybackPut)

	music.GET("/playlists", s.musicHandlePlaylistList)
	music.GET("/playlists/favorites", s.musicHandleFavoritePlaylistList)
	music.GET("/playlists/public", s.musicHandlePublicPlaylistList)
	music.POST("/playlists", s.musicHandlePlaylistCreate)
	music.POST("/playlists/batch/visibility", s.musicHandlePlaylistBatchVisibility)
	music.POST("/playlists/batch/delete", s.musicHandlePlaylistBatchDelete)
	music.GET("/playlists/trash", s.musicHandlePlaylistTrash)
	music.POST("/playlists/trash/restore", s.musicHandlePlaylistTrashRestore)
	music.POST("/playlists/trash/purge", s.musicHandlePlaylistTrashPurge)
	music.DELETE("/playlists/trash", s.musicHandlePlaylistTrashEmpty)
	music.GET("/playlists/:id", s.musicHandlePlaylistGet)
	music.PATCH("/playlists/:id", s.musicHandlePlaylistPatch)
	music.DELETE("/playlists/:id", s.musicHandlePlaylistDelete)
	music.GET("/playlists/:id/tracks", s.musicHandlePlaylistTracks)
	music.POST("/playlists/:id/tracks/batch", s.musicHandlePlaylistTracksBatchAdd)
	music.POST("/playlists/:id/tracks/batch-remove", s.musicHandlePlaylistTracksBatchRemove)
	music.PATCH("/playlists/:id/tracks/position", s.musicHandlePlaylistTracksPosition)
	music.PATCH("/playlists/:id/tracks/:trackId/position", s.musicHandlePlaylistTrackPosition)
	music.PATCH("/playlists/:id/position", s.musicHandlePlaylistPosition)
	music.POST("/playlists/:id/tracks", s.musicHandlePlaylistTrackAdd)
	music.DELETE("/playlists/:id/tracks/:trackId", s.musicHandlePlaylistTrackRemove)
	music.POST("/playlists/:id/favorite", s.musicHandlePlaylistFavorite)
	music.POST("/playlists/:id/copy", s.musicHandlePlaylistCopy)

	music.POST("/upload", s.musicHandleUpload)
}

/* ------------------------------- 通用解析 ------------------------------- */

func musicPathID(c *gin.Context, name string) (string, error) {
	value := c.Param(name)
	if !id.IsUlid(value) {
		return "", fieldError(name, "ID 格式不正确")
	}
	return value, nil
}

func musicEnumMessage(allowed []string) string {
	quoted := make([]string, len(allowed))
	for i, item := range allowed {
		quoted[i] = `"` + item + `"`
	}
	return `无效选项：期望以下之一 ` + strings.Join(quoted, "|")
}

func musicQueryEnum(obj map[string]any, field string, allowed []string, fallback string, optional bool) (string, bool, error) {
	value, present := obj[field]
	if !present {
		if optional {
			return "", false, nil
		}
		return fallback, false, nil
	}
	text, ok := value.(string)
	if ok {
		for _, candidate := range allowed {
			if text == candidate {
				return text, true, nil
			}
		}
	}
	return "", true, fieldError(field, musicEnumMessage(allowed))
}

func musicBodyEnum(obj map[string]any, field string, allowed []string, required bool, fallback string) (string, bool, error) {
	value, present := obj[field]
	if !present {
		if required {
			return "", false, fieldError(field, musicEnumMessage(allowed))
		}
		return fallback, false, nil
	}
	text, ok := value.(string)
	if ok {
		for _, candidate := range allowed {
			if text == candidate {
				return text, true, nil
			}
		}
	}
	return "", true, fieldError(field, musicEnumMessage(allowed))
}

func musicQueryInt(obj map[string]any, field string, minValue int, maxValue *int, fallback int, optional bool) (int, bool, error) {
	value, present := obj[field]
	if !present {
		if optional {
			return 0, false, nil
		}
		return fallback, false, nil
	}
	min := float64(minValue)
	var max *float64
	if maxValue != nil {
		m := float64(*maxValue)
		max = &m
	}
	n, err := noteParseCoercedNumber(field, value, true, &min, true, max)
	if err != nil {
		return 0, true, err
	}
	return int(n), true, nil
}

func musicOptionalString(obj map[string]any, field string, max int) (*string, error) {
	value, present, err := noteOptionalString(obj, field, 0, max, "", "", false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	return &value, nil
}

func musicRequiredBool(obj map[string]any, field string) (bool, error) {
	value, present, err := zBool(obj, field)
	if err != nil {
		return false, err
	}
	if !present {
		return false, invalidTypeError(field, "boolean", nil, false)
	}
	return value, nil
}

func musicOptionalBool(obj map[string]any, field string) (*bool, error) {
	value, present, err := zBool(obj, field)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	return &value, nil
}

func musicRequiredStringField(obj map[string]any, field string) (string, error) {
	value, present, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	if !present {
		return "", invalidTypeError(field, "string", nil, false)
	}
	return value, nil
}

func musicParseIDArrayField(obj map[string]any, field string, required bool) ([]string, bool, error) {
	raw, present := obj[field]
	if !present {
		if required {
			return nil, false, invalidTypeError(field, "数组", nil, false)
		}
		return nil, false, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, true, invalidTypeError(field, "数组", raw, true)
	}
	if len(arr) > 100000 {
		return nil, true, fieldError(field, "数值过大：期望 array <=100000 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		itemField := fmt.Sprintf("%s.%d", field, i)
		text, ok := item.(string)
		if !ok {
			return nil, true, invalidTypeError(itemField, "string", item, true)
		}
		if !id.IsUlid(text) {
			return nil, true, fieldError(itemField, "ID 格式不正确")
		}
		ids = append(ids, text)
	}
	return ids, true, nil
}

func (s *serverState) musicParseTrackIDsObject(c *gin.Context) (map[string]any, []string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, nil, err
	}
	raw, present := obj["ids"]
	if !present {
		return nil, nil, invalidTypeError("ids", "数组", nil, false)
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, nil, invalidTypeError("ids", "数组", raw, true)
	}
	if len(arr) < 1 {
		return nil, nil, fieldError("ids", "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("ids.%d", i)
		text, ok := item.(string)
		if !ok {
			return nil, nil, invalidTypeError(field, "string", item, true)
		}
		if !id.IsUlid(text) {
			return nil, nil, fieldError(field, "ID 格式不正确")
		}
		ids = append(ids, text)
	}
	limit := s.musicBulkLimit()
	if len(ids) > limit {
		return nil, nil, fieldError("ids", fmt.Sprintf("一次最多操作 %d 项", limit))
	}
	return obj, ids, nil
}

func musicParseAnchors(obj map[string]any) (*string, *string, error) {
	parse := func(field string) (*string, error) {
		value, present := obj[field]
		if !present || value == nil {
			return nil, nil
		}
		text, ok := value.(string)
		if !ok {
			return nil, invalidTypeError(field, "string", value, true)
		}
		if !id.IsUlid(text) {
			return nil, fieldError(field, "ID 格式不正确")
		}
		return &text, nil
	}
	beforeID, err := parse("beforeId")
	if err != nil {
		return nil, nil, err
	}
	afterID, err := parse("afterId")
	if err != nil {
		return nil, nil, err
	}
	if beforeID != nil && afterID != nil {
		return nil, nil, fieldError("", "不能同时指定前后锚点")
	}
	return beforeID, afterID, nil
}

/* ------------------------------- 曲目路由 ------------------------------- */

type musicTrackListQuery struct {
	Q        *string
	Scope    string
	Page     int
	PageSize int
	Sort     string
	Cursor   string
	HasVideo bool
}

func musicParseTrackListQuery(c *gin.Context) (*musicTrackListQuery, error) {
	obj := noteQueryObject(c)
	out := &musicTrackListQuery{Scope: "all", Page: 1, PageSize: 100, Sort: "recent"}
	q, err := musicOptionalString(obj, "q", 100)
	if err != nil {
		return nil, err
	}
	out.Q = q
	scope, _, err := musicQueryEnum(obj, "scope", []string{"mine", "all", "favorites"}, "all", false)
	if err != nil {
		return nil, err
	}
	out.Scope = scope
	page, _, err := musicQueryInt(obj, "page", 1, nil, 1, false)
	if err != nil {
		return nil, err
	}
	out.Page = page
	pageSize, _, err := musicQueryInt(obj, "pageSize", 1, intPtr(200), 100, false)
	if err != nil {
		return nil, err
	}
	limit, hasLimit, err := musicQueryInt(obj, "limit", 1, intPtr(200), 0, true)
	if err != nil {
		return nil, err
	}
	if hasLimit {
		pageSize = limit
	}
	out.PageSize = pageSize
	cursorValue, err := musicOptionalString(obj, "cursor", 4096)
	if err != nil {
		return nil, err
	}
	if cursorValue != nil {
		out.Cursor = *cursorValue
	}
	sortValue, _, err := musicQueryEnum(obj, "sort", []string{"recent", "created", "title", "artist", "album"}, "recent", false)
	if err != nil {
		return nil, err
	}
	out.Sort = sortValue
	hasVideo, hasVideoPresent, err := musicQueryEnum(obj, "hasVideo", []string{"1", "0", "true", "false"}, "", true)
	if err != nil {
		return nil, err
	}
	out.HasVideo = hasVideoPresent && (hasVideo == "1" || hasVideo == "true")
	return out, nil
}

func intPtr(v int) *int { return &v }

func (s *serverState) musicHandleTrackList(c *gin.Context) {
	query, err := musicParseTrackListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	q := ""
	if query.Q != nil {
		q = *query.Q
	}
	page, err := s.musicList(c.Request.Context(), user.ID, q, query.Scope, query.Page, query.PageSize, query.Sort, query.Cursor, query.HasVideo)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

func (s *serverState) musicHandleTrackCounts(c *gin.Context) {
	user := currentUserFrom(c)
	counts, err := s.musicCounts(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, counts)
}

func (s *serverState) musicHandleTrackBatchFavorite(c *gin.Context) {
	obj, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	favorite, err := musicRequiredBool(obj, "favorite")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSetTracksFavorite(c.Request.Context(), user.ID, ids, favorite)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackBatchVisibility(c *gin.Context) {
	obj, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	visibility, _, err := musicBodyEnum(obj, "visibility", []string{"public", "private"}, true, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSetTracksVisibility(c.Request.Context(), user.ID, ids, visibility)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackBatchDelete(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemoveTracks(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func musicParseTrashListQuery(c *gin.Context) (int, int, string, error) {
	obj := noteQueryObject(c)
	page, _, err := musicQueryInt(obj, "page", 1, nil, 1, false)
	if err != nil {
		return 0, 0, "", err
	}
	pageSize, _, err := musicQueryInt(obj, "pageSize", 1, intPtr(200), 100, false)
	if err != nil {
		return 0, 0, "", err
	}
	limit, hasLimit, err := musicQueryInt(obj, "limit", 1, intPtr(200), 0, true)
	if err != nil {
		return 0, 0, "", err
	}
	if hasLimit {
		pageSize = limit
	}
	cursorValue, err := musicOptionalString(obj, "cursor", 4096)
	if err != nil {
		return 0, 0, "", err
	}
	cursorStr := ""
	if cursorValue != nil {
		cursorStr = *cursorValue
	}
	return page, pageSize, cursorStr, nil
}

func (s *serverState) musicHandleTrackTrash(c *gin.Context) {
	page, pageSize, cursorValue, err := musicParseTrashListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicTrashTracks(c.Request.Context(), user.ID, page, pageSize, cursorValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackTrashRestore(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRestoreTracks(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackTrashPurge(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPurgeTracks(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackTrashEmpty(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.musicEmptyTrackTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackSave(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSavePublicTrack(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackGet(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicGet(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackPatch(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input := musicTrackChanges{}
	hasAny := false
	title, err := musicOptionalString(obj, "title", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if title != nil {
		hasAny = true
		input.Title = title
	}
	artist, err := musicOptionalString(obj, "artist", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if artist != nil {
		hasAny = true
		input.Artist = artist
	}
	album, err := musicOptionalString(obj, "album", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if album != nil {
		hasAny = true
		input.Album = album
	}
	lyrics, err := musicOptionalString(obj, "lyrics", 200000)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if lyrics != nil {
		hasAny = true
		input.Lyrics = lyrics
	}
	cover, err := musicOptionalString(obj, "cover", 128)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if cover != nil {
		hasAny = true
		input.Cover = cover
	}
	visibility, hasVisibility, err := musicBodyEnum(obj, "visibility", []string{"public", "private"}, false, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	if hasVisibility {
		hasAny = true
		input.Visibility = &visibility
	}
	if !hasAny {
		abortWithError(c, fieldError("", "至少提供一个字段"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicUpdate(c.Request.Context(), user.ID, trackID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackFavorite(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	favorite, err := musicRequiredBool(obj, "favorite")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSetFavorite(c.Request.Context(), user.ID, trackID, favorite)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackDelete(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if _, err := s.musicRemove(c.Request.Context(), user.ID, trackID, true); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) musicHandleTrackVideoDelete(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemoveVideo(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleTrackEdit(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	cfg := s.uploadConfig()
	form, err := multipart.ReadSingleFile(c.Request, multipart.Options{
		FileSize:    cfg.Uploads.MusicCover,
		MaxFields:   10,
		SizeMessage: "封面大小超过系统限制",
		FileFilter: func(field, mime, filename string) bool {
			return field == "cover" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
		},
	})
	if errors.Is(err, multipart.ErrAborted) {
		c.Abort()
		return
	}
	if err != nil {
		abortWithError(c, err)
		return
	}
	input := musicTrackChanges{}
	if value, ok := form.Fields["title"]; ok {
		v := value
		input.Title = &v
	}
	if value, ok := form.Fields["artist"]; ok {
		v := value
		input.Artist = &v
	}
	if value, ok := form.Fields["album"]; ok {
		v := value
		input.Album = &v
	}
	if value, ok := form.Fields["lyrics"]; ok {
		v := value
		input.Lyrics = &v
	}
	if value, ok := form.Fields["visibility"]; ok {
		v := value
		input.Visibility = &v
	}
	var coverBuffer []byte
	coverMime := "image/jpeg"
	if form.File != nil {
		coverBuffer = form.File.Buffer
		if form.File.Mime != "" {
			coverMime = form.File.Mime
		}
	}
	user := currentUserFrom(c)
	result, err := s.musicUpdateWithCover(c.Request.Context(), user.ID, trackID, input, coverBuffer, coverMime)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleVideoLimit(c *gin.Context) {
	c.JSON(http.StatusOK, map[string]any{"maxBytes": s.musicVideoLimit()})
}

func (s *serverState) musicHandleStreamGet(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	file, err := s.musicAudioFile(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, file.Path, file.Filename, true, file.Mime, "private, max-age=31536000, immutable", "raw")
}

func (s *serverState) musicHandleVideoGet(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	file, err := s.musicVideoFile(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, file.Path, file.Filename, true, file.Mime, "private, max-age=31536000, immutable", "raw")
}

func (s *serverState) musicHandleCoverGet(c *gin.Context) {
	trackID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	query := noteQueryObject(c)
	sizeMax := 1024
	size, hasSize, err := musicQueryInt(query, "size", 32, &sizeMax, 0, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if hasSize {
		if path, thumbErr := s.musicCoverThumbnail(c.Request.Context(), user.ID, trackID, size); thumbErr == nil {
			if f, openErr := os.Open(path); openErr == nil {
				info, statErr := f.Stat()
				if statErr == nil {
					contentType := "application/octet-stream"
					switch strings.ToLower(filepath.Ext(path)) {
					case ".png":
						contentType = "image/png"
					case ".jpg", ".jpeg":
						contentType = "image/jpeg"
					case ".webp":
						contentType = "image/webp"
					}
					c.Header("Cache-Control", "private, max-age=31536000, immutable")
					c.Header("X-Content-Type-Options", "nosniff")
					c.Header("Content-Type", contentType)
					c.Header("ETag", fileWeakETag(info))
					http.ServeContent(c.Writer, c.Request, filepath.Base(path), info.ModTime(), f)
					_ = f.Close()
					return
				}
				_ = f.Close()
			}
		}
		// 缩略图失败回退到下方原封面
	}
	file, err := s.musicCoverFile(c.Request.Context(), user.ID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, file.Path, file.Filename, true, file.Mime, "private, max-age=31536000, immutable", "raw")
}

/* ------------------------------- 上传路由 ------------------------------- */

func (s *serverState) musicHandleUpload(c *gin.Context) {
	cfg := s.uploadConfig()
	form, err := multipart.ReadSingleFile(c.Request, multipart.Options{
		FileSize:    cfg.Uploads.Music,
		MaxFields:   10,
		SizeMessage: "音频大小超过系统限制",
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
		abortWithError(c, apperr.BadRequest("请选择音频文件"))
		return
	}
	mime := form.File.Mime
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "audio/") {
		abortWithError(c, apperr.BadRequest("只支持音频文件"))
		return
	}
	filename := form.File.Filename
	if filename == "" {
		filename = "audio"
	}
	lyrics := form.Fields["lyrics"]
	visibility := "private"
	if value, ok := form.Fields["visibility"]; ok && (value == "public" || value == "private") {
		visibility = value
	}
	var playlistID *string
	if value, ok := form.Fields["playlistId"]; ok {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			playlistID = &trimmed
		}
	}
	user := currentUserFrom(c)
	result, err := s.musicSaveUpload(c.Request.Context(), user.ID, form.File.Buffer, filename, mime, lyrics, visibility, musicSaveUploadOptions{PlaylistID: playlistID})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

/* ------------------------------- 播放路由 ------------------------------- */

func (s *serverState) musicHandleDevices(c *gin.Context) {
	user := currentUserFrom(c)
	c.JSON(http.StatusOK, map[string]any{"items": s.musicDevices(user.ID)})
}

func musicParseRemoteCommand(c *gin.Context, obj map[string]any) (*musicRemoteCommand, error) {
	raw, present := obj["command"]
	if !present {
		return nil, invalidTypeError("command", "object", nil, false)
	}
	commandObj, ok := raw.(map[string]any)
	if !ok {
		return nil, invalidTypeError("command", "object", raw, true)
	}
	typeRaw, present := commandObj["type"]
	if !present {
		return nil, fieldError("command.type", `无效选项：期望以下之一 "play"|"pause"|"toggle"|"next"|"previous"|"sync"|"playTrack"|"seek"|"volume"|"rate"|"repeat"|"shuffle"|"playMode"`)
	}
	commandType, ok := typeRaw.(string)
	if !ok {
		return nil, fieldError("command.type", `无效选项：期望以下之一 "play"|"pause"|"toggle"|"next"|"previous"|"sync"|"playTrack"|"seek"|"volume"|"rate"|"repeat"|"shuffle"|"playMode"`)
	}
	out := &musicRemoteCommand{Type: commandType}
	switch commandType {
	case "play", "pause", "toggle", "next", "previous", "sync":
		return out, nil
	case "playTrack":
		rawTrack, present := commandObj["trackId"]
		if !present {
			return nil, invalidTypeError("command.trackId", "string", nil, false)
		}
		trackID, ok := rawTrack.(string)
		if !ok {
			return nil, invalidTypeError("command.trackId", "string", rawTrack, true)
		}
		if !id.IsUlid(trackID) {
			return nil, fieldError("command.trackId", "ID 格式不正确")
		}
		out.TrackID = trackID
		queue, hasQueue, err := musicParseIDArrayField(commandObj, "queue", false)
		if err != nil {
			return nil, err
		}
		if hasQueue {
			out.HasQueue = true
			out.Queue = queue
		}
		return out, nil
	case "seek":
		rawPos, present := commandObj["position"]
		if !present {
			return nil, invalidTypeError("command.position", "数字", nil, false)
		}
		n, err := noteParseStrictNumber("command.position", rawPos)
		if err != nil {
			return nil, err
		}
		min, max := 0.0, 86400.0
		if err := noteValidateZodNumber("command.position", n, false, &min, true, &max); err != nil {
			return nil, err
		}
		out.Position = &n
		return out, nil
	case "volume":
		rawVol, present := commandObj["volume"]
		if !present {
			return nil, invalidTypeError("command.volume", "数字", nil, false)
		}
		n, err := noteParseStrictNumber("command.volume", rawVol)
		if err != nil {
			return nil, err
		}
		min, max := 0.0, 1.0
		if err := noteValidateZodNumber("command.volume", n, false, &min, true, &max); err != nil {
			return nil, err
		}
		out.Volume = &n
		return out, nil
	case "rate":
		rawRate, present := commandObj["rate"]
		if !present {
			return nil, invalidTypeError("command.rate", "数字", nil, false)
		}
		n, err := noteParseStrictNumber("command.rate", rawRate)
		if err != nil {
			return nil, err
		}
		min, max := 0.25, 4.0
		if err := noteValidateZodNumber("command.rate", n, false, &min, true, &max); err != nil {
			return nil, err
		}
		out.Rate = &n
		return out, nil
	case "repeat":
		value, _, err := musicBodyEnum(commandObj, "repeat", []string{"off", "all", "one"}, true, "")
		if err != nil {
			return nil, err
		}
		out.Repeat = value
		return out, nil
	case "shuffle":
		value, err := musicRequiredBool(commandObj, "shuffle")
		if err != nil {
			return nil, err
		}
		out.Shuffle = value
		return out, nil
	case "playMode":
		repeatValue, _, err := musicBodyEnum(commandObj, "repeat", []string{"off", "all", "one"}, true, "")
		if err != nil {
			return nil, err
		}
		shuffleValue, err := musicRequiredBool(commandObj, "shuffle")
		if err != nil {
			return nil, err
		}
		out.Repeat = repeatValue
		out.Shuffle = shuffleValue
		return out, nil
	default:
		return nil, fieldError("command.type", `无效选项：期望以下之一 "play"|"pause"|"toggle"|"next"|"previous"|"sync"|"playTrack"|"seek"|"volume"|"rate"|"repeat"|"shuffle"|"playMode"`)
	}
}

func (s *serverState) musicHandleRemote(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetRaw, err := musicRequiredStringField(obj, "targetDeviceId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetDeviceID := strings.TrimSpace(targetRaw)
	if err := checkStringRange(targetDeviceID, "targetDeviceId", 1, 64, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	fromRaw, err := musicRequiredStringField(obj, "fromDeviceId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	fromDeviceID := strings.TrimSpace(fromRaw)
	if err := checkStringRange(fromDeviceID, "fromDeviceId", 1, 64, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	fromName, err := musicOptionalString(obj, "fromDeviceName", 64)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fromDeviceName := ""
	if fromName != nil {
		fromDeviceName = *fromName
	}
	command, err := musicParseRemoteCommand(c, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if command.HasQueue && len(command.Queue) > s.musicQueueLimit() {
		abortWithError(c, fieldError("command.queue", "播放队列数量超出上限"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemote(c.Request.Context(), user.ID, musicRemoteInput{
		TargetDeviceID: targetDeviceID,
		FromDeviceID:   fromDeviceID,
		FromDeviceName: fromDeviceName,
		Command:        *command,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaybackGet(c *gin.Context) {
	user := currentUserFrom(c)
	state, err := s.musicPlayback(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

func (s *serverState) musicHandlePlaybackPut(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input := musicPlaybackInput{}
	if rawTrack, present := obj["trackId"]; present {
		input.HasTrackID = true
		if rawTrack != nil {
			text, ok := rawTrack.(string)
			if !ok {
				abortWithError(c, invalidTypeError("trackId", "string", rawTrack, true))
				return
			}
			if !id.IsUlid(text) {
				abortWithError(c, fieldError("trackId", "ID 格式不正确"))
				return
			}
			input.TrackID = &text
		}
	}
	queue, hasQueue, err := musicParseIDArrayField(obj, "queue", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if hasQueue {
		if len(queue) > s.musicQueueLimit() {
			abortWithError(c, fieldError("queue", "播放队列数量超出上限"))
			return
		}
		input.HasQueue = true
		input.Queue = queue
	}
	if rawPos, present := obj["position"]; present {
		n, err := noteParseStrictNumber("position", rawPos)
		if err != nil {
			abortWithError(c, err)
			return
		}
		min, max := 0.0, 86400.0
		if err := noteValidateZodNumber("position", n, false, &min, true, &max); err != nil {
			abortWithError(c, err)
			return
		}
		input.Position = &n
	}
	if rawPlaying, present := obj["playing"]; present {
		value, ok := rawPlaying.(bool)
		if !ok {
			abortWithError(c, invalidTypeError("playing", "boolean", rawPlaying, true))
			return
		}
		input.Playing = &value
	}
	if rawRepeat, present := obj["repeat"]; present {
		text, ok := rawRepeat.(string)
		if !ok || (text != "off" && text != "all" && text != "one") {
			abortWithError(c, fieldError("repeat", `无效选项：期望以下之一 "off"|"all"|"one"`))
			return
		}
		input.Repeat = &text
	}
	if rawShuffle, present := obj["shuffle"]; present {
		value, ok := rawShuffle.(bool)
		if !ok {
			abortWithError(c, invalidTypeError("shuffle", "boolean", rawShuffle, true))
			return
		}
		input.Shuffle = &value
	}
	deviceRaw, err := musicRequiredStringField(obj, "deviceId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	deviceID := strings.TrimSpace(deviceRaw)
	if err := checkStringRange(deviceID, "deviceId", 1, 64, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	input.DeviceID = deviceID
	if rawName, present := obj["deviceName"]; present {
		text, ok := rawName.(string)
		if !ok {
			abortWithError(c, invalidTypeError("deviceName", "string", rawName, true))
			return
		}
		if err := checkStringRange(text, "deviceName", 0, 64, "", ""); err != nil {
			abortWithError(c, err)
			return
		}
		input.DeviceName = &text
	}
	if rawClaim, present := obj["claim"]; present {
		value, ok := rawClaim.(bool)
		if !ok {
			abortWithError(c, invalidTypeError("claim", "boolean", rawClaim, true))
			return
		}
		input.Claim = value
	}
	user := currentUserFrom(c)
	state, err := s.musicSetPlayback(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

/* ------------------------------- 歌单路由 ------------------------------- */

type musicPlaylistListQuery struct {
	Q        *string
	Page     int
	PageSize int
	Cursor   string
}

func musicParsePlaylistListQuery(c *gin.Context, maxPageSize, defaultPageSize int, withQ bool) (*musicPlaylistListQuery, error) {
	obj := noteQueryObject(c)
	out := &musicPlaylistListQuery{Page: 1, PageSize: defaultPageSize}
	if withQ {
		q, err := musicOptionalString(obj, "q", 100)
		if err != nil {
			return nil, err
		}
		out.Q = q
	}
	page, _, err := musicQueryInt(obj, "page", 1, nil, 1, false)
	if err != nil {
		return nil, err
	}
	out.Page = page
	pageSize, _, err := musicQueryInt(obj, "pageSize", 1, &maxPageSize, defaultPageSize, false)
	if err != nil {
		return nil, err
	}
	limit, hasLimit, err := musicQueryInt(obj, "limit", 1, &maxPageSize, 0, true)
	if err != nil {
		return nil, err
	}
	if hasLimit {
		pageSize = limit
	}
	out.PageSize = pageSize
	cursorValue, err := musicOptionalString(obj, "cursor", 4096)
	if err != nil {
		return nil, err
	}
	if cursorValue != nil {
		out.Cursor = *cursorValue
	}
	return out, nil
}

func (s *serverState) musicHandlePlaylistList(c *gin.Context) {
	query, err := musicParsePlaylistListQuery(c, 500, 100, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPlaylists(c.Request.Context(), user.ID, query.Page, query.PageSize, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePublicPlaylistList(c *gin.Context) {
	query, err := musicParsePlaylistListQuery(c, 100, 20, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	q := ""
	if query.Q != nil {
		q = *query.Q
	}
	user := currentUserFrom(c)
	result, err := s.musicPublicPlaylists(c.Request.Context(), user.ID, q, query.Page, query.PageSize, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleFavoritePlaylistList(c *gin.Context) {
	query, err := musicParsePlaylistListQuery(c, 500, 50, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	q := ""
	if query.Q != nil {
		q = *query.Q
	}
	user := currentUserFrom(c)
	result, err := s.musicFavoritePlaylists(c.Request.Context(), user.ID, q, query.Page, query.PageSize, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistCreate(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := noteRequiredString(obj, "name", 1, 100, "", "", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	visibility, _, err := musicBodyEnum(obj, "visibility", []string{"public", "private"}, false, "private")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicCreatePlaylist(c.Request.Context(), user.ID, name, visibility)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) musicHandlePlaylistBatchVisibility(c *gin.Context) {
	obj, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	visibility, _, err := musicBodyEnum(obj, "visibility", []string{"public", "private"}, true, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSetPlaylistsVisibility(c.Request.Context(), user.ID, ids, visibility)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistBatchDelete(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemovePlaylists(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrash(c *gin.Context) {
	page, pageSize, cursorValue, err := musicParseTrashListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicTrashPlaylists(c.Request.Context(), user.ID, page, pageSize, cursorValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrashRestore(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRestorePlaylists(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrashPurge(c *gin.Context) {
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPurgePlaylists(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrashEmpty(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.musicEmptyPlaylistTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistGet(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPlaylist(c.Request.Context(), user.ID, playlistID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistPatch(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	var name *string
	hasAny := false
	rawName, present := obj["name"]
	if present {
		text, ok := rawName.(string)
		if !ok {
			abortWithError(c, invalidTypeError("name", "string", rawName, true))
			return
		}
		if err := checkStringRange(text, "name", 1, 100, "", ""); err != nil {
			abortWithError(c, err)
			return
		}
		name = &text
		hasAny = true
	}
	visibility, hasVis, err := musicBodyEnum(obj, "visibility", []string{"public", "private"}, false, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	var visibilityPtr *string
	if hasVis {
		hasAny = true
		visibilityPtr = &visibility
	}
	if !hasAny {
		abortWithError(c, fieldError("", "至少提供一个字段"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicUpdatePlaylist(c.Request.Context(), user.ID, playlistID, name, visibilityPtr)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistDelete(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.musicRemovePlaylist(c.Request.Context(), user.ID, playlistID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) musicHandlePlaylistTracks(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	tracks, err := s.musicPlaylistTracks(c.Request.Context(), user.ID, playlistID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": tracks})
}

func (s *serverState) musicHandlePlaylistTracksBatchAdd(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicAddPlaylistTracks(c.Request.Context(), user.ID, playlistID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTracksBatchRemove(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	_, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemovePlaylistTracks(c.Request.Context(), user.ID, playlistID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTracksPosition(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, ids, err := s.musicParseTrackIDsObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	beforeID, afterID, err := musicParseAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPositionPlaylistTracks(c.Request.Context(), user.ID, playlistID, ids, beforeID, afterID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrackPosition(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := musicPathID(c, "trackId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	beforeID, afterID, err := musicParseAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPositionPlaylistTrack(c.Request.Context(), user.ID, playlistID, trackID, beforeID, afterID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistPosition(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	beforeID, afterID, err := musicParseAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicPositionPlaylist(c.Request.Context(), user.ID, playlistID, beforeID, afterID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrackAdd(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackRaw, err := musicRequiredStringField(obj, "trackId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !id.IsUlid(trackRaw) {
		abortWithError(c, fieldError("trackId", "ID 格式不正确"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicAddPlaylistTrack(c.Request.Context(), user.ID, playlistID, trackRaw)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistTrackRemove(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := musicPathID(c, "trackId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicRemovePlaylistTrack(c.Request.Context(), user.ID, playlistID, trackID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistFavorite(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	favorite, err := musicRequiredBool(obj, "favorite")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicFavoritePlaylist(c.Request.Context(), user.ID, playlistID, favorite)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandlePlaylistCopy(c *gin.Context) {
	playlistID, err := musicPathID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := musicOptionalString(obj, "name", 100)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicCopyPlaylist(c.Request.Context(), user.ID, playlistID, name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}
