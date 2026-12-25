package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/httpapi"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	secretutil "github.com/zxecsm/haven/backend/internal/utils/secret"
)

func adminTestJSON(t *testing.T, res *response, dst any) {
	t.Helper()
	if res.code < 200 || res.code >= 300 {
		t.Fatalf("unexpected status %d body=%s", res.code, res.body)
	}
	res.json(t, dst)
}

func adminTestCreateUser(t *testing.T, ts *testServer, cookie, username, passwordVal, role string) map[string]any {
	t.Helper()
	body := map[string]any{"username": username, "password": passwordVal, "displayName": username}
	if role != "" {
		body["role"] = role
	}
	res := ts.do(http.MethodPost, "/api/admin/users", requestOptions{cookie: cookie, body: body})
	if res.code != http.StatusCreated {
		t.Fatalf("create user %s status=%d body=%s", username, res.code, res.body)
	}
	var out map[string]any
	res.json(t, &out)
	return out
}

func TestAdminStage6PermissionsOverviewMetricsResources(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	adminRow := ts.createUser("stage6_admin", "管理员", "admin6-pass-123", "admin", false)
	adminCookie, _ := ts.login("stage6_admin", "admin6-pass-123")
	memberRow := ts.createUser("stage6_member", "成员", "member6-pass-123", "member", false)
	memberCookie, _ := ts.login("stage6_member", "member6-pass-123")
	_ = adminRow
	_ = memberRow

	// 非管理员无法访问管理接口
	for _, path := range []string{"/api/admin/overview", "/api/admin/users", "/api/admin/logs", "/api/admin/runtime", "/api/admin/metrics", "/api/admin/resources"} {
		res := ts.do(http.MethodGet, path, requestOptions{cookie: memberCookie})
		if res.code != http.StatusForbidden {
			t.Fatalf("member %s status=%d body=%s", path, res.code, res.body)
		}
	}

	// 概览：超级管理员可见 dataDir；普通管理员被裁剪
	var superOverview map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/overview", requestOptions{cookie: superCookie}), &superOverview)
	if superOverview["host"] == nil || superOverview["app"] == nil {
		t.Fatalf("overview missing fields: %v", superOverview)
	}
	if superOverview["server"].(map[string]any)["dataDir"] == "" {
		t.Fatalf("superadmin dataDir should be visible: %v", superOverview["server"])
	}
	app := superOverview["app"].(map[string]any)
	for _, key := range []string{"notesTrashed", "imagesTrashed", "bookmarksTrashed", "musicTracksTrashed", "wallpapersTrashed", "tasksDone", "libraryBlobs", "libraryBytes", "libraryReclaimableBlobs", "libraryReclaimableBytes", "onlineUsers", "connections"} {
		if _, ok := app[key].(float64); !ok {
			t.Fatalf("overview app.%s=%v", key, app[key])
		}
	}
	if _, ok := superOverview["series"].([]any); !ok {
		t.Fatalf("overview series=%v", superOverview["series"])
	}
	if _, ok := superOverview["requests"].(map[string]any); !ok {
		t.Fatalf("overview requests=%v", superOverview["requests"])
	}
	if _, ok := superOverview["logs"].(map[string]any); !ok {
		t.Fatalf("overview logs=%v", superOverview["logs"])
	}

	var adminOverview map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/overview", requestOptions{cookie: adminCookie}), &adminOverview)
	if adminOverview["server"].(map[string]any)["dataDir"] != "" {
		t.Fatalf("admin dataDir should be trimmed: %v", adminOverview["server"])
	}
	if disk, ok := adminOverview["disk"].(map[string]any); ok && disk["path"] != "" {
		t.Fatalf("admin disk path should be trimmed: %v", disk)
	}

	// runtime：普通管理员不返回 dataDir
	var superRuntime map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/runtime", requestOptions{cookie: superCookie}), &superRuntime)
	if _, ok := superRuntime["dataDir"]; !ok {
		t.Fatalf("superadmin runtime should include dataDir: %v", superRuntime)
	}
	if superRuntime["restartEnabled"] != false {
		t.Fatalf("restartEnabled should be false: %v", superRuntime)
	}
	if superRuntime["pid"].(float64) <= 0 || superRuntime["port"].(float64) < 0 {
		t.Fatalf("runtime info invalid: %v", superRuntime)
	}
	var adminRuntime map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/runtime", requestOptions{cookie: adminCookie}), &adminRuntime)
	if _, ok := adminRuntime["dataDir"]; ok {
		t.Fatalf("admin runtime should hide dataDir: %v", adminRuntime)
	}

	// metrics / resources
	var metrics map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/metrics", requestOptions{cookie: adminCookie}), &metrics)
	requests, ok := metrics["requests"].(map[string]any)
	if !ok {
		t.Fatalf("metrics requests missing: %v", metrics)
	}
	for _, key := range []string{"startedAt", "total", "inFlight", "status2xx", "status3xx", "status4xx", "status5xx", "errorRate", "avgMs", "p95Ms"} {
		if _, ok := requests[key].(float64); !ok {
			t.Fatalf("metrics requests.%s=%v", key, requests[key])
		}
		if _, ok := metrics[key].(float64); !ok {
			t.Fatalf("metrics flat.%s=%v", key, metrics[key])
		}
	}
	series, ok := metrics["series"].([]any)
	if !ok || len(series) == 0 {
		t.Fatalf("metrics series=%v", metrics["series"])
	}
	sample := series[0].(map[string]any)
	for _, key := range []string{"time", "cpu", "memory", "hostCpu", "hostMemory", "hostSwap", "disk", "requests", "errors"} {
		if _, ok := sample[key].(float64); !ok {
			t.Fatalf("metrics sample.%s=%v", key, sample[key])
		}
	}
	var resources map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/resources", requestOptions{cookie: adminCookie}), &resources)
	for _, key := range []string{"at", "totalMem", "availableMem", "swapTotal", "swapFree", "cpuUsage"} {
		if _, ok := resources[key].(float64); !ok {
			t.Fatalf("resources.%s=%v", key, resources[key])
		}
	}
	if _, ok := resources["disk"]; !ok {
		t.Fatalf("resources disk field missing: %v", resources)
	}

	// vacuum 仅超级管理员
	if res := ts.do(http.MethodPost, "/api/admin/vacuum", requestOptions{cookie: adminCookie}); res.code != http.StatusForbidden {
		t.Fatalf("admin vacuum status=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/vacuum", requestOptions{cookie: memberCookie}); res.code != http.StatusForbidden {
		t.Fatalf("member vacuum status=%d %s", res.code, res.body)
	}
	var vacuum map[string]any
	adminTestJSON(t, ts.do(http.MethodPost, "/api/admin/vacuum", requestOptions{cookie: superCookie}), &vacuum)
	for _, key := range []string{"beforeBytes", "afterBytes", "freedBytes", "durationMs"} {
		if _, ok := vacuum[key].(float64); !ok {
			t.Fatalf("vacuum.%s=%v", key, vacuum[key])
		}
	}

	// 页面重启：默认未开启
	if res := ts.do(http.MethodPost, "/api/admin/server/restart", requestOptions{cookie: superCookie}); res.code != http.StatusForbidden ||
		res.problem(t).Detail != "当前部署未开启页面重启，请手动重启服务" {
		t.Fatalf("restart disabled=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/server/restart", requestOptions{cookie: adminCookie}); res.code != http.StatusForbidden {
		t.Fatalf("admin restart status=%d %s", res.code, res.body)
	}
}

func TestAdminStage6RestartEnabledAndCooldown(t *testing.T) {
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off", AllowRestart: true, NodeEnv: "test"}
	ts := newTestServer(t, testServerOptions{env: &env})
	cookie, _ := ts.login("admin", testAdminPassword)
	called := 0
	httpapi.SetRestartHandler(func() { called++ })
	t.Cleanup(func() { httpapi.ResetRestartStateForTest() })

	var runtimeInfo map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/runtime", requestOptions{cookie: cookie}), &runtimeInfo)
	if runtimeInfo["restartEnabled"] != true || runtimeInfo["env"] != "test" ||
		runtimeInfo["version"] != "1.0.0" || !strings.HasPrefix(runtimeInfo["goVersion"].(string), "go") {
		t.Fatalf("runtime info=%v", runtimeInfo)
	}
	res := ts.do(http.MethodPost, "/api/admin/server/restart", requestOptions{cookie: cookie})
	if res.code != http.StatusAccepted {
		t.Fatalf("restart status=%d body=%s", res.code, res.body)
	}
	var body map[string]any
	res.json(t, &body)
	if body["ok"] != true || body["restarting"] != true {
		t.Fatalf("restart body=%v", body)
	}
	if called != 1 {
		t.Fatalf("restart handler called=%d", called)
	}
	cooldown := ts.do(http.MethodPost, "/api/admin/server/restart", requestOptions{cookie: cookie})
	if cooldown.code != http.StatusConflict || cooldown.problem(t).Detail != "服务正在重启，请稍后再试" {
		t.Fatalf("cooldown=%d %s", cooldown.code, cooldown.body)
	}
}

func TestAdminStage6SecretKeyRotate(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	adminRow := ts.createUser("rotate_admin", "管理员", "rotate-admin-pass", "admin", false)
	adminCookie, _ := ts.login("rotate_admin", "rotate-admin-pass")
	_ = adminRow

	cfg := ts.store.Get()
	keys := cfg.SecretKeys
	sshEnc, err := secretutil.Encrypt(map[string]any{"password": "rotate-secret"}, keys.Current, keys.Keys)
	if err != nil {
		t.Fatal(err)
	}
	sshID := id.New()
	if _, err := ts.db.SQL.ExecContext(context.Background(),
		`INSERT INTO ssh_host (id, user_id, group_id, title, host, port, username, auth_type, secret, sort_order, created_at, updated_at)
		 VALUES (?, ?, NULL, 'rotate-test', '127.0.0.1', 22, 'tester', 'password', ?, 0, ?, ?)`,
		sshID, adminRow.ID, sshEnc, time.Now().UnixMilli(), time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	subEnc, err := secretutil.Encrypt(map[string]any{"password": "sub-pass"}, keys.Current, keys.Keys)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := ts.db.SQL.ExecContext(context.Background(),
		`INSERT INTO music_subsonic_account (user_id, password_enc, enabled, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`,
		adminRow.ID, subEnc, now, now); err != nil {
		t.Fatal(err)
	}

	if res := ts.do(http.MethodPost, "/api/admin/secret-key/rotate", requestOptions{cookie: adminCookie}); res.code != http.StatusForbidden {
		t.Fatalf("admin rotate status=%d %s", res.code, res.body)
	}
	var rotated struct {
		KeyID       string `json:"keyId"`
		Reencrypted int    `json:"reencrypted"`
	}
	adminTestJSON(t, ts.do(http.MethodPost, "/api/admin/secret-key/rotate", requestOptions{cookie: superCookie}), &rotated)
	if rotated.KeyID == "" || rotated.KeyID == cfg.SecretKeys.Current {
		t.Fatalf("rotated keyId=%q old=%q", rotated.KeyID, cfg.SecretKeys.Current)
	}
	if rotated.Reencrypted < 2 {
		t.Fatalf("reencrypted=%d want >=2", rotated.Reencrypted)
	}
	nextCfg := ts.store.Get()
	if nextCfg.SecretKeys.Current != rotated.KeyID || len(nextCfg.SecretKeys.Keys) != 1 {
		t.Fatalf("config secret keys not rotated: %+v", nextCfg.SecretKeys)
	}
	var sshSecret string
	if err := ts.db.SQL.QueryRow("SELECT secret FROM ssh_host WHERE id = ?", sshID).Scan(&sshSecret); err != nil {
		t.Fatal(err)
	}
	decrypted, err := secretutil.Decrypt[map[string]any](sshSecret, nextCfg.SecretKeys.Keys)
	if err != nil || decrypted["password"] != "rotate-secret" {
		t.Fatalf("ssh secret decrypt=%v err=%v", decrypted, err)
	}
	var subSecret string
	if err := ts.db.SQL.QueryRow("SELECT password_enc FROM music_subsonic_account WHERE user_id = ?", adminRow.ID).Scan(&subSecret); err != nil {
		t.Fatal(err)
	}
	subDecrypted, err := secretutil.Decrypt[map[string]any](subSecret, nextCfg.SecretKeys.Keys)
	if err != nil || subDecrypted["password"] != "sub-pass" {
		t.Fatalf("subsonic secret decrypt=%v err=%v", subDecrypted, err)
	}
}

func TestAdminStage6UsersCRUDAndProtections(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	superRow, _ := ts.db.Users.FindByUsername(context.Background(), "admin")

	// 创建管理员 / 普通成员
	admin2 := adminTestCreateUser(t, ts, superCookie, "stage6_admin2", "admin2-pass-123", "admin")
	admin2Cookie, _ := ts.login("stage6_admin2", "admin2-pass-123")
	if admin2["role"] != "admin" || admin2["status"] != "active" {
		t.Fatalf("created admin=%v", admin2)
	}
	member := adminTestCreateUser(t, ts, admin2Cookie, "stage6_member2", "member2-pass-123", "member")
	memberID := member["id"].(string)
	// 普通管理员不能创建管理员
	if res := ts.do(http.MethodPost, "/api/admin/users", requestOptions{cookie: admin2Cookie, body: map[string]any{
		"username": "stage6_admin3", "password": "admin3-pass-123", "role": "admin",
	}}); res.code != http.StatusForbidden || res.problem(t).Detail != "只有超级管理员可以创建管理员" {
		t.Fatalf("admin create admin=%d %s", res.code, res.body)
	}
	// 用户名 / 密码校验 & 重复
	for _, body := range []map[string]any{
		{"username": "中文用户", "password": "member-pass-123"},
		{"username": "bad-name", "password": "member-pass-123"},
		{"username": "ok_name", "password": "123"},
	} {
		if res := ts.do(http.MethodPost, "/api/admin/users", requestOptions{cookie: superCookie, body: body}); res.code != http.StatusBadRequest {
			t.Fatalf("invalid create body=%v status=%d %s", body, res.code, res.body)
		}
	}
	if res := ts.do(http.MethodPost, "/api/admin/users", requestOptions{cookie: superCookie, body: map[string]any{
		"username": "stage6_member2", "password": "member2-pass-123",
	}}); res.code != http.StatusConflict {
		t.Fatalf("duplicate user=%d %s", res.code, res.body)
	}

	// 列表搜索 / 分页 / 游标 / 非法游标
	var searched struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/users?q=stage6_member2", requestOptions{cookie: superCookie}), &searched)
	if len(searched.Items) != 1 || searched.Items[0]["id"] != memberID || searched.Items[0]["status"] != "active" {
		t.Fatalf("searched=%+v", searched)
	}
	var firstPage struct {
		Items      []map[string]any `json:"items"`
		Total      int              `json:"total"`
		Page       int              `json:"page"`
		PageSize   int              `json:"pageSize"`
		NextCursor *string          `json:"nextCursor"`
		Summary    map[string]any   `json:"summary"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/users?page=1&pageSize=1", requestOptions{cookie: superCookie}), &firstPage)
	if len(firstPage.Items) != 1 || firstPage.PageSize != 1 || firstPage.NextCursor == nil || *firstPage.NextCursor == "" {
		t.Fatalf("first page=%+v", firstPage)
	}
	for _, key := range []string{"total", "active", "disabled", "admins", "online"} {
		if _, ok := firstPage.Summary[key].(float64); !ok {
			t.Fatalf("summary.%s=%v", key, firstPage.Summary[key])
		}
	}
	var cursorPage struct {
		Items      []map[string]any `json:"items"`
		Total      int              `json:"total"`
		Page       int              `json:"page"`
		NextCursor *string          `json:"nextCursor"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/users?limit=1&cursor="+*firstPage.NextCursor, requestOptions{cookie: superCookie}), &cursorPage)
	if len(cursorPage.Items) != 1 || cursorPage.Items[0]["id"] == firstPage.Items[0]["id"] || cursorPage.Total != firstPage.Total || cursorPage.Page != 1 {
		t.Fatalf("cursor page=%+v first=%+v", cursorPage, firstPage)
	}
	badCursor := ts.do(http.MethodGet, "/api/admin/users?limit=1&cursor=bad-cursor", requestOptions{cookie: superCookie})
	if badCursor.code != http.StatusBadRequest || badCursor.problem(t).Code != "CURSOR_INVALID" {
		t.Fatalf("bad cursor=%d %s", badCursor.code, badCursor.body)
	}

	// 权限边界：管理员不能操作其他管理员 / 超级管理员
	otherAdmin := adminTestCreateUser(t, ts, superCookie, "stage6_admin3", "admin3-pass-123", "admin")
	otherAdminID := otherAdmin["id"].(string)
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+otherAdminID+"/status", requestOptions{cookie: admin2Cookie, body: map[string]any{"status": "disabled"}}); res.code != http.StatusForbidden || res.problem(t).Detail != "管理员不能操作其他管理员" {
		t.Fatalf("admin other admin=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/users/"+otherAdminID+"/password", requestOptions{cookie: admin2Cookie, body: map[string]any{"password": "new-pass-123"}}); res.code != http.StatusForbidden {
		t.Fatalf("admin reset other admin=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodDelete, "/api/admin/users/"+superRow.ID, requestOptions{cookie: admin2Cookie}); res.code != http.StatusForbidden || res.problem(t).Detail != "不能操作超级管理员" {
		t.Fatalf("admin delete super=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+superRow.ID+"/status", requestOptions{cookie: admin2Cookie, body: map[string]any{"status": "disabled"}}); res.code != http.StatusForbidden {
		t.Fatalf("admin disable super=%d %s", res.code, res.body)
	}
	// 超级管理员不可删除/停用自己
	if res := ts.do(http.MethodDelete, "/api/admin/users/"+superRow.ID, requestOptions{cookie: superCookie}); res.code != http.StatusBadRequest {
		t.Fatalf("super delete self=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+superRow.ID+"/status", requestOptions{cookie: superCookie, body: map[string]any{"status": "disabled"}}); res.code != http.StatusBadRequest {
		t.Fatalf("super disable self=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+superRow.ID+"/role", requestOptions{cookie: superCookie, body: map[string]any{"role": "member"}}); res.code != http.StatusForbidden || res.problem(t).Detail != "不能修改超级管理员的角色" {
		t.Fatalf("super role self=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/users/"+otherAdminID+"/transfer-superadmin", requestOptions{cookie: superCookie, body: map[string]any{}}); res.code != http.StatusForbidden || res.problem(t).Detail != "超级管理员不允许转移" {
		t.Fatalf("transfer superadmin=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/users/"+otherAdminID+"/transfer-superadmin", requestOptions{cookie: admin2Cookie, body: map[string]any{}}); res.code != http.StatusForbidden || res.problem(t).Detail != "超级管理员不允许转移" {
		t.Fatalf("admin transfer superadmin=%d %s", res.code, res.body)
	}

	// 禁用/启用/重置密码/2FA
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/status", requestOptions{cookie: superCookie, body: map[string]any{"status": "disabled"}}); res.code != http.StatusOK {
		t.Fatalf("disable=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{body: map[string]any{"username": "stage6_member2", "password": "member2-pass-123"}}); res.code != http.StatusUnauthorized {
		t.Fatalf("disabled login=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/status", requestOptions{cookie: superCookie, body: map[string]any{"status": "disabled"}}); res.code != http.StatusBadRequest {
		t.Fatalf("disable twice=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/status", requestOptions{cookie: superCookie, body: map[string]any{"status": "active"}}); res.code != http.StatusOK {
		t.Fatalf("enable=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/admin/users/"+memberID+"/password", requestOptions{cookie: superCookie, body: map[string]any{"password": "new-member-pass"}}); res.code != http.StatusOK {
		t.Fatalf("reset password=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{body: map[string]any{"username": "stage6_member2", "password": "member2-pass-123"}}); res.code != http.StatusUnauthorized {
		t.Fatalf("old password login=%d %s", res.code, res.body)
	}
	if res := ts.do(http.MethodPost, "/api/auth/login", requestOptions{body: map[string]any{"username": "stage6_member2", "password": "new-member-pass"}}); res.code != http.StatusOK {
		t.Fatalf("new password login=%d %s", res.code, res.body)
	}
	// 2FA reset
	if _, err := ts.db.Users.SetTwoFactor(context.Background(), memberID, "JBSWY3DPEHPK3PXP", true); err != nil {
		t.Fatal(err)
	}
	if res := ts.do(http.MethodPost, "/api/admin/users/"+memberID+"/2fa/reset", requestOptions{cookie: superCookie}); res.code != http.StatusOK {
		t.Fatalf("reset 2fa=%d %s", res.code, res.body)
	}
	row, _ := ts.db.Users.FindByID(context.Background(), memberID)
	if row == nil || row.TwoFAEnabled != 0 || row.TwoFASecret != "" {
		t.Fatalf("2fa not reset: %+v", row)
	}

	// 会话查看/吊销
	memberCookie, _ := ts.login("stage6_member2", "new-member-pass")
	var sessions struct {
		Items []map[string]any `json:"items"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/users/"+memberID+"/sessions", requestOptions{cookie: superCookie}), &sessions)
	if len(sessions.Items) < 1 {
		t.Fatalf("sessions=%+v", sessions)
	}
	if sessions.Items[0]["current"] != false {
		t.Fatalf("admin session list should mark current=false: %+v", sessions.Items[0])
	}
	firstSessionID := sessions.Items[0]["id"].(string)
	if res := ts.do(http.MethodDelete, "/api/admin/users/"+memberID+"/sessions/"+firstSessionID, requestOptions{cookie: superCookie}); res.code != http.StatusNoContent {
		t.Fatalf("revoke session=%d %s", res.code, res.body)
	}
	memberCookie, _ = ts.login("stage6_member2", "new-member-pass")
	var revoked struct {
		Revoked int `json:"revoked"`
	}
	adminTestJSON(t, ts.do(http.MethodDelete, "/api/admin/users/"+memberID+"/sessions", requestOptions{cookie: superCookie}), &revoked)
	if revoked.Revoked < 1 {
		t.Fatalf("revoked=%d", revoked.Revoked)
	}
	if res := ts.do(http.MethodGet, "/api/users/me", requestOptions{cookie: memberCookie}); res.code != http.StatusUnauthorized {
		t.Fatalf("member after revoke=%d %s", res.code, res.body)
	}

	// 角色修改
	if res := ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/role", requestOptions{cookie: admin2Cookie, body: map[string]any{"role": "admin"}}); res.code != http.StatusForbidden || res.problem(t).Detail != "只有超级管理员可以修改角色" {
		t.Fatalf("admin set role=%d %s", res.code, res.body)
	}
	var changedRole map[string]any
	adminTestJSON(t, ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/role", requestOptions{cookie: superCookie, body: map[string]any{"role": "admin"}}), &changedRole)
	if changedRole["role"] != "admin" {
		t.Fatalf("changed role=%v", changedRole)
	}
	changedRole = nil
	adminTestJSON(t, ts.do(http.MethodPatch, "/api/admin/users/"+memberID+"/role", requestOptions{cookie: superCookie, body: map[string]any{"role": "member"}}), &changedRole)
	if changedRole["role"] != "member" {
		t.Fatalf("changed role back=%v", changedRole)
	}

	// 批量操作 + 物理删除目录
	first := adminTestCreateUser(t, ts, superCookie, "stage6_batch1", "batch1-pass-123", "member")["id"].(string)
	second := adminTestCreateUser(t, ts, superCookie, "stage6_batch2", "batch2-pass-123", "member")["id"].(string)
	firstFiles := ts.paths.UserFilesRoot(first)
	if err := os.MkdirAll(filepath.Join(firstFiles, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	firstThumbs := filepath.Join(ts.paths.ThumbnailsDir, first)
	if err := os.MkdirAll(firstThumbs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(firstThumbs, "file.webp"), []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}
	avatarThumb := filepath.Join(ts.paths.AvatarsThumbDir, first+"-123-64.webp")
	if err := os.WriteFile(avatarThumb, []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}
	var batch struct {
		Updated int              `json:"updated"`
		Skipped []map[string]any `json:"skipped"`
	}
	adminTestJSON(t, ts.do(http.MethodPost, "/api/admin/users/batch", requestOptions{cookie: superCookie, body: map[string]any{
		"action": "disable", "ids": []string{first, second, first},
	}}), &batch)
	if batch.Updated != 2 || len(batch.Skipped) != 0 {
		t.Fatalf("batch disable=%+v", batch)
	}
	batch = struct {
		Updated int              `json:"updated"`
		Skipped []map[string]any `json:"skipped"`
	}{}
	adminTestJSON(t, ts.do(http.MethodPost, "/api/admin/users/batch", requestOptions{cookie: superCookie, body: map[string]any{
		"action": "delete", "ids": []string{first, second, superRow.ID},
	}}), &batch)
	if batch.Updated != 2 || len(batch.Skipped) != 1 || batch.Skipped[0]["reason"] != "不能对自己执行该操作" {
		t.Fatalf("batch delete=%+v", batch)
	}
	if _, err := os.Stat(firstFiles); !os.IsNotExist(err) {
		t.Fatalf("user files dir not removed: %v", err)
	}
	if _, err := os.Stat(firstThumbs); !os.IsNotExist(err) {
		t.Fatalf("user thumbnails not removed: %v", err)
	}
	if _, err := os.Stat(avatarThumb); !os.IsNotExist(err) {
		t.Fatalf("avatar thumbnail not removed: %v", err)
	}
	if res := ts.do(http.MethodGet, "/api/admin/users?q=stage6_batch-", requestOptions{cookie: superCookie}); !strings.Contains(string(res.body), `"items":[]`) {
		t.Fatalf("batch users still listed: %s", res.body)
	}

	// 删除单个用户 204
	delID := adminTestCreateUser(t, ts, superCookie, "stage6_delete", "delete-pass-123", "member")["id"].(string)
	if res := ts.do(http.MethodDelete, "/api/admin/users/"+delID, requestOptions{cookie: superCookie}); res.code != http.StatusNoContent {
		t.Fatalf("delete user=%d %s", res.code, res.body)
	}
	if row, err := ts.db.Users.FindByID(context.Background(), delID); err != nil || row != nil {
		t.Fatalf("deleted user still exists row=%v err=%v", row, err)
	}
}

func TestAdminStage6LogsQueryStatsAndFilters(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)
	ts.createUser("stage6_member", "成员", testMemberPass, "member", false)
	memberCookie, _ := ts.login("stage6_member", testMemberPass)

	if err := os.MkdirAll(ts.paths.LogsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	lines := []string{
		fmt.Sprintf(`{"level":30,"time":%d,"msg":"request completed","req":{"id":"req-1","method":"GET","url":"/api/notes","query":{"page":"1"},"params":{},"ip":"10.0.0.1"},"res":{"statusCode":200},"responseTime":12.5,"userId":"u1","device":"Chrome"}`,
			now-4000),
		fmt.Sprintf(`{"level":40,"time":%d,"msg":"needle warn message","req":{"id":"req-2","method":"POST","url":"/api/bookmarks"},"res":{"statusCode":404},"data":{"keyword":"needle"}}`,
			now-3000),
		fmt.Sprintf(`{"level":50,"time":%d,"msg":"request errored","req":{"id":"req-3","method":"DELETE","url":"/api/files/list"},"res":{"statusCode":500},"err":{"type":"Error","message":"boom needle","stack":"Error: boom\n at x"}}`,
			now-2000),
		fmt.Sprintf(`{"level":"info","time":%q,"msg":"zap format line","method":"GET","url":"/api/health","status":200,"durationMs":3.25,"requestId":"z-1"}`,
			time.UnixMilli(now-1000).UTC().Format("2006-01-02T15:04:05.000Z0700")),
	}
	logPath := filepath.Join(ts.paths.LogsDir, "haven.log")
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 旧日志文件（>24h）只计入文件数/大小，不计入 errors1h/24h
	oldPath := filepath.Join(ts.paths.LogsDir, "haven-old.log")
	oldLine := fmt.Sprintf(`{"level":50,"time":%d,"msg":"old error"}`, now-48*3600*1000)
	if err := os.WriteFile(oldPath, []byte(oldLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldPath, oldTime, oldTime)

	if res := ts.do(http.MethodGet, "/api/admin/logs", requestOptions{cookie: memberCookie}); res.code != http.StatusForbidden {
		t.Fatalf("member logs=%d %s", res.code, res.body)
	}
	var logs struct {
		Items      []map[string]any `json:"items"`
		HasMore    bool             `json:"hasMore"`
		NextBefore *int64           `json:"nextBefore"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/logs?limit=3", requestOptions{cookie: superCookie}), &logs)
	if len(logs.Items) != 3 || !logs.HasMore || logs.NextBefore == nil {
		t.Fatalf("logs page=%+v", logs)
	}
	if logs.Items[0]["msg"] != "zap format line" || logs.Items[0]["level"] != "info" {
		t.Fatalf("newest item=%+v", logs.Items[0])
	}
	if logs.Items[1]["msg"] != "boom needle" || logs.Items[1]["level"] != "error" {
		t.Fatalf("error item=%+v", logs.Items[1])
	}
	data := logs.Items[1]["data"].(map[string]any)
	if data["err"].(map[string]any)["type"] != "Error" {
		t.Fatalf("compact err=%+v", data)
	}
	// 翻页 before
	nextBefore := *logs.NextBefore
	var older struct {
		Items      []map[string]any `json:"items"`
		HasMore    bool             `json:"hasMore"`
		NextBefore *int64           `json:"nextBefore"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, fmt.Sprintf("/api/admin/logs?limit=3&before=%d", nextBefore), requestOptions{cookie: superCookie}), &older)
	if len(older.Items) != 1 || older.Items[0]["id"].(string) == "" {
		t.Fatalf("older logs=%+v", older)
	}
	// levels 过滤（包含旧日志中的 error）
	var errorsOnly struct {
		Items []map[string]any `json:"items"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/logs?levels=error", requestOptions{cookie: superCookie}), &errorsOnly)
	if len(errorsOnly.Items) != 2 {
		t.Fatalf("levels filter=%+v", errorsOnly)
	}
	for _, item := range errorsOnly.Items {
		if item["level"] != "error" {
			t.Fatalf("levels filter returned level=%v", item["level"])
		}
	}
	// q 搜索
	var searchedLogs struct {
		Items []map[string]any `json:"items"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/logs?q=needle", requestOptions{cookie: superCookie}), &searchedLogs)
	if len(searchedLogs.Items) != 2 {
		t.Fatalf("q filter=%+v", searchedLogs)
	}
	// after live
	var live struct {
		Items   []map[string]any `json:"items"`
		HasMore bool             `json:"hasMore"`
	}
	adminTestJSON(t, ts.do(http.MethodGet, fmt.Sprintf("/api/admin/logs?after=%d", now-2500), requestOptions{cookie: superCookie}), &live)
	if len(live.Items) != 2 {
		t.Fatalf("after live=%+v", live)
	}
	// 非法 limit 400
	if res := ts.do(http.MethodGet, "/api/admin/logs?limit=999", requestOptions{cookie: superCookie}); res.code != http.StatusBadRequest {
		t.Fatalf("invalid limit=%d %s", res.code, res.body)
	}
	// 统计
	var stats map[string]any
	adminTestJSON(t, ts.do(http.MethodGet, "/api/admin/logs/stats", requestOptions{cookie: superCookie}), &stats)
	if stats["files"].(float64) != 2 || stats["errors1h"].(float64) != 1 || stats["errors24h"].(float64) != 1 || stats["size"].(float64) <= 0 {
		t.Fatalf("log stats=%+v", stats)
	}
}

const testMemberPass = "stage6-member-pass"
