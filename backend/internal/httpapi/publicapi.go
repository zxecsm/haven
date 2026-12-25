package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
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

func (l *publicAPILimiter) pruneLocked(now int64) {
	if now-l.lastPrune < 60_000 && len(l.buckets) < 5000 {
		return
	}
	l.lastPrune = now
	for key, bucket := range l.buckets {
		if bucket.resetAt <= now {
			delete(l.buckets, key)
		}
	}
}

// take 记一次请求；超过限额返回 false。
func (l *publicAPILimiter) take(key string, limit int, now int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(now)
	bucket := l.buckets[key]
	if bucket == nil || bucket.resetAt <= now {
		l.buckets[key] = &publicAPIBucket{count: 1, resetAt: now + 60_000}
		return true
	}
	bucket.count++
	return bucket.count <= limit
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
		if !cfg.AllowAnonymous {
			if token == "" || cfg.TokenHash == "" {
				abortWithError(c, apperr.New("PUBLIC_API_AUTH", "需要 API Key", http.StatusUnauthorized, "请提供公开接口 Key"))
				return
			}
			if !validToken {
				abortWithError(c, apperr.New("PUBLIC_API_AUTH", "API Key 不正确", http.StatusUnauthorized, "请检查公开接口 Key"))
				return
			}
		}
		bucketKey := "ip:" + requestClientIP(c)
		if validToken {
			bucketKey = "token:" + cfg.TokenHash
		}
		if !limiter.take(bucketKey, cfg.RateLimitPerMinute, timeutil.NowMs()) {
			abortWithError(c, apperr.New("PUBLIC_API_RATE_LIMIT", "请求过于频繁", http.StatusTooManyRequests, "请稍后再试"))
			return
		}
		setPublicAPIHeaders(c)
	}
}
