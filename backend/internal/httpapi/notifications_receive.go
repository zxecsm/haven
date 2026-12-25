package httpapi

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

var notifyReceiveTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

const (
	notifyReceiveWindowMs       int64 = 60_000
	notifyReceiveLimitPerMinute       = 60
)

type notifyReceiveBucket struct {
	count   int
	resetAt int64
}

var (
	notifyReceiveBucketsMu sync.Mutex
	notifyReceiveBuckets   = map[string]*notifyReceiveBucket{}
	notifyReceiveLastPrune int64
)

func takeNotifyReceiveSlot(token string) error {
	now := timeutil.NowMs()
	notifyReceiveBucketsMu.Lock()
	defer notifyReceiveBucketsMu.Unlock()
	if now-notifyReceiveLastPrune > notifyReceiveWindowMs || len(notifyReceiveBuckets) > 10_000 {
		notifyReceiveLastPrune = now
		for key, bucket := range notifyReceiveBuckets {
			if bucket.resetAt <= now {
				delete(notifyReceiveBuckets, key)
			}
		}
	}
	bucket := notifyReceiveBuckets[token]
	if bucket == nil || bucket.resetAt <= now {
		notifyReceiveBuckets[token] = &notifyReceiveBucket{count: 1, resetAt: now + notifyReceiveWindowMs}
		return nil
	}
	bucket.count++
	if bucket.count > notifyReceiveLimitPerMinute {
		return apperr.New("RATE_LIMITED", "请求过于频繁", http.StatusTooManyRequests, "收信接口请求过于频繁，请稍后再试")
	}
	return nil
}

func parseForwardHopHeader(value string) int {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0
	}
	idx := 0
	negative := false
	if raw[0] == '+' || raw[0] == '-' {
		negative = raw[0] == '-'
		idx++
	}
	start := idx
	for idx < len(raw) && raw[idx] >= '0' && raw[idx] <= '9' {
		idx++
	}
	if idx == start {
		return 0
	}
	parsed, err := strconv.ParseInt(raw[:idx], 10, 64)
	if err != nil {
		if negative {
			return 0
		}
		return maxForwardHops + 1
	}
	if negative || parsed < 0 {
		return 0
	}
	if parsed > int64(maxForwardHops+1) {
		return maxForwardHops + 1
	}
	return int(parsed)
}

func notifyReceiveFirstString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return s
			}
		}
		return ""
	case []string:
		if len(v) > 0 {
			return v[0]
		}
		return ""
	default:
		return ""
	}
}

func notifyReceiveFirstQuery(c *gin.Context, key string) string {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return ""
	}
	values, ok := c.Request.URL.Query()[key]
	if !ok || len(values) == 0 {
		return ""
	}
	return values[0]
}

func notifyReceiveFirstObjectField(obj map[string]any, keys ...string) string {
	for _, key := range keys {
		value, present := obj[key]
		if !present || value == nil {
			continue
		}
		// JS 的 ?? 语义：第一个非 null/undefined 字段被选中，即使它不是字符串。
		return notifyReceiveFirstString(value)
	}
	return ""
}

type notifyReceiveResponse struct {
	OK bool   `json:"ok"`
	ID string `json:"id,omitempty"`
}

type notifyReceiveIgnoredResponse struct {
	OK      bool `json:"ok"`
	Ignored bool `json:"ignored"`
}

func (s *serverState) notifyReceive(c *gin.Context) {
	token := strings.TrimSpace(c.Param("token"))
	if !notifyReceiveTokenRe.MatchString(token) {
		abortWithError(c, fieldError("", "收信地址不正确"))
		return
	}
	if !s.notifDBReady() {
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, ""))
		return
	}
	ctx := c.Request.Context()
	user, err := s.db.Users.FindByReceiveToken(ctx, token)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if user == nil || user.Status != "active" || user.ReceiveEnabled != 1 {
		abortWithError(c, apperr.Forbidden("收信接口未开启"))
		return
	}

	if c.GetHeader(selfForwardHeader) == selfForwardMarker(user.ReceiveToken) {
		c.JSON(http.StatusOK, notifyReceiveIgnoredResponse{OK: true, Ignored: true})
		return
	}

	if err := takeNotifyReceiveSlot(token); err != nil {
		abortWithError(c, err)
		return
	}

	forwardHop := parseForwardHopHeader(c.GetHeader(forwardHopHeader))
	if forwardHop >= maxForwardHops {
		c.JSON(http.StatusOK, notifyReceiveIgnoredResponse{OK: true, Ignored: true})
		return
	}

	body := parsedBody(c)
	bodyText := ""
	isObject := false
	var obj map[string]any
	switch v := body.(type) {
	case string:
		bodyText = v
	case map[string]any:
		isObject = true
		obj = v
		bodyText = notifyReceiveFirstObjectField(obj, "text", "message", "body", "content")
	}

	rawText := bodyText
	if rawText == "" {
		rawText = notifyReceiveFirstQuery(c, "text")
	}
	if rawText == "" {
		rawText = notifyReceiveFirstQuery(c, "message")
	}
	if rawText == "" {
		rawText = notifyReceiveFirstQuery(c, "body")
	}
	text := truncateString(strings.TrimSpace(rawText), 4000)
	if text == "" {
		abortWithError(c, apperr.BadRequest("text 不能为空"))
		return
	}

	rawTitle := ""
	if isObject {
		rawTitle = notifyReceiveFirstString(obj["title"])
	}
	if rawTitle == "" {
		rawTitle = notifyReceiveFirstQuery(c, "title")
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		title = "外部通知"
	}
	title = truncateString(title, 200)

	silent := false
	if isObject {
		if value, ok := obj["silent"].(bool); ok && value {
			silent = true
		}
	}
	querySilent := notifyReceiveFirstQuery(c, "silent")
	if querySilent == "1" || querySilent == "true" {
		silent = true
	}

	payload := map[string]any{"external": true, "source": "api"}
	if silent {
		payload["silent"] = true
	}
	pub, err := s.notificationPushWithOptions(notificationPushInput{
		UserID:  user.ID,
		Kind:    "external",
		Title:   title,
		Body:    text,
		App:     "",
		Payload: payload,
		RefType: "external",
		RefID:   "",
	}, forwardHop)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, notifyReceiveResponse{OK: true, ID: pub.ID})
}

// registerNotifyReceiveRoutes 在给定分组（旧实现挂载于 /api/s）上注册外部收信接口。
func (s *serverState) registerNotifyReceiveRoutes(api *gin.RouterGroup) {
	api.GET("/:token", s.notifyReceive)
	api.POST("/:token", s.notifyReceive)
}
