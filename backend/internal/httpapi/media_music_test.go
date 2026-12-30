package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/secret"
)

var musicTestPNG = func() []byte {
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		panic(err)
	}
	return data
}()

func musicTestWAV(seconds int, seed uint32) []byte {
	sampleRate := 8000
	samples := sampleRate * seconds
	dataSize := samples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	if len(buf) >= 4 {
		binary.LittleEndian.PutUint32(buf[len(buf)-4:], seed)
	}
	return buf
}

func musicTestMP4(size int, marker byte) []byte {
	buf := bytes.Repeat([]byte{marker}, size)
	if len(buf) >= 12 {
		binary.BigEndian.PutUint32(buf[0:4], 24)
		copy(buf[4:8], "ftyp")
		copy(buf[8:12], "isom")
	}
	if len(buf) >= 20 {
		copy(buf[16:20], "isomavc1")
	}
	return buf
}

type musicTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type musicTestEnv struct {
	t             *testing.T
	dir           string
	paths         config.Paths
	store         *config.Store
	db            *db.DB
	state         *serverState
	engine        *gin.Engine
	admin         *db.UserRow
	manager       *db.UserRow
	peer          *db.UserRow
	adminCookie   string
	managerCookie string
	peerCookie    string
	pushMu        sync.Mutex
	pushes        []musicTestPush
}

func musicTestNewEnv(t *testing.T) *musicTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{DataDir: dir, LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, envCfg)
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(context.Background()); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	ctx := context.Background()
	admin, err := database.Users.Create(ctx, db.CreateUserInput{
		ID: id.New(), Username: "music_admin", DisplayName: "音乐管理员", PasswordHash: "x",
		Role: "admin", IsSuperadmin: true,
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	manager, err := database.Users.Create(ctx, db.CreateUserInput{
		ID: id.New(), Username: "music_manager", DisplayName: "音乐管理", PasswordHash: "x", Role: "admin",
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	peer, err := database.Users.Create(ctx, db.CreateUserInput{
		ID: id.New(), Username: "music_peer", DisplayName: "音乐成员", PasswordHash: "x", Role: "member",
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	e := &musicTestEnv{t: t, dir: dir, paths: paths, store: store, db: database, admin: admin, manager: manager, peer: peer}
	state := newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		PushToUser: func(userID, topic string, data any) {
			e.pushMu.Lock()
			e.pushes = append(e.pushes, musicTestPush{UserID: userID, Topic: topic, Data: data})
			e.pushMu.Unlock()
		},
	})
	state.lib = &library.Service{DB: database, Paths: paths, Config: store}
	e.state = state
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
	)
	api := engine.Group("/api")
	state.registerMusicRoutes(api)
	state.registerUploadRoutes(api)
	e.engine = engine
	adminSess, err := state.session.create(ctx, admin.ID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	managerSess, err := state.session.create(ctx, manager.ID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	peerSess, err := state.session.create(ctx, peer.ID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	e.adminCookie = "sid=" + adminSess.Token
	e.managerCookie = "sid=" + managerSess.Token
	e.peerCookie = "sid=" + peerSess.Token
	t.Cleanup(func() { _ = database.Close() })
	return e
}

type musicTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func (r *musicTestResp) jsonMap(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode json failed: %v body=%s", err, r.body)
	}
	return out
}

func (r *musicTestResp) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(r.body, &p); err != nil {
		t.Fatalf("decode problem failed: %v body=%s", err, r.body)
	}
	return p
}

func (e *musicTestEnv) serve(req *http.Request) *musicTestResp {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	data, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &musicTestResp{code: res.StatusCode, header: res.Header, body: data}
}

func (e *musicTestEnv) jsonReq(method, target, cookie string, body any) *musicTestResp {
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
	}
	return e.serve(req)
}

func (e *musicTestEnv) rawReq(method, target, cookie string, data []byte, headers map[string]string) *musicTestResp {
	e.t.Helper()
	var reader io.Reader
	if data != nil {
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return e.serve(req)
}

func (e *musicTestEnv) multipartWithMime(target, cookie string, fields map[string]string, fileField, fileName, fileMime string, fileData []byte) *musicTestResp {
	e.t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = writer.WriteField(k, v)
	}
	if fileField != "" {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fileField, fileName))
		if fileMime != "" {
			h.Set("Content-Type", fileMime)
		}
		part, err := writer.CreatePart(h)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := part.Write(fileData); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return e.serve(req)
}

func (e *musicTestEnv) uploadTrack(cookie string, seconds int, seed uint32, filename string, fields map[string]string) map[string]any {
	e.t.Helper()
	allFields := map[string]string{}
	for k, v := range fields {
		allFields[k] = v
	}
	res := e.multipartWithMime("/api/music/upload", cookie, allFields, "file", filename, "audio/wav", musicTestWAV(seconds, seed))
	if res.code != http.StatusCreated {
		e.t.Fatalf("upload track failed: %d %s", res.code, res.body)
	}
	return res.jsonMap(e.t)
}

func musicTestExpectProblem(t *testing.T, res *musicTestResp, status int, detailContains string) ProblemDetails {
	t.Helper()
	if res.code != status {
		t.Fatalf("status=%d want=%d body=%s", res.code, status, res.body)
	}
	p := res.problem(t)
	if detailContains != "" && !strings.Contains(p.Detail, detailContains) {
		t.Fatalf("problem detail=%q want contains %q", p.Detail, detailContains)
	}
	return p
}

func musicTestInt(m map[string]any, key string) int64 {
	if v, ok := m[key].(float64); ok {
		return int64(v)
	}
	return 0
}

func musicTestItems(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, ok := m["items"].([]any)
	if !ok {
		t.Fatalf("missing items: %v", m)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("item not object: %v", item)
		}
		out = append(out, obj)
	}
	return out
}

func musicTestIDs(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprint(item["id"]))
	}
	return out
}

func musicTestStringSlice(items []map[string]any) []string { return musicTestIDs(items) }

func musicTestEqualStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMusicUploadStreamEditAndPermissions(t *testing.T) {
	e := musicTestNewEnv(t)

	res := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"lyrics": "[00:00.00]测试歌词"}, "file", "tone.wav", "audio/wav", musicTestWAV(1, 1))
	if res.code != http.StatusCreated {
		t.Fatalf("upload=%d %s", res.code, res.body)
	}
	created := res.jsonMap(t)
	trackID, _ := created["id"].(string)
	if trackID == "" || created["visibility"] != "private" || created["ownerId"] != e.admin.ID {
		t.Fatalf("created=%s", res.body)
	}
	if dur, _ := created["duration"].(float64); dur <= 0.5 {
		t.Fatalf("duration=%v", created["duration"])
	}
	if !strings.Contains(fmt.Sprint(created["streamUrl"]), "/api/music/stream/") {
		t.Fatalf("streamUrl=%v", created["streamUrl"])
	}
	if !strings.Contains(fmt.Sprint(created["lyrics"]), "测试歌词") {
		t.Fatalf("lyrics=%v", created["lyrics"])
	}
	var blobHash string
	if err := e.db.SQL.QueryRow("SELECT path FROM music_track WHERE id = ?", trackID).Scan(&blobHash); err != nil {
		t.Fatal(err)
	}
	if len(blobHash) != 64 {
		t.Fatalf("blob hash=%q", blobHash)
	}
	if _, err := os.Stat(e.paths.BlobPath(blobHash)); err != nil {
		t.Fatalf("blob missing: %v", err)
	}

	// 普通管理员不能查看或删除其他用户的私密音乐
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+trackID, e.managerCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("manager get=%d %s", r.code, r.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/stream/"+trackID, e.managerCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("manager stream=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trackID, e.managerCookie, nil); r.code != http.StatusForbidden {
		t.Fatalf("manager delete=%d %s", r.code, r.body)
	}
	listAll := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=all", e.managerCookie, nil)
	if listAll.code != http.StatusOK || len(musicTestItems(t, listAll.jsonMap(t))) != 0 {
		t.Fatalf("manager list=%d %s", listAll.code, listAll.body)
	}

	full := e.rawReq(http.MethodGet, "/api/music/stream/"+trackID, e.adminCookie, nil, nil)
	if full.code != 200 || full.header.Get("Accept-Ranges") != "bytes" ||
		full.header.Get("Cache-Control") != "private, no-cache" ||
		full.header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(full.header.Get("Content-Type"), "audio/wav") {
		t.Fatalf("full stream=%d headers=%v", full.code, full.header)
	}
	if len(full.body) != len(musicTestWAV(1, 1)) {
		t.Fatalf("full stream len=%d", len(full.body))
	}
	partial := e.rawReq(http.MethodGet, "/api/music/stream/"+trackID, e.adminCookie, nil, map[string]string{"Range": "bytes=0-99"})
	if partial.code != http.StatusPartialContent || len(partial.body) != 100 ||
		!strings.HasPrefix(partial.header.Get("Content-Range"), "bytes 0-99/") ||
		partial.header.Get("Content-Length") != "100" {
		t.Fatalf("partial=%d headers=%v len=%d", partial.code, partial.header, len(partial.body))
	}
	middle := e.rawReq(http.MethodGet, "/api/music/stream/"+trackID, e.adminCookie, nil, map[string]string{"Range": "bytes=100-199"})
	if middle.code != http.StatusPartialContent || len(middle.body) != 100 ||
		!strings.HasPrefix(middle.header.Get("Content-Range"), "bytes 100-199/") {
		t.Fatalf("middle=%d headers=%v len=%d", middle.code, middle.header, len(middle.body))
	}

	// 编辑元数据与封面
	edit := e.multipartWithMime("/api/music/tracks/"+trackID+"/edit", e.adminCookie, map[string]string{
		"title": "测试音乐", "lyrics": "[00:00.00]新歌词", "visibility": "public",
	}, "cover", "cover.png", "image/png", musicTestPNG)
	if edit.code != 200 {
		t.Fatalf("edit=%d %s", edit.code, edit.body)
	}
	edited := edit.jsonMap(t)
	if edited["title"] != "测试音乐" || edited["visibility"] != "public" ||
		!strings.Contains(fmt.Sprint(edited["lyrics"]), "新歌词") || edited["coverUrl"] == "" {
		t.Fatalf("edited=%s", edit.body)
	}
	coverRes := e.rawReq(http.MethodGet, fmt.Sprint(edited["coverUrl"]), e.adminCookie, nil, nil)
	if coverRes.code != 200 || !strings.Contains(coverRes.header.Get("Content-Type"), "image/png") {
		t.Fatalf("cover=%d headers=%v", coverRes.code, coverRes.header)
	}
	thumbRes := e.rawReq(http.MethodGet, fmt.Sprint(edited["coverUrl"])+"&size=320", e.adminCookie, nil, nil)
	if thumbRes.code != 200 || !strings.HasPrefix(thumbRes.header.Get("Content-Type"), "image/") ||
		thumbRes.header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("thumb=%d headers=%v", thumbRes.code, thumbRes.header)
	}
	thumbCfg, err := png.DecodeConfig(bytes.NewReader(thumbRes.body))
	if err != nil || thumbCfg.Width != 320 || thumbCfg.Height != 320 {
		t.Fatalf("thumb dims=%+v err=%v", thumbCfg, err)
	}
	if badThumb := e.rawReq(http.MethodGet, fmt.Sprint(edited["coverUrl"])+"&size=256", e.adminCookie, nil, nil); badThumb.code != http.StatusBadRequest {
		t.Fatalf("unsupported cover thumb=%d %s", badThumb.code, badThumb.body)
	}

	// 公开后他人可见
	peerList := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=all", e.peerCookie, nil)
	if peerList.code != 200 || len(musicTestItems(t, peerList.jsonMap(t))) != 1 {
		t.Fatalf("peer list=%d %s", peerList.code, peerList.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+trackID, e.peerCookie, nil); r.code != 200 {
		t.Fatalf("peer get=%d %s", r.code, r.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/stream/"+trackID, e.peerCookie, nil, nil); r.code != 200 {
		t.Fatalf("peer stream=%d %s", r.code, r.body)
	}

	// PATCH 校验与权限
	if r := e.jsonReq(http.MethodPatch, "/api/music/tracks/"+trackID, e.peerCookie, map[string]any{"title": "别人不能改"}); r.code != http.StatusForbidden {
		t.Fatalf("peer patch=%d %s", r.code, r.body)
	}
	patchEmpty := e.jsonReq(http.MethodPatch, "/api/music/tracks/"+trackID, e.adminCookie, map[string]any{})
	musicTestExpectProblem(t, patchEmpty, http.StatusBadRequest, "至少提供一个字段")
	patchBad := e.jsonReq(http.MethodPatch, "/api/music/tracks/"+trackID, e.adminCookie, map[string]any{"visibility": "bad"})
	if patchBad.code != http.StatusBadRequest {
		t.Fatalf("bad visibility=%d %s", patchBad.code, patchBad.body)
	}
	patch := e.jsonReq(http.MethodPatch, "/api/music/tracks/"+trackID, e.adminCookie, map[string]any{
		"title": "新标题", "artist": "歌手", "album": "专辑", "lyrics": "lrc",
	})
	if patch.code != 200 || patch.jsonMap(t)["title"] != "新标题" {
		t.Fatalf("patch=%d %s", patch.code, patch.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trackID, e.peerCookie, nil); r.code != http.StatusForbidden {
		t.Fatalf("peer delete=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trackID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete=%d %s", r.code, r.body)
	}
	trash := e.jsonReq(http.MethodGet, "/api/music/tracks/trash", e.adminCookie, nil)
	trashItems := musicTestItems(t, trash.jsonMap(t))
	if len(trashItems) != 1 || trashItems[0]["id"] != trackID || trashItems[0]["streamUrl"] != "" {
		t.Fatalf("trash=%s", trash.body)
	}
	if r := e.rawReq(http.MethodGet, fmt.Sprintf("/api/music/cover/%s?size=320", trackID), e.adminCookie, nil, nil); r.code != 200 {
		t.Fatalf("trash cover=%d %s", r.code, r.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/cover/"+trackID, e.peerCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("peer trash cover=%d %s", r.code, r.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/video/"+trackID, e.adminCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("trash video=%d %s", r.code, r.body)
	}
	restore := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{"ids": []string{trackID}})
	if restore.code != 200 || musicTestInt(restore.jsonMap(t), "restored") != 1 {
		t.Fatalf("restore=%d %s", restore.code, restore.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+trackID, e.adminCookie, nil); r.code != 200 {
		t.Fatalf("restored get=%d %s", r.code, r.body)
	}
}

func TestMusicDuplicateTrashReuploadAndUploadLimits(t *testing.T) {
	e := musicTestNewEnv(t)
	buf := musicTestWAV(1, 0x1111)
	firstRes := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"visibility": "public"}, "file", "dup-a.wav", "audio/wav", buf)
	if firstRes.code != http.StatusCreated {
		t.Fatalf("first=%d %s", firstRes.code, firstRes.body)
	}
	first := firstRes.jsonMap(t)
	firstID := fmt.Sprint(first["id"])

	dupRes := e.multipartWithMime("/api/music/upload", e.peerCookie, nil, "file", "dup-b.wav", "audio/wav", buf)
	if dupRes.code != http.StatusCreated {
		t.Fatalf("peer dup=%d %s", dupRes.code, dupRes.body)
	}
	dup := dupRes.jsonMap(t)
	peerID := fmt.Sprint(dup["id"])
	if dup["duplicate"] != false || dup["id"] == firstID || dup["visibility"] != "private" || dup["ownerId"] != e.peer.ID {
		t.Fatalf("peer dup=%s", dupRes.body)
	}
	againRes := e.multipartWithMime("/api/music/upload", e.peerCookie, nil, "file", "dup-c.wav", "audio/wav", buf)
	again := againRes.jsonMap(t)
	if againRes.code != http.StatusCreated || again["duplicate"] != true || fmt.Sprint(again["id"]) != peerID {
		t.Fatalf("peer again=%s", againRes.body)
	}
	var p1, p2 string
	_ = e.db.SQL.QueryRow("SELECT path FROM music_track WHERE id = ?", firstID).Scan(&p1)
	_ = e.db.SQL.QueryRow("SELECT path FROM music_track WHERE id = ?", peerID).Scan(&p2)
	if p1 == "" || p1 != p2 {
		t.Fatalf("paths differ: %q %q", p1, p2)
	}

	// 保存公开歌曲
	saved := e.jsonReq(http.MethodPost, "/api/music/tracks/"+firstID+"/save", e.peerCookie, nil)
	if saved.code != 200 || fmt.Sprint(saved.jsonMap(t)["id"]) != peerID || saved.jsonMap(t)["ownerId"] != e.peer.ID {
		t.Fatalf("save=%d %s", saved.code, saved.body)
	}
	ownSave := e.jsonReq(http.MethodPost, "/api/music/tracks/"+firstID+"/save", e.adminCookie, nil)
	if ownSave.code != http.StatusNotFound {
		t.Fatalf("own save=%d %s", ownSave.code, ownSave.body)
	}

	// 回收站重新上传恢复原记录
	trashBuf := musicTestWAV(1, 0x4444)
	up := e.uploadTrack(e.adminCookie, 1, 0x4444, "trash.wav", nil)
	trashID := fmt.Sprint(up["id"])
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trashID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete trash=%d %s", r.code, r.body)
	}
	againTrashRes := e.multipartWithMime("/api/music/upload", e.adminCookie, nil, "file", "trash-2.wav", "audio/wav", trashBuf)
	againTrash := againTrashRes.jsonMap(t)
	if againTrashRes.code != http.StatusCreated || fmt.Sprint(againTrash["id"]) != trashID ||
		againTrash["duplicate"] != true || againTrash["restored"] != true {
		t.Fatalf("reupload=%d %s", againTrashRes.code, againTrashRes.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trashID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete again=%d %s", r.code, r.body)
	}
	var trashHash string
	_ = e.db.SQL.QueryRow("SELECT path FROM music_track WHERE id = ?", trashID).Scan(&trashHash)
	purge := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/purge", e.adminCookie, map[string]any{"ids": []string{trashID}})
	if purge.code != 200 || musicTestInt(purge.jsonMap(t), "purged") != 1 {
		t.Fatalf("purge=%d %s", purge.code, purge.body)
	}
	var refCount int
	_ = e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'music' AND owner_id = ?", trashID).Scan(&refCount)
	if refCount != 0 {
		t.Fatalf("music ref still exists: %d", refCount)
	}
	if _, err := os.Stat(e.paths.BlobPath(trashHash)); err != nil {
		t.Fatalf("blob should remain after purge: %v", err)
	}

	// 上传时直接加入歌单，重复歌曲也加入
	playlist := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "上传直入"})
	if playlist.code != http.StatusCreated {
		t.Fatalf("playlist=%d %s", playlist.code, playlist.body)
	}
	plID := fmt.Sprint(playlist.jsonMap(t)["id"])
	directBuf := musicTestWAV(1, 0x5151)
	direct := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"visibility": "public", "playlistId": plID}, "file", "direct.wav", "audio/wav", directBuf)
	if direct.code != http.StatusCreated {
		t.Fatalf("direct=%d %s", direct.code, direct.body)
	}
	directID := fmt.Sprint(direct.jsonMap(t)["id"])
	detail := e.jsonReq(http.MethodGet, "/api/music/playlists/"+plID, e.adminCookie, nil).jsonMap(t)
	plTracks := detail["tracks"].([]any)
	if len(plTracks) != 1 || plTracks[0].(map[string]any)["id"] != directID {
		t.Fatalf("playlist detail=%v", detail)
	}
	pl2 := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "重复目标"}).jsonMap(t)
	pl2ID := fmt.Sprint(pl2["id"])
	directDup := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"playlistId": pl2ID}, "file", "direct-2.wav", "audio/wav", directBuf)
	if directDup.code != http.StatusCreated || directDup.jsonMap(t)["duplicate"] != true || fmt.Sprint(directDup.jsonMap(t)["id"]) != directID {
		t.Fatalf("direct dup=%d %s", directDup.code, directDup.body)
	}
	pl2Detail := e.jsonReq(http.MethodGet, "/api/music/playlists/"+pl2ID, e.adminCookie, nil).jsonMap(t)
	if len(pl2Detail["tracks"].([]any)) != 1 {
		t.Fatalf("direct dup playlist=%v", pl2Detail)
	}
	badPL := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"playlistId": "not-a-playlist"}, "file", "badpl.wav", "audio/wav", musicTestWAV(1, 0x6161))
	musicTestExpectProblem(t, badPL, http.StatusNotFound, "歌单不存在")
	peerBadPL := e.multipartWithMime("/api/music/upload", e.peerCookie, map[string]string{"playlistId": plID}, "file", "peer-badpl.wav", "audio/wav", musicTestWAV(1, 0x6262))
	musicTestExpectProblem(t, peerBadPL, http.StatusNotFound, "歌单不存在")

	// 非法类型/缺少文件/大小限制
	badMime := e.multipartWithMime("/api/music/upload", e.adminCookie, nil, "file", "a.txt", "text/plain", []byte("hello"))
	musicTestExpectProblem(t, badMime, http.StatusBadRequest, "只支持音频文件")
	noFile := e.multipartWithMime("/api/music/upload", e.adminCookie, map[string]string{"visibility": "public"}, "", "", "", nil)
	musicTestExpectProblem(t, noFile, http.StatusBadRequest, "请选择音频文件")

	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Uploads.Music = 10
		cfg.Uploads.MusicCover = 10
		return nil
	})
	tooBig := e.multipartWithMime("/api/music/upload", e.adminCookie, nil, "file", "big.wav", "audio/wav", musicTestWAV(1, 0x7171))
	musicTestExpectProblem(t, tooBig, http.StatusBadRequest, "音频大小超过系统限制")
	coverEdit := e.multipartWithMime("/api/music/tracks/"+firstID+"/edit", e.adminCookie, nil, "cover", "cover.png", "image/png", musicTestPNG)
	musicTestExpectProblem(t, coverEdit, http.StatusBadRequest, "封面大小超过系统限制")
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Uploads.Music = 50 * config.MB
		cfg.Uploads.MusicCover = 5 * config.MB
		return nil
	})
}

func TestMusicVideoUploadServeReplaceAndDelete(t *testing.T) {
	e := musicTestNewEnv(t)
	up := e.uploadTrack(e.adminCookie, 1, 0x8101, "video-track.wav", nil)
	trackID := fmt.Sprint(up["id"])

	limit := e.jsonReq(http.MethodGet, "/api/music/video-limit", e.adminCookie, nil)
	if limit.code != 200 || musicTestInt(limit.jsonMap(t), "maxBytes") != 200*1024*1024 {
		t.Fatalf("video limit=%d %s", limit.code, limit.body)
	}

	firstMP4 := musicTestMP4(2048, 'A')
	initRes := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "mv.mp4", "size": len(firstMP4), "mime": "video/mp4",
	})
	if initRes.code != http.StatusCreated {
		t.Fatalf("init mv=%d %s", initRes.code, initRes.body)
	}
	uploadID := fmt.Sprint(initRes.jsonMap(t)["id"])
	appendRes := e.rawReq(http.MethodPatch, "/api/uploads/"+uploadID+"?offset=0", e.adminCookie, firstMP4, map[string]string{"Content-Type": "application/octet-stream"})
	if appendRes.code != 200 {
		t.Fatalf("append mv=%d %s", appendRes.code, appendRes.body)
	}
	doneRes := e.jsonReq(http.MethodPost, "/api/uploads/"+uploadID+"/complete", e.adminCookie, nil)
	if doneRes.code != 200 {
		t.Fatalf("complete mv=%d %s", doneRes.code, doneRes.body)
	}
	done := doneRes.jsonMap(t)
	if done["hasVideo"] != true || musicTestInt(done, "videoSize") != int64(len(firstMP4)) ||
		!strings.Contains(fmt.Sprint(done["videoUrl"]), "/api/music/video/"+trackID) {
		t.Fatalf("done mv=%s", doneRes.body)
	}
	var firstPath string
	if err := e.db.SQL.QueryRow("SELECT video_path FROM music_track WHERE id = ?", trackID).Scan(&firstPath); err != nil || len(firstPath) != 64 {
		t.Fatalf("video path=%q err=%v", firstPath, err)
	}
	if _, err := os.Stat(e.paths.BlobPath(firstPath)); err != nil {
		t.Fatalf("video blob missing: %v", err)
	}
	full := e.rawReq(http.MethodGet, "/api/music/video/"+trackID, e.adminCookie, nil, nil)
	if full.code != 200 || full.header.Get("Accept-Ranges") != "bytes" ||
		full.header.Get("Cache-Control") != "private, no-cache" ||
		full.header.Get("X-Content-Type-Options") != "nosniff" ||
		full.header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("video full=%d headers=%v", full.code, full.header)
	}
	partial := e.rawReq(http.MethodGet, "/api/music/video/"+trackID, e.adminCookie, nil, map[string]string{"Range": "bytes=0-99"})
	if partial.code != http.StatusPartialContent || len(partial.body) != 100 ||
		!strings.HasPrefix(partial.header.Get("Content-Range"), "bytes 0-99/") {
		t.Fatalf("video partial=%d headers=%v len=%d", partial.code, partial.header, len(partial.body))
	}
	if r := e.rawReq(http.MethodGet, "/api/music/video/"+trackID, e.managerCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("manager video=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/uploads", e.managerCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "mv.mp4", "size": 2048, "mime": "video/mp4",
	}); r.code != http.StatusForbidden {
		t.Fatalf("manager init mv=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "too-big.mp4", "size": 200*1024*1024 + 1, "mime": "video/mp4",
	}); r.code != http.StatusBadRequest {
		t.Fatalf("too big mv=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "video.avi", "size": 2048, "mime": "video/x-msvideo",
	}); r.code != http.StatusBadRequest {
		t.Fatalf("wrong ext mv=%d %s", r.code, r.body)
	}

	// 替换 MV：旧 blob 保留
	secondMP4 := musicTestMP4(4096, 'B')
	init2 := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "mv-2.mp4", "size": len(secondMP4), "mime": "video/mp4",
	})
	uploadID2 := fmt.Sprint(init2.jsonMap(t)["id"])
	if r := e.rawReq(http.MethodPatch, "/api/uploads/"+uploadID2+"?offset=0", e.adminCookie, secondMP4, map[string]string{"Content-Type": "application/octet-stream"}); r.code != 200 {
		t.Fatalf("append mv2=%d %s", r.code, r.body)
	}
	done2Res := e.jsonReq(http.MethodPost, "/api/uploads/"+uploadID2+"/complete", e.adminCookie, nil)
	if done2Res.code != 200 || musicTestInt(done2Res.jsonMap(t), "videoSize") != int64(len(secondMP4)) {
		t.Fatalf("done mv2=%d %s", done2Res.code, done2Res.body)
	}
	var secondPath string
	_ = e.db.SQL.QueryRow("SELECT video_path FROM music_track WHERE id = ?", trackID).Scan(&secondPath)
	if secondPath == firstPath || len(secondPath) != 64 {
		t.Fatalf("second path=%q first=%q", secondPath, firstPath)
	}
	if _, err := os.Stat(e.paths.BlobPath(firstPath)); err != nil {
		t.Fatalf("old mv blob should remain: %v", err)
	}

	// hasVideo 过滤与 counts.videos
	filtered := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=all&hasVideo=1&sort=created", e.adminCookie, nil)
	filteredItems := musicTestItems(t, filtered.jsonMap(t))
	if len(filteredItems) != 1 || filteredItems[0]["id"] != trackID || filteredItems[0]["hasVideo"] != true {
		t.Fatalf("hasVideo=%s", filtered.body)
	}
	counts := e.jsonReq(http.MethodGet, "/api/music/tracks/counts", e.adminCookie, nil).jsonMap(t)
	if musicTestInt(counts, "videos") != 1 {
		t.Fatalf("counts=%v", counts)
	}

	del := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trackID+"/video", e.adminCookie, nil)
	if del.code != 200 || del.jsonMap(t)["hasVideo"] != false || musicTestInt(del.jsonMap(t), "videoSize") != 0 {
		t.Fatalf("remove video=%d %s", del.code, del.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/video/"+trackID, e.adminCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("video after remove=%d %s", r.code, r.body)
	}
	if _, err := os.Stat(e.paths.BlobPath(secondPath)); err != nil {
		t.Fatalf("removed mv blob should remain: %v", err)
	}

	// 动态配置上限
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Uploads.MusicVideo = 300 * config.MB
		return nil
	})
	dynLimit := e.jsonReq(http.MethodGet, "/api/music/video-limit", e.adminCookie, nil)
	if musicTestInt(dynLimit.jsonMap(t), "maxBytes") != 300*config.MB {
		t.Fatalf("dyn limit=%s", dynLimit.body)
	}
	dynInit := e.jsonReq(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "music-video", "trackId": trackID, "name": "dynamic.mp4", "size": 250 * config.MB, "mime": "video/mp4",
	})
	if dynInit.code != http.StatusCreated {
		t.Fatalf("dyn init=%d %s", dynInit.code, dynInit.body)
	}
	dynID := fmt.Sprint(dynInit.jsonMap(t)["id"])
	if r := e.jsonReq(http.MethodDelete, "/api/uploads/"+dynID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("abort dyn=%d %s", r.code, r.body)
	}
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Uploads.MusicVideo = 200 * config.MB
		return nil
	})
}

func TestMusicFavoritesPlaybackBatchAndDeleteSequel(t *testing.T) {
	e := musicTestNewEnv(t)
	first := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9101, "first.wav", map[string]string{"visibility": "public"})["id"])
	second := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9102, "second.wav", map[string]string{"visibility": "public"})["id"])
	third := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9103, "third.wav", nil)["id"])

	// 收藏按用户隔离
	favRes := e.jsonReq(http.MethodPatch, "/api/music/tracks/"+second+"/favorite", e.peerCookie, map[string]any{"favorite": true})
	if favRes.code != 200 || favRes.jsonMap(t)["favorite"] != true {
		t.Fatalf("favorite=%d %s", favRes.code, favRes.body)
	}
	if adminView := e.jsonReq(http.MethodGet, "/api/music/tracks/"+second, e.adminCookie, nil); adminView.jsonMap(t)["favorite"] != false {
		t.Fatalf("admin favorite leaked: %s", adminView.body)
	}

	batchFav := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/favorite", e.adminCookie, map[string]any{
		"ids": []string{first, second}, "favorite": true,
	})
	if batchFav.code != 200 || musicTestInt(batchFav.jsonMap(t), "updated") != 2 {
		t.Fatalf("batch fav=%d %s", batchFav.code, batchFav.body)
	}
	favList := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=favorites", e.adminCookie, nil)
	if favItems := musicTestItems(t, favList.jsonMap(t)); len(favItems) != 2 {
		t.Fatalf("favorites list=%s", favList.body)
	}
	favPage1 := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=favorites&limit=1", e.adminCookie, nil).jsonMap(t)
	cursor1, _ := favPage1["nextCursor"].(string)
	if len(musicTestItems(t, favPage1)) != 1 || cursor1 == "" {
		t.Fatalf("favorites page1=%v", favPage1)
	}
	favPage2 := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=favorites&limit=1&cursor="+cursor1, e.adminCookie, nil).jsonMap(t)
	if len(musicTestItems(t, favPage2)) != 1 || favPage2["nextCursor"] != nil {
		t.Fatalf("favorites page2=%v", favPage2)
	}

	// 批量可见性
	pub := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{second, third}, "visibility": "public",
	})
	if pub.code != 200 || musicTestInt(pub.jsonMap(t), "updated") != 2 || musicTestInt(pub.jsonMap(t), "skipped") != 0 {
		t.Fatalf("batch vis pub=%d %s", pub.code, pub.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+third, e.peerCookie, nil); r.code != 200 {
		t.Fatalf("peer public track=%d %s", r.code, r.body)
	}
	priv := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{second, third}, "visibility": "private",
	})
	if priv.code != 200 || musicTestInt(priv.jsonMap(t), "updated") != 2 {
		t.Fatalf("batch vis priv=%d %s", priv.code, priv.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+third, e.peerCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("peer private track=%d %s", r.code, r.body)
	}

	// 批量上限
	many := make([]string, 5001)
	for i := range many {
		many[i] = id.New()
	}
	overBulk := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/favorite", e.adminCookie, map[string]any{"ids": many, "favorite": true})
	musicTestExpectProblem(t, overBulk, http.StatusBadRequest, "5000")

	// 播放状态
	put := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{
		"trackId": second, "queue": []string{first, second, third}, "position": 12.5, "playing": true,
		"repeat": "all", "shuffle": false, "deviceId": "device-a", "deviceName": "桌面客户端",
	})
	if put.code != 200 {
		t.Fatalf("put playback=%d %s", put.code, put.body)
	}
	state := put.jsonMap(t)
	if fmt.Sprint(state["track"].(map[string]any)["id"]) != second ||
		len(state["queue"].([]any)) != 3 || state["position"].(float64) != 12.5 ||
		state["playing"] != true || state["deviceName"] != "桌面客户端" {
		t.Fatalf("state=%s", put.body)
	}
	loaded := e.jsonReq(http.MethodGet, "/api/music/playback", e.adminCookie, nil).jsonMap(t)
	if fmt.Sprint(loaded["track"].(map[string]any)["id"]) != second || loaded["position"].(float64) != 12.5 {
		t.Fatalf("loaded=%v", loaded)
	}
	peerState := e.jsonReq(http.MethodGet, "/api/music/playback", e.peerCookie, nil).jsonMap(t)
	if peerState["track"] != nil || len(peerState["queue"].([]any)) != 0 {
		t.Fatalf("peer playback=%v", peerState)
	}
	ignored := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{
		"trackId": second, "queue": []string{second}, "position": 20, "playing": false, "deviceId": "device-b", "deviceName": "手机客户端",
	}).jsonMap(t)
	if ignored["deviceId"] != "device-a" || ignored["playing"] != true || ignored["position"].(float64) != 12.5 {
		t.Fatalf("ignored=%v", ignored)
	}
	paused := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{
		"trackId": second, "queue": []string{second}, "position": 20, "playing": false,
		"deviceId": "device-b", "deviceName": "手机客户端", "claim": true,
	}).jsonMap(t)
	if paused["playing"] != false || paused["deviceId"] != "device-b" {
		t.Fatalf("paused=%v", paused)
	}
	// 过期心跳按暂停处理
	if _, err := e.db.SQL.Exec("UPDATE music_playback SET playing = 1, updated_at = ? WHERE user_id = ?", 1, e.admin.ID); err != nil {
		t.Fatal(err)
	}
	stale := e.jsonReq(http.MethodGet, "/api/music/playback", e.adminCookie, nil).jsonMap(t)
	if stale["playing"] != false {
		t.Fatalf("stale=%v", stale)
	}

	// 队列上限与远程离线
	overQueue := make([]string, 2001)
	for i := range overQueue {
		overQueue[i] = id.New()
	}
	rejected := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{"queue": overQueue, "deviceId": "test-device"})
	musicTestExpectProblem(t, rejected, http.StatusBadRequest, "播放队列数量超出上限")
	accepted := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{"queue": []string{third}, "deviceId": "test-device", "claim": true})
	if accepted.code != 200 || len(accepted.jsonMap(t)["queue"].([]any)) != 1 {
		t.Fatalf("accepted queue=%d %s", accepted.code, accepted.body)
	}
	devices := e.jsonReq(http.MethodGet, "/api/music/devices", e.adminCookie, nil)
	if devices.code != 200 || len(devices.jsonMap(t)["items"].([]any)) != 0 {
		t.Fatalf("devices=%d %s", devices.code, devices.body)
	}
	remote := e.jsonReq(http.MethodPost, "/api/music/remote", e.adminCookie, map[string]any{
		"targetDeviceId": "offline-device", "fromDeviceId": "test-controller",
		"fromDeviceName": "测试控制器", "command": map[string]any{"type": "play"},
	})
	musicTestExpectProblem(t, remote, http.StatusConflict, "目标客户端不在线")

	// 删除歌曲后同步播放队列
	d1 := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9201, "d1.wav", nil)["id"])
	d2 := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9202, "d2.wav", nil)["id"])
	d3 := fmt.Sprint(e.uploadTrack(e.adminCookie, 1, 0x9203, "d3.wav", nil)["id"])
	set := e.jsonReq(http.MethodPut, "/api/music/playback", e.adminCookie, map[string]any{
		"trackId": d2, "queue": []string{d1, d2, d3}, "position": 10, "playing": true,
		"repeat": "all", "shuffle": false, "deviceId": "delete-device", "deviceName": "删除测试端", "claim": true,
	})
	if set.code != 200 {
		t.Fatalf("set playback=%d %s", set.code, set.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+d1, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete d1=%d %s", r.code, r.body)
	}
	after1 := e.jsonReq(http.MethodGet, "/api/music/playback", e.adminCookie, nil).jsonMap(t)
	q1 := after1["queue"].([]any)
	if fmt.Sprint(after1["track"].(map[string]any)["id"]) != d2 || len(q1) != 2 ||
		after1["position"].(float64) != 10 || after1["playing"] != true {
		t.Fatalf("after delete d1=%v", after1)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+d2, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete d2=%d %s", r.code, r.body)
	}
	after2 := e.jsonReq(http.MethodGet, "/api/music/playback", e.adminCookie, nil).jsonMap(t)
	q2 := after2["queue"].([]any)
	if fmt.Sprint(after2["track"].(map[string]any)["id"]) != d3 || len(q2) != 1 ||
		after2["position"].(float64) != 0 || after2["playing"] != true {
		t.Fatalf("after delete d2=%v", after2)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+d3, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete d3=%d %s", r.code, r.body)
	}
	// 批量删除
	if r := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/delete", e.adminCookie, map[string]any{"ids": []string{first, second}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "removed") != 2 {
		t.Fatalf("batch delete=%d %s", r.code, r.body)
	}
}

func TestMusicPlaylistsCursorOrderingTrashAndCopy(t *testing.T) {
	e := musicTestNewEnv(t)
	tracks := make([]string, 0, 4)
	for i, seed := range []uint32{0xa1, 0xa2, 0xa3, 0xa4} {
		tr := e.uploadTrack(e.adminCookie, 1, seed, fmt.Sprintf("t%d.wav", i), nil)
		tracks = append(tracks, fmt.Sprint(tr["id"]))
	}
	// 给第 1、3 首设置封面
	for _, idx := range []int{0, 2} {
		res := e.multipartWithMime("/api/music/tracks/"+tracks[idx]+"/edit", e.adminCookie, map[string]string{"title": fmt.Sprintf("歌曲%d", idx)}, "cover", "c.png", "image/png", musicTestPNG)
		if res.code != 200 {
			t.Fatalf("edit cover=%d %s", res.code, res.body)
		}
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{tracks[0]}, "visibility": "public",
	}); r.code != 200 {
		t.Fatalf("publish playlist source track=%d %s", r.code, r.body)
	}
	// 游标分页 sort recent/title/artist/album
	head := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=mine&limit=2&sort=recent", e.adminCookie, nil).jsonMap(t)
	nextCursor, _ := head["nextCursor"].(string)
	if nextCursor == "" || len(musicTestItems(t, head)) != 2 {
		t.Fatalf("track page head=%v", head)
	}
	tail := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=mine&limit=2&sort=recent&cursor="+nextCursor, e.adminCookie, nil).jsonMap(t)
	if len(musicTestItems(t, tail)) != 2 || tail["nextCursor"] != nil {
		t.Fatalf("track page tail=%v", tail)
	}
	for _, sortValue := range []string{"title", "artist", "album"} {
		h := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=mine&limit=2&sort="+sortValue, e.adminCookie, nil).jsonMap(t)
		c, _ := h["nextCursor"].(string)
		if c == "" {
			t.Fatalf("sort %s head=%v", sortValue, h)
		}
		tl := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=mine&limit=2&sort="+sortValue+"&cursor="+c, e.adminCookie, nil).jsonMap(t)
		if len(musicTestItems(t, tl)) != 2 {
			t.Fatalf("sort %s tail=%v", sortValue, tl)
		}
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/tracks?cursor=broken", e.adminCookie, nil); r.code != http.StatusBadRequest {
		t.Fatalf("broken cursor=%d %s", r.code, r.body)
	}

	// 歌单创建、公开、收藏、复制、权限
	createdRes := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "测试歌单"})
	if createdRes.code != http.StatusCreated {
		t.Fatalf("create playlist=%d %s", createdRes.code, createdRes.body)
	}
	created := createdRes.jsonMap(t)
	playlistID := fmt.Sprint(created["id"])
	if created["visibility"] != "private" || musicTestInt(created, "trackCount") != 0 {
		t.Fatalf("created playlist=%s", createdRes.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/tracks", e.adminCookie, map[string]any{"trackId": tracks[0]}); r.code != 200 {
		t.Fatalf("add track=%d %s", r.code, r.body)
	}
	privateTracks := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID+"/tracks", e.adminCookie, nil)
	if len(musicTestItems(t, privateTracks.jsonMap(t))) != 1 {
		t.Fatalf("private tracks=%s", privateTracks.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID, e.peerCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("peer private playlist=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID+"/tracks", e.peerCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("peer private playlist tracks=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/tracks", e.peerCookie, map[string]any{"trackId": tracks[0]}); r.code != http.StatusNotFound {
		t.Fatalf("peer add private=%d %s", r.code, r.body)
	}
	pub := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+playlistID, e.adminCookie, map[string]any{"visibility": "public"})
	if pub.code != 200 || pub.jsonMap(t)["visibility"] != "public" {
		t.Fatalf("publish playlist=%d %s", pub.code, pub.body)
	}
	detailRes := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID, e.peerCookie, nil)
	detail := detailRes.jsonMap(t)
	plObj := detail["playlist"].(map[string]any)
	if detailRes.code != 200 || plObj["visibility"] != "public" || plObj["ownerId"] != e.admin.ID ||
		len(detail["tracks"].([]any)) != 1 || !strings.Contains(fmt.Sprint(plObj["coverUrl"]), "/api/music/cover/"+tracks[0]) {
		t.Fatalf("public detail=%s", detailRes.body)
	}
	fav := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/favorite", e.peerCookie, map[string]any{"favorite": true})
	if fav.code != 200 || fav.jsonMap(t)["favorite"] != true {
		t.Fatalf("favorite playlist=%d %s", fav.code, fav.body)
	}
	pubList := e.jsonReq(http.MethodGet, "/api/music/playlists/public", e.peerCookie, nil).jsonMap(t)
	found := false
	for _, item := range musicTestItems(t, pubList) {
		if item["id"] == playlistID {
			found = item["favorite"] == true && musicTestInt(item, "favoriteCount") == 1
		}
	}
	if !found {
		t.Fatalf("public list missing favorite=%v", pubList)
	}
	favList := e.jsonReq(http.MethodGet, "/api/music/playlists/favorites", e.peerCookie, nil).jsonMap(t)
	if musicTestInt(favList, "total") != 1 {
		t.Fatalf("favorite playlists=%v", favList)
	}
	peerCounts := e.jsonReq(http.MethodGet, "/api/music/tracks/counts", e.peerCookie, nil).jsonMap(t)
	if musicTestInt(peerCounts, "favoritePlaylists") != 1 {
		t.Fatalf("peer counts=%v", peerCounts)
	}
	ownPublic := e.jsonReq(http.MethodGet, "/api/music/playlists/public", e.adminCookie, nil).jsonMap(t)
	if len(musicTestItems(t, ownPublic)) != 0 {
		t.Fatalf("own public list=%v", ownPublic)
	}
	copiedRes := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/copy", e.peerCookie, map[string]any{})
	if copiedRes.code != http.StatusCreated {
		t.Fatalf("copy playlist=%d %s", copiedRes.code, copiedRes.body)
	}
	copied := copiedRes.jsonMap(t)
	copiedID := fmt.Sprint(copied["id"])
	if copied["visibility"] != "private" {
		t.Fatalf("copied=%s", copiedRes.body)
	}
	copiedTracks := e.jsonReq(http.MethodGet, "/api/music/playlists/"+copiedID+"/tracks", e.peerCookie, nil)
	if len(musicTestItems(t, copiedTracks.jsonMap(t))) != 1 {
		t.Fatalf("copied tracks=%s", copiedTracks.body)
	}
	// 取消公开后不可见
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+playlistID, e.adminCookie, map[string]any{"visibility": "private"}); r.code != 200 {
		t.Fatalf("hide playlist=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID, e.peerCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("peer hidden playlist=%d %s", r.code, r.body)
	}
	if got := e.jsonReq(http.MethodGet, "/api/music/playlists/favorites", e.peerCookie, nil).jsonMap(t); musicTestInt(got, "total") != 0 {
		t.Fatalf("favorite hidden list=%v", got)
	}

	// 歌单游标分页
	createdIDs := []string{}
	for i := 0; i < 5; i++ {
		r := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": fmt.Sprintf("分页歌单 %d", i), "visibility": "public"})
		idValue := fmt.Sprint(r.jsonMap(t)["id"])
		createdIDs = append(createdIDs, idValue)
	}
	walked := []string{}
	cursorValue := ""
	for i := 0; i < 40; i++ {
		url := "/api/music/playlists?limit=2"
		if cursorValue != "" {
			url += "&cursor=" + cursorValue
		}
		page := e.jsonReq(http.MethodGet, url, e.adminCookie, nil).jsonMap(t)
		for _, item := range musicTestItems(t, page) {
			walked = append(walked, fmt.Sprint(item["id"]))
		}
		next, _ := page["nextCursor"].(string)
		if next == "" {
			break
		}
		cursorValue = next
	}
	seen := map[string]bool{}
	for _, w := range walked {
		if seen[w] {
			t.Fatalf("duplicate playlist in cursor walk: %v", walked)
		}
		seen[w] = true
	}
	for _, idValue := range createdIDs {
		if !seen[idValue] {
			t.Fatalf("playlist %s missing from walk %v", idValue, walked)
		}
	}
	for _, idValue := range createdIDs {
		if r := e.jsonReq(http.MethodPost, "/api/music/playlists/"+idValue+"/favorite", e.peerCookie, map[string]any{"favorite": true}); r.code != 200 {
			t.Fatalf("favorite created playlist=%d %s", r.code, r.body)
		}
	}
	favWalked := []string{}
	cursorValue = ""
	for i := 0; i < 10; i++ {
		url := "/api/music/playlists/favorites?limit=2"
		if cursorValue != "" {
			url += "&cursor=" + cursorValue
		}
		page := e.jsonReq(http.MethodGet, url, e.peerCookie, nil).jsonMap(t)
		for _, item := range musicTestItems(t, page) {
			favWalked = append(favWalked, fmt.Sprint(item["id"]))
		}
		next, _ := page["nextCursor"].(string)
		if next == "" {
			break
		}
		cursorValue = next
	}
	if len(favWalked) != 5 {
		t.Fatalf("favorite walk=%v", favWalked)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists?cursor=broken", e.adminCookie, nil); r.code != http.StatusBadRequest {
		t.Fatalf("broken playlist cursor=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/favorites?cursor=broken", e.peerCookie, nil); r.code != http.StatusBadRequest {
		t.Fatalf("broken favorite cursor=%d %s", r.code, r.body)
	}

	// 批量修改歌单可见性并删除
	p1 := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "批量一"}).jsonMap(t)["id"])
	p2 := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "批量二"}).jsonMap(t)["id"])
	pubBatch := e.jsonReq(http.MethodPost, "/api/music/playlists/batch/visibility", e.adminCookie, map[string]any{"ids": []string{p1, p2}, "visibility": "public"})
	if pubBatch.code != 200 || musicTestInt(pubBatch.jsonMap(t), "updated") != 2 || musicTestInt(pubBatch.jsonMap(t), "skipped") != 0 {
		t.Fatalf("playlist batch vis=%d %s", pubBatch.code, pubBatch.body)
	}
	peerPL := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.peerCookie, map[string]any{"name": "别人的歌单"}).jsonMap(t)["id"])
	denied := e.jsonReq(http.MethodPost, "/api/music/playlists/batch/visibility", e.adminCookie, map[string]any{"ids": []string{p1, peerPL}, "visibility": "private"})
	if denied.code != 200 || musicTestInt(denied.jsonMap(t), "updated") != 1 || musicTestInt(denied.jsonMap(t), "skipped") != 1 {
		t.Fatalf("playlist batch denied=%d %s", denied.code, denied.body)
	}
	removedBatch := e.jsonReq(http.MethodPost, "/api/music/playlists/batch/delete", e.adminCookie, map[string]any{"ids": []string{p1, p2, peerPL}})
	if removedBatch.code != 200 || musicTestInt(removedBatch.jsonMap(t), "removed") != 2 || musicTestInt(removedBatch.jsonMap(t), "skipped") != 1 {
		t.Fatalf("playlist batch delete=%d %s", removedBatch.code, removedBatch.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/playlists/"+peerPL, e.peerCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("peer delete playlist=%d %s", r.code, r.body)
	}

	// 歌单内歌曲排序、封面和批量拖动
	listPL := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "排序歌单"}).jsonMap(t)["id"])
	added := e.jsonReq(http.MethodPost, "/api/music/playlists/"+listPL+"/tracks/batch", e.adminCookie, map[string]any{"ids": tracks[:3]})
	if added.code != 200 || musicTestInt(added.jsonMap(t), "added") != 3 || musicTestInt(added.jsonMap(t), "skipped") != 0 {
		t.Fatalf("batch add=%d %s", added.code, added.body)
	}
	againAdd := e.jsonReq(http.MethodPost, "/api/music/playlists/"+listPL+"/tracks/batch", e.adminCookie, map[string]any{"ids": []string{tracks[0], tracks[2]}})
	if musicTestInt(againAdd.jsonMap(t), "added") != 0 || musicTestInt(againAdd.jsonMap(t), "skipped") != 2 {
		t.Fatalf("again batch add=%s", againAdd.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+listPL, e.adminCookie, nil).jsonMap(t)
	// 用辅助转换读取 tracks
	plTrackIDs := func(detail map[string]any) []string {
		raw := detail["tracks"].([]any)
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			out = append(out, fmt.Sprint(item.(map[string]any)["id"]))
		}
		return out
	}
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, tracks[:3]) {
		t.Fatalf("detail order=%v", got)
	}
	if !strings.Contains(fmt.Sprint(detail["playlist"].(map[string]any)["coverUrl"]), "/api/music/cover/"+tracks[0]) {
		t.Fatalf("cover pl=%v", detail["playlist"])
	}
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+listPL+"/tracks/"+tracks[2]+"/position", e.adminCookie, map[string]any{"beforeId": tracks[0]}); r.code != 200 {
		t.Fatalf("move track=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+listPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[2], tracks[0], tracks[1]}) {
		t.Fatalf("order after move=%v", got)
	}
	if !strings.Contains(fmt.Sprint(detail["playlist"].(map[string]any)["coverUrl"]), "/api/music/cover/"+tracks[2]) {
		t.Fatalf("cover after move=%v", detail["playlist"])
	}
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+listPL+"/tracks/"+tracks[2]+"/position", e.adminCookie, map[string]any{"afterId": tracks[1]}); r.code != 200 {
		t.Fatalf("move track end=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+listPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, tracks[:3]) {
		t.Fatalf("order after move end=%v", got)
	}
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+listPL+"/tracks/"+tracks[0]+"/position", e.adminCookie, map[string]any{"afterId": tracks[2]}); r.code != 200 {
		t.Fatalf("move track last=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+listPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[1], tracks[2], tracks[0]}) {
		t.Fatalf("order after move last=%v", got)
	}
	if detail["playlist"].(map[string]any)["coverUrl"] != "" {
		t.Fatalf("first track no cover expected empty coverUrl, got=%v", detail["playlist"])
	}
	// 拖到自己身上忽略
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+listPL+"/tracks/"+tracks[1]+"/position", e.adminCookie, map[string]any{"beforeId": tracks[1]}); r.code != 200 {
		t.Fatalf("self move=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+listPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[1], tracks[2], tracks[0]}) {
		t.Fatalf("order after self move=%v", got)
	}

	// 新加入歌曲置顶，批量保持传入顺序
	topPL := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "置顶歌单"}).jsonMap(t)["id"])
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+topPL+"/tracks", e.adminCookie, map[string]any{"trackId": tracks[0]})
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+topPL+"/tracks/batch", e.adminCookie, map[string]any{"ids": []string{tracks[1], tracks[2]}})
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+topPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[1], tracks[2], tracks[0]}) {
		t.Fatalf("top order=%v", got)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/playlists/"+topPL+"/tracks/"+tracks[1], e.adminCookie, nil); r.code != 200 {
		t.Fatalf("remove track=%d %s", r.code, r.body)
	}
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+topPL+"/tracks", e.adminCookie, map[string]any{"trackId": tracks[1]})
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+topPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[1], tracks[2], tracks[0]}) {
		t.Fatalf("re-add order=%v", got)
	}

	// 批量拖动 position
	batchPL := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "拖动排序歌单"}).jsonMap(t)["id"])
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+batchPL+"/tracks/batch", e.adminCookie, map[string]any{"ids": tracks})
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+batchPL+"/tracks/position", e.adminCookie, map[string]any{"ids": []string{tracks[3], tracks[1], tracks[1]}}); r.code != 200 {
		t.Fatalf("batch position=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+batchPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[0], tracks[2], tracks[3], tracks[1]}) {
		t.Fatalf("batch position order=%v", got)
	}
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+batchPL+"/tracks/position", e.adminCookie, map[string]any{"ids": []string{tracks[1], tracks[0]}, "afterId": tracks[3]}); r.code != 200 {
		t.Fatalf("batch position anchor=%d %s", r.code, r.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+batchPL, e.adminCookie, nil).jsonMap(t)
	if got := plTrackIDs(detail); !musicTestEqualStrings(got, []string{tracks[2], tracks[3], tracks[1], tracks[0]}) {
		t.Fatalf("batch anchor order=%v", got)
	}
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+batchPL+"/tracks/position", e.adminCookie, map[string]any{"ids": []string{tracks[2], id.New()}}); r.code != http.StatusNotFound {
		t.Fatalf("batch position missing=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/"+listPL+"/tracks/batch-remove", e.adminCookie, map[string]any{"ids": []string{tracks[0], tracks[1]}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "removed") != 2 {
		t.Fatalf("batch remove=%d %s", r.code, r.body)
	}

	// 歌单拖拽排序
	ordPLs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		r := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": fmt.Sprintf("排序歌单%d", i)})
		ordPLs = append(ordPLs, fmt.Sprint(r.jsonMap(t)["id"]))
	}
	a, b, c := ordPLs[0], ordPLs[1], ordPLs[2]
	if r := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+c+"/position", e.adminCookie, map[string]any{"beforeId": a}); r.code != 200 {
		t.Fatalf("position playlist=%d %s", r.code, r.body)
	}
	allOwn := musicTestIDs(musicTestItems(t, e.jsonReq(http.MethodGet, "/api/music/playlists?pageSize=500", e.adminCookie, nil).jsonMap(t)))
	idx := func(list []string, value string) int {
		for i, item := range list {
			if item == value {
				return i
			}
		}
		return -1
	}
	if !(idx(allOwn, c) < idx(allOwn, a) && idx(allOwn, a) < idx(allOwn, b)) {
		t.Fatalf("playlist order before=%v", allOwn)
	}
	_ = e.jsonReq(http.MethodPatch, "/api/music/playlists/"+c+"/position", e.adminCookie, map[string]any{"afterId": b})
	allOwn = musicTestIDs(musicTestItems(t, e.jsonReq(http.MethodGet, "/api/music/playlists?pageSize=500", e.adminCookie, nil).jsonMap(t)))
	if !(idx(allOwn, a) < idx(allOwn, b) && idx(allOwn, b) < idx(allOwn, c)) {
		t.Fatalf("playlist order after=%v", allOwn)
	}

	// 回收站：歌曲与歌单独立恢复/彻底删除
	trashTrack := e.uploadTrack(e.adminCookie, 1, 0xb1, "trash-count.wav", nil)
	trashTrackID := fmt.Sprint(trashTrack["id"])
	trashPLRes := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "回收站歌单"})
	trashPLID := fmt.Sprint(trashPLRes.jsonMap(t)["id"])
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+trashPLID+"/tracks", e.adminCookie, map[string]any{"trackId": trashTrackID})
	beforeCounts := e.jsonReq(http.MethodGet, "/api/music/tracks/counts", e.adminCookie, nil).jsonMap(t)
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trashTrackID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete trash track=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/playlists/"+trashPLID, e.adminCookie, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete trash playlist=%d %s", r.code, r.body)
	}
	afterDeleteCounts := e.jsonReq(http.MethodGet, "/api/music/tracks/counts", e.adminCookie, nil).jsonMap(t)
	if musicTestInt(afterDeleteCounts, "trashTracks") != musicTestInt(beforeCounts, "trashTracks")+1 ||
		musicTestInt(afterDeleteCounts, "trashPlaylists") != musicTestInt(beforeCounts, "trashPlaylists")+1 {
		t.Fatalf("counts after delete=%v before=%v", afterDeleteCounts, beforeCounts)
	}
	trashPLList := e.jsonReq(http.MethodGet, "/api/music/playlists/trash", e.adminCookie, nil).jsonMap(t)
	if len(musicTestItems(t, trashPLList)) == 0 {
		t.Fatalf("playlist trash empty")
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/restore", e.peerCookie, map[string]any{"ids": []string{trashPLID}}); r.code != http.StatusNotFound {
		t.Fatalf("peer restore admin playlist=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{"ids": []string{trashTrackID}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "restored") != 1 {
		t.Fatalf("restore track=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/restore", e.adminCookie, map[string]any{"ids": []string{trashPLID}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "restored") != 1 {
		t.Fatalf("restore playlist=%d %s", r.code, r.body)
	}
	restoredDetail := e.jsonReq(http.MethodGet, "/api/music/playlists/"+trashPLID, e.adminCookie, nil).jsonMap(t)
	if len(restoredDetail["tracks"].([]any)) != 1 {
		t.Fatalf("restored playlist tracks=%v", restoredDetail)
	}
	// 彻底删除歌单后歌曲回收站独立
	_ = e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trashTrackID, e.adminCookie, nil)
	_ = e.jsonReq(http.MethodDelete, "/api/music/playlists/"+trashPLID, e.adminCookie, nil)
	if r := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/purge", e.adminCookie, map[string]any{"ids": []string{trashPLID}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "purged") != 1 {
		t.Fatalf("purge playlist=%d %s", r.code, r.body)
	}
	trashTracks := e.jsonReq(http.MethodGet, "/api/music/tracks/trash", e.adminCookie, nil).jsonMap(t)
	foundTrashTrack := false
	for _, item := range musicTestItems(t, trashTracks) {
		if item["id"] == trashTrackID {
			foundTrashTrack = true
		}
	}
	if !foundTrashTrack {
		t.Fatalf("track trash should remain after playlist purge")
	}
	if r := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/purge", e.adminCookie, map[string]any{"ids": []string{trashTrackID}}); r.code != 200 ||
		musicTestInt(r.jsonMap(t), "purged") != 1 {
		t.Fatalf("purge track=%d %s", r.code, r.body)
	}
	// 清空回收站
	emptyT := e.uploadTrack(e.adminCookie, 1, 0xb2, "empty-trash.wav", nil)
	emptyTID := fmt.Sprint(emptyT["id"])
	emptyPLID := fmt.Sprint(e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "清空歌单"}).jsonMap(t)["id"])
	_ = e.jsonReq(http.MethodDelete, "/api/music/tracks/"+emptyTID, e.adminCookie, nil)
	_ = e.jsonReq(http.MethodDelete, "/api/music/playlists/"+emptyPLID, e.adminCookie, nil)
	trackEmpty := e.jsonReq(http.MethodDelete, "/api/music/tracks/trash", e.adminCookie, nil)
	if trackEmpty.code != 200 || musicTestInt(trackEmpty.jsonMap(t), "purged") < 1 {
		t.Fatalf("empty track trash=%d %s", trackEmpty.code, trackEmpty.body)
	}
	plEmpty := e.jsonReq(http.MethodDelete, "/api/music/playlists/trash", e.adminCookie, nil)
	if plEmpty.code != 200 || musicTestInt(plEmpty.jsonMap(t), "purged") < 1 {
		t.Fatalf("empty playlist trash=%d %s", plEmpty.code, plEmpty.body)
	}
}

func TestMusicSuperadminCannotManageOtherUsersContent(t *testing.T) {
	e := musicTestNewEnv(t)

	privateTrack := e.uploadTrack(e.peerCookie, 1, 0xd101, "peer-private.wav", map[string]string{"visibility": "private"})
	publicTrack := e.uploadTrack(e.peerCookie, 1, 0xd102, "peer-public.wav", map[string]string{"visibility": "public"})
	privateID := fmt.Sprint(privateTrack["id"])
	publicID := fmt.Sprint(publicTrack["id"])

	if r := e.jsonReq(http.MethodGet, "/api/music/tracks/"+privateID, e.adminCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("superadmin get other private track=%d %s", r.code, r.body)
	}
	if r := e.rawReq(http.MethodGet, "/api/music/stream/"+privateID, e.adminCookie, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("superadmin stream other private track=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+privateID, e.adminCookie, nil); r.code != http.StatusForbidden {
		t.Fatalf("superadmin delete other private track=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+publicID, e.adminCookie, nil); r.code != http.StatusForbidden {
		t.Fatalf("superadmin delete other public track=%d %s", r.code, r.body)
	}
	listAll := e.jsonReq(http.MethodGet, "/api/music/tracks?scope=all&pageSize=200", e.adminCookie, nil)
	ids := musicTestIDs(musicTestItems(t, listAll.jsonMap(t)))
	for _, idValue := range ids {
		if idValue == privateID {
			t.Fatalf("superadmin all list leaked other private track: %v", ids)
		}
	}
	foundPublic := false
	for _, idValue := range ids {
		if idValue == publicID {
			foundPublic = true
		}
	}
	if !foundPublic {
		t.Fatalf("superadmin all list should still show public track: %v", ids)
	}

	plRes := e.jsonReq(http.MethodPost, "/api/music/playlists", e.peerCookie, map[string]any{"name": "Peer Private", "visibility": "private"})
	if plRes.code != http.StatusCreated {
		t.Fatalf("create peer playlist=%d %s", plRes.code, plRes.body)
	}
	playlistID := fmt.Sprint(plRes.jsonMap(t)["id"])
	_ = e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/tracks", e.peerCookie, map[string]any{"trackId": privateID})
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID, e.adminCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("superadmin get other private playlist=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID+"/tracks", e.adminCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("superadmin list other private playlist tracks=%d %s", r.code, r.body)
	}
	if r := e.jsonReq(http.MethodDelete, "/api/music/playlists/"+playlistID, e.adminCookie, nil); r.code != http.StatusNotFound {
		t.Fatalf("superadmin delete other playlist=%d %s", r.code, r.body)
	}

	// Batch visibility and trash restore/purge only affect own content.
	vis := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{privateID}, "visibility": "public",
	})
	if vis.code != http.StatusOK || musicTestInt(vis.jsonMap(t), "updated") != 0 || musicTestInt(vis.jsonMap(t), "skipped") != 1 {
		t.Fatalf("superadmin batch visibility other=%d %s", vis.code, vis.body)
	}
	del := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+privateID, e.peerCookie, nil)
	if del.code != http.StatusNoContent {
		t.Fatalf("peer delete own track=%d %s", del.code, del.body)
	}
	restore := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{"ids": []string{privateID}})
	if restore.code != http.StatusNotFound {
		t.Fatalf("superadmin restore other track=%d %s", restore.code, restore.body)
	}
	purge := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/purge", e.adminCookie, map[string]any{"ids": []string{privateID}})
	if purge.code != http.StatusOK || musicTestInt(purge.jsonMap(t), "purged") != 0 {
		t.Fatalf("superadmin purge other track=%d %s", purge.code, purge.body)
	}
	// Other user's track is still recoverable by its owner.
	peerRestore := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.peerCookie, map[string]any{"ids": []string{privateID}})
	if peerRestore.code != http.StatusOK || musicTestInt(peerRestore.jsonMap(t), "restored") != 1 {
		t.Fatalf("peer restore own track=%d %s", peerRestore.code, peerRestore.body)
	}
}

func musicTestSeedTracks(t *testing.T, e *musicTestEnv, count int, prefix string) []string {
	t.Helper()
	ctx := context.Background()
	now := int64(1_700_000_000_000)
	ids := make([]string, 0, count)
	tx, err := e.db.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		trackID := id.New()
		ids = append(ids, trackID)
		title := fmt.Sprintf("%s %d", prefix, i)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO music_track
			 (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
			  lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, 1, ?, '', '', 0, '', 'private', 1, ?, ?, ?, ?, ?)`,
			trackID, e.admin.ID, title, prefix+" 艺人", prefix+" 专辑",
			fmt.Sprintf("bulk/%s/%s.mp3", prefix, trackID), title, title, title, now+int64(i), now+int64(i)); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestMusicBulkOrderingVisibilityAndDynamicBulkLimit(t *testing.T) {
	e := musicTestNewEnv(t)
	trackIDs := musicTestSeedTracks(t, e, 520, "批量顺序")
	ordered := make([]string, 0, len(trackIDs))
	for i := len(trackIDs) - 1; i >= 0; i-- {
		ordered = append(ordered, trackIDs[i])
	}
	payload := make([]string, 0, 522)
	payload = append(payload, ordered[:100]...)
	payload = append(payload, ordered[0])
	payload = append(payload, ordered[100:]...)
	payload = append(payload, ordered[len(ordered)-1])

	playlist := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": "超过五百首的歌单"})
	if playlist.code != http.StatusCreated {
		t.Fatalf("create playlist=%d %s", playlist.code, playlist.body)
	}
	playlistID := fmt.Sprint(playlist.jsonMap(t)["id"])
	added := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/tracks/batch", e.adminCookie, map[string]any{"ids": payload})
	if added.code != 200 || musicTestInt(added.jsonMap(t), "added") != 520 || musicTestInt(added.jsonMap(t), "skipped") != 0 {
		t.Fatalf("batch add 520=%d %s", added.code, added.body)
	}
	detail := e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID+"/tracks", e.adminCookie, nil).jsonMap(t)
	got := []string{}
	for _, item := range musicTestItems(t, detail) {
		got = append(got, fmt.Sprint(item["id"]))
	}
	if !musicTestEqualStrings(got, ordered) {
		t.Fatalf("playlist order mismatch len=%d first=%v want=%v", len(got), got[:3], ordered[:3])
	}
	extra := musicTestSeedTracks(t, e, 1, "批量原子")[0]
	missing := id.New()
	atomic := e.jsonReq(http.MethodPost, "/api/music/playlists/"+playlistID+"/tracks/batch", e.adminCookie, map[string]any{"ids": []string{extra, missing}})
	if atomic.code != http.StatusNotFound {
		t.Fatalf("atomic batch=%d %s", atomic.code, atomic.body)
	}
	detail = e.jsonReq(http.MethodGet, "/api/music/playlists/"+playlistID+"/tracks", e.adminCookie, nil).jsonMap(t)
	if len(musicTestItems(t, detail)) != 520 {
		t.Fatalf("atomic failure changed playlist size=%d", len(musicTestItems(t, detail)))
	}

	// 1000 首批量可见性不触发 SQLite 表达式深度限制
	more := musicTestSeedTracks(t, e, 1000, "批量可见性")
	pub := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{"ids": more, "visibility": "public"})
	if pub.code != 200 || musicTestInt(pub.jsonMap(t), "updated") != 1000 || musicTestInt(pub.jsonMap(t), "skipped") != 0 {
		t.Fatalf("batch visibility 1000=%d %s", pub.code, pub.body)
	}
	priv := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/visibility", e.adminCookie, map[string]any{"ids": more, "visibility": "private"})
	if priv.code != 200 || musicTestInt(priv.jsonMap(t), "updated") != 1000 {
		t.Fatalf("batch visibility private=%d %s", priv.code, priv.body)
	}

	// limits.bulk 动态生效
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 2
		return nil
	})
	denied := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/favorite", e.adminCookie, map[string]any{
		"ids": trackIDs[:3], "favorite": true,
	})
	musicTestExpectProblem(t, denied, http.StatusBadRequest, "一次最多操作 2 项")
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 3
		return nil
	})
	allowed := e.jsonReq(http.MethodPost, "/api/music/tracks/batch/favorite", e.adminCookie, map[string]any{
		"ids": trackIDs[:3], "favorite": true,
	})
	if allowed.code != 200 || musicTestInt(allowed.jsonMap(t), "updated") != 3 {
		t.Fatalf("dynamic bulk allowed=%d %s", allowed.code, allowed.body)
	}
	// service 层批量上限也跟随配置
	_, _ = e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 2
		return nil
	})
	// 通过路由会先被 schema 拦截，这里验证直接调用 service 也动态生效
	if err := e.state.musicAssertBatchSize(3); err == nil || !strings.Contains(err.Error(), "2") {
		t.Fatalf("service bulk check err=%v", err)
	}
}

func TestMusicPlaylistVisibilityRefreshesShares(t *testing.T) {
	e := musicTestNewEnv(t)
	countShares := func() int {
		e.pushMu.Lock()
		defer e.pushMu.Unlock()
		count := 0
		for _, push := range e.pushes {
			if push.UserID == e.admin.ID && push.Topic == "shares" {
				count++
			}
		}
		return count
	}
	createPlaylist := func(name string) string {
		t.Helper()
		res := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{"name": name})
		if res.code != http.StatusCreated {
			t.Fatalf("create playlist=%d %s", res.code, res.body)
		}
		return fmt.Sprint(res.jsonMap(t)["id"])
	}

	p1 := createPlaylist("分享刷新一")
	beforeVisibility := countShares()
	if res := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+p1, e.adminCookie, map[string]any{"visibility": "public"}); res.code != http.StatusOK {
		t.Fatalf("publish playlist=%d %s", res.code, res.body)
	}
	if got := countShares(); got != beforeVisibility+1 {
		t.Fatalf("single visibility change should publish shares event: before=%d after=%d", beforeVisibility, got)
	}

	beforeSame := countShares()
	if res := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+p1, e.adminCookie, map[string]any{"visibility": "public"}); res.code != http.StatusOK {
		t.Fatalf("same visibility patch=%d %s", res.code, res.body)
	}
	if got := countShares(); got != beforeSame {
		t.Fatalf("unchanged visibility should not publish shares event: before=%d after=%d", beforeSame, got)
	}

	p2 := createPlaylist("分享刷新二")
	_ = createPlaylist("分享刷新三")
	beforeBatch := countShares()
	batch := e.jsonReq(http.MethodPost, "/api/music/playlists/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{p1, p2}, "visibility": "public",
	})
	if batch.code != http.StatusOK || musicTestInt(batch.jsonMap(t), "updated") != 2 {
		t.Fatalf("batch visibility=%d %s", batch.code, batch.body)
	}
	if got := countShares(); got != beforeBatch+1 {
		t.Fatalf("batch visibility change should publish shares event once: before=%d after=%d", beforeBatch, got)
	}

	beforeBatchSame := countShares()
	batchSame := e.jsonReq(http.MethodPost, "/api/music/playlists/batch/visibility", e.adminCookie, map[string]any{
		"ids": []string{p1, p2}, "visibility": "public",
	})
	if batchSame.code != http.StatusOK {
		t.Fatalf("batch same visibility=%d %s", batchSame.code, batchSame.body)
	}
	if got := countShares(); got != beforeBatchSame {
		t.Fatalf("unchanged batch visibility should not publish shares event: before=%d after=%d", beforeBatchSame, got)
	}

	beforeRename := countShares()
	if res := e.jsonReq(http.MethodPatch, "/api/music/playlists/"+p2, e.adminCookie, map[string]any{"name": "分享刷新二改名"}); res.code != http.StatusOK {
		t.Fatalf("rename playlist=%d %s", res.code, res.body)
	}
	if got := countShares(); got != beforeRename+1 {
		t.Fatalf("rename should still publish shares event: before=%d after=%d", beforeRename, got)
	}
}

func TestMusicTrashRestoreBatchRequiresAllDeletedOwned(t *testing.T) {
	e := musicTestNewEnv(t)
	trashHasID := func(target, idValue string) bool {
		t.Helper()
		res := e.jsonReq(http.MethodGet, target, e.adminCookie, nil)
		if res.code != http.StatusOK {
			t.Fatalf("list trash %s=%d %s", target, res.code, res.body)
		}
		for _, item := range musicTestItems(t, res.jsonMap(t)) {
			if fmt.Sprint(item["id"]) == idValue {
				return true
			}
		}
		return false
	}

	tracks := make([]string, 0, 3)
	for i, seed := range []uint32{0xe101, 0xe102, 0xe103} {
		track := e.uploadTrack(e.adminCookie, 1, seed, fmt.Sprintf("restore-%d.wav", i), nil)
		tracks = append(tracks, fmt.Sprint(track["id"]))
	}
	for _, trackID := range tracks[:2] {
		if res := e.jsonReq(http.MethodDelete, "/api/music/tracks/"+trackID, e.adminCookie, nil); res.code != http.StatusNoContent {
			t.Fatalf("delete track=%d %s", res.code, res.body)
		}
	}
	badMissing := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{tracks[0], id.New()},
	})
	musicTestExpectProblem(t, badMissing, http.StatusNotFound, "歌曲不存在")
	if !trashHasID("/api/music/tracks/trash", tracks[0]) || !trashHasID("/api/music/tracks/trash", tracks[1]) {
		t.Fatalf("track restore with missing id should roll back batch")
	}
	badActive := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{tracks[0], tracks[2]},
	})
	musicTestExpectProblem(t, badActive, http.StatusNotFound, "歌曲不存在")
	if !trashHasID("/api/music/tracks/trash", tracks[0]) {
		t.Fatalf("track restore with non-deleted id should roll back batch")
	}
	goodTracks := e.jsonReq(http.MethodPost, "/api/music/tracks/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{tracks[0]},
	})
	if goodTracks.code != http.StatusOK || musicTestInt(goodTracks.jsonMap(t), "restored") != 1 {
		t.Fatalf("valid track restore=%d %s", goodTracks.code, goodTracks.body)
	}

	playlists := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res := e.jsonReq(http.MethodPost, "/api/music/playlists", e.adminCookie, map[string]any{
			"name": fmt.Sprintf("恢复测试歌单 %d", i),
		})
		if res.code != http.StatusCreated {
			t.Fatalf("create playlist=%d %s", res.code, res.body)
		}
		playlists = append(playlists, fmt.Sprint(res.jsonMap(t)["id"]))
	}
	for _, playlistID := range playlists[:2] {
		if res := e.jsonReq(http.MethodDelete, "/api/music/playlists/"+playlistID, e.adminCookie, nil); res.code != http.StatusNoContent {
			t.Fatalf("delete playlist=%d %s", res.code, res.body)
		}
	}
	badMissingPL := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{playlists[0], id.New()},
	})
	musicTestExpectProblem(t, badMissingPL, http.StatusNotFound, "歌单不存在")
	if !trashHasID("/api/music/playlists/trash", playlists[0]) || !trashHasID("/api/music/playlists/trash", playlists[1]) {
		t.Fatalf("playlist restore with missing id should roll back batch")
	}
	badActivePL := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{playlists[0], playlists[2]},
	})
	musicTestExpectProblem(t, badActivePL, http.StatusNotFound, "歌单不存在")
	if !trashHasID("/api/music/playlists/trash", playlists[0]) {
		t.Fatalf("playlist restore with non-deleted id should roll back batch")
	}
	goodPlaylists := e.jsonReq(http.MethodPost, "/api/music/playlists/trash/restore", e.adminCookie, map[string]any{
		"ids": []string{playlists[0]},
	})
	if goodPlaylists.code != http.StatusOK || musicTestInt(goodPlaylists.jsonMap(t), "restored") != 1 {
		t.Fatalf("valid playlist restore=%d %s", goodPlaylists.code, goodPlaylists.body)
	}
}

func TestMusicSubsonicAccount(t *testing.T) {
	e := musicTestNewEnv(t)
	status := e.jsonReq(http.MethodGet, "/api/music/subsonic", e.adminCookie, nil)
	if status.code != 200 {
		t.Fatalf("status=%d %s", status.code, status.body)
	}
	st := status.jsonMap(t)
	if st["enabled"] != false || st["hasPassword"] != false || st["username"] != "music_admin" || st["serverPath"] != "/rest" {
		t.Fatalf("status body=%s", status.body)
	}
	if _, hasPassword := st["password"]; hasPassword {
		t.Fatalf("status should not expose password: %s", status.body)
	}
	badEnable := e.jsonReq(http.MethodPatch, "/api/music/subsonic", e.adminCookie, map[string]any{"enabled": true})
	musicTestExpectProblem(t, badEnable, http.StatusNotFound, "请先生成 Subsonic 密码")
	badDisable := e.jsonReq(http.MethodPatch, "/api/music/subsonic", e.adminCookie, map[string]any{"enabled": false})
	musicTestExpectProblem(t, badDisable, http.StatusNotFound, "请先生成 Subsonic 密码")
	rotate := e.jsonReq(http.MethodPost, "/api/music/subsonic", e.adminCookie, nil)
	if rotate.code != 200 {
		t.Fatalf("rotate=%d %s", rotate.code, rotate.body)
	}
	rotated := rotate.jsonMap(t)
	password, _ := rotated["password"].(string)
	if len(password) != 36 || rotated["enabled"] != true || rotated["hasPassword"] != true {
		t.Fatalf("rotate body=%s", rotate.body)
	}
	if _, err := hex.DecodeString(password); err != nil {
		t.Fatalf("password not hex: %q", password)
	}
	var passwordEnc string
	if err := e.db.SQL.QueryRow("SELECT password_enc FROM music_subsonic_account WHERE user_id = ?", e.admin.ID).Scan(&passwordEnc); err != nil {
		t.Fatal(err)
	}
	if passwordEnc == "" || strings.Contains(passwordEnc, password) {
		t.Fatalf("password_enc should be encrypted: %q", passwordEnc)
	}
	decoded, err := secret.Decrypt[struct {
		Password string `json:"password"`
	}](passwordEnc, e.store.Get().SecretKeys.Keys)
	if err != nil || decoded.Password != password {
		t.Fatalf("decrypt password err=%v", err)
	}
	disable := e.jsonReq(http.MethodPatch, "/api/music/subsonic", e.adminCookie, map[string]any{"enabled": false})
	if disable.code != 200 || disable.jsonMap(t)["enabled"] != false || disable.jsonMap(t)["hasPassword"] != true {
		t.Fatalf("disable=%d %s", disable.code, disable.body)
	}
	peerStatus := e.jsonReq(http.MethodGet, "/api/music/subsonic", e.peerCookie, nil).jsonMap(t)
	if peerStatus["hasPassword"] != false || peerStatus["enabled"] != false {
		t.Fatalf("peer status=%v", peerStatus)
	}
	remove := e.jsonReq(http.MethodDelete, "/api/music/subsonic", e.adminCookie, nil)
	if remove.code != 200 || remove.jsonMap(t)["hasPassword"] != false || remove.jsonMap(t)["enabled"] != false {
		t.Fatalf("remove=%d %s", remove.code, remove.body)
	}
	after := e.jsonReq(http.MethodGet, "/api/music/subsonic", e.adminCookie, nil).jsonMap(t)
	if after["hasPassword"] != false {
		t.Fatalf("after remove=%v", after)
	}
}
