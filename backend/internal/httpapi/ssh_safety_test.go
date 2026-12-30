package httpapi

import (
	"net/http"
	"net/url"
	"path"
	"testing"
)

func TestSSHSFTPDangerousOverwriteBatchAndRootSafety(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	cookie, userID := env.login("admin", sshTestAdminPassword)
	host, port := mock.hostPort()
	hostID := sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "SFTP安全回归", "host": host, "port": port, "username": "tester",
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
	exists := func(target string) bool {
		t.Helper()
		parent := path.Dir(target)
		name := path.Base(target)
		res := env.do(http.MethodPost, "/api/ssh/sftp/exists", body(map[string]any{
			"path": parent, "names": []string{name},
		}), cookie)
		if res.code != http.StatusOK {
			t.Fatalf("exists %s: %d %s", target, res.code, res.body)
		}
		existing, _ := res.mapBody(t)["existing"].([]any)
		return len(existing) == 1
	}

	mkdir("/", "A")
	mkdir("/A", "A")
	writeFile("/A/A", "keep.txt", "keep")
	writeFile("/A", "other.txt", "other")
	mkdir("/", "dest")
	writeFile("/dest", "a.txt", "old-a")

	// 目标 /A 包含源 /A/A：覆盖移动/复制必须失败且保留双方数据
	for _, action := range []string{"move", "copy"} {
		done := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/"+action, body(map[string]any{
			"paths": []string{"/A/A/"}, "targetDir": "/", "conflict": "overwrite",
		}), "error")
		if done == nil {
			t.Fatalf("%s target containing source should fail", action)
		}
		if !exists("/A/A/keep.txt") || !exists("/A/other.txt") {
			t.Fatalf("%s should keep source and existing target intact", action)
		}
		if got := readText("/A/A/keep.txt"); got != "keep" {
			t.Fatalf("%s changed source content: %q", action, got)
		}
	}

	// 复制到当前目录且覆盖会命中源自身：必须失败并保留原文件
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/copy", body(map[string]any{
		"paths": []string{"/dest/a.txt"}, "targetDir": "/dest", "conflict": "overwrite",
	}), "error")
	if got := readText("/dest/a.txt"); got != "old-a" {
		t.Fatalf("copy onto self changed content: %q", got)
	}

	// 批量路径去重并折叠父子项（含尾斜杠变体）
	mkdir("/", "out")
	done := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/copy", body(map[string]any{
		"paths": []string{"/A/", "/A/A", "/A/A/", "/A"}, "targetDir": "/out", "conflict": "error",
	}), "done")
	result, _ := done.Result.(map[string]any)
	var copied []string
	switch list := result["copied"].(type) {
	case []string:
		copied = list
	case []any:
		for _, item := range list {
			value, _ := item.(string)
			copied = append(copied, value)
		}
	}
	if len(copied) != 1 || copied[0] != "/out/A" {
		t.Fatalf("batch copy should fold to single parent: %+v", result)
	}
	if got := readText("/out/A/A/keep.txt"); got != "keep" {
		t.Fatalf("copied nested file mismatch: %q", got)
	}

	// 根目录权限/所属禁止修改（同步返回 403，不创建后台任务）
	if res := env.do(http.MethodPost, "/api/ssh/sftp/mode", body(map[string]any{
		"paths": []string{"/", "/"}, "mode": "644", "recursive": false,
	}), cookie); res.code != http.StatusForbidden {
		t.Fatalf("mode root should be rejected synchronously: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/chown", body(map[string]any{
		"paths": []string{"/"}, "uid": 0, "gid": 0, "recursive": false,
	}), cookie); res.code != http.StatusForbidden {
		t.Fatalf("chown root should be rejected synchronously: %d %s", res.code, res.body)
	}
	// 批量任务的根目录与目标目录校验同步返回 4xx，而不是先返回 202 再在任务内失败。
	for _, action := range []string{"move", "copy"} {
		if res := env.do(http.MethodPost, "/api/ssh/sftp/"+action, body(map[string]any{
			"paths": []string{"/"}, "targetDir": "/", "conflict": "error",
		}), cookie); res.code != http.StatusBadRequest {
			t.Fatalf("%s root path should be rejected synchronously: %d %s", action, res.code, res.body)
		}
		if res := env.do(http.MethodPost, "/api/ssh/sftp/"+action, body(map[string]any{
			"paths": []string{"/dest/a.txt"}, "targetDir": "/missing-target-dir", "conflict": "error",
		}), cookie); res.code != http.StatusBadRequest {
			t.Fatalf("%s missing target dir should be rejected synchronously: %d %s", action, res.code, res.body)
		}
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/"}, "dest": "/out", "name": "root",
	}), cookie); res.code != http.StatusBadRequest {
		t.Fatalf("zip root path should be rejected synchronously: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/dest/a.txt"}, "dest": "/missing-zip-dest", "name": "missing",
	}), cookie); res.code != http.StatusBadRequest {
		t.Fatalf("zip missing dest should be rejected synchronously: %d %s", res.code, res.body)
	}

	// Haven 隐藏备份/临时产物名称禁止用户创建
	if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{
		"path": "/", "name": ".haven-ow-test",
	}), cookie); res.code != http.StatusBadRequest {
		t.Fatalf("internal backup name should be rejected: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/create", body(map[string]any{
		"path": "/", "name": ".haven-x.tmp",
	}), cookie); res.code != http.StatusBadRequest {
		t.Fatalf("internal temp name should be rejected: %d %s", res.code, res.body)
	}

	// 压缩来自不同目录的同名顶层项时自动重命名，避免 zip 内重复路径
	writeFile("/A/A", "dup.txt", "one")
	mkdir("/", "C")
	writeFile("/C", "dup.txt", "two")
	zipDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/zip", body(map[string]any{
		"paths": []string{"/A/A/dup.txt", "/C/dup.txt"}, "dest": "/out", "name": "dups",
	}), "done")
	_ = sshTestTaskResultPath(t, zipDone)
	unzipDone := sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/unzip", body(map[string]any{
		"path": "/out/dups.zip",
	}), "done")
	unzipDir := sshTestTaskResultPath(t, unzipDone)
	if got := readText(path.Join(unzipDir, "dup.txt")); got != "one" {
		t.Fatalf("first duplicate entry mismatch: %q", got)
	}
	if got := readText(path.Join(unzipDir, "dup (2).txt")); got != "two" {
		t.Fatalf("second duplicate entry mismatch: %q", got)
	}
}
