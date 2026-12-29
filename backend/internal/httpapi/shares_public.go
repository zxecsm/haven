package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

func (s *serverState) registerPublicShareRoutes(api *gin.RouterGroup) {
	public := api.Group("/public/shares")
	public.Use(s.sharePublicIsolationMiddleware())
	limiter := s.shareUnlockLimiterMiddleware()

	public.GET("/:token", limiter, s.handlePublicShareView)
	public.POST("/:token/unlock", limiter, s.handlePublicShareUnlock)
	public.GET("/:token/owner/avatar", limiter, s.handlePublicShareOwnerAvatar)
	public.GET("/:token/notebook/children", limiter, s.handlePublicShareNotebookChildren)
	public.GET("/:token/bookmarks", limiter, s.handlePublicShareBookmarks)
	public.POST("/:token/save", s.session.requireAuth(), limiter, s.handlePublicShareSave)
	public.GET("/:token/notebook/notes/:noteId", limiter, s.handlePublicShareNotebookNote)
	public.GET("/:token/download", limiter, s.handlePublicShareDownload)
	public.GET("/:token/lyrics/:trackId", limiter, s.handlePublicShareLyrics)
	public.GET("/:token/stream/:trackId", limiter, s.handlePublicShareStream)
	public.GET("/:token/video/:trackId", limiter, s.handlePublicShareVideo)
	public.GET("/:token/cover/:trackId", limiter, s.handlePublicShareCover)
	public.GET("/:token/icon/:bookmarkId", limiter, s.handlePublicShareIcon)
}

func (s *serverState) sharePublicIsolationMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Del("Access-Control-Allow-Origin")
		h.Del("Access-Control-Allow-Methods")
		h.Del("Access-Control-Allow-Headers")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		c.Next()
	}
}

func (s *serverState) shareUnlockLimiterMiddleware() gin.HandlerFunc {
	limiter := newMemoryRateLimiter(func() rateLimitConfig {
		limit := 10
		if s.config != nil {
			if v := s.config.Get().RateLimits.ShareUnlockPerMinute; v > 0 {
				limit = v
			}
		}
		return rateLimitConfig{
			limit:          limit,
			windowMs:       60_000,
			detail:         "分享密码尝试次数过多，请稍后再试",
			skipSuccessful: true,
		}
	}, func(c *gin.Context) string {
		token := ""
		if c.Request != nil {
			token = c.Param("token")
		}
		return token + ":" + ipKeyGenerator(requestClientIP(c))
	}, false)
	mw := limiter.Middleware()
	return func(c *gin.Context) {
		if c.Request != nil && c.Request.Method == http.MethodGet && sharePasswordHeader(c) == "" {
			c.Next()
			return
		}
		mw(c)
	}
}

func sharePasswordHeader(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	value := c.GetHeader("X-Share-Password")
	if value == "" {
		return ""
	}
	return value
}

func shareUnlockCookieName(token string) string {
	return "haven_share_" + token
}

// shareUnlockSigningSecret 返回签发分享解锁 Cookie 的独立密钥。
// 该密钥不随 secretKeys 加密密钥环轮换，避免轮换后访客被要求重新输入分享密码。
func (s *serverState) shareUnlockSigningSecret() string {
	if s.config == nil {
		return ""
	}
	return s.config.Get().ShareUnlockSecret
}

// shareUnlockVerifySecrets 返回校验解锁 Cookie 时可接受的密钥列表：
// 首项为独立的解锁签名密钥，其余为旧版本使用加密密钥环签发的 Cookie 兼容密钥。
func (s *serverState) shareUnlockVerifySecrets() []string {
	if s.config == nil {
		return nil
	}
	cfg := s.config.Get()
	secrets := make([]string, 0, 1+len(cfg.SecretKeys.Keys))
	if cfg.ShareUnlockSecret != "" {
		secrets = append(secrets, cfg.ShareUnlockSecret)
	}
	for _, key := range cfg.SecretKeys.Keys {
		if key == "" || key == cfg.ShareUnlockSecret {
			continue
		}
		secrets = append(secrets, key)
	}
	return secrets
}

func shareUnlockValueWithSecret(secret, token, passwordHash string) string {
	if secret == "" {
		// 未配置密钥时拒绝签发/校验解锁 cookie，避免退化为空密钥 HMAC。
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(token + ":" + passwordHash))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *serverState) shareUnlockValue(token, passwordHash string) string {
	return shareUnlockValueWithSecret(s.shareUnlockSigningSecret(), token, passwordHash)
}

func (s *serverState) shareIsUnlocked(c *gin.Context, token, passwordHash string) bool {
	if passwordHash == "" {
		return true
	}
	if c == nil || c.Request == nil {
		return false
	}
	cookie, err := c.Request.Cookie(shareUnlockCookieName(token))
	if err != nil || cookie == nil {
		return false
	}
	left := []byte(cookie.Value)
	for _, secret := range s.shareUnlockVerifySecrets() {
		expected := shareUnlockValueWithSecret(secret, token, passwordHash)
		if expected == "" {
			continue
		}
		right := []byte(expected)
		if len(left) == len(right) && subtle.ConstantTimeCompare(left, right) == 1 {
			return true
		}
	}
	return false
}

func (s *serverState) shareAccess(c *gin.Context, token string, row *shareRow) (bool, error) {
	if row.PasswordHash == "" || s.shareIsUnlocked(c, token, row.PasswordHash) {
		return true, nil
	}
	plain := sharePasswordHeader(c)
	if plain == "" {
		return false, nil
	}
	if err := s.shareAssertPassword(row, plain, false, nil); err != nil {
		return false, err
	}
	return true, nil
}

func (s *serverState) shareSetUnlockCookie(c *gin.Context, token, passwordHash string) {
	if passwordHash == "" {
		return
	}
	value := s.shareUnlockValue(token, passwordHash)
	if value == "" {
		return
	}
	secure := requestProtocol(c) == "https"
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     shareUnlockCookieName(token),
		Value:    value,
		Path:     "/api/public/shares/" + token,
		MaxAge:   12 * 3600,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func shareParseTokenParam(c *gin.Context) (string, error) {
	token := c.Param("token")
	if !shareTokenPatternValid(token) {
		return "", fieldError("token", "分享码不正确")
	}
	return token, nil
}

func shareMediaCacheControl(row *shareRow) string {
	if row != nil && row.PasswordHash != "" {
		return "private, no-store"
	}
	return "private, no-cache"
}

func shareSetPublicJSONHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Robots-Tag", "noindex")
}

func shareViewerID(c *gin.Context) string {
	if user := currentUserFrom(c); user != nil {
		return user.ID
	}
	return ""
}

func (s *serverState) handlePublicShareView(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj := noteQueryObject(c)
	var relPath *string
	if raw, present, err := shareQueryStringField(obj, "path", 2048); err != nil {
		abortWithError(c, err)
		return
	} else if present {
		value := raw
		relPath = &value
	}
	maxPageSize := 200.0
	page, err := shareQueryIntField(obj, "page", 1, 1, nil)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pageSize, err := shareQueryIntField(obj, "pageSize", 100, 1, &maxPageSize)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if value, present := obj["limit"]; present {
		minLimit := 1.0
		parsed, lerr := noteParseCoercedNumber("limit", value, true, &minLimit, true, &maxPageSize)
		if lerr != nil {
			abortWithError(c, lerr)
			return
		}
		pageSize = int(parsed)
	}
	cursorRaw, _, err := shareQueryStringField(obj, "cursor", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	maxBool := 1.0
	showHiddenInt, err := shareQueryIntField(obj, "showHidden", 0, 0, &maxBool)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked := s.shareIsUnlocked(c, token, row.PasswordHash)
	plainPassword := sharePasswordHeader(c)
	payload, err := s.sharePublicView(ctx, token, plainPassword, nil, relPath, unlocked, page, pageSize, cursorRaw, showHiddenInt == 1, shareViewerID(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	if plainPassword != "" && row.PasswordHash != "" {
		s.shareSetUnlockCookie(c, token, row.PasswordHash)
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func (s *serverState) handlePublicShareUnlock(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	plainPassword, _, err := zString(obj, "password", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := checkStringRange(plainPassword, "password", 0, 128, "", "密码过长"); err != nil {
		abortWithError(c, err)
		return
	}
	captcha, err := parseCaptchaFields(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	payload, err := s.sharePublicView(ctx, token, plainPassword, captcha, nil, false, 1, 100, "", false, shareViewerID(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row.PasswordHash != "" {
		s.shareSetUnlockCookie(c, token, row.PasswordHash)
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func (s *serverState) handlePublicShareOwnerAvatar(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !unlocked {
		abortWithError(c, sharePasswordError())
		return
	}
	updatedAt, hash, err := s.avatarFileInfo(ctx, row.UserID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetBase := filepath.Join(s.paths.AvatarsThumbDir, fmt.Sprintf("%s-%d", row.UserID, updatedAt))
	thumbPath, thumbErr := imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:      s.paths.BlobPath(hash),
		Target:      targetBase,
		Size:        thumbnailSizeAvatar,
		Fit:         "cover",
		Quality:     85,
		FailMessage: "无法生成头像缩略图",
	})
	data, readErr := os.ReadFile(thumbPath)
	contentType := mediaMimeFromExt(thumbPath)
	if thumbErr != nil || readErr != nil {
		data, readErr = os.ReadFile(s.paths.BlobPath(hash))
		if readErr != nil {
			abortWithError(c, apperr.NotFound("头像不存在"))
			return
		}
		contentType = s.lib.BlobMime(ctx, hash)
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}
	c.Header("Cache-Control", shareMediaCacheControl(row))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Robots-Tag", "noindex")
	c.Header("Content-Type", contentType)
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
}

func (s *serverState) handlePublicShareNotebookChildren(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj := noteQueryObject(c)
	var folderID *string
	if raw, present, err := shareQueryStringField(obj, "folderId", 1024); err != nil {
		abortWithError(c, err)
		return
	} else if present {
		if !id.IsUlid(raw) {
			abortWithError(c, fieldError("folderId", "分享 ID 不正确"))
			return
		}
		value := raw
		folderID = &value
	}
	cursorRaw, _, err := shareQueryStringField(obj, "cursor", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	payload, err := s.sharePublicNotebookChildren(ctx, token, folderID, cursorRaw, sharePasswordHeader(c), s.shareIsUnlocked(c, token, row.PasswordHash))
	if err != nil {
		abortWithError(c, err)
		return
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func (s *serverState) handlePublicShareBookmarks(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj := noteQueryObject(c)
	maxPageSize := 200.0
	page, err := shareQueryIntField(obj, "page", 1, 1, nil)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pageSize, err := shareQueryIntField(obj, "pageSize", 50, 1, &maxPageSize)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if value, present := obj["limit"]; present {
		minLimit := 1.0
		parsed, lerr := noteParseCoercedNumber("limit", value, true, &minLimit, true, &maxPageSize)
		if lerr != nil {
			abortWithError(c, lerr)
			return
		}
		pageSize = int(parsed)
	}
	cursorRaw, _, err := shareQueryStringField(obj, "cursor", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	payload, err := s.sharePublicBookmarkPage(ctx, token, page, pageSize, sharePasswordHeader(c), s.shareIsUnlocked(c, token, row.PasswordHash), cursorRaw)
	if err != nil {
		abortWithError(c, err)
		return
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func shareParseOptionalULIDField(obj map[string]any, field string) (*string, error) {
	value, present := obj[field]
	if !present {
		return nil, nil
	}
	raw, ok := value.(string)
	if !ok {
		return nil, invalidTypeError(field, "string", value, true)
	}
	if !id.IsUlid(raw) {
		return nil, fieldError(field, "分享 ID 不正确")
	}
	return &raw, nil
}

func shareParseOptionalStringField(obj map[string]any, field string, max int) (*string, error) {
	value, present := obj[field]
	if !present {
		return nil, nil
	}
	raw, ok := value.(string)
	if !ok {
		return nil, invalidTypeError(field, "string", value, true)
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return nil, err
	}
	return &raw, nil
}

func parseShareSaveInput(c *gin.Context) (*shareSaveInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	input := &shareSaveInput{}
	if raw, present, err := zString(obj, "name", false); err != nil {
		return nil, err
	} else if present {
		trimmed := noteTrimSpace(raw)
		if err := checkStringRange(trimmed, "name", 0, 100, "", ""); err != nil {
			return nil, err
		}
		input.Name = &trimmed
	}
	fields := []struct {
		name string
		dest **string
	}{
		{"bookmarkId", &input.BookmarkID},
		{"groupId", &input.GroupID},
		{"notebookId", &input.NotebookID},
		{"trackId", &input.TrackID},
		{"playlistId", &input.PlaylistID},
	}
	for _, item := range fields {
		value, err := shareParseOptionalULIDField(obj, item.name)
		if err != nil {
			return nil, err
		}
		*item.dest = value
	}
	if input.EntryPath, err = shareParseOptionalStringField(obj, "entryPath", 2048); err != nil {
		return nil, err
	}
	if input.DestPath, err = shareParseOptionalStringField(obj, "destPath", 2048); err != nil {
		return nil, err
	}
	return input, nil
}

func (s *serverState) handlePublicShareSave(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseShareSaveInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	payload, err := s.shareSaveShared(ctx, token, user.ID, input, sharePasswordHeader(c), s.shareIsUnlocked(c, token, row.PasswordHash))
	if err != nil {
		abortWithError(c, err)
		return
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func (s *serverState) handlePublicShareNotebookNote(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	noteID, err := shareParseIDParam(c, "noteId", c.Param("noteId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row.Kind != shareKindNotebook {
		abortWithError(c, apperr.NotFound("分享不是笔记分类"))
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !unlocked {
		abortWithError(c, sharePasswordError())
		return
	}
	payload, err := s.sharePublicNotebookNote(ctx, token, noteID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, payload)
}

func shareQuerySingleString(c *gin.Context, key string) (string, bool) {
	if c.Request == nil || c.Request.URL == nil {
		return "", false
	}
	values, ok := c.Request.URL.Query()[key]
	if !ok || len(values) != 1 {
		return "", false
	}
	return values[0], true
}

func (s *serverState) handlePublicShareDownload(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	var relPath *string
	if value, ok := shareQuerySingleString(c, "path"); ok {
		relPath = &value
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	file, err := s.sharePublicDownload(ctx, row, relPath, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	needsPassword := row.PasswordHash != ""
	inline := false
	if value, ok := shareQuerySingleString(c, "inline"); ok && value == "1" {
		inline = true
	}
	c.Header("X-Content-Type-Options", "nosniff")
	if !needsPassword {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	} else {
		c.Writer.Header().Del("Access-Control-Allow-Origin")
		c.Header("Cross-Origin-Resource-Policy", "same-origin")
	}
	cacheControl := sharePublicDownloadTTLS
	if needsPassword {
		cacheControl = "private, no-store"
	}
	fileServeOpen(c, file.Abs, file.Name, inline, fileMimeOf(file.Name), cacheControl, "download")
}

func (s *serverState) handlePublicShareLyrics(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := shareParseIDParam(c, "trackId", c.Param("trackId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	track, err := s.shareMusicPublicTrack(ctx, row, trackID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	shareSetPublicJSONHeaders(c)
	c.JSON(http.StatusOK, map[string]any{"lyrics": track.Lyrics})
}

func (s *serverState) handlePublicShareStream(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := shareParseIDParam(c, "trackId", c.Param("trackId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	abs, mime, err := s.shareMusicPublicAudio(ctx, row, trackID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, abs, trackID+".audio", true, mime, shareMediaCacheControl(row), "raw")
}

func (s *serverState) handlePublicShareVideo(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := shareParseIDParam(c, "trackId", c.Param("trackId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	abs, mime, err := s.shareMusicPublicVideo(ctx, row, trackID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, abs, trackID+".mp4", true, mime, shareMediaCacheControl(row), "raw")
}

func shareCoverThumbContentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	default:
		return "application/octet-stream"
	}
}

func (s *serverState) handlePublicShareCover(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	trackID, err := shareParseIDParam(c, "trackId", c.Param("trackId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj := noteQueryObject(c)
	hasSize, err := thumbnailFixedSizeQuery(obj, "size", thumbnailSizeMusicCover)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if hasSize {
		track, err := s.shareMusicPublicTrack(ctx, row, trackID, unlocked)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if track.Cover == "" || !library.IsBlobHash(track.Cover) {
			abortWithError(c, apperr.NotFound("封面不存在"))
			return
		}
		base := filepath.Join(s.paths.ThumbnailsDir, "music", fmt.Sprintf("%s-%d", track.Cover, thumbnailSizeMusicCover))
		thumbPath, thumbErr := imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
			Source:          s.paths.BlobPath(track.Cover),
			Target:          base,
			Size:            thumbnailSizeMusicCover,
			Fit:             "cover",
			Quality:         82,
			FailMessage:     "无法生成封面缩略图",
			OversizeMessage: "封面尺寸过大，无法生成缩略图",
		})
		if thumbErr == nil {
			if data, readErr := os.ReadFile(thumbPath); readErr == nil {
				c.Header("Cache-Control", shareMediaCacheControl(row))
				c.Header("X-Content-Type-Options", "nosniff")
				c.Header("Content-Type", shareCoverThumbContentType(thumbPath))
				c.Status(http.StatusOK)
				_, _ = c.Writer.Write(data)
				return
			}
		}
		// 缩略图失败回退到下方原封面
	}
	abs, mime, err := s.shareMusicPublicCover(ctx, row, trackID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileServeOpen(c, abs, trackID, true, mime, shareMediaCacheControl(row), "raw")
}

func (s *serverState) handlePublicShareIcon(c *gin.Context) {
	token, err := shareParseTokenParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	bookmarkID, err := shareParseIDParam(c, "bookmarkId", c.Param("bookmarkId"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	unlocked, err := s.shareAccess(c, token, row)
	if err != nil {
		abortWithError(c, err)
		return
	}
	path, err := s.sharePublicBookmarkIcon(ctx, token, bookmarkID, unlocked)
	if err != nil {
		abortWithError(c, err)
		return
	}
	contentType := s.lib.BlobMime(ctx, filepath.Base(path))
	if contentType == "" {
		contentType = "image/png"
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		abortWithError(c, apperr.NotFound("图标不存在"))
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Header("Content-Type", contentType)
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
}
