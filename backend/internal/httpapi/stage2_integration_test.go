package httpapi_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zxecsm/haven/backend/internal/config"
)

func newLocalMetadataServer(t *testing.T) string {
	t.Helper()
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Metadata Title</title>` +
			`<meta name="description" content="Metadata Description">` +
			`<link rel="icon" href="/favicon.png"></head><body>ok</body></html>`))
	})
	mux.HandleFunc("/favicon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStage2FullServerIntegration(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Limits.Bulk = 3
			return nil
		},
	})
	cookie, _ := ts.login("admin", testAdminPassword)

	// 未登录访问笔记返回 401（notes 自己的 JSON parser 在鉴权之后，不会先报 400）
	unauth := ts.do(http.MethodPost, "/api/notes", requestOptions{
		rawBody:     []byte("{bad"),
		contentType: "application/json",
	})
	if unauth.code != 401 {
		t.Fatalf("unauth notes=%d %s", unauth.code, unauth.body)
	}

	// 分类 + 笔记树
	folder := ts.do(http.MethodPost, "/api/notebooks", requestOptions{
		cookie: cookie,
		body:   map[string]any{"name": "项目资料"},
	})
	if folder.code != 201 {
		t.Fatalf("create notebook=%d %s", folder.code, folder.body)
	}
	var folderBody map[string]any
	folder.json(t, &folderBody)
	folderID := folderBody["id"].(string)

	created := ts.do(http.MethodPost, "/api/notes", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"title":      "数据库性能优化清单",
			"content":    "# 索引\n\n查询计划全表扫描时，先补索引。",
			"notebookId": folderID,
			"tags":       []string{"性能", "SQLite"},
		},
	})
	if created.code != 201 {
		t.Fatalf("create note=%d %s", created.code, created.body)
	}
	var note map[string]any
	created.json(t, &note)
	noteID := note["id"].(string)
	if len(noteID) != 26 || note["notebookId"] != folderID {
		t.Fatalf("note=%+v", note)
	}
	if strings.Contains(note["excerpt"].(string), "#") {
		t.Fatalf("excerpt should strip markdown: %v", note["excerpt"])
	}
	tags := note["tags"].([]any)
	if len(tags) != 2 || tags[0] != "性能" {
		t.Fatalf("tags=%+v", tags)
	}

	// 全文搜索（>=3 字符走 FTS5）与短词 LIKE 回退
	search := ts.do(http.MethodGet, "/api/notes?q=%E6%80%A7%E8%83%BD%E4%BC%98%E5%8C%96", requestOptions{cookie: cookie})
	if search.code != 200 {
		t.Fatalf("search=%d %s", search.code, search.body)
	}
	var searchBody struct {
		Items []map[string]any `json:"items"`
	}
	search.json(t, &searchBody)
	if len(searchBody.Items) != 1 || !strings.Contains(searchBody.Items[0]["snippet"].(string), "<mark>") {
		t.Fatalf("search body=%+v", searchBody)
	}
	short := ts.do(http.MethodGet, "/api/notes?q=%E7%B4%A2%E5%BC%95", requestOptions{cookie: cookie})
	var shortBody struct {
		Items []map[string]any `json:"items"`
	}
	short.json(t, &shortBody)
	if len(shortBody.Items) != 1 {
		t.Fatalf("short search=%+v", shortBody)
	}

	// 直接覆盖保存，旧 baseUpdatedAt 不再触发冲突
	patch := ts.do(http.MethodPatch, "/api/notes/"+noteID, requestOptions{
		cookie: cookie,
		body:   map[string]any{"content": "v2"},
	})
	if patch.code != 200 {
		t.Fatalf("patch note=%d %s", patch.code, patch.body)
	}
	var patched map[string]any
	patch.json(t, &patched)
	overwrite := ts.do(http.MethodPatch, "/api/notes/"+noteID, requestOptions{
		cookie: cookie,
		body:   map[string]any{"content": "v3-overwrite", "baseUpdatedAt": note["updatedAt"]},
	})
	if overwrite.code != 200 {
		t.Fatalf("overwrite patch=%d %s", overwrite.code, overwrite.body)
	}
	var overwritten map[string]any
	overwrite.json(t, &overwritten)
	if overwritten["content"] != "v3-overwrite" {
		t.Fatalf("overwrite content=%v", overwritten["content"])
	}

	// 树/统计
	tree := ts.do(http.MethodGet, "/api/notes/tree", requestOptions{cookie: cookie})
	if tree.code != 200 {
		t.Fatalf("tree=%d %s", tree.code, tree.body)
	}
	var treeBody map[string]any
	tree.json(t, &treeBody)
	if len(treeBody["folders"].([]any)) != 1 || len(treeBody["notes"].([]any)) != 1 {
		t.Fatalf("tree=%+v", treeBody)
	}
	stats := ts.do(http.MethodGet, "/api/notes/stats", requestOptions{cookie: cookie})
	var statsBody map[string]any
	stats.json(t, &statsBody)
	if statsBody["notes"].(float64) != 1 || statsBody["folders"].(float64) != 1 {
		t.Fatalf("stats=%+v", statsBody)
	}

	// 草稿与历史版本
	draft := ts.do(http.MethodPut, "/api/notes/"+noteID+"/draft", requestOptions{
		cookie: cookie,
		body:   map[string]any{"title": "草稿标题", "content": "草稿内容", "tags": []string{"草稿"}},
	})
	if draft.code != 200 {
		t.Fatalf("save draft=%d %s", draft.code, draft.body)
	}
	gotDraft := ts.do(http.MethodGet, "/api/notes/"+noteID+"/draft", requestOptions{cookie: cookie})
	if gotDraft.code != 200 || !strings.Contains(string(gotDraft.body), "草稿内容") {
		t.Fatalf("get draft=%d %s", gotDraft.code, gotDraft.body)
	}
	revs := ts.do(http.MethodGet, "/api/notes/"+noteID+"/revisions", requestOptions{cookie: cookie})
	if revs.code != 200 || !strings.Contains(string(revs.body), "items") {
		t.Fatalf("revisions=%d %s", revs.code, revs.body)
	}

	// 批量上限跟随运行时配置 limits.bulk=3
	tooMany := ts.do(http.MethodPost, "/api/notes/batch/delete", requestOptions{
		cookie: cookie,
		body: map[string]any{"ids": []string{
			"01ARZ3NDEKTSV4RRFFQ69G5FAV", "01ARZ3NDEKTSV4RRFFQ69G5FAW",
			"01ARZ3NDEKTSV4RRFFQ69G5FAX", "01ARZ3NDEKTSV4RRFFQ69G5FAY",
		}},
	})
	if tooMany.code != 400 {
		t.Fatalf("bulk limit=%d %s", tooMany.code, tooMany.body)
	}

	// 删除进入回收站、恢复、再彻底删除
	del := ts.do(http.MethodDelete, "/api/notes/"+noteID, requestOptions{cookie: cookie})
	if del.code != 204 {
		t.Fatalf("delete note=%d %s", del.code, del.body)
	}
	trash := ts.do(http.MethodGet, "/api/notes/trash", requestOptions{cookie: cookie})
	if trash.code != 200 || !strings.Contains(string(trash.body), noteID) {
		t.Fatalf("trash=%d %s", trash.code, trash.body)
	}
	restore := ts.do(http.MethodPost, "/api/notes/trash/restore", requestOptions{
		cookie: cookie,
		body:   map[string]any{"id": noteID},
	})
	if restore.code != 200 {
		t.Fatalf("restore=%d %s", restore.code, restore.body)
	}

	// 导出 ZIP 与导入 Markdown
	export := ts.do(http.MethodGet, "/api/notes/export", requestOptions{cookie: cookie})
	if export.code != 200 || !strings.Contains(export.header.Get("Content-Type"), "zip") {
		t.Fatalf("export=%d %s", export.code, export.header.Get("Content-Type"))
	}
	imp := ts.do(http.MethodPost, "/api/notes/import", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"files": []map[string]any{
				{"name": "导入测试.md", "content": "---\ntitle: \"导入标题\"\ntags: [\"导入\"]\n---\n\n导入正文"},
			},
		},
	})
	if imp.code != 200 || !strings.Contains(string(imp.body), `"imported":1`) {
		t.Fatalf("import=%d %s", imp.code, imp.body)
	}

	// 剪贴板集成
	clipGet := ts.do(http.MethodGet, "/api/clipboard", requestOptions{cookie: cookie})
	if clipGet.code != 200 || !strings.Contains(string(clipGet.body), `"text":""`) {
		t.Fatalf("clipboard get=%d %s", clipGet.code, clipGet.body)
	}
	clipSave := ts.do(http.MethodPost, "/api/clipboard", requestOptions{
		cookie: cookie,
		body:   map[string]any{"text": "  第一行\n第二行  ", "source": "test"},
	})
	if clipSave.code != 200 || !strings.Contains(string(clipSave.body), "第二行") {
		t.Fatalf("clipboard save=%d %s", clipSave.code, clipSave.body)
	}

	// 待办集成
	rem := ts.do(http.MethodPost, "/api/reminders", requestOptions{
		cookie: cookie,
		body:   map[string]any{"title": "待办 A", "dueAt": 1798176000000},
	})
	if rem.code != 201 {
		t.Fatalf("create reminder=%d %s", rem.code, rem.body)
	}
	var remBody map[string]any
	rem.json(t, &remBody)
	remID := remBody["id"].(string)
	toggle := ts.do(http.MethodPost, "/api/reminders/"+remID+"/toggle", requestOptions{cookie: cookie})
	if toggle.code != 200 {
		t.Fatalf("toggle reminder=%d %s", toggle.code, toggle.body)
	}
	summary := ts.do(http.MethodGet, "/api/reminders/summary", requestOptions{cookie: cookie})
	var sumBody map[string]any
	summary.json(t, &sumBody)
	if summary.code != 200 || sumBody["done"].(float64) != 1 {
		t.Fatalf("summary=%d %+v", summary.code, sumBody)
	}

	// 书签分组与书签集成
	group := ts.do(http.MethodPost, "/api/bookmark-groups", requestOptions{
		cookie: cookie,
		body:   map[string]any{"name": "开发"},
	})
	if group.code != 201 {
		t.Fatalf("create bookmark group=%d %s", group.code, group.body)
	}
	var groupBody map[string]any
	group.json(t, &groupBody)
	groupID := groupBody["id"].(string)
	bmk := ts.do(http.MethodPost, "/api/bookmarks", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"url":         "https://example.com/docs",
			"title":       "Example Docs",
			"description": "docs",
			"groupId":     groupID,
			"tags":        []string{"go", "docs"},
		},
	})
	if bmk.code != 201 {
		t.Fatalf("create bookmark=%d %s", bmk.code, bmk.body)
	}
	var bmkBody map[string]any
	bmk.json(t, &bmkBody)
	bmkID := bmkBody["id"].(string)
	bmkTree := ts.do(http.MethodGet, "/api/bookmarks/tree", requestOptions{cookie: cookie})
	if bmkTree.code != 200 || !strings.Contains(string(bmkTree.body), groupID) {
		t.Fatalf("bookmark tree=%d %s", bmkTree.code, bmkTree.body)
	}
	bmkList := ts.do(http.MethodGet, "/api/bookmarks/list?scope=group&groupId="+groupID, requestOptions{cookie: cookie})
	if bmkList.code != 200 || !strings.Contains(string(bmkList.body), bmkID) {
		t.Fatalf("bookmark list=%d %s", bmkList.code, bmkList.body)
	}
	// 书签乐观锁冲突
	bmkUpdate := ts.do(http.MethodPatch, "/api/bookmarks/"+bmkID, requestOptions{
		cookie: cookie,
		body:   map[string]any{"title": "updated", "baseUpdatedAt": bmkBody["updatedAt"]},
	})
	if bmkUpdate.code != 200 {
		t.Fatalf("bookmark update=%d %s", bmkUpdate.code, bmkUpdate.body)
	}
	bmkStale := ts.do(http.MethodPatch, "/api/bookmarks/"+bmkID, requestOptions{
		cookie: cookie,
		body:   map[string]any{"title": "stale", "baseUpdatedAt": bmkBody["updatedAt"]},
	})
	if bmkStale.code != 409 || bmkStale.problem(t).Code != "BOOKMARK_CONFLICT" {
		t.Fatalf("bookmark stale=%d %s", bmkStale.code, bmkStale.body)
	}
	// 导入浏览器书签 HTML
	html := `<!DOCTYPE NETSCAPE-Bookmark-file-1><DL><DT><H3>导入分组</H3><DL><DT><A HREF="https://import.example/">导入书签</A></DL></DL>`
	imported := ts.do(http.MethodPost, "/api/bookmarks/import", requestOptions{
		cookie:      cookie,
		rawBody:     []byte(html),
		contentType: "text/html",
	})
	if imported.code != 200 || !strings.Contains(string(imported.body), `"bookmarks":1`) {
		t.Fatalf("bookmark import=%d %s", imported.code, imported.body)
	}
	exportHTML := ts.do(http.MethodGet, "/api/bookmarks/export", requestOptions{cookie: cookie})
	if exportHTML.code != 200 || !bytes.Contains(exportHTML.body, []byte("NETSCAPE-Bookmark-file")) {
		t.Fatalf("bookmark export=%d %s", exportHTML.code, exportHTML.body)
	}
}

func TestStage2BookmarkTrustedMetadataFetch(t *testing.T) {
	// 用本地 httptest 服务测试书签抓取：仅超级管理员允许内网地址
	local := newLocalMetadataServer(t)
	ts := newTestServer(t, testServerOptions{})
	superCookie, _ := ts.login("admin", testAdminPassword)

	res := ts.do(http.MethodPost, "/api/bookmarks/fetch", requestOptions{
		cookie: superCookie,
		body:   map[string]any{"url": local},
	})
	if res.code != 200 {
		t.Fatalf("super fetch metadata=%d %s", res.code, res.body)
	}
	var meta map[string]any
	res.json(t, &meta)
	if meta["title"] != "Metadata Title" || meta["description"] != "Metadata Description" {
		t.Fatalf("metadata=%+v", meta)
	}
	icon, _ := meta["icon"].(string)
	if len(icon) != 64 {
		t.Fatalf("metadata icon=%q", icon)
	}

	// 普通成员抓取内网被拦截
	ts.createUser("member1", "会员", "member1-pass-123", "member", false)
	memberCookie, _ := ts.login("member1", "member1-pass-123")
	blocked := ts.do(http.MethodPost, "/api/bookmarks/fetch", requestOptions{
		cookie: memberCookie,
		body:   map[string]any{"url": local},
	})
	if blocked.code != 400 {
		t.Fatalf("member private fetch=%d %s", blocked.code, blocked.body)
	}
	if flagged := blocked.problem(t); flagged.Code != "BAD_REQUEST" {
		t.Fatalf("member private fetch problem=%+v", flagged)
	}
}
