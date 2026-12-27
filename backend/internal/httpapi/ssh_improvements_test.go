package httpapi

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestSSHSFTPAtomicMoveCopyChmodZipAndConflict(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	cookie, _ := env.login("admin", sshTestAdminPassword)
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

	if res := env.do(http.MethodPost, "/api/ssh/sftp/move", body(map[string]any{
		"path": "/a.txt", "targetDir": "/dest",
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("move: %d %s", res.code, res.body)
	}
	readMoved := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query("/dest/a.txt"), "", nil, cookie, nil)
	if readMoved.code != http.StatusOK || readMoved.mapBody(t)["data"] != "two" {
		t.Fatalf("read moved: %d %s", readMoved.code, readMoved.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/copy", body(map[string]any{
		"path": "/dest/a.txt", "targetDir": "/",
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("copy: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/chmod", body(map[string]any{
		"path": "/a.txt", "mode": "600",
	}), cookie); res.code != http.StatusOK {
		t.Fatalf("chmod: %d %s", res.code, res.body)
	}
	zipRes := env.doRaw(http.MethodGet, "/api/ssh/sftp/download-zip?"+query("/dest"), "", nil, cookie, nil)
	if zipRes.code != http.StatusOK {
		t.Fatalf("download zip: %d %s", zipRes.code, zipRes.body)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRes.body), int64(len(zipRes.body)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	found := false
	for _, file := range zr.File {
		if strings.HasSuffix(file.Name, "a.txt") {
			found = true
		}
	}
	if !found {
		t.Fatalf("zip missing a.txt: %+v", zipRes.header)
	}
}
