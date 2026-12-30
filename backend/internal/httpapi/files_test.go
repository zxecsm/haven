package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
)

type filesTestEnv struct {
	t            *testing.T
	dir          string
	paths        config.Paths
	store        *config.Store
	db           *db.DB
	state        *serverState
	engine       *gin.Engine
	adminID      string
	memberID     string
	adminCookie  string
	memberCookie string
	pushMu       sync.Mutex
	pushes       []musicTestPush
}

type filesTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func filesTestNewEnv(t *testing.T) *filesTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off", DataDir: dir}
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
	adminID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: adminID, Username: "files_admin", DisplayName: "文件管理员", PasswordHash: "x", Role: "admin", IsSuperadmin: true,
	}); err != nil {
		t.Fatal(err)
	}
	memberID := id.New()
	if _, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: memberID, Username: "files_member", DisplayName: "文件成员", PasswordHash: "x", Role: "member",
	}); err != nil {
		t.Fatal(err)
	}
	e := &filesTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database,
		adminID: adminID, memberID: memberID,
	}
	state := newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		Library: &library.Service{DB: database, Paths: paths},
		PushToUser: func(userID, topic string, data any) {
			e.pushMu.Lock()
			e.pushes = append(e.pushes, musicTestPush{UserID: userID, Topic: topic, Data: data})
			e.pushMu.Unlock()
		},
	})
	e.state = state
	e.adminCookie = e.cookieFor(adminID)
	e.memberCookie = e.cookieFor(memberID)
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
	state.registerFileRoutes(api)
	state.registerTaskRoutes(api)
	e.engine = engine
	return e
}

func (e *filesTestEnv) cookieFor(userID string) string {
	e.t.Helper()
	sess, err := e.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "files-test"})
	if err != nil {
		e.t.Fatal(err)
	}
	return "sid=" + sess.Token
}

func (e *filesTestEnv) pushesForTopic(topic string) []musicTestPush {
	e.pushMu.Lock()
	defer e.pushMu.Unlock()
	out := make([]musicTestPush, 0, len(e.pushes))
	for _, push := range e.pushes {
		if push.Topic == topic {
			out = append(out, push)
		}
	}
	return out
}

func (e *filesTestEnv) do(method, path, cookie string, body any, raw []byte, headers map[string]string) *filesTestResp {
	e.t.Helper()
	var reader io.Reader
	if raw != nil {
		reader = bytes.NewReader(raw)
	} else if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if raw == nil && body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	return &filesTestResp{code: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

func (e *filesTestEnv) jsonReq(method, path, cookie string, body any) *filesTestResp {
	return e.do(method, path, cookie, body, nil, nil)
}

func (r *filesTestResp) decode(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode json failed: %v body=%s", err, r.body)
	}
	return out
}

func (r *filesTestResp) decodeArray(t *testing.T) []any {
	t.Helper()
	var out []any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode array failed: %v body=%s", err, r.body)
	}
	return out
}

func (e *filesTestEnv) createFile(cookie, parent, name, content string) map[string]any {
	e.t.Helper()
	res := e.jsonReq(http.MethodPost, "/api/files/file", cookie, map[string]any{
		"path": parent, "name": name, "content": content,
	})
	if res.code != http.StatusCreated {
		e.t.Fatalf("create file %s/%s failed: %d %s", parent, name, res.code, res.body)
	}
	return res.decode(e.t)
}

func (e *filesTestEnv) createDir(cookie, parent, name string) map[string]any {
	e.t.Helper()
	res := e.jsonReq(http.MethodPost, "/api/files/dir", cookie, map[string]any{"path": parent, "name": name})
	if res.code != http.StatusCreated {
		e.t.Fatalf("create dir %s/%s failed: %d %s", parent, name, res.code, res.body)
	}
	return res.decode(e.t)
}

func filesTestStartTask(t *testing.T, res *filesTestResp) string {
	t.Helper()
	if res.code != http.StatusAccepted {
		t.Fatalf("expected 202 task, got %d %s", res.code, res.body)
	}
	body := res.decode(t)
	task, _ := body["task"].(map[string]any)
	idValue, _ := task["id"].(string)
	if idValue == "" {
		t.Fatalf("missing task id: %s", res.body)
	}
	return idValue
}

func (e *filesTestEnv) waitTask(cookie, taskID string) map[string]any {
	e.t.Helper()
	for i := 0; i < 600; i++ {
		res := e.jsonReq(http.MethodGet, "/api/tasks/"+taskID, cookie, nil)
		if res.code == http.StatusNotFound {
			// 任务可能完成后被清理；从任务列表查历史
			list := e.jsonReq(http.MethodGet, "/api/tasks", cookie, nil)
			if list.code == http.StatusOK {
				for _, item := range list.decode(e.t)["items"].([]any) {
					m := item.(map[string]any)
					if m["id"] == taskID {
						status, _ := m["status"].(string)
						if status != "queued" && status != "running" {
							return m
						}
					}
				}
			}
			e.t.Fatalf("task %s disappeared", taskID)
		}
		if res.code != http.StatusOK {
			e.t.Fatalf("get task failed: %d %s", res.code, res.body)
		}
		body := res.decode(e.t)
		status, _ := body["status"].(string)
		if status != "queued" && status != "running" {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("task %s timeout", taskID)
	return nil
}

func filesTestQuery(path string, values map[string]string) string {
	q := url.Values{}
	for k, v := range values {
		q.Set(k, v)
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func filesTestSymlinkDir(target, link string) bool {
	if err := os.Symlink(target, link); err == nil {
		return true
	}
	if runtime.GOOS == "windows" {
		if err := exec.Command("cmd", "/c", "mklink", "/J", link, target).Run(); err == nil {
			return true
		}
	}
	return false
}

func filesTestSymlinkFile(target, link string) bool {
	if err := os.Symlink(target, link); err == nil {
		return true
	}
	return false
}

func filesTestPNG(t *testing.T, w, h int, alpha bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := color.RGBA{R: 255, G: 0, B: 0, A: 255}
	if alpha {
		fill = color.RGBA{R: 0, G: 0, B: 0, A: 0}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func filesTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 10, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func filesTestWriteZip(t *testing.T, path string, build func(*zip.Writer)) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	build(zw)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

/* --------------------------------- 测试用例 --------------------------------- */

func TestFilesStage3PathSecurityAndCRUD(t *testing.T) {
	e := filesTestNewEnv(t)
	adminRoot := e.dir

	// 路径穿越与非法名称
	for _, p := range []string{"/../", "/a/../../b", "..", "/%2e%2e/"} {
		res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": p}), e.adminCookie, nil)
		if res.code != http.StatusBadRequest && res.code != http.StatusNotFound {
			t.Fatalf("traversal path %q should fail: %d %s", p, res.code, res.body)
		}
	}
	for _, name := range []string{"../evil", "a/b", "CON", "a:b", "trail."} {
		res := e.jsonReq(http.MethodPost, "/api/files/file", e.adminCookie, map[string]any{"path": "/", "name": name})
		if res.code != http.StatusBadRequest && res.code != http.StatusConflict {
			t.Fatalf("bad name %q should fail: %d %s", name, res.code, res.body)
		}
	}

	// 默认关闭时 .haven 不可访问（逻辑路径与列表）
	rootList := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/", "showHidden": "1"}), e.adminCookie, nil)
	if rootList.code != http.StatusOK {
		t.Fatalf("root list failed: %d %s", rootList.code, rootList.body)
	}
	for _, item := range rootList.decode(t)["entries"].([]any) {
		if item.(map[string]any)["name"] == ".haven" {
			t.Fatalf("root listing leaked .haven while disabled")
		}
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/.haven"}), e.adminCookie, nil); res.code != http.StatusForbidden {
		t.Fatalf(".haven list should be forbidden: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/.haven/config.json"}), e.adminCookie, nil); res.code != http.StatusForbidden {
		t.Fatalf(".haven raw should be forbidden: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/files/file", e.adminCookie, map[string]any{"path": "/", "name": ".haven", "content": "x"}); res.code != http.StatusBadRequest {
		t.Fatalf("root .haven create should be 400: %d %s", res.code, res.body)
	}

	// 超级管理员开启 allowConfigDir 后可读写 .haven
	_, _ = e.store.Update(func(c *config.FileConfig) error { c.Files.AllowConfigDir = true; return nil })
	enabledRoot := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/", "showHidden": "1"}), e.adminCookie, nil)
	if enabledRoot.code != http.StatusOK {
		t.Fatalf("enabled root list failed: %d %s", enabledRoot.code, enabledRoot.body)
	}
	foundConfigDir := false
	for _, item := range enabledRoot.decode(t)["entries"].([]any) {
		if item.(map[string]any)["name"] == ".haven" {
			foundConfigDir = true
		}
	}
	if !foundConfigDir {
		t.Fatalf("root listing missing .haven while enabled: %s", enabledRoot.body)
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/.haven"}), e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf(".haven list should be allowed when enabled: %d %s", res.code, res.body)
	}
	probe := e.createFile(e.adminCookie, "/.haven", "probe.txt", "config-dir-ok")
	if probe["path"] != "/.haven/probe.txt" {
		t.Fatalf("create in .haven unexpected: %+v", probe)
	}
	probeText := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/.haven/probe.txt"}), e.adminCookie, nil)
	if probeText.code != http.StatusOK || probeText.decode(t)["content"] != "config-dir-ok" {
		t.Fatalf("read .haven file failed: %d %s", probeText.code, probeText.body)
	}
	if res := e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{"path": "/.haven/probe.txt", "content": "updated"}); res.code != http.StatusOK {
		t.Fatalf("write .haven file failed: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/.haven", "name": "moved-haven"}); res.code != http.StatusForbidden {
		t.Fatalf(".haven itself must not be renamed: %d %s", res.code, res.body)
	}
	// 普通成员即使全局开启也不能访问
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/.haven"}), e.memberCookie, nil); res.code != http.StatusForbidden {
		t.Fatalf("member .haven access should stay forbidden: %d %s", res.code, res.body)
	}
	_, _ = e.store.Update(func(c *config.FileConfig) error { c.Files.AllowConfigDir = false; return nil })
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/.haven"}), e.adminCookie, nil); res.code != http.StatusForbidden {
		t.Fatalf(".haven must be forbidden again after disabling: %d %s", res.code, res.body)
	}

	// 子目录里同名普通隐藏项允许
	e.createDir(e.adminCookie, "/", "sub")
	e.createDir(e.adminCookie, "/sub", ".haven")
	e.createFile(e.adminCookie, "/sub", ".hidden", "h")

	// 创建、读取、写入文本、二进制拒绝、无后缀文本
	e.createDir(e.adminCookie, "/", "docs")
	created := e.createFile(e.adminCookie, "/docs", "readme.md", "# haven")
	if created["path"] != "/docs/readme.md" || created["isText"] != true || created["kind"] != "file" {
		t.Fatalf("create file entry unexpected: %+v", created)
	}
	text := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/docs/readme.md"}), e.adminCookie, nil)
	if text.code != http.StatusOK || text.decode(t)["content"] != "# haven" {
		t.Fatalf("read text failed: %d %s", text.code, text.body)
	}
	saved := e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{"path": "/docs/readme.md", "content": "# updated\n\n世界"})
	if saved.code != http.StatusOK {
		t.Fatalf("write text failed: %d %s", saved.code, saved.body)
	}
	again := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/docs/readme.md"}), e.adminCookie, nil)
	if !strings.Contains(again.decode(t)["content"].(string), "世界") {
		t.Fatalf("written content mismatch: %s", again.body)
	}
	e.createFile(e.adminCookie, "/", "README", "没有后缀也能编辑")
	if e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/README"}), e.adminCookie, nil).code != http.StatusOK {
		t.Fatal("extensionless text should be readable")
	}
	e.createFile(e.adminCookie, "/", "fake.txt", "a\x00b\x00c")
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/fake.txt"}), e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("binary text should be rejected: %d %s", res.code, res.body)
	}
	listBin := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/"}), e.adminCookie, nil).decode(t)
	foundFake := false
	for _, item := range listBin["entries"].([]any) {
		m := item.(map[string]any)
		if m["name"] == "fake.txt" {
			foundFake = true
			if m["isText"] != false {
				t.Fatalf("binary file marked isText: %+v", m)
			}
		}
		if m["name"] == ".haven" {
			t.Fatalf("root listing leaked .haven")
		}
	}
	if !foundFake {
		t.Fatal("fake.txt missing in listing")
	}

	// rename 与冲突
	renamed := e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/docs/readme.md", "name": "note.md"})
	if renamed.code != http.StatusOK || renamed.decode(t)["path"] != "/docs/note.md" {
		t.Fatalf("rename failed: %d %s", renamed.code, renamed.body)
	}
	e.createFile(e.adminCookie, "/docs", "other.md", "x")
	if res := e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/docs/note.md", "name": "other.md"}); res.code != http.StatusConflict {
		t.Fatalf("rename conflict should be 409: %d %s", res.code, res.body)
	}
	// stat
	stat := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/stat", map[string]string{"path": "/docs/note.md"}), e.adminCookie, nil)
	if stat.code != http.StatusOK || stat.decode(t)["name"] != "note.md" {
		t.Fatalf("stat failed: %d %s", stat.code, stat.body)
	}

	// 用户隔离：成员只能看到自己的根目录
	e.createFile(e.memberCookie, "/", "private.txt", "member")
	memberList := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/"}), e.memberCookie, nil)
	if memberList.code != http.StatusOK {
		t.Fatalf("member list failed: %d %s", memberList.code, memberList.body)
	}
	memberEntries := memberList.decode(t)["entries"].([]any)
	if len(memberEntries) != 1 || memberEntries[0].(map[string]any)["name"] != "private.txt" {
		t.Fatalf("member isolated root unexpected: %s", memberList.body)
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/docs/note.md"}), e.memberCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("member should not read admin file: %d %s", res.code, res.body)
	}
	if filepath.Clean(e.paths.UserFilesRoot(e.memberID)) != filepath.Join(e.dir, ".haven", "users", e.memberID) {
		t.Fatalf("member root path mismatch: %s", e.paths.UserFilesRoot(e.memberID))
	}

	// 外部符号链接（目录 junction）不可读取，但可列出/重命名/删除
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if filesTestSymlinkDir(outside, filepath.Join(adminRoot, "outside-link")) {
		list := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/"}), e.adminCookie, nil)
		found := false
		for _, item := range list.decode(t)["entries"].([]any) {
			m := item.(map[string]any)
			if m["name"] == "outside-link" {
				found = true
				if m["linkExternal"] != true || m["isSymlink"] != true {
					t.Fatalf("external link flags unexpected: %+v", m)
				}
			}
		}
		if !found {
			t.Fatal("outside-link missing in listing")
		}
		if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/outside-link/secret.txt"}), e.adminCookie, nil); res.code != http.StatusForbidden {
			t.Fatalf("external link read should be forbidden: %d %s", res.code, res.body)
		}
		if res := e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/outside-link", "name": "outside-2"}); res.code != http.StatusOK {
			t.Fatalf("rename external link failed: %d %s", res.code, res.body)
		}
		delRes := e.jsonReq(http.MethodDelete, "/api/files", e.adminCookie, map[string]any{"paths": []string{"/outside-2"}})
		taskID := filesTestStartTask(t, delRes)
		if done := e.waitTask(e.adminCookie, taskID); done["status"] != "done" {
			t.Fatalf("delete external link failed: %+v", done)
		}
		if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
			t.Fatalf("outside target must be preserved: %v", err)
		}
	}

	// 指向内部 .haven 的链接也被拒绝
	if filesTestSymlinkDir(filepath.Join(e.dir, ".haven"), filepath.Join(adminRoot, "haven-link")) {
		if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/haven-link/config.json"}), e.adminCookie, nil); res.code != http.StatusForbidden {
			t.Fatalf("symlink to .haven should be forbidden: %d %s", res.code, res.body)
		}
	}

	// 指向根目录内部的目录链接可以正常列出和读取
	if filesTestSymlinkDir(filepath.Join(adminRoot, "docs"), filepath.Join(adminRoot, "inside-link")) {
		list := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/"}), e.adminCookie, nil)
		found := false
		for _, item := range list.decode(t)["entries"].([]any) {
			m := item.(map[string]any)
			if m["name"] == "inside-link" {
				found = true
				if m["isSymlink"] != true || m["linkExternal"] != false || m["linkTargetType"] != "dir" {
					t.Fatalf("internal link flags unexpected: %+v", m)
				}
			}
		}
		if !found {
			t.Fatal("inside-link missing in listing")
		}
		if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/inside-link/note.md"}), e.adminCookie, nil); res.code != http.StatusOK {
			t.Fatalf("internal link read failed: %d %s", res.code, res.body)
		}
	}

	// 成员根目录不能逃逸到 .haven/users
	if filesTestSymlinkDir(filepath.Join(e.dir, ".haven"), filepath.Join(e.paths.UserFilesRoot(e.memberID), "escape")) {
		if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/escape"}), e.memberCookie, nil); res.code != http.StatusForbidden {
			t.Fatalf("member symlink escape should be forbidden: %d %s", res.code, res.body)
		}
	}

	// 危险类型预览强制下载 / SVG 沙箱
	e.createFile(e.adminCookie, "/", "evil.html", "<script>alert(1)</script>")
	rawHTML := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/evil.html"}), e.adminCookie, nil)
	if rawHTML.code != http.StatusOK || !strings.HasPrefix(rawHTML.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("html raw should force attachment: %d %v", rawHTML.code, rawHTML.header)
	}
	e.createFile(e.adminCookie, "/", "vector.svg", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	rawSVG := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/vector.svg"}), e.adminCookie, nil)
	if rawSVG.code != http.StatusOK || !strings.HasPrefix(rawSVG.header.Get("Content-Disposition"), "inline") || rawSVG.header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("svg raw should be inline sandboxed: %d %v", rawSVG.code, rawSVG.header)
	}
}

func TestFilesStage3ListTreeSearchAndTasks(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createDir(e.adminCookie, "/", "list-dir")
	e.createFile(e.adminCookie, "/list-dir", "a.txt", "1")
	e.createFile(e.adminCookie, "/list-dir", "b.txt", "22")
	e.createFile(e.adminCookie, "/list-dir", ".secret", "333")
	e.createDir(e.adminCookie, "/list-dir", "sub")

	list := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/list-dir"}), e.adminCookie, nil).decode(t)
	if int(list["total"].(float64)) != 3 {
		t.Fatalf("visible total unexpected: %s", list)
	}
	counts := list["counts"].(map[string]any)
	if int(counts["dirs"].(float64)) != 1 || int(counts["files"].(float64)) != 2 {
		t.Fatalf("counts unexpected: %v", counts)
	}
	withHidden := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/list-dir", "showHidden": "1"}), e.adminCookie, nil).decode(t)
	if int(withHidden["total"].(float64)) != 4 {
		t.Fatalf("showHidden total unexpected: %s", withHidden)
	}
	// 排序与分页
	page1 := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{
		"path": "/list-dir", "sort": "size", "dir": "desc", "page": "1", "pageSize": "2",
	}), e.adminCookie, nil).decode(t)
	entries := page1["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("page size unexpected: %s", page1)
	}
	// dirs 始终优先，sub 是唯一目录；然后按大小倒序 .secret(3), b.txt(2) 但 showHidden 隐藏 .secret，所以 sub,a? wait a=1,b=2 => sub,b.txt,a.txt
	names := []string{}
	for _, item := range entries {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	if names[0] != "b.txt" || names[1] != "a.txt" {
		t.Fatalf("size sort unexpected: %v", names)
	}
	// cursor 名称分页
	firstPage := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{
		"path": "/list-dir", "pageSize": "2", "sort": "name", "dir": "asc",
	}), e.adminCookie, nil).decode(t)
	nextCursor, _ := firstPage["nextCursor"].(string)
	if nextCursor == "" {
		t.Fatalf("expected nextCursor: %s", firstPage)
	}
	secondPage := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{
		"path": "/list-dir", "pageSize": "2", "sort": "name", "dir": "asc", "cursor": nextCursor,
	}), e.adminCookie, nil).decode(t)
	if len(secondPage["entries"].([]any)) != 1 || secondPage["nextCursor"] != nil {
		t.Fatalf("cursor page unexpected: %s", secondPage)
	}
	// exists
	exists := e.jsonReq(http.MethodPost, "/api/files/exists", e.adminCookie, map[string]any{
		"path": "/list-dir", "names": []string{"a.txt", "nope.txt", "a.txt"},
	}).decode(t)
	arr := exists["existing"].([]any)
	if len(arr) != 1 || arr[0] != "a.txt" {
		t.Fatalf("exists unexpected: %s", exists)
	}
	// tree / complete
	tree := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/tree", map[string]string{"path": "/list-dir"}), e.adminCookie, nil)
	if tree.code != http.StatusOK {
		t.Fatalf("tree failed: %d %s", tree.code, tree.body)
	}
	treeArr := tree.decodeArray(t)
	if len(treeArr) != 1 || treeArr[0].(map[string]any)["name"] != "sub" {
		t.Fatalf("tree dirs unexpected: %s", tree.body)
	}
	treeFiles := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/tree", map[string]string{"path": "/list-dir", "includeFiles": "1", "limit": "2"}), e.adminCookie, nil).decode(t)
	if treeFiles["nextCursor"] == nil || len(treeFiles["items"].([]any)) != 2 {
		t.Fatalf("tree page unexpected: %s", treeFiles)
	}
	complete := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/complete", map[string]string{"path": "/list-d"}), e.adminCookie, nil).decode(t)
	if len(complete["items"].([]any)) != 1 {
		t.Fatalf("complete unexpected: %s", complete)
	}

	// 搜索快照：深层、不跳过隐藏目录、分页与重建
	searchDir := filepath.Join(e.dir, "search-tree")
	if err := os.MkdirAll(filepath.Join(searchDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(searchDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hit-top.txt", ".git/hit-git.txt", "sub/hit-sub.txt"} {
		if err := os.WriteFile(filepath.Join(searchDir, filepath.FromSlash(name)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scan := e.jsonReq(http.MethodPost, "/api/files/search/scan", e.adminCookie, map[string]any{"path": "/search-tree", "deep": true})
	var snapshotID string
	if scan.code == http.StatusAccepted {
		taskID := filesTestStartTask(t, scan)
		done := e.waitTask(e.adminCookie, taskID)
		if done["status"] != "done" {
			t.Fatalf("search scan task failed: %+v", done)
		}
		snapshotID, _ = done["result"].(map[string]any)["snapshotId"].(string)
	} else if scan.code == http.StatusOK {
		snapshotID, _ = scan.decode(t)["snapshot"].(map[string]any)["id"].(string)
	} else {
		t.Fatalf("scan unexpected: %d %s", scan.code, scan.body)
	}
	if snapshotID == "" {
		t.Fatalf("missing snapshot id: %s", scan.body)
	}
	pageResult := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/search/page", map[string]string{
		"snapshotId": snapshotID, "q": "hit", "limit": "2",
	}), e.adminCookie, nil)
	if pageResult.code != http.StatusOK {
		t.Fatalf("search page failed: %d %s", pageResult.code, pageResult.body)
	}
	pageBody := pageResult.decode(t)
	if int(pageBody["total"].(float64)) != 3 || pageBody["hasMore"] != true {
		t.Fatalf("search page unexpected: %s", pageResult.body)
	}
	// 隐藏目录里的文件需 showHidden 才出现（名称不以 . 开头，所以默认可见）
	hiddenPage := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/search/page", map[string]string{
		"snapshotId": snapshotID, "q": "hit", "showHidden": "0", "sort": "name", "dir": "asc",
	}), e.adminCookie, nil).decode(t)
	if int(hiddenPage["total"].(float64)) != 3 {
		t.Fatalf("deep search should include hidden dirs: %s", hiddenPage)
	}
	// 非深度搜索不包含子目录
	shallowScan := e.jsonReq(http.MethodPost, "/api/files/search/scan", e.adminCookie, map[string]any{"path": "/search-tree", "deep": false})
	shallowID := ""
	if shallowScan.code == http.StatusAccepted {
		done := e.waitTask(e.adminCookie, filesTestStartTask(t, shallowScan))
		shallowID, _ = done["result"].(map[string]any)["snapshotId"].(string)
	} else {
		shallowID, _ = shallowScan.decode(t)["snapshot"].(map[string]any)["id"].(string)
	}
	shallow := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/search/page", map[string]string{
		"snapshotId": shallowID, "q": "hit",
	}), e.adminCookie, nil).decode(t)
	if int(shallow["total"].(float64)) != 1 {
		t.Fatalf("shallow search unexpected: %s", shallow)
	}

	// copy/move 任务结果与同名冲突
	e.createDir(e.adminCookie, "/", "dest")
	copyRes := e.jsonReq(http.MethodPost, "/api/files/copy", e.adminCookie, map[string]any{
		"paths": []string{"/list-dir/a.txt"}, "to": "/dest", "conflict": "error",
	})
	copyDone := e.waitTask(e.adminCookie, filesTestStartTask(t, copyRes))
	if copyDone["status"] != "done" {
		t.Fatalf("copy task failed: %+v", copyDone)
	}
	result := copyDone["result"].(map[string]any)
	copied := result["copied"].([]any)
	if len(copied) != 1 || copied[0] != "/dest/a.txt" {
		t.Fatalf("copy result unexpected: %+v", result)
	}
	if int(copyDone["filesDone"].(float64)) < 1 {
		t.Fatalf("copy progress should report files: %+v", copyDone)
	}
	moveRes := e.jsonReq(http.MethodPost, "/api/files/move", e.adminCookie, map[string]any{
		"paths": []string{"/dest/a.txt"}, "to": "/list-dir", "conflict": "error",
	})
	moveDone := e.waitTask(e.adminCookie, filesTestStartTask(t, moveRes))
	if moveDone["status"] != "error" || !strings.Contains(moveDone["error"].(string), "同名") {
		t.Fatalf("move conflict task should error: %+v", moveDone)
	}
	// 覆盖与重命名
	e.createFile(e.adminCookie, "/", "same-src.txt", "new")
	e.createFile(e.adminCookie, "/", "same-dst.txt", "old")
	e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/same-dst.txt", "name": "same.txt"})
	// rename source too
	e.jsonReq(http.MethodPatch, "/api/files/rename", e.adminCookie, map[string]any{"path": "/same-src.txt", "name": "same-src2.txt"})
	renamedCopy := e.jsonReq(http.MethodPost, "/api/files/copy", e.adminCookie, map[string]any{
		"paths": []string{"/same-src2.txt"}, "to": "/", "conflict": "rename",
	})
	wait := e.waitTask(e.adminCookie, filesTestStartTask(t, renamedCopy))
	if wait["status"] != "done" {
		t.Fatalf("rename conflict copy failed: %+v", wait)
	}

	// 取消：直接构造会很快取消的上下文调用 copy，验证中途停止
	cancelDir := filepath.Join(e.dir, "cancel-src")
	if err := os.MkdirAll(cancelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if err := os.WriteFile(filepath.Join(cancelDir, fmt.Sprintf("f%02d.bin", i)), bytes.Repeat([]byte("x"), 4096), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.createDir(e.adminCookie, "/", "cancel-dest")
	counting := &filesTestCancelCtx{Context: context.Background(), after: 8}
	tctx := &taskRunContext{Context: counting}
	_, cancelErr := e.state.fileCopy(context.Background(), e.adminID, []string{"/cancel-src"}, "/cancel-dest", "error", tctx)
	if !errors.Is(cancelErr, errTaskCancelled) {
		t.Fatalf("copy cancellation should return task cancelled, got %v", cancelErr)
	}
}

func TestFilesStage3SearchSnapshotSortAndInvalidate(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createDir(e.adminCookie, "/", "search-sort")
	e.createFile(e.adminCookie, "/search-sort", "a-hit.txt", "1")
	e.createFile(e.adminCookie, "/search-sort", "b-hit.txt", "2222")

	scanSnapshot := func() string {
		t.Helper()
		scan := e.jsonReq(http.MethodPost, "/api/files/search/scan", e.adminCookie, map[string]any{"path": "/search-sort", "deep": true})
		if scan.code == http.StatusAccepted {
			done := e.waitTask(e.adminCookie, filesTestStartTask(t, scan))
			if done["status"] != "done" {
				t.Fatalf("search scan task failed: %+v", done)
			}
			snapshotID, _ := done["result"].(map[string]any)["snapshotId"].(string)
			if snapshotID == "" {
				t.Fatalf("missing snapshot id: %+v", done)
			}
			return snapshotID
		}
		if scan.code != http.StatusOK {
			t.Fatalf("scan unexpected: %d %s", scan.code, scan.body)
		}
		snapshotID, _ := scan.decode(t)["snapshot"].(map[string]any)["id"].(string)
		if snapshotID == "" {
			t.Fatalf("missing snapshot id: %s", scan.body)
		}
		return snapshotID
	}

	snapshotID := scanSnapshot()
	page := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/search/page", map[string]string{
		"snapshotId": snapshotID, "q": "hit", "sort": "size", "dir": "desc",
	}), e.adminCookie, nil)
	if page.code != http.StatusOK {
		t.Fatalf("search page failed: %d %s", page.code, page.body)
	}
	body := page.decode(t)
	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("search sort items unexpected: %s", page.body)
	}
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	if first["name"] != "b-hit.txt" || second["name"] != "a-hit.txt" {
		t.Fatalf("search size sort unexpected: %s", page.body)
	}
	if int(first["size"].(float64)) != 4 || int(second["size"].(float64)) != 1 {
		t.Fatalf("search size metadata unexpected: %s", page.body)
	}

	// 目录结构变化后，再次扫描应使旧快照失效并看到新文件
	e.createFile(e.adminCookie, "/search-sort", "c-hit.txt", "333")
	newSnapshotID := scanSnapshot()
	if newSnapshotID == snapshotID {
		t.Fatalf("snapshot should be rebuilt after directory change")
	}
	next := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/search/page", map[string]string{
		"snapshotId": newSnapshotID, "q": "hit", "sort": "name", "dir": "asc",
	}), e.adminCookie, nil).decode(t)
	if int(next["total"].(float64)) != 3 {
		t.Fatalf("rebuilt search snapshot unexpected: %s", next)
	}
}

type filesTestCancelCtx struct {
	context.Context
	mu    sync.Mutex
	calls int
	after int
}

func (c *filesTestCancelCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls >= c.after {
		return context.Canceled
	}
	return nil
}

func TestFilesStage3TrashExtrasAndPermissions(t *testing.T) {
	e := filesTestNewEnv(t)
	adminRoot := e.dir
	e.createDir(e.adminCookie, "/", "t1")
	e.createDir(e.adminCookie, "/", "t2")
	e.createFile(e.adminCookie, "/t1", "same.txt", "t1")
	e.createFile(e.adminCookie, "/t2", "same.txt", "t2")

	trashRes := e.jsonReq(http.MethodPost, "/api/files/trash", e.adminCookie, map[string]any{
		"paths": []string{"/t1/same.txt", "/t2/same.txt"},
	})
	trashDone := e.waitTask(e.adminCookie, filesTestStartTask(t, trashRes))
	if trashDone["status"] != "done" {
		t.Fatalf("trash task failed: %+v", trashDone)
	}
	trashRoot := filepath.Join(e.paths.TrashFilesDir, e.adminID)
	if _, err := os.Stat(filepath.Join(trashRoot, "same.txt")); err != nil {
		t.Fatalf("trash file missing under TrashFilesDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(trashRoot, "same (2).txt")); err != nil {
		t.Fatalf("second trashed file should be renamed: %v", err)
	}
	count := e.jsonReq(http.MethodGet, "/api/files/trash/count", e.adminCookie, nil).decode(t)
	if int(count["total"].(float64)) != 2 {
		t.Fatalf("trash count unexpected: %s", count)
	}
	list := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/trash", map[string]string{"pageSize": "50"}), e.adminCookie, nil).decode(t)
	items := list["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("trash list unexpected: %s", list)
	}
	var firstID, secondID string
	for _, item := range items {
		m := item.(map[string]any)
		if m["originalPath"] == "/t1/same.txt" {
			firstID = m["id"].(string)
		}
		if m["originalPath"] == "/t2/same.txt" {
			secondID = m["id"].(string)
		}
	}
	if firstID == "" || secondID == "" {
		t.Fatalf("trash items missing originalPath: %s", list)
	}

	// 恢复：冲突 error / rename / overwrite
	restored := e.jsonReq(http.MethodPost, "/api/files/trash/restore", e.adminCookie, map[string]any{"id": firstID})
	if restored.code != http.StatusOK || restored.decode(t)["path"] != "/t1/same.txt" {
		t.Fatalf("restore failed: %d %s", restored.code, restored.body)
	}
	// 在另一份原路径制造同名冲突
	e.createFile(e.adminCookie, "/t2", "same.txt", "existing")
	restoreConflict := e.jsonReq(http.MethodPost, "/api/files/trash/restore", e.adminCookie, map[string]any{"id": secondID, "conflict": "error"})
	if restoreConflict.code != http.StatusConflict {
		t.Fatalf("restore conflict should be 409: %d %s", restoreConflict.code, restoreConflict.body)
	}
	restoreRename := e.jsonReq(http.MethodPost, "/api/files/trash/restore", e.adminCookie, map[string]any{"id": secondID, "conflict": "rename"})
	if restoreRename.code != http.StatusOK || restoreRename.decode(t)["path"] != "/t2/same (2).txt" {
		t.Fatalf("restore rename unexpected: %d %s", restoreRename.code, restoreRename.body)
	}

	// 批量恢复、批量彻底删除、清空回收站
	e.createFile(e.adminCookie, "/", "p1.txt", "p1")
	e.createFile(e.adminCookie, "/", "p2.txt", "p2")
	for _, p := range []string{"/p1.txt", "/p2.txt"} {
		done := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/trash", e.adminCookie, map[string]any{"paths": []string{p}})))
		if done["status"] != "done" {
			t.Fatalf("trash %s failed: %+v", p, done)
		}
	}
	trashList := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/trash", map[string]string{"pageSize": "50"}), e.adminCookie, nil).decode(t)
	var purgeIDs []string
	for _, item := range trashList["items"].([]any) {
		m := item.(map[string]any)
		if strings.HasPrefix(m["name"].(string), "p") {
			purgeIDs = append(purgeIDs, m["id"].(string))
		}
	}
	if len(purgeIDs) != 2 {
		t.Fatalf("expected two p items: %s", trashList)
	}
	purgeDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/trash/purge", e.adminCookie, map[string]any{"ids": purgeIDs})))
	if purgeDone["status"] != "done" {
		t.Fatalf("purge batch failed: %+v", purgeDone)
	}
	// 单条彻底删除
	e.createFile(e.adminCookie, "/", "single.txt", "s")
	e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/trash", e.adminCookie, map[string]any{"paths": []string{"/single.txt"}})))
	trashList = e.jsonReq(http.MethodGet, filesTestQuery("/api/files/trash", map[string]string{"pageSize": "50"}), e.adminCookie, nil).decode(t)
	var singleID string
	for _, item := range trashList["items"].([]any) {
		m := item.(map[string]any)
		if m["name"] == "single.txt" {
			singleID = m["id"].(string)
		}
	}
	if res := e.jsonReq(http.MethodDelete, "/api/files/trash/"+singleID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("purge single failed: %d %s", res.code, res.body)
	}
	// 清空回收站（含恢复）
	emptyDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodDelete, "/api/files/trash", e.adminCookie, nil)))
	if emptyDone["status"] != "done" {
		t.Fatalf("empty trash failed: %+v", emptyDone)
	}
	if count := e.jsonReq(http.MethodGet, "/api/files/trash/count", e.adminCookie, nil).decode(t); int(count["total"].(float64)) != 0 {
		t.Fatalf("trash should be empty: %s", count)
	}

	// 直接删除任务：进度、字节、失败数
	delDir := filepath.Join(adminRoot, "deep-delete")
	if err := os.MkdirAll(filepath.Join(delDir, "sub", "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ rel, data string }{
		{"a.txt", "aaaa"}, {"sub/b.txt", "bbbbbb"}, {"sub/deeper/c.txt", "cc"},
	} {
		if err := os.WriteFile(filepath.Join(delDir, filepath.FromSlash(item.rel)), []byte(item.data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	delDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodDelete, "/api/files", e.adminCookie, map[string]any{"paths": []string{"/deep-delete"}})))
	if delDone["status"] != "done" {
		t.Fatalf("delete task failed: %+v", delDone)
	}
	result := delDone["result"].(map[string]any)
	if int(result["files"].(float64)) != 3 || int(result["bytes"].(float64)) != 12 || int(result["failed"].(float64)) != 0 {
		t.Fatalf("delete result unexpected: %+v", result)
	}
	if int(delDone["filesTotal"].(float64)) != 3 || int(delDone["bytesTotal"].(float64)) != 12 || int(delDone["filesDone"].(float64)) != 3 {
		t.Fatalf("delete progress unexpected: %+v", delDone)
	}
	if _, err := os.Stat(delDir); !os.IsNotExist(err) {
		t.Fatalf("deep-delete should be gone: %v", err)
	}

	// 禁用目录整体拒绝且不拖走前面条目
	reservedDir := filepath.Join(adminRoot, "keep-before")
	if err := os.MkdirAll(reservedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reservedDir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	badDelete := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodDelete, "/api/files", e.adminCookie, map[string]any{
		"paths": []string{"/keep-before", "/.haven"},
	})))
	if badDelete["status"] != "error" || badDelete["error"] == "" {
		t.Fatalf("delete reserved should fail task: %+v", badDelete)
	}
	if _, err := os.Stat(filepath.Join(reservedDir, "a.txt")); err != nil {
		t.Fatalf("valid entry should remain when batch rejected: %v", err)
	}

	// 收藏 / 历史 / 草稿 / 历史版本
	e.jsonReq(http.MethodPost, "/api/files/favorites", e.adminCookie, map[string]any{"path": "/keep-before"})
	favs := e.jsonReq(http.MethodGet, "/api/files/favorites", e.adminCookie, nil).decode(t)
	if len(favs["items"].([]any)) != 1 {
		t.Fatalf("favorites unexpected: %s", favs)
	}
	toggle := e.jsonReq(http.MethodPost, "/api/files/favorites", e.adminCookie, map[string]any{"path": "/keep-before"}).decode(t)
	if toggle["favorited"] != false {
		t.Fatalf("favorite toggle off unexpected: %s", toggle)
	}
	e.jsonReq(http.MethodPost, "/api/files/favorites", e.adminCookie, map[string]any{"path": "/keep-before"})
	// 失效收藏也可批量删
	favs = e.jsonReq(http.MethodGet, "/api/files/favorites", e.adminCookie, nil).decode(t)
	favID := favs["items"].([]any)[0].(map[string]any)["id"].(string)
	if res := e.jsonReq(http.MethodPost, "/api/files/favorites/batch/delete", e.adminCookie, map[string]any{"ids": []string{favID}}); res.code != http.StatusOK || int(res.decode(t)["removed"].(float64)) != 1 {
		t.Fatalf("favorite batch delete failed: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/files/favorites/batch/delete", e.adminCookie, map[string]any{"ids": []string{}}); res.code != http.StatusBadRequest {
		t.Fatalf("empty favorite ids should be 400: %d", res.code)
	}
	e.jsonReq(http.MethodPost, "/api/files/history", e.adminCookie, map[string]any{"path": "/keep-before"})
	e.jsonReq(http.MethodPost, "/api/files/history", e.adminCookie, map[string]any{"path": "/keep-before"})
	history := e.jsonReq(http.MethodGet, "/api/files/history", e.adminCookie, nil).decode(t)
	if len(history["items"].([]any)) != 1 {
		t.Fatalf("history should dedupe: %s", history)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/files/history", e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("clear history failed: %d", res.code)
	}
	if len(e.jsonReq(http.MethodGet, "/api/files/history", e.adminCookie, nil).decode(t)["items"].([]any)) != 0 {
		t.Fatal("history should be empty")
	}

	e.createFile(e.adminCookie, "/", "draft.txt", "v1")
	e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{"path": "/draft.txt", "content": "v2"})
	revisions := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/revisions", map[string]string{"path": "/draft.txt"}), e.adminCookie, nil).decode(t)
	revItems := revisions["items"].([]any)
	if len(revItems) == 0 {
		t.Fatalf("expected revision after writeText: %s", revisions)
	}
	revID := revItems[0].(map[string]any)["id"].(string)
	revDetail := e.jsonReq(http.MethodGet, "/api/files/revisions/"+revID, e.adminCookie, nil)
	if revDetail.code != http.StatusOK || revDetail.decode(t)["content"] != "v1" {
		t.Fatalf("revision detail unexpected: %d %s", revDetail.code, revDetail.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/files/revisions/not-ulid", e.adminCookie, nil); res.code != http.StatusBadRequest {
		t.Fatalf("invalid revision id should be 400: %d", res.code)
	}
	// 草稿
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{"path": "/draft.txt", "content": "unsaved"}); res.code != http.StatusOK {
		t.Fatalf("save draft failed: %d %s", res.code, res.body)
	}
	draft := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/draft", map[string]string{"path": "/draft.txt"}), e.adminCookie, nil).decode(t)
	if draft["content"] != "unsaved" {
		t.Fatalf("draft unexpected: %s", draft)
	}
	if res := e.jsonReq(http.MethodDelete, filesTestQuery("/api/files/draft", map[string]string{"path": "/draft.txt"}), e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete draft failed: %d", res.code)
	}
	if draftNull := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/draft", map[string]string{"path": "/draft.txt"}), e.adminCookie, nil); string(bytes.TrimSpace(draftNull.body)) != "null" {
		t.Fatalf("draft should be null: %s", draftNull.body)
	}
	clearRevs := e.jsonReq(http.MethodDelete, filesTestQuery("/api/files/revisions", map[string]string{"path": "/draft.txt"}), e.adminCookie, nil)
	if clearRevs.code != http.StatusOK || int(clearRevs.decode(t)["removed"].(float64)) == 0 {
		t.Fatalf("clear revisions failed: %d %s", clearRevs.code, clearRevs.body)
	}
	// 孤儿历史清理
	e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{"path": "/draft.txt", "content": "v3"})
	if err := os.Remove(filepath.Join(adminRoot, "draft.txt")); err != nil {
		t.Fatal(err)
	}
	cleanup := e.jsonReq(http.MethodPost, "/api/files/revisions/cleanup", e.adminCookie, nil)
	if cleanup.code != http.StatusOK || int(cleanup.decode(t)["removed"].(float64)) < 1 {
		t.Fatalf("cleanup orphans failed: %d %s", cleanup.code, cleanup.body)
	}

	// 权限 / 属主：成员 403
	if res := e.jsonReq(http.MethodPost, "/api/files/mode", e.memberCookie, map[string]any{"paths": []string{"/"}, "mode": "777"}); res.code != http.StatusForbidden {
		t.Fatalf("member mode should be 403: %d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/files/chown", e.memberCookie, map[string]any{"paths": []string{"/"}, "uid": 0, "gid": 0}); res.code != http.StatusForbidden {
		t.Fatalf("member chown should be 403: %d %s", res.code, res.body)
	}
	e.createFile(e.adminCookie, "/", "perm.txt", "p")
	modeDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/mode", e.adminCookie, map[string]any{"paths": []string{"/perm.txt"}, "mode": "444"})))
	if modeDone["status"] != "done" {
		t.Fatalf("mode task failed: %+v", modeDone)
	}
	if runtime.GOOS != "windows" {
		stat := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/stat", map[string]string{"path": "/perm.txt"}), e.adminCookie, nil).decode(t)
		if stat["mode"] != "444" || stat["modeText"] != "r--r--r--" {
			t.Fatalf("mode stat unexpected: %s", stat)
		}
	}
	e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/mode", e.adminCookie, map[string]any{"paths": []string{"/perm.txt"}, "mode": "644"})))
	chownDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/chown", e.adminCookie, map[string]any{"paths": []string{"/perm.txt"}, "uid": 0, "gid": 0})))
	if chownDone["status"] != "done" && chownDone["status"] != "error" {
		t.Fatalf("chown task unexpected: %+v", chownDone)
	}
}

func TestFilesStage3ZipUnzipAndLimits(t *testing.T) {
	e := filesTestNewEnv(t)
	adminRoot := e.dir
	e.createDir(e.adminCookie, "/", "zipdir")
	e.createFile(e.adminCookie, "/zipdir", "inner.txt", "zipped content")

	zipRes := e.jsonReq(http.MethodPost, "/api/files/zip", e.adminCookie, map[string]any{
		"paths": []string{"/zipdir"}, "dest": "/", "name": "pack.zip",
	})
	zipDone := e.waitTask(e.adminCookie, filesTestStartTask(t, zipRes))
	if zipDone["status"] != "done" {
		t.Fatalf("zip task failed: %+v", zipDone)
	}
	if zipDone["result"].(map[string]any)["path"] != "/pack.zip" {
		t.Fatalf("zip result unexpected: %+v", zipDone)
	}
	// 同名压缩包自动编号
	zipAgainDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/zip", e.adminCookie, map[string]any{
		"paths": []string{"/zipdir"}, "dest": "/", "name": "pack.zip",
	})))
	if zipAgainDone["status"] != "done" || zipAgainDone["result"].(map[string]any)["path"] != "/pack (2).zip" {
		t.Fatalf("zip duplicate name unexpected: %+v", zipAgainDone)
	}
	unzipRes := e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/pack.zip"})
	unzipDone := e.waitTask(e.adminCookie, filesTestStartTask(t, unzipRes))
	if unzipDone["status"] != "done" {
		t.Fatalf("unzip task failed: %+v", unzipDone)
	}
	if unzipDone["result"].(map[string]any)["path"] != "/pack" {
		t.Fatalf("unzip result unexpected: %+v", unzipDone)
	}
	inner := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/pack/zipdir/inner.txt"}), e.adminCookie, nil)
	if inner.code != http.StatusOK || inner.decode(t)["content"] != "zipped content" {
		t.Fatalf("unzipped inner content mismatch: %d %s", inner.code, inner.body)
	}
	// 目标已存在 -> 默认重名文件夹
	again := e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/pack.zip"})
	againDone := e.waitTask(e.adminCookie, filesTestStartTask(t, again))
	if againDone["status"] != "done" || againDone["result"].(map[string]any)["path"] != "/pack (2)" {
		t.Fatalf("unzip duplicate folder unexpected: %+v", againDone)
	}
	// 显式目标已存在 -> 自动编号
	existingDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/pack.zip", "dest": "/pack"})))
	if existingDone["status"] != "done" || existingDone["result"].(map[string]any)["path"] != "/pack (3)" {
		t.Fatalf("unzip existing dest should auto rename: %+v", existingDone)
	}

	// 恶意 zip：路径穿越 / 绝对路径 / 系统保留目录 / 特殊文件
	badZips := []struct {
		name   string
		entry  string
		mode   os.FileMode
		expect string
	}{
		{"trav", "../evil.txt", 0o644, "路径穿越"},
		{"abs", "/abs-evil.txt", 0o644, "非法路径"},
		{"reserved", ".haven/pwn.txt", 0o644, "保留目录"},
		{"fifo", "fifo-entry", os.ModeNamedPipe | 0o644, "不支持的文件类型"},
	}
	for _, item := range badZips {
		zipName := item.name + ".zip"
		filesTestWriteZip(t, filepath.Join(adminRoot, zipName), func(zw *zip.Writer) {
			fh := &zip.FileHeader{Name: item.entry, Method: zip.Store}
			fh.SetMode(item.mode)
			w, err := zw.CreateHeader(fh)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte("bad"))
		})
		res := e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/" + zipName})
		done := e.waitTask(e.adminCookie, filesTestStartTask(t, res))
		if done["status"] != "error" || !strings.Contains(done["error"].(string), item.expect) {
			t.Fatalf("zip %s should fail with %q: %+v", item.name, item.expect, done)
		}
	}
	if _, err := os.Stat(filepath.Join(adminRoot, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("path traversal created file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, ".haven", "pwn.txt")); !os.IsNotExist(err) {
		t.Fatalf("reserved path created file: %v", err)
	}

	// zip 炸弹：条目数上限
	countZip := filepath.Join(adminRoot, "count-bomb.zip")
	filesTestWriteZip(t, countZip, func(zw *zip.Writer) {
		for i := 0; i < fileMaxUnzipFiles+1; i++ {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("f%d", i), Method: zip.Store}); err != nil {
				t.Fatal(err)
			}
		}
	})
	countDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/count-bomb.zip"})))
	if countDone["status"] != "error" || !strings.Contains(countDone["error"].(string), "数量超过上限") {
		t.Fatalf("zip count bomb should be rejected: %+v", countDone)
	}
	// zip 炸弹：压缩比上限
	ratioZip := filepath.Join(adminRoot, "ratio-bomb.zip")
	filesTestWriteZip(t, ratioZip, func(zw *zip.Writer) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "zeros.bin", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(w, io.LimitReader(filesTestZeroReader{}, 48*1024*1024))
	})
	ratioDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/ratio-bomb.zip"})))
	if ratioDone["status"] != "error" || !strings.Contains(ratioDone["error"].(string), "压缩比") {
		t.Fatalf("zip ratio bomb should be rejected: %+v", ratioDone)
	}

	// 符号链接条目：按普通文件写出其目标路径文本（不创建真实链接）
	filesTestWriteZip(t, filepath.Join(adminRoot, "link.zip"), func(zw *zip.Writer) {
		fh := &zip.FileHeader{Name: "deep-link", Method: zip.Store}
		fh.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("target.txt"))
	})
	linkDone := e.waitTask(e.adminCookie, filesTestStartTask(t, e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/link.zip"})))
	if linkDone["status"] != "done" {
		t.Fatalf("symlink-entry unzip should succeed: %+v", linkDone)
	}
	if info, err := os.Lstat(filepath.Join(adminRoot, "link", "deep-link")); err != nil || fileInfoIsSymlink(info) {
		t.Fatalf("symlink entry should be extracted as regular file: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(adminRoot, "link", "deep-link")); err != nil || string(got) != "target.txt" {
		t.Fatalf("symlink entry content=%q err=%v", got, err)
	}

	// 真实软链接打包再解压：解压为普通文件并写出链接目标路径文本
	targetFile := filepath.Join(adminRoot, "real-target.txt")
	if err := os.WriteFile(targetFile, []byte("real target content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if filesTestSymlinkFile("real-target.txt", filepath.Join(adminRoot, "soft-link.txt")) {
		z := e.jsonReq(http.MethodPost, "/api/files/zip", e.adminCookie, map[string]any{
			"paths": []string{"/soft-link.txt"}, "dest": "/", "name": "soft-pack",
		})
		zd := e.waitTask(e.adminCookie, filesTestStartTask(t, z))
		if zd["status"] != "done" || zd["result"].(map[string]any)["path"] != "/soft-pack.zip" {
			t.Fatalf("zip symlink failed: %+v", zd)
		}
		uz := e.jsonReq(http.MethodPost, "/api/files/unzip", e.adminCookie, map[string]any{"path": "/soft-pack.zip"})
		uzd := e.waitTask(e.adminCookie, filesTestStartTask(t, uz))
		if uzd["status"] != "done" {
			t.Fatalf("unzip symlink pack should succeed: %+v", uzd)
		}
		if got, err := os.ReadFile(filepath.Join(adminRoot, "soft-pack", "soft-link.txt")); err != nil || string(got) != "real-target.txt" {
			t.Fatalf("unzipped symlink target content=%q err=%v", got, err)
		}
	}
}

type filesTestZeroReader struct{}

func (filesTestZeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestFilesStage3OfflineDownloadTimeoutCoversBody(t *testing.T) {
	e := filesTestNewEnv(t)
	if _, err := e.store.Update(func(c *config.FileConfig) error {
		c.Files.OfflineDownloadTimeoutSeconds = 5
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(15 * time.Second):
		}
	}))
	defer server.Close()

	offline := e.jsonReq(http.MethodPost, "/api/files/offline", e.adminCookie, map[string]any{
		"url": server.URL + "/slow.bin", "path": "/", "name": "slow.bin",
	})
	taskID := filesTestStartTask(t, offline)

	start := time.Now()
	var done map[string]any
	for {
		res := e.jsonReq(http.MethodGet, "/api/tasks/"+taskID, e.adminCookie, nil)
		if res.code == http.StatusOK {
			done = res.decode(t)
			status, _ := done["status"].(string)
			if status != "queued" && status != "running" {
				break
			}
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("offline slow body did not time out within 10s: %+v", done)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if done["status"] != "error" {
		t.Fatalf("offline slow body should fail: %+v", done)
	}
	if errText, _ := done["error"].(string); !strings.Contains(errText, "请求超时") {
		t.Fatalf("offline timeout error unexpected: %+v", done)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "slow.bin")); !os.IsNotExist(err) {
		t.Fatalf("timed out offline download should not leave target file: %v", err)
	}
	tempFiles, err := filepath.Glob(filepath.Join(e.paths.UploadsDir, e.adminID, "file-offline-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tempFiles) != 0 {
		t.Fatalf("timed out offline download left temp files: %v", tempFiles)
	}
}

func TestFilesStage3OfflineServeThumbAndUpload(t *testing.T) {
	e := filesTestNewEnv(t)
	adminRoot := e.dir

	// 离线下载（超级管理员允许本地 httptest）
	payload := []byte("offline downloaded content")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/named":
			w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''%E4%B8%AD%E6%96%87.txt`)
			_, _ = w.Write(payload)
		case "/redirect":
			http.Redirect(w, r, "/file.bin", http.StatusFound)
		default:
			_, _ = w.Write(payload)
		}
	}))
	defer server.Close()
	offline := e.jsonReq(http.MethodPost, "/api/files/offline", e.adminCookie, map[string]any{
		"url": server.URL + "/file.bin", "path": "/", "name": "online.bin",
	})
	offlineDone := e.waitTask(e.adminCookie, filesTestStartTask(t, offline))
	if offlineDone["status"] != "done" {
		t.Fatalf("offline download failed: %+v", offlineDone)
	}
	offlineRes := offlineDone["result"].(map[string]any)
	if offlineRes["path"] != "/online.bin" || int(offlineRes["size"].(float64)) != len(payload) {
		t.Fatalf("offline result unexpected: %+v", offlineRes)
	}
	// 从 Content-Disposition filename* 取名 + 重定向
	named := e.jsonReq(http.MethodPost, "/api/files/offline", e.adminCookie, map[string]any{
		"url": server.URL + "/redirect", "path": "/",
	})
	namedDone := e.waitTask(e.adminCookie, filesTestStartTask(t, named))
	if namedDone["status"] != "done" {
		t.Fatalf("offline redirect failed: %+v", namedDone)
	}
	if _, err := os.Stat(filepath.Join(adminRoot, "file.bin")); err != nil {
		t.Fatalf("offline fallback filename missing: %v", err)
	}
	// 成员禁止访问内网
	memberOffline := e.jsonReq(http.MethodPost, "/api/files/offline", e.memberCookie, map[string]any{
		"url": server.URL + "/file.bin", "path": "/",
	})
	memberDone := e.waitTask(e.memberCookie, filesTestStartTask(t, memberOffline))
	if memberDone["status"] != "error" {
		t.Fatalf("member offline private should fail: %+v", memberDone)
	}

	// 下载 / 预览 Range、ETag、Content-Disposition
	e.createFile(e.adminCookie, "/", "range.bin", "0123456789abcdef")
	download := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/download", map[string]string{"path": "/range.bin"}), e.adminCookie, nil)
	if download.code != http.StatusOK || string(download.body) != "0123456789abcdef" {
		t.Fatalf("download failed: %d %s", download.code, download.body)
	}
	if !strings.HasPrefix(download.header.Get("Content-Disposition"), "attachment") || download.header.Get("ETag") == "" {
		t.Fatalf("download headers unexpected: %v", download.header)
	}
	etag := download.header.Get("ETag")
	notModified := e.do(http.MethodGet, filesTestQuery("/api/files/download", map[string]string{"path": "/range.bin"}), e.adminCookie, nil, nil, map[string]string{"If-None-Match": etag})
	if notModified.code != http.StatusNotModified {
		t.Fatalf("If-None-Match should yield 304: %d", notModified.code)
	}
	rangeRes := e.do(http.MethodGet, filesTestQuery("/api/files/download", map[string]string{"path": "/range.bin"}), e.adminCookie, nil, nil, map[string]string{"Range": "bytes=0-3"})
	if rangeRes.code != http.StatusPartialContent || string(rangeRes.body) != "0123" || rangeRes.header.Get("Content-Range") != "bytes 0-3/16" {
		t.Fatalf("range download unexpected: %d %s headers=%v", rangeRes.code, rangeRes.body, rangeRes.header)
	}
	head := e.do(http.MethodHead, filesTestQuery("/api/files/raw", map[string]string{"path": "/range.bin"}), e.adminCookie, nil, nil, nil)
	if head.code != http.StatusOK || len(head.body) != 0 || head.header.Get("Content-Length") != "16" {
		t.Fatalf("HEAD raw unexpected: %d len=%d headers=%v", head.code, len(head.body), head.header)
	}
	// 中文文件名的 filename*
	e.createFile(e.adminCookie, "/", "中文.txt", "hello")
	rawCN := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/中文.txt"}), e.adminCookie, nil)
	if !strings.Contains(rawCN.header.Get("Content-Disposition"), "filename*=UTF-8''%E4%B8%AD%E6%96%87.txt") {
		t.Fatalf("utf8 filename disposition unexpected: %v", rawCN.header)
	}
	rawDownload := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/中文.txt", "download": "1"}), e.adminCookie, nil)
	if !strings.HasPrefix(rawDownload.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("raw download=1 should be attachment: %v", rawDownload.header)
	}

	// 流式大文件 Range（不整体缓冲）
	largePath := filepath.Join(adminRoot, "large.bin")
	largeBytes := bytes.Repeat([]byte("abcdefgh"), 1024*1024) // 8MB
	if err := os.WriteFile(largePath, largeBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	largeRange := e.do(http.MethodGet, filesTestQuery("/api/files/raw", map[string]string{"path": "/large.bin"}), e.adminCookie, nil, nil, map[string]string{"Range": "bytes=1048576-1048591"})
	if largeRange.code != http.StatusPartialContent || string(largeRange.body) != "abcdefghabcdefgh" {
		t.Fatalf("large range unexpected: %d len=%d", largeRange.code, len(largeRange.body))
	}
	largeHead := e.do(http.MethodHead, filesTestQuery("/api/files/raw", map[string]string{"path": "/large.bin"}), e.adminCookie, nil, nil, nil)
	if largeHead.code != http.StatusOK || largeHead.header.Get("Content-Length") != fmt.Sprintf("%d", len(largeBytes)) {
		t.Fatalf("large HEAD length unexpected: %d %s", largeHead.code, largeHead.header.Get("Content-Length"))
	}

	// 缩略图：透明 PNG -> PNG，不透明 PNG/JPEG -> JPEG；缩略图失败时回退原图
	pngAlpha := filesTestPNG(t, 16, 16, true)
	pngOpaque := filesTestPNG(t, 16, 16, false)
	jpegBytes := filesTestJPEG(t, 16, 12)
	if err := os.WriteFile(filepath.Join(adminRoot, "alpha.png"), pngAlpha, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adminRoot, "opaque.png"), pngOpaque, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adminRoot, "photo.jpg"), jpegBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	alphaThumb := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/alpha.png"}), e.adminCookie, nil)
	if alphaThumb.code != http.StatusOK || !strings.Contains(alphaThumb.header.Get("Content-Type"), "image/png") {
		t.Fatalf("alpha thumb unexpected: %d ct=%s body=%s", alphaThumb.code, alphaThumb.header.Get("Content-Type"), alphaThumb.body)
	}
	if alphaThumb.header.Get("Cache-Control") != "private, max-age=31536000, immutable" || alphaThumb.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("thumb cache headers unexpected: %v", alphaThumb.header)
	}
	opaqueThumb := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/opaque.png"}), e.adminCookie, nil)
	if opaqueThumb.code != http.StatusOK || !strings.Contains(opaqueThumb.header.Get("Content-Type"), "image/jpeg") {
		t.Fatalf("opaque thumb should be jpeg: %d ct=%s", opaqueThumb.code, opaqueThumb.header.Get("Content-Type"))
	}
	jpegThumb := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/photo.jpg"}), e.adminCookie, nil)
	if jpegThumb.code != http.StatusOK || !strings.Contains(jpegThumb.header.Get("Content-Type"), "image/jpeg") {
		t.Fatalf("jpeg thumb unexpected: %d ct=%s", jpegThumb.code, jpegThumb.header.Get("Content-Type"))
	}
	tall := filesTestPNG(t, 1, 100, false)
	if err := os.WriteFile(filepath.Join(adminRoot, "tall.png"), tall, 0o644); err != nil {
		t.Fatal(err)
	}
	tallRes := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/tall.png"}), e.adminCookie, nil)
	if tallRes.code != http.StatusOK || !strings.Contains(tallRes.header.Get("Content-Type"), "image/png") || string(tallRes.body) != string(tall) {
		t.Fatalf("tall thumb should fallback to original png: %d ct=%s", tallRes.code, tallRes.header.Get("Content-Type"))
	}
	svgData := []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	if err := os.WriteFile(filepath.Join(adminRoot, "bad.svg"), svgData, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/bad.svg"}), e.adminCookie, nil); res.code != http.StatusOK || !strings.Contains(res.header.Get("Content-Type"), "image/svg+xml") || res.header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("svg thumb should fallback to original svg: %d ct=%s csp=%s", res.code, res.header.Get("Content-Type"), res.header.Get("Content-Security-Policy"))
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/thumb", map[string]string{"path": "/中文.txt"}), e.adminCookie, nil); res.code != http.StatusBadRequest || !strings.Contains(res.body2String(), "不是图片文件") {
		t.Fatalf("non-image thumb should be 400: %d %s", res.code, res.body)
	}

	// 上传落盘后的读取路径（直接写文件模拟 upload 落位）
	uploadPath := filepath.Join(adminRoot, "uploaded-by-upload.txt")
	if err := os.WriteFile(uploadPath, []byte("upload adjacent"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": "/uploaded-by-upload.txt"}), e.adminCookie, nil); res.code != http.StatusOK || res.decode(t)["content"] != "upload adjacent" {
		t.Fatalf("uploaded file read failed: %d %s", res.code, res.body)
	}
}

func (r *filesTestResp) body2String() string { return string(r.body) }

func TestFilesArtifactsHiddenCleanedAndChangeEvent(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createDir(e.adminCookie, "/", "work")
	old := time.Now().Add(-time.Hour)
	artifacts := []string{
		".haven-write-x.tmp",
		".haven-ow-y",
		".file-zip-z.tmp",
		".file-offline-a.tmp",
		".file-up-b.tmp",
		".file-copy-c.tmp",
	}
	for _, name := range artifacts {
		p := filepath.Join(e.dir, "work", name)
		if err := os.WriteFile(p, []byte("artifact"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	list := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/list", map[string]string{"path": "/work", "showHidden": "1"}), e.adminCookie, nil)
	if list.code != http.StatusOK {
		t.Fatalf("list /work failed: %d %s", list.code, list.body)
	}
	for _, item := range list.decode(t)["entries"].([]any) {
		name, _ := item.(map[string]any)["name"].(string)
		if fileIsHiddenArtifactName(name) {
			t.Fatalf("artifact %q leaked into listing", name)
		}
	}

	fresh := e.createFile(e.adminCookie, "/work", "fresh.txt", "hi")
	if fresh["path"] != "/work/fresh.txt" {
		t.Fatalf("unexpected fresh path: %+v", fresh)
	}
	var changed map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && changed == nil {
		e.pushMu.Lock()
		for _, push := range e.pushes {
			if push.Topic != "files" {
				continue
			}
			data, ok := push.Data.(map[string]any)
			if !ok || data["type"] != "files-changed" {
				continue
			}
			paths, _ := data["paths"].([]string)
			for _, p := range paths {
				if p == "/work/fresh.txt" {
					changed = data
					break
				}
			}
			if changed != nil {
				break
			}
		}
		e.pushMu.Unlock()
		if changed == nil {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if changed == nil {
		t.Fatal("missing files-changed push for created file")
	}
	dirs, _ := changed["dirs"].([]string)
	foundDir := false
	for _, d := range dirs {
		if d == "/work" {
			foundDir = true
		}
	}
	if !foundDir {
		t.Fatalf("files-changed dirs missing /work: %+v", changed)
	}

	if removed := e.state.fileCleanupUserArtifacts(context.Background(), e.adminID); removed != len(artifacts) {
		t.Fatalf("cleanup removed=%d want %d", removed, len(artifacts))
	}
	for _, name := range artifacts {
		if _, err := os.Lstat(filepath.Join(e.dir, "work", name)); !os.IsNotExist(err) {
			t.Fatalf("artifact %q not cleaned: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.dir, "work", "fresh.txt")); err != nil {
		t.Fatalf("cleanup removed normal file: %v", err)
	}
}
