package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/username"
)

var (
	passwordlessRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	twoDigitsPattern             = regexp.MustCompile(`^\d{2}$`)
	sixDigitsPattern             = regexp.MustCompile(`^\d{6}$`)
)

func fieldError(field, message string) error {
	if field == "" {
		field = "参数"
	}
	return apperr.ValidationFailed(field + "：" + message)
}

func jsLength(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func valueType(v any) string {
	switch v.(type) {
	case nil:
		return "空值(null)"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number, float64, float32, int, int64, int32:
		return "数字"
	case []any:
		return "数组"
	case map[string]any:
		return "object"
	default:
		return "object"
	}
}

func invalidTypeError(field, expected string, v any, present bool) error {
	actual := "undefined"
	if present {
		actual = valueType(v)
	}
	return fieldError(field, "无效输入：期望 "+expected+"，实际接收 "+actual)
}

func readObject(c *gin.Context) (map[string]any, error) {
	body := parsedBody(c)
	if body == nil {
		return map[string]any{}, nil
	}
	obj, ok := body.(map[string]any)
	if !ok {
		return nil, fieldError("", "无效输入：期望 object，实际接收 "+valueType(body))
	}
	return obj, nil
}

func zString(obj map[string]any, field string, required bool) (string, bool, error) {
	v, present := obj[field]
	if !present {
		if required {
			return "", false, invalidTypeError(field, "string", nil, false)
		}
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", true, invalidTypeError(field, "string", v, true)
	}
	return s, true, nil
}

func zBool(obj map[string]any, field string) (bool, bool, error) {
	v, present := obj[field]
	if !present {
		return false, false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, true, invalidTypeError(field, "boolean", v, true)
	}
	return b, true, nil
}

func checkStringRange(value, field string, min, max int, minMsg, maxMsg string) error {
	n := jsLength(value)
	if min > 0 && n < min {
		if minMsg == "" {
			minMsg = fmt.Sprintf("数值过小：期望 string >=%d 字符", min)
		}
		return fieldError(field, minMsg)
	}
	if max > 0 && n > max {
		if maxMsg == "" {
			maxMsg = fmt.Sprintf("数值过大：期望 string <=%d 字符", max)
		}
		return fieldError(field, maxMsg)
	}
	return nil
}

func checkStringRegex(value, field string, pattern *regexp.Regexp, display, customMsg string) error {
	if pattern.MatchString(value) {
		return nil
	}
	if customMsg == "" {
		customMsg = "无效字符串：必须满足正则表达式 " + display
	}
	return fieldError(field, customMsg)
}

type loginInput struct {
	Username string
	Password string
	Code     *string
	Captcha  *captchaAnswer
}

func parseLoginInput(c *gin.Context) (*loginInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	usernameRaw, _, err := zString(obj, "username", true)
	if err != nil {
		return nil, err
	}
	username := strings.TrimSpace(usernameRaw)
	if err := checkStringRange(username, "username", 1, 32, "请输入用户名", "用户名过长"); err != nil {
		return nil, err
	}
	password, _, err := zString(obj, "password", true)
	if err != nil {
		return nil, err
	}
	if err := checkStringRange(password, "password", 1, 128, "请输入密码", "密码过长"); err != nil {
		return nil, err
	}
	var code *string
	codeRaw, hasCode, err := zString(obj, "code", false)
	if err != nil {
		return nil, err
	}
	if hasCode {
		codeVal := strings.TrimSpace(codeRaw)
		if err := checkStringRange(codeVal, "code", 0, 32, "验证码过短", "验证码或恢复码过长"); err != nil {
			return nil, err
		}
		code = &codeVal
	}
	captcha, err := parseCaptchaFields(obj)
	if err != nil {
		return nil, err
	}
	return &loginInput{
		Username: username,
		Password: password,
		Code:     code,
		Captcha:  captcha,
	}, nil
}

// parseCaptchaFields 解析可选的 captchaId / captchaPoints 字段，供登录、注册、免密登录与分享解锁共用。
func parseCaptchaFields(obj map[string]any) (*captchaAnswer, error) {
	captchaID, _, err := zString(obj, "captchaId", false)
	if err != nil {
		return nil, err
	}
	captchaID = strings.TrimSpace(captchaID)
	if err := checkStringRange(captchaID, "captchaId", 0, 64, "", "验证码标识过长"); err != nil {
		return nil, err
	}
	points, err := parseCaptchaPoints(obj)
	if err != nil {
		return nil, err
	}
	if captchaID == "" && len(points) == 0 {
		return nil, nil
	}
	return &captchaAnswer{ID: captchaID, Points: points}, nil
}

func parseCaptchaPoints(obj map[string]any) ([]captchaPoint, error) {
	raw, present := obj["captchaPoints"]
	if !present || raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, invalidTypeError("captchaPoints", "array", raw, true)
	}
	if len(arr) > 8 {
		return nil, fieldError("captchaPoints", "点选位置过多")
	}
	out := make([]captchaPoint, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("captchaPoints[%d]", i)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, invalidTypeError(field, "object", item, true)
		}
		x, err := captchaCoordinate(m, field+".x", "x")
		if err != nil {
			return nil, err
		}
		y, err := captchaCoordinate(m, field+".y", "y")
		if err != nil {
			return nil, err
		}
		out = append(out, captchaPoint{X: x, Y: y})
	}
	return out, nil
}

func captchaCoordinate(obj map[string]any, field, key string) (int, error) {
	v, present := obj[key]
	if !present {
		return 0, invalidTypeError(field, "number", nil, false)
	}
	var value float64
	switch n := v.(type) {
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, invalidTypeError(field, "number", v, true)
		}
		value = parsed
	case float64:
		value = n
	default:
		return 0, invalidTypeError(field, "number", v, true)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 10000 {
		return 0, fieldError(field, "坐标超出范围")
	}
	return int(math.Round(value)), nil
}

type registerInput struct {
	Username string
	Password string
	Captcha  *captchaAnswer
}

func parseRegisterInput(c *gin.Context) (*registerInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	usernameRaw, _, err := zString(obj, "username", true)
	if err != nil {
		return nil, err
	}
	usernameVal := strings.TrimSpace(usernameRaw)
	if err := checkStringRange(usernameVal, "username", 2, 32, "用户名至少 2 个字符", "用户名过长"); err != nil {
		return nil, err
	}
	if err := checkStringRegex(usernameVal, "username", username.Pattern, "", username.Rule); err != nil {
		return nil, err
	}
	password, _, err := zString(obj, "password", true)
	if err != nil {
		return nil, err
	}
	if err := checkStringRange(password, "password", 6, 128, "密码至少 6 位", "密码过长"); err != nil {
		return nil, err
	}
	captcha, err := parseCaptchaFields(obj)
	if err != nil {
		return nil, err
	}
	return &registerInput{Username: usernameVal, Password: password, Captcha: captcha}, nil
}

type passwordlessRequestInput struct {
	Username string
	Captcha  *captchaAnswer
}

func parsePasswordlessRequest(c *gin.Context) (*passwordlessRequestInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	raw, _, err := zString(obj, "username", true)
	if err != nil {
		return nil, err
	}
	usernameVal := strings.TrimSpace(raw)
	if err := checkStringRange(usernameVal, "username", 1, 32, "", ""); err != nil {
		return nil, err
	}
	captcha, err := parseCaptchaFields(obj)
	if err != nil {
		return nil, err
	}
	return &passwordlessRequestInput{Username: usernameVal, Captcha: captcha}, nil
}

func parsePasswordlessStatus(c *gin.Context) (string, string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", err
	}
	raw, _, err := zString(obj, "username", true)
	if err != nil {
		return "", "", err
	}
	usernameVal := strings.TrimSpace(raw)
	if err := checkStringRange(usernameVal, "username", 1, 32, "", ""); err != nil {
		return "", "", err
	}
	requestID, _, err := zString(obj, "requestId", true)
	if err != nil {
		return "", "", err
	}
	if err := checkStringRegex(requestID, "requestId", passwordlessRequestIDPattern, "/^[A-Za-z0-9_-]{22}$/", ""); err != nil {
		return "", "", err
	}
	return usernameVal, requestID, nil
}

func parsePasswordlessApprove(c *gin.Context) (string, string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", err
	}
	requestID, _, err := zString(obj, "requestId", true)
	if err != nil {
		return "", "", err
	}
	if err := checkStringRegex(requestID, "requestId", passwordlessRequestIDPattern, "/^[A-Za-z0-9_-]{22}$/", ""); err != nil {
		return "", "", err
	}
	number, _, err := zString(obj, "number", true)
	if err != nil {
		return "", "", err
	}
	if err := checkStringRegex(number, "number", twoDigitsPattern, `/^\d{2}$/`, ""); err != nil {
		return "", "", err
	}
	return requestID, number, nil
}

func parsePasswordlessDeny(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	requestID, _, err := zString(obj, "requestId", true)
	if err != nil {
		return "", err
	}
	if err := checkStringRegex(requestID, "requestId", passwordlessRequestIDPattern, "/^[A-Za-z0-9_-]{22}$/", ""); err != nil {
		return "", err
	}
	return requestID, nil
}

type profileInput struct {
	Username         *string
	DisplayName      *string
	Stealth          *bool
	AllowRemoteLogin *bool
}

func parseProfileInput(c *gin.Context) (*profileInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &profileInput{}
	hasAny := false

	usernameRaw, hasUsername, err := zString(obj, "username", false)
	if err != nil {
		return nil, err
	}
	if hasUsername {
		hasAny = true
		usernameVal := strings.TrimSpace(usernameRaw)
		if err := checkStringRange(usernameVal, "username", 2, 32, "", ""); err != nil {
			return nil, err
		}
		if err := checkStringRegex(usernameVal, "username", username.Pattern, "", username.Rule); err != nil {
			return nil, err
		}
		out.Username = &usernameVal
	}

	displayRaw, hasDisplay, err := zString(obj, "displayName", false)
	if err != nil {
		return nil, err
	}
	if hasDisplay {
		hasAny = true
		displayVal := strings.TrimSpace(displayRaw)
		if err := checkStringRange(displayVal, "displayName", 1, 32, "", ""); err != nil {
			return nil, err
		}
		out.DisplayName = &displayVal
	}

	stealth, hasStealth, err := zBool(obj, "stealth")
	if err != nil {
		return nil, err
	}
	if hasStealth {
		hasAny = true
		out.Stealth = &stealth
	}

	allowRemote, hasAllowRemote, err := zBool(obj, "allowRemoteLogin")
	if err != nil {
		return nil, err
	}
	if hasAllowRemote {
		hasAny = true
		out.AllowRemoteLogin = &allowRemote
	}

	if !hasAny {
		return nil, fieldError("", "至少提供一个字段")
	}
	return out, nil
}

type passwordInput struct {
	CurrentPassword string
	NewPassword     string
}

func parsePasswordInput(c *gin.Context) (*passwordInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	current, _, err := zString(obj, "currentPassword", true)
	if err != nil {
		return nil, err
	}
	if err := checkStringRange(current, "currentPassword", 1, 128, "", ""); err != nil {
		return nil, err
	}
	newPassword, _, err := zString(obj, "newPassword", true)
	if err != nil {
		return nil, err
	}
	if err := checkStringRange(newPassword, "newPassword", 6, 128, "", ""); err != nil {
		return nil, err
	}
	return &passwordInput{CurrentPassword: current, NewPassword: newPassword}, nil
}

type deleteAccountInput struct {
	Password string
	Code     *string
}

func parseDeleteAccountInput(c *gin.Context) (*deleteAccountInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	passwordVal, _, err := zString(obj, "password", true)
	if err != nil {
		return nil, err
	}
	if err := checkStringRange(passwordVal, "password", 1, 128, "", ""); err != nil {
		return nil, err
	}
	var code *string
	codeVal, hasCode, err := zString(obj, "code", false)
	if err != nil {
		return nil, err
	}
	if hasCode {
		if err := checkStringRegex(codeVal, "code", sixDigitsPattern, `/^\d{6}$/`, ""); err != nil {
			return nil, err
		}
		code = &codeVal
	}
	return &deleteAccountInput{Password: passwordVal, Code: code}, nil
}

func parseTwoFactorPassword(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	passwordVal, _, err := zString(obj, "password", true)
	if err != nil {
		return "", err
	}
	if err := checkStringRange(passwordVal, "password", 1, 128, "", ""); err != nil {
		return "", err
	}
	return passwordVal, nil
}

func parseTwoFactorPasswordAndCode(c *gin.Context) (string, string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", err
	}
	passwordVal, _, err := zString(obj, "password", true)
	if err != nil {
		return "", "", err
	}
	if err := checkStringRange(passwordVal, "password", 1, 128, "", ""); err != nil {
		return "", "", err
	}
	codeRaw, _, err := zString(obj, "code", true)
	if err != nil {
		return "", "", err
	}
	codeVal := strings.TrimSpace(codeRaw)
	if err := checkStringRange(codeVal, "code", 6, 32, "请输入两步验证码或恢复码", "验证码或恢复码过长"); err != nil {
		return "", "", err
	}
	return passwordVal, codeVal, nil
}

func parseTwoFactorCode(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	code, _, err := zString(obj, "code", true)
	if err != nil {
		return "", err
	}
	if err := checkStringRegex(code, "code", sixDigitsPattern, `/^\d{6}$/`, "请输入 6 位验证码"); err != nil {
		return "", err
	}
	return code, nil
}

func parseSessionIDs(c *gin.Context, bulkLimit int) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	v, present := obj["ids"]
	if !present {
		return nil, invalidTypeError("ids", "数组", nil, false)
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, invalidTypeError("ids", "数组", v, true)
	}
	if len(arr) < 1 {
		return nil, fieldError("ids", "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("ids.%d", i)
		s, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(field, "string", item, true)
		}
		if err := checkStringRange(s, field, 1, 0, "", ""); err != nil {
			return nil, err
		}
		ids = append(ids, s)
	}
	if bulkLimit <= 0 {
		bulkLimit = batch.DefaultBulkLimit
	}
	if len(ids) > bulkLimit {
		return nil, fieldError("ids", fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return ids, nil
}

type settingsInput struct {
	AllowRegister *bool
}

func parseSettingsInput(c *gin.Context) (*settingsInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &settingsInput{}
	allow, hasAllow, err := zBool(obj, "allowRegister")
	if err != nil {
		return nil, err
	}
	if hasAllow {
		out.AllowRegister = &allow
	}
	return out, nil
}

func parseAvatarOriginalQuery(c *gin.Context) (bool, error) {
	values, ok := c.Request.URL.Query()["original"]
	if !ok || len(values) == 0 {
		return false, nil
	}
	if len(values) == 1 && (values[0] == "1" || values[0] == "true") {
		return true, nil
	}
	return false, fieldError("original", `无效选项：期望以下之一 "1"|"true"`)
}

// truncateString 对齐 JS String.prototype.slice(0, max) 的 UTF-16 码元截断。
func truncateString(value string, max int) string {
	if max <= 0 {
		return ""
	}
	units := utf16.Encode([]rune(value))
	if len(units) <= max {
		return value
	}
	return string(utf16.Decode(units[:max]))
}
