package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

const bodyContextKey = "haven.body"

const (
	jsonBodyLimit       int64 = 16 * 1024 * 1024
	urlencodedBodyLimit int64 = 5 * 1024 * 1024
	textBodyLimit       int64 = 64 * 1024
)

// statusError 表示框架层（body-parser 等）抛出的 HTTP 异常状态。
type statusError struct {
	status int
}

func (e *statusError) Error() string   { return http.StatusText(e.status) }
func (e *statusError) StatusCode() int { return e.status }

func contentMediaType(r *http.Request) string {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(ct, ";")[0])
	}
	return strings.ToLower(mediaType)
}

func isJSONMediaType(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isNotesPath(path string) bool {
	return path == "/api/notes" || strings.HasPrefix(path, "/api/notes/")
}

func hasRequestBody(r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return false
	}
	if r.ContentLength > 0 {
		return true
	}
	if r.ContentLength == 0 {
		return false
	}
	return len(r.TransferEncoding) > 0
}

func parsedBody(c *gin.Context) any {
	if v, ok := c.Get(bodyContextKey); ok {
		return v
	}
	return nil
}

// BodyParserMiddleware 对齐 express.json(16mb)/urlencoded(5mb)/text(64kb)。
// multipart 不在此读取，由上传路由自行流式解析。
func BodyParserMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		mediaType := contentMediaType(r)
		path := r.URL.Path

		var (
			limit int64
			kind  string
		)
		isImport := path == "/api/bookmarks/import"
		switch {
		case isImport && (isJSONMediaType(mediaType) || mediaType == "text/html" || mediaType == "text/plain"):
			if isJSONMediaType(mediaType) {
				limit, kind = bmkMaxImportBytes, "json"
			} else {
				limit, kind = bmkMaxImportBytes, "text"
			}
		case isJSONMediaType(mediaType) && !isNotesPath(path):
			limit, kind = jsonBodyLimit, "json"
		case mediaType == "application/x-www-form-urlencoded":
			limit, kind = urlencodedBodyLimit, "urlencoded"
		case mediaType == "text/plain":
			limit, kind = textBodyLimit, "text"
		default:
			c.Next()
			return
		}

		if !hasRequestBody(r) {
			c.Next()
			return
		}
		if r.ContentLength > limit {
			c.Error(&statusError{status: http.StatusRequestEntityTooLarge})
			c.Abort()
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			// 客户端中断：交给后续处理（读体失败通常已无法正常响应）
			c.Next()
			return
		}
		if int64(len(data)) > limit {
			c.Error(&statusError{status: http.StatusRequestEntityTooLarge})
			c.Abort()
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))

		switch kind {
		case "json":
			trimmed := bytes.TrimSpace(data)
			if len(trimmed) == 0 {
				c.Set(bodyContextKey, map[string]any{})
				c.Next()
				return
			}
			allowString := path == "/api/bookmarks/import"
			if trimmed[0] != '{' && trimmed[0] != '[' && !(allowString && trimmed[0] == '"') {
				c.Error(&statusError{status: http.StatusBadRequest})
				c.Abort()
				return
			}
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.UseNumber()
			var value any
			if err := dec.Decode(&value); err != nil {
				c.Error(&statusError{status: http.StatusBadRequest})
				c.Abort()
				return
			}
			// 拒绝 JSON 后跟额外内容
			var extra any
			if err := dec.Decode(&extra); err != io.EOF {
				c.Error(&statusError{status: http.StatusBadRequest})
				c.Abort()
				return
			}
			c.Set(bodyContextKey, value)
		case "urlencoded":
			values, err := url.ParseQuery(string(data))
			if err != nil {
				c.Error(&statusError{status: http.StatusBadRequest})
				c.Abort()
				return
			}
			obj := make(map[string]any, len(values))
			for key, list := range values {
				if len(list) == 1 {
					obj[key] = list[0]
				} else {
					arr := make([]any, len(list))
					for i, v := range list {
						arr[i] = v
					}
					obj[key] = arr
				}
			}
			c.Set(bodyContextKey, obj)
		case "text":
			c.Set(bodyContextKey, string(data))
		}
		c.Next()
	}
}
