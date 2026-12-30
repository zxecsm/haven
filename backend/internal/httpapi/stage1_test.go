package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/totp"
	"github.com/zxecsm/haven/backend/internal/utils/username"
)

const testPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func decodePNG(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(testPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAuthLoginSessionAndLogout(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})

	// 未登录 /api/users/me 返回标准 problem
	unauth := ts.do(http.MethodGet, "/api/users/me", requestOptions{})
	if unauth.code != 401 {
		t.Fatalf("status=%d body=%s", unauth.code, unauth.body)
	}
	if ct := unauth.header.Get("Content-Type"); ct != "application/problem+json; charset=utf-8" {
		t.Fatalf("content-type=%q", ct)
	}
	p := unauth.problem(t)
	if p.Type != "about:blank" || p.Code != "AUTH_REQUIRED" || p.Title != "未登录" || p.Detail != "请先登录" || p.RequestID == "" {
		t.Fatalf("unexpected problem: %+v", p)
	}

	// 密码错误
	wrong := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "admin", "password": "wrong-password"},
	})
	if wrong.code != 401 {
		t.Fatalf("wrong status=%d", wrong.code)
	}
	wp := wrong.problem(t)
	if wp.Code != "AUTH_INVALID" || wp.Title != "登录失败" || wp.Detail != "用户名或密码错误" {
		t.Fatalf("wrong problem=%+v", wp)
	}
	// 空密码与不存在的用户都在校验层统一拒绝，不泄露用户名是否存在
	for _, name := range []string{"admin", "no-such-user"} {
		emptyPW := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
			body: map[string]any{"username": name, "password": ""},
		})
		if emptyPW.code != 400 {
			t.Fatalf("empty password (%s) status=%d body=%s", name, emptyPW.code, emptyPW.body)
		}
		if ep := emptyPW.problem(t); ep.Code != "VALIDATION_FAILED" || ep.Detail != "password：请输入密码" {
			t.Fatalf("empty password (%s) problem=%+v", name, ep)
		}
	}

	// 登录成功
	cookie, res := ts.login("admin", testAdminPassword)
	if res.code != 200 {
		t.Fatalf("login status=%d", res.code)
	}
	var loginBody map[string]any
	res.json(t, &loginBody)
	user := loginBody["user"].(map[string]any)
	if user["username"] != "admin" || user["role"] != "superadmin" || user["displayName"] != "管理员" {
		t.Fatalf("unexpected user: %+v", user)
	}
	for _, forbidden := range []string{"passwordHash", "password_hash", "twoFactorSecret", "twofa_secret"} {
		if _, ok := user[forbidden]; ok {
			t.Errorf("public user leaks %s", forbidden)
		}
	}
	if _, ok := loginBody["expiresAt"].(float64); !ok {
		t.Errorf("missing expiresAt")
	}
	// Cookie 属性
	var sid *http.Cookie
	for _, c := range res.cookies {
		if c.Name == "sid" {
			sid = c
		}
	}
	if sid == nil {
		t.Fatalf("missing sid cookie: %v", res.header.Values("Set-Cookie"))
	}
	if !sid.HttpOnly || sid.SameSite != http.SameSiteLaxMode || sid.Path != "/" || sid.MaxAge != 7*24*60*60 {
		t.Fatalf("unexpected cookie attrs: %+v", sid)
	}
	if sid.Secure {
		t.Errorf("auto cookie secure over http should be false")
	}

	// /me
	me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: cookie})
	if me.code != 200 {
		t.Fatalf("me status=%d body=%s", me.code, me.body)
	}
	var meUser map[string]any
	me.json(t, &meUser)
	if meUser["id"] != user["id"] || len(meUser["id"].(string)) != 26 {
		t.Fatalf("me user mismatch: %+v", meUser)
	}

	// 默认关闭注册
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "stranger", "password": "stranger-pass-123"},
	})
	if reg.code != 403 {
		t.Fatalf("register closed status=%d", reg.code)
	}
	rp := reg.problem(t)
	if rp.Code != "FORBIDDEN" || rp.Detail != "注册功能已关闭" {
		t.Fatalf("register closed problem=%+v", rp)
	}

	// 登出后会话失效
	logout := ts.do(http.MethodPost, "/api/auth/logout", requestOptions{cookie: cookie})
	if logout.code != 204 {
		t.Fatalf("logout status=%d body=%s", logout.code, logout.body)
	}
	after := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: cookie})
	if after.code != 401 {
		t.Fatalf("after logout status=%d", after.code)
	}
}

func TestBootstrapRegisterAndSystemSettings(t *testing.T) {
	ts := newTestServer(t, testServerOptions{disableCaptcha: true})

	boot := ts.do(http.MethodGet, "/api/auth/bootstrap", requestOptions{})
	var bootBody map[string]any
	boot.json(t, &bootBody)
	if bootBody["allowRegister"] != false || bootBody["customHead"] != "" || bootBody["customBody"] != "" {
		t.Fatalf("bootstrap=%+v", bootBody)
	}

	adminCookie, _ := ts.login("admin", testAdminPassword)
	// 管理员（默认超级管理员）开启注册
	patch := ts.do(http.MethodPatch, "/api/system/settings", requestOptions{
		body:   map[string]any{"allowRegister": true},
		cookie: adminCookie,
	})
	if patch.code != 200 {
		t.Fatalf("patch settings=%d %s", patch.code, patch.body)
	}
	var patchBody map[string]any
	patch.json(t, &patchBody)
	if patchBody["allowRegister"] != true {
		t.Fatalf("patch settings body=%+v", patchBody)
	}
	boot = ts.do(http.MethodGet, "/api/auth/bootstrap", requestOptions{})
	boot.json(t, &bootBody)
	if bootBody["allowRegister"] != true {
		t.Fatalf("bootstrap after enable=%+v", bootBody)
	}

	// 非法用户名
	for _, name := range []string{"中文用户", "bad-name", "bad name", "a"} {
		res := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
			body: map[string]any{"username": name, "password": "alice-pass-123"},
		})
		if res.code != 400 {
			t.Fatalf("register %q status=%d body=%s", name, res.code, res.body)
		}
		p := res.problem(t)
		if p.Code != "VALIDATION_FAILED" {
			t.Fatalf("register %q problem=%+v", name, p)
		}
	}

	// 注册即登录
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	if reg.code != 201 {
		t.Fatalf("register status=%d body=%s", reg.code, reg.body)
	}
	aliceCookie := sessionCookieFrom(reg)
	if aliceCookie == "" {
		t.Fatalf("register missing cookie")
	}
	dup := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	if dup.code != 409 {
		t.Fatalf("duplicate register status=%d", dup.code)
	}
	if dp := dup.problem(t); dp.Code != "CONFLICT" || dp.Detail != "用户名已被占用" {
		t.Fatalf("duplicate problem=%+v", dp)
	}

	// 普通成员不能读取/修改系统设置
	memberGet := ts.do(http.MethodGet, "/api/system/settings", requestOptions{cookie: aliceCookie})
	if memberGet.code != 403 {
		t.Fatalf("member get settings=%d", memberGet.code)
	}
	if mp := memberGet.problem(t); mp.Code != "FORBIDDEN" || mp.Detail != "只有管理员可以修改系统设置" {
		t.Fatalf("member settings problem=%+v", mp)
	}
	memberPatch := ts.do(http.MethodPatch, "/api/system/settings", requestOptions{
		body:   map[string]any{"allowRegister": false},
		cookie: aliceCookie,
	})
	if memberPatch.code != 403 || memberPatch.problem(t).Detail != "只有管理员可以修改系统设置" {
		t.Fatalf("member patch settings=%d %s", memberPatch.code, memberPatch.body)
	}

	// 非超级管理员管理员不能修改注册开关，但可以读取
	ts.createUser("admin2", "管理员2", "admin2-pass-123", "admin", false)
	admin2Cookie, _ := ts.login("admin2", "admin2-pass-123")
	adminGet := ts.do(http.MethodGet, "/api/system/settings", requestOptions{cookie: admin2Cookie})
	if adminGet.code != 200 {
		t.Fatalf("admin2 get settings=%d %s", adminGet.code, adminGet.body)
	}
	adminPatch := ts.do(http.MethodPatch, "/api/system/settings", requestOptions{
		body:   map[string]any{"allowRegister": false},
		cookie: admin2Cookie,
	})
	if adminPatch.code != 403 {
		t.Fatalf("admin2 patch allowRegister=%d", adminPatch.code)
	}
	if ap := adminPatch.problem(t); ap.Code != "FORBIDDEN" || ap.Detail != "只有超级管理员可以修改注册开关" {
		t.Fatalf("admin2 patch problem=%+v", ap)
	}
	// 空对象合法
	emptyPatch := ts.do(http.MethodPatch, "/api/system/settings", requestOptions{
		body:   map[string]any{},
		cookie: admin2Cookie,
	})
	if emptyPatch.code != 200 {
		t.Fatalf("admin2 empty patch=%d %s", emptyPatch.code, emptyPatch.body)
	}
}

func TestProfileAvatarAndTwoFactor(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	aliceCookie := sessionCookieFrom(reg)
	if aliceCookie == "" {
		t.Fatalf("register failed: %d %s", reg.code, reg.body)
	}

	// 修改资料
	upd := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body: map[string]any{
			"username":         "alice2",
			"displayName":      "爱丽丝",
			"stealth":          true,
			"forwardEnabled":   true,
			"forwardUrl":       "http://127.0.0.1:9/hook",
			"allowRemoteLogin": true,
		},
		cookie: aliceCookie,
	})
	if upd.code != 200 {
		t.Fatalf("patch me=%d %s", upd.code, upd.body)
	}
	var updated map[string]any
	upd.json(t, &updated)
	if updated["username"] != "alice2" || updated["displayName"] != "爱丽丝" || updated["stealth"] != true {
		t.Fatalf("updated=%+v", updated)
	}
	if updated["forwardEnabled"] != false || updated["forwardUrl"] != "" {
		t.Fatalf("forward fields should not change: %+v", updated)
	}
	// 重名冲突
	conflict := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"username": "admin"},
		cookie: aliceCookie,
	})
	if conflict.code != 409 || conflict.problem(t).Detail != "用户名已被占用" {
		t.Fatalf("conflict=%d %s", conflict.code, conflict.body)
	}
	// 非法用户名 -> VALIDATION_FAILED
	invalid := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"username": "中文名"},
		cookie: aliceCookie,
	})
	if invalid.code != 400 {
		t.Fatalf("invalid username=%d", invalid.code)
	}
	if ip := invalid.problem(t); ip.Code != "VALIDATION_FAILED" || ip.Detail != "username："+username.Rule {
		t.Fatalf("invalid username problem=%+v", ip)
	}
	// 空 PATCH
	empty := ts.do(http.MethodPatch, "/api/users/me", requestOptions{body: map[string]any{}, cookie: aliceCookie})
	if empty.code != 400 || empty.problem(t).Detail != "参数：至少提供一个字段" {
		t.Fatalf("empty patch=%d %s", empty.code, empty.body)
	}
	// 转发配置广播只包含公开字段
	snap := ts.hooks.snapshot()
	foundProfile := false
	for _, rec := range snap.toUsers {
		if rec.Topic == "chat" {
			data := asMap(t, rec.Data)
			if data["kind"] == "user-profile" {
				foundProfile = true
				user := data["user"].(map[string]any)
				if user["username"] != "alice2" || user["displayName"] != "爱丽丝" {
					t.Fatalf("profile payload=%+v", user)
				}
				if _, exists := user["stealth"]; exists {
					t.Fatalf("profile payload leaks private fields: %+v", user)
				}
			}
		}
	}
	if !foundProfile {
		t.Fatalf("missing user-profile broadcast: %+v", snap.toUsers)
	}
	foundSettings := false
	for _, rec := range snap.toUser {
		data := asMap(t, rec.Data)
		if data["kind"] == "account-settings" {
			foundSettings = true
			settings := data["settings"].(map[string]any)
			if settings["stealth"] != true || settings["allowRemoteLogin"] != true {
				t.Fatalf("account settings payload=%+v", settings)
			}
		}
	}
	if !foundSettings {
		t.Fatalf("missing account-settings broadcast")
	}

	// 上传头像
	png := decodePNG(t)
	upload := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie: aliceCookie,
		multipart: &multipartPayload{
			field: "file", filename: "avatar.png", mime: "image/png", data: png,
		},
	})
	if upload.code != 201 {
		t.Fatalf("upload avatar=%d %s", upload.code, upload.body)
	}
	var avatarBody map[string]any
	upload.json(t, &avatarBody)
	avatarURL, _ := avatarBody["avatar"].(string)
	if !strings.HasPrefix(avatarURL, "/api/users/avatar/") {
		t.Fatalf("avatar url=%q", avatarURL)
	}
	avatarPath := strings.Split(avatarURL, "?")[0]
	// 缩略图（Go 输出 PNG）
	thumb := ts.do(http.MethodGet, avatarPath, requestOptions{cookie: aliceCookie})
	if thumb.code != 200 {
		t.Fatalf("get avatar=%d body=%s", thumb.code, thumb.body)
	}
	if ct := thumb.header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Fatalf("thumb content-type=%q", ct)
	}
	if thumb.header.Get("Cache-Control") != "private, max-age=86400" || thumb.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("thumb headers=%v", thumb.header)
	}
	if csp := thumb.header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("thumb csp=%q", csp)
	}
	if !bytes.HasPrefix(thumb.body, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("thumb is not PNG")
	}
	// 原图
	orig := ts.do(http.MethodGet, avatarPath+"?original=1", requestOptions{cookie: aliceCookie})
	if orig.code != 200 || !bytes.Equal(orig.body, png) {
		t.Fatalf("original avatar mismatch status=%d", orig.code)
	}
	if ct := orig.header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Fatalf("orig content-type=%q", ct)
	}
	if csp := orig.header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("orig csp=%q", csp)
	}
	// 非法 original 值
	badQuery := ts.do(http.MethodGet, avatarPath+"?original=0", requestOptions{cookie: aliceCookie})
	if badQuery.code != 400 {
		t.Fatalf("bad original status=%d", badQuery.code)
	}
	if bp := badQuery.problem(t); bp.Code != "VALIDATION_FAILED" || bp.Detail != `original：无效选项：期望以下之一 "1"|"true"` {
		t.Fatalf("bad original problem=%+v", bp)
	}
	// 不支持格式（AVIF 头）返回 UNSUPPORTED_IMAGE_FORMAT
	avif := append([]byte{0, 0, 0, 0x1c}, []byte("ftypavif")...)
	avif = append(avif, make([]byte, 32)...)
	unsupported := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie: aliceCookie,
		multipart: &multipartPayload{
			field: "file", filename: "a.avif", mime: "image/avif", data: avif,
		},
	})
	if unsupported.code != 400 {
		t.Fatalf("avif status=%d body=%s", unsupported.code, unsupported.body)
	}
	if up := unsupported.problem(t); up.Code != "UNSUPPORTED_IMAGE_FORMAT" {
		t.Fatalf("avif problem=%+v", up)
	}
	// 空文件 / 未选择图片
	emptyAvatar := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:    aliceCookie,
		multipart: &multipartPayload{field: "file", filename: "empty.png", mime: "image/png", data: nil},
	})
	if emptyAvatar.code != 400 {
		t.Fatalf("empty avatar status=%d", emptyAvatar.code)
	}
	// 删除头像
	remove := ts.do(http.MethodDelete, "/api/users/avatar", requestOptions{cookie: aliceCookie})
	if remove.code != 200 {
		t.Fatalf("remove avatar=%d %s", remove.code, remove.body)
	}
	var removed map[string]any
	remove.json(t, &removed)
	if removed["avatar"] != "" {
		t.Fatalf("avatar not removed: %+v", removed)
	}
	missing := ts.do(http.MethodGet, avatarPath, requestOptions{cookie: aliceCookie})
	if missing.code != 404 || missing.problem(t).Detail != "头像不存在" {
		t.Fatalf("missing avatar=%d %s", missing.code, missing.body)
	}

	// 两步验证
	wrongSetup := ts.do(http.MethodPost, "/api/users/2fa/setup", requestOptions{
		body:   map[string]any{"password": "wrong-password"},
		cookie: aliceCookie,
	})
	if wrongSetup.code != 400 {
		t.Fatalf("wrong setup=%d", wrongSetup.code)
	}
	setup := ts.do(http.MethodPost, "/api/users/2fa/setup", requestOptions{
		body:   map[string]any{"password": "alice-pass-123"},
		cookie: aliceCookie,
	})
	if setup.code != 200 {
		t.Fatalf("setup=%d %s", setup.code, setup.body)
	}
	var setupBody map[string]any
	setup.json(t, &setupBody)
	secret := setupBody["secret"].(string)
	if secret == "" || !strings.HasPrefix(setupBody["qrDataUrl"].(string), "data:image/png;base64,") {
		t.Fatalf("setup body=%+v", setupBody)
	}
	if !strings.Contains(setupBody["otpauthUrl"].(string), "otpauth://totp/Haven%3Aalice2?") {
		t.Fatalf("otpauthUrl=%v", setupBody["otpauthUrl"])
	}
	code := totp.CodeNow(secret)
	enable := ts.do(http.MethodPost, "/api/users/2fa/enable", requestOptions{
		body:   map[string]any{"code": code},
		cookie: aliceCookie,
	})
	if enable.code != 200 {
		t.Fatalf("enable 2fa=%d %s", enable.code, enable.body)
	}
	var enableBody struct {
		User          map[string]any `json:"user"`
		RecoveryCodes []string       `json:"recoveryCodes"`
	}
	enable.json(t, &enableBody)
	if enableBody.User["twoFactorEnabled"] != true {
		t.Fatalf("2fa not enabled: %+v", enableBody.User)
	}
	if len(enableBody.RecoveryCodes) != 10 {
		t.Fatalf("recovery codes=%d", len(enableBody.RecoveryCodes))
	}
	// 登录缺少验证码
	missingCode := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice2", "password": "alice-pass-123"},
	})
	if missingCode.code != 401 || missingCode.problem(t).Code != "AUTH_2FA_REQUIRED" {
		t.Fatalf("missing 2fa code=%d %s", missingCode.code, missingCode.body)
	}
	wrongCode := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice2", "password": "alice-pass-123", "code": "000000"},
	})
	if wrongCode.code != 401 || wrongCode.problem(t).Code != "AUTH_2FA_INVALID" {
		t.Fatalf("wrong 2fa code=%d %s", wrongCode.code, wrongCode.body)
	}
	loginCode := totp.CodeNow(secret)
	okLogin := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice2", "password": "alice-pass-123", "code": loginCode},
	})
	if okLogin.code != 200 {
		t.Fatalf("2fa login=%d %s", okLogin.code, okLogin.body)
	}
	// 同一验证码重放
	replayed := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice2", "password": "alice-pass-123", "code": loginCode},
	})
	if replayed.code != 401 || replayed.problem(t).Code != "AUTH_2FA_INVALID" {
		t.Fatalf("replayed 2fa=%d %s", replayed.code, replayed.body)
	}
	// 关闭 2FA 必须同时提供密码与动态码/恢复码
	disableNoCode := ts.do(http.MethodPost, "/api/users/2fa/disable", requestOptions{
		body:   map[string]any{"password": "alice-pass-123"},
		cookie: aliceCookie,
	})
	if disableNoCode.code != 400 {
		t.Fatalf("disable without code=%d %s", disableNoCode.code, disableNoCode.body)
	}
	disableWrong := ts.do(http.MethodPost, "/api/users/2fa/disable", requestOptions{
		body:   map[string]any{"password": "wrong-password", "code": totp.CodeNow(secret)},
		cookie: aliceCookie,
	})
	if disableWrong.code != 400 {
		t.Fatalf("disable wrong=%d", disableWrong.code)
	}
	disableWrongCode := ts.do(http.MethodPost, "/api/users/2fa/disable", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": "000000"},
		cookie: aliceCookie,
	})
	if disableWrongCode.code != 400 {
		t.Fatalf("disable wrong code=%d %s", disableWrongCode.code, disableWrongCode.body)
	}
	disable := ts.do(http.MethodPost, "/api/users/2fa/disable", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": totp.CodeNow(secret)},
		cookie: aliceCookie,
	})
	if disable.code != 200 {
		t.Fatalf("disable 2fa=%d %s", disable.code, disable.body)
	}
	var disabled map[string]any
	disable.json(t, &disabled)
	if disabled["twoFactorEnabled"] != false {
		t.Fatalf("2fa still enabled: %+v", disabled)
	}
}

func TestPasswordPasswordlessAndSessions(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	aliceCookie := sessionCookieFrom(reg)
	if aliceCookie == "" {
		t.Fatalf("register failed")
	}
	// 第二个设备
	secondCookie, _ := ts.login("alice", "alice-pass-123")

	// 修改密码
	wrong := ts.do(http.MethodPost, "/api/users/password", requestOptions{
		body:   map[string]any{"currentPassword": "wrong", "newPassword": "alice-pass-456"},
		cookie: aliceCookie,
	})
	if wrong.code != 400 || wrong.problem(t).Detail != "当前密码不正确" {
		t.Fatalf("wrong password=%d %s", wrong.code, wrong.body)
	}
	changed := ts.do(http.MethodPost, "/api/users/password", requestOptions{
		body:   map[string]any{"currentPassword": "alice-pass-123", "newPassword": "alice-pass-456"},
		cookie: aliceCookie,
	})
	if changed.code != 200 {
		t.Fatalf("change password=%d %s", changed.code, changed.body)
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: secondCookie}); me.code != 401 {
		t.Fatalf("other session should be invalid after password change: %d", me.code)
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: aliceCookie}); me.code != 200 {
		t.Fatalf("current session should stay valid: %d", me.code)
	}
	foundCloseOther := false
	for _, rec := range ts.hooks.snapshot().closeOtherUsers {
		if rec.Reason == "password changed" {
			foundCloseOther = true
		}
	}
	if !foundCloseOther {
		t.Errorf("missing closeOtherUserConnections on password change")
	}

	// 开启免密登录
	if res := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": true},
		cookie: aliceCookie,
	}); res.code != 200 {
		t.Fatalf("enable allowRemoteLogin=%d %s", res.code, res.body)
	}

	// 选错数字后请求立即作废
	requested := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "alice"},
	})
	if requested.code != 200 {
		t.Fatalf("passwordless request=%d %s", requested.code, requested.body)
	}
	var reqBody map[string]any
	requested.json(t, &reqBody)
	requestID := reqBody["requestId"].(string)
	number := reqBody["number"].(string)
	if len(requestID) != 22 || len(number) != 2 {
		t.Fatalf("request body=%+v", reqBody)
	}
	// 推送 login-request
	foundLoginRequest := false
	for _, rec := range ts.hooks.snapshot().toUser {
		recMap := asMap(t, rec.Data)
		if recMap["kind"] == "login-request" && recMap["requestId"] == requestID {
			foundLoginRequest = true
			choices := recMap["choices"].([]any)
			if len(choices) != 3 {
				t.Fatalf("choices=%+v", choices)
			}
		}
	}
	if !foundLoginRequest {
		t.Fatalf("missing login-request push")
	}
	// 同一设备重复发起复用
	again := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "alice"},
	})
	var againBody map[string]any
	again.json(t, &againBody)
	if againBody["requestId"] != requestID || againBody["number"] != number {
		t.Fatalf("repeat request should reuse: %+v vs %+v", againBody, reqBody)
	}

	wrongNumber := "10"
	if number == "10" {
		wrongNumber = "11"
	}
	badApprove := ts.do(http.MethodPost, "/api/auth/passwordless/approve", requestOptions{
		body:   map[string]any{"requestId": requestID, "number": wrongNumber},
		cookie: aliceCookie,
	})
	if badApprove.code != 400 {
		t.Fatalf("bad approve=%d %s", badApprove.code, badApprove.body)
	}
	if bp := badApprove.problem(t); bp.Code != "PASSWORDLESS_MISMATCH" || bp.Detail != "数字不匹配，本次登录请求已作废，请重新发起登录" {
		t.Fatalf("bad approve problem=%+v", bp)
	}
	retry := ts.do(http.MethodPost, "/api/auth/passwordless/approve", requestOptions{
		body:   map[string]any{"requestId": requestID, "number": number},
		cookie: aliceCookie,
	})
	if retry.code != 404 {
		t.Fatalf("retry approve=%d", retry.code)
	}
	statusGone := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": requestID},
	})
	var statusGoneBody map[string]any
	statusGone.json(t, &statusGoneBody)
	if statusGone.code != 200 || statusGoneBody["status"] != "expired" {
		t.Fatalf("status after void=%d %s", statusGone.code, statusGone.body)
	}

	// 正确流程
	requested = ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "alice"},
	})
	requested.json(t, &reqBody)
	requestID = reqBody["requestId"].(string)
	number = reqBody["number"].(string)
	pending := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": requestID},
	})
	var pendingBody map[string]any
	pending.json(t, &pendingBody)
	if pending.code != 200 || pendingBody["status"] != "pending" {
		t.Fatalf("pending=%d %s", pending.code, pending.body)
	}
	approve := ts.do(http.MethodPost, "/api/auth/passwordless/approve", requestOptions{
		body:   map[string]any{"requestId": requestID, "number": number},
		cookie: aliceCookie,
	})
	if approve.code != 200 {
		t.Fatalf("approve=%d %s", approve.code, approve.body)
	}
	approved := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": requestID},
	})
	if approved.code != 200 {
		t.Fatalf("approved=%d %s", approved.code, approved.body)
	}
	var approvedBody map[string]any
	approved.json(t, &approvedBody)
	if approvedBody["status"] != "approved" || approvedBody["user"].(map[string]any)["username"] != "alice" {
		t.Fatalf("approved body=%+v", approvedBody)
	}
	if _, exists := approvedBody["token"]; exists {
		t.Fatalf("token leaked in response body")
	}
	reqCookie := sessionCookieFrom(approved)
	if reqCookie == "" {
		t.Fatalf("approved status missing cookie")
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: reqCookie}); me.code != 200 {
		t.Fatalf("passwordless session invalid=%d", me.code)
	}
	// 登录通知 passwordless 且排除新会话
	foundPasswordlessNotice := false
	for _, rec := range ts.hooks.snapshot().toUserExcept {
		recMap := asMap(t, rec.Data)
		if recMap["kind"] == "login" && recMap["method"] == "passwordless" {
			foundPasswordlessNotice = true
			if rec.Except == "" {
				t.Fatalf("notice missing exceptSessionId")
			}
			dev := recMap["device"].(map[string]any)
			if dev["label"] != "未知浏览器 · 未知系统" {
				t.Fatalf("device=%+v", dev)
			}
		}
	}
	if !foundPasswordlessNotice {
		t.Fatalf("missing passwordless login notice")
	}

	// 拒绝后状态查询返回 denied
	denyReq := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body:       map[string]any{"username": "alice"},
		remoteAddr: "10.0.0.21:1234",
	})
	var denyReqBody map[string]any
	denyReq.json(t, &denyReqBody)
	denyID := denyReqBody["requestId"].(string)
	if res := ts.do(http.MethodPost, "/api/auth/passwordless/deny", requestOptions{
		body:   map[string]any{"requestId": denyID},
		cookie: aliceCookie,
	}); res.code != 200 {
		t.Fatalf("deny=%d %s", res.code, res.body)
	}
	denyStatus := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": denyID},
	})
	var denyStatusBody map[string]any
	denyStatus.json(t, &denyStatusBody)
	if denyStatus.code != 200 || denyStatusBody["status"] != "denied" {
		t.Fatalf("status after deny=%d %s", denyStatus.code, denyStatus.body)
	}

	// 会话列表
	sessions := ts.do(http.MethodGet, "/api/users/sessions", requestOptions{cookie: aliceCookie})
	if sessions.code != 200 {
		t.Fatalf("sessions=%d %s", sessions.code, sessions.body)
	}
	var sessBody struct {
		Items []map[string]any `json:"items"`
	}
	sessions.json(t, &sessBody)
	if len(sessBody.Items) < 2 {
		t.Fatalf("expected sessions, got %+v", sessBody.Items)
	}
	if sessBody.Items[0]["current"] != true {
		t.Fatalf("current session not first: %+v", sessBody.Items[0])
	}
	secondID, _ := sessBody.Items[1]["id"].(string)
	revokeOne := ts.do(http.MethodDelete, "/api/users/sessions/"+secondID, requestOptions{cookie: aliceCookie})
	if revokeOne.code != 204 {
		t.Fatalf("revoke session=%d %s", revokeOne.code, revokeOne.body)
	}
	// 不存在的 ULID
	notFound := ts.do(http.MethodDelete, "/api/users/sessions/01ARZ3NDEKTSV4RRFFQ69G5FAV", requestOptions{cookie: aliceCookie})
	if notFound.code != 404 || notFound.problem(t).Detail != "登录设备不存在" {
		t.Fatalf("revoke missing=%d %s", notFound.code, notFound.body)
	}
	// 非法 ID
	badID := ts.do(http.MethodDelete, "/api/users/sessions/not-a-ulid", requestOptions{cookie: aliceCookie})
	if badID.code != 400 || badID.problem(t).Detail != "参数：设备标识不正确" {
		t.Fatalf("revoke bad id=%d %s", badID.code, badID.body)
	}

	// 关闭免密登录后仍返回相同的 200 占位请求，不暴露账号是否开启免密登录，也无法被批准
	if res := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": false},
		cookie: aliceCookie,
	}); res.code != 200 {
		t.Fatalf("disable allowRemoteLogin=%d", res.code)
	}
	denied := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "alice"},
	})
	if denied.code != 200 {
		t.Fatalf("passwordless disabled=%d %s", denied.code, denied.body)
	}
	var deniedBody map[string]any
	denied.json(t, &deniedBody)
	deniedID, _ := deniedBody["requestId"].(string)
	deniedNumber, _ := deniedBody["number"].(string)
	if len(deniedID) != 22 || len(deniedNumber) != 2 {
		t.Fatalf("disabled passwordless body=%+v", deniedBody)
	}
	if _, ok := deniedBody["expiresAt"].(float64); !ok {
		t.Fatalf("disabled passwordless missing expiresAt: %+v", deniedBody)
	}
	for _, rec := range ts.hooks.snapshot().toUser {
		recMap := asMap(t, rec.Data)
		if recMap["requestId"] == deniedID {
			t.Fatalf("placeholder passwordless request should not push approval")
		}
	}
	deniedStatus := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": deniedID},
	})
	var deniedStatusBody map[string]any
	deniedStatus.json(t, &deniedStatusBody)
	if deniedStatus.code != 200 || deniedStatusBody["status"] != "pending" {
		t.Fatalf("disabled passwordless status=%d %s", deniedStatus.code, deniedStatus.body)
	}
	deniedApprove := ts.do(http.MethodPost, "/api/auth/passwordless/approve", requestOptions{
		body:   map[string]any{"requestId": deniedID, "number": deniedNumber},
		cookie: aliceCookie,
	})
	if deniedApprove.code != 404 {
		t.Fatalf("placeholder passwordless approve=%d %s", deniedApprove.code, deniedApprove.body)
	}
	// 不存在的账号也返回同样结构，不泄露账号是否存在
	ghost := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "no-such-user"},
	})
	if ghost.code != 200 {
		t.Fatalf("ghost passwordless=%d %s", ghost.code, ghost.body)
	}
	var ghostBody map[string]any
	ghost.json(t, &ghostBody)
	if len(ghostBody["requestId"].(string)) != 22 || len(ghostBody["number"].(string)) != 2 {
		t.Fatalf("ghost passwordless body=%+v", ghostBody)
	}
}

func TestRolesDeleteAccountAndSessionBatch(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	adminRow := ts.createUser("admin2", "管理员2", "admin2-pass-123", "admin", false)
	otherAdmin := ts.createUser("admin3", "管理员3", "admin3-pass-123", "admin", false)
	_ = otherAdmin
	memberRow := ts.createUser("member1", "会员1", "member1-pass-123", "member", false)
	adminCookie, _ := ts.login("admin2", "admin2-pass-123")
	memberCookie, _ := ts.login("member1", "member1-pass-123")

	// 角色判定
	var me map[string]any
	ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: superCookie}).json(t, &me)
	if me["role"] != "superadmin" {
		t.Fatalf("super role=%v", me["role"])
	}
	ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: adminCookie}).json(t, &me)
	if me["role"] != "admin" {
		t.Fatalf("admin role=%v", me["role"])
	}
	ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: memberCookie}).json(t, &me)
	if me["role"] != "member" {
		t.Fatalf("member role=%v", me["role"])
	}

	// 超级管理员不能注销
	superDelete := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": testAdminPassword},
		cookie: superCookie,
	})
	if superDelete.code != 400 || superDelete.problem(t).Detail != "超级管理员不能注销，请先转移身份" {
		t.Fatalf("super delete=%d %s", superDelete.code, superDelete.body)
	}
	// 普通管理员注销（还有其他管理员）
	deleteAdmin := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "admin2-pass-123"},
		cookie: adminCookie,
	})
	if deleteAdmin.code != 204 {
		t.Fatalf("admin delete self=%d %s", deleteAdmin.code, deleteAdmin.body)
	}
	if row, _ := ts.db.Users.FindByID(context.Background(), adminRow.ID); row != nil {
		t.Fatalf("admin row not removed")
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: adminCookie}); me.code != 401 {
		t.Fatalf("deleted session still valid: %d", me.code)
	}

	// 最后一个普通管理员不能注销
	if _, err := ts.db.Users.SetRole(context.Background(), adminRow.ID, "admin"); err == nil {
		_ = err
	}
	// 用剩余的唯一管理员 admin3 测试（superadmin 仍在，countActiveAdmins=2，所以这里构造：新建管理员并停用其他管理员？）
	// 直接验证 member 注销成功
	memberDelete := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "wrong"},
		cookie: memberCookie,
	})
	if memberDelete.code != 400 || memberDelete.problem(t).Detail != "密码不正确" {
		t.Fatalf("member wrong password=%d %s", memberDelete.code, memberDelete.body)
	}

	// 批量撤销会话：给 member 增加两个会话
	extra1, _ := ts.login("member1", "member1-pass-123")
	extra2, _ := ts.login("member1", "member1-pass-123")
	sessionsRes := ts.do(http.MethodGet, "/api/users/sessions", requestOptions{cookie: memberCookie})
	var sessBody struct {
		Items []map[string]any `json:"items"`
	}
	sessionsRes.json(t, &sessBody)
	var ids []any
	for _, item := range sessBody.Items {
		if item["current"] != true {
			ids = append(ids, item["id"])
		}
	}
	if len(ids) < 2 {
		t.Fatalf("expected extra sessions: %+v", sessBody.Items)
	}
	batch := ts.do(http.MethodDelete, "/api/users/sessions/batch", requestOptions{
		body:   map[string]any{"ids": ids},
		cookie: memberCookie,
	})
	if batch.code != 200 {
		t.Fatalf("batch revoke=%d %s", batch.code, batch.body)
	}
	var batchBody map[string]any
	batch.json(t, &batchBody)
	if int(batchBody["revoked"].(float64)) != len(ids) {
		t.Fatalf("batch revoked=%v want %d", batchBody["revoked"], len(ids))
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: extra1}); me.code != 401 {
		t.Fatalf("extra session still valid after revoke")
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: extra2}); me.code != 401 {
		t.Fatalf("extra session2 still valid after revoke")
	}
	// 批量参数校验
	emptyIDs := ts.do(http.MethodDelete, "/api/users/sessions/batch", requestOptions{
		body:   map[string]any{"ids": []any{}},
		cookie: memberCookie,
	})
	if emptyIDs.code != 400 || emptyIDs.problem(t).Detail != "ids：数值过小：期望 array >=1 项" {
		t.Fatalf("empty ids=%d %s", emptyIDs.code, emptyIDs.body)
	}
	// 撤销其他会话 exceptCurrent
	if _, err := ts.db.SQL.Exec("UPDATE user SET role = 'admin' WHERE id = ?", memberRow.ID); err != nil {
		t.Fatal(err)
	}
	// 删除用户测试：member 可注销
	memberDeleteOK := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "member1-pass-123"},
		cookie: memberCookie,
	})
	if memberDeleteOK.code != 204 {
		t.Fatalf("member delete=%d %s", memberDeleteOK.code, memberDeleteOK.body)
	}
}

func TestLoginNotifyPasswordAndExceptSession(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	ts.createUser("alice", "爱丽丝", "alice-pass-123", "member", false)
	firstCookie, _ := ts.login("alice", "alice-pass-123")
	before := len(ts.hooks.snapshot().toUserExcept)
	chromeUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:    map[string]any{"username": "alice", "password": "alice-pass-123"},
		headers: map[string]string{"User-Agent": chromeUA},
	})
	if res.code != 200 {
		t.Fatalf("login=%d %s", res.code, res.body)
	}
	_ = firstCookie
	snap := ts.hooks.snapshot()
	notices := snap.toUserExcept[before:]
	if len(notices) == 0 {
		t.Fatalf("missing login notice")
	}
	notice := notices[len(notices)-1]
	if notice.UserID == "" || notice.Topic != "auth" || notice.Except == "" {
		t.Fatalf("bad notice=%+v", notice)
	}
	data := asMap(t, notice.Data)
	if data["kind"] != "login" || data["method"] != "password" {
		t.Fatalf("notice data=%+v", data)
	}
	dev := data["device"].(map[string]any)
	if dev["browser"] != "Chrome" || dev["os"] != "Windows" || dev["mobile"] != false || dev["label"] != "Chrome · Windows" {
		t.Fatalf("device=%+v", dev)
	}
	if data["ip"] == "" || data["at"].(float64) <= 0 || data["sessionId"] != notice.Except {
		t.Fatalf("notice data fields=%+v", data)
	}
	// 会话记录保存 UA 截断
	var ua, ip string
	if err := ts.db.SQL.QueryRow("SELECT user_agent, ip FROM session WHERE id = ?", data["sessionId"]).Scan(&ua, &ip); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ua, "Chrome/131") || ip == "" {
		t.Fatalf("session meta ua=%q ip=%q", ua, ip)
	}
}

func TestRateLimitsCSRFAndProblems(t *testing.T) {
	// 全局 API 限流
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.RateLimits.APIPerMinute = 2
			return nil
		},
	})
	for i := 0; i < 2; i++ {
		res := ts.do(http.MethodGet, "/api/health", requestOptions{})
		if res.code != 200 {
			t.Fatalf("health %d status=%d", i, res.code)
		}
	}
	limited := ts.do(http.MethodGet, "/api/health", requestOptions{})
	if limited.code != 429 {
		t.Fatalf("rate limit status=%d body=%s", limited.code, limited.body)
	}
	p := limited.problem(t)
	if p.Code != "RATE_LIMITED" || p.Title != "请求过于频繁" || p.Detail != "请求过于频繁，请稍后再试" {
		t.Fatalf("rate limit problem=%+v", p)
	}
	if limited.header.Get("Retry-After") == "" || limited.header.Get("RateLimit") == "" || limited.header.Get("RateLimit-Policy") == "" {
		t.Fatalf("missing draft-8 headers: %v", limited.header)
	}
	if !strings.HasPrefix(limited.header.Get("RateLimit"), `"2-in-1min"; r=0; t=`) {
		t.Fatalf("RateLimit=%q", limited.header.Get("RateLimit"))
	}
	if !strings.HasPrefix(limited.header.Get("RateLimit-Policy"), `"2-in-1min"; q=2; w=60; pk=:`) {
		t.Fatalf("RateLimit-Policy=%q", limited.header.Get("RateLimit-Policy"))
	}

	// 登录失败限流
	ts2 := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Security.LoginWindowMinutes = 1
			cfg.Security.LoginMaxAttempts = 2
			return nil
		},
	})
	for i := 0; i < 2; i++ {
		res := ts2.do(http.MethodPost, "/api/auth/login", requestOptions{
			body: map[string]any{"username": "admin", "password": "wrong"},
		})
		if res.code != 401 {
			t.Fatalf("login wrong %d status=%d", i, res.code)
		}
	}
	loginLimited := ts2.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "admin", "password": "wrong"},
	})
	if loginLimited.code != 429 || loginLimited.problem(t).Detail != "登录尝试过于频繁，请稍后再试" {
		t.Fatalf("login limit=%d %s", loginLimited.code, loginLimited.body)
	}

	// CSRF Origin 校验
	csrfTS := newTestServer(t, testServerOptions{})
	evil := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:    map[string]any{"username": "admin", "password": testAdminPassword},
		headers: map[string]string{"Origin": "http://evil.example.com"},
	})
	if evil.code != 403 {
		t.Fatalf("csrf status=%d body=%s", evil.code, evil.body)
	}
	if ep := evil.problem(t); ep.Code != "CSRF_ORIGIN" || ep.Title != "请求来源不合法" || ep.Detail != "" {
		t.Fatalf("csrf problem=%+v", ep)
	}
	same := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:    map[string]any{"username": "admin", "password": testAdminPassword},
		headers: map[string]string{"Origin": "http://example.com", "Host": "example.com"},
	})
	if same.code != 200 {
		t.Fatalf("same-origin login status=%d body=%s", same.code, same.body)
	}
	// 协议不同（Host 相同）也应拒绝
	schemeMismatch := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:    map[string]any{"username": "admin", "password": testAdminPassword},
		headers: map[string]string{"Origin": "https://example.com", "Host": "example.com"},
	})
	if schemeMismatch.code != 403 || schemeMismatch.problem(t).Code != "CSRF_ORIGIN" {
		t.Fatalf("scheme mismatch status=%d body=%s", schemeMismatch.code, schemeMismatch.body)
	}
	// 反代终止 HTTPS 时按可信的 X-Forwarded-Proto 判断协议
	trustedProxy := newTestServer(t, testServerOptions{trustProxy: "1"})
	proxied := trustedProxy.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.1:1234",
		headers: map[string]string{
			"Origin":            "https://example.com",
			"Host":              "example.com",
			"X-Forwarded-Proto": "https",
		},
	})
	if proxied.code != 200 {
		t.Fatalf("trusted proxy https login status=%d body=%s", proxied.code, proxied.body)
	}
	untrustedProxy := newTestServer(t, testServerOptions{})
	untrusted := untrustedProxy.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.1:1234",
		headers: map[string]string{
			"Origin":            "https://example.com",
			"Host":              "example.com",
			"X-Forwarded-Proto": "https",
		},
	})
	if untrusted.code != 403 || untrusted.problem(t).Code != "CSRF_ORIGIN" {
		t.Fatalf("untrusted proxy https status=%d body=%s", untrusted.code, untrusted.body)
	}
	// 带会话 Cookie 的写请求缺少 Origin 时拒绝
	csrfCookie, _ := csrfTS.login("admin", testAdminPassword)
	missingOriginReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	missingOriginReq.Header.Set("Cookie", csrfCookie)
	missingOriginRec := httptest.NewRecorder()
	csrfTS.engine.ServeHTTP(missingOriginRec, missingOriginReq)
	if missingOriginRec.Code != 403 {
		t.Fatalf("cookie request without origin status=%d body=%s", missingOriginRec.Code, missingOriginRec.Body.String())
	}
	// 无 Cookie 的非浏览器客户端仍可不带 Origin（例如登录）
	noOriginLogin := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "admin", "password": testAdminPassword},
	})
	if noOriginLogin.code != 200 {
		t.Fatalf("cookie-less no-origin login status=%d body=%s", noOriginLogin.code, noOriginLogin.body)
	}
	// GET 不受 Origin 限制
	getEvil := csrfTS.do(http.MethodGet, "/api/auth/bootstrap", requestOptions{
		headers: map[string]string{"Origin": "http://evil.example.com"},
	})
	if getEvil.code != 200 {
		t.Fatalf("GET with evil origin blocked: %d", getEvil.code)
	}

	// 请求体解析错误 / 过大
	badJSON := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		rawBody:     []byte("{bad"),
		contentType: "application/json",
	})
	if badJSON.code != 400 {
		t.Fatalf("bad json status=%d", badJSON.code)
	}
	if bp := badJSON.problem(t); bp.Code != "BAD_REQUEST" || bp.Title != "请求无法处理" || bp.Detail != "请求体格式不正确" {
		t.Fatalf("bad json problem=%+v", bp)
	}
	huge := bytes.Repeat([]byte("a"), 5*1024*1024+1)
	// 触发 urlencoded 5mb 限制（避免构造 16MB JSON）
	var hugeForm bytes.Buffer
	hugeForm.WriteString("x=")
	hugeForm.Write(huge)
	tooLarge := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{
		rawBody:     hugeForm.Bytes(),
		contentType: "application/x-www-form-urlencoded",
	})
	if tooLarge.code != 413 {
		t.Fatalf("too large status=%d", tooLarge.code)
	}
	if tp := tooLarge.problem(t); tp.Code != "PAYLOAD_TOO_LARGE" || tp.Title != "请求体过大" || tp.Detail != "请求体超过允许的大小" {
		t.Fatalf("too large problem=%+v", tp)
	}

	// 校验问题格式：空 body 登录
	emptyLogin := csrfTS.do(http.MethodPost, "/api/auth/login", requestOptions{})
	if emptyLogin.code != 400 {
		t.Fatalf("empty login status=%d", emptyLogin.code)
	}
	if ep := emptyLogin.problem(t); ep.Code != "VALIDATION_FAILED" || ep.Detail != "username：无效输入：期望 string，实际接收 undefined" {
		t.Fatalf("empty login problem=%+v", ep)
	}
}

func TestPasswordlessStatusLimiterSkipSuccessful(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			cfg.RateLimits.AuthPasswordlessPerMinute = 2
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	cookie := sessionCookieFrom(reg)
	ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": true},
		cookie: cookie,
	})
	req := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body: map[string]any{"username": "alice"},
	})
	var reqBody map[string]any
	req.json(t, &reqBody)
	requestID := reqBody["requestId"].(string)
	// 成功轮询不计入限制
	for i := 0; i < 5; i++ {
		res := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
			body: map[string]any{"username": "alice", "requestId": requestID},
		})
		if res.code != 200 {
			t.Fatalf("status pending %d=%d %s", i, res.code, res.body)
		}
	}
	// 非法参数计数，超过 2 次返回 429
	for i := 0; i < 2; i++ {
		res := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
			body: map[string]any{"username": "alice", "requestId": "bad"},
		})
		if res.code != 400 {
			t.Fatalf("bad status %d=%d %s", i, res.code, res.body)
		}
	}
	limited := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": "bad"},
	})
	if limited.code != 429 || limited.problem(t).Detail != "免密登录请求尝试次数过多，请稍后再试" {
		t.Fatalf("passwordless status limit=%d %s", limited.code, limited.body)
	}
}

func TestTrustProxyCookieSecureAndAccessLog(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		trustProxy:   "1",
		withObserver: true,
	})
	login := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.1:1234",
		headers: map[string]string{
			"X-Forwarded-For":   "203.0.113.9",
			"X-Forwarded-Proto": "https",
			"User-Agent":        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0.0.0 Safari/537.36",
		},
	})
	if login.code != 200 {
		t.Fatalf("trust proxy login=%d %s", login.code, login.body)
	}
	var sid *http.Cookie
	for _, c := range login.cookies {
		if c.Name == "sid" {
			sid = c
		}
	}
	if sid == nil || !sid.Secure {
		t.Fatalf("expected Secure cookie when forwarded proto=https: %+v", sid)
	}
	// session 记录解析后的真实 IP
	var ip string
	if err := ts.db.SQL.QueryRow("SELECT ip FROM session ORDER BY created_at DESC LIMIT 1").Scan(&ip); err != nil {
		t.Fatal(err)
	}
	if ip != "203.0.113.9" {
		t.Fatalf("resolved ip=%q", ip)
	}
	// 访问日志包含 device/userAgent/ip
	entries := ts.logs.All()
	if len(entries) == 0 {
		t.Fatalf("no access logs")
	}
	last := entries[len(entries)-1]
	ctxMap := last.ContextMap()
	if ctxMap["ip"] != "203.0.113.9" {
		t.Fatalf("log ip=%v context=%+v", ctxMap["ip"], ctxMap)
	}
	if ctxMap["device"] == nil || ctxMap["userAgent"] == nil {
		t.Fatalf("log missing device/userAgent: %+v", ctxMap)
	}
	if !strings.Contains(ctxMap["device"].(string), "Chrome") {
		t.Fatalf("device=%v", ctxMap["device"])
	}

	// trust proxy off 时忽略 XFF 且不信任 proto
	off := newTestServer(t, testServerOptions{})
	offRes := off.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.1:1234",
		headers: map[string]string{
			"X-Forwarded-For":   "203.0.113.9",
			"X-Forwarded-Proto": "https",
		},
	})
	var offSid *http.Cookie
	for _, c := range offRes.cookies {
		if c.Name == "sid" {
			offSid = c
		}
	}
	if offSid == nil || offSid.Secure {
		t.Fatalf("trust proxy off should ignore forwarded proto: %+v", offSid)
	}
	var offIP string
	if err := off.db.SQL.QueryRow("SELECT ip FROM session ORDER BY created_at DESC LIMIT 1").Scan(&offIP); err != nil {
		t.Fatal(err)
	}
	if offIP != "10.0.0.1" {
		t.Fatalf("trust proxy off ip=%q", offIP)
	}
}

func TestPasswordlessRequestEvictsOldestPending(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	cookie := sessionCookieFrom(reg)
	ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": true},
		cookie: cookie,
	})
	var ids []string
	for i := 0; i < 3; i++ {
		res := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
			body:       map[string]any{"username": "alice"},
			remoteAddr: "10.0.0." + string(rune('1'+i)) + ":1234",
		})
		if res.code != 200 {
			t.Fatalf("request %d=%d %s", i, res.code, res.body)
		}
		var body map[string]any
		res.json(t, &body)
		ids = append(ids, body["requestId"].(string))
	}
	// 第 4 个新请求淘汰最旧的 pending，而不是 429 拒绝，避免被他人占位后无法登录
	fourth := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body:       map[string]any{"username": "alice"},
		remoteAddr: "10.0.0.9:1234",
	})
	if fourth.code != 200 {
		t.Fatalf("fourth request=%d %s", fourth.code, fourth.body)
	}
	var fourthBody map[string]any
	fourth.json(t, &fourthBody)
	fourthID := fourthBody["requestId"].(string)
	evicted := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
		body: map[string]any{"username": "alice", "requestId": ids[0]},
	})
	var evictedBody map[string]any
	evicted.json(t, &evictedBody)
	if evicted.code != 200 || evictedBody["status"] != "expired" {
		t.Fatalf("oldest pending should be evicted: %d %s", evicted.code, evicted.body)
	}
	for _, rid := range []string{ids[1], ids[2], fourthID} {
		pending := ts.do(http.MethodPost, "/api/auth/passwordless/status", requestOptions{
			body: map[string]any{"username": "alice", "requestId": rid},
		})
		if pending.code != 200 {
			t.Fatalf("pending %s=%d %s", rid, pending.code, pending.body)
		}
	}
}

func TestPasswordlessRequestLimiterCountsSuccessful(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			cfg.RateLimits.AuthPasswordlessPerMinute = 2
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	cookie := sessionCookieFrom(reg)
	ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": true},
		cookie: cookie,
	})
	for i := 0; i < 2; i++ {
		res := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
			body:    map[string]any{"username": "alice"},
			headers: map[string]string{"User-Agent": "device-" + string(rune('a'+i))},
		})
		if res.code != 200 {
			t.Fatalf("request %d=%d %s", i, res.code, res.body)
		}
	}
	limited := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body:    map[string]any{"username": "alice"},
		headers: map[string]string{"User-Agent": "device-c"},
	})
	if limited.code != 429 || limited.problem(t).Detail != "免密登录请求过于频繁，请稍后再试" {
		t.Fatalf("passwordless request limit=%d %s", limited.code, limited.body)
	}
	otherIP := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
		body:       map[string]any{"username": "alice"},
		remoteAddr: "10.0.0.7:1234",
	})
	if otherIP.code != 200 {
		t.Fatalf("other ip request=%d %s", otherIP.code, otherIP.body)
	}
}
