// Package redact 提供 URL / 记录脱敏，避免 token、密码等进入日志。
package redact

import (
	"net/url"
	"regexp"
	"strings"
)

var sensitiveQuery = regexp.MustCompile(`(?i)^(key|token|password|passcode|code|secret|api[_-]?key|access_token|p|t|s|salt)$`)

var sensitivePath = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`^(/s/)[^/]+`), `$1[redacted]`},
	{regexp.MustCompile(`^(/api/public/shares/)[^/]+`), `$1[redacted]`},
	{regexp.MustCompile(`^(/api/s/)[^/]+`), `$1[redacted]`},
	{regexp.MustCompile(`^(/api/chat/(?:file|thumb|avatar)/)[^/]+`), `$1[redacted]`},
	{regexp.MustCompile(`^(/api/bookmarks/icons/)[^/]+`), `$1[redacted]`},
	{regexp.MustCompile(`^(/api/search/icons/)[^/]+`), `$1[redacted]`},
}

// URL 脱敏敏感查询参数与路径 token。
func URL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || u == nil {
		return raw
	}
	changed := false

	if u.RawQuery != "" {
		values := u.Query()
		out := make(url.Values, len(values))
		for name, vals := range values {
			if sensitiveQuery.MatchString(name) {
				out[name] = []string{"[redacted]"}
				changed = true
			} else {
				out[name] = vals
			}
		}
		if changed {
			u.RawQuery = out.Encode()
		}
	}

	path := u.EscapedPath()
	newPath := path
	for _, p := range sensitivePath {
		if p.re.MatchString(newPath) {
			newPath = p.re.ReplaceAllString(newPath, p.repl)
		}
	}
	if newPath != path {
		u.RawPath = newPath
		decoded, err := url.PathUnescape(newPath)
		if err == nil {
			u.Path = decoded
		}
		changed = true
	}

	if !changed {
		return raw
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		s := u.EscapedPath()
		if u.RawQuery != "" {
			s += "?" + u.RawQuery
		}
		return s
	}
	return u.String()
}

// Record 对 map 中敏感键的值进行脱敏。
func Record(record map[string]any) map[string]any {
	if record == nil {
		return nil
	}
	out := make(map[string]any, len(record))
	for k, v := range record {
		if sensitiveQuery.MatchString(k) {
			out[k] = "redacted"
		} else {
			out[k] = v
		}
	}
	return out
}

// IsSensitiveKey 判断字段名是否敏感。
func IsSensitiveKey(name string) bool {
	return sensitiveQuery.MatchString(name)
}
