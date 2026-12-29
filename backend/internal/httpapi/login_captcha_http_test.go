package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zxecsm/haven/backend/internal/config"
)

func TestAuthCaptchaEndpointAndAccountGuardFlow(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Security.LoginCaptchaEnabled = true
			cfg.Security.LoginCaptchaThreshold = 2
			cfg.Security.LoginCaptchaWindowMinutes = 1
			cfg.Security.LoginCaptchaDurationMinutes = 1
			return nil
		},
	})

	// 未标记账号登录失败不会要求验证码，也不应返回 CAPTCHA 错误。
	for i, ip := range []string{"198.51.100.1:1000", "198.51.100.2:1000"} {
		res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
			remoteAddr: ip,
			body:       map[string]any{"username": "admin", "password": "wrong-password"},
		})
		if res.code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d status=%d body=%s", i, res.code, res.body)
		}
		if p := res.problem(t); p.Code != "AUTH_INVALID" {
			t.Fatalf("wrong password %d code=%q detail=%q", i, p.Code, p.Detail)
		}
	}

	// 阈值达到后，即使换 IP、换用户名大小写也必须先通过验证码。
	res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.4:1000",
		body:       map[string]any{"username": "ADMIN", "password": testAdminPassword},
	})
	if res.code != http.StatusUnauthorized {
		t.Fatalf("captcha required status=%d body=%s", res.code, res.body)
	}
	if p := res.problem(t); p.Code != "AUTH_CAPTCHA_REQUIRED" {
		t.Fatalf("expected AUTH_CAPTCHA_REQUIRED, got code=%q detail=%q", p.Code, p.Detail)
	}

	// 公开验证码接口返回主图、提示图与坐标尺寸；禁止缓存。
	capRes := ts.do(http.MethodGet, "/api/auth/captcha", requestOptions{remoteAddr: "198.51.100.5:1000"})
	if capRes.code != http.StatusOK {
		t.Fatalf("captcha status=%d body=%s", capRes.code, capRes.body)
	}
	if cc := capRes.header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("captcha Cache-Control=%q", cc)
	}
	var challenge struct {
		CaptchaID   string `json:"captchaId"`
		MasterImage string `json:"masterImage"`
		ThumbImage  string `json:"thumbImage"`
		Count       int    `json:"count"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
	}
	if err := json.Unmarshal(capRes.body, &challenge); err != nil {
		t.Fatalf("decode challenge: %v body=%s", err, capRes.body)
	}
	if challenge.CaptchaID == "" || !strings.HasPrefix(challenge.MasterImage, "data:image/") ||
		!strings.HasPrefix(challenge.ThumbImage, "data:image/") || challenge.Count < 1 ||
		challenge.Width <= 0 || challenge.Height <= 0 {
		t.Fatalf("unexpected challenge: %+v", challenge)
	}

	// 主题参数：dark 返回深色主题验证码，未知值回退浅色且仍可正常出题。
	for _, theme := range []string{"dark", "DARK", "light", "unknown"} {
		themed := ts.do(http.MethodGet, "/api/auth/captcha?theme="+theme, requestOptions{remoteAddr: "198.51.100.13:1000"})
		if themed.code != http.StatusOK {
			t.Fatalf("captcha theme=%s status=%d body=%s", theme, themed.code, themed.body)
		}
		var tc struct {
			CaptchaID   string `json:"captchaId"`
			MasterImage string `json:"masterImage"`
			ThumbImage  string `json:"thumbImage"`
			Count       int    `json:"count"`
		}
		if err := json.Unmarshal(themed.body, &tc); err != nil {
			t.Fatalf("decode themed challenge theme=%s: %v", theme, err)
		}
		if tc.CaptchaID == "" || !strings.HasPrefix(tc.MasterImage, "data:image/") ||
			!strings.HasPrefix(tc.ThumbImage, "data:image/") || tc.Count < 1 {
			t.Fatalf("unexpected themed challenge theme=%s: %+v", theme, tc)
		}
	}

	// 缺少验证码仍返回 AUTH_CAPTCHA_REQUIRED，不视为密码失败。
	res = ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.6:1000",
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
	})
	if res.code != http.StatusUnauthorized {
		t.Fatalf("missing captcha status=%d body=%s", res.code, res.body)
	}
	if p := res.problem(t); p.Code != "AUTH_CAPTCHA_REQUIRED" {
		t.Fatalf("missing captcha code=%q", p.Code)
	}

	// 无效验证码返回 AUTH_CAPTCHA_INVALID。
	res = ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.7:1000",
		body: map[string]any{
			"username":      "admin",
			"password":      testAdminPassword,
			"captchaId":     challenge.CaptchaID,
			"captchaPoints": []map[string]int{{"x": 0, "y": 0}, {"x": 0, "y": 0}, {"x": 0, "y": 0}},
		},
	})
	if res.code != http.StatusUnauthorized {
		t.Fatalf("invalid captcha status=%d body=%s", res.code, res.body)
	}
	if p := res.problem(t); p.Code != "AUTH_CAPTCHA_INVALID" {
		t.Fatalf("invalid captcha code=%q detail=%q", p.Code, p.Detail)
	}

	// 校验字段类型：captchaId 非字符串、captchaPoints 不是数组等返回 400。
	for _, body := range []map[string]any{
		{"username": "admin", "password": testAdminPassword, "captchaId": 123},
		{"username": "admin", "password": testAdminPassword, "captchaPoints": "abc"},
		{"username": "admin", "password": testAdminPassword, "captchaPoints": []any{map[string]any{"x": -1, "y": 0}}},
		{"username": "admin", "password": testAdminPassword, "captchaPoints": []any{map[string]any{"x": "1", "y": 0}}},
	} {
		bad := ts.do(http.MethodPost, "/api/auth/login", requestOptions{body: body})
		if bad.code != http.StatusBadRequest {
			t.Fatalf("invalid captcha field body=%v status=%d resp=%s", body, bad.code, bad.body)
		}
	}

	// 未知账号同样按计划触发验证码要求（防账号枚举，与已知账号行为一致）。
	for i, ip := range []string{"198.51.100.8:1000", "198.51.100.9:1000"} {
		unknown := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
			remoteAddr: ip,
			body:       map[string]any{"username": "no_such_user_xyz", "password": "wrong"},
		})
		if unknown.code != http.StatusUnauthorized || unknown.problem(t).Code != "AUTH_INVALID" {
			t.Fatalf("unknown fail %d status=%d body=%s", i, unknown.code, unknown.body)
		}
	}
	unknown := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.10:1000",
		body:       map[string]any{"username": "no_such_user_xyz", "password": "wrong"},
	})
	if unknown.code != http.StatusUnauthorized || unknown.problem(t).Code != "AUTH_CAPTCHA_REQUIRED" {
		t.Fatalf("unknown should require captcha after threshold: status=%d body=%s", unknown.code, unknown.body)
	}

	// 后台关闭开关后立即生效：无需验证码即可登录，成功后清除账号标记。
	if _, err := ts.store.Update(func(cfg *config.FileConfig) error {
		cfg.Security.LoginCaptchaEnabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ok := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.11:1000",
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
	})
	if ok.code != http.StatusOK {
		t.Fatalf("disabled captcha login status=%d body=%s", ok.code, ok.body)
	}
	if _, err := ts.store.Update(func(cfg *config.FileConfig) error {
		cfg.Security.LoginCaptchaEnabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	again := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		remoteAddr: "198.51.100.12:1000",
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
	})
	if again.code != http.StatusOK {
		t.Fatalf("login after success should not need captcha: status=%d body=%s", again.code, again.body)
	}
}

func TestRegisterAndPasswordlessAlwaysRequireCaptcha(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			return nil
		},
	})

	// 注册始终要求验证码：缺少或无效分别返回 AUTH_CAPTCHA_REQUIRED / AUTH_CAPTCHA_INVALID。
	missing := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice", "password": "alice-pass-123"},
	})
	if missing.code != http.StatusUnauthorized || missing.problem(t).Code != "AUTH_CAPTCHA_REQUIRED" {
		t.Fatalf("register missing captcha status=%d body=%s", missing.code, missing.body)
	}
	invalid := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{
			"username":      "alice",
			"password":      "alice-pass-123",
			"captchaId":     "not-a-real-captcha",
			"captchaPoints": []map[string]int{{"x": 0, "y": 0}, {"x": 0, "y": 0}, {"x": 0, "y": 0}},
		},
	})
	if invalid.code != http.StatusUnauthorized || invalid.problem(t).Code != "AUTH_CAPTCHA_INVALID" {
		t.Fatalf("register invalid captcha status=%d body=%s", invalid.code, invalid.body)
	}
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: ts.withCaptcha(map[string]any{"username": "alice", "password": "alice-pass-123"}),
	})
	if reg.code != http.StatusCreated {
		t.Fatalf("register with captcha status=%d body=%s", reg.code, reg.body)
	}
	aliceCookie := sessionCookieFrom(reg)
	if aliceCookie == "" {
		t.Fatalf("register missing cookie")
	}
	if res := ts.do(http.MethodPatch, "/api/users/me", requestOptions{
		body:   map[string]any{"allowRemoteLogin": true},
		cookie: aliceCookie,
	}); res.code != http.StatusOK {
		t.Fatalf("enable passwordless status=%d body=%s", res.code, res.body)
	}

	// 免密登录发起始终要求验证码，占位请求（未知账号）也一样。
	for _, name := range []string{"alice", "no_such_user"} {
		res := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
			body: map[string]any{"username": name},
		})
		if res.code != http.StatusUnauthorized || res.problem(t).Code != "AUTH_CAPTCHA_REQUIRED" {
			t.Fatalf("passwordless %s missing captcha status=%d body=%s", name, res.code, res.body)
		}
		res = ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
			body: map[string]any{
				"username":      name,
				"captchaId":     "not-a-real-captcha",
				"captchaPoints": []map[string]int{{"x": 0, "y": 0}, {"x": 0, "y": 0}, {"x": 0, "y": 0}},
			},
		})
		if res.code != http.StatusUnauthorized || res.problem(t).Code != "AUTH_CAPTCHA_INVALID" {
			t.Fatalf("passwordless %s invalid captcha status=%d body=%s", name, res.code, res.body)
		}
		ok := ts.do(http.MethodPost, "/api/auth/passwordless/request", requestOptions{
			body: ts.withCaptcha(map[string]any{"username": name}),
		})
		if ok.code != http.StatusOK {
			t.Fatalf("passwordless %s with captcha status=%d body=%s", name, ok.code, ok.body)
		}
	}
}

func TestAdminConfigLoginCaptchaSettings(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	cookie, _ := ts.login("admin", testAdminPassword)

	res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"security": map[string]any{
				"loginCaptchaEnabled":         false,
				"loginCaptchaThreshold":       7,
				"loginCaptchaWindowMinutes":   20,
				"loginCaptchaDurationMinutes": 45,
			},
			"rateLimits": map[string]any{
				"authCaptchaPerMinute": 12,
			},
		},
	})
	if res.code != http.StatusOK {
		t.Fatalf("update admin config status=%d body=%s", res.code, res.body)
	}
	var updated struct {
		Security   config.SecurityConfig   `json:"security"`
		RateLimits config.RateLimitsConfig `json:"rateLimits"`
	}
	if err := json.Unmarshal(res.body, &updated); err != nil {
		t.Fatalf("decode admin config: %v body=%s", err, res.body)
	}
	if updated.Security.LoginCaptchaEnabled || updated.Security.LoginCaptchaThreshold != 7 ||
		updated.Security.LoginCaptchaWindowMinutes != 20 || updated.Security.LoginCaptchaDurationMinutes != 45 ||
		updated.RateLimits.AuthCaptchaPerMinute != 12 {
		t.Fatalf("unexpected updated config: %+v", updated)
	}
	if updated.Security.LoginWindowMinutes != 30 || updated.Security.LoginMaxAttempts != 30 ||
		updated.RateLimits.APIPerMinute != 600 {
		t.Fatalf("unrelated config fields changed: %+v", updated)
	}
	stored := ts.store.Get()
	if stored.Security.LoginCaptchaThreshold != 7 || stored.RateLimits.AuthCaptchaPerMinute != 12 {
		t.Fatalf("config not persisted: %+v", stored)
	}
}

func TestAuthCaptchaRateLimited(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.RateLimits.AuthCaptchaPerMinute = 2
			return nil
		},
	})
	for i := 0; i < 2; i++ {
		res := ts.do(http.MethodGet, "/api/auth/captcha", requestOptions{})
		if res.code != http.StatusOK {
			t.Fatalf("captcha %d status=%d body=%s", i, res.code, res.body)
		}
	}
	limited := ts.do(http.MethodGet, "/api/auth/captcha", requestOptions{})
	if limited.code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d body=%s", limited.code, limited.body)
	}
	if limited.header.Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header")
	}
}
