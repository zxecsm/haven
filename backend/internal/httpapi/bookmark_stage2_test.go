package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

var bmkTestPNG = []byte{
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

type bmkTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type bmkTestEnv struct {
	t            *testing.T
	paths        config.Paths
	store        *config.Store
	db           *db.DB
	state        *serverState
	engine       *gin.Engine
	mu           sync.Mutex
	pushes       []bmkTestPush
	adminID      string
	memberID     string
	adminCookie  *http.Cookie
	memberCookie *http.Cookie
}

type bmkTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func bmkTestNewEnv(t *testing.T) *bmkTestEnv {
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
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	hash, err := password.Hash("bmk-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	adminID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: adminID, Username: "bmk_admin", DisplayName: "书签管理员", PasswordHash: hash, Role: "admin", IsSuperadmin: true,
	}); err != nil {
		t.Fatal(err)
	}
	memberID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: memberID, Username: "bmk_member", DisplayName: "书签成员", PasswordHash: hash, Role: "member",
	}); err != nil {
		t.Fatal(err)
	}
	env := &bmkTestEnv{t: t, paths: paths, store: store, db: database, adminID: adminID, memberID: memberID}
	state := newServerState(Deps{
		Env:     envCfg,
		Paths:   paths,
		Config:  store,
		Logger:  zap.NewNop(),
		DB:      database,
		Library: &library.Service{DB: database, Paths: paths},
		PushToUser: func(userID, topic string, data any) {
			env.mu.Lock()
			env.pushes = append(env.pushes, bmkTestPush{UserID: userID, Topic: topic, Data: data})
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
	state.registerBookmarkRoutes(api)
	state.registerBookmarkGroupRoutes(api)
	env.engine = engine
	return env
}

func (e *bmkTestEnv) request(method, path string, cookie *http.Cookie, body any, raw string, contentType string) *bmkTestResp {
	e.t.Helper()
	var reader io.Reader
	ct := ""
	if raw != "" {
		reader = strings.NewReader(raw)
		ct = contentType
	} else if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
		ct = "application/json"
	} else if contentType != "" {
		ct = contentType
	}
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	data, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &bmkTestResp{code: res.StatusCode, header: res.Header, body: data}
}

func (e *bmkTestEnv) jsonReq(method, path string, cookie *http.Cookie, body any) *bmkTestResp {
	return e.request(method, path, cookie, body, "", "")
}

func bmkTestDecode(t *testing.T, res *bmkTestResp) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode object failed: %v body=%s", err, res.body)
	}
	return out
}

func bmkTestDecodeArray(t *testing.T, res *bmkTestResp) []any {
	t.Helper()
	var out []any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode array failed: %v body=%s", err, res.body)
	}
	return out
}

func bmkTestNum(v any) int64 {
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

func bmkTestStr(v any) string {
	s, _ := v.(string)
	return s
}

func bmkTestProblem(t *testing.T, res *bmkTestResp) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(res.body, &p); err != nil {
		t.Fatalf("decode problem failed: %v body=%s", err, res.body)
	}
	return p
}

func bmkTestUpdateConfig(t *testing.T, e *bmkTestEnv, fn func(*config.FileConfig) error) {
	t.Helper()
	if _, err := e.store.Update(fn); err != nil {
		t.Fatal(err)
	}
}

func bmkTestPurgeBookmark(t *testing.T, e *bmkTestEnv, cookie *http.Cookie, idValue string) {
	t.Helper()
	res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", cookie, map[string]any{"ids": []string{idValue}})
	if res.code != http.StatusOK {
		t.Fatalf("trash failed: %d %s", res.code, res.body)
	}
	res = e.jsonReq(http.MethodPost, "/api/bookmarks/trash/purge", cookie, map[string]any{"ids": []string{idValue}})
	if res.code != http.StatusOK {
		t.Fatalf("purge failed: %d %s", res.code, res.body)
	}
}

func TestBmkStage2CRUDAndGroups(t *testing.T) {
	e := bmkTestNewEnv(t)
	tree := e.jsonReq(http.MethodGet, "/api/bookmarks/tree", e.adminCookie, nil)
	if tree.code != http.StatusOK {
		t.Fatalf("tree status %d %s", tree.code, tree.body)
	}
	treeBody := bmkTestDecode(t, tree)
	if len(treeBody["groups"].([]any)) != 0 {
		t.Fatalf("expected empty groups: %s", tree.body)
	}

	rootRes := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "开发组"})
	if rootRes.code != http.StatusCreated {
		t.Fatalf("create root group %d %s", rootRes.code, rootRes.body)
	}
	root := bmkTestDecode(t, rootRes)
	rootID := bmkTestStr(root["id"])
	time.Sleep(2 * time.Millisecond)
	childRes := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "前端", "parentId": rootID})
	if childRes.code != http.StatusCreated {
		t.Fatalf("create child group %d %s", childRes.code, childRes.body)
	}
	child := bmkTestDecode(t, childRes)
	childID := bmkTestStr(child["id"])

	createRes := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://www.Example.com", "title": "", "groupId": childID,
		"description": "  desc  ", "tags": []string{"alpha beta", " gamma "},
	})
	if createRes.code != http.StatusCreated {
		t.Fatalf("create bookmark %d %s", createRes.code, createRes.body)
	}
	bookmark := bmkTestDecode(t, createRes)
	bookmarkID := bmkTestStr(bookmark["id"])
	if bookmark["title"] != "example.com" || bookmark["url"] != "https://www.example.com/" {
		t.Fatalf("unexpected normalized bookmark: %s", createRes.body)
	}
	tags := bookmark["tags"].([]any)
	if len(tags) != 3 || tags[0] != "alpha" || tags[1] != "beta" || tags[2] != "gamma" {
		t.Fatalf("unexpected tags: %v", tags)
	}
	if bookmark["groupId"] != childID || bmkTestNum(bookmark["sortOrder"]) < 1024 || bookmark["deletedAt"] != nil {
		t.Fatalf("unexpected bookmark fields: %s", createRes.body)
	}
	createdUpdatedAt := bookmark["updatedAt"]

	treeBody = bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/tree", e.adminCookie, nil))
	counts := treeBody["counts"].(map[string]any)
	if bmkTestNum(counts["all"]) != 1 || bmkTestNum(counts["byGroup"].(map[string]any)[childID]) != 1 {
		t.Fatalf("unexpected tree counts: %v", counts)
	}
	groups := treeBody["groups"].([]any)
	if len(groups) != 2 {
		t.Fatalf("unexpected groups: %v", groups)
	}

	listRes := e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+childID+"&pageSize=200", e.adminCookie, nil)
	listBody := bmkTestDecode(t, listRes)
	if bmkTestNum(listBody["total"]) != 1 || len(listBody["items"].([]any)) != 1 {
		t.Fatalf("unexpected list: %s", listRes.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("scope group without groupId should be 400, got %d", res.code)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=bogus", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("invalid scope should be 400, got %d", res.code)
	}

	searchRes := e.jsonReq(http.MethodGet, "/api/bookmarks/search?q=beta", e.adminCookie, nil)
	if searchRes.code != http.StatusOK || len(bmkTestDecodeArray(t, searchRes)) != 1 {
		t.Fatalf("search failed: %d %s", searchRes.code, searchRes.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/search", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("search without q should be 400, got %d", res.code)
	}

	time.Sleep(2 * time.Millisecond)
	updateRes := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+bookmarkID, e.adminCookie, map[string]any{
		"title": "新标题", "description": "new desc", "tags": []string{"one two", "three"},
	})
	if updateRes.code != http.StatusOK {
		t.Fatalf("update %d %s", updateRes.code, updateRes.body)
	}
	updated := bmkTestDecode(t, updateRes)
	if updated["title"] != "新标题" || len(updated["tags"].([]any)) != 3 {
		t.Fatalf("unexpected updated bookmark: %s", updateRes.body)
	}
	conflictRes := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+bookmarkID, e.adminCookie, map[string]any{
		"title": "stale", "baseUpdatedAt": createdUpdatedAt,
	})
	if conflictRes.code != http.StatusConflict {
		t.Fatalf("expected 409 got %d %s", conflictRes.code, conflictRes.body)
	}
	if p := bmkTestProblem(t, conflictRes); p.Code != "BOOKMARK_CONFLICT" {
		t.Fatalf("unexpected conflict code: %+v", p)
	}

	for _, invalidURL := range []string{"javascript:alert(1)", "ftp://example.com", "not-a-url"} {
		if res := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": invalidURL}); res.code != http.StatusBadRequest {
			t.Fatalf("invalid url %s should be 400 got %d", invalidURL, res.code)
		}
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://ok.example/", "groupId": id.New()}); res.code != http.StatusBadRequest {
		t.Fatalf("missing group should be 400 got %d", res.code)
	}

	if res := e.jsonReq(http.MethodDelete, "/api/bookmark-groups/"+rootID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete root group %d %s", res.code, res.body)
	}
	if got := e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil); got.code != http.StatusNotFound {
		t.Fatalf("bookmark in deleted group should not be accessible: %d %s", got.code, got.body)
	}
	trash := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?pageSize=200", e.adminCookie, nil))
	trashItems := trash["items"].([]any)
	if len(trashItems) != 1 || bmkTestStr(trashItems[0].(map[string]any)["id"]) != bookmarkID {
		t.Fatalf("bookmark should be moved to trash: %s", trash)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{"ids": []string{bookmarkID}}); res.code != http.StatusOK {
		t.Fatalf("restore failed: %d %s", res.code, res.body)
	}
	restored := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil))
	if restored["groupId"] != nil {
		t.Fatalf("default restore should be ungrouped: %v", restored)
	}

	// 8 层允许，第 9 层拒绝
	var parentID any
	var topID string
	for depth := 1; depth <= 8; depth++ {
		body := map[string]any{"name": fmt.Sprintf("层级 %d", depth)}
		if parentID != nil {
			body["parentId"] = parentID
		}
		res := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, body)
		if res.code != http.StatusCreated {
			t.Fatalf("depth %d failed: %d %s", depth, res.code, res.body)
		}
		created := bmkTestDecode(t, res)
		parentID = created["id"]
		if depth == 1 {
			topID = bmkTestStr(created["id"])
		}
	}
	tooDeep := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "层级 9", "parentId": parentID})
	if tooDeep.code != http.StatusBadRequest {
		t.Fatalf("depth 9 should be 400 got %d", tooDeep.code)
	}
	if p := bmkTestProblem(t, tooDeep); !strings.Contains(p.Detail, "分组层级最多 8 层") {
		t.Fatalf("unexpected depth problem: %+v", p)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/bookmark-groups/"+topID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete depth root %d", res.code)
	}

	// 批量删除分组级联：书签进入回收站，不可再通过活跃接口访问
	p := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "批量父"}))
	pID := bmkTestStr(p["id"])
	c := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "批量子", "parentId": pID}))
	cID := bmkTestStr(c["id"])
	s := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "批量兄弟"}))
	sID := bmkTestStr(s["id"])
	bm := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://batch.example/", "groupId": cID}))
	bmID := bmkTestStr(bm["id"])
	batchRes := e.jsonReq(http.MethodPost, "/api/bookmark-groups/batch/delete", e.adminCookie, map[string]any{"ids": []string{pID, cID, sID}})
	if batchRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, batchRes)["removed"]) != 3 {
		t.Fatalf("batch delete groups failed: %d %s", batchRes.code, batchRes.body)
	}
	if got := e.jsonReq(http.MethodGet, "/api/bookmarks/"+bmID, e.adminCookie, nil); got.code != http.StatusNotFound {
		t.Fatalf("bookmark should be inaccessible after cascade delete: %d %s", got.code, got.body)
	}
	trashAfterBatch := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?pageSize=200", e.adminCookie, nil))
	foundTrashed := false
	for _, item := range trashAfterBatch["items"].([]any) {
		if bmkTestStr(item.(map[string]any)["id"]) == bmID {
			foundTrashed = true
			break
		}
	}
	if !foundTrashed {
		t.Fatalf("bookmark should be moved to trash after cascade delete: %s", trashAfterBatch)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{"ids": []string{bmID}}); res.code != http.StatusOK {
		t.Fatalf("restore after cascade delete failed: %d %s", res.code, res.body)
	}
	restoredBatch := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+bmID, e.adminCookie, nil))
	if restoredBatch["groupId"] != nil {
		t.Fatalf("default restore after cascade delete should be ungrouped: %s", restoredBatch)
	}

	// 分组不能移动到自身后代
	ga := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "A"}))
	gb := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "B", "parentId": ga["id"]}))
	moveSelf := e.jsonReq(http.MethodPatch, "/api/bookmark-groups/"+bmkTestStr(ga["id"]), e.adminCookie, map[string]any{"parentId": gb["id"]})
	if moveSelf.code != http.StatusBadRequest {
		t.Fatalf("move group into descendant should be 400 got %d", moveSelf.code)
	}
	// 分组部分移动追加、完整重排
	target := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "目标"}))["id"])
	source := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "来源"}))["id"])
	existingA := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "Existing A", "parentId": target}))["id"])
	existingB := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "Existing B", "parentId": target}))["id"])
	moved1 := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "Moved 1", "parentId": source}))["id"])
	moved2 := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "Moved 2", "parentId": source}))["id"])
	partial := e.jsonReq(http.MethodPost, "/api/bookmark-groups/reorder", e.adminCookie, map[string]any{"ids": []string{moved1, moved2}, "parentId": target})
	if partial.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, partial)["moved"]) != 2 {
		t.Fatalf("partial group reorder failed: %d %s", partial.code, partial.body)
	}
	treeAfter := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/tree", e.adminCookie, nil))
	childrenOfTarget := make([]string, 0)
	for _, item := range treeAfter["groups"].([]any) {
		g := item.(map[string]any)
		if bmkTestStr(g["parentId"]) == target {
			childrenOfTarget = append(childrenOfTarget, bmkTestStr(g["id"]))
		}
	}
	if strings.Join(childrenOfTarget, ",") != strings.Join([]string{existingA, existingB, moved1, moved2}, ",") {
		t.Fatalf("partial reorder should append to end: %v", childrenOfTarget)
	}
	fullOrder := []string{moved2, existingB, moved1, existingA}
	fullRes := e.jsonReq(http.MethodPost, "/api/bookmark-groups/reorder", e.adminCookie, map[string]any{"ids": fullOrder, "parentId": target})
	if fullRes.code != http.StatusOK {
		t.Fatalf("full group reorder failed: %d %s", fullRes.code, fullRes.body)
	}
	treeAfter = bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/tree", e.adminCookie, nil))
	childrenOfTarget = childrenOfTarget[:0]
	for _, item := range treeAfter["groups"].([]any) {
		g := item.(map[string]any)
		if bmkTestStr(g["parentId"]) == target {
			childrenOfTarget = append(childrenOfTarget, bmkTestStr(g["id"]))
		}
	}
	if strings.Join(childrenOfTarget, ",") != strings.Join(fullOrder, ",") {
		t.Fatalf("full reorder order mismatch: %v", childrenOfTarget)
	}

	// 新建分组的排序值只看同级，不受其他层级很大的 sort_order 影响
	hugeOrder := int64(1 << 50)
	if _, err := e.db.SQL.Exec("UPDATE bmk_group SET sort_order = ? WHERE id = ?", hugeOrder, existingA); err != nil {
		t.Fatal(err)
	}
	freshGroup := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "同级排序测试"}))
	if bmkTestNum(freshGroup["sortOrder"]) >= hugeOrder {
		t.Fatalf("new group sortOrder should ignore other parent max: %v", freshGroup)
	}

	e.mu.Lock()
	pushCount := len(e.pushes)
	e.mu.Unlock()
	if pushCount == 0 || e.pushes[0].Topic != "bookmarks" {
		t.Fatalf("expected bookmarks realtime push")
	}
}

func TestBmkStage2TrashRestoreAndGroupDelete(t *testing.T) {
	e := bmkTestNewEnv(t)
	uploadIcon := func(suffix string) string {
		data := append(append([]byte{}, bmkTestPNG...), []byte(suffix)...)
		res := e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.adminCookie, map[string]any{
			"data": base64.StdEncoding.EncodeToString(data), "mime": "image/png",
		})
		if res.code != http.StatusCreated {
			t.Fatalf("upload icon %s failed: %d %s", suffix, res.code, res.body)
		}
		return bmkTestStr(bmkTestDecode(t, res)["file"])
	}
	createGroup := func(cookie *http.Cookie, name string, parentID *string) string {
		body := map[string]any{"name": name}
		if parentID != nil {
			body["parentId"] = *parentID
		}
		res := e.jsonReq(http.MethodPost, "/api/bookmark-groups", cookie, body)
		if res.code != http.StatusCreated {
			t.Fatalf("create group %s failed: %d %s", name, res.code, res.body)
		}
		return bmkTestStr(bmkTestDecode(t, res)["id"])
	}

	// 回收站书签仍可读取图标，其他用户不可访问
	icon := uploadIcon("trash-icon")
	targetGroupID := createGroup(e.adminCookie, "目标分组", nil)
	existing := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://restore.example/existing", "title": "Existing", "groupId": targetGroupID,
	}))
	existingID := bmkTestStr(existing["id"])
	created := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://restore.example/icon", "title": "Icon Bookmark", "groupId": targetGroupID, "icon": icon,
	}))
	bookmarkID := bmkTestStr(created["id"])
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{bookmarkID}}); res.code != http.StatusOK {
		t.Fatalf("trash failed: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+icon, e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("trashed bookmark icon should remain readable: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+icon, e.memberCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("other user should not read trashed icon: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("trashed bookmark should not be accessible: %d %s", res.code, res.body)
	}

	// 恢复到指定分组并按目标分组末尾分配排序值
	restoreRes := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{bookmarkID}, "groupId": targetGroupID,
	})
	if restoreRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, restoreRes)["restored"]) != 1 {
		t.Fatalf("restore to group failed: %d %s", restoreRes.code, restoreRes.body)
	}
	restored := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil))
	if restored["groupId"] != targetGroupID || restored["icon"] != icon || restored["deletedAt"] != nil {
		t.Fatalf("unexpected restored bookmark: %v", restored)
	}
	existingAfter := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+existingID, e.adminCookie, nil))
	if bmkTestNum(restored["sortOrder"]) <= bmkTestNum(existingAfter["sortOrder"]) {
		t.Fatalf("restored sortOrder should be after existing: restored=%v existing=%v", restored["sortOrder"], existingAfter["sortOrder"])
	}

	// 不能恢复到其他用户的分组
	memberGroupID := createGroup(e.memberCookie, "成员分组", nil)
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{bookmarkID}}); res.code != http.StatusOK {
		t.Fatalf("re-trash failed: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{bookmarkID}, "groupId": memberGroupID,
	}); res.code != http.StatusBadRequest {
		t.Fatalf("restore to other user's group should be 400: %d %s", res.code, res.body)
	}
	stillTrashed := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?pageSize=200", e.adminCookie, nil))
	foundStillTrashed := false
	for _, item := range stillTrashed["items"].([]any) {
		if bmkTestStr(item.(map[string]any)["id"]) == bookmarkID {
			foundStillTrashed = true
		}
	}
	if !foundStillTrashed {
		t.Fatalf("failed restore should keep bookmark in trash: %v", stillTrashed)
	}

	// 不传 groupId / 显式 null 默认恢复到未分类
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{bookmarkID}, "groupId": nil,
	}); res.code != http.StatusOK {
		t.Fatalf("restore default failed: %d %s", res.code, res.body)
	}
	restoredDefault := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil))
	if restoredDefault["groupId"] != nil {
		t.Fatalf("explicit null restore should be ungrouped: %v", restoredDefault)
	}

	// 批量恢复按传入 ids 顺序追加
	multi1 := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://restore.example/m1", "title": "Multi 1",
	}))["id"])
	multi2 := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://restore.example/m2", "title": "Multi 2",
	}))["id"])
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{multi1, multi2}}); res.code != http.StatusOK {
		t.Fatalf("trash multi failed: %d %s", res.code, res.body)
	}
	multiGroupID := createGroup(e.adminCookie, "批量恢复分组", nil)
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{multi2, multi1}, "groupId": multiGroupID,
	}); res.code != http.StatusOK {
		t.Fatalf("restore multi failed: %d %s", res.code, res.body)
	}
	multiList := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+multiGroupID+"&pageSize=200", e.adminCookie, nil))
	multiTitles := make([]string, 0)
	for _, item := range multiList["items"].([]any) {
		multiTitles = append(multiTitles, bmkTestStr(item.(map[string]any)["title"]))
	}
	if strings.Join(multiTitles, ",") != "Multi 2,Multi 1" {
		t.Fatalf("restore multi order unexpected: %v", multiTitles)
	}

	// 删除分组：子树活跃书签进回收站、分享撤销、提交后发事件
	parentID := createGroup(e.adminCookie, "删除父", nil)
	childID := createGroup(e.adminCookie, "删除子", &parentID)
	outsideID := createGroup(e.adminCookie, "保留分组", nil)
	childBookmarkID := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://delete.example/child", "title": "Child", "groupId": childID,
	}))["id"])
	childTrashedBeforeID := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://delete.example/pre", "title": "PreTrashed", "groupId": childID,
	}))["id"])
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{childTrashedBeforeID}}); res.code != http.StatusOK {
		t.Fatalf("pre-trash failed: %d %s", res.code, res.body)
	}
	outsideBookmarkID := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://delete.example/outside", "title": "Outside", "groupId": outsideID,
	}))["id"])
	shareID := id.New()
	if _, err := e.db.SQL.Exec(
		`INSERT INTO share (id, user_id, kind, target_id, token, title, created_at)
		 VALUES (?, ?, 'bookmark_group', ?, ?, ?, ?)`,
		shareID, e.adminID, parentID, "token-"+shareID, "分组分享", time.Now().UnixMilli(),
	); err != nil {
		t.Fatalf("insert share failed: %v", err)
	}
	e.mu.Lock()
	pushStart := len(e.pushes)
	e.mu.Unlock()
	if res := e.jsonReq(http.MethodDelete, "/api/bookmark-groups/"+parentID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete parent group failed: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/"+childBookmarkID, e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("child bookmark should be inaccessible: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/"+outsideBookmarkID, e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("outside bookmark should remain active: %d %s", res.code, res.body)
	}
	treeAfter := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/tree", e.adminCookie, nil))
	for _, item := range treeAfter["groups"].([]any) {
		gid := bmkTestStr(item.(map[string]any)["id"])
		if gid == parentID || gid == childID {
			t.Fatalf("deleted subtree group %s still present", gid)
		}
	}
	trashAfterDelete := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?pageSize=200", e.adminCookie, nil))
	trashIDsSeen := make(map[string]bool)
	for _, item := range trashAfterDelete["items"].([]any) {
		trashIDsSeen[bmkTestStr(item.(map[string]any)["id"])] = true
	}
	if !trashIDsSeen[childBookmarkID] || !trashIDsSeen[childTrashedBeforeID] || trashIDsSeen[outsideBookmarkID] {
		t.Fatalf("unexpected trash after group delete: %v", trashIDsSeen)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{childBookmarkID}, "groupId": outsideID,
	}); res.code != http.StatusOK {
		t.Fatalf("restore trashed child bookmark failed: %d %s", res.code, res.body)
	}
	restoredChild := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+childBookmarkID, e.adminCookie, nil))
	if restoredChild["groupId"] != outsideID {
		t.Fatalf("restored child bookmark should use chosen group: %v", restoredChild)
	}
	var revokedAt *int64
	if err := e.db.SQL.QueryRow(`SELECT revoked_at FROM share WHERE id = ?`, shareID).Scan(&revokedAt); err != nil {
		t.Fatalf("query share revoked_at failed: %v", err)
	}
	if revokedAt == nil {
		t.Fatalf("group share should be revoked on group delete")
	}
	toStrings := func(value any) []string {
		switch list := value.(type) {
		case []string:
			return list
		case []any:
			out := make([]string, 0, len(list))
			for _, item := range list {
				if text, ok := item.(string); ok {
					out = append(out, text)
				}
			}
			return out
		}
		return nil
	}
	e.mu.Lock()
	pushes := append([]bmkTestPush(nil), e.pushes[pushStart:]...)
	e.mu.Unlock()
	removedEventIDs := make(map[string]bool)
	trashedEventIDs := make(map[string]bool)
	sharesEvent := false
	for _, push := range pushes {
		if push.Topic == "shares" {
			sharesEvent = true
			continue
		}
		data, ok := push.Data.(map[string]any)
		if !ok {
			continue
		}
		switch data["kind"] {
		case "group-removed":
			for _, gid := range toStrings(data["ids"]) {
				removedEventIDs[gid] = true
			}
		case "bookmark-trashed":
			for _, bid := range toStrings(data["ids"]) {
				trashedEventIDs[bid] = true
			}
		}
	}
	if !removedEventIDs[parentID] || !removedEventIDs[childID] {
		t.Fatalf("group-removed event ids unexpected: %v", removedEventIDs)
	}
	if !trashedEventIDs[childBookmarkID] || trashedEventIDs[childTrashedBeforeID] {
		t.Fatalf("bookmark-trashed event ids unexpected: %v", trashedEventIDs)
	}
	if !sharesEvent {
		t.Fatalf("expected shares realtime push after revoking group share")
	}
}

func TestBmkStage2TransactionRollbackAndIconProtection(t *testing.T) {
	e := bmkTestNewEnv(t)
	uploadIcon := func(suffix string) string {
		data := append(append([]byte{}, bmkTestPNG...), []byte(suffix)...)
		res := e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.adminCookie, map[string]any{
			"data": base64.StdEncoding.EncodeToString(data), "mime": "image/png",
		})
		if res.code != http.StatusCreated {
			t.Fatalf("upload icon %s failed: %d %s", suffix, res.code, res.body)
		}
		return bmkTestStr(bmkTestDecode(t, res)["file"])
	}
	iconA := uploadIcon("tx-a")
	iconB := uploadIcon("tx-b")
	iconC := uploadIcon("tx-c")
	iconD := uploadIcon("tx-d")
	ctx := context.Background()

	// SetRef 失败：创建书签整笔回滚，预览引用保留，不发送 bookmark-created
	if _, err := e.db.SQL.Exec(`CREATE TRIGGER bmk_fail_ref_insert BEFORE INSERT ON library_ref
		WHEN NEW.owner_type = 'bookmark_icon'
		BEGIN SELECT RAISE(ABORT, 'forced ref failure'); END`); err != nil {
		t.Fatalf("create trigger failed: %v", err)
	}
	e.mu.Lock()
	pushStart := len(e.pushes)
	e.mu.Unlock()
	failedCreate := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://rollback.example/create", "title": "Rollback Create", "icon": iconA,
	})
	if failedCreate.code != http.StatusInternalServerError {
		t.Fatalf("create should fail on ref insert: %d %s", failedCreate.code, failedCreate.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=all&pageSize=10", e.adminCookie, nil); res.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, res)["total"]) != 0 {
		t.Fatalf("failed create should rollback bookmark row: %s", res.body)
	}
	if !e.state.bmkHasIconPreview(ctx, e.adminID, iconA) {
		t.Fatalf("failed create should keep preview ref")
	}
	e.mu.Lock()
	for _, push := range e.pushes[pushStart:] {
		if data, ok := push.Data.(map[string]any); ok && data["kind"] == "bookmark-created" {
			e.mu.Unlock()
			t.Fatalf("failed create should not emit bookmark-created")
		}
	}
	e.mu.Unlock()
	if _, err := e.db.SQL.Exec(`DROP TRIGGER bmk_fail_ref_insert`); err != nil {
		t.Fatalf("drop trigger failed: %v", err)
	}
	createdRes := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://rollback.example/create", "title": "Rollback Create", "icon": iconA,
	})
	if createdRes.code != http.StatusCreated {
		t.Fatalf("create after trigger drop failed: %d %s", createdRes.code, createdRes.body)
	}
	created := bmkTestDecode(t, createdRes)
	bookmarkID := bmkTestStr(created["id"])
	if e.state.bmkHasIconPreview(ctx, e.adminID, iconA) {
		t.Fatalf("successful create should release preview ref")
	}

	// SetRef 失败：更新标题与图标整笔回滚
	if _, err := e.db.SQL.Exec(`CREATE TRIGGER bmk_fail_ref_insert BEFORE INSERT ON library_ref
		WHEN NEW.owner_type = 'bookmark_icon'
		BEGIN SELECT RAISE(ABORT, 'forced ref failure'); END`); err != nil {
		t.Fatalf("create update trigger failed: %v", err)
	}
	failedUpdate := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+bookmarkID, e.adminCookie, map[string]any{
		"title": "Changed", "icon": iconB,
	})
	if failedUpdate.code != http.StatusInternalServerError {
		t.Fatalf("update should fail on ref insert: %d %s", failedUpdate.code, failedUpdate.body)
	}
	stillOriginal := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+bookmarkID, e.adminCookie, nil))
	if stillOriginal["title"] != "Rollback Create" || stillOriginal["icon"] != iconA {
		t.Fatalf("failed update should rollback fields: %v", stillOriginal)
	}
	if !e.state.bmkHasIconPreview(ctx, e.adminID, iconB) {
		t.Fatalf("failed update should keep new preview ref")
	}
	if _, err := e.db.SQL.Exec(`DROP TRIGGER bmk_fail_ref_insert`); err != nil {
		t.Fatalf("drop update trigger failed: %v", err)
	}
	updatedRes := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+bookmarkID, e.adminCookie, map[string]any{
		"title": "Changed", "icon": iconB,
	})
	if updatedRes.code != http.StatusOK {
		t.Fatalf("update after trigger drop failed: %d %s", updatedRes.code, updatedRes.body)
	}
	if e.state.bmkHasIconPreview(ctx, e.adminID, iconB) {
		t.Fatalf("successful update should release preview ref")
	}

	// RemoveRef 失败：彻底删除回滚，书签留在回收站
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{bookmarkID}}); res.code != http.StatusOK {
		t.Fatalf("trash for purge failed: %d %s", res.code, res.body)
	}
	if _, err := e.db.SQL.Exec(`CREATE TRIGGER bmk_fail_ref_delete BEFORE DELETE ON library_ref
		WHEN OLD.owner_type = 'bookmark_icon'
		BEGIN SELECT RAISE(ABORT, 'forced ref delete failure'); END`); err != nil {
		t.Fatalf("create delete trigger failed: %v", err)
	}
	failedPurge := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/purge", e.adminCookie, map[string]any{"ids": []string{bookmarkID}})
	if failedPurge.code != http.StatusInternalServerError {
		t.Fatalf("purge should fail on ref delete: %d %s", failedPurge.code, failedPurge.body)
	}
	trashAfterFailedPurge := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?pageSize=200", e.adminCookie, nil))
	foundAfterFailedPurge := false
	for _, item := range trashAfterFailedPurge["items"].([]any) {
		if bmkTestStr(item.(map[string]any)["id"]) == bookmarkID {
			foundAfterFailedPurge = true
		}
	}
	if !foundAfterFailedPurge {
		t.Fatalf("failed purge should keep trashed bookmark: %v", trashAfterFailedPurge)
	}
	var refCount int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM library_ref WHERE owner_type = 'bookmark_icon' AND owner_id = ?`, bookmarkID).Scan(&refCount); err != nil {
		t.Fatalf("query icon ref count failed: %v", err)
	}
	if refCount != 1 {
		t.Fatalf("failed purge should keep icon ref, got %d", refCount)
	}
	if _, err := e.db.SQL.Exec(`DROP TRIGGER bmk_fail_ref_delete`); err != nil {
		t.Fatalf("drop delete trigger failed: %v", err)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/purge", e.adminCookie, map[string]any{"ids": []string{bookmarkID}}); res.code != http.StatusOK {
		t.Fatalf("purge after trigger drop failed: %d %s", res.code, res.body)
	}
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM library_ref WHERE owner_type = 'bookmark_icon' AND owner_id = ?`, bookmarkID).Scan(&refCount); err != nil {
		t.Fatalf("query purged icon ref count failed: %v", err)
	}
	if refCount != 0 {
		t.Fatalf("successful purge should remove icon ref, got %d", refCount)
	}

	// 懒抓取写入用 expectedIcon 保护用户手动编辑：不覆盖则保留用户图标
	newBookmark := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
		"url": "https://iconguard.example/", "title": "Icon Guard",
	}))
	guardID := bmkTestStr(newBookmark["id"])
	appliedIcon, err := e.state.bmkApplyIcon(ctx, e.adminID, guardID, "", iconC, false)
	if err != nil || appliedIcon != iconC {
		t.Fatalf("apply icon C failed: icon=%q err=%v", appliedIcon, err)
	}
	staleIcon, err := e.state.bmkApplyIcon(ctx, e.adminID, guardID, "", iconD, false)
	if err != nil || staleIcon != iconC {
		t.Fatalf("stale lazy icon should not overwrite user icon: icon=%q err=%v", staleIcon, err)
	}
	guardRow := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+guardID, e.adminCookie, nil))
	if guardRow["icon"] != iconC {
		t.Fatalf("stale lazy icon changed bookmark: %v", guardRow)
	}
	if !e.state.bmkHasIconPreview(ctx, e.adminID, iconD) {
		t.Fatalf("stale lazy icon should not release new preview")
	}
	forcedIcon, err := e.state.bmkApplyIcon(ctx, e.adminID, guardID, "", iconD, true)
	if err != nil || forcedIcon != iconD {
		t.Fatalf("forced icon overwrite failed: icon=%q err=%v", forcedIcon, err)
	}
	guardRow = bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/"+guardID, e.adminCookie, nil))
	if guardRow["icon"] != iconD || e.state.bmkHasIconPreview(ctx, e.adminID, iconD) {
		t.Fatalf("forced overwrite should update icon and release preview: %v", guardRow)
	}
}

func TestBmkStage2LimitsPaginationAndTrash(t *testing.T) {
	e := bmkTestNewEnv(t)
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Bookmarks.Count = 3
		cfg.Limits.Bookmarks.Groups = 1
		cfg.Limits.Bookmarks.Depth = 2
		return nil
	})
	g1 := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "g1"})
	if g1.code != http.StatusCreated {
		t.Fatalf("g1 %d %s", g1.code, g1.body)
	}
	g1ID := bmkTestStr(bmkTestDecode(t, g1)["id"])
	g2 := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "g2"})
	if g2.code != http.StatusBadRequest {
		t.Fatalf("group limit should be 400 got %d", g2.code)
	}
	if p := bmkTestProblem(t, g2); !strings.Contains(p.Detail, "分组数量已达上限（1 个）") {
		t.Fatalf("unexpected group limit problem: %+v", p)
	}
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Bookmarks.Groups = 3
		return nil
	})
	child := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "child", "parentId": g1ID})
	if child.code != http.StatusCreated {
		t.Fatalf("child depth 2 %d %s", child.code, child.body)
	}
	childID := bmkTestStr(bmkTestDecode(t, child)["id"])
	grand := e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "grand", "parentId": childID})
	if grand.code != http.StatusBadRequest {
		t.Fatalf("grand depth 3 should be 400 got %d", grand.code)
	}
	if p := bmkTestProblem(t, grand); !strings.Contains(p.Detail, "分组层级最多 2 层") {
		t.Fatalf("unexpected depth limit problem: %+v", p)
	}

	createdIDs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": fmt.Sprintf("https://limit.example/%d", i), "title": fmt.Sprintf("Limit %d", i)})
		if res.code != http.StatusCreated {
			t.Fatalf("create %d failed %d %s", i, res.code, res.body)
		}
		createdIDs = append(createdIDs, bmkTestStr(bmkTestDecode(t, res)["id"]))
	}
	over := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://limit.example/over"})
	if over.code != http.StatusBadRequest {
		t.Fatalf("bookmark limit should be 400 got %d", over.code)
	}
	if p := bmkTestProblem(t, over); !strings.Contains(p.Detail, "书签数量已达上限（3 个）") {
		t.Fatalf("unexpected bookmark limit problem: %+v", p)
	}
	for _, idValue := range createdIDs {
		bmkTestPurgeBookmark(t, e, e.adminCookie, idValue)
	}
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Bookmarks.Count = 20000
		cfg.Limits.Bookmarks.Groups = 1000
		cfg.Limits.Bookmarks.Depth = 8
		return nil
	})

	pool := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "分页测试"}))
	poolID := bmkTestStr(pool["id"])
	pagingIDs := make([]string, 0, 25)
	for i := 0; i < 25; i++ {
		res := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{
			"url": fmt.Sprintf("https://paging.example/%d", i), "title": fmt.Sprintf("Paging %02d", i), "groupId": poolID,
		})
		if res.code != http.StatusCreated {
			t.Fatalf("paging create %d %d %s", i, res.code, res.body)
		}
		pagingIDs = append(pagingIDs, bmkTestStr(bmkTestDecode(t, res)["id"]))
	}
	firstPage := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+poolID+"&page=1&pageSize=10", e.adminCookie, nil))
	if bmkTestNum(firstPage["total"]) != 25 || len(firstPage["items"].([]any)) != 10 {
		t.Fatalf("unexpected page1: %v", firstPage)
	}
	if firstPage["items"].([]any)[0].(map[string]any)["title"] != "Paging 00" {
		t.Fatalf("unexpected page1 first title")
	}
	if firstPage["nextCursor"] == nil {
		t.Fatalf("expected nextCursor")
	}
	secondPage := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+poolID+"&page=2&pageSize=10", e.adminCookie, nil))
	if secondPage["items"].([]any)[0].(map[string]any)["title"] != "Paging 10" {
		t.Fatalf("unexpected page2 first title: %v", secondPage)
	}
	lastPage := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+poolID+"&page=99&pageSize=10", e.adminCookie, nil))
	if bmkTestNum(lastPage["page"]) != 3 || len(lastPage["items"].([]any)) != 5 || lastPage["nextCursor"] != nil {
		t.Fatalf("unexpected last page: %v", lastPage)
	}

	cursorOrder := make([]string, 0, 25)
	cursor := ""
	for page := 0; page < 10; page++ {
		p := "/api/bookmarks/list?scope=group&groupId=" + poolID + "&limit=8"
		if cursor != "" {
			p += "&cursor=" + url.QueryEscape(cursor)
		}
		res := e.jsonReq(http.MethodGet, p, e.adminCookie, nil)
		if res.code != http.StatusOK {
			t.Fatalf("cursor page %d failed: %d %s", page, res.code, res.body)
		}
		body := bmkTestDecode(t, res)
		if bmkTestNum(body["page"]) != 1 {
			t.Fatalf("cursor page should report page=1")
		}
		for _, item := range body["items"].([]any) {
			cursorOrder = append(cursorOrder, bmkTestStr(item.(map[string]any)["title"]))
		}
		if body["nextCursor"] == nil {
			break
		}
		cursor = bmkTestStr(body["nextCursor"])
	}
	if len(cursorOrder) != 25 || cursorOrder[0] != "Paging 00" || cursorOrder[24] != "Paging 24" {
		t.Fatalf("unexpected cursor order: %v", cursorOrder)
	}
	badCursor := e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+poolID+"&cursor=broken", e.adminCookie, nil)
	if badCursor.code != http.StatusBadRequest {
		t.Fatalf("bad cursor should be 400 got %d", badCursor.code)
	}
	if p := bmkTestProblem(t, badCursor); p.Code != "CURSOR_INVALID" {
		t.Fatalf("unexpected cursor problem: %+v", p)
	}
	allSearch := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=all&q=Paging%2024&page=1&pageSize=60", e.adminCookie, nil))
	if bmkTestNum(allSearch["total"]) != 1 {
		t.Fatalf("expected one q match: %v", allSearch)
	}

	// 回收站与游标
	trashIDs := []string{pagingIDs[0], pagingIDs[1]}
	trashRes := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": trashIDs})
	if trashRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, trashRes)["trashed"]) != 2 {
		t.Fatalf("trash failed: %d %s", trashRes.code, trashRes.body)
	}
	trashFirst := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?q=Paging%200&pageSize=1", e.adminCookie, nil))
	if len(trashFirst["items"].([]any)) != 1 || trashFirst["nextCursor"] == nil {
		t.Fatalf("unexpected trash first page: %v", trashFirst)
	}
	trashCursor := bmkTestStr(trashFirst["nextCursor"])
	trashSecond := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash?q=Paging%200&pageSize=1&cursor="+url.QueryEscape(trashCursor), e.adminCookie, nil))
	if len(trashSecond["items"].([]any)) != 1 {
		t.Fatalf("unexpected trash second page: %v", trashSecond)
	}
	if trashSecond["items"].([]any)[0].(map[string]any)["id"] == trashFirst["items"].([]any)[0].(map[string]any)["id"] {
		t.Fatalf("trash cursor returned same item")
	}
	otherScope := e.jsonReq(http.MethodGet, "/api/bookmarks/trash?q=Paging%2000&pageSize=1&cursor="+url.QueryEscape(trashCursor), e.adminCookie, nil)
	if otherScope.code != http.StatusBadRequest || bmkTestProblem(t, otherScope).Code != "CURSOR_INVALID" {
		t.Fatalf("trash cursor scope mismatch should be 400 CURSOR_INVALID: %d %s", otherScope.code, otherScope.body)
	}
	countRes := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/trash/count", e.adminCookie, nil))
	if bmkTestNum(countRes["count"]) != 2 {
		t.Fatalf("trash count unexpected: %v", countRes)
	}
	restoreRes := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{"ids": []string{pagingIDs[0]}})
	if restoreRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, restoreRes)["restored"]) != 1 {
		t.Fatalf("restore failed: %d %s", restoreRes.code, restoreRes.body)
	}
	purgeRes := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/purge", e.adminCookie, map[string]any{"ids": []string{pagingIDs[1]}})
	if purgeRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, purgeRes)["purged"]) != 1 {
		t.Fatalf("purge failed: %d %s", purgeRes.code, purgeRes.body)
	}
	// 再次删除并清空
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{pagingIDs[0]}}); res.code != http.StatusOK {
		t.Fatalf("re-trash failed %d", res.code)
	}
	emptyRes := e.jsonReq(http.MethodDelete, "/api/bookmarks/trash", e.adminCookie, nil)
	if emptyRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, emptyRes)["purged"]) != 1 {
		t.Fatalf("empty trash failed: %d %s", emptyRes.code, emptyRes.body)
	}

	// 移动 / 重排 / 定位
	ga := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "排序A"}))["id"])
	gb := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmark-groups", e.adminCookie, map[string]any{"name": "排序B"}))["id"])
	orderIDs := make([]string, 0, 3)
	for _, title := range []string{"A", "B", "C"} {
		res := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://order.example/" + title, "title": title, "groupId": ga})
		if res.code != http.StatusCreated {
			t.Fatalf("order create %d", res.code)
		}
		orderIDs = append(orderIDs, bmkTestStr(bmkTestDecode(t, res)["id"]))
	}
	external := bmkTestStr(bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://order.example/ext", "title": "External", "groupId": gb}))["id"])
	placed := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+orderIDs[2]+"/position", e.adminCookie, map[string]any{"groupId": ga, "beforeId": orderIDs[0]})
	if placed.code != http.StatusOK {
		t.Fatalf("place failed %d %s", placed.code, placed.body)
	}
	listTitles := func(groupID string) []string {
		body := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+groupID+"&pageSize=200", e.adminCookie, nil))
		out := make([]string, 0)
		for _, item := range body["items"].([]any) {
			out = append(out, bmkTestStr(item.(map[string]any)["title"]))
		}
		return out
	}
	if got := strings.Join(listTitles(ga), ","); got != "C,A,B" {
		t.Fatalf("unexpected order after place: %s", got)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+orderIDs[2]+"/position", e.adminCookie, map[string]any{"groupId": ga, "beforeId": orderIDs[2]}); res.code != http.StatusOK {
		t.Fatalf("self place failed %d", res.code)
	}
	if got := strings.Join(listTitles(ga), ","); got != "C,A,B" {
		t.Fatalf("self place should be no-op, got %s", got)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+orderIDs[0]+"/position", e.adminCookie, map[string]any{"groupId": ga, "afterId": external}); res.code != http.StatusBadRequest {
		t.Fatalf("cross-group anchor place should be 400 got %d %s", res.code, res.body)
	}
	if got := strings.Join(listTitles(ga), ","); got != "C,A,B" {
		t.Fatalf("cross-group anchor should not change order, got %s", got)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/bookmarks/"+orderIDs[0]+"/position", e.adminCookie, map[string]any{"groupId": ga, "afterId": id.New()}); res.code != http.StatusNotFound {
		t.Fatalf("missing anchor place should be 404 got %d %s", res.code, res.body)
	}
	if got := strings.Join(listTitles(ga), ","); got != "C,A,B" {
		t.Fatalf("missing anchor should not change order, got %s", got)
	}
	moveRes := e.jsonReq(http.MethodPost, "/api/bookmarks/move", e.adminCookie, map[string]any{"ids": []string{orderIDs[0]}, "groupId": gb})
	if moveRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, moveRes)["moved"]) != 1 {
		t.Fatalf("move failed: %d %s", moveRes.code, moveRes.body)
	}
	reorderRes := e.jsonReq(http.MethodPost, "/api/bookmarks/reorder", e.adminCookie, map[string]any{"ids": []string{orderIDs[1], orderIDs[2]}, "groupId": ga})
	if reorderRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, reorderRes)["moved"]) != 2 {
		t.Fatalf("reorder failed: %d %s", reorderRes.code, reorderRes.body)
	}
	if got := strings.Join(listTitles(ga), ","); got != "B,C" {
		t.Fatalf("unexpected reorder result: %s", got)
	}

	// 动态 bulk 限制
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 1
		return nil
	})
	bulkFail := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{orderIDs[1], orderIDs[2]}})
	if bulkFail.code != http.StatusBadRequest {
		t.Fatalf("bulk limit should be 400 got %d", bulkFail.code)
	}
	if p := bmkTestProblem(t, bulkFail); !strings.Contains(p.Detail, "一次最多操作 1 项") {
		t.Fatalf("unexpected bulk problem: %+v", p)
	}
}

func TestBmkStage2ImportExport(t *testing.T) {
	e := bmkTestNewEnv(t)
	iconData := base64.StdEncoding.EncodeToString(append(append([]byte{}, bmkTestPNG...), []byte("import-icon")...))
	html := `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<DL><p>
<DT><H3>导入测试</H3>
<DL><p>
<DT><A HREF="https://import.example/one">Valid &#99999999; &amp; &#x110000; Entity</A>
<DD>desc &lt;ok&gt;
<DT><A HREF="https://import.example/one">Duplicate Same URL</A>
<DT><A HREF="http://user:pass@import.example/bad">Bad Credentials</A>
<DT><A HREF="https://import.example/icon" ICON="data:image/png;base64,` + iconData + `">Icon Bookmark</A>
</DL><p>
</DL><p>`
	imp := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, html, "text/html")
	if imp.code != http.StatusOK {
		t.Fatalf("import failed %d %s", imp.code, imp.body)
	}
	impBody := bmkTestDecode(t, imp)
	if bmkTestNum(impBody["groups"]) != 1 || bmkTestNum(impBody["bookmarks"]) != 2 || bmkTestNum(impBody["skipped"]) != 2 {
		t.Fatalf("unexpected import result: %s", imp.body)
	}
	search := bmkTestDecodeArray(t, e.jsonReq(http.MethodGet, "/api/bookmarks/search?q=import.example", e.adminCookie, nil))
	if len(search) != 2 {
		t.Fatalf("expected 2 imported bookmarks, got %v", search)
	}
	var valid, iconBookmark map[string]any
	for _, item := range search {
		m := item.(map[string]any)
		if m["url"] == "https://import.example/one" {
			valid = m
		}
		if m["url"] == "https://import.example/icon" {
			iconBookmark = m
		}
	}
	if valid == nil || iconBookmark == nil {
		t.Fatalf("missing imported bookmarks: %v", search)
	}
	title := bmkTestStr(valid["title"])
	if !strings.Contains(title, "&") || !strings.Contains(title, "Entity") || valid["description"] != "desc <ok>" {
		t.Fatalf("unexpected entity/description handling: %v", valid)
	}
	iconHash := bmkTestStr(iconBookmark["icon"])
	if len(iconHash) != 64 {
		t.Fatalf("expected imported icon hash, got %q", iconHash)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+iconHash, e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("imported icon should be readable: %d %s", res.code, res.body)
	}

	again := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, html, "text/html")
	if again.code != http.StatusOK {
		t.Fatalf("re-import failed %d %s", again.code, again.body)
	}
	againBody := bmkTestDecode(t, again)
	if bmkTestNum(againBody["groups"]) != 0 || bmkTestNum(againBody["bookmarks"]) != 0 || bmkTestNum(againBody["skipped"]) != 4 {
		t.Fatalf("unexpected re-import result: %s", again.body)
	}

	// JSON 顶层字符串与对象字段导入
	jsonStringHTML := `<DL><p>
<DT><A HREF="https://import-json.example/string">JSON String</A>
</DL><p>`
	jsonStrRes := e.jsonReq(http.MethodPost, "/api/bookmarks/import", e.adminCookie, jsonStringHTML)
	if jsonStrRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, jsonStrRes)["bookmarks"]) != 1 {
		t.Fatalf("json string import failed %d %s", jsonStrRes.code, jsonStrRes.body)
	}
	for _, field := range []string{"html", "content", "data", "text"} {
		fieldHTML := fmt.Sprintf(`<DL><p>
<DT><A HREF="https://import-json.example/%s">JSON %s</A>
</DL><p>`, field, field)
		res := e.jsonReq(http.MethodPost, "/api/bookmarks/import", e.adminCookie, map[string]any{field: fieldHTML})
		if res.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, res)["bookmarks"]) != 1 {
			t.Fatalf("json object field %s import failed %d %s", field, res.code, res.body)
		}
	}
	// 超过原 JSON 16MB 限制但未超 20MB 的导入应成功
	bigJSONHTML := strings.Repeat(" ", 17*1024*1024) + `
<DL><p>
<DT><A HREF="https://import-json.example/big">Big JSON</A>
</DL><p>`
	bigJSONRes := e.jsonReq(http.MethodPost, "/api/bookmarks/import", e.adminCookie, bigJSONHTML)
	if bigJSONRes.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, bigJSONRes)["bookmarks"]) != 1 {
		t.Fatalf("large json import failed %d %s", bigJSONRes.code, bigJSONRes.body)
	}

	exportRes := e.jsonReq(http.MethodGet, "/api/bookmarks/export", e.adminCookie, nil)
	if exportRes.code != http.StatusOK {
		t.Fatalf("export failed %d %s", exportRes.code, exportRes.body)
	}
	if ct := exportRes.header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("unexpected export content-type: %q", ct)
	}
	if cd := exportRes.header.Get("Content-Disposition"); cd != `attachment; filename="bookmarks.html"` {
		t.Fatalf("unexpected disposition: %q", cd)
	}
	exported := string(exportRes.body)
	for _, needle := range []string{
		"<!DOCTYPE NETSCAPE-Bookmark-file-1>",
		"<H3 ADD_DATE=",
		"导入测试",
		`HREF="https://import.example/one"`,
		"<DD>desc &lt;ok&gt;",
		`ICON="data:image/png;base64,`,
	} {
		if !strings.Contains(exported, needle) {
			t.Fatalf("export missing %q:\n%s", needle, exported)
		}
	}

	emptyImport := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, "   \n ", "text/html")
	if emptyImport.code != http.StatusBadRequest || bmkTestProblem(t, emptyImport).Detail != "导入内容为空" {
		t.Fatalf("empty import should be 400: %d %s", emptyImport.code, emptyImport.body)
	}

	huge := "data:image/png;base64," + strings.Repeat("A", 800_000)
	hugeHTML := `<DL><p>
<DT><A HREF="https://import-huge.example/" ICON="` + huge + `">Big Icon</A>
</DL><p>`
	hugeRes := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, hugeHTML, "text/html")
	if hugeRes.code != http.StatusOK {
		t.Fatalf("huge icon import failed %d %s", hugeRes.code, hugeRes.body)
	}
	hugeFound := bmkTestDecodeArray(t, e.jsonReq(http.MethodGet, "/api/bookmarks/search?q=import-huge.example", e.adminCookie, nil))
	if len(hugeFound) != 1 || hugeFound[0].(map[string]any)["icon"] != "" {
		t.Fatalf("huge icon should be ignored: %v", hugeFound)
	}

	count, err := bmkBookmarkCountAll(context.Background(), e.db.SQL, e.adminID)
	if err != nil {
		t.Fatal(err)
	}
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.Limits.Bookmarks.Count = count + 1
		return nil
	})
	oneMore := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, `<DL><p>
<DT><A HREF="https://import-limit.example/one">One</A>
</DL><p>`, "text/html")
	if oneMore.code != http.StatusOK || bmkTestNum(bmkTestDecode(t, oneMore)["bookmarks"]) != 1 {
		t.Fatalf("import under limit failed: %d %s", oneMore.code, oneMore.body)
	}
	over := e.request(http.MethodPost, "/api/bookmarks/import", e.adminCookie, nil, `<DL><p>
<DT><A HREF="https://import-limit.example/over">Over</A>
</DL><p>`, "text/html")
	if over.code != http.StatusBadRequest {
		t.Fatalf("import over limit should be 400 got %d", over.code)
	}
	if p := bmkTestProblem(t, over); !strings.Contains(p.Detail, "导入后会超过书签数量上限") {
		t.Fatalf("unexpected import limit problem: %+v", p)
	}

	// 深层分组压平
	nested := &bmkImportedRoot{Groups: []*bmkImportedGroup{{Name: "L1"}}}
	cur := nested.Groups[0]
	for i := 2; i <= 4; i++ {
		child := &bmkImportedGroup{Name: fmt.Sprintf("L%d", i), Bookmarks: []*bmkImportedBookmark{{Title: fmt.Sprintf("B%d", i), URL: "https://flatten.example/" + fmt.Sprint(i)}}}
		cur.Groups = []*bmkImportedGroup{child}
		cur = child
	}
	flattened := bmkFlattenImported(nested, 2)
	if len(flattened.Groups) != 1 || len(flattened.Groups[0].Groups) != 1 {
		t.Fatalf("unexpected flattened structure: %+v", flattened)
	}
	if len(flattened.Groups[0].Groups[0].Bookmarks) != 3 {
		t.Fatalf("deeper bookmarks should flatten into level 2: %+v", flattened.Groups[0].Groups[0].Bookmarks)
	}
}

func TestBmkStage2ExportIconTotalLimit(t *testing.T) {
	e := bmkTestNewEnv(t)
	bigIcon := append(append([]byte{}, bmkTestPNG...), make([]byte, bmkMaxExportIcon-len(bmkTestPNG))...)
	hash, err := e.state.bmkSaveIconBuffer(context.Background(), bigIcon, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	now := bmkNow()
	const total = 60
	for i := 0; i < total; i++ {
		if _, err := bmkBookmarkCreate(context.Background(), e.db.SQL, bmkCreateRowInput{
			ID:        bmkNewID(),
			UserID:    e.adminID,
			Title:     fmt.Sprintf("ExportCap %d", i),
			URL:       fmt.Sprintf("https://export-cap.example/%d", i),
			Icon:      hash,
			SortOrder: now + int64(i),
			Now:       now + int64(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	html, err := e.state.bmkExportBookmarks(context.Background(), e.adminID)
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`ICON="(data:[^"]+)"`).FindAllStringSubmatch(html, -1)
	if len(matches) == 0 || len(matches) >= total {
		t.Fatalf("expected icon embedding to be capped, got %d of %d", len(matches), total)
	}
	totalLen := 0
	for _, match := range matches {
		totalLen += len(match[1])
	}
	if totalLen > bmkMaxExportIconTotal {
		t.Fatalf("icon data uri total %d exceeds limit %d", totalLen, bmkMaxExportIconTotal)
	}
	expected := bmkMaxExportIconTotal / len(matches[0][1])
	if len(matches) != expected {
		t.Fatalf("expected %d embedded icons, got %d", expected, len(matches))
	}
}

func TestBmkStage2MetadataAndIcons(t *testing.T) {
	e := bmkTestNewEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(bmkTestPNG)
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>端口图标</title><link rel="icon" href="/favicon.ico"></head><body>hi</body></html>`))
		}
	}))
	defer server.Close()

	baseURL, _ := url.Parse("https://example.com/page")
	meta := bmkParsePageMetadata(`<html><head>
		<title> Example Site </title>
		<meta name="description" content="A demo description">
		<link rel="icon" href="/small.png" sizes="32x32">
		<link rel="apple-touch-icon" href="/apple.png" sizes="180x180">
	</head></html>`, baseURL)
	if meta.Title != "Example Site" || meta.Description != "A demo description" {
		t.Fatalf("unexpected parsed meta: %+v", meta)
	}
	if len(meta.IconCandidates) < 2 || meta.IconCandidates[0] != "https://example.com/apple.png" {
		t.Fatalf("unexpected icon candidates: %v", meta.IconCandidates)
	}
	foundFavicon := false
	for _, item := range meta.IconCandidates {
		if item == "https://example.com/favicon.ico" {
			foundFavicon = true
		}
	}
	if !foundFavicon {
		t.Fatalf("fallback favicon missing: %v", meta.IconCandidates)
	}

	// 普通成员 SSRF 拦截
	for _, rawURL := range []string{
		server.URL + "/page",
		"http://127.0.0.1/",
		"http://localhost:5555/",
		"http://10.0.0.1/",
		"http://172.16.0.1/",
		"http://192.168.1.1/admin",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/",
		"http://2130706433/",
		"http://0x7f000001/",
		"file:///etc/passwd",
		"ftp://example.com/",
	} {
		res := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.memberCookie, map[string]any{"url": rawURL})
		if res.code != http.StatusBadRequest {
			t.Fatalf("member fetch %s should be 400 got %d %s", rawURL, res.code, res.body)
		}
	}
	blocked := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.memberCookie, map[string]any{"url": server.URL + "/page"})
	if p := bmkTestProblem(t, blocked); p.Detail != "目标地址不允许访问" {
		t.Fatalf("unexpected ssrf detail: %+v", p)
	}

	// 超级管理员可抓内网
	fetchRes := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.adminCookie, map[string]any{"url": server.URL + "/page"})
	if fetchRes.code != http.StatusOK {
		t.Fatalf("admin fetch failed %d %s", fetchRes.code, fetchRes.body)
	}
	fetched := bmkTestDecode(t, fetchRes)
	iconHash := bmkTestStr(fetched["icon"])
	if fetched["title"] != "端口图标" || len(iconHash) != 64 || fetched["url"] != server.URL+"/page" {
		t.Fatalf("unexpected fetched metadata: %s", fetchRes.body)
	}
	iconRes := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+iconHash, e.adminCookie, nil)
	if iconRes.code != http.StatusOK {
		t.Fatalf("fetched icon read failed %d %s", iconRes.code, iconRes.body)
	}
	if !strings.Contains(iconRes.header.Get("Content-Type"), "image/png") {
		t.Fatalf("unexpected icon content-type: %q", iconRes.header.Get("Content-Type"))
	}
	if iconRes.header.Get("Cache-Control") != "private, max-age=31536000, immutable" ||
		iconRes.header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" ||
		iconRes.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected icon headers: %v", iconRes.header)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+iconHash, e.memberCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("member should not read admin icon: %d", res.code)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.adminCookie, map[string]any{"url": server.URL + "/json"}); res.code != http.StatusBadRequest || bmkTestProblem(t, res).Detail != "目标不是网页" {
		t.Fatalf("json page should be rejected: %d %s", res.code, res.body)
	}

	// 图标上传与预览归属
	previewPNG := append(append([]byte{}, bmkTestPNG...), []byte("preview-icon")...)
	uploadRes := e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.adminCookie, map[string]any{
		"data": base64.StdEncoding.EncodeToString(previewPNG), "mime": "image/png",
	})
	if uploadRes.code != http.StatusCreated {
		t.Fatalf("upload icon failed %d %s", uploadRes.code, uploadRes.body)
	}
	file := bmkTestStr(bmkTestDecode(t, uploadRes)["file"])
	if len(file) != 64 || !e.state.bmkHasIconPreview(context.Background(), e.adminID, file) {
		t.Fatalf("expected preview claim for %q", file)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+file, e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("admin preview icon should be readable: %d", res.code)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+file, e.memberCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("member preview icon should be 404: %d", res.code)
	}
	stolen := e.jsonReq(http.MethodPost, "/api/bookmarks", e.memberCookie, map[string]any{"url": "https://icon-owner.example/m", "icon": file})
	if stolen.code != http.StatusBadRequest || bmkTestProblem(t, stolen).Detail != "图标不存在或无权使用" {
		t.Fatalf("member stealing icon should be 400: %d %s", stolen.code, stolen.body)
	}
	createdRes := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://icon-owner.example/a", "icon": file})
	if createdRes.code != http.StatusCreated {
		t.Fatalf("create with preview icon failed %d %s", createdRes.code, createdRes.body)
	}
	created := bmkTestDecode(t, createdRes)
	createdID := bmkTestStr(created["id"])
	if created["icon"] != file {
		t.Fatalf("unexpected created icon: %v", created)
	}
	if e.state.bmkHasIconPreview(context.Background(), e.adminID, file) {
		t.Fatalf("preview ref should be released after saving bookmark")
	}
	requestIcon := e.jsonReq(http.MethodGet, "/api/bookmarks/"+createdID+"/icon", e.adminCookie, nil)
	if requestIcon.code != http.StatusFound || requestIcon.header.Get("Location") != "/api/bookmarks/icons/"+file {
		t.Fatalf("unexpected icon redirect: %d loc=%q", requestIcon.code, requestIcon.header.Get("Location"))
	}
	if requestIcon.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing no-store header: %v", requestIcon.header)
	}

	// 抓取图标保留自定义端口
	portBookmark := e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": server.URL + "/page", "title": "端口图标"})
	if portBookmark.code != http.StatusCreated {
		t.Fatalf("create port bookmark failed %d %s", portBookmark.code, portBookmark.body)
	}
	portID := bmkTestStr(bmkTestDecode(t, portBookmark)["id"])
	forced := e.jsonReq(http.MethodPost, "/api/bookmarks/"+portID+"/icon", e.adminCookie, nil)
	if forced.code != http.StatusOK {
		t.Fatalf("force fetch icon failed %d %s", forced.code, forced.body)
	}
	forcedIcon := bmkTestStr(bmkTestDecode(t, forced)["icon"])
	if len(forcedIcon) != 64 {
		t.Fatalf("expected fetched icon hash, got %q", forcedIcon)
	}

	// 缺失图标：后台抓取失败返回 404 空响应，手动重试返回 404 problem
	noIconRes := e.jsonReq(http.MethodPost, "/api/bookmarks", e.memberCookie, map[string]any{"url": "http://192.168.1.1/admin", "title": "内网"})
	if noIconRes.code != http.StatusCreated {
		t.Fatalf("create internal bookmark failed %d %s", noIconRes.code, noIconRes.body)
	}
	noIconID := bmkTestStr(bmkTestDecode(t, noIconRes)["id"])
	getIcon := e.jsonReq(http.MethodGet, "/api/bookmarks/"+noIconID+"/icon", e.memberCookie, nil)
	if getIcon.code != http.StatusNotFound || len(getIcon.body) != 0 {
		t.Fatalf("missing icon GET should be empty 404: %d body=%q", getIcon.code, getIcon.body)
	}
	retry := e.jsonReq(http.MethodPost, "/api/bookmarks/"+noIconID+"/icon", e.memberCookie, nil)
	if retry.code != http.StatusNotFound || bmkTestProblem(t, retry).Detail != "没有找到可用的网站图标" {
		t.Fatalf("missing icon retry should be 404 problem: %d %s", retry.code, retry.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+strings.Repeat("a", 32)+".exe", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("invalid icon name should be 400 got %d", res.code)
	}
	if res := e.jsonReq(http.MethodGet, "/api/bookmarks/icons/"+strings.Repeat("a", 64), e.adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("missing icon name should be 404 got %d", res.code)
	}
	time.Sleep(30 * time.Millisecond)
}

func TestBmkStage2BookmarkHistory(t *testing.T) {
	e := bmkTestNewEnv(t)
	first := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://history.example/1", "title": "历史一"}))
	firstID := bmkTestStr(first["id"])
	second := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.adminCookie, map[string]any{"url": "https://history.example/2", "title": "历史二"}))
	secondID := bmkTestStr(second["id"])

	if res := e.jsonReq(http.MethodPost, "/api/search/bookmark-history", e.adminCookie, map[string]any{"bookmarkId": firstID}); res.code != http.StatusNoContent {
		t.Fatalf("record history first failed %d %s", res.code, res.body)
	}
	time.Sleep(2 * time.Millisecond)
	if res := e.jsonReq(http.MethodPost, "/api/search/bookmark-history", e.adminCookie, map[string]any{"bookmarkId": secondID}); res.code != http.StatusNoContent {
		t.Fatalf("record history second failed %d %s", res.code, res.body)
	}
	list := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/bookmark-history", e.adminCookie, nil))
	items := list["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["bookmarkId"] != secondID {
		t.Fatalf("unexpected history list: %v", list)
	}
	one := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/bookmark-history?limit=1", e.adminCookie, nil))
	if len(one["items"].([]any)) != 1 {
		t.Fatalf("expected limit=1 history: %v", one)
	}
	if res := e.jsonReq(http.MethodGet, "/api/search/bookmark-history?limit=0", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("invalid history limit should be 400 got %d", res.code)
	}
	missing := e.jsonReq(http.MethodPost, "/api/search/bookmark-history", e.adminCookie, map[string]any{"bookmarkId": id.New()})
	if missing.code != http.StatusNotFound || bmkTestProblem(t, missing).Detail != "书签不存在" {
		t.Fatalf("missing bookmark history record should be 404: %d %s", missing.code, missing.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash", e.adminCookie, map[string]any{"ids": []string{secondID}}); res.code != http.StatusOK {
		t.Fatalf("trash history bookmark failed %d", res.code)
	}
	afterTrash := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/bookmark-history", e.adminCookie, nil))
	for _, item := range afterTrash["items"].([]any) {
		if item.(map[string]any)["bookmarkId"] == secondID {
			t.Fatalf("trashed bookmark should not appear in history")
		}
	}
	if res := e.jsonReq(http.MethodPost, "/api/bookmarks/trash/restore", e.adminCookie, map[string]any{"ids": []string{secondID}}); res.code != http.StatusOK {
		t.Fatalf("restore history bookmark failed %d", res.code)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/search/bookmark-history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear history failed %d %s", res.code, res.body)
	}
	cleared := bmkTestDecode(t, e.jsonReq(http.MethodGet, "/api/search/bookmark-history", e.adminCookie, nil))
	if len(cleared["items"].([]any)) != 0 {
		t.Fatalf("history should be empty after clear: %v", cleared)
	}
}

func TestBmkStage2RateLimits(t *testing.T) {
	e := bmkTestNewEnv(t)
	bmkTestUpdateConfig(t, e, func(cfg *config.FileConfig) error {
		cfg.RateLimits.BookmarkMetadataPerMinute = 1
		cfg.RateLimits.BookmarkIconPerMinute = 1
		return nil
	})
	firstFetch := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.memberCookie, map[string]any{"url": "ftp://example.com/"})
	if firstFetch.code != http.StatusBadRequest {
		t.Fatalf("first metadata request should hit handler 400 got %d", firstFetch.code)
	}
	secondFetch := e.jsonReq(http.MethodPost, "/api/bookmarks/fetch", e.memberCookie, map[string]any{"url": "ftp://example.com/"})
	if secondFetch.code != http.StatusTooManyRequests {
		t.Fatalf("second metadata request should be 429 got %d %s", secondFetch.code, secondFetch.body)
	}
	if p := bmkTestProblem(t, secondFetch); p.Code != "RATE_LIMITED" || p.Detail != "获取网站信息每分钟最多 1 次" {
		t.Fatalf("unexpected metadata rate problem: %+v", p)
	}

	data := base64.StdEncoding.EncodeToString(bmkTestPNG)
	firstIcon := e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.memberCookie, map[string]any{"data": data, "mime": "image/png"})
	if firstIcon.code != http.StatusCreated {
		t.Fatalf("first icon upload failed %d %s", firstIcon.code, firstIcon.body)
	}
	secondIcon := e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.memberCookie, map[string]any{"data": data, "mime": "image/png"})
	if secondIcon.code != http.StatusTooManyRequests {
		t.Fatalf("second icon upload should be 429 got %d %s", secondIcon.code, secondIcon.body)
	}
	if p := bmkTestProblem(t, secondIcon); p.Code != "RATE_LIMITED" || p.Detail != "操作书签图标每分钟最多 1 次" {
		t.Fatalf("unexpected icon rate problem: %+v", p)
	}

	// 已有图标的懒加载 GET 不占用抓取额度
	file := bmkTestStr(bmkTestDecode(t, firstIcon)["file"])
	created := bmkTestDecode(t, e.jsonReq(http.MethodPost, "/api/bookmarks", e.memberCookie, map[string]any{"url": "https://skip-limit.example/", "icon": file}))
	createdID := bmkTestStr(created["id"])
	for i := 0; i < 2; i++ {
		res := e.jsonReq(http.MethodGet, "/api/bookmarks/"+createdID+"/icon", e.memberCookie, nil)
		if res.code != http.StatusFound {
			t.Fatalf("existing icon GET %d should redirect got %d %s", i, res.code, res.body)
		}
	}
}
