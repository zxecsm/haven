package httpapi

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// streamConcurrencyGate 限制流媒体端点同时传输的连接数（全局、单用户、单 IP）。
type streamConcurrencyGate struct {
	mu      sync.Mutex
	global  int
	perUser map[string]int
	perIP   map[string]int
}

func newStreamConcurrencyGate() *streamConcurrencyGate {
	return &streamConcurrencyGate{
		perUser: make(map[string]int),
		perIP:   make(map[string]int),
	}
}

func (g *streamConcurrencyGate) acquire(userID, ip string, globalLimit, perUserLimit, perIPLimit int) (func(), bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if (globalLimit > 0 && g.global >= globalLimit) ||
		(perUserLimit > 0 && g.perUser[userID] >= perUserLimit) ||
		(perIPLimit > 0 && g.perIP[ip] >= perIPLimit) {
		return nil, false
	}
	g.global++
	g.perUser[userID]++
	g.perIP[ip]++
	released := false
	release := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if released {
			return
		}
		released = true
		if g.global > 0 {
			g.global--
		}
		if g.perUser[userID] <= 1 {
			delete(g.perUser, userID)
		} else {
			g.perUser[userID]--
		}
		if g.perIP[ip] <= 1 {
			delete(g.perIP, ip)
		} else {
			g.perIP[ip]--
		}
	}
	return release, true
}

func (g *streamConcurrencyGate) inFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.global
}

// subsonicIPLimitMiddleware 对 /rest 所有请求按客户端 IP 做兜底限流，避免单 IP 高频撞库或刷接口。
func (s *serverState) subsonicIPLimitMiddleware() gin.HandlerFunc {
	mw := s.subsonicIPLimiter.Middleware()
	return func(c *gin.Context) {
		if c.Request == nil || c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		mw(c)
	}
}

// subsonicAnonCoverLimitMiddleware 对匿名 getcoverart 按 IP 单独限流；带认证参数的封面走认证用户限流。
func (s *serverState) subsonicAnonCoverLimitMiddleware() gin.HandlerFunc {
	mw := s.subsonicAnonCoverLimiter.Middleware()
	return func(c *gin.Context) {
		if c.Request == nil || c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		if subsonicNormalizeMethod(c.Param("method")) != "getcoverart" {
			c.Next()
			return
		}
		params := newSubsonicParams(c)
		if params.has("p") || params.has("t") {
			c.Next()
			return
		}
		mw(c)
	}
}

// subsonicApplyUserLimit 在认证成功后按用户统计请求量；超限时由调用方决定响应格式。
func (s *serverState) subsonicApplyUserLimit(c *gin.Context, session *subsonicSession) bool {
	if s.config == nil || session == nil || session.userId == "" {
		return true
	}
	cfg := s.config.Get().RateLimits
	const windowMs int64 = 60_000
	rc := rateLimitConfig{
		limit:    cfg.SubsonicAuthenticatedPerMinute,
		windowMs: windowMs,
		detail:   "Subsonic 请求过于频繁，请稍后再试",
	}
	info := s.subsonicUserLimiter.increment("user:"+session.userId, rc, timeutil.NowMs())
	setDraft8Headers(c, info, windowMs)
	if info.used <= info.limit {
		return true
	}
	c.Header("Retry-After", strconv.FormatInt(info.resetSeconds, 10))
	return false
}

func (s *serverState) subsonicRejectUserLimit(c *gin.Context, binary bool) {
	if binary {
		c.String(http.StatusTooManyRequests, "Too many requests")
		return
	}
	abortWithError(c, apperr.RateLimited("Subsonic 请求过于频繁，请稍后再试"))
}

// subsonicAcquireStream 为 stream/download 占用一个并发名额；返回 false 时调用方应回应 429。
func (s *serverState) subsonicAcquireStream(c *gin.Context, session *subsonicSession) (func(), bool) {
	cfg := s.config.Get().RateLimits
	ip := requestClientIP(c)
	release, ok := s.subsonicStreamGate.acquire(
		session.userId,
		ipKeyGenerator(ip),
		cfg.SubsonicStreamConcurrency,
		cfg.SubsonicStreamPerUserConcurrency,
		cfg.SubsonicStreamPerIPConcurrency,
	)
	if !ok {
		c.Header("Retry-After", "1")
		return nil, false
	}
	return release, true
}
