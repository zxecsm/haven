package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

type uploadTestEnv struct {
	t            *testing.T
	dir          string
	paths        config.Paths
	store        *config.Store
	db           *db.DB
	state        *serverState
	engine       *gin.Engine
	adminID      string
	adminCookie  string
	memberID     string
	memberCookie string
}

type uploadTestResponse struct {
	code   int
	header http.Header
	body   []byte
}

func uploadTestNewEnv(t *testing.T, dir string) *uploadTestEnv {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{DataDir: dir, LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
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
	ctx := context.Background()
	admin, err := database.Users.FindByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if admin == nil {
		if _, err := db.EnsureInitialUser(ctx, database, "admin-pass-123", io.Discard, true); err != nil {
			t.Fatal(err)
		}
		admin, err = database.Users.FindByUsername(ctx, "admin")
		if err != nil || admin == nil {
			t.Fatalf("admin seed failed: %v", err)
		}
	}
	member, err := database.Users.FindByUsername(ctx, "member")
	if err != nil {
		t.Fatal(err)
	}
	if member == nil {
		hash, err := password.Hash("member-pass-123")
		if err != nil {
			t.Fatal(err)
		}
		member, err = database.Users.Create(ctx, db.CreateUserInput{
			ID:           id.New(),
			Username:     "member",
			DisplayName:  "成员",
			PasswordHash: hash,
			Role:         "member",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	state := newServerState(Deps{
		Env: env, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
	})
	engine := gin.New()
	engine.Use(
		RecoveryMiddleware(zap.NewNop()),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
		VerifyOriginMiddleware(),
	)
	api := engine.Group("/api")
	state.registerUploadRoutes(api)

	adminToken, err := state.session.create(ctx, admin.ID, sessionMeta{UserAgent: "test", IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := state.session.create(ctx, member.ID, sessionMeta{UserAgent: "test", IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return &uploadTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database, state: state, engine: engine,
		adminID: admin.ID, adminCookie: "sid=" + adminToken.Token,
		memberID: member.ID, memberCookie: "sid=" + memberToken.Token,
	}
}

func (e *uploadTestEnv) serve(req *http.Request) *uploadTestResponse {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &uploadTestResponse{code: res.StatusCode, header: res.Header, body: body}
}

func (e *uploadTestEnv) jsonReq(method, target, cookie string, body any) *uploadTestResponse {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", "http://example.com")
	}
	return e.serve(req)
}

func (e *uploadTestEnv) rawReq(method, target, cookie string, data []byte) *uploadTestResponse {
	e.t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", "http://example.com")
	}
	return e.serve(req)
}

func uploadTestJSONMap(t *testing.T, res *uploadTestResponse) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode json: %v body=%s", err, res.body)
	}
	return out
}

func uploadTestProblem(t *testing.T, res *uploadTestResponse) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(res.body, &p); err != nil {
		t.Fatalf("decode problem: %v body=%s", err, res.body)
	}
	return p
}

func uploadTestExpect(t *testing.T, res *uploadTestResponse, code int) *uploadTestResponse {
	t.Helper()
	if res.code != code {
		t.Fatalf("status=%d want=%d body=%s", res.code, code, res.body)
	}
	return res
}

func uploadTestExpectProblem(t *testing.T, res *uploadTestResponse, code int, problemCode string, detail string) {
	t.Helper()
	if res.code != code {
		t.Fatalf("status=%d want=%d body=%s", res.code, code, res.body)
	}
	p := uploadTestProblem(t, res)
	if p.Code != problemCode {
		t.Fatalf("problem code=%q want=%q body=%s", p.Code, problemCode, res.body)
	}
	if detail != "" && p.Detail != detail {
		t.Fatalf("problem detail=%q want=%q", p.Detail, detail)
	}
}

func uploadTestInit(t *testing.T, e *uploadTestEnv, cookie string, body map[string]any) (string, map[string]any) {
	t.Helper()
	res := e.jsonReq(http.MethodPost, "/api/uploads", cookie, body)
	uploadTestExpect(t, res, http.StatusCreated)
	obj := uploadTestJSONMap(t, res)
	uploadID, _ := obj["id"].(string)
	if uploadID == "" {
		t.Fatalf("missing upload id: %s", res.body)
	}
	return uploadID, obj
}

func uploadTestAppend(t *testing.T, e *uploadTestEnv, cookie, uploadID string, offset int64, data []byte) *uploadTestResponse {
	t.Helper()
	return e.rawReq(http.MethodPatch, fmt.Sprintf("/api/uploads/%s?offset=%d", uploadID, offset), cookie, data)
}

func uploadTestFullFileUpload(t *testing.T, e *uploadTestEnv, cookie string, data []byte, extra map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"purpose": "file", "path": "/", "name": "upload.bin", "size": len(data)}
	for k, v := range extra {
		body[k] = v
	}
	uploadID, _ := uploadTestInit(t, e, cookie, body)
	res := uploadTestAppend(t, e, cookie, uploadID, 0, data)
	uploadTestExpect(t, res, http.StatusOK)
	done := e.jsonReq(http.MethodPost, "/api/uploads/"+uploadID+"/complete", cookie, nil)
	uploadTestExpect(t, done, http.StatusOK)
	return uploadTestJSONMap(t, done)
}

func uploadTestInt(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	default:
		t.Fatalf("key %s not number: %T", key, m[key])
		return 0
	}
}

func TestUploadTestChunkSizeAndValidation(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	const (
		mb = 1024 * 1024
		gb = 1024 * 1024 * 1024
	)

	bigID, big := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "big.bin", "size": 10 * gb, "mime": "application/octet-stream",
	})
	if uploadTestInt(t, big, "chunkSize") != 50*mb || uploadTestInt(t, big, "minChunkSize") != 4*mb ||
		uploadTestInt(t, big, "maxChunkSize") != 50*mb {
		t.Fatalf("big chunk fields: %+v", big)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+bigID, e.adminCookie, nil), http.StatusNoContent)

	oneGID, oneG := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "one-g.bin", "size": gb, "mime": "application/octet-stream",
	})
	wantOneGChunk := (int64(gb) + uploadTargetChunks - 1) / uploadTargetChunks
	if uploadTestInt(t, oneG, "chunkSize") != wantOneGChunk {
		t.Fatalf("oneG chunkSize=%v want=%d", oneG["chunkSize"], wantOneGChunk)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+oneGID, e.adminCookie, nil), http.StatusNoContent)

	fileID, fileBig := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "name": "big-file.bin", "size": 10 * gb, "mime": "application/octet-stream",
	})
	if uploadTestInt(t, fileBig, "chunkSize") != 50*mb {
		t.Fatalf("file chunkSize=%v", fileBig["chunkSize"])
	}
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+fileID, e.adminCookie, nil), http.StatusNoContent)

	tooBig := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "too-big.bin", "size": 10*gb + 1,
	})
	uploadTestExpectProblem(t, tooBig, http.StatusBadRequest, "VALIDATION_FAILED", "size：数值过大：期望 number <=10737418240")

	tooBigFile := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "file", "name": "too-big.bin", "size": 10*gb + 1,
	})
	uploadTestExpectProblem(t, tooBigFile, http.StatusBadRequest, "VALIDATION_FAILED", "")

	validationCases := []struct {
		name   string
		body   map[string]any
		detail string
	}{
		{"missing purpose", map[string]any{"name": "a", "size": 1}, `purpose：无效选项：期望以下之一 "file"|"chat"|"music-video"`},
		{"bad purpose", map[string]any{"purpose": "bad", "name": "a", "size": 1}, `purpose：无效选项：期望以下之一 "file"|"chat"|"music-video"`},
		{"blank name", map[string]any{"purpose": "file", "name": "   ", "size": 1}, "name：数值过小：期望 string >=1 字符"},
		{"long name", map[string]any{"purpose": "file", "name": strings.Repeat("a", 256), "size": 1}, "name：数值过大：期望 string <=255 字符"},
		{"missing size", map[string]any{"purpose": "file", "name": "a"}, "size：无效输入：期望 数字，实际接收 undefined"},
		{"float size", map[string]any{"purpose": "file", "name": "a", "size": 1.5}, "size：无效输入：期望 int，实际接收 数字"},
		{"negative size", map[string]any{"purpose": "file", "name": "a", "size": -1}, "size：数值过小：期望 number >=0"},
		{"bad kind", map[string]any{"purpose": "file", "name": "a", "size": 1, "kind": "bad"}, `kind：无效选项：期望以下之一 "image"|"voice"|"file"`},
		{"bad conflict", map[string]any{"purpose": "file", "name": "a", "size": 1, "conflict": "bad"}, `conflict：无效选项：期望以下之一 "error"|"overwrite"|"rename"|"skip"`},
		{"duration high", map[string]any{"purpose": "file", "name": "a", "size": 1, "duration": 3601}, "duration：数值过大：期望 number <=3600"},
		{"conversation null", map[string]any{"purpose": "file", "name": "a", "size": 1, "conversationId": nil}, "conversationId：无效输入：期望 string，实际接收 空值(null)"},
	}
	for _, tc := range validationCases {
		res := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, tc.body)
		uploadTestExpectProblem(t, res, http.StatusBadRequest, "VALIDATION_FAILED", tc.detail)
	}

	// 路由参数校验
	badID := e.jsonReq(http.MethodGet, "/api/uploads/bad", e.adminCookie, nil)
	uploadTestExpectProblem(t, badID, http.StatusBadRequest, "VALIDATION_FAILED", "参数：上传会话 ID 不正确")
	badComplete := e.jsonReq(http.MethodPost, "/api/uploads/bad/complete", e.adminCookie, nil)
	uploadTestExpectProblem(t, badComplete, http.StatusBadRequest, "VALIDATION_FAILED", "参数：上传会话 ID 不正确")

	// 用途校验
	purposeCases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
		detail string
	}{
		{"chat no kind", map[string]any{"purpose": "chat", "name": "a.txt", "size": 10}, 400, "BAD_REQUEST", "缺少附件类型"},
		{"chat empty", map[string]any{"purpose": "chat", "kind": "file", "name": "a.txt", "size": 0}, 400, "BAD_REQUEST", "文件为空"},
		{"chat bad image mime", map[string]any{"purpose": "chat", "kind": "image", "name": "a.txt", "mime": "text/plain", "size": 10}, 400, "BAD_REQUEST", "只支持 PNG/JPG/GIF/WebP/AVIF 图片"},
		{"chat bad voice mime", map[string]any{"purpose": "chat", "kind": "voice", "name": "a.bin", "mime": "audio/x-test", "size": 10}, 400, "BAD_REQUEST", "不支持的语音格式"},
		{"chat too big image", map[string]any{"purpose": "chat", "kind": "image", "name": "a.png", "mime": "image/png", "size": 20*mb + 1}, 400, "BAD_REQUEST", "图片不能超过 20MB"},
		{"chat bad conversation", map[string]any{"purpose": "chat", "kind": "file", "name": "a.txt", "size": 10, "conversationId": "bad"}, 400, "BAD_REQUEST", "会话不正确"},
		{"chat missing conversation member", map[string]any{"purpose": "chat", "kind": "file", "name": "a.txt", "size": 10, "conversationId": id.New()}, 404, "NOT_FOUND", "会话不存在"},
		{"chat bad reply", map[string]any{"purpose": "chat", "kind": "file", "name": "a.txt", "size": 10, "replyToId": "bad"}, 400, "BAD_REQUEST", "回复的消息不正确"},
		{"chat reply without conversation", map[string]any{"purpose": "chat", "kind": "file", "name": "a.txt", "size": 10, "replyToId": id.New()}, 400, "BAD_REQUEST", "回复消息缺少会话"},
		{"music missing track", map[string]any{"purpose": "music-video", "name": "mv.mp4", "mime": "video/mp4", "size": 10}, 400, "BAD_REQUEST", "歌曲 ID 不正确"},
		{"music unknown track", map[string]any{"purpose": "music-video", "name": "mv.mp4", "mime": "video/mp4", "size": 10, "trackId": id.New()}, 404, "NOT_FOUND", "音乐不存在"},
	}
	for _, tc := range purposeCases {
		res := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, tc.body)
		uploadTestExpectProblem(t, res, tc.status, tc.code, tc.detail)
	}
}

func TestUploadTestResumableFileConflictAndSecurity(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	content := []byte("uploaded content")
	uploadID, initBody := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "upload.txt", "size": len(content),
	})
	if uploadTestInt(t, initBody, "offset") != 0 || initBody["name"] != "upload.txt" {
		t.Fatalf("init body=%+v", initBody)
	}
	statusRes := uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+uploadID, e.adminCookie, nil), http.StatusOK)
	statusBody := uploadTestJSONMap(t, statusRes)
	if uploadTestInt(t, statusBody, "offset") != 0 || uploadTestInt(t, statusBody, "size") != int64(len(content)) {
		t.Fatalf("status=%+v", statusBody)
	}
	first := uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uploadID, 0, content[:6]), http.StatusOK)
	if uploadTestInt(t, uploadTestJSONMap(t, first), "offset") != 6 {
		t.Fatalf("first offset body=%s", first.body)
	}

	wrong := uploadTestAppend(t, e, e.adminCookie, uploadID, 0, []byte("x"))
	uploadTestExpectProblem(t, wrong, http.StatusConflict, "UPLOAD_OFFSET", "服务器已收到 6 字节")
	if got := wrong.header.Get("X-Upload-Offset"); got != "6" {
		t.Fatalf("X-Upload-Offset=%q", got)
	}
	// 偏移不一致时请求体应被排空，part 大小保持不变
	partPath := filepath.Join(e.paths.UploadsDir, e.adminID, uploadID+".part")
	if info, err := os.Stat(partPath); err != nil || info.Size() != 6 {
		t.Fatalf("part after wrong offset: info=%v err=%v", info, err)
	}

	rest := uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uploadID, 6, content[6:]), http.StatusOK)
	if uploadTestInt(t, uploadTestJSONMap(t, rest), "offset") != int64(len(content)) {
		t.Fatalf("rest=%s", rest.body)
	}
	done := uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+uploadID+"/complete", e.adminCookie, nil), http.StatusOK)
	doneBody := uploadTestJSONMap(t, done)
	if doneBody["name"] != "upload.txt" || doneBody["path"] != "/upload.txt" || doneBody["kind"] != "file" {
		t.Fatalf("complete body=%+v", doneBody)
	}
	fileBytes, err := os.ReadFile(filepath.Join(e.dir, "upload.txt"))
	if err != nil || string(fileBytes) != string(content) {
		t.Fatalf("uploaded file=%q err=%v", fileBytes, err)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+uploadID, e.adminCookie, nil), http.StatusNotFound)

	// offset 参数校验
	missingOffset := e.rawReq(http.MethodPatch, "/api/uploads/"+uploadID, e.adminCookie, []byte("x"))
	uploadTestExpectProblem(t, missingOffset, http.StatusBadRequest, "VALIDATION_FAILED", "offset：无效输入：期望 数字，实际接收 NaN")
	negOffset := e.rawReq(http.MethodPatch, "/api/uploads/"+uploadID+"?offset=-1", e.adminCookie, []byte("x"))
	uploadTestExpectProblem(t, negOffset, http.StatusBadRequest, "VALIDATION_FAILED", "offset：数值过小：期望 number >=0")

	// 同名冲突
	if err := os.WriteFile(filepath.Join(e.dir, "reuse.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	uploadWithConflict := func(value string, conflict string) *uploadTestResponse {
		uid, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
			"purpose": "file", "path": "/", "name": "reuse.txt", "size": len(value), "conflict": conflict,
		})
		uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uid, 0, []byte(value)), http.StatusOK)
		return e.jsonReq(http.MethodPost, "/api/uploads/"+uid+"/complete", e.adminCookie, nil)
	}
	renamed := uploadTestJSONMap(t, uploadTestExpect(t, uploadWithConflict("first", "rename"), http.StatusOK))
	if renamed["name"] != "reuse (2).txt" {
		t.Fatalf("renamed=%+v", renamed)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "reuse (2).txt")); string(b) != "first" {
		t.Fatalf("renamed content=%q", b)
	}
	replaced := uploadTestJSONMap(t, uploadTestExpect(t, uploadWithConflict("second", "overwrite"), http.StatusOK))
	if replaced["name"] != "reuse.txt" {
		t.Fatalf("replaced=%+v", replaced)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "reuse.txt")); string(b) != "second" {
		t.Fatalf("replaced content=%q", b)
	}
	skipped := uploadTestJSONMap(t, uploadTestExpect(t, uploadWithConflict("third", "skip"), http.StatusOK))
	if skipped["name"] != "reuse.txt" || skipped["wasSkipped"] != true {
		t.Fatalf("skipped=%+v", skipped)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "reuse.txt")); string(b) != "second" {
		t.Fatalf("skipped changed content=%q", b)
	}
	conflictInit := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "reuse.txt", "size": 1, "conflict": "error",
	})
	uploadTestExpectProblem(t, conflictInit, http.StatusConflict, "CONFLICT", "同名文件已存在：reuse.txt")
	if err := os.Mkdir(filepath.Join(e.dir, "samedir"), 0o700); err != nil {
		t.Fatal(err)
	}
	dirConflict := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "samedir", "size": 1, "conflict": "overwrite",
	})
	uploadTestExpectProblem(t, dirConflict, http.StatusConflict, "CONFLICT", "同名文件夹已存在，无法覆盖")

	// 普通成员文件只能落在自己的根目录
	memberDone := uploadTestFullFileUpload(t, e, e.memberCookie, []byte("member content"), map[string]any{"name": "member.txt"})
	if memberDone["path"] != "/member.txt" {
		t.Fatalf("member done=%+v", memberDone)
	}
	if _, err := os.Stat(filepath.Join(e.paths.UserFilesRoot(e.memberID), "member.txt")); err != nil {
		t.Fatalf("member file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "member.txt")); !os.IsNotExist(err) {
		t.Fatalf("member file should not be in superadmin root: %v", err)
	}

	// 路径与名称安全
	for _, path := range []string{"/../", "/.haven", "relative/../../escape"} {
		res := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "file", "path": path, "name": "evil.txt", "size": 1,
		})
		if res.code != http.StatusBadRequest {
			t.Fatalf("path %q status=%d body=%s", path, res.code, res.body)
		}
	}
	missingDir := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "file", "path": "/nope", "name": "a.txt", "size": 1,
	})
	uploadTestExpectProblem(t, missingDir, http.StatusNotFound, "NOT_FOUND", "文件或目录不存在")
	for _, name := range []string{".haven", "CON", "a:b", "trail."} {
		res := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "file", "path": "/", "name": name, "size": 1,
		})
		if res.code != http.StatusBadRequest {
			t.Fatalf("name %q status=%d body=%s", name, res.code, res.body)
		}
	}

	// 超级管理员开启配置目录访问后可上传到 .haven
	_, _ = e.store.Update(func(c *config.FileConfig) error { c.Files.AllowConfigDir = true; return nil })
	allowed := uploadTestFullFileUpload(t, e, e.adminCookie, []byte("config upload"), map[string]any{
		"path": "/.haven", "name": "allowed.txt",
	})
	if allowed["path"] != "/.haven/allowed.txt" {
		t.Fatalf("allowed upload=%+v", allowed)
	}
	if b, err := os.ReadFile(filepath.Join(e.dir, ".haven", "allowed.txt")); err != nil || string(b) != "config upload" {
		t.Fatalf("uploaded config file missing: data=%q err=%v", b, err)
	}
	_, _ = e.store.Update(func(c *config.FileConfig) error { c.Files.AllowConfigDir = false; return nil })

	outside := t.TempDir()
	linkPath := filepath.Join(e.dir, "outside-link")
	if err := os.Symlink(outside, linkPath); err == nil {
		res := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "file", "path": "/outside-link", "name": "evil.txt", "size": 1,
		})
		if res.code != http.StatusForbidden && res.code != http.StatusBadRequest {
			t.Fatalf("symlink escape status=%d body=%s", res.code, res.body)
		}
	}
}

func TestUploadTestResumeHashStateAndRestart(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	data := make([]byte, 300000)
	for i := range data {
		data[i] = byte(i % 251)
	}
	uploadID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "resume.txt", "size": len(data), "mime": "text/plain",
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uploadID, 0, data[:100000]), http.StatusOK)
	hashPath := filepath.Join(e.paths.UploadsDir, e.adminID, uploadID+".hash")
	stateAfterFirst, err := os.ReadFile(hashPath)
	if err != nil {
		t.Fatalf("hash state missing: %v", err)
	}
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uploadID, 100000, data[100000:200000]), http.StatusOK)
	// 模拟 append 成功但 hash 状态没来得及落盘 + 服务重启清空内存 hasher
	if err := os.WriteFile(hashPath, stateAfterFirst, 0o600); err != nil {
		t.Fatal(err)
	}
	uploadClearHashCache()
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uploadID, 200000, data[200000:]), http.StatusOK)
	done := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+uploadID+"/complete", e.adminCookie, nil), http.StatusOK))
	expectedHash := library.FullHashBuffer(data)
	if done["key"] != expectedHash {
		t.Fatalf("key=%v want=%s", done["key"], expectedHash)
	}
	if _, err := os.Stat(e.paths.BlobPath(expectedHash)); err != nil {
		t.Fatalf("blob file missing: %v", err)
	}
	var blobCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_blob WHERE hash = ?", expectedHash).Scan(&blobCount); err != nil || blobCount != 1 {
		t.Fatalf("library_blob count=%d err=%v", blobCount, err)
	}
	var refCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'chat' AND owner_id = ? AND user_id = ? AND blob_hash = ?",
		e.adminID+":"+expectedHash, e.adminID, expectedHash).Scan(&refCount); err != nil || refCount != 1 {
		t.Fatalf("library_ref count=%d err=%v", refCount, err)
	}
	if _, err := os.Stat(filepath.Join(e.paths.UploadsDir, e.adminID, uploadID+".part")); !os.IsNotExist(err) {
		t.Fatalf("part should be consumed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.paths.UploadsDir, e.adminID, uploadID+".json")); !os.IsNotExist(err) {
		t.Fatalf("meta should be removed: %v", err)
	}
	if _, err := os.Stat(hashPath); !os.IsNotExist(err) {
		t.Fatalf("hash state should be removed: %v", err)
	}

	// 新建 serverState 共用同一数据目录，继续未完成的上传
	target := []byte("restart resume content")
	part1 := target[:10]
	part2 := target[10:]
	uid2, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "restart.txt", "size": len(target),
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uid2, 0, part1), http.StatusOK)
	_ = e.db.Close()

	e2 := uploadTestNewEnv(t, e.dir)
	status2 := uploadTestJSONMap(t, uploadTestExpect(t, e2.jsonReq(http.MethodGet, "/api/uploads/"+uid2, e2.adminCookie, nil), http.StatusOK))
	if uploadTestInt(t, status2, "offset") != int64(len(part1)) {
		t.Fatalf("restart status=%+v", status2)
	}
	uploadTestExpect(t, uploadTestAppend(t, e2, e2.adminCookie, uid2, int64(len(part1)), part2), http.StatusOK)
	uploadTestExpect(t, e2.jsonReq(http.MethodPost, "/api/uploads/"+uid2+"/complete", e2.adminCookie, nil), http.StatusOK)
	if got, err := os.ReadFile(filepath.Join(e2.dir, "restart.txt")); err != nil || string(got) != string(target) {
		t.Fatalf("restart file=%q err=%v", got, err)
	}
}

func TestUploadTestLargeMultiChunkConcurrentAndLimits(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	data := make([]byte, 5*1024*1024+123)
	for i := range data {
		data[i] = byte((i * 7) % 251)
	}
	uid, initBody := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "big.bin", "size": len(data),
	})
	if uploadTestInt(t, initBody, "chunkSize") != 4*1024*1024 {
		t.Fatalf("chunkSize=%v", initBody["chunkSize"])
	}
	chunk1 := 2 * 1024 * 1024
	chunk2 := 2 * 1024 * 1024
	offsets := []int64{0, int64(chunk1), int64(chunk1 + chunk2)}
	chunks := [][]byte{data[:chunk1], data[chunk1 : chunk1+chunk2], data[chunk1+chunk2:]}
	for i := range chunks {
		res := uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uid, offsets[i], chunks[i]), http.StatusOK)
		if uploadTestInt(t, uploadTestJSONMap(t, res), "offset") != offsets[i]+int64(len(chunks[i])) {
			t.Fatalf("chunk %d offset response=%s", i, res.body)
		}
	}
	uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+uid+"/complete", e.adminCookie, nil), http.StatusOK)
	got, err := os.ReadFile(filepath.Join(e.dir, "big.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("big file mismatch len=%d err=%v", len(got), err)
	}

	// 超过剩余大小与超过 50MB 的声明
	uidLimit, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "limit.bin", "size": 5,
	})
	tooMuch := uploadTestAppend(t, e, e.adminCookie, uidLimit, 0, []byte("0123456789"))
	uploadTestExpectProblem(t, tooMuch, http.StatusBadRequest, "BAD_REQUEST", "上传内容与文件大小不一致，请重试")
	// 刚好写满后，再追加分片应直接返回当前 offset 并排空请求体
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uidLimit, 0, []byte("12345")), http.StatusOK)
	afterFull := uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uidLimit, 5, []byte("xx")), http.StatusOK)
	if uploadTestInt(t, uploadTestJSONMap(t, afterFull), "offset") != 5 {
		t.Fatalf("after full=%s", afterFull.body)
	}

	uidBig, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "declared.bin", "size": 60 * 1024 * 1024,
	})
	req := httptest.NewRequest(http.MethodPatch, "/api/uploads/"+uidBig+"?offset=0", bytes.NewReader([]byte("x")))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Cookie", e.adminCookie)
	req.Header.Set("Origin", "http://example.com")
	req.ContentLength = 51 * 1024 * 1024
	declaredBig := e.serve(req)
	uploadTestExpectProblem(t, declaredBig, http.StatusBadRequest, "BAD_REQUEST", "单次上传内容过大，请重试")

	// 并发 append 同一 offset：只能一个成功，另一个 409 并带服务器偏移
	uidRace, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "race.bin", "size": 10,
	})
	type raceResult struct {
		res    *uploadTestResponse
		length int64
	}
	results := make([]raceResult, 2)
	var wg sync.WaitGroup
	chunksRace := [][]byte{[]byte("hello"), []byte("world!")}
	for i := range chunksRace {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res := uploadTestAppend(t, e, e.adminCookie, uidRace, 0, chunksRace[idx])
			results[idx] = raceResult{res: res, length: int64(len(chunksRace[idx]))}
		}(i)
	}
	wg.Wait()
	successes, conflicts := 0, 0
	var successLen int64
	for _, item := range results {
		switch item.res.code {
		case http.StatusOK:
			successes++
			successLen = item.length
			if uploadTestInt(t, uploadTestJSONMap(t, item.res), "offset") != item.length {
				t.Fatalf("race success offset=%s", item.res.body)
			}
		case http.StatusConflict:
			conflicts++
			p := uploadTestProblem(t, item.res)
			if p.Code != "UPLOAD_OFFSET" || item.res.header.Get("X-Upload-Offset") == "" {
				t.Fatalf("race conflict=%+v headers=%v", p, item.res.header)
			}
		default:
			t.Fatalf("race unexpected status=%d body=%s", item.res.code, item.res.body)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("race successes=%d conflicts=%d", successes, conflicts)
	}
	_ = successLen
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+uidRace, e.adminCookie, nil), http.StatusNoContent)
}

func TestUploadTestAbortAndStaleCleanup(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	staleID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "abort.txt", "size": 100,
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, staleID, 0, []byte("0123456789")), http.StatusOK)
	userDir := filepath.Join(e.paths.UploadsDir, e.adminID)
	partPath := filepath.Join(userDir, staleID+".part")
	metaPath := filepath.Join(userDir, staleID+".json")
	hashPath := filepath.Join(userDir, staleID+".hash")
	for _, p := range []string{partPath, metaPath, hashPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected temp file %s: %v", p, err)
		}
	}
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+staleID, e.adminCookie, nil), http.StatusNoContent)
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+staleID, e.adminCookie, nil), http.StatusNotFound)
	for _, p := range []string{partPath, metaPath, hashPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("abort left file %s: %v", p, err)
		}
	}

	// 7 天过期清理
	oldID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "stale.txt", "size": 100,
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, oldID, 0, []byte("old")), http.StatusOK)
	freshID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "fresh.txt", "size": 10,
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, freshID, 0, []byte("new")), http.StatusOK)
	// 等 init 触发的异步过期清理先结束，避免它抢先删掉我们即将改旧的文件
	for attempt := 0; attempt < 100; attempt++ {
		key := e.paths.UploadsDir + "\x00" + e.adminID
		if _, running := uploadStaleCleanupRunning.Load(key); !running {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	oldTime := time.Now().Add(-8 * 24 * time.Hour)
	for _, p := range []string{
		filepath.Join(userDir, oldID+".part"),
		filepath.Join(userDir, oldID+".json"),
		filepath.Join(userDir, oldID+".hash"),
	} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	removed := e.state.cleanupStaleUploads()
	if removed < 3 {
		t.Fatalf("cleanupStaleUploads removed=%d want>=3", removed)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+oldID, e.adminCookie, nil), http.StatusNotFound)
	freshStatus := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+freshID, e.adminCookie, nil), http.StatusOK))
	if uploadTestInt(t, freshStatus, "offset") != 3 {
		t.Fatalf("fresh status=%+v", freshStatus)
	}
}

func TestUploadTestChatAndMusicVideoTargets(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	ctx := context.Background()
	now := time.Now().UnixMilli()
	convID := id.New()
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO chat_conversation (id, type, name, member_count, direct_key, created_at, updated_at)
		 VALUES (?, 'direct', '', 1, ?, ?, ?)`, convID, e.adminID+":"+e.adminID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO chat_member (conversation_id, user_id, role, joined_at, joined_rowid)
		 VALUES (?, ?, 'member', ?, 0)`, convID, e.adminID, now); err != nil {
		t.Fatal(err)
	}

	data := make([]byte, 4096)
	for i := range data {
		data[i] = byte(i % 251)
	}
	chatID, chatInit := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "resume.txt", "size": len(data),
		"mime": "text/plain", "conversationId": convID,
	})
	if chatInit["name"] != "resume.txt" || chatInit["purpose"] != "chat" {
		t.Fatalf("chat init=%+v", chatInit)
	}
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, chatID, 0, data[:1000]), http.StatusOK)
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, chatID, 1000, data[1000:]), http.StatusOK)
	completed := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+chatID+"/complete", e.adminCookie, nil), http.StatusOK))
	expectedHash := library.FullHashBuffer(data)
	if completed["key"] != expectedHash {
		t.Fatalf("chat key=%v want=%s", completed["key"], expectedHash)
	}
	message, ok := completed["message"].(map[string]any)
	if !ok {
		t.Fatalf("missing message: %+v", completed)
	}
	if message["id"] != chatID || message["type"] != "file" || message["mine"] != true ||
		!strings.Contains(fmt.Sprint(message["fileUrl"]), expectedHash) {
		t.Fatalf("message=%+v", message)
	}
	var msgCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE id = ?", chatID).Scan(&msgCount); err != nil || msgCount != 1 {
		t.Fatalf("chat_message count=%d err=%v", msgCount, err)
	}
	// complete 重试走 replay，不重复建消息
	retried := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+chatID+"/complete", e.adminCookie, nil), http.StatusOK))
	if retried["key"] != expectedHash {
		t.Fatalf("retry key=%v", retried["key"])
	}
	if rm, _ := retried["message"].(map[string]any); rm == nil || rm["id"] != chatID {
		t.Fatalf("retry message=%+v", retried)
	}
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE id = ?", chatID).Scan(&msgCount); err != nil || msgCount != 1 {
		t.Fatalf("chat_message after retry=%d err=%v", msgCount, err)
	}

	// 不带 conversationId 的聊天附件只返回附件
	plainData := []byte("plain attachment")
	plainID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "plain.txt", "size": len(plainData), "mime": "text/plain",
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, plainID, 0, plainData), http.StatusOK)
	plainDone := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+plainID+"/complete", e.adminCookie, nil), http.StatusOK))
	if plainDone["key"] != library.FullHashBuffer(plainData) {
		t.Fatalf("plain key=%v", plainDone["key"])
	}
	if _, hasMessage := plainDone["message"]; hasMessage {
		t.Fatalf("plain attachment should not have message: %+v", plainDone)
	}

	// 音乐 MV
	trackID := id.New()
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO music_track (id, user_id, title, artist, album, duration, path, cover,
		   video_path, video_size, lyrics, visibility, size, created_at, updated_at)
		 VALUES (?, ?, '测试歌曲', '歌手', '专辑', 12.5, 'audiohash', '', '', 0, '', 'private', 100, ?, ?)`,
		trackID, e.adminID, now, now); err != nil {
		t.Fatal(err)
	}
	tooBig := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "too-big.mp4", "size": 200*1024*1024 + 1, "mime": "video/mp4",
	})
	uploadTestExpectProblem(t, tooBig, http.StatusBadRequest, "BAD_REQUEST", "MV 不能超过 200MB")
	wrongExt := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "video.avi", "size": 2048, "mime": "video/x-msvideo",
	})
	uploadTestExpectProblem(t, wrongExt, http.StatusBadRequest, "BAD_REQUEST", "MV 只支持 MP4 / WebM 格式")
	wrongMime := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "video.mp4", "size": 2048, "mime": "video/webm",
	})
	uploadTestExpectProblem(t, wrongMime, http.StatusBadRequest, "BAD_REQUEST", "MV 扩展名与文件类型不一致")
	otherOwner := e.jsonReq(http.MethodPost, "/api/uploads", e.memberCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "mv.mp4", "size": 2048, "mime": "video/mp4",
	})
	uploadTestExpectProblem(t, otherOwner, http.StatusForbidden, "FORBIDDEN", "只能给自己的歌曲上传 MV")

	mp4 := make([]byte, 2048)
	for i := range mp4 {
		mp4[i] = 'A'
	}
	mp4[0], mp4[1], mp4[2], mp4[3] = 0, 0, 0, 24
	copy(mp4[4:], []byte("ftypisom"))
	copy(mp4[16:], []byte("isomavc1"))
	mvID, mvInit := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "mv.mp4", "size": len(mp4), "mime": "video/mp4",
	})
	if mvInit["purpose"] != "music-video" {
		t.Fatalf("mv init=%+v", mvInit)
	}
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, mvID, 0, mp4), http.StatusOK)
	mvDone := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+mvID+"/complete", e.adminCookie, nil), http.StatusOK))
	if mvDone["hasVideo"] != true || uploadTestInt(t, mvDone, "videoSize") != int64(len(mp4)) ||
		!strings.Contains(fmt.Sprint(mvDone["videoUrl"]), "/api/music/video/"+trackID) {
		t.Fatalf("mv done=%+v", mvDone)
	}
	var videoPath string
	if err := e.db.SQL.QueryRow("SELECT video_path FROM music_track WHERE id = ?", trackID).Scan(&videoPath); err != nil || len(videoPath) != 64 {
		t.Fatalf("video_path=%q err=%v", videoPath, err)
	}
	if _, err := os.Stat(e.paths.BlobPath(videoPath)); err != nil {
		t.Fatalf("mv blob missing: %v", err)
	}

	// 内容不符合 MP4/WebM 容器
	badData := []byte("not a video")
	badID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "bad.mp4", "size": len(badData), "mime": "video/mp4",
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, badID, 0, badData), http.StatusOK)
	badComplete := e.jsonReq(http.MethodPost, "/api/uploads/"+badID+"/complete", e.adminCookie, nil)
	uploadTestExpectProblem(t, badComplete, http.StatusBadRequest, "BAD_REQUEST", "无法识别的 MV 格式，请使用 MP4 / WebM")
	// 失败后会话仍在，可查询
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+badID, e.adminCookie, nil), http.StatusOK)
}

func TestUploadChatCompleteAsyncTask(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	ctx := context.Background()
	now := time.Now().UnixMilli()
	convID := id.New()
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO chat_conversation (id, type, name, member_count, direct_key, created_at, updated_at)
		 VALUES (?, 'direct', '', 1, ?, ?, ?)`, convID, e.adminID+":"+e.adminID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO chat_member (conversation_id, user_id, role, joined_at, joined_rowid)
		 VALUES (?, ?, 'member', ?, 0)`, convID, e.adminID, now); err != nil {
		t.Fatal(err)
	}

	original := uploadSameDeviceFn
	uploadSameDeviceFn = func(a, b string) bool { return false }
	defer func() { uploadSameDeviceFn = original }()

	data := []byte("async chat attachment payload")
	chatID, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "async-chat.txt", "size": len(data),
		"mime": "text/plain", "conversationId": convID,
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, chatID, 0, data), http.StatusOK)
	complete := uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+chatID+"/complete", e.adminCookie, nil), http.StatusAccepted)
	body := uploadTestJSONMap(t, complete)
	taskObj, _ := body["task"].(map[string]any)
	taskID, _ := taskObj["id"].(string)
	if taskID == "" {
		t.Fatalf("missing task id: %s", complete.body)
	}
	var detail *taskDetailView
	for attempt := 0; attempt < 300; attempt++ {
		detail = e.state.getTaskDetail(e.adminID, taskID)
		if detail != nil && detail.Status != taskStatusQueued && detail.Status != taskStatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if detail == nil || detail.Status != taskStatusDone {
		t.Fatalf("task detail=%+v", detail)
	}
	expectedHash := library.FullHashBuffer(data)
	result, ok := detail.Result.(map[string]any)
	if !ok || result["key"] != expectedHash {
		t.Fatalf("task result=%#v want key=%s", detail.Result, expectedHash)
	}
	message, _ := result["message"].(map[string]any)
	if message == nil || message["id"] != chatID || message["type"] != "file" {
		t.Fatalf("task message=%+v", result)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+chatID, e.adminCookie, nil), http.StatusNotFound)
	var msgCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE id = ?", chatID).Scan(&msgCount); err != nil || msgCount != 1 {
		t.Fatalf("chat_message count=%d err=%v", msgCount, err)
	}
	// 后台任务结束后再次 complete 走 replay，仍返回同一结果且不重复建消息。
	replay := uploadTestJSONMap(t, uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+chatID+"/complete", e.adminCookie, nil), http.StatusOK))
	if replay["key"] != expectedHash {
		t.Fatalf("replay key=%v", replay["key"])
	}
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE id = ?", chatID).Scan(&msgCount); err != nil || msgCount != 1 {
		t.Fatalf("chat_message after replay=%d err=%v", msgCount, err)
	}
}

func TestUploadTestCrossDeviceTaskOutcome(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	original := uploadSameDeviceFn
	uploadSameDeviceFn = func(a, b string) bool { return false }
	defer func() { uploadSameDeviceFn = original }()

	content := []byte("cross-device upload")
	uid, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "file", "path": "/", "name": "async.txt", "size": len(content),
	})
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uid, 0, content), http.StatusOK)
	complete := uploadTestExpect(t, e.jsonReq(http.MethodPost, "/api/uploads/"+uid+"/complete", e.adminCookie, nil), http.StatusAccepted)
	body := uploadTestJSONMap(t, complete)
	taskObj, _ := body["task"].(map[string]any)
	taskID, _ := taskObj["id"].(string)
	if taskID == "" {
		t.Fatalf("missing task id: %s", complete.body)
	}
	var detail *taskDetailView
	for attempt := 0; attempt < 300; attempt++ {
		detail = e.state.getTaskDetail(e.adminID, taskID)
		if detail != nil && detail.Status != taskStatusQueued && detail.Status != taskStatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if detail == nil || detail.Status != taskStatusDone {
		t.Fatalf("task detail=%+v", detail)
	}
	entry, ok := detail.Result.(*uploadFileEntry)
	if !ok || entry.Name != "async.txt" {
		t.Fatalf("task result=%#v", detail.Result)
	}
	if got, err := os.ReadFile(filepath.Join(e.dir, "async.txt")); err != nil || string(got) != string(content) {
		t.Fatalf("async file=%q err=%v", got, err)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+uid, e.adminCookie, nil), http.StatusNotFound)
}

func uploadTestSetUploadsConfig(t *testing.T, e *uploadTestEnv, mutate func(*config.UploadsConfig)) {
	t.Helper()
	if _, err := e.store.Update(func(c *config.FileConfig) error {
		mutate(&c.Uploads)
		return nil
	}); err != nil {
		t.Fatalf("update uploads config: %v", err)
	}
}

func TestUploadTestQuotaSessionLimitAndRelease(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	uploadTestSetUploadsConfig(t, e, func(u *config.UploadsConfig) {
		u.MaxSessionsPerUser = 2
		u.MaxStagingBytesPerUser = 1024 * 1024
		u.MaxStagingBytesTotal = 2 * 1024 * 1024
		u.MinFreeDiskBytes = 0
	})
	id1, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "one.bin", "size": 10,
	})
	id2, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "two.bin", "size": 10,
	})
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "chat", "kind": "file", "name": "three.bin", "size": 10,
		}),
		http.StatusTooManyRequests, "UPLOAD_SESSION_LIMIT", "")
	// 取消一个会话后应释放会话数与字节预留
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+id1, e.adminCookie, nil), http.StatusNoContent)
	id3, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "three.bin", "size": 10,
	})
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+id3, e.adminCookie, nil), http.StatusNoContent)
	// 用户字节配额：1MB 配额下，再申请 1MB 应被拒绝
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "chat", "kind": "file", "name": "big.bin", "size": 1024 * 1024,
		}),
		http.StatusInsufficientStorage, "UPLOAD_QUOTA", "")
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+id2, e.adminCookie, nil), http.StatusNoContent)
}

func TestUploadTestQuotaUserBytesAndTotalBytes(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	uploadTestSetUploadsConfig(t, e, func(u *config.UploadsConfig) {
		u.MaxSessionsPerUser = 10
		u.MaxStagingBytesPerUser = 1024 * 1024
		u.MaxStagingBytesTotal = 1024 * 1024
		u.MinFreeDiskBytes = 0
	})
	uid, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "a.bin", "size": 700 * 1024,
	})
	// 单用户超出配额
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "chat", "kind": "file", "name": "b.bin", "size": 700 * 1024,
		}),
		http.StatusInsufficientStorage, "UPLOAD_QUOTA", "")
	// 全局配额：另一个用户也受总量限制
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodPost, "/api/uploads", e.memberCookie, map[string]any{
			"purpose": "chat", "kind": "file", "name": "c.bin", "size": 700 * 1024,
		}),
		http.StatusInsufficientStorage, "UPLOAD_QUOTA", "")
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+uid, e.adminCookie, nil), http.StatusNoContent)
	memberID, _ := uploadTestInit(t, e, e.memberCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "c.bin", "size": 700 * 1024,
	})
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+memberID, e.memberCookie, nil), http.StatusNoContent)
}

func TestUploadTestQuotaDiskFreeThreshold(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	uploadTestSetUploadsConfig(t, e, func(u *config.UploadsConfig) {
		u.MinFreeDiskBytes = 1024 * 1024
	})
	oldFn := uploadDiskFreeFn
	uploadDiskFreeFn = func(path string) (int64, bool) { return 512 * 1024, true }
	defer func() { uploadDiskFreeFn = oldFn }()
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
			"purpose": "chat", "kind": "file", "name": "disk.bin", "size": 10,
		}),
		http.StatusInsufficientStorage, "UPLOAD_DISK_FULL", "")
	uploadDiskFreeFn = func(path string) (int64, bool) { return 100 * 1024 * 1024, true }
	uid, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "disk.bin", "size": 10,
	})
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+uid, e.adminCookie, nil), http.StatusNoContent)
}

func uploadTestWaitStaleCleanup(t *testing.T, e *uploadTestEnv, userID string) {
	t.Helper()
	for attempt := 0; attempt < 100; attempt++ {
		key := e.paths.UploadsDir + "\x00" + userID
		if _, running := uploadStaleCleanupRunning.Load(key); !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func uploadTestAgeMeta(t *testing.T, e *uploadTestEnv, userID, uploadID string, age time.Duration) {
	t.Helper()
	metaPath := filepath.Join(e.paths.UploadsDir, userID, uploadID+".json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta uploadMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	meta.CreatedAt = time.Now().Add(-age).UnixMilli()
	raw, _ = json.Marshal(&meta)
	if err := os.WriteFile(metaPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUploadTestAbsoluteLifetimeIgnoresFreshMtime(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	uploadTestSetUploadsConfig(t, e, func(u *config.UploadsConfig) {
		u.MaxSessionsPerUser = 2
		u.MaxSessionLifetimeHours = 1
		u.MinFreeDiskBytes = 0
	})
	uidStatus, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "expired-status.bin", "size": 10,
	})
	uidAppend, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "expired-append.bin", "size": 10,
	})
	uploadTestWaitStaleCleanup(t, e, e.adminID)
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uidAppend, 0, []byte("ab")), http.StatusOK)
	uploadTestAgeMeta(t, e, e.adminID, uidStatus, 2*time.Hour)
	uploadTestAgeMeta(t, e, e.adminID, uidAppend, 2*time.Hour)
	// 即使文件 mtime 是刚刚（持续 PATCH 续期），超过绝对寿命后 status/append 都必须拒绝
	uploadTestExpectProblem(t,
		e.jsonReq(http.MethodGet, "/api/uploads/"+uidStatus, e.adminCookie, nil),
		http.StatusGone, "UPLOAD_EXPIRED", "")
	uploadTestExpectProblem(t,
		uploadTestAppend(t, e, e.adminCookie, uidAppend, 2, []byte("cd")),
		http.StatusGone, "UPLOAD_EXPIRED", "")
	// 清理后配额释放，可重新创建会话
	uidAgain, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "again.bin", "size": 10,
	})
	uploadTestExpect(t, e.jsonReq(http.MethodDelete, "/api/uploads/"+uidAgain, e.adminCookie, nil), http.StatusNoContent)
}

func TestUploadTestCleanupUsesCreatedAtForExpiredSession(t *testing.T) {
	e := uploadTestNewEnv(t, "")
	uploadTestSetUploadsConfig(t, e, func(u *config.UploadsConfig) {
		u.MaxSessionLifetimeHours = 1
		u.MinFreeDiskBytes = 0
	})
	uid, _ := uploadTestInit(t, e, e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "file", "name": "stale.bin", "size": 10,
	})
	uploadTestWaitStaleCleanup(t, e, e.adminID)
	uploadTestExpect(t, uploadTestAppend(t, e, e.adminCookie, uid, 0, []byte("ab")), http.StatusOK)
	uploadTestAgeMeta(t, e, e.adminID, uid, 2*time.Hour)
	// 文件 mtime 保持最新，仍应按 CreatedAt 清理
	if removed := e.state.cleanupStaleUploads(); removed < 3 {
		t.Fatalf("cleanupStaleUploads removed=%d want>=3", removed)
	}
	uploadTestExpect(t, e.jsonReq(http.MethodGet, "/api/uploads/"+uid, e.adminCookie, nil), http.StatusNotFound)
}
