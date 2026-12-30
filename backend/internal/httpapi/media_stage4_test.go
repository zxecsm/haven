package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

var mediaTestBasePNG = func() []byte {
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		panic(err)
	}
	return data
}()

type mediaTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type mediaTestEnv struct {
	t      *testing.T
	dir    string
	paths  config.Paths
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine

	mu     sync.Mutex
	pushes []mediaTestPush

	admin         *db.UserRow
	member        *db.UserRow
	manager       *db.UserRow
	adminCookie   string
	memberCookie  string
	managerCookie string
}

type mediaTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func (r *mediaTestResp) mapData(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.body)
	}
	return out
}

func (r *mediaTestResp) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var out ProblemDetails
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode problem: %v body=%s", err, r.body)
	}
	return out
}

func mediaTestPNG(t *testing.T, w, h int, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func mediaTestNewEnv(t *testing.T) *mediaTestEnv {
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
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	e := &mediaTestEnv{t: t, dir: dir, paths: paths, store: store, db: database}
	e.admin = e.createUser("media_admin", "媒体管理员", "admin", true)
	e.member = e.createUser("media_member", "媒体成员", "member", false)
	e.manager = e.createUser("media_manager", "普通管理员", "admin", false)
	e.state = newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		Library: &library.Service{DB: database, Paths: paths, Config: store},
		PushToUser: func(userID, topic string, data any) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.pushes = append(e.pushes, mediaTestPush{UserID: userID, Topic: topic, Data: data})
		},
	})
	e.adminCookie = e.cookieFor(e.admin.ID)
	e.memberCookie = e.cookieFor(e.member.ID)
	e.managerCookie = e.cookieFor(e.manager.ID)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		e.state.session.attachUser(),
		PublicAPIHeadersMiddleware(),
	)
	api := engine.Group("/api")
	e.state.registerImageRoutes(api)
	e.state.registerWallpaperRoutes(api)
	e.state.registerPublicImageRoute(engine)
	group := api.Group("/public")
	limiter := newPublicAPILimiter()
	e.state.registerPublicAPIWallpaperRoutes(group, limiter)
	e.engine = engine
	return e
}

func (e *mediaTestEnv) createUser(username, displayName, role string, superadmin bool) *db.UserRow {
	e.t.Helper()
	row, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: username, DisplayName: displayName,
		PasswordHash: "x", Role: role, IsSuperadmin: superadmin,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return row
}

func (e *mediaTestEnv) cookieFor(userID string) string {
	e.t.Helper()
	sess, err := e.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "media-test"})
	if err != nil {
		e.t.Fatal(err)
	}
	return "sid=" + sess.Token
}

func (e *mediaTestEnv) serve(req *http.Request) *mediaTestResp {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &mediaTestResp{code: res.StatusCode, header: res.Header, body: body}
}

func (e *mediaTestEnv) do(method, target, cookie string, body any) *mediaTestResp {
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
	req := httptest.NewRequest(method, target, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return e.serve(req)
}

func (e *mediaTestEnv) doHeaders(method, target, cookie string, headers map[string]string) *mediaTestResp {
	e.t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return e.serve(req)
}

type mediaTestField struct {
	name  string
	value string
}

func (e *mediaTestEnv) upload(method, target, cookie string, fields []mediaTestField, filename, mime string, data []byte, extraHeaders map[string]string) *mediaTestResp {
	e.t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for _, field := range fields {
		if err := writer.WriteField(field.name, field.value); err != nil {
			e.t.Fatal(err)
		}
	}
	if filename != "" {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename)}
		if mime != "" {
			h["Content-Type"] = []string{mime}
		}
		part, err := writer.CreatePart(h)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	return e.serve(req)
}

func (e *mediaTestEnv) uploadImage(cookie string, title string, data []byte, filename, mime string) *mediaTestResp {
	return e.upload(http.MethodPost, "/api/images/upload", cookie, []mediaTestField{{name: "title", value: title}}, filename, mime, data, nil)
}

func (e *mediaTestEnv) uploadWallpaper(cookie string, fields []mediaTestField, data []byte, filename, mime string) *mediaTestResp {
	return e.upload(http.MethodPost, "/api/wallpapers/upload", cookie, fields, filename, mime, data, nil)
}

func (e *mediaTestEnv) pushesFor(topic string) []mediaTestPush {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]mediaTestPush, 0)
	for _, p := range e.pushes {
		if p.Topic == topic {
			out = append(out, p)
		}
	}
	return out
}

func (e *mediaTestEnv) clearPushes() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pushes = nil
}

func mediaTestMustStatus(t *testing.T, res *mediaTestResp, want int, context string) {
	t.Helper()
	if res.code != want {
		t.Fatalf("%s: status=%d want=%d body=%s", context, res.code, want, res.body)
	}
}

func TestMediaStage4Images(t *testing.T) {
	e := mediaTestNewEnv(t)

	// 未登录
	unauth := e.do(http.MethodGet, "/api/images", "", nil)
	mediaTestMustStatus(t, unauth, http.StatusUnauthorized, "images unauth")

	img := mediaTestPNG(t, 1, 1, 255, 0, 0)
	up := e.uploadImage(e.adminCookie, "测试图", img, "pixel.png", "image/png")
	mediaTestMustStatus(t, up, http.StatusCreated, "upload image")
	item := up.mapData(t)
	if item["width"].(float64) != 1 || item["height"].(float64) != 1 || item["mime"] != "image/png" {
		t.Fatalf("upload image body=%s", up.body)
	}
	imageID, _ := item["id"].(string)
	if imageID == "" || item["url"] != "/i/"+imageID || !strings.Contains(item["markdown"].(string), "/i/"+imageID) {
		t.Fatalf("upload image urls=%s", up.body)
	}
	if item["duplicate"] != false || item["restored"] != false {
		t.Fatalf("upload duplicate flags=%s", up.body)
	}
	if html, _ := item["html"].(string); !strings.HasPrefix(html, `<img src="/i/`+imageID+`"`) || !strings.Contains(html, `alt="测试图"`) {
		t.Fatalf("html=%q", html)
	}
	if len(e.pushesFor("images")) != 1 {
		t.Fatalf("expected images library push")
	}

	// 文件库与引用
	var blobHash string
	if err := e.db.SQL.QueryRow("SELECT path FROM image_host WHERE id = ?", imageID).Scan(&blobHash); err != nil {
		t.Fatal(err)
	}
	if !library.IsBlobHash(blobHash) {
		t.Fatalf("blob hash=%q", blobHash)
	}
	if _, err := e.db.SQL.ExecContext(context.Background(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if e.state.lib.RefHash(context.Background(), "image", imageID) != blobHash {
		t.Fatalf("image ref missing")
	}

	list := e.do(http.MethodGet, "/api/images", e.adminCookie, nil)
	mediaTestMustStatus(t, list, http.StatusOK, "list images")
	listBody := list.mapData(t)
	if listBody["total"].(float64) != 1 || listBody["page"].(float64) != 1 || listBody["pageSize"].(float64) != 60 {
		t.Fatalf("list body=%s", list.body)
	}
	if len(listBody["items"].([]any)) != 1 {
		t.Fatalf("list items=%s", list.body)
	}

	// 私密文件与缩略图
	fileRes := e.do(http.MethodGet, "/api/images/file/"+imageID, e.adminCookie, nil)
	mediaTestMustStatus(t, fileRes, http.StatusOK, "image file")
	if !strings.Contains(fileRes.header.Get("Content-Type"), "image/png") {
		t.Fatalf("file content-type=%q", fileRes.header.Get("Content-Type"))
	}
	if !strings.Contains(fileRes.header.Get("Cache-Control"), "immutable") {
		t.Fatalf("file cache=%q", fileRes.header.Get("Cache-Control"))
	}
	thumb := e.do(http.MethodGet, "/api/images/thumb/"+imageID, e.adminCookie, nil)
	mediaTestMustStatus(t, thumb, http.StatusOK, "image thumb")
	if !strings.HasPrefix(thumb.header.Get("Content-Type"), "image/") {
		t.Fatalf("thumb content-type=%q", thumb.header.Get("Content-Type"))
	}
	if len(thumb.body) == 0 {
		t.Fatal("empty thumbnail")
	}
	peerThumb := e.do(http.MethodGet, "/api/images/thumb/"+imageID, e.memberCookie, nil)
	mediaTestMustStatus(t, peerThumb, http.StatusNotFound, "peer thumb")
	badID := e.do(http.MethodGet, "/api/images/thumb/bad", e.adminCookie, nil)
	mediaTestMustStatus(t, badID, http.StatusBadRequest, "bad thumb id")
	if p := badID.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "参数：ID 格式不正确" {
		t.Fatalf("bad id problem=%+v", p)
	}

	// 公开直链（不带登录）+ Range
	public := e.do(http.MethodGet, "/i/"+imageID, "", nil)
	mediaTestMustStatus(t, public, http.StatusOK, "public image")
	if !strings.Contains(public.header.Get("Content-Type"), "image/png") {
		t.Fatalf("public content-type=%q", public.header.Get("Content-Type"))
	}
	if public.header.Get("Cache-Control") != "public, max-age=300, stale-while-revalidate=60" {
		t.Fatalf("public cache=%q", public.header.Get("Cache-Control"))
	}
	etag := public.header.Get("ETag")
	if etag == "" {
		t.Fatal("public etag empty")
	}
	if public.header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("public corp=%q", public.header.Get("Cross-Origin-Resource-Policy"))
	}
	notModified := e.doHeaders(http.MethodGet, "/i/"+imageID, "", map[string]string{"If-None-Match": etag})
	if notModified.code != http.StatusNotModified {
		t.Fatalf("public revalidate=%d", notModified.code)
	}
	if public.header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Fatalf("public csp=%q", public.header.Get("Content-Security-Policy"))
	}
	ranged := e.doHeaders(http.MethodGet, "/i/"+imageID, "", map[string]string{"Range": "bytes=0-3"})
	if ranged.code != http.StatusPartialContent || len(ranged.body) != 4 {
		t.Fatalf("public range status=%d len=%d", ranged.code, len(ranged.body))
	}
	publicThumb := e.do(http.MethodGet, "/i/"+imageID+"/thumb", "", nil)
	mediaTestMustStatus(t, publicThumb, http.StatusOK, "public thumb")
	if !strings.HasPrefix(publicThumb.header.Get("Content-Type"), "image/") ||
		publicThumb.header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("public thumb headers=%v", publicThumb.header)
	}
	if res := e.do(http.MethodGet, "/i/not-a-valid-id", "", nil); res.code != http.StatusNotFound {
		t.Fatalf("public invalid id=%d", res.code)
	}

	// 参数校验
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/images?pageSize=201", e.adminCookie, nil), http.StatusBadRequest, "pageSize 201")
	if p := e.do(http.MethodGet, "/api/images?cursor=broken", e.adminCookie, nil).problem(t); p.Code != "CURSOR_INVALID" {
		t.Fatalf("invalid cursor problem=%+v", p)
	}

	// 重复上传与跨用户复用 blob
	dup := e.uploadImage(e.adminCookie, "重复图片", img, "copy.png", "image/png")
	mediaTestMustStatus(t, dup, http.StatusCreated, "duplicate image")
	dupBody := dup.mapData(t)
	if dupBody["duplicate"] != true || dupBody["id"] != imageID {
		t.Fatalf("duplicate body=%s", dup.body)
	}
	peerUp := e.uploadImage(e.memberCookie, "好友图片", img, "peer.png", "image/png")
	mediaTestMustStatus(t, peerUp, http.StatusCreated, "peer image")
	peerBody := peerUp.mapData(t)
	peerID := peerBody["id"].(string)
	if peerBody["duplicate"] != false || peerID == imageID {
		t.Fatalf("peer body=%s", peerUp.body)
	}
	var peerHash string
	if err := e.db.SQL.QueryRow("SELECT path FROM image_host WHERE id = ?", peerID).Scan(&peerHash); err != nil {
		t.Fatal(err)
	}
	if peerHash != blobHash {
		t.Fatalf("same content should share blob")
	}
	if len(e.do(http.MethodGet, "/api/images", e.memberCookie, nil).mapData(t)["items"].([]any)) != 1 {
		t.Fatal("peer image list count")
	}

	// 拒绝非法文件
	bad := e.uploadImage(e.adminCookie, "bad", []byte("not an image"), "bad.png", "image/png")
	mediaTestMustStatus(t, bad, http.StatusBadRequest, "invalid image")
	if p := bad.problem(t); p.Detail != "无法识别图片格式" {
		t.Fatalf("invalid image problem=%+v", p)
	}
	avif := append([]byte{0, 0, 0, 0x1c}, []byte("ftypavif")...)
	avif = append(avif, make([]byte, 32)...)
	avifRes := e.uploadImage(e.adminCookie, "avif", avif, "a.avif", "image/avif")
	mediaTestMustStatus(t, avifRes, http.StatusBadRequest, "avif image")
	if p := avifRes.problem(t); p.Code != "UNSUPPORTED_IMAGE_FORMAT" {
		t.Fatalf("avif problem=%+v", p)
	}
	textRes := e.uploadImage(e.adminCookie, "txt", []byte("hello"), "a.txt", "text/plain")
	mediaTestMustStatus(t, textRes, http.StatusBadRequest, "text image")
	if p := textRes.problem(t); p.Detail != "只支持图片文件" {
		t.Fatalf("text problem=%+v", p)
	}
	noFile := e.upload(http.MethodPost, "/api/images/upload", e.adminCookie, nil, "", "", nil, nil)
	mediaTestMustStatus(t, noFile, http.StatusBadRequest, "no file")
	if p := noFile.problem(t); p.Detail != "请选择图片" {
		t.Fatalf("no file problem=%+v", p)
	}
	emptyRes := e.uploadImage(e.adminCookie, "empty", nil, "empty.png", "image/png")
	mediaTestMustStatus(t, emptyRes, http.StatusBadRequest, "empty image")

	// 删除、回收站预览、恢复、彻底删除、重新上传恢复
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/images/"+peerID, e.memberCookie, nil), http.StatusNoContent, "delete peer image")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/i/"+peerID, "", nil), http.StatusNotFound, "public after delete")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/images/file/"+peerID, e.memberCookie, nil), http.StatusOK, "own trash file")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/images/file/"+peerID, e.adminCookie, nil), http.StatusNotFound, "other trash file")
	counts := e.do(http.MethodGet, "/api/images/counts", e.memberCookie, nil).mapData(t)
	if counts["trash"].(float64) != 1 || counts["active"].(float64) != 0 {
		t.Fatalf("peer counts=%+v", counts)
	}
	trashList := e.do(http.MethodGet, "/api/images/trash", e.memberCookie, nil).mapData(t)
	if len(trashList["items"].([]any)) != 1 {
		t.Fatalf("trash list=%s", trashList)
	}
	e.clearPushes()
	restore := e.do(http.MethodPost, "/api/images/trash/restore", e.memberCookie, map[string]any{"ids": []string{peerID}})
	mediaTestMustStatus(t, restore, http.StatusOK, "restore image")
	if restore.mapData(t)["restored"].(float64) != 1 {
		t.Fatalf("restore body=%s", restore.body)
	}
	if len(e.pushesFor("images")) != 1 {
		t.Fatal("restore should push images library")
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/i/"+peerID, "", nil), http.StatusOK, "public after restore")
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/images/"+peerID, e.memberCookie, nil), http.StatusNoContent, "delete again")
	reup := e.uploadImage(e.memberCookie, "重新上传图片", img, "reupload.png", "image/png")
	mediaTestMustStatus(t, reup, http.StatusCreated, "reupload trashed image")
	reupBody := reup.mapData(t)
	if reupBody["id"] != peerID || reupBody["duplicate"] != true || reupBody["restored"] != true || reupBody["title"] != "重新上传图片" {
		t.Fatalf("reupload body=%s", reup.body)
	}
	if len(e.do(http.MethodGet, "/api/images/trash", e.memberCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("reuploaded image still in trash")
	}
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/images/"+peerID, e.memberCookie, nil), http.StatusNoContent, "delete for purge")
	purge := e.do(http.MethodPost, "/api/images/trash/purge", e.memberCookie, map[string]any{"ids": []string{peerID}})
	mediaTestMustStatus(t, purge, http.StatusOK, "purge image")
	if purge.mapData(t)["purged"].(float64) != 1 {
		t.Fatalf("purge body=%s", purge.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/images/file/"+peerID, e.memberCookie, nil), http.StatusNotFound, "purged file")

	// 批量删除：去重、超限与不存在
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		data := mediaTestPNG(t, 1, 1, uint8(20+i*20), 40, 60)
		res := e.uploadImage(e.adminCookie, fmt.Sprintf("批量图片 %d", i), data, fmt.Sprintf("batch-%d.png", i), "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "batch image upload")
		ids = append(ids, res.mapData(t)["id"].(string))
	}
	many := make([]string, 600)
	for i := range many {
		many[i] = ids[i%len(ids)]
	}
	removed := e.do(http.MethodPost, "/api/images/batch/delete", e.adminCookie, map[string]any{"ids": many})
	mediaTestMustStatus(t, removed, http.StatusOK, "batch delete images")
	if removed.mapData(t)["removed"].(float64) != 3 {
		t.Fatalf("batch removed=%s", removed.body)
	}
	tooMany := make([]string, 5001)
	for i := range tooMany {
		tooMany[i] = id.New()
	}
	mediaTestMustStatus(t, e.do(http.MethodPost, "/api/images/batch/delete", e.adminCookie, map[string]any{"ids": tooMany}), http.StatusBadRequest, "batch over limit")
	mediaTestMustStatus(t, e.do(http.MethodPost, "/api/images/trash/restore", e.adminCookie, map[string]any{"ids": []string{id.New()}}), http.StatusNotFound, "restore missing")
	purgedAll := e.do(http.MethodDelete, "/api/images/trash", e.adminCookie, nil)
	mediaTestMustStatus(t, purgedAll, http.StatusOK, "empty image trash")
	if purgedAll.mapData(t)["purged"].(float64) != 3 {
		t.Fatalf("empty trash=%s", purgedAll.body)
	}

	// 游标分页
	cursorIDs := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		data := mediaTestPNG(t, 2, 2, uint8(100+i*10), 10, 20)
		res := e.uploadImage(e.adminCookie, fmt.Sprintf("游标图片 %d", i), data, fmt.Sprintf("cursor-%d.png", i), "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "cursor upload")
		cursorIDs = append(cursorIDs, res.mapData(t)["id"].(string))
	}
	walked := make([]string, 0, 5)
	cursor := ""
	for i := 0; i < 10; i++ {
		path := "/api/images?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		res := e.do(http.MethodGet, path, e.adminCookie, nil)
		mediaTestMustStatus(t, res, http.StatusOK, "cursor list")
		body := res.mapData(t)
		for _, raw := range body["items"].([]any) {
			walked = append(walked, raw.(map[string]any)["id"].(string))
		}
		next, _ := body["nextCursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(walked) != 6 || len(mediaUniqueStrings(walked)) != 6 || !strings.Contains(strings.Join(walked, ","), cursorIDs[0]) {
		t.Fatalf("cursor walked=%v", walked)
	}

	// 每用户数量上限（动态配置）
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Images.Count = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first := e.uploadImage(e.memberCookie, "上限1", mediaTestPNG(t, 2, 2, 1, 2, 3), "limit-1.png", "image/png")
	mediaTestMustStatus(t, first, http.StatusCreated, "limit first")
	second := e.uploadImage(e.memberCookie, "上限2", mediaTestPNG(t, 2, 2, 4, 5, 6), "limit-2.png", "image/png")
	mediaTestMustStatus(t, second, http.StatusBadRequest, "limit second")
	if p := second.problem(t); !strings.Contains(p.Detail, "图片数量已达上限（1 张）") {
		t.Fatalf("limit problem=%+v", p)
	}
}

func TestMediaStage4Wallpapers(t *testing.T) {
	e := mediaTestNewEnv(t)

	desktopPNG := mediaTestPNG(t, 1, 1, 200, 10, 10)
	up := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"},
		{name: "title", value: "测试壁纸"},
		{name: "visibility", value: "private"},
	}, desktopPNG, "wall.png", "image/png")
	mediaTestMustStatus(t, up, http.StatusCreated, "upload wallpaper")
	upBody := up.mapData(t)
	wallID := upBody["id"].(string)
	if upBody["width"].(float64) != 1 || upBody["height"].(float64) != 1 || upBody["visibility"] != "private" ||
		upBody["ownerId"] != e.admin.ID || upBody["type"] != "desktop" || upBody["favorite"] != false {
		t.Fatalf("wallpaper upload body=%s", up.body)
	}
	if upBody["url"] != "/api/wallpapers/file/"+wallID || upBody["thumbUrl"] != "/api/wallpapers/thumb/"+wallID+"?v=3" {
		t.Fatalf("wallpaper urls=%s", up.body)
	}
	if len(e.pushesFor("wallpapers")) == 0 {
		t.Fatal("missing wallpaper library push")
	}

	// 列表
	list := e.do(http.MethodGet, "/api/wallpapers?type=desktop", e.adminCookie, nil)
	mediaTestMustStatus(t, list, http.StatusOK, "wallpaper list")
	listBody := list.mapData(t)
	if listBody["total"].(float64) != 1 || listBody["page"].(float64) != 1 || listBody["pageSize"].(float64) != 60 ||
		len(listBody["items"].([]any)) != 1 {
		t.Fatalf("wallpaper list=%s", list.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers?pageSize=201", e.adminCookie, nil), http.StatusBadRequest, "wallpaper pageSize 201")

	// 文件、缩略图、随机
	fileRes := e.do(http.MethodGet, "/api/wallpapers/file/"+wallID, e.adminCookie, nil)
	mediaTestMustStatus(t, fileRes, http.StatusOK, "wallpaper file")
	if !strings.Contains(fileRes.header.Get("Content-Type"), "image/png") ||
		!strings.Contains(fileRes.header.Get("Cache-Control"), "immutable") {
		t.Fatalf("wallpaper file headers=%v", fileRes.header)
	}
	thumbRes := e.do(http.MethodGet, "/api/wallpapers/thumb/"+wallID, e.adminCookie, nil)
	mediaTestMustStatus(t, thumbRes, http.StatusOK, "wallpaper thumb")
	if !strings.HasPrefix(thumbRes.header.Get("Content-Type"), "image/") || len(thumbRes.body) == 0 {
		t.Fatalf("wallpaper thumb headers=%v", thumbRes.header)
	}
	randomRes := e.do(http.MethodGet, "/api/wallpapers/random?type=desktop", e.adminCookie, nil)
	mediaTestMustStatus(t, randomRes, http.StatusOK, "wallpaper random")
	if randomRes.mapData(t)["id"] != wallID {
		t.Fatalf("wallpaper random=%s", randomRes.body)
	}
	randomNone := e.do(http.MethodGet, "/api/wallpapers/random?type=mobile", e.adminCookie, nil)
	if randomNone.code != http.StatusOK || strings.TrimSpace(string(randomNone.body)) != "null" {
		t.Fatalf("wallpaper random none=%d %s", randomNone.code, randomNone.body)
	}

	// 重复上传与修改
	dup := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: "重复壁纸"}}, desktopPNG, "wall-copy.png", "image/png")
	mediaTestMustStatus(t, dup, http.StatusCreated, "duplicate wallpaper")
	if dup.mapData(t)["duplicate"] != true || dup.mapData(t)["id"] != wallID {
		t.Fatalf("wallpaper dup=%s", dup.body)
	}
	patched := e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{"type": "mobile", "title": "手机壁纸"})
	mediaTestMustStatus(t, patched, http.StatusOK, "patch wallpaper")
	if patched.mapData(t)["type"] != "mobile" || patched.mapData(t)["title"] != "手机壁纸" {
		t.Fatalf("patched body=%s", patched.body)
	}
	if mobileList := e.do(http.MethodGet, "/api/wallpapers?type=mobile", e.adminCookie, nil).mapData(t); len(mobileList["items"].([]any)) != 1 {
		t.Fatalf("mobile list=%+v", mobileList)
	}
	mediaTestMustStatus(t, e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{}), http.StatusBadRequest, "empty patch")
	blankTitle := e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{"title": "   "})
	mediaTestMustStatus(t, blankTitle, http.StatusBadRequest, "blank title")
	if p := blankTitle.problem(t); p.Detail != "标题不能为空" {
		t.Fatalf("blank title problem=%+v", p)
	}

	// 槽位
	desktopAlt := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"}, {name: "title", value: "桌面槽位壁纸"},
	}, mediaTestPNG(t, 1, 1, 30, 200, 30), "desk-alt.png", "image/png")
	mediaTestMustStatus(t, desktopAlt, http.StatusCreated, "desktop alt upload")
	desktopID := desktopAlt.mapData(t)["id"].(string)
	initialSlots := e.do(http.MethodGet, "/api/wallpapers/slots", e.adminCookie, nil)
	mediaTestMustStatus(t, initialSlots, http.StatusOK, "initial slots")
	var slotsInitial struct {
		Desktop *map[string]any `json:"desktop"`
		Mobile  *map[string]any `json:"mobile"`
	}
	if err := json.Unmarshal(initialSlots.body, &slotsInitial); err != nil {
		t.Fatal(err)
	}
	if slotsInitial.Desktop != nil || slotsInitial.Mobile != nil {
		t.Fatalf("initial slots=%s", initialSlots.body)
	}
	setDesktop := e.do(http.MethodPut, "/api/wallpapers/slots/desktop", e.adminCookie, map[string]any{"wallpaperId": desktopID})
	mediaTestMustStatus(t, setDesktop, http.StatusOK, "set desktop slot")
	if setDesktop.mapData(t)["desktop"].(map[string]any)["id"] != desktopID {
		t.Fatalf("desktop slot=%s", setDesktop.body)
	}
	setMobile := e.do(http.MethodPut, "/api/wallpapers/slots/mobile", e.adminCookie, map[string]any{"wallpaperId": wallID})
	mediaTestMustStatus(t, setMobile, http.StatusOK, "set mobile slot")
	if setMobile.mapData(t)["mobile"].(map[string]any)["id"] != wallID {
		t.Fatalf("mobile slot=%s", setMobile.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodPut, "/api/wallpapers/slots/desktop", e.adminCookie, map[string]any{"wallpaperId": wallID}), http.StatusBadRequest, "slot type mismatch")
	mediaTestMustStatus(t, e.do(http.MethodPut, "/api/wallpapers/slots/desktop", e.memberCookie, map[string]any{"wallpaperId": desktopID}), http.StatusNotFound, "peer slot private")
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+desktopID, e.adminCookie, nil), http.StatusNoContent, "delete desktop wallpaper")
	afterDelete := e.do(http.MethodGet, "/api/wallpapers/slots", e.adminCookie, nil).mapData(t)
	if afterDelete["desktop"] != nil || afterDelete["mobile"].(map[string]any)["id"] != wallID {
		t.Fatalf("slots after delete=%s", afterDelete)
	}
	mediaTestMustStatus(t, e.do(http.MethodPut, "/api/wallpapers/slots/mobile", e.adminCookie, map[string]any{"wallpaperId": nil}), http.StatusOK, "clear mobile slot")

	// 公开、收藏自动复制、复制与权限
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=public", e.memberCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("expected no public wallpapers")
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+wallID, e.memberCookie, nil), http.StatusNotFound, "peer private file")
	mediaTestMustStatus(t, e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{"visibility": "public"}), http.StatusOK, "make public")
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=public", e.memberCookie, nil).mapData(t)["items"].([]any)) != 1 {
		t.Fatal("expected public wallpaper")
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+wallID, e.memberCookie, nil), http.StatusOK, "peer public file")
	fav := e.do(http.MethodPost, "/api/wallpapers/"+wallID+"/favorite", e.memberCookie, map[string]any{"favorite": true})
	mediaTestMustStatus(t, fav, http.StatusOK, "favorite public wallpaper")
	favBody := fav.mapData(t)
	if favBody["copied"] != true || favBody["wallpaper"].(map[string]any)["favorite"] != true {
		t.Fatalf("favorite body=%s", fav.body)
	}
	peerMine := e.do(http.MethodGet, "/api/wallpapers?scope=mine", e.memberCookie, nil).mapData(t)
	peerItems := peerMine["items"].([]any)
	if len(peerItems) != 1 {
		t.Fatalf("peer mine=%s", peerMine)
	}
	peerWallID := peerItems[0].(map[string]any)["id"].(string)
	if peerWallID == wallID {
		t.Fatal("favorite should copy to peer")
	}
	favoriteItems := e.do(http.MethodGet, "/api/wallpapers?scope=favorites", e.memberCookie, nil).mapData(t)["items"].([]any)
	if len(favoriteItems) != 1 {
		t.Fatal("expected favorite list entry")
	}
	if favoriteItems[0].(map[string]any)["id"] != peerWallID {
		t.Fatalf("favorite should point to peer copy: %+v", favoriteItems[0])
	}
	if favBody["wallpaper"].(map[string]any)["id"] != peerWallID {
		t.Fatalf("favorite response should return peer copy: %s", fav.body)
	}
	copied := e.do(http.MethodPost, "/api/wallpapers/"+wallID+"/copy", e.memberCookie, map[string]any{})
	mediaTestMustStatus(t, copied, http.StatusOK, "copy public wallpaper")
	if copied.mapData(t)["duplicate"] != true || copied.mapData(t)["wallpaper"].(map[string]any)["id"] != peerWallID {
		t.Fatalf("copy body=%s", copied.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodPatch, "/api/wallpapers/"+peerWallID, e.memberCookie, map[string]any{"title": "我的副本"}), http.StatusOK, "patch peer copy")
	mediaTestMustStatus(t, e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{"visibility": "private"}), http.StatusOK, "make private again")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+wallID, e.memberCookie, nil), http.StatusNotFound, "peer private after hide")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+peerWallID, e.memberCookie, nil), http.StatusOK, "peer own copy")

	// 批量可见性只允许本人
	ownVis := e.do(http.MethodPost, "/api/wallpapers/batch/visibility", e.adminCookie, map[string]any{"ids": []string{wallID}, "visibility": "public"})
	mediaTestMustStatus(t, ownVis, http.StatusOK, "batch visibility own")
	if ownVis.mapData(t)["updated"].(float64) != 1 || ownVis.mapData(t)["skipped"].(float64) != 0 {
		t.Fatalf("own visibility=%s", ownVis.body)
	}
	deniedVis := e.do(http.MethodPost, "/api/wallpapers/batch/visibility", e.adminCookie, map[string]any{"ids": []string{peerWallID}, "visibility": "public"})
	mediaTestMustStatus(t, deniedVis, http.StatusOK, "batch visibility other")
	if deniedVis.mapData(t)["updated"].(float64) != 0 || deniedVis.mapData(t)["skipped"].(float64) != 1 {
		t.Fatalf("denied visibility=%s", deniedVis.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodPost, "/api/wallpapers/batch/visibility", e.adminCookie, map[string]any{"ids": []string{wallID}, "visibility": "private"}), http.StatusOK, "batch visibility reset")

	// 各管各的：管理员和超级管理员都不能查看/删除其他用户的壁纸
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+peerWallID, e.managerCookie, nil), http.StatusNotFound, "manager private file")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers?scope=all", e.managerCookie, nil), http.StatusBadRequest, "manager scope all")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers?scope=all", e.adminCookie, nil), http.StatusBadRequest, "superadmin scope all")
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+peerWallID, e.managerCookie, nil), http.StatusForbidden, "manager delete other")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+peerWallID, e.adminCookie, nil), http.StatusNotFound, "superadmin private file")
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+peerWallID, e.adminCookie, nil), http.StatusForbidden, "superadmin delete other")
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=mine", e.memberCookie, nil).mapData(t)["items"].([]any)) != 1 {
		t.Fatal("peer mine should remain after rejected superadmin delete")
	}

	// 拒绝非图片与不支持格式
	bad := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}}, []byte("not an image"), "bad.txt", "text/plain")
	mediaTestMustStatus(t, bad, http.StatusBadRequest, "wallpaper invalid file")
	if p := bad.problem(t); p.Detail != "只支持图片文件" {
		t.Fatalf("wallpaper bad problem=%+v", p)
	}
	badPNG := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}}, []byte("not an image"), "bad.png", "image/png")
	mediaTestMustStatus(t, badPNG, http.StatusBadRequest, "wallpaper invalid png")
	if p := badPNG.problem(t); p.Detail != "无法识别图片，请上传 JPG/PNG/WebP 等格式" {
		t.Fatalf("wallpaper invalid png problem=%+v", p)
	}
	avif := append([]byte{0, 0, 0, 0x1c}, []byte("ftypavif")...)
	avif = append(avif, make([]byte, 32)...)
	avifRes := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}}, avif, "a.avif", "image/avif")
	mediaTestMustStatus(t, avifRes, http.StatusBadRequest, "wallpaper avif")
	if p := avifRes.problem(t); p.Code != "UNSUPPORTED_IMAGE_FORMAT" {
		t.Fatalf("wallpaper avif problem=%+v", p)
	}
	noFile := e.upload(http.MethodPost, "/api/wallpapers/upload", e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}}, "", "", nil, nil)
	mediaTestMustStatus(t, noFile, http.StatusBadRequest, "wallpaper no file")
	if p := noFile.problem(t); p.Detail != "请选择图片文件" {
		t.Fatalf("wallpaper no file problem=%+v", p)
	}

	// 自动类型与 MIME 按内容
	portrait := e.uploadWallpaper(e.adminCookie, nil, mediaTestPNG(t, 2, 4, 9, 9, 9), "portrait.png", "image/png")
	mediaTestMustStatus(t, portrait, http.StatusCreated, "portrait wallpaper")
	if portrait.mapData(t)["type"] != "mobile" {
		t.Fatalf("portrait should be mobile: %s", portrait.body)
	}
	landscape := e.uploadWallpaper(e.adminCookie, nil, mediaTestPNG(t, 4, 2, 11, 11, 11), "landscape.png", "image/png")
	mediaTestMustStatus(t, landscape, http.StatusCreated, "landscape wallpaper")
	if landscape.mapData(t)["type"] != "desktop" {
		t.Fatalf("landscape should be desktop: %s", landscape.body)
	}
	mismatch := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: "MIME 校验"}},
		mediaTestPNG(t, 3, 3, 0, 100, 200), "fake.gif", "image/gif")
	mediaTestMustStatus(t, mismatch, http.StatusCreated, "mime mismatch upload")
	mismatchID := mismatch.mapData(t)["id"].(string)
	mismatchFile := e.do(http.MethodGet, "/api/wallpapers/file/"+mismatchID, e.adminCookie, nil)
	if !strings.Contains(mismatchFile.header.Get("Content-Type"), "image/png") {
		t.Fatalf("mismatch content-type=%q", mismatchFile.header.Get("Content-Type"))
	}

	// 回收站：恢复、彻底删除、活跃壁纸保护、本人预览
	trashData := mediaTestPNG(t, 3, 3, 77, 88, 99)
	trashUp := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: "回收站壁纸"}}, trashData, "trash.png", "image/png")
	mediaTestMustStatus(t, trashUp, http.StatusCreated, "trash upload")
	trashID := trashUp.mapData(t)["id"].(string)
	beforeTrash := e.do(http.MethodGet, "/api/wallpapers/counts", e.adminCookie, nil).mapData(t)["trash"].(float64)
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+trashID, e.adminCookie, nil), http.StatusNoContent, "delete to trash")
	afterTrash := e.do(http.MethodGet, "/api/wallpapers/counts", e.adminCookie, nil).mapData(t)["trash"].(float64)
	if afterTrash != beforeTrash+1 {
		t.Fatalf("trash count=%v want %v", afterTrash, beforeTrash+1)
	}
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=mine&pageSize=200", e.adminCookie, nil).mapData(t)["items"].([]any)) == 0 {
		t.Fatal("unexpected empty mine list")
	}
	trashList := e.do(http.MethodGet, "/api/wallpapers/trash", e.adminCookie, nil)
	mediaTestMustStatus(t, trashList, http.StatusOK, "trash list")
	if !strings.Contains(string(trashList.body), trashID) {
		t.Fatalf("trash list missing id: %s", trashList.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/thumb/"+trashID, e.adminCookie, nil), http.StatusOK, "trash thumb")
	mediaTestMustStatus(t, e.do(http.MethodPost, "/api/wallpapers/trash/restore", e.adminCookie, map[string]any{"ids": []string{trashID}}), http.StatusOK, "restore wallpaper")
	if e.do(http.MethodGet, "/api/wallpapers/counts", e.adminCookie, nil).mapData(t)["trash"].(float64) != beforeTrash {
		t.Fatal("trash count after restore")
	}
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+trashID, e.adminCookie, nil), http.StatusNoContent, "delete trash again")
	purgeActive := e.do(http.MethodPost, "/api/wallpapers/trash/purge", e.adminCookie, map[string]any{"ids": []string{mismatchID}})
	mediaTestMustStatus(t, purgeActive, http.StatusOK, "purge active guard")
	if purgeActive.mapData(t)["purged"].(float64) != 0 {
		t.Fatalf("purge active=%s", purgeActive.body)
	}
	if !strings.Contains(string(e.do(http.MethodGet, "/api/wallpapers?scope=mine&pageSize=200", e.adminCookie, nil).body), mismatchID) {
		t.Fatal("active wallpaper removed by purge")
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+trashID, e.adminCookie, nil), http.StatusOK, "own trash file")
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+trashID, e.memberCookie, nil), http.StatusNotFound, "other trash file")
	purged := e.do(http.MethodPost, "/api/wallpapers/trash/purge", e.adminCookie, map[string]any{"ids": []string{trashID}})
	mediaTestMustStatus(t, purged, http.StatusOK, "purge trashed wallpaper")
	if purged.mapData(t)["purged"].(float64) != 1 {
		t.Fatalf("purged=%s", purged.body)
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/wallpapers/file/"+trashID, e.adminCookie, nil), http.StatusNotFound, "purged wallpaper file")

	// 同内容重新上传恢复回收站记录
	reupData := mediaTestPNG(t, 3, 3, 123, 45, 67)
	reupFirst := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: "重新上传壁纸"}}, reupData, "reup.png", "image/png")
	mediaTestMustStatus(t, reupFirst, http.StatusCreated, "reupload initial")
	reupID := reupFirst.mapData(t)["id"].(string)
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+reupID, e.adminCookie, nil), http.StatusNoContent, "delete reupload initial")
	reupAgain := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: "重新上传壁纸 2"}}, reupData, "reup2.png", "image/png")
	mediaTestMustStatus(t, reupAgain, http.StatusCreated, "reupload again")
	reupBody := reupAgain.mapData(t)
	if reupBody["id"] != reupID || reupBody["duplicate"] != true || reupBody["restored"] != true || reupBody["title"] != "重新上传壁纸 2" {
		t.Fatalf("reupload body=%s", reupAgain.body)
	}
	if strings.Contains(string(e.do(http.MethodGet, "/api/wallpapers/trash", e.adminCookie, nil).body), reupID) {
		t.Fatal("reuploaded wallpaper still in trash")
	}

	// 分页与批量收藏/删除
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res := e.uploadWallpaper(e.adminCookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: fmt.Sprintf("分页壁纸 %d", i+1)}},
			mediaTestPNG(t, 4, 3, uint8(150+i*20), 20, 30), fmt.Sprintf("page-%d.png", i), "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "page upload")
		ids = append(ids, res.mapData(t)["id"].(string))
	}
	firstPage := e.do(http.MethodGet, "/api/wallpapers?scope=mine&type=desktop&page=1&pageSize=2", e.adminCookie, nil)
	mediaTestMustStatus(t, firstPage, http.StatusOK, "wallpaper page 1")
	firstBody := firstPage.mapData(t)
	if firstBody["page"].(float64) != 1 || firstBody["pageSize"].(float64) != 2 || len(firstBody["items"].([]any)) != 2 {
		t.Fatalf("wallpaper page1=%s", firstPage.body)
	}
	secondPage := e.do(http.MethodGet, "/api/wallpapers?scope=mine&type=desktop&page=2&pageSize=2", e.adminCookie, nil)
	mediaTestMustStatus(t, secondPage, http.StatusOK, "wallpaper page 2")
	secondBody := secondPage.mapData(t)
	wantSecond := int(firstBody["total"].(float64)) - 2
	if wantSecond > 2 {
		wantSecond = 2
	}
	if len(secondBody["items"].([]any)) != wantSecond || secondBody["page"].(float64) != 2 {
		t.Fatalf("wallpaper page2=%s", secondPage.body)
	}
	batchFav := e.do(http.MethodPost, "/api/wallpapers/batch/favorite", e.adminCookie, map[string]any{"ids": ids[:2], "favorite": true})
	mediaTestMustStatus(t, batchFav, http.StatusOK, "batch favorite")
	if batchFav.mapData(t)["updated"].(float64) != 2 {
		t.Fatalf("batch fav=%s", batchFav.body)
	}
	favorites := e.do(http.MethodGet, "/api/wallpapers?scope=favorites&type=desktop&pageSize=200", e.adminCookie, nil).mapData(t)
	favIDs := make([]string, 0)
	for _, raw := range favorites["items"].([]any) {
		favIDs = append(favIDs, raw.(map[string]any)["id"].(string))
	}
	if len(favIDs) < 2 {
		t.Fatalf("favorites=%s", favorites)
	}
	batchUnfav := e.do(http.MethodPost, "/api/wallpapers/batch/favorite", e.adminCookie, map[string]any{"ids": ids[:2], "favorite": false})
	mediaTestMustStatus(t, batchUnfav, http.StatusOK, "batch unfavorite")
	batchDel := e.do(http.MethodPost, "/api/wallpapers/batch/delete", e.adminCookie, map[string]any{"ids": ids[:2]})
	mediaTestMustStatus(t, batchDel, http.StatusOK, "batch delete wallpapers")
	if batchDel.mapData(t)["removed"].(float64) != 2 {
		t.Fatalf("batch delete=%s", batchDel.body)
	}
	tooMany := make([]string, 5001)
	for i := range tooMany {
		tooMany[i] = id.New()
	}
	mediaTestMustStatus(t, e.do(http.MethodPost, "/api/wallpapers/batch/favorite", e.adminCookie, map[string]any{"ids": tooMany, "favorite": true}), http.StatusBadRequest, "wallpaper batch over limit")
	_ = ids[2]
}

func TestMediaStage4WallpaperCursor(t *testing.T) {
	e := mediaTestNewEnv(t)
	ids := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		res := e.uploadWallpaper(e.adminCookie, []mediaTestField{
			{name: "type", value: "desktop"}, {name: "title", value: fmt.Sprintf("游标壁纸 %d", i)},
		}, mediaTestPNG(t, 3, 2, uint8(10+i*30), 80, 90), fmt.Sprintf("cursor-wall-%d.png", i), "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "cursor wallpaper upload")
		ids = append(ids, res.mapData(t)["id"].(string))
	}
	fav := e.do(http.MethodPost, "/api/wallpapers/"+ids[0]+"/favorite", e.adminCookie, map[string]any{"favorite": true})
	mediaTestMustStatus(t, fav, http.StatusOK, "favorite oldest")

	walked := make([]string, 0, 4)
	cursor := ""
	for i := 0; i < 10; i++ {
		path := "/api/wallpapers?scope=mine&type=desktop&limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		res := e.do(http.MethodGet, path, e.adminCookie, nil)
		mediaTestMustStatus(t, res, http.StatusOK, "wallpaper cursor list")
		body := res.mapData(t)
		for _, raw := range body["items"].([]any) {
			walked = append(walked, raw.(map[string]any)["id"].(string))
		}
		next, _ := body["nextCursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(walked) != 4 {
		t.Fatalf("wallpaper cursor walked=%v", walked)
	}
	for i, idValue := range ids {
		if walked[len(ids)-1-i] != idValue {
			t.Fatalf("wallpaper cursor order=%v want reverse of %v", walked, ids)
		}
	}

	favWalked := make([]string, 0, 4)
	cursor = ""
	for i := 0; i < 10; i++ {
		path := "/api/wallpapers?scope=favorites&type=desktop&limit=1"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		res := e.do(http.MethodGet, path, e.adminCookie, nil)
		mediaTestMustStatus(t, res, http.StatusOK, "favorites cursor list")
		body := res.mapData(t)
		for _, raw := range body["items"].([]any) {
			favWalked = append(favWalked, raw.(map[string]any)["id"].(string))
		}
		next, _ := body["nextCursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(favWalked) != 1 || favWalked[0] != ids[0] {
		t.Fatalf("favorites cursor walked=%v", favWalked)
	}
}

func TestMediaStage4PublicAPIWallpapers(t *testing.T) {
	e := mediaTestNewEnv(t)

	publicUp := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"}, {name: "title", value: "公开壁纸"}, {name: "visibility", value: "public"},
	}, mediaTestPNG(t, 2, 2, 10, 20, 30), "public.png", "image/png")
	mediaTestMustStatus(t, publicUp, http.StatusCreated, "public wallpaper upload")
	publicID := publicUp.mapData(t)["id"].(string)
	privateUp := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"}, {name: "title", value: "私密壁纸"}, {name: "visibility", value: "private"},
	}, mediaTestPNG(t, 2, 2, 40, 50, 60), "private.png", "image/png")
	mediaTestMustStatus(t, privateUp, http.StatusCreated, "private wallpaper upload")
	privateID := privateUp.mapData(t)["id"].(string)

	// 默认关闭公开 API
	disabled := e.do(http.MethodGet, "/api/public/wallpapers/random", "", nil)
	mediaTestMustStatus(t, disabled, http.StatusNotFound, "public api disabled")
	if p := disabled.problem(t); p.Code != "NOT_FOUND" || p.Detail != "接口不存在" {
		t.Fatalf("disabled problem=%+v", p)
	}

	token := "test-public-api-token"
	sum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(sum[:])
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.PublicAPI = config.PublicAPIConfig{
			Enabled: true, TokenHash: tokenHash, TokenPrefix: "test",
			AllowAnonymous: true, RateLimitPerMinute: 100, RandomWallpaper: true, Favicon: true,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 匿名 JSON
	jsonRes := e.do(http.MethodGet, "/api/public/wallpapers/random?format=json", "", nil)
	mediaTestMustStatus(t, jsonRes, http.StatusOK, "public random json")
	jsonBody := jsonRes.mapData(t)
	if jsonBody["id"] != publicID || jsonBody["title"] != "公开壁纸" || jsonBody["type"] != "desktop" ||
		jsonBody["width"].(float64) != 2 || jsonBody["height"].(float64) != 2 ||
		jsonBody["url"] != "/api/public/wallpapers/"+publicID+"/file" {
		t.Fatalf("public random json=%s", jsonRes.body)
	}
	if jsonRes.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("public random cache=%q", jsonRes.header.Get("Cache-Control"))
	}
	for k, want := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Cross-Origin-Resource-Policy": "cross-origin",
		"X-Robots-Tag":                 "noindex",
		"Referrer-Policy":              "no-referrer",
	} {
		if got := jsonRes.header.Get(k); got != want {
			t.Errorf("public header %s=%q want %q", k, got, want)
		}
	}

	// 默认 image、no-store
	imageRes := e.do(http.MethodGet, "/api/public/wallpapers/random", "", nil)
	mediaTestMustStatus(t, imageRes, http.StatusOK, "public random image")
	if !strings.Contains(imageRes.header.Get("Content-Type"), "image/png") ||
		imageRes.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("public random image headers=%v", imageRes.header)
	}
	if len(imageRes.body) == 0 {
		t.Fatal("public random image empty")
	}

	// 空公开集合 / 类型不匹配
	if _, err := e.db.SQL.Exec("UPDATE wallpaper SET visibility = 'private' WHERE id = ?", publicID); err != nil {
		t.Fatal(err)
	}
	empty := e.do(http.MethodGet, "/api/public/wallpapers/random", "", nil)
	mediaTestMustStatus(t, empty, http.StatusNotFound, "public random empty")
	if p := empty.problem(t); p.Detail != "还没有公开壁纸" {
		t.Fatalf("public random empty problem=%+v", p)
	}
	if _, err := e.db.SQL.Exec("UPDATE wallpaper SET visibility = 'public' WHERE id = ?", publicID); err != nil {
		t.Fatal(err)
	}
	mobileEmpty := e.do(http.MethodGet, "/api/public/wallpapers/random?type=mobile&format=json", "", nil)
	mediaTestMustStatus(t, mobileEmpty, http.StatusNotFound, "public random mobile empty")
	badType := e.do(http.MethodGet, "/api/public/wallpapers/random?type=wide", "", nil)
	mediaTestMustStatus(t, badType, http.StatusBadRequest, "public random bad type")
	if p := badType.problem(t); p.Code != "VALIDATION_FAILED" || !strings.Contains(p.Detail, "type：") {
		t.Fatalf("bad type problem=%+v", p)
	}

	// 公开壁纸原图长缓存
	fileRes := e.do(http.MethodGet, "/api/public/wallpapers/"+publicID+"/file", "", nil)
	mediaTestMustStatus(t, fileRes, http.StatusOK, "public wallpaper file")
	if !strings.Contains(fileRes.header.Get("Content-Type"), "image/png") ||
		fileRes.header.Get("Cache-Control") != "public, max-age=300, stale-while-revalidate=60" ||
		fileRes.header.Get("ETag") == "" ||
		fileRes.header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("public file headers=%v", fileRes.header)
	}
	mediaTestMustStatus(t, e.do(http.MethodGet, "/api/public/wallpapers/"+privateID+"/file", "", nil), http.StatusNotFound, "public private file")
	badID := e.do(http.MethodGet, "/api/public/wallpapers/not-a-ulid/file", "", nil)
	mediaTestMustStatus(t, badID, http.StatusBadRequest, "public bad id")
	if p := badID.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "参数：壁纸 ID 不正确" {
		t.Fatalf("bad id problem=%+v", p)
	}

	// Token 鉴权与限流
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.PublicAPI.AllowAnonymous = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	noKey := e.do(http.MethodGet, "/api/public/wallpapers/random", "", nil)
	mediaTestMustStatus(t, noKey, http.StatusUnauthorized, "public no key")
	if p := noKey.problem(t); p.Code != "PUBLIC_API_AUTH" || p.Title != "需要 API Key" || p.Detail != "请提供公开接口 Key" {
		t.Fatalf("no key problem=%+v", p)
	}
	wrongKey := e.doHeaders(http.MethodGet, "/api/public/wallpapers/random", "", map[string]string{"X-API-Key": "wrong"})
	mediaTestMustStatus(t, wrongKey, http.StatusUnauthorized, "public wrong key")
	if p := wrongKey.problem(t); p.Code != "PUBLIC_API_AUTH" || p.Title != "API Key 不正确" || p.Detail != "请检查公开接口 Key" {
		t.Fatalf("wrong key problem=%+v", p)
	}
	withKey := e.doHeaders(http.MethodGet, "/api/public/wallpapers/random?format=json", "", map[string]string{"X-API-Key": token})
	mediaTestMustStatus(t, withKey, http.StatusOK, "public x-api-key")
	withBearer := e.doHeaders(http.MethodGet, "/api/public/wallpapers/"+publicID+"/file", "", map[string]string{"Authorization": "Bearer " + token})
	mediaTestMustStatus(t, withBearer, http.StatusOK, "public bearer")
	if cc := withBearer.header.Get("Cache-Control"); cc != "private, max-age=300, stale-while-revalidate=60" {
		t.Fatalf("token-protected wallpaper cache=%q", cc)
	}

	// 功能开关关闭
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.PublicAPI.RandomWallpaper = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	off := e.doHeaders(http.MethodGet, "/api/public/wallpapers/random", "", map[string]string{"X-API-Key": token})
	mediaTestMustStatus(t, off, http.StatusNotFound, "public feature off")
	if p := off.problem(t); p.Detail != "接口不存在" {
		t.Fatalf("feature off problem=%+v", p)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.PublicAPI.RandomWallpaper = true
		cfg.PublicAPI.Enabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	globalOff := e.doHeaders(http.MethodGet, "/api/public/wallpapers/random", "", map[string]string{"X-API-Key": token})
	mediaTestMustStatus(t, globalOff, http.StatusNotFound, "public global off")
}
