package httpapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCachedFavicon(t *testing.T, ts *testServer, host string, data []byte) {
	t.Helper()
	sum := sha256.Sum256([]byte(strings.ToLower(host)))
	dir := filepath.Join(ts.paths.CacheDir, "favicons")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(sum[:])+".img"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAdminConfigAndPublicAPIFavicon(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)

	// 默认公开 API 关闭：任何功能都返回 404
	disabled := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{})
	if disabled.code != 404 || disabled.problem(t).Code != "NOT_FOUND" {
		t.Fatalf("disabled public api=%d %s", disabled.code, disabled.body)
	}

	// 通过后台配置开启公开 API favicon（匿名可用）
	put := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body: map[string]any{
			"publicApi": map[string]any{
				"enabled":            true,
				"allowAnonymous":     true,
				"favicon":            true,
				"rateLimitPerMinute": 100,
			},
		},
	})
	if put.code != 200 {
		t.Fatalf("put admin config=%d %s", put.code, put.body)
	}
	var cfgBody map[string]any
	put.json(t, &cfgBody)
	pub := cfgBody["publicApi"].(map[string]any)
	if pub["enabled"] != true || pub["favicon"] != true || pub["rateLimitPerMinute"].(float64) != 100 {
		t.Fatalf("publicApi config=%+v", pub)
	}

	// 相对路径与无协议相对路径按参数错误返回 400
	for _, raw := range []string{"/pub/audio.html", "pub/audio.html"} {
		res := ts.do(http.MethodGet, "/api/public/favicon?url="+raw, requestOptions{})
		if res.code != 400 {
			t.Fatalf("relative url %q status=%d body=%s", raw, res.code, res.body)
		}
		p := res.problem(t)
		if p.Code != "BAD_REQUEST" || !strings.Contains(p.Detail, "完整网址") {
			t.Fatalf("relative url problem=%+v", p)
		}
	}

	// 缺 url 参数校验
	missingURL := ts.do(http.MethodGet, "/api/public/favicon", requestOptions{})
	if missingURL.code != 400 || missingURL.problem(t).Code != "VALIDATION_FAILED" {
		t.Fatalf("missing url=%d %s", missingURL.code, missingURL.body)
	}

	// 命中磁盘缓存：不访问外网
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	writeCachedFavicon(t, ts, "cached.example", png)
	image := ts.do(http.MethodGet, "/api/public/favicon?url=https://CACHED.example/some/page", requestOptions{})
	if image.code != 200 {
		t.Fatalf("cached favicon=%d %s", image.code, image.body)
	}
	if ct := image.header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Fatalf("favicon content-type=%q", ct)
	}
	if string(image.body) != string(png) {
		t.Fatalf("favicon body mismatch")
	}
	for k, want := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Cross-Origin-Resource-Policy": "cross-origin",
		"X-Robots-Tag":                 "noindex",
		"Referrer-Policy":              "no-referrer",
		"X-Content-Type-Options":       "nosniff",
	} {
		if got := image.header.Get(k); got != want {
			t.Errorf("header %s=%q want %q", k, got, want)
		}
	}
	if !strings.Contains(image.header.Get("Cache-Control"), "max-age=604800") {
		t.Fatalf("favicon cache-control=%q", image.header.Get("Cache-Control"))
	}

	// JSON 格式
	jsonRes := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example&format=json", requestOptions{})
	if jsonRes.code != 200 {
		t.Fatalf("favicon json=%d %s", jsonRes.code, jsonRes.body)
	}
	var iconJSON map[string]any
	jsonRes.json(t, &iconJSON)
	if iconJSON["mime"] != "image/png" || !strings.HasPrefix(iconJSON["dataUrl"].(string), "data:image/png;base64,") {
		t.Fatalf("favicon json=%+v", iconJSON)
	}

	// 负缓存 60 秒内直接 404，不访问外网
	if err := os.WriteFile(filepath.Join(ts.paths.CacheDir, "favicons", hexKey("missing.example")+".miss"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	miss := ts.do(http.MethodGet, "/api/public/favicon?url=missing.example", requestOptions{})
	if miss.code != 404 || !strings.Contains(miss.problem(t).Detail, "暂时没有找到网站图标") {
		t.Fatalf("missing favicon=%d %s", miss.code, miss.body)
	}
	// 缓存目录中空/损坏图片按未命中处理（写入有效图片后应可读取）
	writeCachedFavicon(t, ts, "broken.example", []byte("not-image"))
	broken := ts.do(http.MethodGet, "/api/public/favicon?url=broken.example&format=json", requestOptions{})
	if broken.code == 200 {
		t.Fatalf("broken image cache should not hit")
	}

	// OPTIONS 预检返回 204 与公开 API 头
	options := ts.do(http.MethodOptions, "/api/public/favicon", requestOptions{})
	if options.code != 204 || options.header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("options=%d headers=%v", options.code, options.header)
	}

	// 限流：调低到 limit=2 后，额外新 IP 用两个请求触发 429
	if res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body:   map[string]any{"publicApi": map[string]any{"rateLimitPerMinute": 2}},
	}); res.code != 200 {
		t.Fatalf("set rate limit=%d %s", res.code, res.body)
	}
	limited := false
	for i := 0; i < 5; i++ {
		res := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{remoteAddr: "198.51.100.10:1234"})
		if res.code == 429 {
			p := res.problem(t)
			if p.Code != "PUBLIC_API_RATE_LIMIT" || p.Detail != "请稍后再试" {
				t.Fatalf("public rate limit problem=%+v", p)
			}
			if res.header.Get("Retry-After") == "" {
				t.Fatalf("public rate limit missing Retry-After")
			}
			limited = true
			break
		}
		if res.code != 200 {
			t.Fatalf("unexpected status=%d %s", res.code, res.body)
		}
	}
	if !limited {
		t.Fatal("public API rate limit not triggered")
	}

	// 关闭匿名访问：开启 token 校验并轮换 key
	put = ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body: map[string]any{
			"publicApi": map[string]any{"allowAnonymous": false, "rateLimitPerMinute": 100},
		},
	})
	if put.code != 200 {
		t.Fatalf("disable anonymous=%d %s", put.code, put.body)
	}
	rotate := ts.do(http.MethodPost, "/api/admin/public-api/rotate", requestOptions{cookie: superCookie})
	if rotate.code != 200 {
		t.Fatalf("rotate token=%d %s", rotate.code, rotate.body)
	}
	var tokenBody map[string]any
	rotate.json(t, &tokenBody)
	token := tokenBody["token"].(string)
	prefix := tokenBody["prefix"].(string)
	if !strings.HasPrefix(token, "hapi_") || !strings.HasPrefix(prefix, "hapi_") {
		t.Fatalf("token=%q prefix=%q", token, prefix)
	}
	// GET config 只返回 hasToken/prefix，不返回 tokenHash
	getCfg := ts.do(http.MethodGet, "/api/admin/config", requestOptions{cookie: superCookie})
	getCfg.json(t, &cfgBody)
	pub = cfgBody["publicApi"].(map[string]any)
	if pub["hasToken"] != true || pub["tokenPrefix"] != prefix {
		t.Fatalf("public config=%+v", pub)
	}
	if _, exists := pub["tokenHash"]; exists {
		t.Fatalf("tokenHash leaked in public config")
	}
	// 缺少 Key
	noKey := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{})
	if noKey.code != 401 {
		t.Fatalf("no key=%d %s", noKey.code, noKey.body)
	}
	if p := noKey.problem(t); p.Code != "PUBLIC_API_AUTH" || p.Title != "需要 API Key" || p.Detail != "请提供公开接口 Key" {
		t.Fatalf("no key problem=%+v", p)
	}
	// 错误 Key
	wrongKey := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{
		headers: map[string]string{"X-API-Key": "wrong-key"},
	})
	if wrongKey.code != 401 {
		t.Fatalf("wrong key=%d", wrongKey.code)
	}
	if p := wrongKey.problem(t); p.Code != "PUBLIC_API_AUTH" || p.Title != "API Key 不正确" || p.Detail != "请检查公开接口 Key" {
		t.Fatalf("wrong key problem=%+v", p)
	}
	// Bearer 与 X-API-Key 均可
	bearer := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example&format=json", requestOptions{
		headers: map[string]string{"Authorization": "Bearer " + token},
	})
	if bearer.code != 200 {
		t.Fatalf("bearer=%d %s", bearer.code, bearer.body)
	}
	if cc := bearer.header.Get("Cache-Control"); !strings.HasPrefix(cc, "private,") || !strings.Contains(cc, "max-age=3600") {
		t.Fatalf("token-protected response should be private cached, got %q", cc)
	}
	apiKey := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example&format=json", requestOptions{
		headers: map[string]string{"X-API-Key": token},
	})
	if apiKey.code != 200 {
		t.Fatalf("x-api-key=%d %s", apiKey.code, apiKey.body)
	}
	queryKey := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example&format=json&key="+token, requestOptions{})
	if queryKey.code != 200 {
		t.Fatalf("query key=%d %s", queryKey.code, queryKey.body)
	}

	// 错误 Key 也计入限流（按 IP），超过后返回 429，防止暴力尝试 Key
	if res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body:   map[string]any{"publicApi": map[string]any{"rateLimitPerMinute": 2}},
	}); res.code != 200 {
		t.Fatalf("set rate limit for wrong key=%d %s", res.code, res.body)
	}
	for i := 0; i < 2; i++ {
		bad := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{
			remoteAddr: "198.51.100.20:1234",
			headers:    map[string]string{"X-API-Key": "wrong-key"},
		})
		if bad.code != 401 {
			t.Fatalf("wrong key attempt %d=%d %s", i, bad.code, bad.body)
		}
	}
	badLimited := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{
		remoteAddr: "198.51.100.20:1234",
		headers:    map[string]string{"X-API-Key": "wrong-key"},
	})
	if badLimited.code != 429 || badLimited.header.Get("Retry-After") == "" {
		t.Fatalf("wrong key limit=%d %s headers=%v", badLimited.code, badLimited.body, badLimited.header)
	}
	if res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body:   map[string]any{"publicApi": map[string]any{"rateLimitPerMinute": 100}},
	}); res.code != 200 {
		t.Fatalf("restore rate limit=%d %s", res.code, res.body)
	}

	// 功能开关关闭时 404
	put = ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body:   map[string]any{"publicApi": map[string]any{"favicon": false}},
	})
	if put.code != 200 {
		t.Fatalf("disable favicon=%d %s", put.code, put.body)
	}
	off := ts.do(http.MethodGet, "/api/public/favicon?url=cached.example", requestOptions{
		headers: map[string]string{"X-API-Key": token},
	})
	if off.code != 404 || off.problem(t).Detail != "接口不存在" {
		t.Fatalf("favicon disabled=%d %s", off.code, off.body)
	}
}

func hexKey(host string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(host)))
	return hex.EncodeToString(sum[:])
}

func TestAdminConfigRoleBoundaries(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	ts.createUser("admin2", "管理员2", "admin2-pass-123", "admin", false)
	adminCookie, _ := ts.login("admin2", "admin2-pass-123")
	memberCookie, _ := ts.login("admin2", "admin2-pass-123")
	_ = memberCookie
	ts.createUser("member1", "会员1", "member1-pass-123", "member", false)
	memberCookie, _ = ts.login("member1", "member1-pass-123")

	// 会员不能访问后台配置
	memberGet := ts.do(http.MethodGet, "/api/admin/config", requestOptions{cookie: memberCookie})
	if memberGet.code != 403 || memberGet.problem(t).Detail != "只有管理员可以访问" {
		t.Fatalf("member config=%d %s", memberGet.code, memberGet.body)
	}
	// 普通管理员读取配置时敏感字段被裁剪
	adminGet := ts.do(http.MethodGet, "/api/admin/config", requestOptions{cookie: adminCookie})
	if adminGet.code != 200 {
		t.Fatalf("admin get config=%d %s", adminGet.code, adminGet.body)
	}
	var adminCfg map[string]any
	adminGet.json(t, &adminCfg)
	if adminCfg["customHead"] != "" || adminCfg["publicApi"].(map[string]any)["enabled"] != false {
		t.Fatalf("admin config not trimmed: %+v", adminCfg)
	}
	if adminCfg["secretKeyId"] != "default" {
		t.Fatalf("secretKeyId=%v", adminCfg["secretKeyId"])
	}
	// 普通管理员可以改 runtime.logLevel
	okRuntime := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: adminCookie,
		body:   map[string]any{"runtime": map[string]any{"logLevel": "warn"}},
	})
	if okRuntime.code != 200 {
		t.Fatalf("admin loglevel=%d %s", okRuntime.code, okRuntime.body)
	}
	var runtimeCfg map[string]any
	okRuntime.json(t, &runtimeCfg)
	if runtimeCfg["runtime"].(map[string]any)["logLevel"] != "warn" {
		t.Fatalf("runtime logLevel not updated: %+v", runtimeCfg)
	}
	// 普通管理员不能改敏感项
	for _, body := range []map[string]any{
		{"customHead": "<script>alert(1)</script>"},
		{"runtime": map[string]any{"cookieSecure": "auto"}},
		{"runtime": map[string]any{"trustProxy": "1"}},
		{"publicApi": map[string]any{"enabled": true}},
		{"allowRegister": true},
	} {
		res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{cookie: adminCookie, body: body})
		if res.code != 403 {
			t.Fatalf("admin sensitive body=%+v status=%d %s", body, res.code, res.body)
		}
		if p := res.problem(t); p.Code != "FORBIDDEN" || p.Detail != "只有超级管理员可以修改日志、配额、限流、安全和上传配置" {
			t.Fatalf("sensitive problem=%+v", p)
		}
	}
	adminRotate := ts.do(http.MethodPost, "/api/admin/public-api/rotate", requestOptions{cookie: adminCookie})
	if adminRotate.code != 403 || adminRotate.problem(t).Detail != "只有超级管理员可以访问" {
		t.Fatalf("admin rotate=%d %s", adminRotate.code, adminRotate.body)
	}
	// 空配置被拒绝
	empty := ts.do(http.MethodPut, "/api/admin/config", requestOptions{cookie: superCookie, body: map[string]any{}})
	if empty.code != 400 || empty.problem(t).Code != "VALIDATION_FAILED" || empty.problem(t).Detail != "参数：至少提供一个配置项" {
		t.Fatalf("empty config=%d %s", empty.code, empty.body)
	}
	// 合法超管修改持久化
	update := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: superCookie,
		body: map[string]any{
			"customHead": "<meta name=\"x\">",
			"runtime":    map[string]any{"cookieSecure": "always", "trustProxy": "off", "logLevel": "info"},
			"shares":     map[string]any{"monthlyLimit": 7},
		},
	})
	if update.code != 200 {
		t.Fatalf("super update=%d %s", update.code, update.body)
	}
	cfg := ts.store.Get()
	if cfg.CustomHead != `<meta name="x">` || cfg.Runtime.CookieSecure != "always" || cfg.Runtime.LogLevel != "info" || cfg.Shares.MonthlyLimit != 7 {
		t.Fatalf("config not persisted: %+v", cfg)
	}
}
