package httpapi

import (
	"errors"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/redact"
)

const requestIDKey = "haven.requestId"

func redactURL(raw string) string { return redact.URL(raw) }

// RequestIDFrom 读取当前请求 ID。
func RequestIDFrom(c *gin.Context) string {
	if v, ok := c.Get(requestIDKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func newRequestID() string { return id.New() }

// RequestIDMiddleware 优先透传格式安全的上游 X-Request-Id，并写入响应头。
func RequestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := strings.TrimSpace(c.GetHeader("X-Request-Id"))
		if !validRequestID(reqID) {
			reqID = newRequestID()
		}
		c.Set(requestIDKey, reqID)
		c.Header("X-Request-Id", reqID)
		c.Next()
	}
}

func validRequestID(v string) bool {
	if len(v) < 1 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '.' || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

// AccessLogMiddleware 输出精简访问日志（已脱敏，不记录请求头与 Cookie）。
func AccessLogMiddleware(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		path := ""
		method := ""
		if c.Request != nil {
			path = redactURL(c.Request.URL.RequestURI())
			method = c.Request.Method
		}
		status := c.Writer.Status()
		if isStaticAssetPath(path) && status < 500 {
			return
		}
		durationMs := float64(time.Since(start).Microseconds()) / 1000.0
		fields := []zap.Field{
			zap.String("requestId", RequestIDFrom(c)),
			zap.String("method", method),
			zap.String("url", path),
			zap.Int("status", status),
			zap.Float64("durationMs", durationMs),
			zap.String("ip", c.ClientIP()),
		}
		if userID, ok := c.Get("haven.userId"); ok {
			if s, ok := userID.(string); ok && s != "" {
				fields = append(fields, zap.String("userId", s))
			}
		}
		level := zap.InfoLevel
		if status >= 500 {
			level = zap.ErrorLevel
		} else if status >= 400 {
			level = zap.WarnLevel
		}
		if ce := logger.Check(level, "request"); ce != nil {
			ce.Write(fields...)
		}
	}
}

func isStaticAssetPath(path string) bool {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return strings.HasPrefix(p, "/assets/") ||
		strings.HasPrefix(p, "/icons/") ||
		strings.HasPrefix(p, "/images/") ||
		p == "/favicon.ico" ||
		p == "/manifest.json" ||
		p == "/manifest.webmanifest" ||
		p == "/sw.js"
}

// isMediaStreamPath 需要按 Range 原样返回的媒体流路径，跳过压缩保持流式。
func isMediaStreamPath(path string) bool {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return strings.HasPrefix(p, "/api/music/stream/") ||
		strings.HasPrefix(p, "/api/music/video/") ||
		p == "/rest/stream" || p == "/rest/download" ||
		(strings.HasPrefix(p, "/api/public/shares/") && (strings.Contains(p, "/stream/") || strings.Contains(p, "/video/"))) ||
		strings.HasPrefix(p, "/api/chat/file/")
}

// RecoveryMiddleware 捕获 panic 并输出 problem+json。
func RecoveryMiddleware(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				logger.Error("panic recovered",
					zap.Any("panic", rec),
					zap.String("requestId", RequestIDFrom(c)),
					zap.String("stack", string(debug.Stack())),
				)
				if c.Writer.Written() {
					c.Abort()
					return
				}
				WriteProblem(c, ProblemDetails{
					Title:     "服务器内部错误",
					Status:    http.StatusInternalServerError,
					Code:      "INTERNAL_ERROR",
					Instance:  redactURL(c.Request.URL.RequestURI()),
					RequestID: RequestIDFrom(c),
				})
			}
		}()
		c.Next()
	}
}

// SecurityHeadersMiddleware 对齐 helmet 基础安全头（不开启 CSP 与 COEP）。
func SecurityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-XSS-Protection", "0")
		h.Set("X-DNS-Prefetch-Control", "off")
		h.Set("X-Download-Options", "noopen")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Origin-Agent-Cluster", "?1")
		h.Del("X-Powered-By")
		c.Next()
	}
}

// ErrorMiddleware 将 c.Errors 中的错误统一渲染为 problem+json。
func ErrorMiddleware(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if c.Writer.Written() || len(c.Errors) == 0 {
			return
		}
		err := c.Errors.Last().Err
		requestID := RequestIDFrom(c)
		instance := redactURL(c.Request.URL.RequestURI())

		var appErr *AppError
		if errors.As(err, &appErr) {
			WriteProblem(c, ProblemFromError(err, requestID, instance))
			return
		}
		// body 过大/类型不支持等框架层 4xx 不记作 500
		if status, ok := frameworkStatus(err); ok {
			title, code, detail := "请求无法处理", "BAD_REQUEST", "请求体格式不正确"
			switch status {
			case http.StatusRequestEntityTooLarge:
				title, code, detail = "请求体过大", "PAYLOAD_TOO_LARGE", "请求体超过允许的大小"
			case http.StatusUnsupportedMediaType:
				title, code, detail = "不支持的媒体类型", "UNSUPPORTED_MEDIA_TYPE", ""
			}
			WriteProblem(c, ProblemDetails{
				Title:     title,
				Status:    status,
				Detail:    detail,
				Code:      code,
				Instance:  instance,
				RequestID: requestID,
			})
			return
		}
		logger.Error("unhandled request error",
			zap.Error(err),
			zap.String("requestId", requestID),
			zap.String("url", instance),
		)
		WriteProblem(c, ProblemFromError(err, requestID, instance))
	}
}

func frameworkStatus(err error) (int, bool) {
	type statusCoder interface{ StatusCode() int }
	var sc statusCoder
	if errors.As(err, &sc) {
		code := sc.StatusCode()
		if code >= 400 && code < 500 {
			return code, true
		}
	}
	return 0, false
}

// NotFoundAPIMiddleware 处理 /api 下未匹配的路由。
func NotFoundAPIMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		instance := redactURL(c.Request.URL.RequestURI())
		WriteProblem(c, ProblemDetails{
			Title:     "接口不存在",
			Status:    http.StatusNotFound,
			Detail:    c.Request.Method + " " + instance,
			Code:      "ROUTE_NOT_FOUND",
			Instance:  instance,
			RequestID: RequestIDFrom(c),
		})
	}
}

func init() {
	log.SetFlags(0)
	log.SetOutput(logWriter{})
}

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) { return len(p), nil }
