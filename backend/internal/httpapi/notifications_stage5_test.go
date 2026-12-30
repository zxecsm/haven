package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type notifTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type notifTestResponse struct {
	Code   int
	Header http.Header
	Body   []byte
}

func (r notifTestResponse) mapBody(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("decode body: %v body=%s", err, r.Body)
	}
	return out
}

func (r notifTestResponse) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(r.Body, &p); err != nil {
		t.Fatalf("decode problem: %v body=%s", err, r.Body)
	}
	return p
}

type notifTestEnv struct {
	t      *testing.T
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine
	mu     sync.Mutex
	pushes []notifTestPush
}

type notifTestEnvOptions struct {
	updateConfig func(*config.FileConfig) error
}

func newNotifTestEnv(t *testing.T, opts notifTestEnvOptions) *notifTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, envCfg)
	if err != nil {
		t.Fatal(err)
	}
	if opts.updateConfig != nil {
		if _, err := store.Update(opts.updateConfig); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	env := &notifTestEnv{t: t, store: store, db: database}
	deps := Deps{
		Env:    envCfg,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
		DB:     database,
		PushToUser: func(userID, topic string, data any) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.pushes = append(env.pushes, notifTestPush{UserID: userID, Topic: topic, Data: data})
		},
	}
	env.state = newServerState(deps)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		env.state.session.attachUser(),
	)
	api := engine.Group("/api")
	env.state.registerNotificationRoutes(api)
	env.state.registerNotifyReceiveRoutes(api.Group("/s"))
	env.state.registerReminderRoutes(api)
	env.engine = engine
	return env
}

func (e *notifTestEnv) newUser(username, displayName, role string, superadmin bool) (*db.UserRow, string) {
	e.t.Helper()
	row, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     username,
		DisplayName:  displayName,
		PasswordHash: "x",
		Role:         role,
		IsSuperadmin: superadmin,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	sess, err := e.state.session.create(context.Background(), row.ID, sessionMeta{})
	if err != nil {
		e.t.Fatal(err)
	}
	return row, "sid=" + sess.Token
}

func (e *notifTestEnv) request(method, target, cookie string, raw []byte, contentType string, headers map[string]string) notifTestResponse {
	e.t.Helper()
	var reader io.Reader
	if raw != nil {
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return notifTestResponse{Code: res.StatusCode, Header: res.Header, Body: body}
}

func (e *notifTestEnv) doJSON(method, target, cookie string, body any) notifTestResponse {
	e.t.Helper()
	if body == nil {
		return e.request(method, target, cookie, nil, "", nil)
	}
	data, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.request(method, target, cookie, data, "application/json", nil)
}

func (e *notifTestEnv) pushesFor(userID, topic string) []map[string]any {
	e.mu.Lock()
	list := append([]notifTestPush(nil), e.pushes...)
	e.mu.Unlock()
	out := []map[string]any{}
	for _, item := range list {
		if item.UserID != userID || item.Topic != topic {
			continue
		}
		data, err := json.Marshal(item.Data)
		if err != nil {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (e *notifTestEnv) listNotifications(t *testing.T, cookie string) map[string]any {
	t.Helper()
	res := e.doJSON(http.MethodGet, "/api/notifications", cookie, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("list notifications status=%d body=%s", res.Code, res.Body)
	}
	return res.mapBody(t)
}

func notifTestItems(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	arr, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("items missing: %+v", body)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("bad item: %+v", item)
		}
		out = append(out, m)
	}
	return out
}

func notifWaitFor(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("等待超时")
}

func notifNum(t *testing.T, v any) float64 {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("not number: %#v", v)
	}
	return f
}

func TestNotifyStage5SettingsReceiveAndToken(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	admin, adminCookie := env.newUser("notif_admin", "管理员", "admin", true)
	alice, aliceCookie := env.newUser("notif_alice", "通知测试", "member", false)

	// 未登录
	unauth := env.doJSON(http.MethodGet, "/api/notifications/settings", "", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth settings status=%d", unauth.Code)
	}

	settings := env.doJSON(http.MethodGet, "/api/notifications/settings", adminCookie, nil)
	if settings.Code != http.StatusOK {
		t.Fatalf("get settings status=%d body=%s", settings.Code, settings.Body)
	}
	settingsBody := settings.mapBody(t)
	forward, ok := settingsBody["forward"].(map[string]any)
	if !ok {
		t.Fatalf("forward missing: %+v", settingsBody)
	}
	if forward["enabled"] != false || forward["method"] != "POST" || forward["contentType"] != "application/json" {
		t.Fatalf("default forward=%+v", forward)
	}
	kinds := forward["kinds"].([]any)
	if len(kinds) != 3 || kinds[0] != "chat" || kinds[1] != "presence" || kinds[2] != "reminder" {
		t.Fatalf("default kinds=%+v", kinds)
	}
	receive := settingsBody["receive"].(map[string]any)
	if receive["enabled"] != false || receive["token"] != "" {
		t.Fatalf("default receive=%+v", receive)
	}

	// zod 校验形状
	cases := []struct {
		name string
		body map[string]any
		code string
	}{
		{"enabled type", map[string]any{"forward": map[string]any{"enabled": "yes"}}, "VALIDATION_FAILED"},
		{"method enum", map[string]any{"forward": map[string]any{"method": "HEAD"}}, "VALIDATION_FAILED"},
		{"url too long", map[string]any{"forward": map[string]any{"url": strings.Repeat("a", 2001)}}, "VALIDATION_FAILED"},
		{"headers value", map[string]any{"forward": map[string]any{"headers": map[string]any{"x": 1}}}, "VALIDATION_FAILED"},
		{"kinds item", map[string]any{"forward": map[string]any{"kinds": []any{"chat", "bad"}}}, "VALIDATION_FAILED"},
		{"receive type", map[string]any{"receive": map[string]any{"enabled": "1"}}, "VALIDATION_FAILED"},
	}
	for _, tc := range cases {
		res := env.doJSON(http.MethodPut, "/api/notifications/settings", aliceCookie, tc.body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", tc.name, res.Code, res.Body)
		}
		p := res.problem(t)
		if p.Code != tc.code {
			t.Fatalf("%s code=%q want %q detail=%q", tc.name, p.Code, tc.code, p.Detail)
		}
	}

	// 业务校验
	business := []struct {
		name string
		body map[string]any
		code string
	}{
		{"empty kinds", map[string]any{"forward": map[string]any{"enabled": true, "url": "http://example.com/hook", "kinds": []any{}}}, "BAD_REQUEST"},
		{"missing url", map[string]any{"forward": map[string]any{"enabled": true}}, "BAD_REQUEST"},
		{"bad json body", map[string]any{"forward": map[string]any{"enabled": true, "url": "http://example.com/hook", "body": "{bad"}}, "BAD_REQUEST"},
		{"bad header name", map[string]any{"forward": map[string]any{"enabled": false, "headers": map[string]any{"bad name": "x"}}}, "BAD_REQUEST"},
		{"empty body post", map[string]any{"forward": map[string]any{"enabled": true, "url": "http://example.com/hook", "body": "  "}}, "BAD_REQUEST"},
	}
	for _, tc := range business {
		res := env.doJSON(http.MethodPut, "/api/notifications/settings", aliceCookie, tc.body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", tc.name, res.Code, res.Body)
		}
		if p := res.problem(t); p.Code != tc.code {
			t.Fatalf("%s code=%q want %q detail=%q", tc.name, p.Code, tc.code, p.Detail)
		}
	}

	// 开启收信生成 token
	enabled := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{"receive": map[string]any{"enabled": true}})
	if enabled.Code != http.StatusOK {
		t.Fatalf("enable receive status=%d body=%s", enabled.Code, enabled.Body)
	}
	token := enabled.mapBody(t)["receive"].(map[string]any)["token"].(string)
	if !notifyReceiveTokenRe.MatchString(token) {
		t.Fatalf("bad receive token %q", token)
	}
	// 再次开启不更换 token
	again := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{"receive": map[string]any{"enabled": true}})
	if again.mapBody(t)["receive"].(map[string]any)["token"] != token {
		t.Fatalf("token rotated unexpectedly")
	}
	// 旋转
	rotated := env.doJSON(http.MethodPost, "/api/notifications/settings/receive/rotate", adminCookie, nil)
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", rotated.Code, rotated.Body)
	}
	newToken := rotated.mapBody(t)["token"].(string)
	if newToken == "" || newToken == token {
		t.Fatalf("rotate token=%q old=%q", newToken, token)
	}
	if !notifTokenMatches(t, env, admin.ID, newToken) {
		t.Fatalf("rotated token not persisted")
	}

	oldRecv := env.request(http.MethodPost, "/api/s/"+token, "", []byte(`{"text":"old"}`), "application/json", nil)
	if oldRecv.Code != http.StatusForbidden {
		t.Fatalf("old token status=%d body=%s", oldRecv.Code, oldRecv.Body)
	}
	if p := oldRecv.problem(t); p.Code != "FORBIDDEN" {
		t.Fatalf("old token problem=%+v", p)
	}

	// 外部收信 JSON
	res := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"text":"外部消息","title":"外部标题"}`), "application/json", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("receive json status=%d body=%s", res.Code, res.Body)
	}
	recvBody := res.mapBody(t)
	if recvBody["ok"] != true || recvBody["id"] == "" {
		t.Fatalf("receive json body=%+v", recvBody)
	}
	list := env.listNotifications(t, adminCookie)
	items := notifTestItems(t, list)
	var external map[string]any
	for _, item := range items {
		if item["kind"] == "external" {
			external = item
			break
		}
	}
	if external == nil {
		t.Fatalf("external not found: %+v", items)
	}
	if external["title"] != "外部标题" || external["body"] != "外部消息" || external["refType"] != "external" {
		t.Fatalf("external item=%+v", external)
	}
	payload := external["payload"].(map[string]any)
	if payload["external"] != true || payload["source"] != "api" {
		t.Fatalf("external payload=%+v", payload)
	}

	// GET 查询参数 + silent
	getRes := env.request(http.MethodGet, "/api/s/"+newToken+"?text=查询消息&title=查询标题&silent=1", "", nil, "", nil)
	if getRes.Code != http.StatusOK {
		t.Fatalf("receive get status=%d body=%s", getRes.Code, getRes.Body)
	}
	list = env.listNotifications(t, adminCookie)
	for _, item := range notifTestItems(t, list) {
		if item["body"] == "查询消息" {
			if item["title"] != "查询标题" || item["payload"].(map[string]any)["silent"] != true {
				t.Fatalf("query external=%+v", item)
			}
		}
	}

	// 表单 + text/plain
	form := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte("text=表单消息&title=表单标题"), "application/x-www-form-urlencoded", nil)
	if form.Code != http.StatusOK {
		t.Fatalf("receive form status=%d body=%s", form.Code, form.Body)
	}
	plain := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte("纯文本消息"), "text/plain", nil)
	if plain.Code != http.StatusOK {
		t.Fatalf("receive text status=%d body=%s", plain.Code, plain.Body)
	}
	list = env.listNotifications(t, adminCookie)
	var sawForm, sawPlain bool
	for _, item := range notifTestItems(t, list) {
		if item["body"] == "表单消息" && item["title"] == "表单标题" {
			sawForm = true
		}
		if item["body"] == "纯文本消息" && item["title"] == "外部通知" {
			sawPlain = true
		}
	}
	if !sawForm || !sawPlain {
		t.Fatalf("form=%v plain=%v items=%+v", sawForm, sawPlain, list)
	}

	// 缺少 text
	empty := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"title":"无正文"}`), "application/json", nil)
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("empty text status=%d body=%s", empty.Code, empty.Body)
	}
	if p := empty.problem(t); p.Code != "BAD_REQUEST" || p.Detail != "text 不能为空" {
		t.Fatalf("empty text problem=%+v", p)
	}

	// 非法/未知 token
	shortTok := env.request(http.MethodGet, "/api/s/short", "", nil, "", nil)
	if shortTok.Code != http.StatusBadRequest {
		t.Fatalf("short token status=%d body=%s", shortTok.Code, shortTok.Body)
	}
	unknownTok := env.request(http.MethodPost, "/api/s/aaaaaaaaaaaaaaaaaaaaaaaa", "", []byte(`{"text":"x"}`), "application/json", nil)
	if unknownTok.Code != http.StatusForbidden {
		t.Fatalf("unknown token status=%d body=%s", unknownTok.Code, unknownTok.Body)
	}
	if p := unknownTok.problem(t); p.Code != "FORBIDDEN" || p.Detail != "收信接口未开启" {
		t.Fatalf("unknown token problem=%+v", p)
	}

	// 自己转发标记忽略
	beforeCount := len(notifTestItems(t, env.listNotifications(t, adminCookie)))
	selfRes := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"text":"循环消息"}`), "application/json", map[string]string{
		selfForwardHeader: selfForwardMarker(newToken),
	})
	if selfRes.Code != http.StatusOK || selfRes.mapBody(t)["ignored"] != true {
		t.Fatalf("self forward resp=%d %s", selfRes.Code, selfRes.Body)
	}
	if got := len(notifTestItems(t, env.listNotifications(t, adminCookie))); got != beforeCount {
		t.Fatalf("self forward created notification: %d -> %d", beforeCount, got)
	}
	// 同实例另一用户的标记不会误判
	otherRes := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"text":"跨用户消息"}`), "application/json", map[string]string{
		selfForwardHeader: selfForwardMarker("another-user-token"),
	})
	if otherRes.Code != http.StatusOK || otherRes.mapBody(t)["ignored"] != nil || otherRes.mapBody(t)["id"] == nil {
		t.Fatalf("other marker resp=%d %s", otherRes.Code, otherRes.Body)
	}
	// 转发跳数达到上限忽略
	hopRes := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"text":"跳数上限"}`), "application/json", map[string]string{
		forwardHopHeader: "3",
	})
	if hopRes.Code != http.StatusOK || hopRes.mapBody(t)["ignored"] != true {
		t.Fatalf("hop limit resp=%d %s", hopRes.Code, hopRes.Body)
	}

	// 关闭后统一 403
	disabled := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{"receive": map[string]any{"enabled": false}})
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable status=%d body=%s", disabled.Code, disabled.Body)
	}
	closed := env.request(http.MethodPost, "/api/s/"+newToken, "", []byte(`{"text":"关闭后"}`), "application/json", nil)
	if closed.Code != http.StatusForbidden {
		t.Fatalf("disabled receive status=%d body=%s", closed.Code, closed.Body)
	}
	_ = alice
}

func notifTokenMatches(t *testing.T, env *notifTestEnv, userID, token string) bool {
	t.Helper()
	row, err := env.db.Users.FindByID(context.Background(), userID)
	if err != nil || row == nil {
		t.Fatalf("find user: %v", err)
	}
	return row.ReceiveToken == token
}

func TestNotifyStage5ListMergeMarkTrimPagination(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Limits.Notifications.Max = 4
			return nil
		},
	})
	admin, adminCookie := env.newUser("notif_list_admin", "管理员", "admin", true)
	_ = admin

	// push + notify 事件形状 + friend/chat 合并
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "friend", Title: "通知测试 请求添加你为好友", Body: "好友申请",
		App: "chat", Payload: map[string]any{"tab": "requests"}, DedupeKey: "friend-request:x",
		RefType: "friend", RefID: "source-user-id",
	})
	pushes := env.pushesFor(admin.ID, "notify")
	if len(pushes) != 1 {
		t.Fatalf("notify pushes=%+v", pushes)
	}
	notice := pushes[0]["notification"].(map[string]any)
	if notice["kind"] != "friend" || notice["title"] != "通知测试 请求添加你为好友" || notice["app"] != "chat" {
		t.Fatalf("notify event=%+v", pushes[0])
	}
	if notice["payload"].(map[string]any)["tab"] != "requests" || notice["readAt"] != nil {
		t.Fatalf("notify payload=%+v", notice)
	}

	list := env.listNotifications(t, adminCookie)
	if notifNum(t, list["unread"]) != 1 {
		t.Fatalf("unread=%+v", list)
	}
	firstID := notifTestItems(t, list)[0]["id"].(string)
	readRes := env.doJSON(http.MethodPost, "/api/notifications/"+firstID+"/read", adminCookie, nil)
	if readRes.Code != http.StatusOK || notifNum(t, readRes.mapBody(t)["updated"]) != 1 {
		t.Fatalf("mark read=%d %s", readRes.Code, readRes.Body)
	}
	if notifNum(t, env.doJSON(http.MethodGet, "/api/notifications/unread", adminCookie, nil).mapBody(t)["count"]) != 0 {
		t.Fatalf("unread count after read should be 0")
	}
	// 再读同一 id 更新 0
	if notifNum(t, env.doJSON(http.MethodPost, "/api/notifications/"+firstID+"/read", adminCookie, nil).mapBody(t)["updated"]) != 0 {
		t.Fatalf("second read should update 0")
	}

	// 连续聊天合并
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "Alice", Body: "第一条", App: "chat",
		Payload:   map[string]any{"conversationId": "conv-1", "avatar": "/api/users/avatar/x"},
		DedupeKey: "chat:conv-1", RefType: "chat", RefID: "conv-1",
	})
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "Alice", Body: "第二条", App: "chat",
		Payload:   map[string]any{"conversationId": "conv-1", "avatar": "/api/users/avatar/x"},
		DedupeKey: "chat:conv-1", RefType: "chat", RefID: "conv-1",
	})
	list = env.listNotifications(t, adminCookie)
	if notifNum(t, list["unread"]) != 1 {
		t.Fatalf("merged unread=%+v", list)
	}
	var chatItem map[string]any
	for _, item := range notifTestItems(t, list) {
		if item["kind"] == "chat" {
			chatItem = item
		}
	}
	if chatItem == nil {
		t.Fatalf("chat notification missing: %+v", list)
	}
	if chatItem["title"] != "Alice" || chatItem["body"] != "第二条" || chatItem["refId"] != "conv-1" ||
		chatItem["payload"].(map[string]any)["conversationId"] != "conv-1" || chatItem["createdAt"] == nil {
		t.Fatalf("chat item=%+v", chatItem)
	}
	if notifNum(t, chatItem["updatedAt"]) < notifNum(t, chatItem["createdAt"]) {
		t.Fatalf("updatedAt<createdAt: %+v", chatItem)
	}

	// read-ref / read-kind / read-all
	chatID := chatItem["id"].(string)
	refRes := env.doJSON(http.MethodPost, "/api/notifications/read-ref", adminCookie, map[string]any{"kind": "chat", "refId": "conv-1"})
	if refRes.Code != http.StatusOK || notifNum(t, refRes.mapBody(t)["updated"]) != 1 {
		t.Fatalf("read-ref=%d %s", refRes.Code, refRes.Body)
	}
	if notifNum(t, env.doJSON(http.MethodGet, "/api/notifications/unread", adminCookie, nil).mapBody(t)["count"]) != 0 {
		t.Fatalf("unread after read-ref should be 0")
	}
	env.state.notificationPush(notificationPushInput{UserID: admin.ID, Kind: "chat", Title: "Alice", Body: "又来一条", App: "chat", DedupeKey: "chat:conv-1", RefType: "chat", RefID: "conv-1"})
	kindRes := env.doJSON(http.MethodPost, "/api/notifications/read-kind", adminCookie, map[string]any{"kind": "friend"})
	if kindRes.Code != http.StatusOK {
		t.Fatalf("read-kind=%d %s", kindRes.Code, kindRes.Body)
	}
	if notifNum(t, env.doJSON(http.MethodGet, "/api/notifications/unread", adminCookie, nil).mapBody(t)["count"]) != 1 {
		t.Fatalf("read-kind should not read chat")
	}
	allRes := env.doJSON(http.MethodPost, "/api/notifications/read-all", adminCookie, nil)
	if allRes.Code != http.StatusOK || notifNum(t, allRes.mapBody(t)["updated"]) < 1 {
		t.Fatalf("read-all=%d %s", allRes.Code, allRes.Body)
	}

	// 删除单条 / 清空
	delRes := env.doJSON(http.MethodDelete, "/api/notifications/"+chatID, adminCookie, nil)
	if delRes.Code != http.StatusNoContent {
		t.Fatalf("delete one=%d %s", delRes.Code, delRes.Body)
	}
	if env.doJSON(http.MethodDelete, "/api/notifications", adminCookie, nil).Code != http.StatusNoContent {
		t.Fatalf("clear status")
	}
	cleared := env.listNotifications(t, adminCookie)
	if len(notifTestItems(t, cleared)) != 0 || notifNum(t, cleared["unread"]) != 0 {
		t.Fatalf("clear left items=%+v", cleared)
	}

	// 游标分页（临时调大上限）
	if _, err := env.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notifications.Max = 1000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 35; i++ {
		env.state.notificationPush(notificationPushInput{
			UserID: admin.ID, Kind: "system", Title: fmt.Sprintf("分页通知 %d", i),
		})
	}
	first := env.doJSON(http.MethodGet, "/api/notifications?limit=30", adminCookie, nil)
	if first.Code != http.StatusOK {
		t.Fatalf("first page status=%d body=%s", first.Code, first.Body)
	}
	firstBody := first.mapBody(t)
	if len(notifTestItems(t, firstBody)) != 30 || firstBody["hasMore"] != true || firstBody["nextCursor"] == nil {
		t.Fatalf("first page=%+v", firstBody)
	}
	cursor, _ := firstBody["nextCursor"].(string)
	second := env.doJSON(http.MethodGet, "/api/notifications?limit=30&cursor="+cursor, adminCookie, nil)
	secondBody := second.mapBody(t)
	if len(notifTestItems(t, secondBody)) != 5 || secondBody["hasMore"] != false || secondBody["nextCursor"] != nil {
		t.Fatalf("second page=%+v", secondBody)
	}
	ids := map[string]bool{}
	for _, item := range append(notifTestItems(t, firstBody), notifTestItems(t, secondBody)...) {
		ids[item["id"].(string)] = true
	}
	if len(ids) != 35 {
		t.Fatalf("pagination unique ids=%d", len(ids))
	}
	if env.doJSON(http.MethodDelete, "/api/notifications", adminCookie, nil).Code != http.StatusNoContent {
		t.Fatal("clear after paging")
	}

	// 裁剪：先删最旧的已读，再删最旧未读（上限 4）
	env.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notifications.Max = 4
		return nil
	})
	pushedIDs := []string{}
	for i := 0; i < 6; i++ {
		env.state.notificationPush(notificationPushInput{
			UserID: admin.ID, Kind: "system", Title: fmt.Sprintf("裁剪通知 %d", i),
		})
		time.Sleep(2 * time.Millisecond)
	}
	list = env.listNotifications(t, adminCookie)
	if len(notifTestItems(t, list)) != 4 {
		t.Fatalf("trim keep len=%d", len(notifTestItems(t, list)))
	}
	items := notifTestItems(t, list)
	for _, item := range items {
		pushedIDs = append(pushedIDs, item["id"].(string))
	}
	// 标记当前最旧的 2 条已读
	for _, id := range pushedIDs[2:] {
		env.doJSON(http.MethodPost, "/api/notifications/"+id+"/read", adminCookie, nil)
	}
	env.state.notificationPush(notificationPushInput{UserID: admin.ID, Kind: "system", Title: "裁剪新通知"})
	list = env.listNotifications(t, adminCookie)
	items = notifTestItems(t, list)
	if len(items) != 4 {
		t.Fatalf("trim2 len=%d", len(items))
	}
	readCount := 0
	for _, item := range items {
		if item["readAt"] != nil {
			readCount++
		}
	}
	if readCount != 1 {
		t.Fatalf("oldest read should be trimmed, readCount=%d items=%+v", readCount, items)
	}
	if env.doJSON(http.MethodDelete, "/api/notifications", adminCookie, nil).Code != http.StatusNoContent {
		t.Fatal("clear at end")
	}

	// 查询参数校验与 id 校验
	for _, query := range []string{"limit=0", "limit=101", "limit=abc", "limit=1.5", "cursor=" + strings.Repeat("a", 161)} {
		res := env.doJSON(http.MethodGet, "/api/notifications?"+query, adminCookie, nil)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("query %q status=%d body=%s", query, res.Code, res.Body)
		}
		if p := res.problem(t); p.Code != "VALIDATION_FAILED" {
			t.Fatalf("query %q problem=%+v", query, p)
		}
	}
	if res := env.doJSON(http.MethodPost, "/api/notifications/not-a-ulid/read", adminCookie, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("bad id read status=%d body=%s", res.Code, res.Body)
	}
	if res := env.doJSON(http.MethodDelete, "/api/notifications/not-a-ulid", adminCookie, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("bad id delete status=%d body=%s", res.Code, res.Body)
	}
	if res := env.doJSON(http.MethodPost, "/api/notifications/read-kind", adminCookie, map[string]any{}); res.Code != http.StatusBadRequest {
		t.Fatalf("read-kind missing status=%d body=%s", res.Code, res.Body)
	}
	if res := env.doJSON(http.MethodPost, "/api/notifications/read-ref", adminCookie, map[string]any{"kind": "chat"}); res.Code != http.StatusBadRequest {
		t.Fatalf("read-ref missing status=%d body=%s", res.Code, res.Body)
	}
}

type notifReceiverRequest struct {
	Method  string
	Headers http.Header
	Body    string
	URL     string
}

func newNotifReceiver(t *testing.T, status int) (*httptest.Server, *[]notifReceiverRequest, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var received []notifReceiverRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, notifReceiverRequest{
			Method:  r.Method,
			Headers: r.Header.Clone(),
			Body:    string(body),
			URL:     r.URL.String(),
		})
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	return srv, &received, &mu
}

func notifReceivedCount(mu *sync.Mutex, list *[]notifReceiverRequest) int {
	mu.Lock()
	defer mu.Unlock()
	return len(*list)
}

func notifReceivedCopy(mu *sync.Mutex, list *[]notifReceiverRequest) []notifReceiverRequest {
	mu.Lock()
	defer mu.Unlock()
	return append([]notifReceiverRequest(nil), (*list)...)
}

func notifClearReceived(mu *sync.Mutex, list *[]notifReceiverRequest) {
	mu.Lock()
	*list = nil
	mu.Unlock()
}

func notifForwardConfigMap(url string, kinds any) map[string]any {
	cfg := map[string]any{
		"enabled":     true,
		"method":      "POST",
		"url":         url,
		"headers":     map[string]any{"x-test": "yes"},
		"body":        `{"title":"{{title}}","text":"{{text}}","event":"{{event}}","kind":"{{kind}}"}`,
		"contentType": "application/json",
	}
	if kinds != nil {
		cfg["kinds"] = kinds
	}
	return cfg
}

func TestNotifyStage5ForwardingAndSSRF(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	admin, adminCookie := env.newUser("fwd_admin", "管理员", "admin", true)
	alice, aliceCookie := env.newUser("fwd_alice", "爱丽丝", "member", false)
	receiver, received, recvMu := newNotifReceiver(t, http.StatusOK)
	receiverURL := receiver.URL + "/hook"

	// 保存转发配置
	saved := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(receiverURL, nil),
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save forward status=%d body=%s", saved.Code, saved.Body)
	}
	savedForward := saved.mapBody(t)["forward"].(map[string]any)
	if savedForward["enabled"] != true || savedForward["url"] != receiverURL || savedForward["method"] != "POST" {
		t.Fatalf("saved forward=%+v", savedForward)
	}

	// 聊天通知（连续两条合并成一次外部转发）
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "爱丽丝", Body: "合并第一条", App: "chat",
		Payload:   map[string]any{"conversationId": "conv-fwd", "avatar": "/api/users/avatar/x"},
		DedupeKey: "chat:conv-fwd", RefType: "chat", RefID: "conv-fwd",
	})
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "爱丽丝", Body: "合并第二条", App: "chat",
		Payload:   map[string]any{"conversationId": "conv-fwd", "avatar": "/api/users/avatar/x"},
		DedupeKey: "chat:conv-fwd", RefType: "chat", RefID: "conv-fwd",
	})
	notifWaitFor(t, 3*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })
	time.Sleep(250 * time.Millisecond)
	reqs := notifReceivedCopy(recvMu, received)
	if len(reqs) != 1 {
		t.Fatalf("merged chat forward requests=%d", len(reqs))
	}
	req := reqs[0]
	if req.Headers.Get("x-test") != "yes" || req.Headers.Get("x-haven-event") != "chat.message" {
		t.Fatalf("forward headers=%+v", req.Headers)
	}
	hasSelfHeader := false
	for key := range req.Headers {
		if strings.HasPrefix(strings.ToLower(key), "x-haven-forward-") && !strings.EqualFold(key, forwardHopHeader) {
			hasSelfHeader = true
		}
	}
	if !hasSelfHeader || req.Headers.Get(forwardHopHeader) != "1" {
		t.Fatalf("self/hop headers=%+v", req.Headers)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(req.Body), &payload); err != nil {
		t.Fatalf("forward body json: %v body=%s", err, req.Body)
	}
	if payload["event"] != "chat.message" || payload["kind"] != "chat" {
		t.Fatalf("forward payload=%+v", payload)
	}
	text, _ := payload["text"].(string)
	if !strings.Contains(text, "收到 2 条新消息") || !strings.Contains(text, "合并第一条") || !strings.Contains(text, "合并第二条") {
		t.Fatalf("merged text=%q", text)
	}

	// 只转发勾选的类型：reminder
	notifClearReceived(recvMu, received)
	env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(receiverURL, []any{"reminder"}),
	})
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "爱丽丝", Body: "不转发聊天", App: "chat",
		Payload: map[string]any{"conversationId": "conv-fwd"}, RefType: "chat", RefID: "conv-fwd",
	})
	time.Sleep(1200 * time.Millisecond)
	if notifReceivedCount(recvMu, received) != 0 {
		t.Fatalf("chat should not forward when kinds=[reminder]")
	}
	// 待办到期通知走 notificationPush 并触发转发
	created := env.doJSON(http.MethodPost, "/api/reminders", adminCookie, map[string]any{
		"title": "只发待办", "dueAt": time.Now().UnixMilli() - 1000,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create reminder=%d %s", created.Code, created.Body)
	}
	reminderID := created.mapBody(t)["id"].(string)
	if sent := env.state.processDueReminders(time.Now().UnixMilli()); sent != 1 {
		t.Fatalf("processDueReminders sent=%d", sent)
	}
	notifWaitFor(t, 3*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })
	reqs = notifReceivedCopy(recvMu, received)
	req = reqs[0]
	var remPayload map[string]any
	if err := json.Unmarshal([]byte(req.Body), &remPayload); err != nil {
		t.Fatal(err)
	}
	if remPayload["event"] != "reminder.due" || remPayload["title"] != "只发待办" {
		t.Fatalf("reminder forward=%+v", remPayload)
	}
	env.doJSON(http.MethodDelete, "/api/reminders/"+reminderID, adminCookie, nil)

	// presence 转发 + silent 不转发
	notifClearReceived(recvMu, received)
	env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(receiverURL, []any{"presence"}),
	})
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "presence", Title: "Alice 上线了", App: "chat",
		Payload: map[string]any{"peerId": "x", "online": true}, DedupeKey: "presence:x", RefType: "presence", RefID: "x",
	})
	notifWaitFor(t, 3*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })
	reqs = notifReceivedCopy(recvMu, received)
	if err := json.Unmarshal([]byte(reqs[0].Body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != "presence.change" {
		t.Fatalf("presence forward=%+v", payload)
	}
	notifClearReceived(recvMu, received)
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "presence", Title: "Alice 上线了", App: "chat",
		Payload: map[string]any{"peerId": "x", "online": true, "silent": true}, DedupeKey: "presence:x", RefType: "presence", RefID: "x",
	})
	time.Sleep(200 * time.Millisecond)
	if notifReceivedCount(recvMu, received) != 0 {
		t.Fatalf("silent notification should not forward")
	}

	// 测试发送
	notifClearReceived(recvMu, received)
	testRes := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, notifForwardConfigMap(receiverURL, nil))
	if testRes.Code != http.StatusOK {
		t.Fatalf("forward test status=%d body=%s", testRes.Code, testRes.Body)
	}
	testBody := testRes.mapBody(t)
	if testBody["ok"] != true || notifNum(t, testBody["status"]) != 200 || testBody["durationMs"] == nil || testBody["attempts"] == nil {
		t.Fatalf("forward test body=%+v", testBody)
	}
	notifWaitFor(t, 2*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })

	// 普通成员拒绝内网/元数据地址（含回环）
	for _, rawURL := range []string{"http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/", "http://127.0.0.1:1/hook"} {
		res := env.doJSON(http.MethodPost, "/api/notifications/forward/test", aliceCookie, notifForwardConfigMap(rawURL, nil))
		if res.Code != http.StatusBadRequest {
			t.Fatalf("member ssrf url=%s status=%d body=%s", rawURL, res.Code, res.Body)
		}
		if p := res.problem(t); p.Code != "BAD_REQUEST" {
			t.Fatalf("member ssrf url=%s problem=%+v", rawURL, p)
		}
	}
	// 普通成员 PUT 保存内网地址也拒绝
	if res := env.doJSON(http.MethodPut, "/api/notifications/settings", aliceCookie, map[string]any{
		"forward": notifForwardConfigMap("http://10.0.0.1/hook", nil),
	}); res.Code != http.StatusBadRequest {
		t.Fatalf("member save internal status=%d body=%s", res.Code, res.Body)
	}

	// 超级管理员可保存内网地址
	internalURL := "http://10.10.10.10:8080/hook"
	internalSaved := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(internalURL, nil),
	})
	if internalSaved.Code != http.StatusOK || internalSaved.mapBody(t)["forward"].(map[string]any)["url"] != internalURL {
		t.Fatalf("admin internal save=%d %s", internalSaved.Code, internalSaved.Body)
	}

	// 不能转发到自己的收信接口（普通成员与超管都拒绝）
	enabledRecv := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{"receive": map[string]any{"enabled": true}})
	token := enabledRecv.mapBody(t)["receive"].(map[string]any)["token"].(string)
	selfForwardCfg := notifForwardConfigMap(receiver.URL+"/api/s/"+token, nil)
	if res := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{"forward": selfForwardCfg}); res.Code != http.StatusBadRequest {
		t.Fatalf("self url save status=%d body=%s", res.Code, res.Body)
	}
	if res := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, selfForwardCfg); res.Code != http.StatusBadRequest {
		t.Fatalf("self url test status=%d body=%s", res.Code, res.Body)
	}

	// 勾选 external 后，外部收信通知也转发
	notifClearReceived(recvMu, received)
	saveExternal := env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(receiverURL+"/external", []any{"external"}),
	})
	if saveExternal.Code != http.StatusOK {
		t.Fatalf("save external forward status=%d body=%s", saveExternal.Code, saveExternal.Body)
	}
	extRecv := env.request(http.MethodPost, "/api/s/"+token, "", []byte(`{"text":"外部转发消息","title":"外部转发标题"}`), "application/json", nil)
	if extRecv.Code != http.StatusOK {
		t.Fatalf("external receive status=%d body=%s", extRecv.Code, extRecv.Body)
	}
	notifWaitFor(t, 3*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })
	reqs = notifReceivedCopy(recvMu, received)
	var extPayload map[string]any
	if err := json.Unmarshal([]byte(reqs[0].Body), &extPayload); err != nil {
		t.Fatal(err)
	}
	if extPayload["event"] != "external.receive" || extPayload["kind"] != "external" || extPayload["title"] != "外部转发标题" {
		t.Fatalf("external forward payload=%+v", extPayload)
	}
	if reqs[0].Headers.Get("x-haven-event") != "external.receive" {
		t.Fatalf("external forward event header=%q", reqs[0].Headers.Get("x-haven-event"))
	}

	// GET 方法与模板/查询参数
	notifClearReceived(recvMu, received)
	getCfg := map[string]any{
		"enabled":     true,
		"method":      "GET",
		"url":         receiverURL + "/q",
		"headers":     map[string]any{"x-template": "{{title}}"},
		"body":        `{"a":"{{title}}","text":"{{text}}","event":"{{event}}"}`,
		"contentType": "application/json",
	}
	getTest := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, getCfg)
	if getTest.Code != http.StatusOK {
		t.Fatalf("get forward test status=%d body=%s", getTest.Code, getTest.Body)
	}
	notifWaitFor(t, 2*time.Second, func() bool { return notifReceivedCount(recvMu, received) > 0 })
	reqs = notifReceivedCopy(recvMu, received)
	if reqs[0].Method != "GET" || reqs[0].Body != "" {
		t.Fatalf("GET forward method=%s body=%q", reqs[0].Method, reqs[0].Body)
	}
	if !strings.Contains(reqs[0].URL, "a=") || !strings.Contains(reqs[0].URL, "event=test") {
		t.Fatalf("GET query url=%q", reqs[0].URL)
	}
	if reqs[0].Headers.Get("x-template") != "测试通知" {
		t.Fatalf("template header=%q", reqs[0].Headers.Get("x-template"))
	}

	// 无效配置校验
	badTests := []map[string]any{
		{"enabled": true, "method": "POST", "url": receiverURL, "body": ""},
		{"enabled": true, "method": "POST", "url": receiverURL, "body": "{bad", "contentType": "application/json"},
	}
	for _, cfg := range badTests {
		res := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, cfg)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("bad forward config status=%d body=%s", res.Code, res.Body)
		}
	}

	// 成员尝试保存配置不应影响 admin；最后关闭转发
	env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": map[string]any{"enabled": false},
	})
	_ = alice
}

func TestNotifyStage5ForwardTestNetworkErrorResult(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	_, adminCookie := env.newUser("fwd_net_admin", "管理员", "admin", true)
	res := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, notifForwardConfigMap("http://127.0.0.1:1/hook", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("network error forward test status=%d body=%s", res.Code, res.Body)
	}
	body := res.mapBody(t)
	if body["ok"] != false || notifNum(t, body["status"]) != 0 {
		t.Fatalf("network error forward test body=%+v", body)
	}
	if notifNum(t, body["attempts"]) < 1 || body["durationMs"] == nil {
		t.Fatalf("network error forward test attempts/duration=%+v", body)
	}
	if text, _ := body["response"].(string); text == "" {
		t.Fatalf("network error forward test missing response error: %+v", body)
	}
}

func TestNotifyStage5ForwardTestRateLimit(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.RateLimits.ForwardTestPerMinute = 2
			return nil
		},
	})
	_, adminCookie := env.newUser("fwd_limit_admin", "管理员", "admin", true)
	// 无效输入也会消耗限流额度；第三次触发 429
	for i := 0; i < 2; i++ {
		res := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, map[string]any{"enabled": true, "url": "", "body": "x"})
		if res.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d status=%d body=%s", i, res.Code, res.Body)
		}
	}
	third := env.doJSON(http.MethodPost, "/api/notifications/forward/test", adminCookie, map[string]any{"enabled": true, "url": "", "body": "x"})
	if third.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit status=%d body=%s", third.Code, third.Body)
	}
	p := third.problem(t)
	if p.Code != "RATE_LIMITED" || p.Detail != "转发测试每分钟最多 2 次，请稍后再试" {
		t.Fatalf("rate limit problem=%+v", p)
	}
	if third.Header.Get("RateLimit") == "" || third.Header.Get("Retry-After") == "" {
		t.Fatalf("missing rate limit headers: %+v", third.Header)
	}
}

func TestNotifyStage5ForwardShutdownCancelsPending(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	admin, adminCookie := env.newUser("fwd_shutdown_admin", "管理员", "admin", true)
	receiver, received, recvMu := newNotifReceiver(t, http.StatusOK)
	env.doJSON(http.MethodPut, "/api/notifications/settings", adminCookie, map[string]any{
		"forward": notifForwardConfigMap(receiver.URL+"/hook", []any{"chat"}),
	})
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "爱丽丝", Body: "待取消", App: "chat",
		Payload: map[string]any{"conversationId": "conv-cancel"}, RefType: "chat", RefID: "conv-cancel",
	})
	env.state.shutdownNotificationForwards()
	time.Sleep(1300 * time.Millisecond)
	if notifReceivedCount(recvMu, received) != 0 {
		t.Fatalf("pending forward should be cancelled after shutdown")
	}
}

func TestNotifyStage5PresenceNotifications(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	alice, aliceCookie := env.newUser("pres_alice", "爱丽丝", "member", false)
	bob, bobCookie := env.newUser("pres_bob", "鲍勃", "member", false)
	_, adminCookie := env.newUser("pres_admin", "管理员", "admin", true)
	now := time.Now().UnixMilli()

	// 建立好友关系（双向）及直聊会话
	for _, pair := range [][2]string{{alice.ID, bob.ID}, {bob.ID, alice.ID}} {
		if _, err := env.db.SQL.Exec(
			`INSERT INTO friendship (user_id, friend_id, remark, muted, created_at) VALUES (?, ?, '', 0, ?)`,
			pair[0], pair[1], now,
		); err != nil {
			t.Fatal(err)
		}
	}
	convID := id.New()
	directKey := alice.ID + ":" + bob.ID
	if bob.ID < alice.ID {
		directKey = bob.ID + ":" + alice.ID
	}
	if _, err := env.db.SQL.Exec(
		`INSERT INTO chat_conversation (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
		 VALUES (?, 'direct', '', '', '', NULL, ?, 2, ?, ?)`,
		convID, directKey, now, now,
	); err != nil {
		t.Fatal(err)
	}

	clear := func(cookie string) {
		if res := env.doJSON(http.MethodDelete, "/api/notifications", cookie, nil); res.Code != http.StatusNoContent {
			t.Fatalf("clear status=%d", res.Code)
		}
	}

	// 好友上线/离线合并
	clear(bobCookie)
	env.state.notifyPresence(alice.ID, true)
	list := env.listNotifications(t, bobCookie)
	items := notifTestItems(t, list)
	if notifNum(t, list["unread"]) != 1 || len(items) != 1 {
		t.Fatalf("presence online list=%+v", list)
	}
	item := items[0]
	if item["kind"] != "presence" || !strings.Contains(item["title"].(string), "上线了") || item["refType"] != "presence" {
		t.Fatalf("presence online item=%+v", item)
	}
	payload := item["payload"].(map[string]any)
	if payload["peerId"] != alice.ID || payload["online"] != true || payload["conversationId"] != convID {
		t.Fatalf("presence online payload=%+v", payload)
	}
	if _, ok := payload["avatar"]; !ok {
		t.Fatalf("presence payload missing avatar: %+v", payload)
	}
	env.state.notifyPresence(alice.ID, false)
	list = env.listNotifications(t, bobCookie)
	items = notifTestItems(t, list)
	if notifNum(t, list["unread"]) != 1 || len(items) != 1 {
		t.Fatalf("presence merged offline list=%+v", list)
	}
	if !strings.Contains(items[0]["title"].(string), "离线了") || items[0]["payload"].(map[string]any)["online"] != false {
		t.Fatalf("presence offline item=%+v", items[0])
	}
	// 推送 chat 状态事件
	chatPushes := env.pushesFor(bob.ID, "chat")
	foundPresenceEvent := false
	for _, push := range chatPushes {
		if push["kind"] == "presence" && push["userId"] == alice.ID && push["online"] == true {
			foundPresenceEvent = true
		}
	}
	if !foundPresenceEvent {
		t.Fatalf("presence chat event missing: %+v", chatPushes)
	}

	// 备注优先
	if _, err := env.db.SQL.Exec(`UPDATE friendship SET remark = '小爱' WHERE user_id = ? AND friend_id = ?`, bob.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	clear(bobCookie)
	env.state.notifyPresence(alice.ID, true)
	items = notifTestItems(t, env.listNotifications(t, bobCookie))
	if len(items) != 1 || !strings.Contains(items[0]["title"].(string), "小爱") {
		t.Fatalf("presence remark items=%+v", items)
	}
	env.db.SQL.Exec(`UPDATE friendship SET remark = '' WHERE user_id = ? AND friend_id = ?`, bob.ID, alice.ID)

	// muted -> silent
	if _, err := env.db.SQL.Exec(`UPDATE friendship SET muted = 1 WHERE user_id = ? AND friend_id = ?`, bob.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	clear(bobCookie)
	env.state.notifyPresence(alice.ID, true)
	items = notifTestItems(t, env.listNotifications(t, bobCookie))
	if len(items) != 1 || items[0]["payload"].(map[string]any)["silent"] != true {
		t.Fatalf("presence muted items=%+v", items)
	}
	env.db.SQL.Exec(`UPDATE friendship SET muted = 0 WHERE user_id = ? AND friend_id = ?`, bob.ID, alice.ID)

	// 隐身不触发
	stealth := true
	if _, err := env.db.Users.UpdateProfile(context.Background(), alice.ID, db.UserPatch{Stealth: &stealth}); err != nil {
		t.Fatal(err)
	}
	clear(bobCookie)
	env.state.notifyPresence(alice.ID, true)
	env.state.notifyPresence(alice.ID, false)
	list = env.listNotifications(t, bobCookie)
	if len(notifTestItems(t, list)) != 0 || notifNum(t, list["unread"]) != 0 {
		t.Fatalf("stealth should not notify: %+v", list)
	}
	stealth = false
	env.db.Users.UpdateProfile(context.Background(), alice.ID, db.UserPatch{Stealth: &stealth})

	// 非好友收不到
	clear(adminCookie)
	env.state.notifyPresence(alice.ID, true)
	list = env.listNotifications(t, adminCookie)
	if len(notifTestItems(t, list)) != 0 || notifNum(t, list["unread"]) != 0 {
		t.Fatalf("non-friend should not be notified: %+v", list)
	}

	// 通过 hook：离线延迟确认与重连取消
	oldDelay := presenceOfflineDelay
	presenceOfflineDelay = 40 * time.Millisecond
	t.Cleanup(func() { presenceOfflineDelay = oldDelay })
	env.state.initPresenceNotifications()
	if env.state.realtime == nil {
		t.Fatal("realtime hub missing")
	}
	env.state.realtime.mu.Lock()
	hook := env.state.realtime.presenceHook
	env.state.realtime.mu.Unlock()
	if hook == nil {
		t.Fatal("presence hook not registered")
	}

	clear(bobCookie)
	hook(alice.ID, true)
	items = notifTestItems(t, env.listNotifications(t, bobCookie))
	if len(items) != 1 || !strings.Contains(items[0]["title"].(string), "上线了") {
		t.Fatalf("hook online items=%+v", items)
	}
	// 第二台设备上线不重复通知（knownOnline）
	clear(bobCookie)
	hook(alice.ID, true)
	if len(notifTestItems(t, env.listNotifications(t, bobCookie))) != 0 {
		t.Fatalf("second online should not notify")
	}
	// 最后断开：延迟后才发离线通知
	hook(alice.ID, false)
	if len(notifTestItems(t, env.listNotifications(t, bobCookie))) != 0 {
		t.Fatalf("offline should be delayed")
	}
	notifWaitFor(t, 2*time.Second, func() bool {
		return len(notifTestItems(t, env.listNotifications(t, bobCookie))) == 1
	})
	items = notifTestItems(t, env.listNotifications(t, bobCookie))
	if !strings.Contains(items[0]["title"].(string), "离线了") {
		t.Fatalf("hook offline items=%+v", items)
	}

	// 防抖窗口内重连：取消离线通知且不重复上线
	clear(bobCookie)
	hook(alice.ID, true)
	if len(notifTestItems(t, env.listNotifications(t, bobCookie))) != 1 {
		t.Fatalf("reconnect online expected 1")
	}
	clear(bobCookie)
	hook(alice.ID, false)
	time.Sleep(5 * time.Millisecond)
	hook(alice.ID, true)
	time.Sleep(120 * time.Millisecond)
	if got := len(notifTestItems(t, env.listNotifications(t, bobCookie))); got != 0 {
		t.Fatalf("reconnect within delay should not notify, got=%d", got)
	}
	hook(alice.ID, false)
	notifWaitFor(t, 2*time.Second, func() bool {
		return len(notifTestItems(t, env.listNotifications(t, bobCookie))) == 1
	})
	if !strings.Contains(notifTestItems(t, env.listNotifications(t, bobCookie))[0]["title"].(string), "离线了") {
		t.Fatalf("offline after reconnect not correct")
	}
	env.state.stopPresenceNotifications()
	_ = aliceCookie
}

func TestNotifyStage5SyncPushes(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	admin, adminCookie := env.newUser("notif_sync_admin", "管理员", "admin", true)

	push := func(kind, title string) {
		t.Helper()
		env.state.notificationPush(notificationPushInput{UserID: admin.ID, Kind: kind, Title: title})
	}
	lastSync := func() map[string]any {
		t.Helper()
		pushes := env.pushesFor(admin.ID, "notify")
		for i := len(pushes) - 1; i >= 0; i-- {
			if kind, _ := pushes[i]["kind"].(string); strings.HasPrefix(kind, "notify-") {
				return pushes[i]
			}
		}
		t.Fatalf("expected notify sync push, got=%+v", pushes)
		return nil
	}

	push("friend", "好友申请")
	push("chat", "聊天消息")
	list := env.listNotifications(t, adminCookie)
	items := notifTestItems(t, list)
	if len(items) != 2 {
		t.Fatalf("items=%d", len(items))
	}
	var friendID, chatID string
	for _, item := range items {
		if item["kind"] == "friend" {
			friendID = item["id"].(string)
		} else if item["kind"] == "chat" {
			chatID = item["id"].(string)
		}
	}

	if res := env.doJSON(http.MethodPost, "/api/notifications/"+friendID+"/read", adminCookie, nil); res.Code != http.StatusOK {
		t.Fatalf("read one status=%d", res.Code)
	}
	sync := lastSync()
	if sync["kind"] != "notify-read" || notifNum(t, sync["unread"]) != 1 {
		t.Fatalf("read one sync=%+v", sync)
	}
	ids, _ := sync["ids"].([]any)
	if len(ids) != 1 || ids[0] != friendID {
		t.Fatalf("read one sync ids=%+v", sync)
	}

	if res := env.doJSON(http.MethodPost, "/api/notifications/read-all", adminCookie, nil); res.Code != http.StatusOK {
		t.Fatalf("read all status=%d", res.Code)
	}
	sync = lastSync()
	if sync["kind"] != "notify-read" || notifNum(t, sync["unread"]) != 0 || sync["ids"] != nil {
		t.Fatalf("read all sync=%+v", sync)
	}

	push("chat", "再来一条")
	if res := env.doJSON(http.MethodPost, "/api/notifications/read-kind", adminCookie, map[string]any{"kind": "chat"}); res.Code != http.StatusOK {
		t.Fatalf("read kind status=%d", res.Code)
	}
	sync = lastSync()
	if sync["kind"] != "notify-read" || notifNum(t, sync["unread"]) != 0 {
		t.Fatalf("read kind sync=%+v", sync)
	}
	if ids, _ := sync["ids"].([]any); len(ids) == 0 {
		t.Fatalf("read kind sync ids missing: %+v", sync)
	}

	push("chat", "删除测试")
	list = env.listNotifications(t, adminCookie)
	var newestID string
	for _, item := range notifTestItems(t, list) {
		if item["readAt"] == nil {
			newestID = item["id"].(string)
			break
		}
	}
	if newestID == "" {
		t.Fatal("missing unread notification for delete test")
	}
	if res := env.doJSON(http.MethodDelete, "/api/notifications/"+newestID, adminCookie, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete one status=%d", res.Code)
	}
	sync = lastSync()
	if sync["kind"] != "notify-remove" {
		t.Fatalf("delete sync=%+v", sync)
	}
	if ids, _ := sync["ids"].([]any); len(ids) != 1 || ids[0] != newestID {
		t.Fatalf("delete sync ids=%+v", sync)
	}

	if res := env.doJSON(http.MethodDelete, "/api/notifications", adminCookie, nil); res.Code != http.StatusNoContent {
		t.Fatalf("clear status=%d", res.Code)
	}
	sync = lastSync()
	if sync["kind"] != "notify-clear" || notifNum(t, sync["unread"]) != 0 {
		t.Fatalf("clear sync=%+v", sync)
	}
	_ = chatID
}

func TestNotifyStage5UnreadDedupeUniqueAndConcurrentPush(t *testing.T) {
	env := newNotifTestEnv(t, notifTestEnvOptions{})
	admin, adminCookie := env.newUser("notif_dedupe_admin", "去重管理员", "admin", true)

	var idxCount int
	if err := env.db.SQL.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_notification_unread_dedupe_unique'`,
	).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("unique partial index missing: %d", idxCount)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			env.state.notificationPush(notificationPushInput{
				UserID: admin.ID, Kind: "chat", Title: "并发合并", Body: fmt.Sprintf("消息 %d", i),
				App: "chat", DedupeKey: "chat:concurrent", RefType: "chat", RefID: "concurrent",
			})
		}(i)
	}
	wg.Wait()

	var rows, unread int
	if err := env.db.SQL.QueryRow(
		`SELECT COUNT(*), SUM(CASE WHEN read_at IS NULL THEN 1 ELSE 0 END)
		 FROM notification WHERE user_id = ? AND dedupe_key = 'chat:concurrent'`, admin.ID,
	).Scan(&rows, &unread); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || unread != 1 {
		t.Fatalf("dedupe rows=%d unread=%d want 1/1", rows, unread)
	}
	list := env.listNotifications(t, adminCookie)
	if notifNum(t, list["unread"]) != 1 {
		t.Fatalf("unread=%+v", list)
	}
	items := notifTestItems(t, list)
	if len(items) != 1 {
		t.Fatalf("items=%+v", items)
	}
	firstID := items[0]["id"].(string)

	if res := env.doJSON(http.MethodPost, "/api/notifications/"+firstID+"/read", adminCookie, nil); res.Code != http.StatusOK {
		t.Fatalf("mark read=%d %s", res.Code, res.Body)
	}
	env.state.notificationPush(notificationPushInput{
		UserID: admin.ID, Kind: "chat", Title: "并发合并", Body: "已读后新消息",
		App: "chat", DedupeKey: "chat:concurrent", RefType: "chat", RefID: "concurrent",
	})
	if err := env.db.SQL.QueryRow(
		`SELECT COUNT(*), SUM(CASE WHEN read_at IS NULL THEN 1 ELSE 0 END)
		 FROM notification WHERE user_id = ? AND dedupe_key = 'chat:concurrent'`, admin.ID,
	).Scan(&rows, &unread); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || unread != 1 {
		t.Fatalf("after read rows=%d unread=%d want 2/1", rows, unread)
	}

	// 空 dedupeKey 不参与合并
	env.state.notificationPush(notificationPushInput{UserID: admin.ID, Kind: "system", Title: "无去重 1"})
	env.state.notificationPush(notificationPushInput{UserID: admin.ID, Kind: "system", Title: "无去重 2"})
	var noDedupe int
	if err := env.db.SQL.QueryRow(
		`SELECT COUNT(*) FROM notification WHERE user_id = ? AND dedupe_key = ''`, admin.ID,
	).Scan(&noDedupe); err != nil {
		t.Fatal(err)
	}
	if noDedupe != 2 {
		t.Fatalf("empty dedupe rows=%d want 2", noDedupe)
	}
}
