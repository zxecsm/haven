package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type rateLimitConfig struct {
	limit          int
	windowMs       int64
	detail         string
	skipSuccessful bool
	recreateKey    string
}

type rateBucket struct {
	count   int
	resetAt int64
}

type rateLimitInfo struct {
	limit        int
	used         int
	remaining    int
	resetAt      int64
	resetSeconds int64
	key          string
}

type memoryRateLimiter struct {
	mu             sync.Mutex
	buckets        map[string]*rateBucket
	configFn       func() rateLimitConfig
	keyFn          func(c *gin.Context) string
	recreateOnDiff bool
	currentKey     string
}

func newMemoryRateLimiter(configFn func() rateLimitConfig, keyFn func(c *gin.Context) string, recreateOnDiff bool) *memoryRateLimiter {
	return &memoryRateLimiter{
		buckets:        make(map[string]*rateBucket),
		configFn:       configFn,
		keyFn:          keyFn,
		recreateOnDiff: recreateOnDiff,
	}
}

func (l *memoryRateLimiter) reset() {
	l.mu.Lock()
	l.buckets = make(map[string]*rateBucket)
	l.currentKey = ""
	l.mu.Unlock()
}

func (l *memoryRateLimiter) resetKey(key string) {
	l.mu.Lock()
	delete(l.buckets, key)
	l.mu.Unlock()
}

func (l *memoryRateLimiter) increment(key string, cfg rateLimitConfig, now int64) rateLimitInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recreateOnDiff && l.currentKey != cfg.recreateKey {
		l.currentKey = cfg.recreateKey
		l.buckets = make(map[string]*rateBucket)
	}
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if b.resetAt <= now {
				delete(l.buckets, k)
			}
		}
	}
	b := l.buckets[key]
	if b == nil || b.resetAt <= now {
		b = &rateBucket{resetAt: now + cfg.windowMs}
		l.buckets[key] = b
	}
	b.count++
	return makeRateLimitInfo(key, cfg, b.count, b.resetAt, now)
}

func (l *memoryRateLimiter) decrement(key string, resetAt int64, now int64) {
	if now >= resetAt {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil || b.resetAt != resetAt || b.resetAt <= now {
		return
	}
	if b.count > 0 {
		b.count--
	}
}

func makeRateLimitInfo(key string, cfg rateLimitConfig, total int, resetAt int64, now int64) rateLimitInfo {
	remaining := cfg.limit - total
	if remaining < 0 {
		remaining = 0
	}
	delta := resetAt - now
	resetSeconds := int64(0)
	if delta > 0 {
		resetSeconds = (delta + 999) / 1000
	}
	return rateLimitInfo{
		limit:        cfg.limit,
		used:         total,
		remaining:    remaining,
		resetAt:      resetAt,
		resetSeconds: resetSeconds,
		key:          key,
	}
}

func rateLimitDuration(windowMs int64) string {
	seconds := float64(windowMs) / 1000
	minutes := float64(windowMs) / 60000
	hours := float64(windowMs) / 3600000
	days := float64(windowMs) / 86400000
	format := func(v float64) string {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	switch {
	case seconds < 60:
		return format(seconds) + "sec"
	case minutes < 60:
		return format(minutes) + "min"
	case hours < 24:
		suffix := "hr"
		if hours > 1 {
			suffix = "hrs"
		}
		return format(hours) + suffix
	default:
		suffix := "day"
		if days > 1 {
			suffix = "days"
		}
		return format(days) + suffix
	}
}

func partitionKeyFor(key string) string {
	sum := sha256.Sum256([]byte(key))
	hexed := hex.EncodeToString(sum[:6])
	return base64.StdEncoding.EncodeToString([]byte(hexed))
}

func setDraft8Headers(c *gin.Context, info rateLimitInfo, windowMs int64) {
	windowSeconds := (windowMs + 999) / 1000
	identifier := strconv.Itoa(info.limit) + "-in-" + rateLimitDuration(windowMs)
	header := `r=` + strconv.Itoa(info.remaining) + `; t=` + strconv.FormatInt(info.resetSeconds, 10)
	policy := `q=` + strconv.Itoa(info.limit) + `; w=` + strconv.FormatInt(windowSeconds, 10) + `; pk=:` + partitionKeyFor(info.key) + `:`
	c.Header("RateLimit", `"`+identifier+`"; `+header)
	c.Header("RateLimit-Policy", `"`+identifier+`"; `+policy)
}

func (l *memoryRateLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg := l.configFn()
		key := l.keyFn(c)
		now := timeutil.NowMs()
		info := l.increment(key, cfg, now)
		setDraft8Headers(c, info, cfg.windowMs)
		if info.used > cfg.limit {
			c.Header("Retry-After", strconv.FormatInt(info.resetSeconds, 10))
			abortWithError(c, apperr.RateLimited(cfg.detail))
			return
		}
		c.Next()
		if cfg.skipSuccessful && c.Writer.Status() < 400 {
			l.decrement(key, info.resetAt, timeutil.NowMs())
		}
	}
}

func passwordlessStatusKey(c *gin.Context) string {
	username := ""
	if body, ok := parsedBody(c).(map[string]any); ok {
		if raw, ok := body["username"]; ok {
			if s, ok := raw.(string); ok {
				username = strings.ToLower(strings.TrimSpace(s))
			}
		}
	}
	ip := requestClientIP(c)
	return username + ":" + ipKeyGenerator(ip)
}

func pathIsAPI(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func isReadMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}
