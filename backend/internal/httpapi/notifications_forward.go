package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// 外部通知转发的固定限制与枚举（对齐旧 modules/notifications/forward.ts）。
var (
	forwardMethods      = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	forwardContentTypes = []string{"application/json", "application/x-www-form-urlencoded", "text/plain"}
	forwardKinds        = []string{"chat", "reminder", "friend", "presence", "task", "external"}
	defaultForwardKinds = []string{"chat", "presence", "reminder"}
)

const (
	forwardMaxURL      = 2000
	forwardMaxBody     = 20_000
	forwardMaxHeaders  = 32
	forwardMaxRetries  = 5
	forwardHopHeader   = "x-haven-forward-hop"
	maxForwardHops     = 3
	chatForwardQuietMs = 1000
	chatForwardMaxWait = 10_000
	chatForwardMaxLine = 10
	chatForwardLineMax = 120
	maxActiveForwards  = 20
	maxActivePerUser   = 3
)

var (
	forwardHeaderNameRe = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)
	forwardTemplateRe   = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
	forwardCRLFRe       = regexp.MustCompile(`[\r\n]+`)

	selfForwardHeader = "x-haven-forward-" + mustRandomHex(12)
	selfForwardToken  = mustRandomBase64URL(32)
)

func mustRandomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func mustRandomBase64URL(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func selfForwardMarker(receiveToken string) string {
	mac := hmac.New(sha256.New, []byte(selfForwardToken))
	_, _ = mac.Write([]byte(receiveToken))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func notifJSONMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

type forwardConfig struct {
	Enabled     bool              `json:"enabled"`
	Method      string            `json:"method"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Body        string            `json:"body"`
	ContentType string            `json:"contentType"`
	Kinds       []string          `json:"kinds"`
}

type forwardConfigInput struct {
	Enabled        bool
	EnabledSet     bool
	Method         string
	MethodSet      bool
	URL            string
	URLSet         bool
	Headers        map[string]string
	HeadersSet     bool
	Body           string
	BodySet        bool
	ContentType    string
	ContentTypeSet bool
	Kinds          []string
	KindsSet       bool
}

type forwardContext struct {
	Event   string
	Title   string
	Text    string
	Body    string
	Kind    string
	App     string
	Time    string
	RefType string
	RefID   string
	Payload map[string]any
	Hop     int
}

type forwardResult struct {
	OK         bool   `json:"ok"`
	Status     int    `json:"status"`
	DurationMs int64  `json:"durationMs"`
	Response   string `json:"response"`
	Attempts   int    `json:"attempts"`
}

type notificationLike struct {
	Kind       string
	Title      string
	Body       string
	App        string
	Payload    map[string]any
	RefType    string
	RefID      string
	CreatedAt  int64
	UpdatedAt  int64
	ForwardHop int
}

func forwardContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func forwardAsMethod(value string) string {
	upper := strings.ToUpper(value)
	if value == "" {
		return "POST"
	}
	if forwardContains(forwardMethods, upper) {
		return upper
	}
	return "POST"
}

func forwardAsContentType(value string) string {
	if forwardContains(forwardContentTypes, value) {
		return value
	}
	return "application/json"
}

func parseForwardKinds(raw string) []string {
	parts := strings.Split(raw, ",")
	seen := map[string]bool{}
	out := []string{}
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		if forwardContains(forwardKinds, item) {
			out = append(out, item)
		}
	}
	return out
}

func parseForwardHeaders(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return out
	}
	obj, ok := value.(map[string]any)
	if !ok || obj == nil {
		return out
	}
	for key, item := range obj {
		switch v := item.(type) {
		case string:
			out[key] = v
		case json.Number:
			out[key] = v.String()
		case bool:
			out[key] = strconv.FormatBool(v)
		}
	}
	return out
}

func isSelfReceiveURL(raw, receiveToken string) bool {
	if receiveToken == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.TrimRight(u.Path, "/") == "/api/s/"+receiveToken
}

func forwardConfigFromUser(row *db.UserRow) forwardConfig {
	if row == nil {
		return forwardConfig{
			Method:      "POST",
			Headers:     map[string]string{},
			ContentType: "application/json",
			Kinds:       append([]string(nil), defaultForwardKinds...),
		}
	}
	kinds := parseForwardKinds(row.ForwardKinds)
	if strings.TrimSpace(row.ForwardKinds) == "" {
		kinds = append([]string(nil), defaultForwardKinds...)
	}
	headers := parseForwardHeaders(row.ForwardHeaders)
	if headers == nil {
		headers = map[string]string{}
	}
	return forwardConfig{
		Enabled:     row.ForwardEnabled == 1,
		Method:      forwardAsMethod(row.ForwardMethod),
		URL:         row.ForwardURL,
		Headers:     headers,
		Body:        row.ForwardBody,
		ContentType: forwardAsContentType(row.ForwardContentType),
		Kinds:       kinds,
	}
}

func forwardConfigToInput(cfg forwardConfig) forwardConfigInput {
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	return forwardConfigInput{
		Enabled:        cfg.Enabled,
		EnabledSet:     true,
		Method:         cfg.Method,
		MethodSet:      true,
		URL:            cfg.URL,
		URLSet:         true,
		Headers:        headers,
		HeadersSet:     true,
		Body:           cfg.Body,
		BodySet:        true,
		ContentType:    cfg.ContentType,
		ContentTypeSet: true,
		Kinds:          append([]string(nil), cfg.Kinds...),
		KindsSet:       true,
	}
}

func validateForwardConfig(input forwardConfigInput, receiveToken string, allowPrivate bool) (forwardConfig, error) {
	method := "POST"
	if input.MethodSet {
		method = forwardAsMethod(input.Method)
	}
	contentType := "application/json"
	if input.ContentTypeSet {
		contentType = forwardAsContentType(input.ContentType)
	}
	rawURL := ""
	if input.URLSet {
		rawURL = input.URL
	}
	urlValue := strings.TrimSpace(rawURL)
	body := ""
	if input.BodySet {
		body = input.Body
	}
	headers := map[string]string{}
	if input.HeadersSet && input.Headers != nil {
		headers = input.Headers
	}
	var kinds []string
	if !input.KindsSet {
		kinds = append([]string(nil), defaultForwardKinds...)
	} else {
		seen := map[string]bool{}
		kinds = []string{}
		for _, kind := range input.Kinds {
			if seen[kind] {
				continue
			}
			seen[kind] = true
			if forwardContains(forwardKinds, kind) {
				kinds = append(kinds, kind)
			}
		}
	}

	if jsLength(urlValue) > forwardMaxURL {
		return forwardConfig{}, apperr.BadRequest("转发地址过长")
	}
	if jsLength(body) > forwardMaxBody {
		return forwardConfig{}, apperr.BadRequest("请求体过大")
	}

	enabled := true
	if input.EnabledSet {
		enabled = input.Enabled
	}
	if enabled && len(kinds) == 0 {
		return forwardConfig{}, apperr.BadRequest("至少选择一个要转发的通知类型")
	}
	if enabled && urlValue == "" {
		return forwardConfig{}, apperr.BadRequest("开启转发前请先填写接口地址")
	}
	if enabled && isSelfReceiveURL(urlValue, receiveToken) {
		return forwardConfig{}, apperr.BadRequest("不能转发到自己的收信接口")
	}
	if urlValue != "" && enabled {
		if _, err := bmkParseHTTPURL(urlValue, true, allowPrivate); err != nil {
			return forwardConfig{}, err
		}
	}

	if len(headers) > forwardMaxHeaders {
		return forwardConfig{}, apperr.BadRequest("请求头数量过多")
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	normalizedHeaders := make(map[string]string, len(headers))
	for _, key := range keys {
		if !forwardHeaderNameRe.MatchString(key) {
			return forwardConfig{}, apperr.BadRequest(fmt.Sprintf("请求头名称不合法：%s", key))
		}
		// Go 的 http.Transport 不会用 Header 中的 Host 改写请求主机，直接拒绝以避免误用。
		if strings.EqualFold(key, "Host") {
			return forwardConfig{}, apperr.BadRequest("请求头 Host 不能自定义")
		}
		text := headers[key]
		if jsLength(text) > 2000 || strings.ContainsAny(text, "\r\n") {
			return forwardConfig{}, apperr.BadRequest(fmt.Sprintf("请求头 %s 内容不合法", key))
		}
		normalizedHeaders[key] = text
	}

	if enabled && method != "GET" && strings.TrimSpace(body) == "" {
		return forwardConfig{}, apperr.BadRequest("请求体不能为空")
	}
	if enabled && contentType == "application/json" && strings.TrimSpace(body) != "" {
		var parsed any
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			return forwardConfig{}, apperr.BadRequest("JSON 请求体格式不正确")
		}
	}

	return forwardConfig{
		Enabled:     enabled,
		Method:      method,
		URL:         urlValue,
		Headers:     normalizedHeaders,
		Body:        body,
		ContentType: contentType,
		Kinds:       kinds,
	}, nil
}

func forwardEventForKind(kind string) string {
	switch kind {
	case "chat":
		return "chat.message"
	case "reminder":
		return "reminder.due"
	case "friend":
		return "friend.event"
	case "presence":
		return "presence.change"
	case "task":
		return "task.event"
	case "external":
		return "external.receive"
	default:
		return kind
	}
}

func buildForwardContext(notification notificationLike) forwardContext {
	updated := notification.UpdatedAt
	if updated == 0 {
		updated = notification.CreatedAt
	}
	payload := notification.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return forwardContext{
		Event:   forwardEventForKind(notification.Kind),
		Title:   notification.Title,
		Text:    notification.Body,
		Body:    notification.Body,
		Kind:    notification.Kind,
		App:     notification.App,
		Time:    time.UnixMilli(updated).UTC().Format("2006-01-02T15:04:05.000Z"),
		RefType: notification.RefType,
		RefID:   notification.RefID,
		Payload: payload,
		Hop:     notification.ForwardHop,
	}
}

func forwardResolvePath(ctx forwardContext, path string) any {
	rawParts := strings.Split(path, ".")
	parts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	var current any
	switch parts[0] {
	case "event":
		current = ctx.Event
	case "title":
		current = ctx.Title
	case "text":
		current = ctx.Text
	case "body":
		current = ctx.Body
	case "kind":
		current = ctx.Kind
	case "app":
		current = ctx.App
	case "time":
		current = ctx.Time
	case "refType":
		current = ctx.RefType
	case "refId":
		current = ctx.RefID
	case "hop":
		current = ctx.Hop
	case "payload":
		current = ctx.Payload
	default:
		return nil
	}
	for _, part := range parts[1:] {
		m, ok := current.(map[string]any)
		if !ok || m == nil {
			return nil
		}
		next, exists := m[part]
		if !exists {
			return nil
		}
		current = next
	}
	return current
}

func forwardStringifyValue(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		data, err := notifJSONMarshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(data)
	}
}

func jsEncodeURIComponent(value string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == '.' || ch == '!' || ch == '~' || ch == '*' || ch == '\'' ||
			ch == '(' || ch == ')' {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[ch>>4])
		b.WriteByte(hexDigits[ch&0x0f])
	}
	return b.String()
}

func renderForwardTemplate(template string, ctx forwardContext, encode bool) string {
	return forwardTemplateRe.ReplaceAllStringFunc(template, func(match string) string {
		sub := forwardTemplateRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		path := strings.TrimSpace(sub[1])
		value := forwardStringifyValue(forwardResolvePath(ctx, path))
		if encode {
			return jsEncodeURIComponent(value)
		}
		return value
	})
}

func renderForwardJSON(value any, ctx forwardContext) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = renderForwardJSON(item, ctx)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = renderForwardJSON(item, ctx)
		}
		return out
	case string:
		return renderForwardTemplate(v, ctx, false)
	default:
		return value
	}
}

func appendForwardQuery(target *url.URL, body string, contentType string) {
	text := strings.TrimSpace(body)
	if text == "" {
		return
	}
	values := target.Query()
	if contentType == "application/json" {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		var parsed any
		if err := dec.Decode(&parsed); err == nil {
			if obj, ok := parsed.(map[string]any); ok && obj != nil {
				for key, value := range obj {
					switch value.(type) {
					case map[string]any, []any:
						data, _ := notifJSONMarshal(value)
						values.Set(key, string(data))
					default:
						values.Set(key, forwardStringifyValue(value))
					}
				}
				target.RawQuery = values.Encode()
				return
			}
		}
	}
	if strings.Contains(text, "=") {
		text = strings.TrimPrefix(text, "?")
		if parsed, err := url.ParseQuery(text); err == nil {
			for key, list := range parsed {
				if len(list) > 0 {
					values.Set(key, list[len(list)-1])
				}
			}
			target.RawQuery = values.Encode()
			return
		}
	}
	values.Set("text", text)
	target.RawQuery = values.Encode()
}

type forwardRequest struct {
	URL     string
	Method  string
	Headers map[string]string
	Body    string
	HasBody bool
}

func buildForwardRequest(config forwardConfig, ctx forwardContext, selfToken string, allowPrivate bool) (*forwardRequest, error) {
	renderedURL := renderForwardTemplate(config.URL, ctx, true)
	target, err := bmkParseHTTPURL(renderedURL, true, allowPrivate)
	if err != nil {
		return nil, err
	}
	if isSelfReceiveURL(target.String(), selfToken) {
		return nil, apperr.BadRequest("不能转发到自己的收信接口")
	}

	headerValue := func(value string) string {
		value = forwardCRLFRe.ReplaceAllString(value, " ")
		return truncateString(value, 2000)
	}

	headers := map[string]string{}
	for key, value := range config.Headers {
		headers[key] = headerValue(renderForwardTemplate(value, ctx, false))
	}
	for key := range headers {
		lower := strings.ToLower(key)
		if lower == selfForwardHeader || lower == forwardHopHeader {
			delete(headers, key)
		}
	}
	headers[selfForwardHeader] = selfForwardMarker(selfToken)
	headers[forwardHopHeader] = strconv.Itoa(ctx.Hop + 1)
	hasEvent := false
	for key := range headers {
		if strings.ToLower(key) == "x-haven-event" {
			hasEvent = true
			break
		}
	}
	if !hasEvent {
		headers["x-haven-event"] = headerValue(ctx.Event)
	}

	body := ""
	hasBody := false
	if config.Body != "" {
		hasBody = true
		if config.ContentType == "application/json" {
			dec := json.NewDecoder(strings.NewReader(config.Body))
			dec.UseNumber()
			var parsed any
			if err := dec.Decode(&parsed); err == nil {
				rendered := renderForwardJSON(parsed, ctx)
				if data, err := notifJSONMarshal(rendered); err == nil {
					body = string(data)
				} else {
					body = renderForwardTemplate(config.Body, ctx, false)
				}
			} else {
				body = renderForwardTemplate(config.Body, ctx, false)
			}
		} else {
			body = renderForwardTemplate(config.Body, ctx, false)
		}
	}

	if config.Method == "GET" {
		appendForwardQuery(target, body, config.ContentType)
		body = ""
		hasBody = false
	}

	if hasBody && body != "" {
		hasContentType := false
		for key := range headers {
			if strings.ToLower(key) == "content-type" {
				hasContentType = true
				break
			}
		}
		if !hasContentType {
			headers["content-type"] = config.ContentType
		}
	}

	return &forwardRequest{
		URL:     target.String(),
		Method:  config.Method,
		Headers: headers,
		Body:    body,
		HasBody: hasBody,
	}, nil
}

type notifSafeOptions struct {
	Method           string
	Body             string
	HasBody          bool
	Headers          map[string]string
	TimeoutMs        int
	MaxRedirects     int
	Accept           string
	AllowPrivate     bool
	AllowErrorStatus bool
	MaxBytes         int64
}

type notifSafeResponse struct {
	StatusCode int
	Body       []byte
	Headers    http.Header
	FinalURL   *url.URL
}

// notifURLOrigin 返回 URL 的规范化来源（scheme://host:port），用于判断重定向是否同源。
func notifURLOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + host + ":" + port
}

func notifSafeRequest(parent context.Context, rawURL string, opts notifSafeOptions) (*notifSafeResponse, error) {
	current, err := bmkParseHTTPURL(rawURL, true, opts.AllowPrivate)
	if err != nil {
		return nil, err
	}
	timeoutMs := opts.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	reqCtx := parent
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	var cancel context.CancelFunc
	reqCtx, cancel = context.WithTimeout(reqCtx, timeout)
	defer cancel()

	client := bmkNewSafeClient(opts.AllowPrivate, timeout)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	method := strings.ToUpper(opts.Method)
	if method == "" {
		method = "GET"
	}
	body := opts.Body
	hasBody := opts.HasBody && method != "GET" && method != "HEAD"
	maxRedirects := opts.MaxRedirects
	if maxRedirects < 0 {
		maxRedirects = 0
	}

	origin := notifURLOrigin(current)
	for hop := 0; hop <= maxRedirects; hop++ {
		var bodyReader io.Reader
		if hasBody {
			bodyReader = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, current.String(), bodyReader)
		if err != nil {
			return nil, apperr.BadRequest("URL 格式不正确")
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; haven-bot/2.0; +https://github.com/)")
		accept := opts.Accept
		if accept == "" {
			accept = "text/html,application/xhtml+xml"
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.5")
		req.Header.Set("Accept-Encoding", "identity")
		// 自定义请求头（可能包含 Authorization/Cookie/API Key 等凭据）只在同源请求中发送，
		// 跨主机或跨协议重定向时不得继续携带。
		if notifURLOrigin(current) == origin {
			for key, value := range opts.Headers {
				req.Header.Set(key, value)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			mapped := bmkMapNetworkError(err)
			if mapped != nil && mapped != err {
				return nil, mapped
			}
			return nil, err
		}

		status := resp.StatusCode
		if status == 301 || status == 302 || status == 303 || status == 307 || status == 308 {
			location := resp.Header.Get("Location")
			if location != "" {
				nextURL, parseErr := current.Parse(location)
				if parseErr != nil {
					_ = resp.Body.Close()
					return nil, apperr.BadRequest("URL 格式不正确")
				}
				next, parseErr := bmkParseHTTPURL(nextURL.String(), true, opts.AllowPrivate)
				if parseErr != nil {
					_ = resp.Body.Close()
					return nil, parseErr
				}
				crossOrigin := notifURLOrigin(next) != origin
				// 307/308 会保留请求方法和请求体：跨源时不再跟随，避免把请求体带到第三方主机。
				// 301/302/303 会转为 GET 并丢弃请求体，且自定义请求头已在下一跳被过滤，可以继续跟随。
				if crossOrigin && (status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect) &&
					method != http.MethodGet && method != http.MethodHead {
					// 不跟随，按 3xx 响应原样返回。
				} else {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
					_ = resp.Body.Close()
					current = next
					if status == 301 || status == 302 || status == 303 {
						method = http.MethodGet
						body = ""
						hasBody = false
					}
					continue
				}
			}
		}

		if status >= 400 && !opts.AllowErrorStatus {
			_ = resp.Body.Close()
			return nil, apperr.BadRequest(fmt.Sprintf("目标站点返回 %d", status))
		}

		var reader io.Reader = resp.Body
		encoding := strings.ToLower(resp.Header.Get("Content-Encoding"))
		var gz *gzip.Reader
		if strings.Contains(encoding, "gzip") {
			if zr, gzErr := gzip.NewReader(resp.Body); gzErr == nil {
				gz = zr
				reader = zr
			}
		}
		maxBytes := opts.MaxBytes
		if maxBytes <= 0 {
			maxBytes = 1000
		}
		data, readErr := io.ReadAll(io.LimitReader(reader, maxBytes))
		if gz != nil {
			_ = gz.Close()
		}
		_ = resp.Body.Close()
		if readErr != nil {
			mapped := bmkMapNetworkError(readErr)
			if mapped != nil && mapped != readErr {
				return nil, mapped
			}
			return nil, readErr
		}
		return &notifSafeResponse{
			StatusCode: status,
			Body:       data,
			Headers:    resp.Header.Clone(),
			FinalURL:   current,
		}, nil
	}
	return nil, apperr.BadRequest("重定向次数过多")
}

func (s *serverState) sendForward(reqCtx context.Context, config forwardConfig, ctx forwardContext, selfToken string, retries int, allowPrivate bool) (forwardResult, error) {
	request, err := buildForwardRequest(config, ctx, selfToken, allowPrivate)
	if err != nil {
		return forwardResult{}, err
	}
	attempts := retries + 1
	if attempts < 1 {
		attempts = 1
	}
	if attempts > forwardMaxRetries+1 {
		attempts = forwardMaxRetries + 1
	}
	notifCfg := s.notificationSettings()
	started := timeutil.NowMs()
	var last *forwardResult
	var lastErr error

	for attempt := 1; attempt <= attempts; attempt++ {
		resp, reqErr := notifSafeRequest(reqCtx, request.URL, notifSafeOptions{
			Method:           request.Method,
			Body:             request.Body,
			HasBody:          request.HasBody,
			Headers:          request.Headers,
			TimeoutMs:        notifCfg.ForwardTimeoutSeconds * 1000,
			MaxRedirects:     3,
			Accept:           "*/*",
			AllowPrivate:     allowPrivate,
			AllowErrorStatus: true,
			MaxBytes:         1000,
		})
		if reqErr != nil {
			var appErr *apperr.Error
			if errors.As(reqErr, &appErr) && appErr.Status == 400 {
				var networkErr *bmkNetworkError
				if !errors.As(reqErr, &networkErr) {
					return forwardResult{}, reqErr
				}
			}
			lastErr = reqErr
		} else {
			text := string(resp.Body)
			ok := resp.StatusCode >= 200 && resp.StatusCode < 300
			res := forwardResult{
				OK:         ok,
				Status:     resp.StatusCode,
				DurationMs: timeutil.NowMs() - started,
				Response:   text,
				Attempts:   attempt,
			}
			last = &res
			if ok || (resp.StatusCode < 500 && resp.StatusCode != 429) {
				return res, nil
			}
		}
		if attempt < attempts {
			timer := time.NewTimer(time.Duration(400*attempt) * time.Millisecond)
			if reqCtx == nil {
				<-timer.C
			} else {
				select {
				case <-timer.C:
				case <-reqCtx.Done():
					timer.Stop()
					return forwardResult{}, reqCtx.Err()
				}
			}
		}
	}
	if last != nil {
		return *last, nil
	}
	if lastErr != nil {
		// 网络错误（拒绝连接、超时、DNS 失败等）也作为一次正常的失败结果返回，
		// 便于“测试发送”等调用方展示失败原因，而不是变成 500 未预期错误。
		return forwardResult{
			OK:         false,
			Status:     0,
			DurationMs: timeutil.NowMs() - started,
			Response:   truncateString(lastErr.Error(), 1000),
			Attempts:   attempts,
		}, nil
	}
	return forwardResult{}, errors.New("转发失败")
}

/* --------------------------- 转发运行时状态与合批 --------------------------- */

type pendingChatForward struct {
	timer          *time.Timer
	firstAt        int64
	userID         string
	conversationID string
	total          int
	recent         []notificationLike
}

type notifForwardRuntime struct {
	mu           sync.Mutex
	active       int
	activeByUser map[string]int
	pending      map[string]*pendingChatForward
	ctx          context.Context
	cancel       context.CancelFunc
	closed       bool
}

var (
	notifForwardRuntimesMu sync.Mutex
	notifForwardRuntimes   = map[*serverState]*notifForwardRuntime{}
)

func notifForwardFor(s *serverState) *notifForwardRuntime {
	notifForwardRuntimesMu.Lock()
	defer notifForwardRuntimesMu.Unlock()
	rt := notifForwardRuntimes[s]
	if rt == nil {
		ctx, cancel := context.WithCancel(context.Background())
		rt = &notifForwardRuntime{
			activeByUser: map[string]int{},
			pending:      map[string]*pendingChatForward{},
			ctx:          ctx,
			cancel:       cancel,
		}
		notifForwardRuntimes[s] = rt
	}
	return rt
}

func (rt *notifForwardRuntime) claimSlot(userID string, maxActive, maxPerUser int) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.active >= maxActive {
		return false
	}
	if rt.activeByUser[userID] >= maxPerUser {
		return false
	}
	rt.active++
	rt.activeByUser[userID]++
	return true
}

func (rt *notifForwardRuntime) releaseSlot(userID string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.active > 0 {
		rt.active--
	}
	left := rt.activeByUser[userID] - 1
	if left <= 0 {
		delete(rt.activeByUser, userID)
	} else {
		rt.activeByUser[userID] = left
	}
}

// shutdownNotificationForwards 取消尚未触发的合批转发，并停止后续外连。
func (s *serverState) shutdownNotificationForwards() {
	notifForwardRuntimesMu.Lock()
	rt := notifForwardRuntimes[s]
	notifForwardRuntimesMu.Unlock()
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.closed = true
	for key, pending := range rt.pending {
		if pending.timer != nil {
			pending.timer.Stop()
		}
		delete(rt.pending, key)
	}
	cancel := rt.cancel
	rt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *serverState) dispatchForward(notification notificationLike, user *db.UserRow) {
	if user == nil || user.Status != "active" {
		return
	}
	rt := notifForwardFor(s)
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return
	}
	rt.mu.Unlock()
	config := forwardConfigFromUser(user)
	if !forwardContains(config.Kinds, notification.Kind) {
		return
	}
	if notification.ForwardHop >= maxForwardHops {
		return
	}
	notifCfg := s.notificationSettings()
	if !rt.claimSlot(user.ID, notifCfg.MaxActive, notifCfg.MaxActivePerUser) {
		s.notifDebug("外部通知转发并发已达上限，跳过本次转发",
			zap.String("userId", user.ID), zap.String("kind", notification.Kind))
		return
	}
	ctx := buildForwardContext(notification)
	allowPrivate := userRowIsSuperadmin(user)
	selfToken := user.ReceiveToken
	retries := notifCfg.ForwardRetries
	reqCtx := rt.ctx
	go func() {
		defer rt.releaseSlot(user.ID)
		result, err := s.sendForward(reqCtx, config, ctx, selfToken, retries, allowPrivate)
		if err != nil {
			s.notifDebug("外部通知转发失败", zap.String("err", err.Error()), zap.String("userId", user.ID), zap.String("kind", notification.Kind))
			return
		}
		if !result.OK {
			s.notifDebug("外部通知转发被拒绝", zap.Int("status", result.Status), zap.String("userId", user.ID), zap.String("kind", notification.Kind))
		}
	}()
}

func compactForwardLine(text string) string {
	normalized := strings.Join(strings.Fields(text), " ")
	if normalized == "" {
		return "（空消息）"
	}
	if jsLength(normalized) > chatForwardLineMax {
		return truncateString(normalized, chatForwardLineMax) + "…"
	}
	return normalized
}

func mergeChatForwardBatch(pending *pendingChatForward) notificationLike {
	latest := pending.recent[len(pending.recent)-1]
	if pending.total <= 1 {
		return latest
	}
	lines := make([]string, 0, len(pending.recent))
	messages := make([]string, 0, len(pending.recent))
	for _, item := range pending.recent {
		compact := compactForwardLine(item.Body)
		lines = append(lines, "· "+compact)
		messages = append(messages, compact)
	}
	header := fmt.Sprintf("收到 %d 条新消息：", pending.total)
	parts := make([]string, 0, len(lines)+2)
	parts = append(parts, header)
	parts = append(parts, lines...)
	if omitted := pending.total - len(pending.recent); omitted > 0 {
		parts = append(parts, fmt.Sprintf("（仅列出最近 %d 条）", len(pending.recent)))
	}
	payload := map[string]any{}
	for k, v := range latest.Payload {
		payload[k] = v
	}
	payload["messageCount"] = pending.total
	payload["messages"] = messages
	updated := latest.UpdatedAt
	if updated == 0 {
		updated = latest.CreatedAt
	}
	return notificationLike{
		Kind:       latest.Kind,
		Title:      latest.Title,
		Body:       strings.Join(parts, "\n"),
		App:        latest.App,
		Payload:    payload,
		RefType:    latest.RefType,
		RefID:      latest.RefID,
		CreatedAt:  latest.CreatedAt,
		UpdatedAt:  updated,
		ForwardHop: latest.ForwardHop,
	}
}

func (s *serverState) flushChatForward(key string) {
	rt := notifForwardFor(s)
	rt.mu.Lock()
	pending := rt.pending[key]
	if pending == nil {
		rt.mu.Unlock()
		return
	}
	delete(rt.pending, key)
	rt.mu.Unlock()

	if !s.notifDBReady() {
		return
	}
	user, err := s.db.Users.FindByID(context.Background(), pending.userID)
	if err != nil || user == nil || user.Status != "active" || user.ForwardEnabled != 1 || user.ForwardURL == "" {
		return
	}
	merged := mergeChatForwardBatch(pending)
	if silent, _ := merged.Payload["silent"].(bool); silent {
		return
	}
	s.dispatchForward(merged, user)
}

func (s *serverState) scheduleChatForwardFlush(key string, pending *pendingChatForward, delay int) {
	if pending.timer != nil {
		pending.timer.Stop()
	}
	pending.timer = time.AfterFunc(time.Duration(delay)*time.Millisecond, func() {
		s.flushChatForward(key)
	})
}

func (s *serverState) enqueueChatForward(notification notificationLike, user *db.UserRow, conversationID string) {
	rt := notifForwardFor(s)
	key := user.ID + ":" + conversationID
	now := timeutil.NowMs()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return
	}
	notifCfg := s.notificationSettings()
	existing := rt.pending[key]
	if existing != nil {
		existing.total++
		existing.recent = append(existing.recent, notification)
		if len(existing.recent) > chatForwardMaxLine {
			existing.recent = existing.recent[len(existing.recent)-chatForwardMaxLine:]
		}
		remaining := int64(notifCfg.ChatMaxWaitMs) - (now - existing.firstAt)
		if remaining > 0 {
			delay := int64(notifCfg.ChatQuietMs)
			if remaining < delay {
				delay = remaining
			}
			s.scheduleChatForwardFlush(key, existing, int(delay))
		}
		return
	}
	pending := &pendingChatForward{
		firstAt:        now,
		userID:         user.ID,
		conversationID: conversationID,
		total:          1,
		recent:         []notificationLike{notification},
	}
	pending.timer = time.AfterFunc(time.Duration(notifCfg.ChatQuietMs)*time.Millisecond, func() {
		s.flushChatForward(key)
	})
	rt.pending[key] = pending
}

func (s *serverState) forwardNotification(notification notificationLike, user *db.UserRow) {
	if user == nil || user.ForwardEnabled != 1 || user.ForwardURL == "" {
		return
	}
	if notification.Payload == nil {
		notification.Payload = map[string]any{}
	}
	if silent, _ := notification.Payload["silent"].(bool); silent {
		return
	}
	config := forwardConfigFromUser(user)
	if !forwardContains(config.Kinds, notification.Kind) {
		return
	}
	if notification.Kind == "chat" {
		conversationID := notification.RefID
		if conversationID == "" {
			if v, ok := notification.Payload["conversationId"].(string); ok {
				conversationID = v
			}
		}
		if conversationID != "" {
			s.enqueueChatForward(notification, user, conversationID)
			return
		}
	}
	s.dispatchForward(notification, user)
}
