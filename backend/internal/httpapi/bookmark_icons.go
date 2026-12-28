package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
)

const (
	bmkIconSuccessTTL = 30 * 60 * 1000
	bmkIconFailureTTL = 60 * 60 * 1000
	bmkIconCacheLimit = 2000
	bmkIconConcurrent = 6
)

type bmkCachedIcon struct {
	Icon      string
	FetchedAt int64
}

type bmkIconFlight struct {
	Done chan struct{}
	Icon string
	Err  error
}

type bmkIconCache struct {
	mu       sync.Mutex
	success  map[string]bmkCachedIcon
	failure  map[string]int64
	inflight map[string]*bmkIconFlight
	sem      chan struct{}
}

var bmkIconCaches sync.Map // *serverState -> *bmkIconCache

func (s *serverState) bmkIconCache() *bmkIconCache {
	if existing, ok := bmkIconCaches.Load(s); ok {
		if cache, ok := existing.(*bmkIconCache); ok {
			return cache
		}
	}
	cache := &bmkIconCache{
		success:  make(map[string]bmkCachedIcon),
		failure:  make(map[string]int64),
		inflight: make(map[string]*bmkIconFlight),
		sem:      make(chan struct{}, bmkIconConcurrent),
	}
	actual, _ := bmkIconCaches.LoadOrStore(s, cache)
	return actual.(*bmkIconCache)
}

func bmkIconNotFound() error {
	return apperr.NotFound("没有找到可用的网站图标")
}

func bmkIconCacheKey(host string, allowPrivate bool) string {
	if allowPrivate {
		return "~" + host
	}
	return host
}

func bmkHostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

func bmkTrimIconCache[V any](items map[string]V) {
	for len(items) > bmkIconCacheLimit {
		for key := range items {
			delete(items, key)
			break
		}
	}
}

func (s *serverState) bmkIconFileExists(hash string) bool {
	if !library.IsBlobHash(hash) {
		return false
	}
	if _, err := os.Stat(s.paths.BlobPath(hash)); err != nil {
		return false
	}
	return true
}

func (s *serverState) bmkAllowPrivateFor(ctx context.Context, userID string) bool {
	if s.db == nil || s.db.Users == nil {
		return false
	}
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil || row == nil {
		return false
	}
	return row.Role == "superadmin" || row.IsSuperadmin == 1
}

func (s *serverState) bmkWithIconLimit(ctx context.Context, fn func() (string, error)) (string, error) {
	cache := s.bmkIconCache()
	select {
	case cache.sem <- struct{}{}:
	case <-ctx.Done():
		return "", bmkMapNetworkError(ctx.Err())
	}
	defer func() { <-cache.sem }()
	return fn()
}

func (s *serverState) bmkFetchHostIcon(ctx context.Context, host string, allowPrivate bool) (string, error) {
	if host == "" {
		return "", nil
	}
	bmkCfg := s.bookmarkSettings()
	for _, protocol := range []string{"https", "http"} {
		buffer, contentType, _, err := bmkFetchBuffer(ctx, protocol+"://"+host+"/favicon.ico", bmkSafeOptions{
			MaxBytes:     int64(bmkCfg.MaxIconKb) * 1024,
			TimeoutMs:    bmkCfg.IconTimeoutMs,
			Accept:       "image/*,*/*;q=0.8",
			AllowPrivate: allowPrivate,
		})
		if err != nil {
			continue
		}
		hash, err := s.bmkSaveIconBuffer(ctx, buffer, contentType)
		if err != nil {
			continue
		}
		return hash, nil
	}
	for _, protocol := range []string{"https", "http"} {
		meta, err := s.bmkFetchSiteMetadata(ctx, protocol+"://"+host+"/", bmkFetchMetaOptions{
			MaxIcons:     2,
			AllowPrivate: allowPrivate,
		})
		if err != nil {
			continue
		}
		if meta.Icon != "" {
			return meta.Icon, nil
		}
	}
	return "", nil
}

func bmkWaitIconFlight(ctx context.Context, flight *bmkIconFlight) (string, error) {
	select {
	case <-flight.Done:
		return flight.Icon, flight.Err
	case <-ctx.Done():
		return "", bmkMapNetworkError(ctx.Err())
	}
}

func (s *serverState) bmkLoadHostIcon(ctx context.Context, host string, force, allowPrivate bool) (string, error) {
	key := bmkIconCacheKey(host, allowPrivate)
	cache := s.bmkIconCache()
	bmkCfg := s.bookmarkSettings()
	successTTL := int64(bmkCfg.IconCacheSuccessMinutes) * 60_000
	failureTTL := int64(bmkCfg.IconCacheFailureMinutes) * 60_000
	now := bmkNow()
	cache.mu.Lock()
	if !force {
		if hit, ok := cache.success[key]; ok {
			if now-hit.FetchedAt >= successTTL || !s.bmkIconFileExists(hit.Icon) {
				delete(cache.success, key)
			} else {
				cache.mu.Unlock()
				return hit.Icon, nil
			}
		}
		if failedAt, ok := cache.failure[key]; ok && now-failedAt < failureTTL {
			cache.mu.Unlock()
			return "", bmkIconNotFound()
		}
	}
	if pending, ok := cache.inflight[key]; ok {
		cache.mu.Unlock()
		return bmkWaitIconFlight(ctx, pending)
	}
	flight := &bmkIconFlight{Done: make(chan struct{})}
	cache.inflight[key] = flight
	cache.mu.Unlock()

	go func() {
		fetchTimeout := time.Duration(2*(bmkCfg.MetadataTimeoutMs+3*bmkCfg.IconTimeoutMs)) * time.Millisecond
		if fetchTimeout < 30*time.Second {
			fetchTimeout = 30 * time.Second
		}
		fetchCtx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		icon, err := s.bmkWithIconLimit(fetchCtx, func() (string, error) {
			icon, fetchErr := s.bmkFetchHostIcon(fetchCtx, host, allowPrivate)
			if fetchErr != nil {
				return "", fetchErr
			}
			if icon == "" {
				return "", bmkIconNotFound()
			}
			return icon, nil
		})
		cache.mu.Lock()
		finishedAt := bmkNow()
		if err != nil {
			cache.failure[key] = finishedAt
			bmkTrimIconCache(cache.failure)
			flight.Err = err
		} else {
			cache.success[key] = bmkCachedIcon{Icon: icon, FetchedAt: finishedAt}
			bmkTrimIconCache(cache.success)
			delete(cache.failure, key)
			flight.Icon = icon
		}
		delete(cache.inflight, key)
		cache.mu.Unlock()
		close(flight.Done)
	}()
	return bmkWaitIconFlight(ctx, flight)
}

func (s *serverState) bmkApplyIcon(ctx context.Context, userID, idValue, expectedIcon, icon string, overwrite bool) (string, error) {
	updatedIcon := ""
	applied := false
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		row, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.NotFound("书签不存在")
		}
		if !overwrite && row.Icon != expectedIcon {
			updatedIcon = row.Icon
			return nil
		}
		ok, err := bmkBookmarkSetIcon(ctx, tx, userID, idValue, row.Icon, icon)
		if err != nil {
			return err
		}
		if !ok {
			current, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if current == nil {
				return apperr.NotFound("书签不存在")
			}
			updatedIcon = current.Icon
			return nil
		}
		if err := s.lib.SetRefTx(ctx, tx, bmkIconOwnerType, idValue, userID, icon); err != nil {
			return err
		}
		if err := s.bmkReleaseIconPreviewTx(ctx, tx, userID, icon); err != nil {
			return err
		}
		updatedIcon = icon
		applied = true
		return nil
	})
	if err != nil {
		return "", err
	}
	if applied {
		s.bmkEmit(userID, map[string]any{"kind": "bookmark-icon", "id": idValue, "icon": icon})
	}
	return updatedIcon, nil
}

func (s *serverState) bmkResolveBookmarkIcon(ctx context.Context, userID, idValue string, force bool) (string, error) {
	q := s.db.SQL
	row, err := bmkBookmarkFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", apperr.NotFound("书签不存在")
	}
	existingValid := row.Icon != "" && s.bmkIconFileExists(row.Icon)
	if !force && existingValid {
		return row.Icon, nil
	}
	host := bmkHostOf(row.URL)
	if host == "" {
		return "", bmkIconNotFound()
	}
	allowPrivate := s.bmkAllowPrivateFor(ctx, userID)
	icon, err := s.bmkLoadHostIcon(ctx, host, force, allowPrivate)
	if err != nil {
		return "", err
	}
	return s.bmkApplyIcon(ctx, userID, idValue, row.Icon, icon, force)
}

func (s *serverState) bmkRequestBookmarkIcon(ctx context.Context, userID, idValue string) (string, error) {
	q := s.db.SQL
	row, err := bmkBookmarkFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", apperr.NotFound("书签不存在")
	}
	if row.Icon != "" && s.bmkIconFileExists(row.Icon) {
		return row.Icon, nil
	}
	go func() {
		defer func() { _ = recover() }()
		_, _ = s.bmkResolveBookmarkIcon(context.Background(), userID, idValue, false)
	}()
	return "", nil
}

func (s *serverState) bmkUploadIcon(ctx context.Context, userID string, buffer []byte, mime string) (string, error) {
	hash, err := s.bmkSaveIconBuffer(ctx, buffer, mime)
	if err != nil {
		return "", err
	}
	if err := s.bmkClaimIconPreview(ctx, userID, hash); err != nil {
		return "", err
	}
	return hash, nil
}

func (s *serverState) bmkFetchIcon(ctx context.Context, userID, idValue string) (*bmkPublicBookmark, error) {
	q := s.db.SQL
	row, err := bmkBookmarkFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("书签不存在")
	}
	if _, err := s.bmkResolveBookmarkIcon(ctx, userID, idValue, true); err != nil {
		return nil, err
	}
	updated, err := bmkBookmarkFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		updated = row
	}
	out := bmkToPublic(updated)
	return &out, nil
}

func bmkDecodeBase64(data string) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, data)
	cleaned = strings.NewReplacer("-", "+", "_", "/").Replace(cleaned)
	filtered := strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '=' {
			return r
		}
		return -1
	}, cleaned)
	// Node 的 Buffer.from(str, 'base64') 会忽略非法字符与多余 padding。
	if idx := strings.IndexByte(filtered, '='); idx >= 0 {
		filtered = filtered[:idx]
	}
	if len(filtered)%4 == 1 {
		filtered = filtered[:len(filtered)-1]
	}
	if filtered == "" {
		return []byte{}, nil
	}
	decoded, err := base64.RawStdEncoding.DecodeString(filtered)
	if err != nil {
		return []byte{}, nil
	}
	return decoded, nil
}

func (s *serverState) handleBmkUploadIcon(c *gin.Context) {
	input, err := bmkParseIconUploadInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	buffer, err := bmkDecodeBase64(input.Data)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(buffer) == 0 {
		abortWithError(c, apperr.BadRequest("图标数据为空"))
		return
	}
	if maxIconKb := s.bookmarkSettings().MaxIconKb; int64(len(buffer)) > int64(maxIconKb)*1024 {
		abortWithError(c, apperr.BadRequest(fmt.Sprintf("图标不能超过 %dKB", maxIconKb)))
		return
	}
	user := currentUserFrom(c)
	file, err := s.bmkUploadIcon(c.Request.Context(), user.ID, buffer, input.Mime)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"file": file})
}

func (s *serverState) handleBmkRequestIcon(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	icon, err := s.bmkRequestBookmarkIcon(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if icon == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Redirect(http.StatusFound, "/api/bookmarks/icons/"+icon)
}

func (s *serverState) handleBmkFetchIcon(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	bookmark, err := s.bmkFetchIcon(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bookmark)
}

func (s *serverState) handleBmkServeIcon(c *gin.Context) {
	file := c.Param("file")
	if !library.IsBlobHash(file) {
		abortWithError(c, fieldError("file", "图标名称不合法"))
		return
	}
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	exists, err := bmkBookmarkExistsIconForUser(ctx, s.db.SQL, user.ID, file)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !exists && !s.bmkHasIconPreview(ctx, user.ID, file) {
		abortWithError(c, apperr.NotFound("图标不存在"))
		return
	}
	path := s.paths.BlobPath(file)
	data, err := os.ReadFile(path)
	if err != nil {
		abortWithError(c, apperr.NotFound("图标不存在"))
		return
	}
	mime := "image/png"
	var rowMime string
	scanErr := s.db.SQL.QueryRowContext(ctx, "SELECT mime FROM library_blob WHERE hash = ?", file).Scan(&rowMime)
	if scanErr == nil && rowMime != "" {
		mime = rowMime
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Data(http.StatusOK, mime, data)
}
