package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

var searchTestPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41,
	0x54, 0x78, 0xda, 0x63, 0xfc, 0xcf, 0xc0, 0x50,
	0x0f, 0x00, 0x04, 0x85, 0x01, 0x80, 0x84, 0xa9,
	0x8c, 0x21, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

type searchTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type searchTestEnv struct {
	t            *testing.T
	paths        config.Paths
	store        *config.Store
	db           *db.DB
	state        *serverState
	engine       *gin.Engine
	mu           sync.Mutex
	pushes       []searchTestPush
	adminID      string
	memberID     string
	adminCookie  *http.Cookie
	memberCookie *http.Cookie
}

type searchTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func searchTestNewEnv(t *testing.T, update func(*config.FileConfig) error) *searchTestEnv {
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
	if update != nil {
		if _, err := store.Update(update); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	hash, err := password.Hash("search-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	adminID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: adminID, Username: "search_admin", DisplayName: "搜索管理员", PasswordHash: hash, Role: "admin", IsSuperadmin: true,
	}); err != nil {
		t.Fatal(err)
	}
	memberID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: memberID, Username: "search_member", DisplayName: "搜索成员", PasswordHash: hash, Role: "member",
	}); err != nil {
		t.Fatal(err)
	}
	env := &searchTestEnv{t: t, paths: paths, store: store, db: database, adminID: adminID, memberID: memberID}
	lib := &library.Service{DB: database, Paths: paths, Config: store}
	state := newServerState(Deps{
		Env:     envCfg,
		Paths:   paths,
		Config:  store,
		Logger:  zap.NewNop(),
		DB:      database,
		Library: lib,
		PushToUser: func(userID, topic string, data any) {
			env.mu.Lock()
			env.pushes = append(env.pushes, searchTestPush{UserID: userID, Topic: topic, Data: data})
			env.mu.Unlock()
		},
	})
	env.state = state
	adminSession, err := state.session.create(context.Background(), adminID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	memberSession, err := state.session.create(context.Background(), memberID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	env.adminCookie = &http.Cookie{Name: "sid", Value: adminSession.Token}
	env.memberCookie = &http.Cookie{Name: "sid", Value: memberSession.Token}

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		RecoveryMiddleware(zap.NewNop()),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
	)
	api := engine.Group("/api")
	state.registerSearchRoutes(api)
	// 书签路由会注册 /api/search/bookmark-history；与搜索路由同时注册不能冲突。
	state.registerBookmarkRoutes(api)
	env.engine = engine
	return env
}

func (e *searchTestEnv) request(method, path string, cookie *http.Cookie, body any) *searchTestResp {
	e.t.Helper()
	var reader io.Reader
	contentType := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
		contentType = "application/json"
	}
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	data, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &searchTestResp{code: res.StatusCode, header: res.Header, body: data}
}

func (e *searchTestEnv) jsonReq(method, path string, cookie *http.Cookie, body any) *searchTestResp {
	return e.request(method, path, cookie, body)
}

func searchTestDecode(t *testing.T, res *searchTestResp) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode object failed: %v body=%s", err, res.body)
	}
	return out
}

func searchTestDecodeArray(t *testing.T, res *searchTestResp) []any {
	t.Helper()
	var out []any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode array failed: %v body=%s", err, res.body)
	}
	return out
}

func searchTestProblem(t *testing.T, res *searchTestResp) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(res.body, &p); err != nil {
		t.Fatalf("decode problem failed: %v body=%s", err, res.body)
	}
	return p
}

func searchTestNum(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func searchTestStr(v any) string {
	s, _ := v.(string)
	return s
}

func searchTestToMap(t *testing.T, v any) map[string]any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode pushed payload failed: %v data=%s", err, data)
	}
	return out
}

func (e *searchTestEnv) pushesFor(topic string, userID string) []searchTestPush {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]searchTestPush, 0)
	for _, p := range e.pushes {
		if p.Topic == topic && (userID == "" || p.UserID == userID) {
			out = append(out, p)
		}
	}
	return out
}

func (e *searchTestEnv) searchEventsOfKind(kind string) []map[string]any {
	e.t.Helper()
	pushes := e.pushesFor("search", e.adminID)
	out := make([]map[string]any, 0)
	for _, p := range pushes {
		m := searchTestToMap(e.t, p.Data)
		if m["kind"] == kind {
			out = append(out, m)
		}
	}
	return out
}

func searchTestUpdateConfig(t *testing.T, e *searchTestEnv, fn func(*config.FileConfig) error) {
	t.Helper()
	if _, err := e.store.Update(fn); err != nil {
		t.Fatal(err)
	}
}

func searchTestCreateEngine(t *testing.T, e *searchTestEnv, body map[string]any) map[string]any {
	t.Helper()
	res := e.jsonReq(http.MethodPost, "/api/search/engines", e.adminCookie, body)
	if res.code != http.StatusCreated {
		t.Fatalf("create engine failed %d %s", res.code, res.body)
	}
	return searchTestDecode(t, res)
}

func TestSearchEnginesCRUDAndDefaultBing(t *testing.T) {
	e := searchTestNewEnv(t, nil)

	// 未登录拒绝访问
	unauth := e.jsonReq(http.MethodGet, "/api/search/engines", nil, nil)
	if unauth.code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d body=%s", unauth.code, unauth.body)
	}

	initial := e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil)
	if initial.code != http.StatusOK {
		t.Fatalf("initial engines=%d %s", initial.code, initial.body)
	}
	initialBody := searchTestDecode(t, initial)
	items := initialBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected default Bing only: %s", initial.body)
	}
	bing := items[0].(map[string]any)
	bingID := searchTestStr(bing["id"])
	if bing["name"] != "Bing" || bing["letter"] != "B" || bing["color"] != "#0aa1e0" ||
		bing["url"] != "https://www.bing.com/search?q={query}" || bing["icon"] != "" ||
		searchTestNum(bing["sortOrder"]) <= 0 || !id.IsUlid(bingID) {
		t.Fatalf("unexpected default engine: %s", initial.body)
	}
	if initialBody["currentEngineId"] != bingID {
		t.Fatalf("currentEngineId mismatch: %s", initial.body)
	}
	limits := initialBody["limits"].(map[string]any)
	if searchTestNum(limits["engines"]) != 20 || searchTestNum(limits["history"]) != 100 {
		t.Fatalf("unexpected limits: %v", limits)
	}

	// 不能删除最后一个引擎
	delLast := e.jsonReq(http.MethodDelete, "/api/search/engines/"+bingID, e.adminCookie, nil)
	if delLast.code != http.StatusBadRequest || searchTestProblem(t, delLast).Detail != "至少保留一个搜索引擎" {
		t.Fatalf("delete last engine=%d %s", delLast.code, delLast.body)
	}

	// 新增引擎（默认 letter 回落，非法 color 回退默认色）
	created := searchTestCreateEngine(t, e, map[string]any{
		"name":  "  搜索  ",
		"color": "#123",
		"url":   "  https://example.com/search?q={query}  ",
	})
	createdID := searchTestStr(created["id"])
	if created["name"] != "搜索" || created["letter"] != "搜" || created["color"] != "#0aa1e0" ||
		created["url"] != "https://example.com/search?q={query}" || !id.IsUlid(createdID) {
		t.Fatalf("unexpected created engine: %v", created)
	}
	if searchTestNum(created["sortOrder"]) <= searchTestNum(bing["sortOrder"]) {
		t.Fatalf("sort order should increase: %v vs %v", created["sortOrder"], bing["sortOrder"])
	}

	// %s 占位符也是合法模板
	created2 := searchTestCreateEngine(t, e, map[string]any{
		"name":   "测试引擎 2",
		"letter": " T ",
		"color":  "#112233",
		"url":    "https://example.org/?q=%s",
	})
	created2ID := searchTestStr(created2["id"])
	if created2["letter"] != "T" || created2["color"] != "#112233" {
		t.Fatalf("unexpected created2: %v", created2)
	}

	// 创建校验
	badCases := []struct {
		body   map[string]any
		detail string
	}{
		{map[string]any{"url": "https://example.com/?q={query}"}, "name：无效输入：期望 string，实际接收 undefined"},
		{map[string]any{"name": " ", "url": "https://example.com/"}, "name：请输入名称"},
		{map[string]any{"name": strings.Repeat("a", 41), "url": "https://example.com/"}, "name：名称过长"},
		{map[string]any{"name": "x", "url": " "}, "url：请输入搜索地址"},
		{map[string]any{"name": "x", "url": "ftp://example.com/?q={query}"}, "只支持 http/https 地址"},
		{map[string]any{"name": "x", "url": "https://example.com/?q={query}", "letter": "ABCD"}, "letter：数值过大：期望 string <=3 字符"},
	}
	for _, tc := range badCases {
		res := e.jsonReq(http.MethodPost, "/api/search/engines", e.adminCookie, tc.body)
		if res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != tc.detail {
			t.Fatalf("create invalid %v => %d %s (want %q)", tc.body, res.code, res.body, tc.detail)
		}
	}

	// 配额上限
	searchTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Search.Engines = 2
		return nil
	})
	over := e.jsonReq(http.MethodPost, "/api/search/engines", e.adminCookie, map[string]any{
		"name": "超限", "url": "https://example.com/?q={query}",
	})
	if over.code != http.StatusBadRequest || searchTestProblem(t, over).Detail != "最多只能保存 2 个搜索引擎" {
		t.Fatalf("engine limit=%d %s", over.code, over.body)
	}
	searchTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Search.Engines = 20
		return nil
	})

	// 当前引擎
	cur := e.jsonReq(http.MethodPut, "/api/search/current-engine", e.adminCookie, map[string]any{"engineId": created2ID})
	if cur.code != http.StatusOK || searchTestDecode(t, cur)["engineId"] != created2ID {
		t.Fatalf("set current=%d %s", cur.code, cur.body)
	}
	afterCur := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil))
	if afterCur["currentEngineId"] != created2ID {
		t.Fatalf("current engine not persisted: %v", afterCur)
	}
	if bad := e.jsonReq(http.MethodPut, "/api/search/current-engine", e.adminCookie, map[string]any{"engineId": "bad"}); bad.code != http.StatusNotFound ||
		searchTestProblem(t, bad).Detail != "搜索引擎不存在" {
		t.Fatalf("bad current engine id=%d %s", bad.code, bad.body)
	}
	missingID := id.New()
	if missing := e.jsonReq(http.MethodPut, "/api/search/current-engine", e.adminCookie, map[string]any{"engineId": missingID}); missing.code != http.StatusNotFound ||
		searchTestProblem(t, missing).Detail != "搜索引擎不存在" {
		t.Fatalf("missing current engine=%d %s", missing.code, missing.body)
	}

	// 更新：只改名称时保留已有 letter；letter 显式置空后回落到名称首字
	patched := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{"name": " 新名字 "})
	if patched.code != http.StatusOK {
		t.Fatalf("patch name=%d %s", patched.code, patched.body)
	}
	patchedBody := searchTestDecode(t, patched)
	if patchedBody["name"] != "新名字" || patchedBody["letter"] != "T" || patchedBody["color"] != "#112233" {
		t.Fatalf("unexpected patch result: %s", patched.body)
	}
	patched2 := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{"letter": ""})
	if patched2.code != http.StatusOK || searchTestDecode(t, patched2)["letter"] != "新" {
		t.Fatalf("patch empty letter=%d %s", patched2.code, patched2.body)
	}
	patched3 := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{
		"color": "#AABBCC", "url": "https://other.example/?q=%s",
	})
	if patched3.code != http.StatusOK {
		t.Fatalf("patch color/url=%d %s", patched3.code, patched3.body)
	}
	patched3Body := searchTestDecode(t, patched3)
	if patched3Body["color"] != "#AABBCC" || patched3Body["url"] != "https://other.example/?q=%s" {
		t.Fatalf("unexpected patch3: %s", patched3.body)
	}
	if patchedBadColor := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{"color": "not-a-color"}); patchedBadColor.code != http.StatusOK ||
		searchTestDecode(t, patchedBadColor)["color"] != "#0aa1e0" {
		t.Fatalf("invalid patch color should fallback default: %d %s", patchedBadColor.code, patchedBadColor.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{"unknown": 1}); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "参数：至少提供一个字段" {
		t.Fatalf("patch empty=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/search/engines/bad", e.adminCookie, map[string]any{"name": "x"}); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "id：ID 格式不正确" {
		t.Fatalf("patch bad id=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/search/engines/"+id.New(), e.adminCookie, map[string]any{"name": "x"}); res.code != http.StatusNotFound ||
		searchTestProblem(t, res).Detail != "搜索引擎不存在" {
		t.Fatalf("patch missing id=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/search/engines/"+created2ID, e.adminCookie, map[string]any{"name": ""}); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "name：请输入名称" {
		t.Fatalf("patch empty name=%d %s", res.code, res.body)
	}

	// 删除当前引擎后当前引擎回落到剩余的第一个
	if res := e.jsonReq(http.MethodDelete, "/api/search/engines/"+created2ID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete engine=%d %s", res.code, res.body)
	}
	list := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil))
	if len(list["items"].([]any)) != 2 || list["currentEngineId"] != bingID {
		t.Fatalf("unexpected list after delete: %v", list)
	}
	// 有多个引擎时删除不存在 id 返回 404
	if res := e.jsonReq(http.MethodDelete, "/api/search/engines/"+id.New(), e.adminCookie, nil); res.code != http.StatusNotFound ||
		searchTestProblem(t, res).Detail != "搜索引擎不存在" {
		t.Fatalf("delete missing=%d %s", res.code, res.body)
	}
}

func TestSearchSyncEventsAndBookmarkHistoryCoexist(t *testing.T) {
	e := searchTestNewEnv(t, nil)
	initial := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil))
	firstID := searchTestStr(initial["items"].([]any)[0].(map[string]any)["id"])

	// 新增引擎推送 engines
	created := searchTestCreateEngine(t, e, map[string]any{
		"name": "同步引擎", "letter": "S", "color": "#123456", "url": "https://sync.example/search?q={query}",
	})
	createdID := searchTestStr(created["id"])
	engineEvents := e.searchEventsOfKind("engines")
	if len(engineEvents) == 0 {
		t.Fatal("expected engines push")
	}
	lastEngines := engineEvents[len(engineEvents)-1]
	if lastEngines["currentEngineId"] != firstID {
		t.Fatalf("current engine should remain first: %v", lastEngines)
	}
	foundCreated := false
	for _, item := range lastEngines["items"].([]any) {
		if item.(map[string]any)["id"] == createdID {
			foundCreated = true
		}
	}
	if !foundCreated {
		t.Fatalf("engines event missing created engine: %v", lastEngines)
	}

	// 切换当前引擎推送 current-engine
	res := e.jsonReq(http.MethodPut, "/api/search/current-engine", e.adminCookie, map[string]any{"engineId": createdID})
	if res.code != http.StatusOK {
		t.Fatalf("set current=%d %s", res.code, res.body)
	}
	curEvents := e.searchEventsOfKind("current-engine")
	if len(curEvents) == 0 || curEvents[len(curEvents)-1]["engineId"] != createdID {
		t.Fatalf("unexpected current-engine events: %v", curEvents)
	}

	// 搜索历史推送 history
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{"query": "多端同步"}); res.code != http.StatusNoContent {
		t.Fatalf("record history=%d %s", res.code, res.body)
	}
	histEvents := e.searchEventsOfKind("history")
	if len(histEvents) == 0 {
		t.Fatal("expected history push")
	}
	item := histEvents[len(histEvents)-1]["item"].(map[string]any)
	if item["query"] != "多端同步" || item["engineId"] != createdID || item["kind"] != "search" {
		t.Fatalf("unexpected history item: %v", item)
	}

	// 直接打开网址
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
		"query": "https://example.com", "kind": "url",
	}); res.code != http.StatusNoContent {
		t.Fatalf("record url history=%d %s", res.code, res.body)
	}
	histEvents = e.searchEventsOfKind("history")
	urlItem := histEvents[len(histEvents)-1]["item"].(map[string]any)
	if urlItem["query"] != "https://example.com/" || urlItem["kind"] != "url" ||
		urlItem["engineId"] != nil || urlItem["engineName"] != "" {
		t.Fatalf("unexpected url history item: %v", urlItem)
	}

	// 清空历史
	if res := e.jsonReq(http.MethodDelete, "/api/search/history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear history=%d %s", res.code, res.body)
	}
	if len(e.searchEventsOfKind("history-cleared")) == 0 {
		t.Fatal("expected history-cleared push")
	}

	// 书签历史与搜索模块共存，且沿用现有实现推送
	bm := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://sync.example/bookmark", "title": "同步书签",
	})
	if bm.code != http.StatusCreated {
		t.Fatalf("create bookmark=%d %s", bm.code, bm.body)
	}
	bmID := searchTestStr(searchTestDecode(t, bm)["id"])
	if res := e.jsonReq(http.MethodPost, "/api/search/bookmark-history", e.adminCookie, map[string]any{"bookmarkId": bmID}); res.code != http.StatusNoContent {
		t.Fatalf("record bookmark history=%d %s", res.code, res.body)
	}
	bhEvents := e.searchEventsOfKind("bookmark-history")
	if len(bhEvents) == 0 || bhEvents[len(bhEvents)-1]["item"].(map[string]any)["bookmarkId"] != bmID {
		t.Fatalf("unexpected bookmark-history events: %v", bhEvents)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/search/bookmark-history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear bookmark history=%d %s", res.code, res.body)
	}
	if len(e.searchEventsOfKind("bookmark-history-cleared")) == 0 {
		t.Fatal("expected bookmark-history-cleared push")
	}
	bhList := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/bookmark-history", e.adminCookie, nil))
	if len(bhList["items"].([]any)) != 0 {
		t.Fatalf("bookmark history should be empty: %v", bhList)
	}

	// 删除引擎后引擎事件回落
	if res := e.jsonReq(http.MethodDelete, "/api/search/engines/"+createdID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete engine=%d %s", res.code, res.body)
	}
	engineEvents = e.searchEventsOfKind("engines")
	lastEngines = engineEvents[len(engineEvents)-1]
	if len(lastEngines["items"].([]any)) != 1 || lastEngines["currentEngineId"] != firstID {
		t.Fatalf("unexpected after-delete engines event: %v", lastEngines)
	}
}

func TestSearchIconsUploadServeFetchAndSSRF(t *testing.T) {
	e := searchTestNewEnv(t, nil)
	pngBase64 := base64.StdEncoding.EncodeToString(searchTestPNG)

	// 上传图标
	upload := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": pngBase64, "mime": "image/png",
	})
	if upload.code != http.StatusCreated {
		t.Fatalf("upload icon=%d %s", upload.code, upload.body)
	}
	file := searchTestStr(searchTestDecode(t, upload)["file"])
	if !library.IsBlobHash(file) {
		t.Fatalf("unexpected icon hash %q", file)
	}
	if !e.state.lib.HasBookmarkIconPreview(context.Background(), e.adminID, file) {
		t.Fatal("expected bookmark icon preview claim after upload")
	}
	// 仅上传预览、未挂到搜索引擎时搜索图标接口不可读
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/"+file, e.adminCookie, nil); res.code != http.StatusNotFound ||
		searchTestProblem(t, res).Detail != "图标不存在" {
		t.Fatalf("unattached icon should 404: %d %s", res.code, res.body)
	}

	// 挂到引擎后可以读取，带缓存与安全头；其他用户不可读
	engine := searchTestCreateEngine(t, e, map[string]any{
		"name": "图标引擎", "url": "https://icon.example/?q={query}", "icon": file,
	})
	engineID := searchTestStr(engine["id"])
	iconRes := e.jsonReq(http.MethodGet, "/api/search/icons/"+file, e.adminCookie, nil)
	if iconRes.code != http.StatusOK || string(iconRes.body) != string(searchTestPNG) {
		t.Fatalf("serve icon=%d len=%d", iconRes.code, len(iconRes.body))
	}
	if !strings.Contains(iconRes.header.Get("Content-Type"), "image/png") ||
		iconRes.header.Get("Cache-Control") != "private, max-age=31536000, immutable" ||
		iconRes.header.Get("X-Content-Type-Options") != "nosniff" ||
		iconRes.header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Fatalf("unexpected icon headers: %v", iconRes.header)
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/"+file, e.memberCookie, nil); res.code != http.StatusNotFound ||
		searchTestProblem(t, res).Detail != "图标不存在" {
		t.Fatalf("member should not read admin icon: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/not-a-hash", e.adminCookie, nil); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "file：图标名称不合法" {
		t.Fatalf("invalid icon name=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/"+strings.Repeat("a", 64), e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("missing icon should 404: %d %s", res.code, res.body)
	}

	if e.state.lib.HasBookmarkIconPreview(context.Background(), e.adminID, file) {
		t.Fatal("search engine attach should release bookmark icon preview claim")
	}

	// 成员不能盗用管理员上传的图标
	stolen := e.jsonReq(http.MethodPost, "/api/search/engines", e.memberCookie, map[string]any{
		"name": "盗图", "url": "https://steal.example/?q={query}", "icon": file,
	})
	if stolen.code != http.StatusBadRequest || searchTestProblem(t, stolen).Detail != "图标不存在或无权使用" {
		t.Fatalf("steal icon=%d %s", stolen.code, stolen.body)
	}

	// 上传校验
	if res := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": base64.StdEncoding.EncodeToString([]byte("not an image")), "mime": "text/plain",
	}); res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != "不支持的图标格式" {
		t.Fatalf("non-image upload=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": base64.StdEncoding.EncodeToString([]byte("not an image")), "mime": "image/png",
	}); res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != "图标内容不是图片" {
		t.Fatalf("fake image upload=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": "", "mime": "image/png",
	}); res.code != http.StatusBadRequest {
		t.Fatalf("empty data upload=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": "====", "mime": "image/png",
	}); res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != "图标数据为空" {
		t.Fatalf("empty decoded upload=%d %s", res.code, res.body)
	}
	big := append(append([]byte{}, searchTestPNG...), make([]byte, 512*1024)...)
	if res := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": base64.StdEncoding.EncodeToString(big), "mime": "image/png",
	}); res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != "图标不能超过 512KB" {
		t.Fatalf("oversized upload=%d %s", res.code, res.body)
	}

	// 清除图标后不可读且引用被移除
	if res := e.jsonReq(http.MethodPatch, "/api/search/engines/"+engineID, e.adminCookie, map[string]any{"icon": ""}); res.code != http.StatusOK ||
		searchTestDecode(t, res)["icon"] != "" {
		t.Fatalf("clear icon=%d %s", res.code, res.body)
	}
	if e.state.lib.RefHash(context.Background(), searchEngineIconOwnerType, engineID) != "" {
		t.Fatal("search engine icon ref should be removed")
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/"+file, e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("icon should 404 after clear: %d %s", res.code, res.body)
	}

	// 抓取图标：本地 httptest 站点
	iconServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(searchTestPNG)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><link rel="icon" href="/favicon.ico"></head><body>ok</body></html>`))
	}))
	defer iconServer.Close()
	fetchURL := iconServer.URL + "/search?q={query}"

	// 普通成员抓取内网地址被 SSRF 拦截（按旧实现吞掉网络错误后返回 404）
	memberFetch := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.memberCookie, map[string]any{"url": fetchURL})
	if memberFetch.code != http.StatusNotFound || searchTestProblem(t, memberFetch).Detail != "没有获取到网站图标，可以手动上传" {
		t.Fatalf("member private fetch=%d %s", memberFetch.code, memberFetch.body)
	}

	// 超级管理员允许抓取内网地址
	adminFetch := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.adminCookie, map[string]any{"url": fetchURL})
	if adminFetch.code != http.StatusOK {
		t.Fatalf("admin private fetch=%d %s", adminFetch.code, adminFetch.body)
	}
	fetchBody := searchTestDecode(t, adminFetch)
	fetchedFile := searchTestStr(fetchBody["file"])
	preview := searchTestStr(fetchBody["preview"])
	if !library.IsBlobHash(fetchedFile) || !strings.HasPrefix(preview, "data:image/png;base64,") {
		t.Fatalf("unexpected fetch response: %s", adminFetch.body)
	}
	previewRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(preview, "data:image/png;base64,"))
	if err != nil || string(previewRaw) != string(searchTestPNG) {
		t.Fatalf("unexpected preview data: %v", err)
	}
	if !e.state.lib.HasBookmarkIconPreview(context.Background(), e.adminID, fetchedFile) {
		t.Fatal("expected preview claim after fetch")
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/icons/"+fetchedFile, e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("fetched draft icon should not be readable before attach: %d %s", res.code, res.body)
	}

	// 抓取无图标站点返回 404
	noIconServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer noIconServer.Close()
	noIcon := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.adminCookie, map[string]any{"url": noIconServer.URL + "/?q={query}"})
	if noIcon.code != http.StatusNotFound || searchTestProblem(t, noIcon).Detail != "没有获取到网站图标，可以手动上传" {
		t.Fatalf("no icon fetch=%d %s", noIcon.code, noIcon.body)
	}

	// 抓取输入校验
	if res := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.memberCookie, map[string]any{"url": "ftp://example.com/?q={query}"}); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "只支持 http/https 地址" {
		t.Fatalf("bad fetch url=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.memberCookie, map[string]any{}); res.code != http.StatusBadRequest {
		t.Fatalf("missing fetch url=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.memberCookie, map[string]any{"url": "https://example.com/" + strings.Repeat("a", 2100)}); res.code != http.StatusBadRequest {
		t.Fatalf("long fetch url=%d %s", res.code, res.body)
	}
}

func TestSearchIconRateLimit(t *testing.T) {
	e := searchTestNewEnv(t, func(cfg *config.FileConfig) error {
		cfg.RateLimits.SearchIconPerMinute = 1
		return nil
	})
	data := base64.StdEncoding.EncodeToString(searchTestPNG)
	first := e.jsonReq(http.MethodPost, "/api/search/icons", e.adminCookie, map[string]any{
		"data": data, "mime": "image/png",
	})
	if first.code != http.StatusCreated {
		t.Fatalf("first icon request=%d %s", first.code, first.body)
	}
	second := e.jsonReq(http.MethodPost, "/api/search/icons/fetch", e.adminCookie, map[string]any{
		"url": "https://example.com/?q={query}",
	})
	if second.code != http.StatusTooManyRequests {
		t.Fatalf("second icon request should be rate limited: %d %s", second.code, second.body)
	}
	if p := searchTestProblem(t, second); p.Code != "RATE_LIMITED" || p.Detail != "操作搜索引擎图标每分钟最多 1 次" {
		t.Fatalf("unexpected rate problem: %+v", p)
	}
	// 其他用户不受影响
	other := e.jsonReq(http.MethodPost, "/api/search/icons", e.memberCookie, map[string]any{
		"data": data, "mime": "image/png",
	})
	if other.code != http.StatusCreated {
		t.Fatalf("member icon request should not be limited by admin: %d %s", other.code, other.body)
	}
}

func TestSearchHistory(t *testing.T) {
	e := searchTestNewEnv(t, nil)
	engines := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil))
	bingID := searchTestStr(engines["items"].([]any)[0].(map[string]any)["id"])

	// 关键词会 trim + 去重
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{"query": "  haven 搜索  "}); res.code != http.StatusNoContent {
		t.Fatalf("record history=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{"query": "haven 搜索"}); res.code != http.StatusNoContent {
		t.Fatalf("record duplicate history=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{"query": "另一个关键词"}); res.code != http.StatusNoContent {
		t.Fatalf("record second history=%d %s", res.code, res.body)
	}
	list := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))
	items := list["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 deduped history items: %v", list)
	}
	first := items[0].(map[string]any)
	if first["query"] != "另一个关键词" || first["engineId"] != bingID || first["engineName"] != "Bing" ||
		first["kind"] != "search" || searchTestNum(first["time"]) <= 0 || !id.IsUlid(searchTestStr(first["id"])) {
		t.Fatalf("unexpected latest history: %v", first)
	}

	// kind=search 超长关键词按 200 字符截断
	longQuery := strings.Repeat("关", 250)
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{"query": longQuery}); res.code != http.StatusNoContent {
		t.Fatalf("record truncated history=%d %s", res.code, res.body)
	}
	truncatedItems := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))["items"].([]any)
	gotTruncated := searchTestStr(truncatedItems[0].(map[string]any)["query"])
	if gotTruncated != strings.Repeat("关", 200) || len([]rune(gotTruncated)) != 200 {
		t.Fatalf("history query should truncate to 200 chars, got len=%d", len([]rune(gotTruncated)))
	}

	// 显式 engineId 覆盖当前引擎；无效 engineId 回落到当前引擎
	custom := searchTestCreateEngine(t, e, map[string]any{
		"name": "自定义", "url": "https://custom.example/?q={query}",
	})
	customID := searchTestStr(custom["id"])
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
		"query": "指定引擎", "engineId": customID,
	}); res.code != http.StatusNoContent {
		t.Fatalf("record with engine=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
		"query": "未知引擎回落", "engineId": id.New(),
	}); res.code != http.StatusNoContent {
		t.Fatalf("record fallback engine=%d %s", res.code, res.body)
	}
	items = searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))["items"].([]any)
	var specified, fallback map[string]any
	for _, entry := range items {
		m := entry.(map[string]any)
		switch m["query"] {
		case "指定引擎":
			specified = m
		case "未知引擎回落":
			fallback = m
		}
	}
	if specified == nil || specified["engineId"] != customID || specified["engineName"] != "自定义" {
		t.Fatalf("unexpected explicit engine history: %v", specified)
	}
	if fallback == nil || fallback["engineId"] != bingID || fallback["engineName"] != "Bing" {
		t.Fatalf("unexpected fallback engine history: %v", fallback)
	}

	// 删除引擎后历史 engineId 置空但保留 engineName
	if res := e.jsonReq(http.MethodDelete, "/api/search/engines/"+customID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete custom engine=%d %s", res.code, res.body)
	}
	items = searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))["items"].([]any)
	for _, entry := range items {
		m := entry.(map[string]any)
		if m["query"] == "指定引擎" {
			if m["engineId"] != nil || m["engineName"] != "自定义" {
				t.Fatalf("engine deletion should null engineId keep name: %v", m)
			}
		}
	}

	// 直接打开网址：归一化 + 不关联引擎
	if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
		"query": " https://example.com ", "kind": "url", "engineId": customID,
	}); res.code != http.StatusNoContent {
		t.Fatalf("record url history=%d %s", res.code, res.body)
	}
	items = searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))["items"].([]any)
	urlEntry := items[0].(map[string]any)
	if urlEntry["query"] != "https://example.com/" || urlEntry["kind"] != "url" ||
		urlEntry["engineId"] != nil || urlEntry["engineName"] != "" {
		t.Fatalf("unexpected url history: %v", urlEntry)
	}

	// 历史校验
	validation := []struct {
		body   map[string]any
		detail string
	}{
		{map[string]any{"query": "   "}, "query：请输入关键词"},
		{map[string]any{"query": strings.Repeat("关", 2049)}, "query：关键词过长"},
		{map[string]any{"query": strings.Repeat("关", 2049), "kind": "url"}, "query：关键词过长"},
		{map[string]any{"query": "ok", "kind": "bad"}, `kind：无效选项：期望以下之一 "search"|"url"`},
		{map[string]any{"query": "ok", "engineId": "bad"}, "engineId：ID 格式不正确"},
		{map[string]any{"query": "ok", "engineId": 1}, "engineId：无效输入：期望 string，实际接收 数字"},
		{map[string]any{"query": "ftp://example.com", "kind": "url"}, "只支持 http/https 地址"},
	}
	for _, tc := range validation {
		res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, tc.body)
		if res.code != http.StatusBadRequest || searchTestProblem(t, res).Detail != tc.detail {
			t.Fatalf("history invalid %v => %d %s (want %q)", tc.body, res.code, res.body, tc.detail)
		}
	}

	// 清空并验证默认 50 / 最大 100
	if res := e.jsonReq(http.MethodDelete, "/api/search/history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear history=%d %s", res.code, res.body)
	}
	for index := 0; index < 55; index++ {
		if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
			"query": "批量历史 " + strconv.Itoa(index),
		}); res.code != http.StatusNoContent {
			t.Fatalf("record batch history %d=%d %s", index, res.code, res.body)
		}
	}
	page := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))
	if len(page["items"].([]any)) != 50 {
		t.Fatalf("default history limit should be 50: %d", len(page["items"].([]any)))
	}
	more := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history?limit=100", e.adminCookie, nil))
	if len(more["items"].([]any)) != 55 {
		t.Fatalf("limit=100 should return 55: %d", len(more["items"].([]any)))
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/history?limit=101", e.adminCookie, nil); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "limit：数值过大：期望 number <=100" {
		t.Fatalf("history limit 101=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/history?limit=0", e.adminCookie, nil); res.code != http.StatusBadRequest ||
		searchTestProblem(t, res).Detail != "limit：数值过小：期望 number >=1" {
		t.Fatalf("history limit 0=%d %s", res.code, res.body)
	}

	// 保留条数跟随配置并裁剪
	searchTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Search.History = 3
		return nil
	})
	if res := e.jsonReq(http.MethodGet, "/api/search/history?limit=4", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("limit above configured max should 400: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/search/history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear history again=%d %s", res.code, res.body)
	}
	for index := 0; index < 5; index++ {
		if res := e.jsonReq(http.MethodPost, "/api/search/history", e.adminCookie, map[string]any{
			"query": "保留 " + strconv.Itoa(index),
		}); res.code != http.StatusNoContent {
			t.Fatalf("record retention history %d=%d %s", index, res.code, res.body)
		}
	}
	kept := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.adminCookie, nil))
	keptItems := kept["items"].([]any)
	if len(keptItems) != 3 || keptItems[0].(map[string]any)["query"] != "保留 4" ||
		keptItems[2].(map[string]any)["query"] != "保留 2" {
		t.Fatalf("unexpected retained history: %v", kept)
	}

	// 没有引擎/偏好时记录搜索历史会自动初始化默认 Bing 并写入
	empty := e.jsonReq(http.MethodPost, "/api/search/history", e.memberCookie, map[string]any{"query": "无引擎"})
	if empty.code != http.StatusNoContent {
		t.Fatalf("member history without engines=%d %s", empty.code, empty.body)
	}
	memberList := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/history", e.memberCookie, nil))
	memberItems := memberList["items"].([]any)
	if len(memberItems) != 1 {
		t.Fatalf("history without engine should auto-seed engine and record: %v", memberList)
	}
	if memberItems[0].(map[string]any)["query"] != "无引擎" ||
		memberItems[0].(map[string]any)["engineName"] != "Bing" {
		t.Fatalf("unexpected member history: %v", memberList)
	}
	memberEngines := searchTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/engines", e.memberCookie, nil))
	if len(memberEngines["items"].([]any)) != 1 {
		t.Fatalf("expected single default engine: %v", memberEngines)
	}
}

func TestSearchEngineExpectedUpdatedAtConflict(t *testing.T) {
	e := searchTestNewEnv(t, nil)
	if res := e.jsonReq(http.MethodGet, "/api/search/engines", e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("seed default engine=%d %s", res.code, res.body)
	}
	created := searchTestCreateEngine(t, e, map[string]any{
		"name": "版本引擎", "url": "https://version.example/?q={query}",
	})
	idValue := searchTestStr(created["id"])
	updatedAt := searchTestNum(created["updatedAt"])
	if updatedAt <= 0 {
		t.Fatalf("created engine should include updatedAt: %v", created)
	}

	stale := e.jsonReq(http.MethodPatch, "/api/search/engines/"+idValue, e.adminCookie, map[string]any{
		"name": "并发覆盖", "expectedUpdatedAt": 1,
	})
	if stale.code != http.StatusConflict || searchTestProblem(t, stale).Code != "SEARCH_ENGINE_CONFLICT" {
		t.Fatalf("stale patch should conflict: %d %s", stale.code, stale.body)
	}
	updated := e.jsonReq(http.MethodPatch, "/api/search/engines/"+idValue, e.adminCookie, map[string]any{
		"name": "版本引擎 2", "expectedUpdatedAt": updatedAt,
	})
	if updated.code != http.StatusOK {
		t.Fatalf("matching patch=%d %s", updated.code, updated.body)
	}
	latestUpdatedAt := searchTestNum(searchTestDecode(t, updated)["updatedAt"])

	staleDelete := e.jsonReq(http.MethodDelete, "/api/search/engines/"+idValue+"?expectedUpdatedAt=1", e.adminCookie, nil)
	if staleDelete.code != http.StatusConflict {
		t.Fatalf("stale delete should conflict: %d %s", staleDelete.code, staleDelete.body)
	}
	if res := e.jsonReq(http.MethodDelete,
		"/api/search/engines/"+idValue+"?expectedUpdatedAt="+strconv.FormatInt(latestUpdatedAt, 10),
		e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("matching delete=%d %s", res.code, res.body)
	}
}

func TestSearchConcurrentInvariantsAndEventOrdering(t *testing.T) {
	e := searchTestNewEnv(t, func(cfg *config.FileConfig) error {
		cfg.Limits.Search.Engines = 2
		cfg.Limits.Search.History = 100
		return nil
	})
	ctx := context.Background()

	// 并发首次读取只应初始化一个默认 Bing
	const readers = 8
	start := make(chan struct{})
	errCh := make(chan error, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := e.state.searchEngines(ctx, e.memberID); err != nil {
				errCh <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent engines read failed: %v", err)
	}
	rows, err := searchListEngineRows(ctx, e.db.SQL, e.memberID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != searchDefaultEngineName {
		t.Fatalf("concurrent initial read should create exactly one default engine: %+v", rows)
	}

	// 并发创建不能突破上限
	createStart := make(chan struct{})
	createErrs := make(chan error, 2)
	for index := 0; index < 2; index += 1 {
		index := index
		go func() {
			<-createStart
			_, err := e.state.searchCreateEngine(ctx, e.memberID, searchEngineInput{
				Name: "并发引擎 " + strconv.Itoa(index),
				URL:  "https://concurrent.example/?q={query}",
			})
			createErrs <- err
		}()
	}
	close(createStart)
	successCount := 0
	for index := 0; index < 2; index += 1 {
		if err := <-createErrs; err == nil {
			successCount += 1
		}
	}
	rows, err = searchListEngineRows(ctx, e.db.SQL, e.memberID)
	if err != nil {
		t.Fatal(err)
	}
	if successCount != 1 || len(rows) != 2 {
		t.Fatalf("concurrent create should respect limit: successes=%d rows=%d", successCount, len(rows))
	}

	// 并发删除不同引擎不能把最后一个删掉
	delStart := make(chan struct{})
	delErrs := make(chan error, 2)
	for _, row := range rows {
		row := row
		go func() {
			<-delStart
			delErrs <- e.state.searchDeleteEngine(ctx, e.memberID, row.ID, 0)
		}()
	}
	close(delStart)
	delSuccess := 0
	for index := 0; index < 2; index += 1 {
		if err := <-delErrs; err == nil {
			delSuccess += 1
		}
	}
	rows, err = searchListEngineRows(ctx, e.db.SQL, e.memberID)
	if err != nil {
		t.Fatal(err)
	}
	if delSuccess != 1 || len(rows) != 1 {
		t.Fatalf("concurrent delete should keep at least one engine: successes=%d rows=%d", delSuccess, len(rows))
	}

	// 并发记录/清空历史时，按推送顺序回放得到的状态应与最终数据库状态一致
	if err := e.state.searchClearHistory(ctx, e.memberID); err != nil {
		t.Fatal(err)
	}
	base := len(e.pushesFor("search", e.memberID))
	var opWG sync.WaitGroup
	opErrs := make(chan error, 12)
	for index := 0; index < 8; index += 1 {
		index := index
		opWG.Add(1)
		go func() {
			defer opWG.Done()
			_, err := e.state.searchRecordHistory(ctx, e.memberID, searchHistoryInput{
				Query: "并发历史 " + strconv.Itoa(index),
				Kind:  "search",
			})
			if err != nil {
				opErrs <- err
			}
		}()
	}
	for index := 0; index < 4; index += 1 {
		opWG.Add(1)
		go func() {
			defer opWG.Done()
			if err := e.state.searchClearHistory(ctx, e.memberID); err != nil {
				opErrs <- err
			}
		}()
	}
	opWG.Wait()
	close(opErrs)
	for err := range opErrs {
		t.Fatalf("concurrent history op failed: %v", err)
	}

	replayed := make(map[string]struct{})
	for _, push := range e.pushesFor("search", e.memberID)[base:] {
		payload := searchTestToMap(t, push.Data)
		switch payload["kind"] {
		case "history":
			item, ok := payload["item"].(map[string]any)
			if !ok {
				continue
			}
			replayed[searchTestStr(item["query"])] = struct{}{}
		case "history-cleared":
			replayed = make(map[string]struct{})
		}
	}
	finalItems, err := e.state.searchHistory(ctx, e.memberID, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed) != len(finalItems) {
		t.Fatalf("replayed event state=%v final db=%v", replayed, finalItems)
	}
	for _, item := range finalItems {
		if _, ok := replayed[item.Query]; !ok {
			t.Fatalf("final db item %q missing from replayed events: %v", item.Query, replayed)
		}
	}
}

func TestSearchHistoryAPIRoutesRegistered(t *testing.T) {
	// 直接确认书签历史路由由现有 bookmark_history.go 提供，搜索模块不重复注册。
	e := searchTestNewEnv(t, nil)
	res := e.jsonReq(http.MethodGet, "/api/search/bookmark-history", e.adminCookie, nil)
	if res.code != http.StatusOK {
		t.Fatalf("bookmark-history route should be available: %d %s", res.code, res.body)
	}
	// 也确认模板 URL 的主机解析与端口保留（用于图标抓取）
	parsed, err := url.Parse("http://127.0.0.1:8080/search?q=haven")
	if err != nil {
		t.Fatal(err)
	}
	host, err := searchHostOfTemplate("http://127.0.0.1:8080/search?q={query}")
	if err != nil || host != parsed.Host {
		t.Fatalf("searchHostOfTemplate=%q err=%v want=%q", host, err, parsed.Host)
	}
}
