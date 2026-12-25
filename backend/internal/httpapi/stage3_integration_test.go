package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStage3FullServerIntegration(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	cookie, _ := ts.login("admin", testAdminPassword)

	// 文件管理基础：目录/文件/文本/列表/原始 Range/缩略图
	dir := ts.do(http.MethodPost, "/api/files/dir", requestOptions{
		cookie: cookie,
		body:   map[string]any{"path": "/", "name": "docs"},
	})
	if dir.code != 200 && dir.code != 201 {
		t.Fatalf("mkdir=%d %s", dir.code, dir.body)
	}
	file := ts.do(http.MethodPost, "/api/files/file", requestOptions{
		cookie: cookie,
		body:   map[string]any{"path": "/docs", "name": "a.txt", "content": "hello world"},
	})
	if file.code != 200 && file.code != 201 {
		t.Fatalf("create file=%d %s", file.code, file.body)
	}
	text := ts.do(http.MethodGet, "/api/files/text?path=%2Fdocs%2Fa.txt", requestOptions{cookie: cookie})
	if text.code != 200 || !strings.Contains(string(text.body), "hello world") {
		t.Fatalf("read text=%d %s", text.code, text.body)
	}
	raw := ts.do(http.MethodGet, "/api/files/raw?path=%2Fdocs%2Fa.txt", requestOptions{
		cookie:  cookie,
		headers: map[string]string{"Range": "bytes=0-4"},
	})
	if raw.code != http.StatusPartialContent || string(raw.body) != "hello" {
		t.Fatalf("raw range=%d body=%q", raw.code, raw.body)
	}
	list := ts.do(http.MethodGet, "/api/files/list?path=%2Fdocs", requestOptions{cookie: cookie})
	if list.code != 200 || !strings.Contains(string(list.body), "a.txt") {
		t.Fatalf("list=%d %s", list.code, list.body)
	}
	// .haven 保护
	hidden := ts.do(http.MethodGet, "/api/files/list?path=%2F.haven", requestOptions{cookie: cookie})
	if hidden.code != 403 {
		t.Fatalf("hidden dir access=%d %s", hidden.code, hidden.body)
	}

	// 移动任务：202 task，轮询直到 done
	move := ts.do(http.MethodPost, "/api/files/move", requestOptions{
		cookie: cookie,
		body:   map[string]any{"paths": []string{"/docs/a.txt"}, "to": "/", "conflict": "error"},
	})
	if move.code != 202 {
		t.Fatalf("move=%d %s", move.code, move.body)
	}
	var moveBody struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	move.json(t, &moveBody)
	if moveBody.Task.ID == "" {
		t.Fatalf("move task missing: %s", move.body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status := ts.do(http.MethodGet, "/api/tasks/"+moveBody.Task.ID, requestOptions{cookie: cookie})
		var tb map[string]any
		status.json(t, &tb)
		if tb["status"] == "done" {
			break
		}
		if tb["status"] == "error" || time.Now().After(deadline) {
			t.Fatalf("move task failed: %s", status.body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stat := ts.do(http.MethodGet, "/api/files/stat?path=%2Fa.txt", requestOptions{cookie: cookie})
	if stat.code != 200 {
		t.Fatalf("moved file stat=%d %s", stat.code, stat.body)
	}

	// 断点续传上传
	content := "resumable-upload-content"
	initRes := ts.do(http.MethodPost, "/api/uploads", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"purpose": "file",
			"name":    "up.txt",
			"size":    len(content),
			"mime":    "text/plain",
		},
	})
	if initRes.code != 201 {
		t.Fatalf("upload init=%d %s", initRes.code, initRes.body)
	}
	var initBody map[string]any
	initRes.json(t, &initBody)
	uploadID := initBody["id"].(string)

	// 错误偏移 409 + X-Upload-Offset
	wrongOffset := ts.do(http.MethodPatch, "/api/uploads/"+uploadID+"?offset=5", requestOptions{
		cookie:      cookie,
		rawBody:     []byte("x"),
		contentType: "application/octet-stream",
	})
	if wrongOffset.code != 409 || wrongOffset.header.Get("X-Upload-Offset") != "0" {
		t.Fatalf("wrong offset=%d header=%q body=%s", wrongOffset.code, wrongOffset.header.Get("X-Upload-Offset"), wrongOffset.body)
	}
	part1 := content[:8]
	part2 := content[8:]
	append1 := ts.do(http.MethodPatch, "/api/uploads/"+uploadID+"?offset=0", requestOptions{
		cookie: cookie, rawBody: []byte(part1), contentType: "application/octet-stream",
	})
	if append1.code != 200 {
		t.Fatalf("append1=%d %s", append1.code, append1.body)
	}
	status := ts.do(http.MethodGet, "/api/uploads/"+uploadID, requestOptions{cookie: cookie})
	var statusBody map[string]any
	status.json(t, &statusBody)
	if status.code != 200 || int(statusBody["offset"].(float64)) != len(part1) {
		t.Fatalf("upload status=%d %s", status.code, status.body)
	}
	append2 := ts.do(http.MethodPatch, fmt.Sprintf("/api/uploads/%s?offset=%d", uploadID, len(part1)), requestOptions{
		cookie: cookie, rawBody: []byte(part2), contentType: "application/octet-stream",
	})
	if append2.code != 200 {
		t.Fatalf("append2=%d %s", append2.code, append2.body)
	}
	complete := ts.do(http.MethodPost, "/api/uploads/"+uploadID+"/complete", requestOptions{cookie: cookie})
	if complete.code != 200 {
		t.Fatalf("complete=%d %s", complete.code, complete.body)
	}
	uploaded := ts.do(http.MethodGet, "/api/files/text?path=%2Fup.txt", requestOptions{cookie: cookie})
	if uploaded.code != 200 || !strings.Contains(string(uploaded.body), content) {
		t.Fatalf("uploaded file=%d %s", uploaded.code, uploaded.body)
	}

	// 文件库维护入口（超级管理员）
	preview := ts.do(http.MethodGet, "/api/library/cleanup-preview", requestOptions{cookie: cookie})
	if preview.code != 200 {
		t.Fatalf("cleanup preview=%d %s", preview.code, preview.body)
	}
	badProbe := ts.do(http.MethodPost, "/api/library/probe", requestOptions{
		cookie: cookie,
		body:   map[string]any{"size": 10, "quickHash": "bad"},
	})
	if badProbe.code != 400 {
		t.Fatalf("bad probe=%d %s", badProbe.code, badProbe.body)
	}

	// 任务列表
	tasks := ts.do(http.MethodGet, "/api/tasks", requestOptions{cookie: cookie})
	if tasks.code != 200 || !strings.Contains(string(tasks.body), moveBody.Task.ID) {
		t.Fatalf("tasks list=%d %s", tasks.code, tasks.body)
	}
}
