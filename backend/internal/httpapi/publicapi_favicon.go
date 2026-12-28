package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

var publicAPISchemeRe = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)

// publicIconFetchSlots 限制公开 favicon 接口同时进行的外网抓取数量，避免匿名请求放大外部请求与资源占用。
var publicIconFetchSlots = make(chan struct{}, 8)

type publicIconFlight struct {
	done chan struct{}
	data []byte
	mime string
	err  error
}

var publicIconFlights = struct {
	sync.Mutex
	m map[string]*publicIconFlight
}{m: make(map[string]*publicIconFlight)}

func (s *serverState) publicFaviconCacheDir() string {
	return filepath.Join(s.paths.CacheDir, "favicons")
}

func (s *serverState) resolvePublicIconURL(raw string) (*url.URL, error) {
	value := strings.TrimSpace(raw)
	hasScheme := publicAPISchemeRe.MatchString(value)
	if !hasScheme && (strings.HasPrefix(value, "/") || strings.HasPrefix(value, ".")) {
		return nil, apperr.BadRequest("url 需要是完整网址或域名，例如 https://example.com")
	}
	target := value
	if !hasScheme {
		target = "https://" + value
	}
	parsed, err := bmkParseHTTPURL(target, true, false)
	if err != nil {
		return nil, err
	}
	if !hasScheme && !strings.Contains(parsed.Hostname(), ".") {
		return nil, apperr.BadRequest("url 需要是完整网址或域名，例如 https://example.com")
	}
	return parsed, nil
}

func (s *serverState) fetchPublicIcon(parsed *url.URL, cacheKey string) ([]byte, string, error) {
	cacheDir := s.publicFaviconCacheDir()
	opts := s.faviconCacheOptions()
	publicIconFetchSlots <- struct{}{}
	defer func() { <-publicIconFetchSlots }()
	// 只取图标原始数据，不写入共享资源库 blob，避免公开请求制造无引用的孤立图标。
	meta, err := s.bmkFetchSiteMetadata(context.Background(), parsed.String(), bmkFetchMetaOptions{SkipIconStore: true})
	if err != nil {
		var appErr *apperr.Error
		if errors.As(err, &appErr) && appErr.Status < 500 {
			_ = rememberFaviconMissWith(cacheDir, cacheKey, opts)
		}
		return nil, "", err
	}
	if len(meta.IconData) == 0 || meta.IconMime == "" || meta.IconMime == "image/svg+xml" {
		_ = rememberFaviconMissWith(cacheDir, cacheKey, opts)
		return nil, "", apperr.NotFound("没有找到网站图标")
	}
	_ = writeFaviconCacheWith(cacheDir, cacheKey, meta.IconData, opts)
	return meta.IconData, meta.IconMime, nil
}

func (s *serverState) loadPublicIcon(rawURL string) ([]byte, string, error) {
	parsed, err := s.resolvePublicIconURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	// 以 host（含非默认端口）作为缓存键：同一主机不同端口的服务不会互相串用图标。
	cacheKey := strings.ToLower(parsed.Host)
	cacheDir := s.publicFaviconCacheDir()
	opts := s.faviconCacheOptions()
	if cached := readFaviconCacheWith(cacheDir, cacheKey, opts); cached != nil {
		return cached.Data, cached.Mime, nil
	}
	if isFaviconMissRecentWith(cacheDir, cacheKey, opts) {
		return nil, "", apperr.NotFound("暂时没有找到网站图标，请稍后重试")
	}
	flightKey := cacheDir + ":" + cacheKey
	publicIconFlights.Lock()
	if existing := publicIconFlights.m[flightKey]; existing != nil {
		publicIconFlights.Unlock()
		<-existing.done
		return existing.data, existing.mime, existing.err
	}
	flight := &publicIconFlight{done: make(chan struct{})}
	publicIconFlights.m[flightKey] = flight
	publicIconFlights.Unlock()

	go func() {
		data, mime, fetchErr := s.fetchPublicIcon(parsed, cacheKey)
		flight.data = data
		flight.mime = mime
		flight.err = fetchErr
		close(flight.done)
		publicIconFlights.Lock()
		delete(publicIconFlights.m, flightKey)
		publicIconFlights.Unlock()
	}()
	<-flight.done
	return flight.data, flight.mime, flight.err
}

func parsePublicFaviconQuery(c *gin.Context) (string, string, error) {
	query := c.Request.URL.Query()
	urlValues, hasURL := query["url"]
	if !hasURL || len(urlValues) == 0 {
		return "", "", invalidTypeError("url", "string", nil, false)
	}
	if len(urlValues) > 1 {
		return "", "", fieldError("url", "url 参数只能出现一次")
	}
	rawURL := strings.TrimSpace(urlValues[0])
	if err := checkStringRange(rawURL, "url", 1, 2048, "", ""); err != nil {
		return "", "", err
	}
	format := "image"
	if values, ok := query["format"]; ok && len(values) > 0 {
		if len(values) > 1 {
			return "", "", fieldError("format", "format 参数只能出现一次")
		}
		format = values[0]
		if format != "image" && format != "json" {
			return "", "", fieldError("format", `无效选项：期望以下之一 "image"|"json"`)
		}
	}
	return rawURL, format, nil
}

func (s *serverState) handlePublicFavicon(c *gin.Context) {
	rawURL, format, err := parsePublicFaviconQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	data, mime, err := s.loadPublicIcon(rawURL)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if format == "json" {
		c.Header("Cache-Control", s.publicAPICacheScope()+", max-age=3600")
		c.JSON(http.StatusOK, struct {
			Mime    string `json:"mime"`
			DataURL string `json:"dataUrl"`
		}{
			Mime:    mime,
			DataURL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
		})
		return
	}
	c.Header("Cache-Control", s.publicAPICacheScope()+", max-age=604800")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Header("Content-Type", mime)
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(data)
}

func (s *serverState) registerPublicAPIRoutes(api *gin.RouterGroup) {
	group := api.Group("/public")
	limiter := newPublicAPILimiter()
	group.GET("/favicon", s.requirePublicAPIFeature(limiter, "favicon"), s.handlePublicFavicon)
	s.registerPublicAPIWallpaperRoutes(group, limiter)
}
