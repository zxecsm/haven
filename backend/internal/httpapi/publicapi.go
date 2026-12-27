package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	publicAPIBucketMaxEntries            = 10_000
	publicAPIBucketTrimTarget            = publicAPIBucketMaxEntries * 4 / 5
	publicAPIBucketPruneIntervalMs int64 = 60_000
)

type publicAPIBucket struct {
	count   int
	resetAt int64
}

type publicAPILimiter struct {
	mu        sync.Mutex
	buckets   map[string]*publicAPIBucket
	lastPrune int64
}

func newPublicAPILimiter() *publicAPILimiter {
	return &publicAPILimiter{buckets: make(map[string]*publicAPIBucket)}
}

// pruneLocked 每分钟最多全表清理一次；bucket 数量超过上限时一次性裁剪到水位线，
// 避免在高基数 key 场景下每个请求都全表扫描或无限增长。
func (l *publicAPILimiter) pruneLocked(now int64) {
	if now-l.lastPrune < publicAPIBucketPruneIntervalMs && len(l.buckets) <= publicAPIBucketMaxEntries {
		return
	}
	l.lastPrune = now
	for key, bucket := range l.buckets {
		if bucket.resetAt <= now {
			delete(l.buckets, key)
		}
	}
	if len(l.buckets) <= publicAPIBucketMaxEntries {
		return
	}
	type kv struct {
		key     string
		resetAt int64
	}
	items := make([]kv, 0, len(l.buckets))
	for key, bucket := range l.buckets {
		items = append(items, kv{key: key, resetAt: bucket.resetAt})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].resetAt < items[j].resetAt })
	excess := len(items) - publicAPIBucketTrimTarget
	for i := 0; i < excess; i++ {
		delete(l.buckets, items[i].key)
	}
}

// take 记一次请求；超过限额返回 false 与建议的 Retry-After 秒数。
func (l *publicAPILimiter) take(key string, limit int, now int64) (bool, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(now)
	bucket := l.buckets[key]
	if bucket == nil || bucket.resetAt <= now {
		l.buckets[key] = &publicAPIBucket{count: 1, resetAt: now + 60_000}
		return true, 0
	}
	bucket.count++
	if bucket.count <= limit {
		return true, 0
	}
	retryAfter := (bucket.resetAt - now + 999) / 1000
	if retryAfter < 1 {
		retryAfter = 1
	}
	return false, retryAfter
}

func setPublicAPIHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, X-API-Key")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Referrer-Policy", "no-referrer")
}

func publicAPIPath(path string) bool {
	return path == "/api/public" || strings.HasPrefix(path, "/api/public/")
}

// publicAPITokenPath 是带有独立限流器的公开 API 路由，不再叠加全局 /api 兜底限流，
// 使管理后台配置的每分钟限流上限（最高 6000）真正生效。
func publicAPITokenPath(path string) bool {
	return path == "/api/public/favicon" ||
		path == "/api/public/wallpapers" ||
		strings.HasPrefix(path, "/api/public/wallpapers/")
}

// PublicAPIHeadersMiddleware 对 /api/public* 的所有请求（含未匹配路由与 OPTIONS）设置公开 API 头。
func PublicAPIHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil || !publicAPIPath(c.Request.URL.Path) {
			return
		}
		setPublicAPIHeaders(c)
		if c.Request.Method == http.MethodOptions {
			c.Status(http.StatusNoContent)
			c.Abort()
			return
		}
	}
}

func takePublicAPIToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if header := r.Header.Get("Authorization"); len(header) >= 7 && strings.EqualFold(header[:7], "bearer ") {
		return strings.TrimSpace(header[7:])
	}
	if header := strings.TrimSpace(r.Header.Get("X-API-Key")); header != "" {
		return header
	}
	if r.URL != nil {
		return strings.TrimSpace(r.URL.Query().Get("key"))
	}
	return ""
}

func hashPublicAPIToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func matchesPublicAPIToken(token, storedHash string) bool {
	if token == "" || storedHash == "" {
		return false
	}
	left := []byte(hashPublicAPIToken(token))
	right := []byte(storedHash)
	if len(left) != len(right) {
		return false
	}
	return subtle.ConstantTimeCompare(left, right) == 1
}

// publicAPICacheScope 返回公开 API 内容的缓存范围：
// 允许匿名访问时内容本身公开；需要 Key 时标记为 private，避免共享缓存绕过鉴权。
func (s *serverState) publicAPICacheScope() string {
	if s.config != nil && s.config.Get().PublicAPI.AllowAnonymous {
		return "public"
	}
	return "private"
}

func (s *serverState) requirePublicAPIFeature(limiter *publicAPILimiter, feature string) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg := s.config.Get().PublicAPI
		enabledFeature := false
		switch feature {
		case "randomWallpaper":
			enabledFeature = cfg.RandomWallpaper
		case "favicon":
			enabledFeature = cfg.Favicon
		}
		if !cfg.Enabled || !enabledFeature {
			abortWithError(c, apperr.NotFound("接口不存在"))
			return
		}
		token := takePublicAPIToken(c.Request)
		validToken := matchesPublicAPIToken(token, cfg.TokenHash)
		// 限流在鉴权之前执行：无效 Key / 匿名请求按 IP 计数，避免暴力尝试 Key 绕过限流。
		bucketKey := "ip:" + ipKeyGenerator(requestClientIP(c))
		if validToken {
			bucketKey = "token:" + cfg.TokenHash
		}
		if allowed, retryAfter := limiter.take(bucketKey, cfg.RateLimitPerMinute, timeutil.NowMs()); !allowed {
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			abortWithError(c, apperr.New("PUBLIC_API_RATE_LIMIT", "请求过于频繁", http.StatusTooManyRequests, "请稍后再试"))
			return
		}
		if !cfg.AllowAnonymous {
			if cfg.TokenHash == "" {
				abortWithError(c, apperr.New("PUBLIC_API_AUTH", "公开接口尚未配置 API Key", http.StatusUnauthorized, "请先在管理后台生成公开接口 API Key"))
				return
			}
			if token == "" {
				abortWithError(c, apperr.New("PUBLIC_API_AUTH", "需要 API Key", http.StatusUnauthorized, "请提供公开接口 Key"))
				return
			}
			if !validToken {
				abortWithError(c, apperr.New("PUBLIC_API_AUTH", "API Key 不正确", http.StatusUnauthorized, "请检查公开接口 Key"))
				return
			}
		}
		setPublicAPIHeaders(c)
	}
}
