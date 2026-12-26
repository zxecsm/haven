package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	idpkg "github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type notificationReceiveSettings struct {
	Enabled bool   `json:"enabled"`
	Token   string `json:"token"`
}

type notificationSettingsResponse struct {
	Forward forwardConfig               `json:"forward"`
	Receive notificationReceiveSettings `json:"receive"`
}

type notificationSettingsInput struct {
	Forward        *forwardConfigInput
	ReceiveEnabled *bool
}

type notificationUnreadResponse struct {
	Count int `json:"count"`
}

type notificationUpdatedResponse struct {
	Updated int64 `json:"updated"`
}

type notificationTokenResponse struct {
	Token string `json:"token"`
}

var (
	notifForwardTestLimitersMu sync.Mutex
	notifForwardTestLimiters   = map[*serverState]*memoryRateLimiter{}
)

func (s *serverState) notifForwardTestLimiter() *memoryRateLimiter {
	notifForwardTestLimitersMu.Lock()
	defer notifForwardTestLimitersMu.Unlock()
	if limiter := notifForwardTestLimiters[s]; limiter != nil {
		return limiter
	}
	limiter := newMemoryRateLimiter(func() rateLimitConfig {
		limit := 5
		if s != nil && s.config != nil {
			if v := s.config.Get().RateLimits.ForwardTestPerMinute; v > 0 {
				limit = v
			}
		}
		return rateLimitConfig{
			limit:    limit,
			windowMs: 60_000,
			detail:   fmt.Sprintf("转发测试每分钟最多 %d 次，请稍后再试", limit),
		}
	}, func(c *gin.Context) string {
		if user := currentUserFrom(c); user != nil && user.ID != "" {
			return user.ID
		}
		return requestClientIP(c)
	}, false)
	notifForwardTestLimiters[s] = limiter
	return limiter
}

func notifEnumOptionsMessage(allowed []string) string {
	parts := make([]string, len(allowed))
	for i, item := range allowed {
		parts[i] = `"` + item + `"`
	}
	return "无效选项：期望以下之一 " + strings.Join(parts, "|")
}

func notifFieldPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func parseForwardPatchObject(obj map[string]any, prefix string) (forwardConfigInput, error) {
	var out forwardConfigInput
	field := func(name string) string { return notifFieldPath(prefix, name) }

	if value, present := obj["enabled"]; present {
		b, ok := value.(bool)
		if !ok {
			return out, invalidTypeError(field("enabled"), "boolean", value, true)
		}
		out.Enabled = b
		out.EnabledSet = true
	}
	if value, present := obj["method"]; present {
		s, ok := value.(string)
		if !ok {
			return out, invalidTypeError(field("method"), "string", value, true)
		}
		if !forwardContains(forwardMethods, s) {
			return out, fieldError(field("method"), notifEnumOptionsMessage(forwardMethods))
		}
		out.Method = s
		out.MethodSet = true
	}
	if value, present := obj["url"]; present {
		s, ok := value.(string)
		if !ok {
			return out, invalidTypeError(field("url"), "string", value, true)
		}
		if err := checkStringRange(s, field("url"), 0, forwardMaxURL, "", ""); err != nil {
			return out, err
		}
		out.URL = s
		out.URLSet = true
	}
	if value, present := obj["headers"]; present {
		hm, ok := value.(map[string]any)
		if !ok {
			return out, invalidTypeError(field("headers"), "object", value, true)
		}
		keys := make([]string, 0, len(hm))
		for key := range hm {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		headers := make(map[string]string, len(hm))
		for _, key := range keys {
			item := hm[key]
			s, ok := item.(string)
			if !ok {
				return out, invalidTypeError(field("headers")+"."+key, "string", item, true)
			}
			headers[key] = s
		}
		out.Headers = headers
		out.HeadersSet = true
	}
	if value, present := obj["body"]; present {
		s, ok := value.(string)
		if !ok {
			return out, invalidTypeError(field("body"), "string", value, true)
		}
		if err := checkStringRange(s, field("body"), 0, forwardMaxBody, "", ""); err != nil {
			return out, err
		}
		out.Body = s
		out.BodySet = true
	}
	if value, present := obj["contentType"]; present {
		s, ok := value.(string)
		if !ok {
			return out, invalidTypeError(field("contentType"), "string", value, true)
		}
		if !forwardContains(forwardContentTypes, s) {
			return out, fieldError(field("contentType"), notifEnumOptionsMessage(forwardContentTypes))
		}
		out.ContentType = s
		out.ContentTypeSet = true
	}
	if value, present := obj["kinds"]; present {
		arr, ok := value.([]any)
		if !ok {
			return out, invalidTypeError(field("kinds"), "数组", value, true)
		}
		if len(arr) > 20 {
			return out, fieldError(field("kinds"), "数值过大：期望 array <=20 项")
		}
		kinds := make([]string, 0, len(arr))
		for i, item := range arr {
			itemField := fmt.Sprintf("%s.%d", field("kinds"), i)
			s, ok := item.(string)
			if !ok {
				return out, invalidTypeError(itemField, "string", item, true)
			}
			if !forwardContains(forwardKinds, s) {
				return out, fieldError(itemField, notifEnumOptionsMessage(forwardKinds))
			}
			kinds = append(kinds, s)
		}
		out.Kinds = kinds
		out.KindsSet = true
	}
	return out, nil
}

func parseNotificationSettingsInput(c *gin.Context) (*notificationSettingsInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &notificationSettingsInput{}
	if value, present := obj["forward"]; present {
		fobj, ok := value.(map[string]any)
		if !ok {
			return nil, invalidTypeError("forward", "object", value, true)
		}
		patch, err := parseForwardPatchObject(fobj, "forward")
		if err != nil {
			return nil, err
		}
		out.Forward = &patch
	}
	if value, present := obj["receive"]; present {
		robj, ok := value.(map[string]any)
		if !ok {
			return nil, invalidTypeError("receive", "object", value, true)
		}
		if enabled, has := robj["enabled"]; has {
			b, ok := enabled.(bool)
			if !ok {
				return nil, invalidTypeError("receive.enabled", "boolean", enabled, true)
			}
			out.ReceiveEnabled = &b
		}
	}
	return out, nil
}

func notifIsSuperadminRow(row *db.UserRow) bool {
	return userRowIsSuperadmin(row)
}

func (s *serverState) notifSettingsFor(ctx context.Context, userID string) (notificationSettingsResponse, error) {
	if !s.notifDBReady() {
		return notificationSettingsResponse{}, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, "")
	}
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return notificationSettingsResponse{}, err
	}
	if row == nil {
		return notificationSettingsResponse{}, apperr.NotFound("用户不存在")
	}
	cfg := forwardConfigFromUser(row)
	if cfg.Headers == nil {
		cfg.Headers = map[string]string{}
	}
	if cfg.Kinds == nil {
		cfg.Kinds = []string{}
	}
	return notificationSettingsResponse{
		Forward: cfg,
		Receive: notificationReceiveSettings{
			Enabled: row.ReceiveEnabled == 1,
			Token:   row.ReceiveToken,
		},
	}, nil
}

func (s *serverState) notifUniqueReceiveToken(ctx context.Context) (string, error) {
	for i := 0; i < 5; i++ {
		token := idpkg.RandomToken(24)
		existing, err := s.db.Users.FindByReceiveToken(ctx, token)
		if err != nil {
			return "", err
		}
		if existing == nil {
			return token, nil
		}
	}
	return "", errors.New("生成收信 token 失败")
}

func (s *serverState) handleNotifGetSettings(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	resp, err := s.notifSettingsFor(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *serverState) handleNotifPutSettings(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	input, err := parseNotificationSettingsInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !s.notifDBReady() {
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, ""))
		return
	}
	ctx := c.Request.Context()
	row, err := s.db.Users.FindByID(ctx, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, apperr.NotFound("用户不存在"))
		return
	}

	var patch db.UserPatch
	hasPatch := false

	if input.Forward != nil {
		merged := forwardConfigToInput(forwardConfigFromUser(row))
		p := *input.Forward
		if p.EnabledSet {
			merged.Enabled = p.Enabled
		}
		if p.MethodSet {
			merged.Method = p.Method
		}
		if p.URLSet {
			merged.URL = p.URL
		}
		if p.HeadersSet {
			merged.Headers = p.Headers
		}
		if p.BodySet {
			merged.Body = p.Body
		}
		if p.ContentTypeSet {
			merged.ContentType = p.ContentType
		}
		if p.KindsSet {
			merged.Kinds = p.Kinds
		}
		next, err := validateForwardConfig(merged, row.ReceiveToken, notifIsSuperadminRow(row))
		if err != nil {
			abortWithError(c, err)
			return
		}
		headersJSON, err := notifJSONMarshal(next.Headers)
		if err != nil {
			abortWithError(c, err)
			return
		}
		enabled := next.Enabled
		urlValue := next.URL
		method := next.Method
		headers := string(headersJSON)
		body := next.Body
		contentType := next.ContentType
		kinds := strings.Join(next.Kinds, ",")
		patch.ForwardEnabled = &enabled
		patch.ForwardURL = &urlValue
		patch.ForwardMethod = &method
		patch.ForwardHeaders = &headers
		patch.ForwardBody = &body
		patch.ForwardContentType = &contentType
		patch.ForwardKinds = &kinds
		hasPatch = true
	}

	if input.ReceiveEnabled != nil {
		enabled := *input.ReceiveEnabled
		patch.ReceiveEnabled = &enabled
		if enabled && row.ReceiveToken == "" {
			token, err := s.notifUniqueReceiveToken(ctx)
			if err != nil {
				abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, "生成收信 token 失败"))
				return
			}
			patch.ReceiveToken = &token
		}
		hasPatch = true
	}

	if hasPatch {
		updated, err := s.db.Users.UpdateProfile(ctx, user.ID, patch)
		if err != nil {
			abortWithError(c, err)
			return
		}
		s.broadcastOwnSettings(updated)
	}

	resp, err := s.notifSettingsFor(ctx, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *serverState) handleNotifRotateReceiveToken(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	if !s.notifDBReady() {
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, ""))
		return
	}
	ctx := c.Request.Context()
	row, err := s.db.Users.FindByID(ctx, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, apperr.NotFound("用户不存在"))
		return
	}
	token, err := s.notifUniqueReceiveToken(ctx)
	if err != nil {
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, "生成收信 token 失败"))
		return
	}
	updated, err := s.db.Users.UpdateProfile(ctx, user.ID, db.UserPatch{ReceiveToken: &token})
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.broadcastOwnSettings(updated)
	c.JSON(http.StatusOK, notificationTokenResponse{Token: token})
}

func (s *serverState) handleNotifForwardTest(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseForwardPatchObject(obj, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	if !s.notifDBReady() {
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, ""))
		return
	}
	ctx := c.Request.Context()
	row, err := s.db.Users.FindByID(ctx, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, apperr.NotFound("用户不存在"))
		return
	}
	input.Enabled = true
	input.EnabledSet = true
	allowPrivate := notifIsSuperadminRow(row)
	config, err := validateForwardConfig(input, row.ReceiveToken, allowPrivate)
	if err != nil {
		abortWithError(c, err)
		return
	}
	now := timeutil.NowMs()
	notification := notificationLike{
		Kind:      "test",
		Title:     "测试通知",
		Body:      "猫从 Haven 探出头：这是一条测试消息",
		App:       "system",
		Payload:   map[string]any{"test": true, "placeholders": []string{"title", "text", "event", "kind", "app", "time"}},
		RefType:   "test",
		RefID:     "",
		CreatedAt: now,
		UpdatedAt: now,
	}
	fc := buildForwardContext(notification)
	retries := 1
	if s.config != nil {
		retries = s.config.Get().Notifications.ForwardRetries
	}
	result, err := s.sendForward(ctx, config, fc, row.ReceiveToken, retries, allowPrivate)
	if err != nil {
		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			abortWithError(c, err)
			return
		}
		if s.logger != nil {
			s.logger.Error("转发测试发生未预期错误", zap.String("userId", user.ID), zap.Error(err))
		}
		abortWithError(c, apperr.New("INTERNAL_ERROR", "服务器内部错误", http.StatusInternalServerError, "测试发送失败"))
		return
	}
	c.JSON(http.StatusOK, result)
}

func notifQueryValues(c *gin.Context, key string) ([]string, bool) {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return nil, false
	}
	values, ok := c.Request.URL.Query()[key]
	return values, ok
}

func parseNotifListQuery(c *gin.Context) (int, string, error) {
	limit := 30
	if values, present := notifQueryValues(c, "limit"); present {
		if len(values) > 1 {
			return 0, "", fieldError("limit", "无效输入：期望 number，实际接收 数组")
		}
		raw := ""
		if len(values) > 0 {
			raw = values[0]
		}
		if strings.TrimSpace(raw) == "" {
			return 0, "", fieldError("limit", "数值过小：期望 number >=1")
		}
		value, err := bmkCoerceIntQuery("limit", raw, 1, 100)
		if err != nil {
			return 0, "", err
		}
		limit = value
	}
	cursor := ""
	if values, present := notifQueryValues(c, "cursor"); present {
		if len(values) > 1 {
			return 0, "", fieldError("cursor", "无效输入：期望 string，实际接收 数组")
		}
		raw := ""
		if len(values) > 0 {
			raw = values[0]
		}
		trimmed := strings.TrimSpace(raw)
		if jsLength(trimmed) > 160 {
			return 0, "", fieldError("cursor", "数值过大：期望 string <=160 字符")
		}
		cursor = trimmed
	}
	return limit, cursor, nil
}

func (s *serverState) handleNotifList(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	limit, cursor, err := parseNotifListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.notifList(c.Request.Context(), user.ID, limit, cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNotifUnread(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	count, err := s.notifUnread(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, notificationUnreadResponse{Count: count})
}

func (s *serverState) handleNotifReadOne(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	notifID := c.Param("id")
	if !idpkg.IsUlid(notifID) {
		abortWithError(c, fieldError("", "ID 格式不正确"))
		return
	}
	updated, err := s.notifMarkRead(c.Request.Context(), user.ID, notifID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if updated > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncRead, []string{notifID})
	}
	c.JSON(http.StatusOK, notificationUpdatedResponse{Updated: updated})
}

func (s *serverState) handleNotifReadAll(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	updated, err := s.notifMarkAll(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if updated > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncRead, nil)
	}
	c.JSON(http.StatusOK, notificationUpdatedResponse{Updated: updated})
}

func parseNotifKindField(obj map[string]any) (string, error) {
	value, present := obj["kind"]
	if !present {
		return "", invalidTypeError("kind", "string", nil, false)
	}
	s, ok := value.(string)
	if !ok {
		return "", invalidTypeError("kind", "string", value, true)
	}
	trimmed := strings.TrimSpace(s)
	if err := checkStringRange(trimmed, "kind", 1, 32, "", ""); err != nil {
		return "", err
	}
	return trimmed, nil
}

func (s *serverState) handleNotifReadKind(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	kind, err := parseNotifKindField(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.notifMarkKind(c.Request.Context(), user.ID, kind)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(ids) > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncRead, ids)
	}
	c.JSON(http.StatusOK, notificationUpdatedResponse{Updated: int64(len(ids))})
}

func (s *serverState) handleNotifReadRef(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	kind, err := parseNotifKindField(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	refValue, present := obj["refId"]
	if !present {
		abortWithError(c, invalidTypeError("refId", "string", nil, false))
		return
	}
	refRaw, ok := refValue.(string)
	if !ok {
		abortWithError(c, invalidTypeError("refId", "string", refValue, true))
		return
	}
	refID := strings.TrimSpace(refRaw)
	if err := checkStringRange(refID, "refId", 1, 64, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.notifMarkRef(c.Request.Context(), user.ID, kind, refID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(ids) > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncRead, ids)
	}
	c.JSON(http.StatusOK, notificationUpdatedResponse{Updated: int64(len(ids))})
}

func (s *serverState) handleNotifDeleteOne(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	notifID := c.Param("id")
	if !idpkg.IsUlid(notifID) {
		abortWithError(c, fieldError("", "ID 格式不正确"))
		return
	}
	removed, err := s.notifRemove(c.Request.Context(), user.ID, notifID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if removed > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncRemove, []string{notifID})
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleNotifClear(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	removed, err := s.notifClear(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if removed > 0 {
		s.pushNotificationSync(c.Request.Context(), user.ID, notificationSyncClear, nil)
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) registerNotificationRoutes(api *gin.RouterGroup) {
	group := api.Group("/notifications", s.session.requireAuth())
	group.GET("/settings", s.handleNotifGetSettings)
	group.PUT("/settings", s.handleNotifPutSettings)
	group.POST("/settings/receive/rotate", s.handleNotifRotateReceiveToken)
	group.POST("/forward/test", s.notifForwardTestLimiter().Middleware(), s.handleNotifForwardTest)
	group.GET("", s.handleNotifList)
	group.GET("/", s.handleNotifList)
	group.GET("/unread", s.handleNotifUnread)
	group.POST("/read-all", s.handleNotifReadAll)
	group.POST("/read-kind", s.handleNotifReadKind)
	group.POST("/read-ref", s.handleNotifReadRef)
	group.POST("/:id/read", s.handleNotifReadOne)
	group.DELETE("", s.handleNotifClear)
	group.DELETE("/", s.handleNotifClear)
	group.DELETE("/:id", s.handleNotifDeleteOne)
}
