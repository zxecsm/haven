package httpapi

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"testing"
)

type sshTestZipEntry struct {
	name    string
	mode    os.FileMode
	content []byte
}

func sshTestBuildZip(t *testing.T, entries []sshTestZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		fh := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		if entry.mode != 0 {
			fh.SetMode(entry.mode)
		}
		w, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sshTestTaskResultPath(t *testing.T, detail *taskDetailView) string {
	t.Helper()
	result, ok := detail.Result.(map[string]any)
	if !ok {
		t.Fatalf("task result unexpected: %#v", detail.Result)
	}
	value, _ := result["path"].(string)
	if value == "" {
		t.Fatalf("task result missing path: %#v", detail.Result)
	}
	return value
}

func TestSSHSFTPZipUnzipAutoRenameAndSecurity(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	cookie, userID := env.login("admin", sshTestAdminPassword)
	host, port := mock.hostPort()
	hostID := sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "SFTP压缩", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	})
	var session struct {
		ID string `json:"id"`
	}
	res := env.do(http.MethodPost, "/api/ssh/sftp/sessions", map[string]any{"hostId": hostID}, cookie)
	if res.code != http.StatusCreated {
		t.Fatalf("create sftp session: %d %s", res.code, res.body)
	}
	res.json(t, &session)
	sid := session.ID
	body := func(extra map[string]any) map[string]any {
		out := map[string]any{"sessionId": sid}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	query := func(target string) string {
		q := url.Values{}
		q.Set("sessionId", sid)
		q.Set("path", target)
		return q.Encode()
	}
	readText := func(target string) string {
		t.Helper()
		read := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query(target), "", nil, cookie, nil)
		if read.code != http.StatusOK {
			t.Fatalf("read %s: %d %s", target, read.code, read.body)
		}
		payload := read.mapBody(t)
		if payload["type"] != "text" {
			t.Fatalf("read %s not text: %s", target, read.body)
		}
		data, _ := payload["data"].(string)
		return data
	}
	listNames := func(dir string) map[string]map[string]any {
		t.Helper()
		list := env.doRaw(http.MethodGet, "/api/ssh/sftp/list?"+query(dir), "", nil, cookie, nil)
		if list.code != http.StatusOK {
			t.Fatalf("list %s: %d %s", dir, list.code, list.body)
		}
		raw, _ := list.mapBody(t)["items"].([]any)
		out := make(map[string]map[string]any, len(raw))
		for _, item := range raw {
			entry, _ := item.(map[string]any)
			name, _ := entry["name"].(string)
			out[name] = entry
		}
		return out
	}
	mkdir := func(dir, name string) {
		t.Helper()
		if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{
			"path": dir, "name": name,
		}), cookie); res.code != http.StatusOK {
			t.Fatalf("mkdir %s/%s: %d %s", dir, name, res.code, res.body)
		}
	}
	writeFile := func(parent, name, content string) {
		t.Helper()
		if res := env.do(http.MethodPost, "/api/ssh/sftp/create", body(map[string]any{
			"path": parent, "name": name,
		}), cookie); res.code != http.StatusCreated {
			t.Fatalf("create %s/%s: %d %s", parent, name, res.code, res.body)
		}
		if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
			"path": path.Join(parent, name), "content": content,
		}), cookie); res.code != http.StatusOK {
			t.Fatalf("write %s/%s: %d %s", parent, name, res.code, res.body)
		}
	}
	uploadBytes := func(dir, name string, data []byte) {
		t.Helper()
		upload := env.upload("/api/ssh/sftp/upload?"+url.Values{
			"sessionId": {sid}, "path": {dir}, "name": {name}, "conflict": {"overwrite"},
		}.Encode(), cookie, "file", name, data)
		if upload.code != http.StatusOK {
			t.Fatalf("upload %s: %d %s", name, upload.code, upload.body)
		}
	}

	mkdir("/", "work")
	mkdir("/work", "sub")
	mkdir("/work", "empty")
	writeFile("/work", "a.txt", "hello zip")
	writeFile("/work/sub", "b.txt", "inner content")

	done := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/work/a.txt", "/work/sub", "/work/empty"},
		"dest":  "/work",
		"name":  "pack",
	}), "done")
	if got := sshTestTaskResultPath(t, done); got != "/work/pack.zip" {
		t.Fatalf("zip result path=%q", got)
	}
	// 同名压缩包自动编号
	dupDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/work/a.txt"},
		"dest":  "/work",
		"name":  "pack.zip",
	}), "done")
	if got := sshTestTaskResultPath(t, dupDone); got != "/work/pack (2).zip" {
		t.Fatalf("zip duplicate result path=%q", got)
	}
	// 压缩当前目录自身时不应把临时压缩包写进归档
	selfDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/work"},
		"dest":  "/work",
		"name":  "self",
	}), "done")
	if got := sshTestTaskResultPath(t, selfDone); got != "/work/self.zip" {
		t.Fatalf("zip self-containing dir result path=%q", got)
	}
	selfUnzipDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/self.zip",
	}), "done")
	selfUnzipDir := sshTestTaskResultPath(t, selfUnzipDone)
	for name := range listNames(selfUnzipDir + "/work") {
		if strings.HasPrefix(name, ".haven-") || name == "self.zip" {
			t.Fatalf("zip self-containing dir included temp/output file %q", name)
		}
	}

	unzipDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/pack.zip",
	}), "done")
	if got := sshTestTaskResultPath(t, unzipDone); got != "/work/pack" {
		t.Fatalf("unzip result path=%q", got)
	}
	if got := readText("/work/pack/a.txt"); got != "hello zip" {
		t.Fatalf("unzipped a.txt=%q", got)
	}
	if got := readText("/work/pack/sub/b.txt"); got != "inner content" {
		t.Fatalf("unzipped b.txt=%q", got)
	}
	if _, ok := listNames("/work/pack")["empty"]; !ok {
		t.Fatalf("empty directory entry should be extracted")
	}
	// 再次解压自动编号
	againDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/pack.zip",
	}), "done")
	if got := sshTestTaskResultPath(t, againDone); got != "/work/pack (2)" {
		t.Fatalf("unzip duplicate result path=%q", got)
	}
	// 显式目标已存在也自动编号
	explicitDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/pack.zip",
		"dest": "/work/pack",
	}), "done")
	if got := sshTestTaskResultPath(t, explicitDone); got != "/work/pack (3)" {
		t.Fatalf("unzip explicit dest result path=%q", got)
	}

	badCases := []struct {
		name    string
		entries []sshTestZipEntry
		expect  string
	}{
		{
			name:    "trav.zip",
			entries: []sshTestZipEntry{{name: "../evil.txt", content: []byte("bad")}},
			expect:  "路径穿越",
		},
		{
			name:    "abs.zip",
			entries: []sshTestZipEntry{{name: "/abs-evil.txt", content: []byte("bad")}},
			expect:  "非法路径",
		},
		{
			name:    "fifo.zip",
			entries: []sshTestZipEntry{{name: "fifo-entry", mode: os.ModeNamedPipe | 0o644, content: []byte("bad")}},
			expect:  "不支持的文件类型",
		},
		{
			name: "dup.zip",
			entries: []sshTestZipEntry{
				{name: "same.txt", content: []byte("one")},
				{name: "same.txt", content: []byte("two")},
			},
			expect: "重复条目",
		},
		{
			name: "dupdir.zip",
			entries: []sshTestZipEntry{
				{name: "same/"},
				{name: "same/"},
			},
			expect: "重复条目",
		},
	}
	for _, item := range badCases {
		uploadBytes("/work", item.name, sshTestBuildZip(t, item.entries))
		failed := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
			"path": "/work/" + item.name,
		}), "error")
		if !strings.Contains(failed.Error, item.expect) {
			t.Fatalf("%s error=%q want %q", item.name, failed.Error, item.expect)
		}
	}
	// 失败解压后不应残留目标目录
	workNames := listNames("/work")
	for _, name := range []string{"trav", "abs", "fifo", "dup", "dupdir"} {
		if _, ok := workNames[name]; ok {
			t.Fatalf("failed unzip left target directory %q", name)
		}
	}

	// 非 zip 内容
	uploadBytes("/work", "broken.zip", []byte("not a zip"))
	broken := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/broken.zip",
	}), "error")
	if !strings.Contains(broken.Error, "格式不正确") {
		t.Fatalf("broken zip error=%q", broken.Error)
	}
	if _, ok := listNames("/work")["broken"]; ok {
		t.Fatalf("broken zip left target directory")
	}

	// 条目数量上限
	countEntries := make([]sshTestZipEntry, 0, fileMaxUnzipFiles+1)
	for i := 0; i < fileMaxUnzipFiles+1; i++ {
		countEntries = append(countEntries, sshTestZipEntry{name: fmt.Sprintf("f%d", i)})
	}
	uploadBytes("/work", "count.zip", sshTestBuildZip(t, countEntries))
	countFailed := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/count.zip",
	}), "error")
	if !strings.Contains(countFailed.Error, "数量超过上限") {
		t.Fatalf("count bomb error=%q", countFailed.Error)
	}
	if _, ok := listNames("/work")["count"]; ok {
		t.Fatalf("count bomb left target directory")
	}

	// 符号链接条目按普通文件写出目标文本
	uploadBytes("/work", "link.zip", sshTestBuildZip(t, []sshTestZipEntry{
		{name: "deep-link", mode: os.ModeSymlink | 0o777, content: []byte("target.txt")},
	}))
	linkDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/work/link.zip",
	}), "done")
	linkDir := sshTestTaskResultPath(t, linkDone)
	if got := readText(linkDir + "/deep-link"); got != "target.txt" {
		t.Fatalf("symlink entry content=%q", got)
	}
	entry := listNames(linkDir)["deep-link"]
	if entry == nil || entry["fileType"] != "file" || entry["type"] != "file" {
		t.Fatalf("symlink entry should extract as regular file: %#v", entry)
	}
}
