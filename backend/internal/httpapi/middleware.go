package httpapi

import (
	"bytes"
	"compress/gzip"
	"errors"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/device"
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

// TrustMiddleware 把解析好的 trust proxy 配置挂到请求上下文。
func TrustMiddleware(resolver *trustResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(trustResolverContextKey, resolver)
	}
}

// AccessLogMiddleware 输出精简访问日志（已脱敏，不记录请求头与 Cookie）。
func AccessLogMiddleware(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		if logger == nil {
			return
		}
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
			zap.String("ip", requestClientIP(c)),
		}
		if userID, ok := c.Get(userIDContextKey); ok {
			if s, ok := userID.(string); ok && s != "" {
				fields = append(fields, zap.String("userId", s))
			}
		}
		if c.Request != nil {
			userAgent := strings.TrimSpace(c.GetHeader("User-Agent"))
			if userAgent != "" {
				fields = append(fields,
					zap.String("device", device.DescribeDevice(userAgent)),
					zap.String("userAgent", truncateString(userAgent, 255)),
				)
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
				if logger != nil {
					logger.Error("panic recovered",
						zap.Any("panic", rec),
						zap.String("requestId", RequestIDFrom(c)),
						zap.String("stack", string(debug.Stack())),
					)
				}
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

// GlobalContentSecurityPolicy 是所有响应默认使用的 CSP。
// SPA 入口包含主题初始化内联脚本、内联样式以及管理员自定义 head/body 代码，
// 因此 script-src/style-src 需要保留 'unsafe-inline'；上传秒传哈希使用 hash-wasm
// 编译 WebAssembly，需要 'wasm-unsafe-eval'（仅允许 wasm，不放宽 JS eval）；其余指令仍限制外部脚本、
// 插件对象、base/form 劫持与跨站嵌入。敏感内容端点会在各自 handler 中
// 用更严格的 CSP 覆盖本值（如 default-src 'none'; sandbox）。
const GlobalContentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob: https: http:; " +
	"font-src 'self' data:; " +
	"media-src 'self' blob:; " +
	"connect-src 'self' ws: wss:; " +
	"worker-src 'self' blob:; " +
	"frame-src 'self' blob:; " +
	"manifest-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'self'"

// SecurityHeadersMiddleware 对齐 helmet 基础安全头（开启 CSP，不开启 COEP）。
func SecurityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("Content-Security-Policy", GlobalContentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-XSS-Protection", "0")
		h.Set("X-DNS-Prefetch-Control", "off")
		h.Set("X-Download-Options", "noopen")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Origin-Agent-Cluster", "?1")
		h.Set("Strict-Transport-Security", "max-age=15552000; includeSubDomains")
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
		instance := ""
		if c.Request != nil {
			instance = redactURL(c.Request.URL.RequestURI())
		}

		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			WriteProblem(c, ProblemFromError(err, requestID, instance))
			return
		}
		// body 过大/类型不支持等框架层 4xx 不记作 500
		if status, ok := frameworkStatus(err); ok {
			title, code, detail := "请求无法处理", "BAD_REQUEST", ""
			switch status {
			case http.StatusRequestEntityTooLarge:
				title, code, detail = "请求体过大", "PAYLOAD_TOO_LARGE", "请求体超过允许的大小"
			case http.StatusUnsupportedMediaType:
				title, code, detail = "不支持的媒体类型", "UNSUPPORTED_MEDIA_TYPE", ""
			case http.StatusBadRequest:
				title, code, detail = "请求无法处理", "BAD_REQUEST", "请求体格式不正确"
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
		if logger != nil {
			logger.Error("unhandled request error",
				zap.Error(err),
				zap.String("requestId", requestID),
				zap.String("url", instance),
			)
		}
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

// VerifyOriginMiddleware 校验 /api 写请求的 Origin 与请求来源（协议、主机、端口）同源。
func VerifyOriginMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil || !pathIsAPI(c.Request.URL.Path) {
			return
		}
		// 外部收信接口 /api/s/:token 仅依赖不可猜测 token，不使用会话 Cookie，按精确路由豁免。
		if c.FullPath() == "/api/s/:token" && strings.HasPrefix(c.Request.URL.Path, "/api/s/") {
			return
		}
		if isReadMethod(c.Request.Method) {
			return
		}
		// 访问 Token 通过请求头显式携带，不会被浏览器自动附带，无需 CSRF Origin 校验。
		if authKindFrom(c) == authKindToken {
			return
		}
		originValues := c.Request.Header.Values("Origin")
		if len(originValues) == 0 {
			// 浏览器写请求必带 Origin；携带会话 Cookie 时不允许缺失，非浏览器无 Cookie 客户端仍放行。
			if sessionCookieToken(c) == "" {
				return
			}
			abortWithError(c, apperr.New("CSRF_ORIGIN", "请求来源不合法", http.StatusForbidden, ""))
			return
		}
		if len(originValues) == 1 && originMatchesRequest(originValues[0], c.Request, requestProtocol(c)) {
			return
		}
		abortWithError(c, apperr.New("CSRF_ORIGIN", "请求来源不合法", http.StatusForbidden, ""))
	}
}

type originParts struct {
	scheme string
	host   string
	port   string
}

// parseOriginValue 解析 origin 头或 scheme://host 形式，返回规范化后的协议、主机与端口。
// 严格拒绝路径、查询、片段、用户信息、多值与非 http(s) 协议。
func parseOriginValue(raw string) (originParts, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, ",") {
		return originParts{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return originParts{}, false
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return originParts{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return originParts{}, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return originParts{}, false
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return originParts{scheme: scheme, host: host, port: port}, true
}

// originMatchesRequest 比较 Origin 头与请求的协议（由可信代理/TLS 解析）和 Host。
func originMatchesRequest(origin string, r *http.Request, scheme string) bool {
	if r == nil {
		return false
	}
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme != "http" && scheme != "https" {
		return false
	}
	want, ok := parseOriginValue(scheme + "://" + strings.TrimSpace(r.Host))
	if !ok {
		return false
	}
	got, ok := parseOriginValue(origin)
	return ok && got == want
}

// ---------------- 压缩（gzip，跳过媒体流与 WebSocket 升级） ----------------

const compressionThreshold = 1024

func acceptsGzip(r *http.Request) bool {
	header := r.Header.Get("Accept-Encoding")
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		name := strings.ToLower(strings.TrimSpace(segments[0]))
		if name != "gzip" && name != "*" {
			continue
		}
		rejected := false
		for _, param := range segments[1:] {
			param = strings.TrimSpace(param)
			if strings.HasPrefix(strings.ToLower(param), "q=") {
				q, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64)
				if err == nil && q <= 0 {
					rejected = true
				}
			}
		}
		if !rejected {
			return true
		}
	}
	return false
}

func isCompressibleContentType(ct string) bool {
	if ct == "" {
		return false
	}
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	if ct == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch ct {
	case "application/json", "application/javascript", "application/x-javascript",
		"application/xml", "application/x-www-form-urlencoded", "image/svg+xml":
		return true
	}
	return strings.HasSuffix(ct, "+json") || strings.HasSuffix(ct, "+xml")
}

type compressResponseWriter struct {
	gin.ResponseWriter
	gzipOK      bool
	statusCode  int
	statusSet   bool
	seenWrite   bool
	decided     bool
	committed   bool
	compressing bool
	gz          *gzip.Writer
	buffer      bytes.Buffer
	total       int
}

func (w *compressResponseWriter) WriteHeader(code int) {
	if code > 0 && !w.committed && (!w.statusSet || w.statusCode != code) {
		w.statusCode = code
		w.statusSet = true
	}
}

func (w *compressResponseWriter) WriteHeaderNow() {
	// 延迟到首次达到压缩阈值或响应结束时再决定是否压缩，
	// 避免 Gin 渲染器先调用 WriteHeaderNow() 导致大响应失去压缩机会。
}

func (w *compressResponseWriter) shouldCompress() bool {
	if !w.gzipOK {
		return false
	}
	if w.statusCode >= 100 && w.statusCode < 200 || w.statusCode == http.StatusNoContent || w.statusCode == http.StatusNotModified {
		return false
	}
	if !isCompressibleContentType(w.Header().Get("Content-Type")) {
		return false
	}
	if cl := w.Header().Get("Content-Length"); cl != "" {
		if n, err := strconv.Atoi(cl); err == nil {
			return n >= compressionThreshold
		}
	}
	return w.total >= compressionThreshold
}

func (w *compressResponseWriter) start(force bool) error {
	if w.decided {
		return nil
	}
	w.decided = true
	compress := w.shouldCompress()
	if compress {
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		w.compressing = true
	}
	w.ResponseWriter.WriteHeader(w.statusCode)
	w.ResponseWriter.WriteHeaderNow()
	w.committed = true
	if w.compressing {
		w.gz = gzip.NewWriter(w.ResponseWriter)
	}
	if w.buffer.Len() > 0 {
		data := w.buffer.Bytes()
		w.buffer.Reset()
		if w.compressing {
			if _, err := w.gz.Write(data); err != nil {
				return err
			}
		} else {
			if _, err := w.ResponseWriter.Write(data); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *compressResponseWriter) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	w.seenWrite = true
	w.total += len(data)
	if !w.decided {
		if _, err := w.buffer.Write(data); err != nil {
			return 0, err
		}
		if w.total >= compressionThreshold {
			if err := w.start(true); err != nil {
				return 0, err
			}
		}
		return len(data), nil
	}
	if w.compressing {
		return w.gz.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *compressResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *compressResponseWriter) Status() int {
	if w.statusSet {
		return w.statusCode
	}
	return w.ResponseWriter.Status()
}

func (w *compressResponseWriter) Size() int {
	return w.total
}

func (w *compressResponseWriter) Written() bool {
	return w.seenWrite || w.ResponseWriter.Written()
}

func (w *compressResponseWriter) Flush() {
	if !w.committed {
		_ = w.start(true)
	}
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *compressResponseWriter) finish() {
	if !w.decided {
		_ = w.start(false)
	}
	if w.buffer.Len() > 0 {
		if w.compressing && w.gz != nil {
			_, _ = w.gz.Write(w.buffer.Bytes())
		} else {
			_, _ = w.ResponseWriter.Write(w.buffer.Bytes())
		}
		w.buffer.Reset()
	}
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz = nil
	}
}

// CompressionMiddleware 对齐旧 compression 中间件：跳过媒体流与 Upgrade，默认阈值 1KB。
func CompressionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		if r == nil || r.Header.Get("Upgrade") != "" || isMediaStreamPath(r.URL.Path) || !acceptsGzip(r) {
			c.Next()
			return
		}
		orig := c.Writer
		w := &compressResponseWriter{ResponseWriter: orig, gzipOK: true, statusCode: http.StatusOK}
		c.Writer = w
		defer func() {
			if rec := recover(); rec != nil {
				c.Writer = orig
				panic(rec)
			}
		}()
		c.Next()
		w.finish()
		c.Writer = orig
	}
}

func init() {
	log.SetFlags(0)
	log.SetOutput(logWriter{})
}

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) { return len(p), nil }
