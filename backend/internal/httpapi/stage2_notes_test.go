package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type stage2NotesPush struct {
	UserID string
	Topic  string
	Data   any
}

type stage2NotesEnv struct {
	t           testing.TB
	state       *serverState
	engine      *gin.Engine
	db          *db.DB
	store       *config.Store
	mu          sync.Mutex
	pushes      []stage2NotesPush
	adminUser   *db.UserRow
	aliceUser   *db.UserRow
	adminCookie string
	aliceCookie string
}

func stage2NewNotesEnv(t *testing.T) *stage2NotesEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, env)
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
	e := &stage2NotesEnv{t: t, db: database, store: store}
	admin := e.createUser("admin", "admin")
	alice := e.createUser("alice", "alice")
	e.adminUser = admin
	e.aliceUser = alice

	state := newServerState(Deps{
		Env: env, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		PushToUser: func(userID, topic string, data any) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.pushes = append(e.pushes, stage2NotesPush{UserID: userID, Topic: topic, Data: data})
		},
	})
	e.state = state
	e.adminCookie = e.cookieFor(admin.ID)
	e.aliceCookie = e.cookieFor(alice.ID)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(RequestIDMiddleware(), ErrorMiddleware(zap.NewNop()), BodyParserMiddleware(), state.session.attachUser())
	api := engine.Group("/api")
	state.registerNoteRoutes(api)
	state.registerNotebookRoutes(api)
	e.engine = engine
	return e
}

func (e *stage2NotesEnv) createUser(username, display string) *db.UserRow {
	e.t.Helper()
	row, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: username, DisplayName: display, PasswordHash: "x", Role: "member",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return row
}

func (e *stage2NotesEnv) cookieFor(userID string) string {
	e.t.Helper()
	sess, err := e.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "stage2-test"})
	if err != nil {
		e.t.Fatal(err)
	}
	return "sid=" + sess.Token
}

type stage2NotesResp struct {
	code   int
	header http.Header
	body   []byte
}

func (r *stage2NotesResp) json(t testing.TB, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode json: %v body=%s", err, string(r.body))
	}
}

func (r *stage2NotesResp) mapData(t testing.TB) map[string]any {
	t.Helper()
	var out map[string]any
	r.json(t, &out)
	return out
}

func (r *stage2NotesResp) problemData(t testing.TB) map[string]any {
	t.Helper()
	out := r.mapData(t)
	return out
}

func (e *stage2NotesEnv) do(method, path, cookie string, body any) *stage2NotesResp {
	e.t.Helper()
	var reader io.Reader
	contentType := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}
	return e.doRaw(method, path, cookie, reader, contentType, -1)
}

func (e *stage2NotesEnv) doRaw(method, path, cookie string, reader io.Reader, contentType string, contentLength int64) *stage2NotesResp {
	e.t.Helper()
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &stage2NotesResp{code: res.StatusCode, header: res.Header, body: body}
}

func (e *stage2NotesEnv) expect(res *stage2NotesResp, status int) *stage2NotesResp {
	e.t.Helper()
	if res.code != status {
		e.t.Fatalf("status=%d want %d body=%s", res.code, status, string(res.body))
	}
	return res
}

func (e *stage2NotesEnv) createNote(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	res := e.expect(e.do(http.MethodPost, "/api/notes", cookie, body), http.StatusCreated)
	return res.mapData(e.t)
}

func (e *stage2NotesEnv) createNotebook(cookie, name string, parentID *string) map[string]any {
	e.t.Helper()
	payload := map[string]any{"name": name}
	if parentID != nil {
		payload["parentId"] = *parentID
	}
	res := e.expect(e.do(http.MethodPost, "/api/notebooks", cookie, payload), http.StatusCreated)
	return res.mapData(e.t)
}

func stage2Str(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func stage2Num(m map[string]any, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func stage2Arr(m map[string]any, key string) []any {
	if v, ok := m[key].([]any); ok {
		return v
	}
	return nil
}

func stage2Code(p map[string]any) string   { return stage2Str(p, "code") }
func stage2Detail(p map[string]any) string { return stage2Str(p, "detail") }

func TestStage2NotesCoreFTSAndBody(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	// malformed JSON / wrong framework errors
	bad := e.doRaw(http.MethodPost, "/api/notes", admin, strings.NewReader("{bad"), "application/json", -1)
	if bad.code != http.StatusBadRequest || stage2Code(bad.problemData(t)) != "BAD_REQUEST" || stage2Detail(bad.problemData(t)) != "请求体格式不正确" {
		t.Fatalf("malformed json: %d %s", bad.code, bad.body)
	}
	tooLarge := e.doRaw(http.MethodPost, "/api/notes", admin, nil, "application/json", noteBodyLimit+1)
	if tooLarge.code != http.StatusRequestEntityTooLarge || stage2Code(tooLarge.problemData(t)) != "PAYLOAD_TOO_LARGE" || stage2Detail(tooLarge.problemData(t)) != "请求体超过允许的大小" {
		t.Fatalf("too large note: %d %s", tooLarge.code, tooLarge.body)
	}
	tooLargeImport := e.doRaw(http.MethodPost, "/api/notes/import", admin, nil, "application/json", noteImportBodyLimit+1)
	if tooLargeImport.code != http.StatusRequestEntityTooLarge || stage2Code(tooLargeImport.problemData(t)) != "PAYLOAD_TOO_LARGE" {
		t.Fatalf("too large import: %d %s", tooLargeImport.code, tooLargeImport.body)
	}

	// create note
	created := e.createNote(admin, map[string]any{
		"title":   "数据库性能优化清单",
		"content": "# 索引\n\n查询计划里出现全表扫描时，先补索引。\n\nSQLite 需要 ANALYZE。",
		"tags":    []string{"性能", "SQLite"},
	})
	if len(stage2Str(created, "id")) != 26 {
		t.Fatalf("bad id: %v", created["id"])
	}
	if tags := stage2Arr(created, "tags"); len(tags) != 2 || tags[0] != "性能" || tags[1] != "SQLite" {
		t.Fatalf("tags=%v", created["tags"])
	}
	if strings.Contains(stage2Str(created, "excerpt"), "#") {
		t.Fatalf("excerpt has markup: %v", created["excerpt"])
	}
	if created["snippet"] != nil {
		t.Fatalf("expected snippet null")
	}
	noteID := stage2Str(created, "id")

	// validation errors
	emptyTitle := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "   "})
	if emptyTitle.code != 400 || stage2Detail(emptyTitle.problemData(t)) != "title：标题不能为空" {
		t.Fatalf("empty title: %d %s", emptyTitle.code, emptyTitle.body)
	}
	badTag := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "x", "tags": []string{"ok", ""}})
	if badTag.code != 400 || !strings.Contains(stage2Detail(badTag.problemData(t)), "tags.1：") {
		t.Fatalf("bad tag: %d %s", badTag.code, badTag.body)
	}

	// FTS search 3+ chars
	res := e.expect(e.do(http.MethodGet, "/api/notes?q=%E6%80%A7%E8%83%BD%E4%BC%98%E5%8C%96", admin, nil), http.StatusOK)
	data := res.mapData(t)
	items := stage2Arr(data, "items")
	if len(items) == 0 {
		t.Fatalf("fts search empty: %s", res.body)
	}
	first := items[0].(map[string]any)
	snippet, _ := first["snippet"].(string)
	if !strings.Contains(snippet, "<mark>") {
		t.Fatalf("expected snippet mark: %v", first)
	}
	if _, ok := first["rank"].(float64); !ok {
		t.Fatalf("expected rank: %v", first)
	}

	// short LIKE fallback
	likeRes := e.expect(e.do(http.MethodGet, "/api/notes?q=%E7%B4%A2%E5%BC%95", admin, nil), http.StatusOK)
	likeItems := stage2Arr(likeRes.mapData(t), "items")
	if len(likeItems) == 0 {
		t.Fatalf("like search empty")
	}

	// tag filter
	tagRes := e.expect(e.do(http.MethodGet, "/api/notes?tag=%E6%80%A7%E8%83%BD", admin, nil), http.StatusOK)
	if len(stage2Arr(tagRes.mapData(t), "items")) == 0 {
		t.Fatalf("tag filter empty")
	}

	// update title + FTS sync + revision
	draftPut := e.expect(e.do(http.MethodPut, "/api/notes/"+noteID+"/draft", admin, map[string]any{
		"title": "草稿标题", "content": "草稿正文", "tags": []string{"含 空格"},
	}), http.StatusOK)
	if stage2Num(draftPut.mapData(t), "savedAt") <= 0 {
		t.Fatalf("missing savedAt")
	}
	draftGet := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusOK)
	draft := draftGet.mapData(t)
	if tags := stage2Arr(draft, "tags"); len(tags) != 1 || tags[0] != "含 空格" {
		t.Fatalf("draft tags=%v", draft["tags"])
	}

	updated := e.expect(e.do(http.MethodPatch, "/api/notes/"+noteID, admin, map[string]any{
		"title": "向量检索方案", "content": "关于向量数据库的新笔记", "tags": []string{"新标签"},
	}), http.StatusOK).mapData(t)
	if stage2Str(updated, "title") != "向量检索方案" || stage2Str(updated, "content") != "关于向量数据库的新笔记" {
		t.Fatalf("update failed: %v", updated)
	}
	oldSearch := e.expect(e.do(http.MethodGet, "/api/notes?q=%E6%95%B0%E6%8D%AE%E5%BA%93%E6%80%A7%E8%83%BD", admin, nil), http.StatusOK)
	if len(stage2Arr(oldSearch.mapData(t), "items")) != 0 {
		t.Fatalf("stale fts hit: %s", oldSearch.body)
	}
	newSearch := e.expect(e.do(http.MethodGet, "/api/notes?q=%E5%90%91%E9%87%8F%E6%A3%80%E7%B4%A2", admin, nil), http.StatusOK)
	if len(stage2Arr(newSearch.mapData(t), "items")) == 0 {
		t.Fatalf("new fts miss: %s", newSearch.body)
	}
	draftAfter := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusOK)
	if string(bytes.TrimSpace(draftAfter.body)) == "null" {
		t.Fatalf("draft should be preserved after note update: %s", draftAfter.body)
	}
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusNoContent)
	draftCleared := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusOK)
	if string(bytes.TrimSpace(draftCleared.body)) != "null" {
		t.Fatalf("draft should be cleared explicitly: %s", draftCleared.body)
	}
	revs := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/revisions", admin, nil), http.StatusOK).mapData(t)
	revItems := stage2Arr(revs, "items")
	if len(revItems) != 1 {
		t.Fatalf("revision count=%d", len(revItems))
	}
	revID := stage2Str(revItems[0].(map[string]any), "id")
	revDetail := e.expect(e.do(http.MethodGet, "/api/notes/revisions/"+revID, admin, nil), http.StatusOK).mapData(t)
	if !strings.Contains(stage2Str(revDetail, "content"), "查询计划") {
		t.Fatalf("revision content mismatch: %v", revDetail)
	}
	clearRevs := e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID+"/revisions", admin, nil), http.StatusOK).mapData(t)
	if stage2Num(clearRevs, "removed") != 1 {
		t.Fatalf("clear revisions: %v", clearRevs)
	}

	// direct overwrite: outdated baseUpdatedAt is ignored and previous content is kept in revisions
	base := stage2Num(updated, "updatedAt")
	overwritten := e.expect(e.do(http.MethodPatch, "/api/notes/"+noteID, admin, map[string]any{
		"content": "stale", "baseUpdatedAt": base - 1,
	}), http.StatusOK).mapData(t)
	if stage2Str(overwritten, "content") != "stale" {
		t.Fatalf("direct overwrite failed: %v", overwritten)
	}
	revsAfterOverwrite := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/revisions", admin, nil), http.StatusOK).mapData(t)
	overwriteItems := stage2Arr(revsAfterOverwrite, "items")
	if len(overwriteItems) != 1 || !strings.Contains(stage2Str(overwritten, "content"), "stale") {
		t.Fatalf("overwrite revision count=%d", len(overwriteItems))
	}
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID+"/revisions", admin, nil), http.StatusOK)

	// pagination cursor
	for i := 0; i < 3; i++ {
		e.createNote(admin, map[string]any{"title": "分页笔记 " + string(rune('A'+i)), "content": "用于验证游标分页"})
	}
	page1 := e.expect(e.do(http.MethodGet, "/api/notes?limit=2", admin, nil), http.StatusOK).mapData(t)
	p1Items := stage2Arr(page1, "items")
	if len(p1Items) != 2 || stage2Str(page1, "nextCursor") == "" {
		t.Fatalf("page1 unexpected: %v", page1)
	}
	cursor := stage2Str(page1, "nextCursor")
	page2 := e.expect(e.do(http.MethodGet, "/api/notes?limit=2&cursor="+cursor, admin, nil), http.StatusOK).mapData(t)
	p2Items := stage2Arr(page2, "items")
	if len(p2Items) != 2 || stage2Str(p2Items[0].(map[string]any), "id") == stage2Str(p1Items[0].(map[string]any), "id") {
		t.Fatalf("page2 unexpected: %v", page2)
	}
	badCursor := e.do(http.MethodGet, "/api/notes?cursor=not-a-cursor", admin, nil)
	if badCursor.code != 400 || stage2Detail(badCursor.problemData(t)) != "分页游标无效" {
		t.Fatalf("bad cursor: %d %s", badCursor.code, badCursor.body)
	}

	// search pagination 50 per page
	keyword := "分页关键词xyz"
	for i := 0; i < 55; i++ {
		e.createNote(admin, map[string]any{"title": "搜索分页", "content": keyword + " " + string(rune('a'+i%26))})
	}
	sp1 := e.expect(e.do(http.MethodGet, "/api/notes?q="+keyword+"&limit=50", admin, nil), http.StatusOK).mapData(t)
	if len(stage2Arr(sp1, "items")) != 50 || stage2Str(sp1, "nextCursor") == "" {
		t.Fatalf("search page1 len=%d cursor=%v", len(stage2Arr(sp1, "items")), sp1["nextCursor"])
	}
	sp2 := e.expect(e.do(http.MethodGet, "/api/notes?q="+keyword+"&limit=50&cursor="+stage2Str(sp1, "nextCursor"), admin, nil), http.StatusOK).mapData(t)
	if len(stage2Arr(sp2, "items")) != 5 || sp2["nextCursor"] != nil {
		t.Fatalf("search page2 unexpected: %v", sp2)
	}

	// delete one and check 404 + FTS index synced
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, admin, nil), http.StatusNotFound)
	deletedSearch := e.expect(e.do(http.MethodGet, "/api/notes?q=%E5%90%91%E9%87%8F%E6%A3%80%E7%B4%A2", admin, nil), http.StatusOK).mapData(t)
	for _, item := range stage2Arr(deletedSearch, "items") {
		if stage2Str(item.(map[string]any), "id") == noteID {
			t.Fatalf("deleted note still in FTS results")
		}
	}
}

func TestStage2NotesTreePositionDraftsTrashBatch(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	folderA := e.createNotebook(admin, "分类 A", nil)
	folderB := e.createNotebook(admin, "分类 B", nil)
	folderAID, folderBID := stage2Str(folderA, "id"), stage2Str(folderB, "id")

	parent := e.createNote(admin, map[string]any{"title": "父笔记", "content": "p", "notebookId": folderAID})
	parentID := stage2Str(parent, "id")
	child := e.createNote(admin, map[string]any{"title": "子笔记", "content": "c", "parentNoteId": parentID})
	childID := stage2Str(child, "id")
	if stage2Str(child, "notebookId") != folderAID || stage2Str(child, "parentNoteId") != parentID {
		t.Fatalf("child inheritance failed: %v", child)
	}
	// cycle detection (before detaching child)
	cycle := e.do(http.MethodPatch, "/api/notes/"+parentID, admin, map[string]any{"parentNoteId": childID})
	if cycle.code != 400 || stage2Detail(cycle.problemData(t)) != "不能把笔记移动到自己的子笔记下" {
		t.Fatalf("cycle should fail: %d %s", cycle.code, cycle.body)
	}
	updated := e.expect(e.do(http.MethodPatch, "/api/notes/"+childID, admin, map[string]any{"notebookId": folderBID}), http.StatusOK).mapData(t)
	if stage2Str(updated, "notebookId") != folderBID || updated["parentNoteId"] != nil {
		t.Fatalf("detach invariant failed: %v", updated)
	}

	// tree and lazy tree children/path
	tree := e.expect(e.do(http.MethodGet, "/api/notes/tree", admin, nil), http.StatusOK).mapData(t)
	if len(stage2Arr(tree, "folders")) < 2 || len(stage2Arr(tree, "notes")) < 2 {
		t.Fatalf("tree unexpected: %v", tree)
	}
	// restore child back under parent for path checks
	e.expect(e.do(http.MethodPatch, "/api/notes/"+childID, admin, map[string]any{"parentNoteId": parentID}), http.StatusOK)
	rootPage := e.expect(e.do(http.MethodGet, "/api/notes/tree/children?parentType=root&limit=50", admin, nil), http.StatusOK).mapData(t)
	rootFolders := stage2Arr(rootPage, "folders")
	foundHasChild := false
	for _, item := range rootFolders {
		m := item.(map[string]any)
		if stage2Str(m, "id") == folderAID && m["hasChildren"] == true {
			foundHasChild = true
		}
	}
	if !foundHasChild {
		t.Fatalf("root folder hasChildren missing: %v", rootPage)
	}
	folderPage := e.expect(e.do(http.MethodGet, "/api/notes/tree/children?parentType=folder&parentId="+folderAID, admin, nil), http.StatusOK).mapData(t)
	foldNotes := stage2Arr(folderPage, "notes")
	if len(foldNotes) != 1 || stage2Str(foldNotes[0].(map[string]any), "id") != parentID || foldNotes[0].(map[string]any)["hasChildren"] != true {
		t.Fatalf("folder children unexpected: %v", folderPage)
	}
	notePage := e.expect(e.do(http.MethodGet, "/api/notes/tree/children?parentType=note&parentId="+parentID, admin, nil), http.StatusOK).mapData(t)
	noteChildren := stage2Arr(notePage, "notes")
	if len(noteChildren) != 1 || stage2Str(noteChildren[0].(map[string]any), "id") != childID {
		t.Fatalf("note children unexpected: %v", notePage)
	}
	missingParent := e.do(http.MethodGet, "/api/notes/tree/children?parentType=folder", admin, nil)
	if missingParent.code != 400 || stage2Detail(missingParent.problemData(t)) != "参数：缺少父节点 ID" {
		t.Fatalf("tree children refine: %d %s", missingParent.code, missingParent.body)
	}
	path := e.expect(e.do(http.MethodGet, "/api/notes/tree/path/"+childID, admin, nil), http.StatusOK).mapData(t)
	pathFolders := stage2Arr(path, "folders")
	pathNotes := stage2Arr(path, "notes")
	if len(pathFolders) != 1 || stage2Str(pathFolders[0].(map[string]any), "id") != folderAID {
		t.Fatalf("path folders: %v", path)
	}
	if len(pathNotes) != 1 || stage2Str(pathNotes[0].(map[string]any), "id") != parentID {
		t.Fatalf("path notes: %v", path)
	}

	// position: A then B; move B after A; self anchor unchanged
	e.createNote(admin, map[string]any{"title": "排序旧锚点", "content": "old"})
	na := e.createNote(admin, map[string]any{"title": "排序锚点 A", "content": "a"})
	nb := e.createNote(admin, map[string]any{"title": "排序锚点 B", "content": "b"})
	naID, nbID := stage2Str(na, "id"), stage2Str(nb, "id")
	e.expect(e.do(http.MethodPatch, "/api/notes/"+nbID+"/position", admin, map[string]any{"afterId": naID}), http.StatusOK)
	list := e.expect(e.do(http.MethodGet, "/api/notes?limit=100", admin, nil), http.StatusOK).mapData(t)
	idsOrder := make([]string, 0)
	for _, item := range stage2Arr(list, "items") {
		idsOrder = append(idsOrder, stage2Str(item.(map[string]any), "id"))
	}
	idxA, idxB := -1, -1
	for i, v := range idsOrder {
		if v == naID {
			idxA = i
		}
		if v == nbID {
			idxB = i
		}
	}
	if idxA < 0 || idxB != idxA+1 {
		t.Fatalf("position order wrong: A=%d B=%d order=%v", idxA, idxB, idsOrder)
	}
	e.expect(e.do(http.MethodPatch, "/api/notes/"+naID+"/position", admin, map[string]any{"beforeId": naID}), http.StatusOK)
	list2 := e.expect(e.do(http.MethodGet, "/api/notes?limit=100", admin, nil), http.StatusOK).mapData(t)
	idsOrder2 := make([]string, 0)
	for _, item := range stage2Arr(list2, "items") {
		idsOrder2 = append(idsOrder2, stage2Str(item.(map[string]any), "id"))
	}
	idxA2, idxB2 := -1, -1
	for i, v := range idsOrder2 {
		if v == naID {
			idxA2 = i
		}
		if v == nbID {
			idxB2 = i
		}
	}
	if idxB2 != idxA2+1 {
		t.Fatalf("self anchor changed order: %v", idsOrder2)
	}
	bothAnchors := e.do(http.MethodPatch, "/api/notes/"+naID+"/position", admin, map[string]any{"beforeId": nbID, "afterId": nbID})
	if bothAnchors.code != 400 || stage2Detail(bothAnchors.problemData(t)) != "参数：不能同时指定前后锚点" {
		t.Fatalf("both anchors: %d %s", bothAnchors.code, bothAnchors.body)
	}

	// stats
	stats := e.expect(e.do(http.MethodGet, "/api/notes/stats", admin, nil), http.StatusOK).mapData(t)
	if stage2Num(stats, "folders") != 2 || stage2Num(stats, "notes") < 3 {
		t.Fatalf("stats unexpected: %v", stats)
	}

	// delete parent subtree, drafts cleaned, restore keeps revisions
	e.expect(e.do(http.MethodPut, "/api/notes/"+parentID+"/draft", admin, map[string]any{"title": "父草稿", "content": "draft", "tags": []string{}}), http.StatusOK)
	e.expect(e.do(http.MethodPut, "/api/notes/"+childID+"/draft", admin, map[string]any{"title": "子草稿", "content": "draft2", "tags": []string{}}), http.StatusOK)
	// create revision on parent
	e.expect(e.do(http.MethodPatch, "/api/notes/"+parentID, admin, map[string]any{"content": "p2"}), http.StatusOK)
	e.expect(e.do(http.MethodDelete, "/api/notes/"+parentID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodGet, "/api/notes/"+parentID, admin, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodGet, "/api/notes/"+childID, admin, nil), http.StatusNotFound)
	trash := e.expect(e.do(http.MethodGet, "/api/notes/trash?limit=50", admin, nil), http.StatusOK).mapData(t)
	trashItems := stage2Arr(trash, "items")
	foundRoot := false
	for _, item := range trashItems {
		m := item.(map[string]any)
		if stage2Str(m, "id") == parentID {
			foundRoot = true
			if stage2Num(m, "childCount") != 1 {
				t.Fatalf("trash childCount=%v", m["childCount"])
			}
		}
		if stage2Str(m, "id") == childID {
			t.Fatalf("child should not be trash root")
		}
	}
	if !foundRoot {
		t.Fatalf("trash root missing: %v", trash)
	}
	restored := e.expect(e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": parentID}), http.StatusOK).mapData(t)
	if stage2Num(restored, "restored") != 2 {
		t.Fatalf("restore subtree count: %v", restored)
	}
	e.expect(e.do(http.MethodGet, "/api/notes/"+childID+"/draft", admin, nil), http.StatusOK)
	// draft should be null
	childDraft := e.expect(e.do(http.MethodGet, "/api/notes/"+childID+"/draft", admin, nil), http.StatusOK)
	if string(bytes.TrimSpace(childDraft.body)) != "null" {
		t.Fatalf("draft should be cleaned: %s", childDraft.body)
	}
	parentRevs := e.expect(e.do(http.MethodGet, "/api/notes/"+parentID+"/revisions", admin, nil), http.StatusOK).mapData(t)
	if len(stage2Arr(parentRevs, "items")) == 0 {
		t.Fatalf("revisions lost after restore")
	}

	// trash cursor invalid
	badTrashCursor := e.do(http.MethodGet, "/api/notes/trash?cursor=broken", admin, nil)
	if badTrashCursor.code != 400 || stage2Detail(badTrashCursor.problemData(t)) != "回收站游标无效" {
		t.Fatalf("bad trash cursor: %d %s", badTrashCursor.code, badTrashCursor.body)
	}

	// batch move order/dedupe + spacing
	n1 := e.createNote(admin, map[string]any{"title": "批量1"})
	n2 := e.createNote(admin, map[string]any{"title": "批量2"})
	n3 := e.createNote(admin, map[string]any{"title": "批量3"})
	ids := []string{stage2Str(n3, "id"), stage2Str(n1, "id"), stage2Str(n2, "id"), stage2Str(n3, "id")}
	moved := e.expect(e.do(http.MethodPost, "/api/notes/batch/move", admin, map[string]any{"ids": ids, "notebookId": nil}), http.StatusOK).mapData(t)
	if stage2Num(moved, "moved") != 3 {
		t.Fatalf("batch move count: %v", moved)
	}
	movedNotes := stage2Arr(moved, "notes")
	if len(movedNotes) != 3 || stage2Str(movedNotes[0].(map[string]any), "id") != ids[0] {
		t.Fatalf("batch move order: %v", movedNotes)
	}
	if stage2Num(movedNotes[0].(map[string]any), "sortOrder")-stage2Num(movedNotes[1].(map[string]any), "sortOrder") != 1024 {
		t.Fatalf("batch move spacing wrong")
	}

	// dynamic bulk limit
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	denied := e.do(http.MethodPost, "/api/notes/batch/delete", admin, map[string]any{"ids": ids[:3]})
	if denied.code != 400 || !strings.Contains(stage2Detail(denied.problemData(t)), "一次最多操作 2 项") {
		t.Fatalf("bulk limit denied: %d %s", denied.code, denied.body)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 5000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	del := e.expect(e.do(http.MethodPost, "/api/notes/batch/delete", admin, map[string]any{"ids": ids}), http.StatusOK).mapData(t)
	if stage2Num(del, "removed") != 3 {
		t.Fatalf("batch delete: %v", del)
	}
	restoreBatch := e.expect(e.do(http.MethodPost, "/api/notes/trash/restore-batch", admin, map[string]any{"ids": ids}), http.StatusOK).mapData(t)
	if stage2Num(restoreBatch, "restored") != 3 || stage2Num(restoreBatch, "skipped") != 0 {
		t.Fatalf("restore batch: %v", restoreBatch)
	}
	e.expect(e.do(http.MethodPost, "/api/notes/batch/delete", admin, map[string]any{"ids": ids}), http.StatusOK)
	purgeBatch := e.expect(e.do(http.MethodPost, "/api/notes/trash/purge", admin, map[string]any{"ids": ids}), http.StatusOK).mapData(t)
	if stage2Num(purgeBatch, "purged") != 3 || stage2Num(purgeBatch, "skipped") != 0 {
		t.Fatalf("purge batch: %v", purgeBatch)
	}
	purgeNote := e.createNote(admin, map[string]any{"title": "永久删除检索词", "content": "永久删除检索词内容"})
	purgeNoteID := stage2Str(purgeNote, "id")
	e.expect(e.do(http.MethodDelete, "/api/notes/"+purgeNoteID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodPost, "/api/notes/trash/purge", admin, map[string]any{"ids": []string{purgeNoteID}}), http.StatusOK)
	purgeSearch := e.expect(e.do(http.MethodGet, "/api/notes?q=%E6%B0%B8%E4%B9%85%E5%88%A0%E9%99%A4%E6%A3%80%E7%B4%A2%E8%AF%8D", admin, nil), http.StatusOK).mapData(t)
	for _, item := range stage2Arr(purgeSearch, "items") {
		if stage2Str(item.(map[string]any), "id") == purgeNoteID {
			t.Fatalf("purged note still in FTS results")
		}
	}
	recreated := e.createNote(admin, map[string]any{"title": "永久删除检索词", "content": "永久删除检索词内容"})
	recreatedID := stage2Str(recreated, "id")
	recreatedSearch := e.expect(e.do(http.MethodGet, "/api/notes?q=%E6%B0%B8%E4%B9%85%E5%88%A0%E9%99%A4%E6%A3%80%E7%B4%A2%E8%AF%8D", admin, nil), http.StatusOK).mapData(t)
	reItems := stage2Arr(recreatedSearch, "items")
	if len(reItems) != 1 || stage2Str(reItems[0].(map[string]any), "id") != recreatedID {
		t.Fatalf("recreated note FTS results unexpected: %v", recreatedSearch)
	}

	// empty trash removes folders with active notes too
	folder := e.createNotebook(admin, "清空回收站分类", nil)
	folderID := stage2Str(folder, "id")
	folderNote := e.createNote(admin, map[string]any{"title": "分类内活跃笔记", "content": "inside", "notebookId": folderID})
	folderNoteID := stage2Str(folderNote, "id")
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+folderID, admin, nil), http.StatusNoContent)
	trashedNormal := e.createNote(admin, map[string]any{"title": "普通回收站笔记", "content": "trash"})
	e.expect(e.do(http.MethodDelete, "/api/notes/"+stage2Str(trashedNormal, "id"), admin, nil), http.StatusNoContent)
	empty := e.expect(e.do(http.MethodDelete, "/api/notes/trash", admin, nil), http.StatusOK).mapData(t)
	if stage2Num(empty, "removed") < 2 {
		t.Fatalf("empty trash removed=%v", empty["removed"])
	}
	treeAfter := e.expect(e.do(http.MethodGet, "/api/notes/tree", admin, nil), http.StatusOK).mapData(t)
	for _, item := range stage2Arr(treeAfter, "notes") {
		if stage2Str(item.(map[string]any), "id") == folderNoteID {
			t.Fatalf("active note in deleted folder survived empty trash")
		}
	}

	// shares revoked when note removed
	shareNote := e.createNote(admin, map[string]any{"title": "分享撤销笔记", "content": "x"})
	shareNoteID := stage2Str(shareNote, "id")
	if _, err := e.db.SQL.Exec(`INSERT INTO share (id, user_id, kind, target_id, token, title, created_at)
		VALUES (?, ?, 'note', ?, ?, 't', ?)`,
		id.New(), e.adminUser.ID, shareNoteID, id.New(), 1000); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	pushesBefore := len(e.pushes)
	e.mu.Unlock()
	e.expect(e.do(http.MethodDelete, "/api/notes/"+shareNoteID, admin, nil), http.StatusNoContent)
	var revokedAt *int64
	if err := e.db.SQL.QueryRow(`SELECT revoked_at FROM share WHERE target_id = ?`, shareNoteID).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Fatalf("share was not revoked on note delete")
	}
	e.mu.Lock()
	foundSharePush := false
	for _, p := range e.pushes[pushesBefore:] {
		if p.Topic == "shares" {
			foundSharePush = true
		}
	}
	e.mu.Unlock()
	if !foundSharePush {
		t.Fatalf("expected shares push event")
	}
}

func TestStage2NotesImportExportAndPermissions(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie
	alice := e.aliceCookie

	imported := e.expect(e.do(http.MethodPost, "/api/notes/import", admin, map[string]any{
		"files": []map[string]any{
			{"name": "导入测试.md", "content": "---\ntitle: \"导入标题\"\ntags: [\"导入\", \"测试\"]\n---\n\n导入的正文"},
			{"name": "fallback.md", "content": "plain body"},
		},
	}), http.StatusOK).mapData(t)
	if stage2Num(imported, "imported") != 2 || len(stage2Arr(imported, "failed")) != 0 {
		t.Fatalf("import result: %v", imported)
	}
	found := e.expect(e.do(http.MethodGet, "/api/notes?q=%E5%AF%BC%E5%85%A5%E6%A0%87%E9%A2%98", admin, nil), http.StatusOK).mapData(t)
	foundItems := stage2Arr(found, "items")
	if len(foundItems) == 0 || stage2Str(foundItems[0].(map[string]any), "title") != "导入标题" {
		t.Fatalf("imported note not searchable: %v", found)
	}
	tagsImported := stage2Arr(foundItems[0].(map[string]any), "tags")
	if len(tagsImported) != 2 || tagsImported[0] != "导入" {
		t.Fatalf("imported tags: %v", tagsImported)
	}

	// export selected
	selectedID := stage2Str(foundItems[0].(map[string]any), "id")
	other := e.createNote(admin, map[string]any{"title": "未选中导出笔记", "content": "other body"})
	_ = other
	zipRes := e.expect(e.do(http.MethodPost, "/api/notes/export", admin, map[string]any{"ids": []string{selectedID}}), http.StatusOK)
	if !strings.Contains(zipRes.header.Get("Content-Type"), "zip") {
		t.Fatalf("export content-type=%s", zipRes.header.Get("Content-Type"))
	}
	if !strings.Contains(zipRes.header.Get("Content-Disposition"), "notes-") {
		t.Fatalf("export disposition=%s", zipRes.header.Get("Content-Disposition"))
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRes.body), int64(len(zipRes.body)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	if len(zr.File) != 1 || !strings.Contains(zr.File[0].Name, "导入标题") {
		t.Fatalf("zip files=%v", zr.File)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !strings.Contains(string(content), "导入的正文") || strings.Contains(string(content), "other body") {
		t.Fatalf("zip content unexpected: %s", string(content))
	}
	allZip := e.expect(e.do(http.MethodGet, "/api/notes/export", admin, nil), http.StatusOK)
	if !strings.Contains(allZip.header.Get("Content-Type"), "zip") {
		t.Fatalf("export all content-type=%s", allZip.header.Get("Content-Type"))
	}

	// cross-user isolation
	folder := e.createNotebook(admin, "管理员分类", nil)
	folderID := stage2Str(folder, "id")
	note := e.createNote(admin, map[string]any{"title": "管理员笔记", "content": "secret", "notebookId": folderID})
	noteID := stage2Str(note, "id")
	e.expect(e.do(http.MethodPatch, "/api/notes/"+noteID, admin, map[string]any{"content": "second"}), http.StatusOK)
	revs := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/revisions", admin, nil), http.StatusOK).mapData(t)
	revID := stage2Str(stage2Arr(revs, "items")[0].(map[string]any), "id")
	e.expect(e.do(http.MethodPut, "/api/notes/"+noteID+"/draft", admin, map[string]any{"title": "draft", "content": "draftbody", "tags": []string{}}), http.StatusOK)

	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodPatch, "/api/notes/"+noteID, alice, map[string]any{"content": "hack"}), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID, alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodPut, "/api/notes/"+noteID+"/draft", alice, map[string]any{"title": "x", "content": "x", "tags": []string{}}), http.StatusNotFound)
	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/revisions", alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodGet, "/api/notes/revisions/"+revID, alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+folderID, alice, map[string]any{"name": "hack"}), http.StatusNotFound)
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+folderID+"/position", alice, map[string]any{"parentId": nil}), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+folderID, alice, nil), http.StatusNotFound)
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID+"/draft", alice, nil), http.StatusNoContent)
	adminDraft := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusOK).mapData(t)
	if stage2Str(adminDraft, "content") != "draftbody" {
		t.Fatalf("cross-user delete draft affected admin draft: %v", adminDraft)
	}
	moved := e.expect(e.do(http.MethodPost, "/api/notes/batch/move", alice, map[string]any{"ids": []string{noteID}, "notebookId": nil}), http.StatusOK).mapData(t)
	if stage2Num(moved, "moved") != 0 {
		t.Fatalf("cross-user batch moved=%v", moved["moved"])
	}
	e.expect(e.do(http.MethodDelete, "/api/notes/"+noteID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodPost, "/api/notes/trash/restore", alice, map[string]any{"id": noteID}), http.StatusNotFound)

	// unauthenticated
	unauth := e.do(http.MethodGet, "/api/notes/stats", "", nil)
	if unauth.code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d", unauth.code)
	}
}

func TestStage2NotesRestoreLimits(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie
	anchor := e.createNote(admin, map[string]any{"title": "恢复上限锚点", "content": ""})
	trashed := e.createNote(admin, map[string]any{"title": "待恢复笔记", "content": ""})
	trashedID := stage2Str(trashed, "id")
	e.expect(e.do(http.MethodDelete, "/api/notes/"+trashedID, admin, nil), http.StatusNoContent)
	folderRoot := e.createNotebook(admin, "待恢复分类", nil)
	folderRootID := stage2Str(folderRoot, "id")
	e.createNotebook(admin, "待恢复子分类", &folderRootID)
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+folderRootID, admin, nil), http.StatusNoContent)
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Direct = 1
		cfg.Limits.Notes.Depth = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	denied := e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": trashedID})
	if denied.code != 400 || !strings.Contains(stage2Detail(denied.problemData(t)), "上限") {
		t.Fatalf("restore limit: %d %s", denied.code, denied.body)
	}
	folderDenied := e.expect(e.do(http.MethodPost, "/api/notebooks/restore-batch", admin, map[string]any{"ids": []string{folderRootID}}), http.StatusOK).mapData(t)
	if stage2Num(folderDenied, "restored") != 0 || stage2Num(folderDenied, "skipped") != 1 {
		t.Fatalf("folder restore limit: %v", folderDenied)
	}
	batch := e.expect(e.do(http.MethodPost, "/api/notes/trash/restore-batch", admin, map[string]any{"ids": []string{trashedID}}), http.StatusOK).mapData(t)
	if stage2Num(batch, "restored") != 0 || stage2Num(batch, "skipped") != 1 {
		t.Fatalf("note restore batch limit: %v", batch)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Direct = 1000
		cfg.Limits.Notes.Depth = 8
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.expect(e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": trashedID}), http.StatusOK)
	e.expect(e.do(http.MethodPost, "/api/notebooks/restore-batch", admin, map[string]any{"ids": []string{folderRootID}}), http.StatusOK)
	e.expect(e.do(http.MethodGet, "/api/notes/"+stage2Str(anchor, "id"), admin, nil), http.StatusOK)
	restored := e.expect(e.do(http.MethodGet, "/api/notes/"+trashedID, admin, nil), http.StatusOK).mapData(t)
	if stage2Str(restored, "title") != "待恢复笔记" {
		t.Fatalf("restored note: %v", restored)
	}
}

func TestStage2NotebooksHierarchyPositionSearch(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	root := e.createNotebook(admin, "定位测试根", nil)
	rootID := stage2Str(root, "id")
	if len(rootID) != 26 || root["parentId"] != nil {
		t.Fatalf("notebook create: %v", root)
	}
	count := e.expect(e.do(http.MethodGet, "/api/notebooks/count", admin, nil), http.StatusOK).mapData(t)
	if stage2Num(count, "total") != 1 {
		t.Fatalf("count=%v", count)
	}

	// depth limit 8: root is depth1; chain 7 more -> depth8 ok, next fails
	parent := rootID
	for i := 0; i < 7; i++ {
		child := e.createNotebook(admin, "层级分类 "+string(rune('0'+i)), &parent)
		parent = stage2Str(child, "id")
	}
	tooDeep := e.do(http.MethodPost, "/api/notebooks", admin, map[string]any{"name": "超过层级", "parentId": parent})
	if tooDeep.code != 400 || !strings.Contains(stage2Detail(tooDeep.problemData(t)), "笔记层级最多 8 层") {
		t.Fatalf("folder depth: %d %s", tooDeep.code, tooDeep.body)
	}
	// note mixed-tree depth limit
	deepNote := e.createNote(admin, map[string]any{"title": "层级笔记 0", "content": "depth"})
	parentNote := stage2Str(deepNote, "id")
	for i := 1; i <= 7; i++ {
		childNote := e.createNote(admin, map[string]any{"title": "层级笔记 " + string(rune('0'+i)), "parentNoteId": parentNote})
		parentNote = stage2Str(childNote, "id")
	}
	tooDeepNote := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "超过层级笔记", "parentNoteId": parentNote})
	if tooDeepNote.code != 400 || !strings.Contains(stage2Detail(tooDeepNote.problemData(t)), "笔记层级最多 8 层") {
		t.Fatalf("note depth: %d %s", tooDeepNote.code, tooDeepNote.body)
	}

	// position siblings
	a := e.createNotebook(admin, "定位测试 A", nil)
	b := e.createNotebook(admin, "定位测试 B", nil)
	c := e.createNotebook(admin, "定位测试 C", nil)
	aID, bID, cID := stage2Str(a, "id"), stage2Str(b, "id"), stage2Str(c, "id")
	tracked := map[string]bool{aID: true, bID: true, cID: true}
	listIDs := func(parentID *string) []string {
		res := e.expect(e.do(http.MethodGet, "/api/notebooks", admin, nil), http.StatusOK)
		var arr []map[string]any
		res.json(t, &arr)
		out := []string{}
		for _, item := range arr {
			if !tracked[stage2Str(item, "id")] {
				continue
			}
			if parentID == nil {
				if item["parentId"] == nil {
					out = append(out, stage2Str(item, "id"))
				}
			} else if item["parentId"] == *parentID {
				out = append(out, stage2Str(item, "id"))
			}
		}
		return out
	}
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+cID+"/position", admin, map[string]any{"parentId": nil, "beforeId": aID}), http.StatusOK)
	roots := listIDs(nil)
	if len(roots) < 3 || roots[0] != cID || roots[1] != aID || roots[2] != bID {
		t.Fatalf("position before: %v", roots)
	}
	movedAfter := e.expect(e.do(http.MethodPatch, "/api/notebooks/"+aID+"/position", admin, map[string]any{"parentId": nil, "afterId": bID}), http.StatusOK).mapData(t)
	if len(stage2Arr(movedAfter, "siblings")) == 0 {
		t.Fatalf("position siblings empty")
	}
	roots = listIDs(nil)
	if roots[0] != cID || roots[1] != bID || roots[2] != aID {
		t.Fatalf("position after: %v", roots)
	}
	childA := e.createNotebook(admin, "定位测试 A 子级", &aID)
	childAID := stage2Str(childA, "id")
	tracked[childAID] = true
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+childAID+"/position", admin, map[string]any{"parentId": nil, "beforeId": cID}), http.StatusOK)
	roots = listIDs(nil)
	if roots[0] != childAID || roots[1] != cID || roots[2] != bID || roots[3] != aID {
		t.Fatalf("cross level position: %v", roots)
	}
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+aID+"/position", admin, map[string]any{"parentId": bID}), http.StatusOK)
	childB := e.createNotebook(admin, "定位测试 B 子级", &bID)
	childBID := stage2Str(childB, "id")
	tracked[childBID] = true
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+childBID+"/position", admin, map[string]any{"parentId": bID, "beforeId": aID}), http.StatusOK)
	bChildren := listIDs(&bID)
	if len(bChildren) != 2 || bChildren[0] != childBID || bChildren[1] != aID {
		t.Fatalf("b children order: %v", bChildren)
	}
	cycle := e.do(http.MethodPatch, "/api/notebooks/"+bID+"/position", admin, map[string]any{"parentId": aID})
	if cycle.code != 400 || stage2Detail(cycle.problemData(t)) != "不能把文件夹移动到自己的子文件夹" {
		t.Fatalf("folder cycle: %d %s", cycle.code, cycle.body)
	}
	selfAnchor := e.expect(e.do(http.MethodPatch, "/api/notebooks/"+cID+"/position", admin, map[string]any{"parentId": nil, "beforeId": cID}), http.StatusOK).mapData(t)
	if len(stage2Arr(selfAnchor, "siblings")) != 0 {
		t.Fatalf("self anchor should return empty siblings")
	}
	both := e.do(http.MethodPatch, "/api/notebooks/"+cID+"/position", admin, map[string]any{"beforeId": aID, "afterId": bID})
	if both.code != 400 || stage2Detail(both.problemData(t)) != "参数：不能同时指定前后锚点" {
		t.Fatalf("both anchors: %d %s", both.code, both.body)
	}

	// update rename/validation
	renamed := e.expect(e.do(http.MethodPatch, "/api/notebooks/"+cID, admin, map[string]any{"name": "改名后的文件夹"}), http.StatusOK).mapData(t)
	if stage2Str(renamed, "name") != "改名后的文件夹" {
		t.Fatalf("rename failed: %v", renamed)
	}
	emptyPatch := e.do(http.MethodPatch, "/api/notebooks/"+cID, admin, map[string]any{})
	if emptyPatch.code != 400 || stage2Detail(emptyPatch.problemData(t)) != "参数：至少提供一个要修改的字段" {
		t.Fatalf("empty patch: %d %s", emptyPatch.code, emptyPatch.body)
	}

	// search returns ancestors and escapes LIKE %
	rootSearch := e.createNotebook(admin, "搜索祖先根", nil)
	rootSearchID := stage2Str(rootSearch, "id")
	middle := e.createNotebook(admin, "搜索中间层", &rootSearchID)
	middleID := stage2Str(middle, "id")
	leaf := e.createNotebook(admin, "唯一叶子词", &middleID)
	leafID := stage2Str(leaf, "id")
	found := e.expect(e.do(http.MethodGet, "/api/notebooks?q=%E5%94%AF%E4%B8%80%E5%8F%B6%E5%AD%90%E8%AF%8D", admin, nil), http.StatusOK)
	var foundArr []map[string]any
	found.json(t, &foundArr)
	seen := map[string]bool{}
	for _, item := range foundArr {
		seen[stage2Str(item, "id")] = true
	}
	if !seen[rootSearchID] || !seen[middleID] || !seen[leafID] {
		t.Fatalf("search ancestors missing: %v", seen)
	}
	percent := e.createNotebook(admin, "百分%号", nil)
	percentID := stage2Str(percent, "id")
	escaped := e.expect(e.do(http.MethodGet, "/api/notebooks?q=%25", admin, nil), http.StatusOK)
	var escapedArr []map[string]any
	escaped.json(t, &escapedArr)
	if len(escapedArr) != 1 || stage2Str(escapedArr[0], "id") != percentID {
		t.Fatalf("percent escape unexpected: %v", escapedArr)
	}
}

func TestStage2NotebooksDeleteRestorePurgeAndLimits(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	folder := e.createNotebook(admin, "临时文件夹", nil)
	folderID := stage2Str(folder, "id")
	note := e.createNote(admin, map[string]any{"title": "文件夹里的笔记", "content": "x", "notebookId": folderID})
	noteID := stage2Str(note, "id")
	shareID := id.New()
	if _, err := e.db.SQL.Exec(`INSERT INTO share (id, user_id, kind, target_id, token, title, created_at)
		VALUES (?, ?, 'notebook', ?, ?, 't', ?)`, shareID, e.adminUser.ID, folderID, id.New(), 1000); err != nil {
		t.Fatal(err)
	}
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+folderID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, admin, nil), http.StatusNotFound)
	tree := e.expect(e.do(http.MethodGet, "/api/notes/tree", admin, nil), http.StatusOK).mapData(t)
	for _, item := range stage2Arr(tree, "folders") {
		if stage2Str(item.(map[string]any), "id") == folderID {
			t.Fatalf("deleted folder still in tree")
		}
	}
	for _, item := range stage2Arr(tree, "notes") {
		if stage2Str(item.(map[string]any), "id") == noteID {
			t.Fatalf("note in deleted folder still in tree")
		}
	}
	var revokedAt *int64
	if err := e.db.SQL.QueryRow(`SELECT revoked_at FROM share WHERE id = ?`, shareID).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Fatalf("folder share not revoked on delete")
	}
	trash := e.expect(e.do(http.MethodGet, "/api/notes/trash", admin, nil), http.StatusOK).mapData(t)
	entryFound := false
	for _, item := range stage2Arr(trash, "items") {
		m := item.(map[string]any)
		if stage2Str(m, "kind") == "folder" && stage2Str(m, "id") == folderID {
			entryFound = true
			if stage2Num(m, "childCount") != 1 {
				t.Fatalf("folder trash childCount=%v", m["childCount"])
			}
		}
	}
	if !entryFound {
		t.Fatalf("deleted folder missing from trash: %v", trash)
	}
	e.expect(e.do(http.MethodPost, "/api/notebooks/restore-batch", admin, map[string]any{"ids": []string{folderID}}), http.StatusOK)
	afterRestore := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, admin, nil), http.StatusOK).mapData(t)
	if stage2Str(afterRestore, "notebookId") != folderID {
		t.Fatalf("note not restored with folder: %v", afterRestore)
	}
	// delete + purge
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+folderID, admin, nil), http.StatusNoContent)
	purge := e.expect(e.do(http.MethodPost, "/api/notebooks/purge", admin, map[string]any{"ids": []string{folderID}}), http.StatusOK).mapData(t)
	if stage2Num(purge, "folders") != 1 || stage2Num(purge, "notes") != 1 {
		t.Fatalf("folder purge: %v", purge)
	}
	e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, admin, nil), http.StatusNotFound)

	// folder count limit
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Folders = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.createNotebook(admin, "唯一分类", nil)
	tooManyFolders := e.do(http.MethodPost, "/api/notebooks", admin, map[string]any{"name": "超出分类限制"})
	if tooManyFolders.code != 400 || !strings.Contains(stage2Detail(tooManyFolders.problemData(t)), "分类数量已达上限（1 个）") {
		t.Fatalf("folder count limit: %d %s", tooManyFolders.code, tooManyFolders.body)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Folders = 1000
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// direct note limit
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Direct = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.createNote(admin, map[string]any{"title": "直接上限一"})
	directDenied := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "直接上限二"})
	if directDenied.code != 400 || !strings.Contains(stage2Detail(directDenied.problemData(t)), "该位置下笔记数量已达上限（1 篇）") {
		t.Fatalf("direct limit: %d %s", directDenied.code, directDenied.body)
	}
}

func TestStage2NotesPositionInvariantDraftPartialAndRestoreGuard(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	folderA := e.createNotebook(admin, "位置分类 A", nil)
	folderB := e.createNotebook(admin, "位置分类 B", nil)
	folderAID, folderBID := stage2Str(folderA, "id"), stage2Str(folderB, "id")
	parent := e.createNote(admin, map[string]any{"title": "位置父笔记", "content": "p", "notebookId": folderAID})
	parentID := stage2Str(parent, "id")
	child := e.createNote(admin, map[string]any{"title": "位置子笔记", "content": "c", "parentNoteId": parentID})
	childID := stage2Str(child, "id")

	// 只传 notebookId 定位时不能保留旧父笔记，避免父子分类不一致
	moved := e.expect(e.do(http.MethodPatch, "/api/notes/"+childID+"/position", admin, map[string]any{
		"notebookId": folderBID,
	}), http.StatusOK).mapData(t)
	if stage2Str(moved, "notebookId") != folderBID || moved["parentNoteId"] != nil {
		t.Fatalf("position invariant failed: %v", moved)
	}

	// 草稿部分更新保留未提交字段
	e.expect(e.do(http.MethodPut, "/api/notes/"+childID+"/draft", admin, map[string]any{
		"title": "草稿标题", "content": "草稿正文", "tags": []string{"标签A"},
	}), http.StatusOK)
	e.expect(e.do(http.MethodPut, "/api/notes/"+childID+"/draft", admin, map[string]any{
		"content": "只更新正文",
	}), http.StatusOK)
	draft := e.expect(e.do(http.MethodGet, "/api/notes/"+childID+"/draft", admin, nil), http.StatusOK).mapData(t)
	if stage2Str(draft, "title") != "草稿标题" || stage2Str(draft, "content") != "只更新正文" {
		t.Fatalf("draft partial update=%v", draft)
	}
	if tags := stage2Arr(draft, "tags"); len(tags) != 1 || tags[0] != "标签A" {
		t.Fatalf("draft partial tags=%v", tags)
	}

	// 父笔记仍在回收站时拒绝单独恢复子笔记；恢复父笔记时整棵子树一起恢复
	parent2 := e.createNote(admin, map[string]any{"title": "回收站父笔记", "content": "p2"})
	parent2ID := stage2Str(parent2, "id")
	child2 := e.createNote(admin, map[string]any{"title": "回收站子笔记", "content": "c2", "parentNoteId": parent2ID})
	child2ID := stage2Str(child2, "id")
	e.expect(e.do(http.MethodDelete, "/api/notes/"+child2ID, admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodDelete, "/api/notes/"+parent2ID, admin, nil), http.StatusNoContent)
	blocked := e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": child2ID})
	if blocked.code != http.StatusBadRequest || !strings.Contains(stage2Detail(blocked.problemData(t)), "父笔记仍在回收站") {
		t.Fatalf("orphan restore should fail: %d %s", blocked.code, blocked.body)
	}
	restored := e.expect(e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": parent2ID}), http.StatusOK).mapData(t)
	if stage2Num(restored, "restored") != 2 {
		t.Fatalf("parent restore count=%v", restored)
	}
	childAfter := e.expect(e.do(http.MethodGet, "/api/notes/"+child2ID, admin, nil), http.StatusOK).mapData(t)
	if stage2Str(childAfter, "parentNoteId") != parent2ID {
		t.Fatalf("child not restored under parent: %v", childAfter)
	}
}

func TestStage2NotesAuditRegressions(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	// 分类列表无 q 时按 sort_order、拼音名称键、名称、ID 排序。
	zhang := e.createNotebook(admin, "张分类", nil)
	a := e.createNotebook(admin, "阿分类", nil)
	zhangID, aID := stage2Str(zhang, "id"), stage2Str(a, "id")
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+zhangID, admin, map[string]any{"sortOrder": 10}), http.StatusOK)
	e.expect(e.do(http.MethodPatch, "/api/notebooks/"+aID, admin, map[string]any{"sortOrder": 10}), http.StatusOK)
	folders := e.expect(e.do(http.MethodGet, "/api/notebooks", admin, nil), http.StatusOK)
	var folderList []map[string]any
	folders.json(t, &folderList)
	if len(folderList) != 2 || stage2Str(folderList[0], "id") != aID || stage2Str(folderList[1], "id") != zhangID {
		t.Fatalf("notebook pinyin order wrong: %s", folders.body)
	}

	// 草稿标题超过 200 应截断保存而不是拒绝。
	note := e.createNote(admin, map[string]any{"title": "草稿截断", "content": "body"})
	noteID := stage2Str(note, "id")
	longTitle := strings.Repeat("长", 250)
	e.expect(e.do(http.MethodPut, "/api/notes/"+noteID+"/draft", admin, map[string]any{"title": longTitle}), http.StatusOK)
	draft := e.expect(e.do(http.MethodGet, "/api/notes/"+noteID+"/draft", admin, nil), http.StatusOK).mapData(t)
	if got := stage2Str(draft, "title"); got != strings.Repeat("长", 200) {
		t.Fatalf("draft title should be truncated to 200, got len=%d", len(got))
	}

	// 笔记列表游标必须严格为整数 sortOrder/updatedAt + ULID，且不能有多余分段。
	for _, raw := range []string{
		"1.2.not-a-ulid",
		"1.5.2." + noteID,
		"1.2." + noteID + ".extra",
	} {
		cursor := base64.RawURLEncoding.EncodeToString([]byte(raw))
		bad := e.do(http.MethodGet, "/api/notes?cursor="+cursor, admin, nil)
		if bad.code != http.StatusBadRequest || stage2Detail(bad.problemData(t)) != "分页游标无效" {
			t.Fatalf("invalid note cursor %q accepted: %d %s", raw, bad.code, bad.body)
		}
	}

	// 恢复子笔记时若父笔记可见，应跟随父笔记所在分类而不是保留自身旧分类。
	folderA := e.createNotebook(admin, "恢复跟随分类 A", nil)
	folderB := e.createNotebook(admin, "恢复跟随分类 B", nil)
	folderAID, folderBID := stage2Str(folderA, "id"), stage2Str(folderB, "id")
	parent := e.createNote(admin, map[string]any{"title": "恢复跟随父笔记", "content": "p", "notebookId": folderAID})
	parentID := stage2Str(parent, "id")
	child := e.createNote(admin, map[string]any{"title": "恢复跟随子笔记", "content": "c", "parentNoteId": parentID})
	childID := stage2Str(child, "id")
	e.expect(e.do(http.MethodDelete, "/api/notes/"+childID, admin, nil), http.StatusNoContent)
	if _, err := e.db.SQL.Exec(`UPDATE note SET notebook_id = ? WHERE id = ?`, folderBID, childID); err != nil {
		t.Fatal(err)
	}
	e.expect(e.do(http.MethodPost, "/api/notes/trash/restore", admin, map[string]any{"id": childID}), http.StatusOK)
	after := e.expect(e.do(http.MethodGet, "/api/notes/"+childID, admin, nil), http.StatusOK).mapData(t)
	if stage2Str(after, "notebookId") != folderAID || stage2Str(after, "parentNoteId") != parentID {
		t.Fatalf("restored child should follow visible parent: %v", after)
	}

	// 标签含空格时不能仅按空格拼接文本比较而跳过 note_tag 同步。
	tagNote := e.createNote(admin, map[string]any{"title": "标签同步", "tags": []string{"a", "b"}})
	tagNoteID := stage2Str(tagNote, "id")
	e.expect(e.do(http.MethodPatch, "/api/notes/"+tagNoteID, admin, map[string]any{"tags": []string{"a b"}}), http.StatusOK)
	tagAfter := e.expect(e.do(http.MethodGet, "/api/notes/"+tagNoteID, admin, nil), http.StatusOK).mapData(t)
	tags := stage2Arr(tagAfter, "tags")
	if len(tags) != 1 || tags[0] != "a b" {
		t.Fatalf("tags with spaces should sync note_tag, got %v", tags)
	}

	// 批量恢复父子笔记时，父节点已恢复子树后子项不应重复计入 restored。
	restoreParent := e.createNote(admin, map[string]any{"title": "批量恢复父", "content": "p"})
	restoreParentID := stage2Str(restoreParent, "id")
	restoreChild := e.createNote(admin, map[string]any{"title": "批量恢复子", "content": "c", "parentNoteId": restoreParentID})
	restoreChildID := stage2Str(restoreChild, "id")
	e.expect(e.do(http.MethodDelete, "/api/notes/"+restoreParentID, admin, nil), http.StatusNoContent)
	noteBatch := e.expect(e.do(http.MethodPost, "/api/notes/trash/restore-batch", admin, map[string]any{
		"ids": []string{restoreParentID, restoreChildID},
	}), http.StatusOK).mapData(t)
	if stage2Num(noteBatch, "restored") != 1 || stage2Num(noteBatch, "skipped") != 1 {
		t.Fatalf("note batch restore should not double count subtree: %v", noteBatch)
	}

	// 分类批量恢复同样不重复计入子树项。
	restoreFolder := e.createNotebook(admin, "批量恢复父分类", nil)
	restoreFolderID := stage2Str(restoreFolder, "id")
	restoreSub := e.createNotebook(admin, "批量恢复子分类", &restoreFolderID)
	restoreSubID := stage2Str(restoreSub, "id")
	e.expect(e.do(http.MethodDelete, "/api/notebooks/"+restoreFolderID, admin, nil), http.StatusNoContent)
	folderBatch := e.expect(e.do(http.MethodPost, "/api/notebooks/restore-batch", admin, map[string]any{
		"ids": []string{restoreFolderID, restoreSubID},
	}), http.StatusOK).mapData(t)
	if stage2Num(folderBatch, "restored") != 1 || stage2Num(folderBatch, "skipped") != 1 {
		t.Fatalf("notebook batch restore should not double count subtree: %v", folderBatch)
	}
}

// 调低数量上限时不删除已有数据，只拦截新增；删除回落到上限内后可继续新增。
func TestStage2NotesQuotaShrinkKeepsExistingData(t *testing.T) {
	e := stage2NewNotesEnv(t)
	admin := e.adminCookie

	ids := make([]string, 0, 3)
	for _, title := range []string{"收缩配额笔记一", "收缩配额笔记二", "收缩配额笔记三"} {
		note := e.createNote(admin, map[string]any{"title": title})
		ids = append(ids, stage2Str(note, "id"))
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Notes.Count = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, noteID := range ids {
		e.expect(e.do(http.MethodGet, "/api/notes/"+noteID, admin, nil), http.StatusOK)
	}

	denied := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "超出收缩后的上限"})
	if denied.code != 400 || !strings.Contains(stage2Detail(denied.problemData(t)), "笔记数量已达上限（2 篇）") {
		t.Fatalf("shrink quota create: %d %s", denied.code, denied.body)
	}

	e.expect(e.do(http.MethodDelete, "/api/notes/"+ids[0], admin, nil), http.StatusNoContent)
	// 回收站里的笔记仍占配额，彻底清理后才逐步回到上限内
	stillDenied := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "回收站仍占配额"})
	if stillDenied.code != 400 {
		t.Fatalf("trashed note should still count: %d %s", stillDenied.code, stillDenied.body)
	}
	e.expect(e.do(http.MethodPost, "/api/notes/trash/purge", admin, map[string]any{"ids": []string{ids[0]}}), http.StatusOK)
	atLimit := e.do(http.MethodPost, "/api/notes", admin, map[string]any{"title": "刚好等于上限"})
	if atLimit.code != 400 {
		t.Fatalf("count equal to limit should block create: %d %s", atLimit.code, atLimit.body)
	}
	e.expect(e.do(http.MethodDelete, "/api/notes/"+ids[1], admin, nil), http.StatusNoContent)
	e.expect(e.do(http.MethodPost, "/api/notes/trash/purge", admin, map[string]any{"ids": []string{ids[1]}}), http.StatusOK)
	e.createNote(admin, map[string]any{"title": "清理到上限内后恢复新增"})
}
