package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/totp"
)

func TestCompressionAndRecovery(t *testing.T) {
	largeHTML := "<html><head></head><body>" + strings.Repeat("<p>hello haven compression</p>", 100) + "</body></html>"
	panicWeb := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			panic("boom")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(largeHTML))
	})
	ts := newTestServer(t, testServerOptions{web: panicWeb})

	// 大响应 gzip 压缩
	res := ts.do(http.MethodGet, "/some-page", requestOptions{
		headers: map[string]string{"Accept-Encoding": "gzip"},
	})
	if res.code != 200 {
		t.Fatalf("status=%d", res.code)
	}
	if res.header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip, headers=%v", res.header)
	}
	if got := string(gunzip(t, res.body)); got != largeHTML {
		t.Fatalf("decompressed mismatch: len=%d", len(got))
	}
	// 小响应不压缩
	small := ts.do(http.MethodGet, "/api/health", requestOptions{
		headers: map[string]string{"Accept-Encoding": "gzip"},
	})
	if small.code != 200 || small.header.Get("Content-Encoding") != "" {
		t.Fatalf("small response should not compress: code=%d ce=%q", small.code, small.header.Get("Content-Encoding"))
	}
	// 媒体流路径跳过压缩（动态注册一条大响应路由验证）
	engine := ts.engine.(*gin.Engine)
	engine.GET("/api/music/stream/test", func(c *gin.Context) {
		c.Header("Content-Type", "audio/mpeg")
		c.String(http.StatusOK, strings.Repeat("a", 4096))
	})
	media := ts.do(http.MethodGet, "/api/music/stream/test", requestOptions{
		headers: map[string]string{"Accept-Encoding": "gzip"},
	})
	if media.code != 200 || media.header.Get("Content-Encoding") != "" || len(media.body) != 4096 {
		t.Fatalf("media stream compressed? code=%d ce=%q len=%d", media.code, media.header.Get("Content-Encoding"), len(media.body))
	}
	// Upgrade 头跳过压缩
	upgrade := ts.do(http.MethodGet, "/some-page", requestOptions{
		headers: map[string]string{"Accept-Encoding": "gzip", "Upgrade": "websocket"},
	})
	if upgrade.header.Get("Content-Encoding") != "" {
		t.Fatalf("upgrade request compressed: %v", upgrade.header)
	}

	// panic 恢复为 problem+json
	panicRes := ts.do(http.MethodGet, "/panic", requestOptions{})
	if panicRes.code != 500 {
		t.Fatalf("panic status=%d body=%s", panicRes.code, panicRes.body)
	}
	p := panicRes.problem(t)
	if p.Code != "INTERNAL_ERROR" || p.Title != "服务器内部错误" || p.Status != 500 || p.RequestID == "" || p.Instance != "/panic" {
		t.Fatalf("panic problem=%+v", p)
	}
}

func TestSessionTrimRenewalAndRevokeModes(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Sessions.MaxPerUser = 2
			return nil
		},
	})
	c1, _ := ts.login("admin", testAdminPassword)
	c2, _ := ts.login("admin", testAdminPassword)
	c3, _ := ts.login("admin", testAdminPassword)
	// 超过每用户上限：最旧会话被裁剪
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c1}); me.code != 401 {
		t.Fatalf("oldest session should be trimmed: %d", me.code)
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c2}); me.code != 200 {
		t.Fatalf("second session should remain: %d", me.code)
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c3}); me.code != 200 {
		t.Fatalf("third session should remain: %d", me.code)
	}
	foundTrimReason := false
	for _, rec := range ts.hooks.snapshot().closeSessions {
		if rec.Reason == "session limit" {
			foundTrimReason = true
		}
	}
	if !foundTrimReason {
		t.Fatalf("missing session limit close callback")
	}

	// 滑动续期节流：超过 1 小时未访问写库并刷新 Cookie Max-Age
	now := time.Now().UnixMilli()
	oldSeen := now - 2*60*60*1000
	if _, err := ts.db.SQL.Exec("UPDATE session SET last_seen_at = ?", oldSeen); err != nil {
		t.Fatal(err)
	}
	renewRes := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c2})
	if renewRes.code != 200 {
		t.Fatalf("renew me status=%d", renewRes.code)
	}
	refreshed := false
	for _, raw := range renewRes.header.Values("Set-Cookie") {
		if strings.HasPrefix(raw, "sid=") && strings.Contains(raw, "Max-Age=604800") {
			refreshed = true
		}
	}
	if !refreshed {
		t.Fatalf("session renewal should refresh cookie: %v", renewRes.header.Values("Set-Cookie"))
	}
	var lastSeen int64
	if err := ts.db.SQL.QueryRow("SELECT last_seen_at FROM session WHERE id = (SELECT id FROM session ORDER BY last_seen_at DESC LIMIT 1)").Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen < oldSeen+60*60*1000 {
		t.Fatalf("last_seen_at not updated: %d", lastSeen)
	}
	// 短时间内第二次请求不再写入 Set-Cookie
	again := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c2})
	if len(again.header.Values("Set-Cookie")) != 0 {
		t.Fatalf("should not renew again immediately: %v", again.header.Values("Set-Cookie"))
	}

	// exceptCurrent 撤销其它会话
	revokeOthers := ts.do(http.MethodDelete, "/api/users/sessions?exceptCurrent=true", requestOptions{cookie: c2})
	if revokeOthers.code != 200 {
		t.Fatalf("revoke others=%d %s", revokeOthers.code, revokeOthers.body)
	}
	var revokedBody map[string]any
	revokeOthers.json(t, &revokedBody)
	if revokedBody["revoked"].(float64) < 1 {
		t.Fatalf("revoked body=%+v", revokedBody)
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c2}); me.code != 200 {
		t.Fatalf("current session should remain after revokeOthers")
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c3}); me.code != 401 {
		t.Fatalf("other session should be revoked")
	}
	// 撤销全部会话并清 Cookie
	revokeAll := ts.do(http.MethodDelete, "/api/users/sessions", requestOptions{cookie: c2})
	if revokeAll.code != 200 {
		t.Fatalf("revoke all=%d %s", revokeAll.code, revokeAll.body)
	}
	cleared := false
	for _, raw := range revokeAll.header.Values("Set-Cookie") {
		if strings.HasPrefix(raw, "sid=;") || strings.Contains(raw, "sid=;") || strings.Contains(raw, "Max-Age=0") {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("revoke all should clear cookie: %v", revokeAll.header.Values("Set-Cookie"))
	}
	if me := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: c2}); me.code != 401 {
		t.Fatalf("session should be invalid after revoke all")
	}
}

func TestSessionBatchBulkLimitConfig(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Limits.Bulk = 1
			return nil
		},
	})
	cookie, _ := ts.login("admin", testAdminPassword)
	res := ts.do(http.MethodDelete, "/api/users/sessions/batch", requestOptions{
		body:   map[string]any{"ids": []string{"a", "b"}},
		cookie: cookie,
	})
	if res.code != 400 {
		t.Fatalf("bulk limit status=%d %s", res.code, res.body)
	}
	if p := res.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "ids：一次最多操作 1 项" {
		t.Fatalf("bulk limit problem=%+v", p)
	}
}

func TestDeleteAccountWithTwoFactorAndCleanup(t *testing.T) {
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
	var authBody map[string]any
	reg.json(t, &authBody)
	userID := authBody["user"].(map[string]any)["id"].(string)
	cookie := sessionCookieFrom(reg)

	// 用户私有目录与头像缩略图缓存
	uploadsDir := filepath.Join(ts.paths.UploadsDir, userID)
	userRoot := ts.paths.UserFilesRoot(userID)
	if err := os.MkdirAll(uploadsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploadsDir, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	thumb := filepath.Join(ts.paths.AvatarsThumbDir, userID+"-123.png")
	if err := os.WriteFile(thumb, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 开启 2FA
	setup := ts.do(http.MethodPost, "/api/users/2fa/setup", requestOptions{
		body:   map[string]any{"password": "alice-pass-123"},
		cookie: cookie,
	})
	var setupBody map[string]any
	setup.json(t, &setupBody)
	secret := setupBody["secret"].(string)
	enable := ts.do(http.MethodPost, "/api/users/2fa/enable", requestOptions{
		body:   map[string]any{"code": totp.CodeNow(secret)},
		cookie: cookie,
	})
	if enable.code != 200 {
		t.Fatalf("enable 2fa=%d %s", enable.code, enable.body)
	}

	// 缺少/错误动态码拒绝注销
	missingCode := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "alice-pass-123"},
		cookie: cookie,
	})
	if missingCode.code != 400 || missingCode.problem(t).Detail != "两步验证码不正确" {
		t.Fatalf("delete missing 2fa=%d %s", missingCode.code, missingCode.body)
	}
	wrongCode := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": "000000"},
		cookie: cookie,
	})
	if wrongCode.code != 400 || wrongCode.problem(t).Detail != "两步验证码不正确" {
		t.Fatalf("delete wrong 2fa=%d %s", wrongCode.code, wrongCode.body)
	}
	// 正确动态码（account-delete scope）
	deleteRes := ts.do(http.MethodPost, "/api/users/delete-account", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": totp.CodeNow(secret)},
		cookie: cookie,
	})
	if deleteRes.code != 204 {
		t.Fatalf("delete account=%d %s", deleteRes.code, deleteRes.body)
	}
	if _, err := os.Stat(uploadsDir); !os.IsNotExist(err) {
		t.Fatalf("uploads dir should be removed: %v", err)
	}
	if _, err := os.Stat(userRoot); !os.IsNotExist(err) {
		t.Fatalf("user files root should be removed: %v", err)
	}
	if _, err := os.Stat(thumb); !os.IsNotExist(err) {
		t.Fatalf("avatar thumbnail should be removed: %v", err)
	}
	if row, _ := ts.db.Users.FindByID(context.Background(), userID); row != nil {
		t.Fatalf("user row should be removed")
	}
}

func TestTwoFactorLifecycleHardening(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.AllowRegister = true
			return nil
		},
	})
	reg := ts.do(http.MethodPost, "/api/auth/register", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123"},
	})
	var authBody map[string]any
	reg.json(t, &authBody)
	userID := authBody["user"].(map[string]any)["id"].(string)
	cookieA := sessionCookieFrom(reg)

	loginB := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123"},
	})
	if loginB.code != 200 {
		t.Fatalf("login B=%d %s", loginB.code, loginB.body)
	}
	cookieB := sessionCookieFrom(loginB)

	setup := ts.do(http.MethodPost, "/api/users/2fa/setup", requestOptions{
		body:   map[string]any{"password": "alice-pass-123"},
		cookie: cookieA,
	})
	if setup.code != 200 {
		t.Fatalf("setup=%d %s", setup.code, setup.body)
	}
	var setupBody map[string]any
	setup.json(t, &setupBody)
	secret := setupBody["secret"].(string)
	enable := ts.do(http.MethodPost, "/api/users/2fa/enable", requestOptions{
		body:   map[string]any{"code": totp.CodeNow(secret)},
		cookie: cookieA,
	})
	if enable.code != 200 {
		t.Fatalf("enable 2fa=%d %s", enable.code, enable.body)
	}
	var enabled struct {
		User          map[string]any `json:"user"`
		RecoveryCodes []string       `json:"recoveryCodes"`
	}
	enable.json(t, &enabled)
	if enabled.User["twoFactorEnabled"] != true || len(enabled.RecoveryCodes) != 10 {
		t.Fatalf("enable body=%+v", enabled)
	}
	codes := enabled.RecoveryCodes

	// 开启 2FA 后其他会话被吊销，长连接被断开
	if res := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: cookieB}); res.code != 401 {
		t.Fatalf("old session after enable=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: cookieA}); res.code != 200 {
		t.Fatalf("current session after enable=%d %s", res.code, res.body)
	}
	foundClose := false
	for _, rec := range ts.hooks.snapshot().closeOtherUsers {
		if rec.UserID == userID && rec.Reason == "2fa enabled" && rec.Keep != "" {
			foundClose = true
		}
	}
	if !foundClose {
		t.Fatalf("missing closeOtherUserConnections on 2fa enable: %+v", ts.hooks.snapshot().closeOtherUsers)
	}

	countRes := ts.do(http.MethodGet, "/api/users/2fa/recovery-codes", requestOptions{cookie: cookieA})
	if countRes.code != 200 {
		t.Fatalf("recovery codes count=%d %s", countRes.code, countRes.body)
	}
	var countBody struct {
		Remaining int `json:"remaining"`
	}
	countRes.json(t, &countBody)
	if countBody.Remaining != 10 {
		t.Fatalf("remaining=%d", countBody.Remaining)
	}

	// 恢复码可登录且只能使用一次
	loginR := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123", "code": codes[0]},
	})
	if loginR.code != 200 {
		t.Fatalf("recovery login=%d %s", loginR.code, loginR.body)
	}
	cookieC := sessionCookieFrom(loginR)
	replayR := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123", "code": codes[0]},
	})
	if replayR.code != 401 || replayR.problem(t).Code != "AUTH_2FA_INVALID" {
		t.Fatalf("replayed recovery login=%d %s", replayR.code, replayR.body)
	}

	// 重新生成恢复码：错误验证码拒绝，成功后旧码全部失效
	regenBad := ts.do(http.MethodPost, "/api/users/2fa/recovery-codes/regenerate", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": "000000"},
		cookie: cookieA,
	})
	if regenBad.code != 400 {
		t.Fatalf("regen bad=%d %s", regenBad.code, regenBad.body)
	}
	regen := ts.do(http.MethodPost, "/api/users/2fa/recovery-codes/regenerate", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": totp.CodeNow(secret)},
		cookie: cookieA,
	})
	if regen.code != 200 {
		t.Fatalf("regen=%d %s", regen.code, regen.body)
	}
	var regenBody struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	regen.json(t, &regenBody)
	if len(regenBody.RecoveryCodes) != 10 || regenBody.RecoveryCodes[0] == codes[0] {
		t.Fatalf("regen body=%+v", regenBody)
	}
	oldLogin := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123", "code": codes[1]},
	})
	if oldLogin.code != 401 || oldLogin.problem(t).Code != "AUTH_2FA_INVALID" {
		t.Fatalf("old recovery code login=%d %s", oldLogin.code, oldLogin.body)
	}

	// 用恢复码关闭 2FA，其他会话被吊销
	disable := ts.do(http.MethodPost, "/api/users/2fa/disable", requestOptions{
		body:   map[string]any{"password": "alice-pass-123", "code": regenBody.RecoveryCodes[0]},
		cookie: cookieA,
	})
	if disable.code != 200 {
		t.Fatalf("disable via recovery=%d %s", disable.code, disable.body)
	}
	var disabled map[string]any
	disable.json(t, &disabled)
	if disabled["twoFactorEnabled"] != false {
		t.Fatalf("2fa still enabled: %+v", disabled)
	}
	if res := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: cookieC}); res.code != 401 {
		t.Fatalf("old session after disable=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodGet, "/api/users/2fa/recovery-codes", requestOptions{cookie: cookieA}); res.code != 400 {
		t.Fatalf("recovery codes after disable=%d %s", res.code, res.body)
	}
	loginAfter := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "alice3", "password": "alice-pass-123"},
	})
	if loginAfter.code != 200 {
		t.Fatalf("login after disable=%d %s", loginAfter.code, loginAfter.body)
	}
}

func TestLimitsAndAvatarErrors(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	cookie, _ := ts.login("admin", testAdminPassword)
	limits := ts.do(http.MethodGet, "/api/users/limits", requestOptions{cookie: cookie})
	if limits.code != 200 {
		t.Fatalf("limits=%d %s", limits.code, limits.body)
	}
	var body map[string]any
	limits.json(t, &body)
	cfg := ts.store.Get()
	if int(body["bulk"].(float64)) != cfg.Limits.Bulk ||
		int(body["clipboardMaxMb"].(float64)) != cfg.Limits.Clipboard.MaxMb ||
		int(body["notificationsMax"].(float64)) != cfg.Limits.Notifications.Max ||
		int(body["tasksHistory"].(float64)) != cfg.Limits.Tasks.History ||
		int(body["sshHosts"].(float64)) != cfg.Limits.SSH.Hosts ||
		int(body["sshGroups"].(float64)) != cfg.Limits.SSH.Groups ||
		int(body["sshMaxTerminalSessionsPerUser"].(float64)) != cfg.SSH.MaxTerminalSessionsPerUser ||
		int(body["sshTerminalHeartbeatIntervalSeconds"].(float64)) != cfg.SSH.TerminalHeartbeatIntervalSeconds ||
		int64(body["avatarMaxBytes"].(float64)) != cfg.Uploads.Avatar ||
		int64(body["musicCoverMaxBytes"].(float64)) != cfg.Uploads.MusicCover {
		t.Fatalf("limits body=%+v", body)
	}

	// 头像参数与文件校验
	badUser := ts.do(http.MethodGet, "/api/users/avatar/not-a-ulid", requestOptions{cookie: cookie})
	if badUser.code != 400 || badUser.problem(t).Detail != "参数：用户标识不正确" {
		t.Fatalf("bad avatar user=%d %s", badUser.code, badUser.body)
	}
	unknownUser := ts.do(http.MethodGet, "/api/users/avatar/01ARZ3NDEKTSV4RRFFQ69G5FAV", requestOptions{cookie: cookie})
	if unknownUser.code != 404 || unknownUser.problem(t).Detail != "头像不存在" {
		t.Fatalf("unknown avatar user=%d %s", unknownUser.code, unknownUser.body)
	}
	noFile := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:      cookie,
		rawBody:     []byte(""),
		contentType: "multipart/form-data; boundary=xxx",
	})
	if noFile.code != 400 || noFile.problem(t).Detail != "请选择图片" {
		t.Fatalf("no file avatar=%d %s", noFile.code, noFile.body)
	}
	garbage := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:    cookie,
		multipart: &multipartPayload{field: "file", filename: "a.bin", mime: "application/octet-stream", data: []byte("not image")},
	})
	if garbage.code != 400 || garbage.problem(t).Detail != "无法识别图片格式" {
		t.Fatalf("garbage avatar=%d %s", garbage.code, garbage.body)
	}
	svg := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:    cookie,
		multipart: &multipartPayload{field: "file", filename: "a.svg", mime: "image/svg+xml", data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
	})
	if svg.code != 400 || svg.problem(t).Code != "UNSUPPORTED_IMAGE_FORMAT" {
		t.Fatalf("svg avatar=%d %s", svg.code, svg.body)
	}
	mismatch := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:    cookie,
		multipart: &multipartPayload{field: "file", filename: "a.gif", mime: "image/gif", data: decodePNG(t)},
	})
	if mismatch.code != 400 || mismatch.problem(t).Code != "UNSUPPORTED_IMAGE_FORMAT" {
		t.Fatalf("mismatch avatar=%d %s", mismatch.code, mismatch.body)
	}
	// 超过配置上限
	if _, err := ts.store.Update(func(c *config.FileConfig) error {
		c.Uploads.Avatar = 100
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	big := append(decodePNG(t), make([]byte, 60)...)
	tooBig := ts.do(http.MethodPost, "/api/users/avatar", requestOptions{
		cookie:    cookie,
		multipart: &multipartPayload{field: "file", filename: "big.png", mime: "image/png", data: big},
	})
	if tooBig.code != 400 || tooBig.problem(t).Detail != "头像大小超过系统限制" {
		t.Fatalf("too big avatar=%d %s", tooBig.code, tooBig.body)
	}
}

func TestTrustProxyLoopbackAndCookieSecureModes(t *testing.T) {
	// loopback 模式下只有本机代理可信
	ts := newTestServer(t, testServerOptions{trustProxy: "loopback"})
	local := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "127.0.0.1:1234",
		headers:    map[string]string{"X-Forwarded-For": "203.0.113.50"},
	})
	if local.code != 200 {
		t.Fatalf("local login=%d", local.code)
	}
	var ip string
	if err := ts.db.SQL.QueryRow("SELECT ip FROM session ORDER BY created_at DESC LIMIT 1").Scan(&ip); err != nil {
		t.Fatal(err)
	}
	if ip != "203.0.113.50" {
		t.Fatalf("loopback forwarded ip=%q", ip)
	}
	remote := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.8:1234",
		headers:    map[string]string{"X-Forwarded-For": "203.0.113.51"},
	})
	if remote.code != 200 {
		t.Fatalf("remote login=%d", remote.code)
	}
	if err := ts.db.SQL.QueryRow("SELECT ip FROM session ORDER BY created_at DESC LIMIT 1").Scan(&ip); err != nil {
		t.Fatal(err)
	}
	if ip != "10.0.0.8" {
		t.Fatalf("untrusted remote ip=%q", ip)
	}

	// cookieSecure always / never
	always := newTestServer(t, testServerOptions{
		trustProxy: "off",
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Runtime.CookieSecure = "always"
			return nil
		},
	})
	alwaysRes := always.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "admin", "password": testAdminPassword},
	})
	var alwaysSid *http.Cookie
	for _, c := range alwaysRes.cookies {
		if c.Name == "sid" {
			alwaysSid = c
		}
	}
	if alwaysSid == nil || !alwaysSid.Secure {
		t.Fatalf("cookieSecure always should set Secure: %+v", alwaysSid)
	}
	never := newTestServer(t, testServerOptions{
		trustProxy: "1",
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Runtime.CookieSecure = "never"
			return nil
		},
	})
	neverRes := never.do(http.MethodPost, "/api/auth/login", requestOptions{
		body:       map[string]any{"username": "admin", "password": testAdminPassword},
		remoteAddr: "10.0.0.1:1234",
		headers:    map[string]string{"X-Forwarded-Proto": "https"},
	})
	var neverSid *http.Cookie
	for _, c := range neverRes.cookies {
		if c.Name == "sid" {
			neverSid = c
		}
	}
	if neverSid == nil || neverSid.Secure {
		t.Fatalf("cookieSecure never should not set Secure: %+v", neverSid)
	}
}

func TestLoginLimiterSkipSuccessAndRecreate(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Security.LoginWindowMinutes = 1
			cfg.Security.LoginMaxAttempts = 1
			return nil
		},
	})
	// 成功登录不计数
	for i := 0; i < 3; i++ {
		res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
			body: map[string]any{"username": "admin", "password": testAdminPassword},
		})
		if res.code != 200 {
			t.Fatalf("success login %d status=%d %s", i, res.code, res.body)
		}
	}
	// 第一次失败计数=1（未超过 limit=1）
	first := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "missing-user", "password": "wrong"},
	})
	if first.code != 401 {
		t.Fatalf("first failure=%d", first.code)
	}
	second := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "missing-user", "password": "wrong"},
	})
	if second.code != 429 {
		t.Fatalf("second failure should be limited: %d %s", second.code, second.body)
	}
	// 修改配置后重建限流器，旧计数清空
	if _, err := ts.store.Update(func(cfg *config.FileConfig) error {
		cfg.Security.LoginWindowMinutes = 2
		cfg.Security.LoginMaxAttempts = 3
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	afterChange := ts.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": "other-missing", "password": "wrong"},
	})
	if afterChange.code != 401 {
		t.Fatalf("after config change should not be limited: %d %s", afterChange.code, afterChange.body)
	}
}

func TestAccessLogSkipsStaticAssets(t *testing.T) {
	ts := newTestServer(t, testServerOptions{withObserver: true})
	before := ts.logs.Len()
	static := ts.do(http.MethodGet, "/assets/app-12345678.js", requestOptions{})
	if static.code != 200 {
		t.Fatalf("static mock status=%d", static.code)
	}
	if ts.logs.Len() != before {
		t.Fatalf("static asset should not be logged: before=%d after=%d", before, ts.logs.Len())
	}
	api := ts.do(http.MethodGet, "/api/health", requestOptions{})
	if api.code != 200 {
		t.Fatalf("health status=%d", api.code)
	}
	if ts.logs.Len() != before+1 {
		t.Fatalf("api request should be logged: before=%d after=%d", before, ts.logs.Len())
	}
}
