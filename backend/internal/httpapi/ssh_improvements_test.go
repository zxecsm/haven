package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func sshTestWaitTask(t *testing.T, env *sshTestEnv, userID, taskID, want string) *taskDetailView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		detail := env.state.getTaskDetail(userID, taskID)
		if detail == nil {
			t.Fatalf("task %s missing", taskID)
		}
		if detail.Status == want {
			return detail
		}
		if detail.Status == taskStatusDone || detail.Status == taskStatusError ||
			detail.Status == taskStatusCancelled || detail.Status == taskStatusInterrupted {
			t.Fatalf("task status=%s want %s err=%s", detail.Status, want, detail.Error)
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("task %s timeout", taskID)
	return nil
}

func sshTestSubmitTask(t *testing.T, env *sshTestEnv, cookie, userID, path string, body map[string]any, want string) *taskDetailView {
	t.Helper()
	res := env.do(http.MethodPost, path, body, cookie)
	if res.code != http.StatusAccepted {
		t.Fatalf("%s: %d %s", path, res.code, res.body)
	}
	payload := res.mapBody(t)
	task, ok := payload["task"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing task: %s", path, res.body)
	}
	taskID, _ := task["id"].(string)
	return sshTestWaitTask(t, env, userID, taskID, want)
}

func TestSSHSFTPAtomicMoveCopyChmodTasksAndConflict(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	cookie, userID := env.login("admin", sshTestAdminPassword)
	host, port := mock.hostPort()
	hostID := sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "SFTP增强", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	})
	created := env.do(http.MethodGet, "/api/ssh/hosts/"+hostID, nil, cookie)
	if created.code != http.StatusOK {
		t.Fatalf("get host: %d %s", created.code, created.body)
	}
	hostBody := created.mapBody(t)
	createdAt := int64(hostBody["updatedAt"].(float64))

	// 并发编辑冲突校验
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+hostID, map[string]any{
		"title": "改名", "expectedUpdatedAt": createdAt + 1,
	}, cookie); res.code != http.StatusConflict {
		t.Fatalf("stale host update should conflict: %d %s", res.code, res.body)
	}
	// 仓库层乐观锁：并发携带同一旧 updatedAt 的更新只能成功一次。
	firstTitle := "原子更新1"
	if _, err := sshHostUpdate(context.Background(), env.state.db.SQL, userID, hostID, sshHostPatch{
		Title: &firstTitle, ExpectedUpdatedAt: &createdAt,
	}, createdAt+10); err != nil {
		t.Fatalf("first atomic host update: %v", err)
	}
	secondTitle := "原子更新2"
	_, err := sshHostUpdate(context.Background(), env.state.db.SQL, userID, hostID, sshHostPatch{
		Title: &secondTitle, ExpectedUpdatedAt: &createdAt,
	}, createdAt+20)
	var appErr *AppError
	if !errors.As(err, &appErr) || appErr.Code != "CONFLICT" {
		t.Fatalf("stale atomic host update should conflict, got %v", err)
	}
	if res := env.do(http.MethodPost, "/api/ssh/hosts/"+hostID+"/known-host/reset", nil, cookie); res.code != http.StatusOK {
		t.Fatalf("reset known host: %d %s", res.code, res.body)
	}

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
	query := func(path string) string {
		q := url.Values{}
		q.Set("sessionId", sid)
		q.Set("path", path)
		return q.Encode()
	}

	if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{"path": "/", "name": "dest"}), cookie); res.code != http.StatusOK {
		t.Fatalf("mkdir dest: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{"path": "/", "name": "dest"}), cookie); res.code != http.StatusConflict {
		t.Fatalf("mkdir existing should conflict: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/create", body(map[string]any{"path": "/", "name": "a.txt"}), cookie); res.code != http.StatusCreated {
		t.Fatalf("create a.txt: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
		"path": "/a.txt", "content": "one",
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("write a.txt: %d %s", res.code, res.body)
	}
	readRes := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query("/a.txt"), "", nil, cookie, nil)
	if readRes.code != http.StatusOK {
		t.Fatalf("read a.txt: %d %s", readRes.code, readRes.body)
	}
	readBody := readRes.mapBody(t)
	mtime, ok := readBody["mtime"].(float64)
	if !ok || mtime <= 0 {
		t.Fatalf("read should return mtime: %s", readRes.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
		"path": "/a.txt", "content": "stale", "expectedMtime": int64(mtime) + 1234,
	}), cookie); res.code != http.StatusConflict {
		t.Fatalf("stale write should conflict: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
		"path": "/a.txt", "content": "two", "expectedMtime": int64(mtime),
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("expected write: %d %s", res.code, res.body)
	}

	// 批量复制任务
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/copy", body(map[string]any{
		"paths": []string{"/a.txt"}, "targetDir": "/dest", "conflict": "error",
	}), "done")
	readCopied := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query("/dest/a.txt"), "", nil, cookie, nil)
	if readCopied.code != http.StatusOK || readCopied.mapBody(t)["data"] != "two" {
		t.Fatalf("read copied: %d %s", readCopied.code, readCopied.body)
	}

	// 存在性检查
	existsRes := env.do(http.MethodPost, "/api/ssh/sftp/exists", body(map[string]any{
		"path": "/dest", "names": []string{"a.txt", "missing.txt"},
	}), cookie)
	if existsRes.code != http.StatusOK {
		t.Fatalf("exists: %d %s", existsRes.code, existsRes.body)
	}
	existing, _ := existsRes.mapBody(t)["existing"].([]any)
	if len(existing) != 1 || existing[0] != "a.txt" {
		t.Fatalf("exists unexpected: %s", existsRes.body)
	}

	// 同名复制 + 重命名策略
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/copy", body(map[string]any{
		"paths": []string{"/dest/a.txt"}, "targetDir": "/dest", "conflict": "rename",
	}), "done")
	readDup := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query("/dest/a (2).txt"), "", nil, cookie, nil)
	if readDup.code != http.StatusOK || readDup.mapBody(t)["data"] != "two" {
		t.Fatalf("read renamed copy: %d %s", readDup.code, readDup.body)
	}

	// 冲突策略为 error 时应使任务失败
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/copy", body(map[string]any{
		"paths": []string{"/dest/a.txt"}, "targetDir": "/dest", "conflict": "error",
	}), "error")

	// 移动到 /dest 并覆盖已有文件
	if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
		"path": "/a.txt", "content": "three",
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("write three: %d %s", res.code, res.body)
	}
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/move", body(map[string]any{
		"paths": []string{"/a.txt"}, "targetDir": "/dest", "conflict": "overwrite",
	}), "done")
	readMoved := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query("/dest/a.txt"), "", nil, cookie, nil)
	if readMoved.code != http.StatusOK || readMoved.mapBody(t)["data"] != "three" {
		t.Fatalf("read moved: %d %s", readMoved.code, readMoved.body)
	}

	// 权限任务
	sshTestSubmitTask(t, env, cookie, userID, "/api/ssh/sftp/mode", body(map[string]any{
		"paths": []string{"/dest/a (2).txt"}, "mode": "600", "recursive": false,
	}), "done")

	// 所属用户参数校验
	if res := env.do(http.MethodPost, "/api/ssh/sftp/chown", body(map[string]any{
		"paths": []string{"/dest/a.txt"}, "uid": -1, "gid": 0,
	}), cookie); res.code != http.StatusBadRequest {
		t.Fatalf("invalid uid should 400: %d %s", res.code, res.body)
	}

	// 上传冲突策略
	skipUpload := env.upload("/api/ssh/sftp/upload?"+url.Values{
		"sessionId": {sid}, "path": {"/dest"}, "name": {"a.txt"}, "conflict": {"skip"},
	}.Encode(), cookie, "file", "a.txt", []byte("skip"))
	if skipUpload.code != http.StatusOK || skipUpload.mapBody(t)["skipped"] != true {
		t.Fatalf("upload skip: %d %s", skipUpload.code, skipUpload.body)
	}
	renameUpload := env.upload("/api/ssh/sftp/upload?"+url.Values{
		"sessionId": {sid}, "path": {"/dest"}, "name": {"a.txt"}, "conflict": {"rename"},
	}.Encode(), cookie, "file", "a.txt", []byte("renamed"))
	if renameUpload.code != http.StatusOK || renameUpload.mapBody(t)["name"] != "a (3).txt" {
		t.Fatalf("upload rename: %d %s", renameUpload.code, renameUpload.body)
	}

	// 关闭 SFTP 会话时取消并等待绑定任务退出
	started := make(chan struct{})
	taskView := env.state.taskStart(userID, taskStartOptions{
		App: "ssh", Type: "copy", Title: "cancel me", SessionID: sid,
	}, func(tctx *taskRunContext) (any, error) {
		close(started)
		<-tctx.Done()
		return nil, tctx.ThrowIfAborted()
	})
	<-started
	closeRes := env.do(http.MethodDelete, "/api/ssh/sftp/sessions/"+sid, nil, cookie)
	if closeRes.code != http.StatusNoContent {
		t.Fatalf("close session: %d %s", closeRes.code, closeRes.body)
	}
	sshTestWaitTask(t, env, userID, taskView.ID, "cancelled")
}
