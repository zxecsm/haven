package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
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
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const shareTestPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

type shareTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type shareTestEnv struct {
	t      *testing.T
	dir    string
	paths  config.Paths
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine

	adminID     string
	adminCookie string
	aliceID     string
	aliceCookie string

	mu     sync.Mutex
	pushes []shareTestPush
}

type shareTestResp struct {
	code    int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func shareTestNewEnv(t *testing.T, update func(*config.FileConfig) error) *shareTestEnv {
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
	if update != nil {
		if _, err := store.Update(update); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(context.Background()); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	e := &shareTestEnv{t: t, dir: dir, paths: paths, store: store, db: database}
	admin, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "share_admin", DisplayName: "分享管理员", PasswordHash: "x", Role: "admin", IsSuperadmin: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "share_alice", DisplayName: "爱丽丝", PasswordHash: "x", Role: "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	e.adminID = admin.ID
	e.aliceID = alice.ID
	state := newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		Library: &library.Service{DB: database, Paths: paths, Config: store},
		PushToUser: func(userID, topic string, data any) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.pushes = append(e.pushes, shareTestPush{UserID: userID, Topic: topic, Data: data})
		},
	})
	e.state = state
	e.adminCookie = e.cookieFor(admin.ID)
	e.aliceCookie = e.cookieFor(alice.ID)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		TrustMiddleware(state.trust),
		SecurityHeadersMiddleware(),
		RecoveryMiddleware(zap.NewNop()),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
		VerifyOriginMiddleware(),
		PublicAPIHeadersMiddleware(),
	)
	api := engine.Group("/api")
	state.registerShareRoutes(api)
	state.registerPublicShareRoutes(api)
	state.registerNoteRoutes(api)
	state.registerNotebookRoutes(api)
	state.registerBookmarkRoutes(api)
	state.registerBookmarkGroupRoutes(api)
	state.registerFileRoutes(api)
	state.registerTaskRoutes(api)
	e.engine = engine

	t.Cleanup(func() {
		if m := e.state.taskManager(); m != nil {
			e.state.cancelUserTasksAndWait(e.aliceID, 1000)
			e.state.cancelUserTasksAndWait(e.adminID, 1000)
			m.resetMemory()
		}
		_ = database.Close()
	})
	return e
}

func (e *shareTestEnv) cookieFor(userID string) string {
	e.t.Helper()
	sess, err := e.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "shares-test"})
	if err != nil {
		e.t.Fatal(err)
	}
	return "sid=" + sess.Token
}

func (e *shareTestEnv) do(method, path, cookie string, body any, headers map[string]string) *shareTestResp {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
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
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", "http://example.com")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	return &shareTestResp{
		code:    rec.Code,
		header:  rec.Header(),
		body:    rec.Body.Bytes(),
		cookies: (&http.Response{Header: rec.Header()}).Cookies(),
	}
}

func (e *shareTestEnv) jsonReq(method, path, cookie string, body any) *shareTestResp {
	e.t.Helper()
	return e.do(method, path, cookie, body, nil)
}

func (r *shareTestResp) decode(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode json failed: %v body=%s", err, r.body)
	}
	return out
}

func shareTestStr(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func shareTestMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

func shareTestArr(m map[string]any, key string) []any {
	if v, ok := m[key].([]any); ok {
		return v
	}
	return nil
}

func shareTestBool(m map[string]any, key string) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

func shareTestNum(m map[string]any, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func (e *shareTestEnv) expect(res *shareTestResp, status int) map[string]any {
	e.t.Helper()
	if res.code != status {
		e.t.Fatalf("expected status %d, got %d body=%s", status, res.code, res.body)
	}
	if len(res.body) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err == nil {
		return out
	}
	return map[string]any{}
}

func (e *shareTestEnv) problemCode(res *shareTestResp) string {
	e.t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err != nil {
		e.t.Fatalf("decode problem failed: %v body=%s", err, res.body)
	}
	code, _ := out["code"].(string)
	return code
}

func (e *shareTestEnv) createNote(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/notes", cookie, body), http.StatusCreated)
}

func (e *shareTestEnv) createNotebook(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/notebooks", cookie, body), http.StatusCreated)
}

func (e *shareTestEnv) createBookmarkGroup(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/bookmark-groups", cookie, body), http.StatusCreated)
}

func (e *shareTestEnv) createBookmark(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/bookmarks", cookie, body), http.StatusCreated)
}

func (e *shareTestEnv) createDir(cookie, parent, name string) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/files/dir", cookie, map[string]any{"path": parent, "name": name}), http.StatusCreated)
}

func (e *shareTestEnv) createFile(cookie, parent, name, content string) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/files/file", cookie, map[string]any{
		"path": parent, "name": name, "content": content,
	}), http.StatusCreated)
}

func (e *shareTestEnv) createShare(cookie string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.expect(e.jsonReq(http.MethodPost, "/api/shares", cookie, body), http.StatusCreated)
}

func (e *shareTestEnv) uploadIcon() string {
	e.t.Helper()
	pngData, err := base64.StdEncoding.DecodeString(shareTestPNGBase64)
	if err != nil {
		e.t.Fatal(err)
	}
	data := append(append([]byte{}, pngData...), []byte("-share-icon")...)
	body := e.expect(e.jsonReq(http.MethodPost, "/api/bookmarks/icon", e.adminCookie, map[string]any{
		"data": base64.StdEncoding.EncodeToString(data), "mime": "image/png",
	}), http.StatusCreated)
	return shareTestStr(body, "file")
}

func (e *shareTestEnv) setAvatar(userID string) {
	e.t.Helper()
	pngData, err := base64.StdEncoding.DecodeString(shareTestPNGBase64)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.state.avatarSave(context.Background(), userID, pngData, "image/png"); err != nil {
		e.t.Fatal(err)
	}
}

func shareTestFindCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func shareTestCookieHeader(cookie *http.Cookie) string {
	return cookie.Name + "=" + cookie.Value
}

func shareTestJoinCookies(parts ...string) string {
	nonEmpty := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	return strings.Join(nonEmpty, "; ")
}

func (e *shareTestEnv) insertMusicPlaylist(userID, name, visibility string) string {
	e.t.Helper()
	now := timeutil.NowMs()
	playlistID := id.New()
	if _, err := e.db.SQL.Exec(
		`INSERT INTO music_playlist (id, user_id, name, visibility, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`, playlistID, userID, name, visibility, 1024, now, now); err != nil {
		e.t.Fatal(err)
	}
	return playlistID
}

func (e *shareTestEnv) storeMusicBlob(data []byte, mime string) string {
	e.t.Helper()
	stored, err := e.state.lib.StoreBuffer(context.Background(), data, mime)
	if err != nil {
		e.t.Fatal(err)
	}
	return stored.Hash
}

func (e *shareTestEnv) insertMusicTrack(userID, playlistID, title, visibility, audioHash, coverHash, videoHash, lyrics string) string {
	e.t.Helper()
	now := timeutil.NowMs()
	trackID := id.New()
	var duration float64 = 1.5
	var size int64 = 16
	if _, err := e.db.SQL.Exec(
		`INSERT INTO music_track
		   (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
		    lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
		 VALUES (?, ?, ?, '歌手', '专辑', ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?)`,
		trackID, userID, title, duration, audioHash, coverHash, videoHash, videoSizeForTest(videoHash),
		lyrics, visibility, size, strings.ToLower(title), now, now); err != nil {
		e.t.Fatal(err)
	}
	if playlistID != "" {
		if _, err := e.db.SQL.Exec(
			`INSERT INTO music_playlist_item (playlist_id, track_id, sort_order) VALUES (?, ?, ?)`,
			playlistID, trackID, 1024); err != nil {
			e.t.Fatal(err)
		}
	}
	return trackID
}

func videoSizeForTest(videoHash string) int64 {
	if videoHash == "" {
		return 0
	}
	return 12
}

func (e *shareTestEnv) countUserTracks(userID string) int {
	e.t.Helper()
	var count int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM music_track WHERE user_id = ?`, userID).Scan(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func (e *shareTestEnv) captchaAnswer() map[string]any {
	e.t.Helper()
	ch, err := e.state.captcha.issue(captchaThemeLight)
	if err != nil {
		e.t.Fatalf("issue captcha: %v", err)
	}
	e.state.captcha.mu.Lock()
	entry := e.state.captcha.entries[ch.CaptchaID]
	var boxes []captchaDotBox
	if entry != nil {
		boxes = append(boxes, entry.boxes...)
	}
	e.state.captcha.mu.Unlock()
	if entry == nil {
		e.t.Fatalf("captcha %q not found", ch.CaptchaID)
	}
	points := make([]map[string]int, len(boxes))
	for i, box := range boxes {
		points[i] = map[string]int{"x": box.X + box.Width/2, "y": box.Y + box.Height/2}
	}
	return map[string]any{"captchaId": ch.CaptchaID, "captchaPoints": points}
}

func (e *shareTestEnv) withCaptcha(body map[string]any) map[string]any {
	e.t.Helper()
	out := make(map[string]any, len(body)+2)
	for k, v := range body {
		out[k] = v
	}
	for k, v := range e.captchaAnswer() {
		out[k] = v
	}
	return out
}

/* ------------------------------ 测试用例 ------------------------------ */

func TestSharesPasswordFailuresRequireCaptcha(t *testing.T) {
	e := shareTestNewEnv(t, func(cfg *config.FileConfig) error {
		cfg.Security.LoginCaptchaThreshold = 2
		cfg.Security.LoginCaptchaWindowMinutes = 1
		cfg.Security.LoginCaptchaDurationMinutes = 1
		return nil
	})
	note := e.createNote(e.adminCookie, map[string]any{"title": "验证码测试", "content": "正文", "tags": []string{}})
	share := e.createShare(e.adminCookie, map[string]any{
		"kind": "note", "target": shareTestStr(note, "id"), "password": "open-sesame",
	})
	token := shareTestStr(share, "token")
	unlockPath := "/api/public/shares/" + token + "/unlock"

	for i := 0; i < 2; i++ {
		res := e.jsonReq(http.MethodPost, unlockPath, "", map[string]any{"password": "wrong"})
		if res.code != http.StatusUnauthorized || e.problemCode(res) != "SHARE_PASSWORD" {
			t.Fatalf("wrong password %d status=%d body=%s", i, res.code, res.body)
		}
	}

	required := e.jsonReq(http.MethodPost, unlockPath, "", map[string]any{"password": "open-sesame"})
	if required.code != http.StatusUnauthorized || e.problemCode(required) != "SHARE_CAPTCHA_REQUIRED" {
		t.Fatalf("expected SHARE_CAPTCHA_REQUIRED, status=%d body=%s", required.code, required.body)
	}
	invalid := e.jsonReq(http.MethodPost, unlockPath, "", map[string]any{
		"password":      "open-sesame",
		"captchaId":     "not-a-real-captcha",
		"captchaPoints": []map[string]int{{"x": 0, "y": 0}, {"x": 0, "y": 0}, {"x": 0, "y": 0}},
	})
	if invalid.code != http.StatusUnauthorized || e.problemCode(invalid) != "SHARE_CAPTCHA_INVALID" {
		t.Fatalf("expected SHARE_CAPTCHA_INVALID, status=%d body=%s", invalid.code, invalid.body)
	}

	// 标记期内通过请求头提交密码同样需要验证码，不能绕过。
	headerAttempt := e.do(http.MethodGet, "/api/public/shares/"+token, "", nil, map[string]string{"X-Share-Password": "open-sesame"})
	if headerAttempt.code != http.StatusUnauthorized || e.problemCode(headerAttempt) != "SHARE_CAPTCHA_REQUIRED" {
		t.Fatalf("expected header SHARE_CAPTCHA_REQUIRED, status=%d body=%s", headerAttempt.code, headerAttempt.body)
	}

	// 通过验证码后密码仍错误：计失败并保持标记。
	wrongWithCaptcha := e.jsonReq(http.MethodPost, unlockPath, "", e.withCaptcha(map[string]any{"password": "wrong"}))
	if wrongWithCaptcha.code != http.StatusUnauthorized || e.problemCode(wrongWithCaptcha) != "SHARE_PASSWORD" {
		t.Fatalf("wrong password with captcha status=%d body=%s", wrongWithCaptcha.code, wrongWithCaptcha.body)
	}

	// 正确密码 + 有效验证码解锁成功并清除标记，之后无需验证码。
	ok := e.jsonReq(http.MethodPost, unlockPath, "", e.withCaptcha(map[string]any{"password": "open-sesame"}))
	if ok.code != http.StatusOK {
		t.Fatalf("unlock with captcha status=%d body=%s", ok.code, ok.body)
	}
	again := e.jsonReq(http.MethodPost, unlockPath, "", map[string]any{"password": "open-sesame"})
	if again.code != http.StatusOK {
		t.Fatalf("unlock after success status=%d body=%s", again.code, again.body)
	}
}

func TestSharesNotePasswordUnlockCancelAndAvatar(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	note := e.createNote(e.adminCookie, map[string]any{"title": "公开笔记", "content": "# 标题\n\n正文内容", "tags": []string{"测试"}})
	noteID := shareTestStr(note, "id")
	share := e.createShare(e.adminCookie, map[string]any{
		"kind": "note", "target": noteID, "password": "open-sesame", "expiresHours": 24,
	})
	if !shareTestBool(share, "hasPassword") || shareTestStr(share, "kind") != "note" {
		t.Fatalf("unexpected share: %+v", share)
	}
	token := shareTestStr(share, "token")
	if shareTestStr(share, "url") != "/s/"+token {
		t.Fatalf("share url=%q", shareTestStr(share, "url"))
	}
	shareID := shareTestStr(share, "id")

	locked := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, "", nil)
	if locked.code != http.StatusUnauthorized || e.problemCode(locked) != "SHARE_PASSWORD" {
		t.Fatalf("locked=%d %s", locked.code, locked.body)
	}
	wrong := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/unlock", "", map[string]any{"password": "wrong"})
	if wrong.code != http.StatusUnauthorized {
		t.Fatalf("wrong unlock=%d %s", wrong.code, wrong.body)
	}
	unlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/unlock", "", map[string]any{"password": "open-sesame"})
	if unlocked.code != http.StatusOK {
		t.Fatalf("unlock=%d %s", unlocked.code, unlocked.body)
	}
	body := unlocked.decode(t)
	noteBody := shareTestMap(body, "note")
	owner := shareTestMap(body, "owner")
	if !strings.Contains(shareTestStr(noteBody, "content"), "正文内容") {
		t.Fatalf("unlocked note=%+v", noteBody)
	}
	if tags := shareTestArr(noteBody, "tags"); len(tags) != 1 || tags[0] != "测试" {
		t.Fatalf("unlocked tags=%+v", tags)
	}
	if owner == nil || shareTestStr(owner, "username") != "share_admin" || shareTestStr(owner, "displayName") == "" {
		t.Fatalf("owner=%+v", owner)
	}
	if shareTestStr(owner, "avatar") != "" {
		t.Fatalf("avatar should be empty: %+v", owner)
	}
	unlockCookie := shareTestFindCookie(unlocked.cookies, "haven_share_"+token)
	if unlockCookie == nil {
		t.Fatalf("missing unlock cookie: %v", unlocked.header.Values("Set-Cookie"))
	}
	if !unlockCookie.HttpOnly || unlockCookie.SameSite != http.SameSiteLaxMode ||
		unlockCookie.Path != "/api/public/shares/"+token || unlockCookie.MaxAge != 12*3600 {
		t.Fatalf("unexpected unlock cookie: %+v", unlockCookie)
	}
	unlockHeader := shareTestCookieHeader(unlockCookie)

	again := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, unlockHeader, nil)
	if again.code != http.StatusOK {
		t.Fatalf("again=%d %s", again.code, again.body)
	}
	if title := shareTestStr(shareTestMap(again.decode(t), "note"), "title"); title != "公开笔记" {
		t.Fatalf("again title=%q", title)
	}

	lockedAvatar := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/owner/avatar", "", nil)
	if lockedAvatar.code != http.StatusUnauthorized || e.problemCode(lockedAvatar) != "SHARE_PASSWORD" {
		t.Fatalf("locked avatar=%d %s", lockedAvatar.code, lockedAvatar.body)
	}
	missingAvatar := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/owner/avatar", unlockHeader, nil)
	if missingAvatar.code != http.StatusNotFound {
		t.Fatalf("missing avatar=%d %s", missingAvatar.code, missingAvatar.body)
	}
	e.setAvatar(e.adminID)
	avatar := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/owner/avatar", unlockHeader, nil)
	if avatar.code != http.StatusOK || !strings.HasPrefix(avatar.header.Get("Content-Type"), "image/") {
		t.Fatalf("avatar=%d headers=%v", avatar.code, avatar.header)
	}
	refreshed := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, unlockHeader, nil)
	refreshedOwner := shareTestMap(refreshed.decode(t), "owner")
	if !strings.Contains(shareTestStr(refreshedOwner, "avatar"), "/api/public/shares/"+token+"/owner/avatar") {
		t.Fatalf("refreshed owner=%+v", refreshedOwner)
	}

	forbidden := e.jsonReq(http.MethodPost, "/api/shares", e.aliceCookie, map[string]any{"kind": "note", "target": noteID})
	if forbidden.code != http.StatusNotFound {
		t.Fatalf("alice share admin note=%d %s", forbidden.code, forbidden.body)
	}

	adminLocked := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, e.adminCookie, nil)
	if adminLocked.code != http.StatusUnauthorized {
		t.Fatalf("admin locked=%d", adminLocked.code)
	}
	adminUnlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/unlock", e.adminCookie, map[string]any{"password": "open-sesame"})
	if adminUnlocked.code != http.StatusOK || !shareTestBool(adminUnlocked.decode(t), "viewerIsOwner") {
		t.Fatalf("admin unlock=%d %s", adminUnlocked.code, adminUnlocked.body)
	}
	adminUnlockCookie := shareTestFindCookie(adminUnlocked.cookies, "haven_share_"+token)
	if adminUnlockCookie == nil {
		t.Fatalf("missing admin unlock cookie")
	}
	adminBoth := shareTestJoinCookies(e.adminCookie, shareTestCookieHeader(adminUnlockCookie))
	adminAgain := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, adminBoth, nil)
	if adminAgain.code != http.StatusOK || !shareTestBool(adminAgain.decode(t), "viewerIsOwner") {
		t.Fatalf("admin again=%d %s", adminAgain.code, adminAgain.body)
	}
	ownSave := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/save", adminBoth, nil)
	if ownSave.code != http.StatusBadRequest {
		t.Fatalf("own save=%d %s", ownSave.code, ownSave.body)
	}

	revoked := e.jsonReq(http.MethodDelete, "/api/shares/"+shareID, e.adminCookie, nil)
	if revoked.code != http.StatusNoContent {
		t.Fatalf("revoke=%d %s", revoked.code, revoked.body)
	}
	afterRevoke := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, unlockHeader, nil)
	if afterRevoke.code != http.StatusNotFound {
		t.Fatalf("after revoke=%d", afterRevoke.code)
	}
	if _, err := e.state.avatarRemove(context.Background(), e.adminID); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	foundSharePush := false
	for _, p := range e.pushes {
		if p.Topic == "shares" {
			foundSharePush = true
		}
	}
	e.mu.Unlock()
	if !foundSharePush {
		t.Fatalf("expected shares push event")
	}
}

func TestSharesBookmarkGroupSubtreePaginationPasswordAndIcons(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	group := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "分页分组"})
	groupID := shareTestStr(group, "id")
	for i := 1; i <= 3; i++ {
		e.createBookmark(e.adminCookie, map[string]any{
			"title": "分页书签 " + string(rune('0'+i)), "url": "https://page-" + string(rune('0'+i)) + ".example.com/", "groupId": groupID,
		})
	}
	child := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "子分组", "parentId": groupID})
	childID := shareTestStr(child, "id")
	e.createBookmark(e.adminCookie, map[string]any{"title": "子分组书签", "url": "https://child.example.com/", "groupId": childID})
	outside := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "外部组"})
	outsideID := shareTestStr(outside, "id")
	outsideBookmark := e.createBookmark(e.adminCookie, map[string]any{"title": "外部书签", "url": "https://outside.example.com/", "groupId": outsideID})
	outsideBookmarkID := shareTestStr(outsideBookmark, "id")

	share := e.createShare(e.adminCookie, map[string]any{"kind": "bookmark_group", "target": groupID})
	token := shareTestStr(share, "token")
	info := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token, "", nil), http.StatusOK)
	if shareTestStr(shareTestMap(info, "group"), "name") != "分页分组" || shareTestNum(info, "total") != 4 {
		t.Fatalf("info=%+v", info)
	}
	if _, ok := info["bookmarks"]; ok {
		t.Fatalf("bookmarks should not be embedded: %+v", info)
	}
	if shareTestBool(info, "viewerIsOwner") {
		t.Fatalf("anonymous should not be owner")
	}
	ownerInfo := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token, e.adminCookie, nil), http.StatusOK)
	if !shareTestBool(ownerInfo, "viewerIsOwner") {
		t.Fatalf("admin info should be owner: %+v", ownerInfo)
	}

	first := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/bookmarks?page=1&pageSize=2", "", nil), http.StatusOK)
	if shareTestNum(first, "total") != 4 || len(shareTestArr(first, "items")) != 2 {
		t.Fatalf("first=%+v", first)
	}
	second := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/bookmarks?page=2&pageSize=2", "", nil), http.StatusOK)
	if shareTestNum(second, "total") != 4 || len(shareTestArr(second, "items")) != 2 {
		t.Fatalf("second=%+v", second)
	}
	all := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/bookmarks?page=1&pageSize=50", "", nil), http.StatusOK)
	titles := map[string]bool{}
	for _, item := range shareTestArr(all, "items") {
		titles[shareTestStr(item.(map[string]any), "title")] = true
	}
	if !titles["子分组书签"] || titles["外部书签"] {
		t.Fatalf("titles=%+v", titles)
	}

	seen := map[string]bool{}
	cursorValue := ""
	for guard := 0; guard < 10; guard++ {
		path := "/api/public/shares/" + token + "/bookmarks?limit=2"
		if cursorValue != "" {
			path += "&cursor=" + cursorValue
		}
		page := e.expect(e.jsonReq(http.MethodGet, path, "", nil), http.StatusOK)
		for _, item := range shareTestArr(page, "items") {
			seen[shareTestStr(item.(map[string]any), "title")] = true
		}
		next, _ := page["nextCursor"].(string)
		cursorValue = next
		if cursorValue == "" {
			break
		}
	}
	if cursorValue != "" || len(seen) != 4 {
		t.Fatalf("cursor pages cursor=%q seen=%d %+v", cursorValue, len(seen), seen)
	}
	broken := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/bookmarks?cursor=broken", "", nil)
	if broken.code != http.StatusBadRequest {
		t.Fatalf("broken cursor=%d %s", broken.code, broken.body)
	}

	// 密码保护 + 图标
	icon := e.uploadIcon()
	iconBookmark := e.createBookmark(e.adminCookie, map[string]any{
		"title": "带图标书签", "url": "https://icon.example.com/", "groupId": childID, "icon": icon,
	})
	iconBookmarkID := shareTestStr(iconBookmark, "id")
	passwordShare := e.createShare(e.adminCookie, map[string]any{
		"kind": "bookmark_group", "target": groupID, "password": "bookmark-pass",
	})
	passwordToken := shareTestStr(passwordShare, "token")
	if denied := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/bookmarks", "", nil); denied.code != http.StatusUnauthorized {
		t.Fatalf("password bookmarks denied=%d %s", denied.code, denied.body)
	}
	if denied := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/icon/"+iconBookmarkID, "", nil); denied.code != http.StatusUnauthorized {
		t.Fatalf("password icon denied=%d %s", denied.code, denied.body)
	}
	unlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/unlock", "", map[string]any{"password": "bookmark-pass"})
	if unlocked.code != http.StatusOK {
		t.Fatalf("unlock=%d %s", unlocked.code, unlocked.body)
	}
	cookie := shareTestFindCookie(unlocked.cookies, "haven_share_"+passwordToken)
	if cookie == nil {
		t.Fatalf("missing bookmark unlock cookie")
	}
	cookieHeader := shareTestCookieHeader(cookie)
	page := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/bookmarks", cookieHeader, nil), http.StatusOK)
	if len(shareTestArr(page, "items")) != 5 {
		t.Fatalf("password page=%+v", page)
	}
	iconResp := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/icon/"+iconBookmarkID, cookieHeader, nil)
	if iconResp.code != http.StatusOK || iconResp.header.Get("Content-Security-Policy") == "" {
		t.Fatalf("icon=%d headers=%v", iconResp.code, iconResp.header)
	}
	outsideIcon := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/icon/"+outsideBookmarkID, cookieHeader, nil)
	if outsideIcon.code != http.StatusNotFound {
		t.Fatalf("outside icon=%d %s", outsideIcon.code, outsideIcon.body)
	}

	// 删除分组自动撤销分享
	if res := e.jsonReq(http.MethodDelete, "/api/bookmark-groups/"+groupID, e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete group=%d %s", res.code, res.body)
	}
	for _, tok := range []string{token, passwordToken} {
		if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+tok, "", nil); res.code != http.StatusNotFound {
			t.Fatalf("share after group delete token=%s status=%d", tok, res.code)
		}
	}
}

func TestSharesDirectorySymlinkPaginationDownloadAndHeaders(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	e.createDir(e.adminCookie, "/", "escape-share")
	e.createDir(e.adminCookie, "/", "escape-private")
	if err := os.WriteFile(filepath.Join(e.dir, "escape-private", "secret.txt"), []byte("private secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkOK := os.Symlink(filepath.Join("..", "escape-private"), filepath.Join(e.dir, "escape-share", "link")) == nil
	escapeShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/escape-share"})
	if shareTestStr(escapeShare, "kind") != "dir" {
		t.Fatalf("expected dir share: %+v", escapeShare)
	}
	escapeToken := shareTestStr(escapeShare, "token")
	if symlinkOK {
		if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+escapeToken+"?path=link", "", nil); res.code != http.StatusNotFound {
			t.Fatalf("symlink dir=%d %s", res.code, res.body)
		}
		if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+escapeToken+"/download?path=link/secret.txt", "", nil); res.code != http.StatusNotFound {
			t.Fatalf("symlink download=%d %s", res.code, res.body)
		}
	}

	e.createDir(e.adminCookie, "/", "page-share")
	for i := 1; i <= 3; i++ {
		e.createFile(e.adminCookie, "/page-share", "page-"+string(rune('0'+i))+".txt", "page")
	}
	pageShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/page-share"})
	pageToken := shareTestStr(pageShare, "token")
	page1 := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+pageToken+"?page=1&pageSize=2", "", nil), http.StatusOK)
	if shareTestNum(page1, "total") != 3 || len(shareTestArr(page1, "entries")) != 2 {
		t.Fatalf("page1=%+v", page1)
	}
	page2 := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+pageToken+"?page=2&pageSize=2", "", nil), http.StatusOK)
	if len(shareTestArr(page2, "entries")) != 1 {
		t.Fatalf("page2=%+v", page2)
	}
	var views int
	if err := e.db.SQL.QueryRow(`SELECT views FROM share WHERE token = ?`, pageToken).Scan(&views); err != nil {
		t.Fatal(err)
	}
	if views != 1 {
		t.Fatalf("directory share root views=%d want 1", views)
	}
	seenNames := []string{}
	cursorValue := ""
	for guard := 0; guard < 10; guard++ {
		path := "/api/public/shares/" + pageToken + "?limit=2"
		if cursorValue != "" {
			path += "&cursor=" + cursorValue
		}
		res := e.expect(e.jsonReq(http.MethodGet, path, "", nil), http.StatusOK)
		for _, entry := range shareTestArr(res, "entries") {
			seenNames = append(seenNames, shareTestStr(entry.(map[string]any), "name"))
		}
		next, _ := res["nextCursor"].(string)
		cursorValue = next
		if cursorValue == "" {
			break
		}
	}
	if cursorValue != "" || len(seenNames) != 3 {
		t.Fatalf("dir cursor names=%v cursor=%q", seenNames, cursorValue)
	}

	e.createDir(e.adminCookie, "/", "secret")
	e.createFile(e.adminCookie, "/secret", "inside.txt", "inside secret")
	fileShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/secret", "password": "file-pass"})
	fileToken := shareTestStr(fileShare, "token")
	denied := e.jsonReq(http.MethodGet, "/api/public/shares/"+fileToken+"/download?path=inside.txt", "", nil)
	if denied.code != http.StatusUnauthorized || denied.header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("denied download=%d headers=%v body=%s", denied.code, denied.header, denied.body)
	}
	unlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+fileToken+"/unlock", "", map[string]any{"password": "file-pass"})
	if unlocked.code != http.StatusOK {
		t.Fatalf("unlock file share=%d %s", unlocked.code, unlocked.body)
	}
	fileUnlockCookie := shareTestFindCookie(unlocked.cookies, "haven_share_"+fileToken)
	if fileUnlockCookie == nil {
		t.Fatalf("missing file unlock cookie")
	}
	fileUnlockHeader := shareTestCookieHeader(fileUnlockCookie)
	info := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+fileToken, fileUnlockHeader, nil), http.StatusOK)
	foundInside := false
	for _, entry := range shareTestArr(info, "entries") {
		if shareTestStr(entry.(map[string]any), "name") == "inside.txt" {
			foundInside = true
		}
	}
	if !foundInside {
		t.Fatalf("unlock info entries=%+v", info)
	}
	downloaded := e.jsonReq(http.MethodGet, "/api/public/shares/"+fileToken+"/download?path=inside.txt", fileUnlockHeader, nil)
	if downloaded.code != http.StatusOK || string(downloaded.body) != "inside secret" {
		t.Fatalf("downloaded=%d %q", downloaded.code, downloaded.body)
	}

	// 登录用户解锁目录分享不会把用户 ID 当作分页游标
	aliceUnlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+fileToken+"/unlock", e.aliceCookie, map[string]any{"password": "file-pass"})
	if aliceUnlocked.code != http.StatusOK {
		t.Fatalf("alice unlock=%d %s", aliceUnlocked.code, aliceUnlocked.body)
	}
	foundHello := false
	for _, entry := range shareTestArr(aliceUnlocked.decode(t), "entries") {
		if shareTestStr(entry.(map[string]any), "name") == "inside.txt" {
			foundHello = true
		}
	}
	if !foundHello {
		t.Fatalf("alice unlock entries=%s", aliceUnlocked.body)
	}

	// 密码分享请求头下载
	e.createFile(e.adminCookie, "/", "header-pass.txt", "header")
	headerShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/header-pass.txt", "password": "header-pass"})
	headerToken := shareTestStr(headerShare, "token")
	okHeader := e.do(http.MethodGet, "/api/public/shares/"+headerToken+"/download", "", nil, map[string]string{"X-Share-Password": "header-pass"})
	if okHeader.code != http.StatusOK || string(okHeader.body) != "header" {
		t.Fatalf("header download=%d %q", okHeader.code, okHeader.body)
	}
	badHeader := e.do(http.MethodGet, "/api/public/shares/"+headerToken+"/download", "", nil, map[string]string{"X-Share-Password": "wrong"})
	if badHeader.code != http.StatusUnauthorized {
		t.Fatalf("bad header download=%d %s", badHeader.code, badHeader.body)
	}

	// 无密码直链 CORS + 缓存 + Range + inline
	directShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/secret/inside.txt", "expiresHours": nil})
	if shareTestBool(directShare, "hasPassword") {
		t.Fatalf("direct share should have no password")
	}
	directToken := shareTestStr(directShare, "token")
	direct := e.jsonReq(http.MethodGet, "/api/public/shares/"+directToken+"/download", "", nil)
	if direct.code != http.StatusOK || string(direct.body) != "inside secret" {
		t.Fatalf("direct=%d %q", direct.code, direct.body)
	}
	if direct.header.Get("Access-Control-Allow-Origin") != "*" ||
		direct.header.Get("Cross-Origin-Resource-Policy") != "cross-origin" ||
		!strings.Contains(direct.header.Get("Cache-Control"), "public") {
		t.Fatalf("direct headers=%v", direct.header)
	}
	ranged := e.do(http.MethodGet, "/api/public/shares/"+directToken+"/download", "", nil, map[string]string{"Range": "bytes=0-4"})
	if ranged.code != http.StatusPartialContent || string(ranged.body) != "insid" {
		t.Fatalf("range=%d %q", ranged.code, ranged.body)
	}
	versioned := e.jsonReq(http.MethodGet, "/api/public/shares/"+directToken+"/download?v=abc&inline=1", "", nil)
	if versioned.code != http.StatusOK || strings.Contains(versioned.header.Get("Cache-Control"), "immutable") ||
		!strings.Contains(versioned.header.Get("Cache-Control"), "max-age=60") ||
		!strings.HasPrefix(versioned.header.Get("Content-Disposition"), "inline") {
		t.Fatalf("versioned headers=%v", versioned.header)
	}
	var downloads int
	if err := e.db.SQL.QueryRow(`SELECT downloads FROM share WHERE token = ?`, directToken).Scan(&downloads); err != nil {
		t.Fatal(err)
	}
	if downloads < 2 {
		t.Fatalf("downloads count=%d", downloads)
	}
	fileInfo := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+directToken, "", nil), http.StatusOK)
	if entries, ok := fileInfo["entries"].([]any); !ok || len(entries) != 0 {
		t.Fatalf("file info=%+v", fileInfo)
	}

	if res := e.jsonReq(http.MethodPost, "/api/shares", e.adminCookie, map[string]any{"kind": "file", "target": "/"}); res.code != http.StatusBadRequest {
		t.Fatalf("root share=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/shares", e.adminCookie, map[string]any{"kind": "file", "target": "/missing-path"}); res.code != http.StatusNotFound {
		t.Fatalf("missing share=%d %s", res.code, res.body)
	}
}

func TestSharesSaveToSpaceValidationOwnershipAndIcons(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	note := e.createNote(e.adminCookie, map[string]any{"title": "分享笔记保存", "content": "保存后的正文", "tags": []string{"分享"}})
	noteID := shareTestStr(note, "id")
	noteShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID})
	noteToken := shareTestStr(noteShare, "token")
	unauth := e.jsonReq(http.MethodPost, "/api/public/shares/"+noteToken+"/save", "", nil)
	if unauth.code != http.StatusUnauthorized {
		t.Fatalf("unauth save=%d", unauth.code)
	}
	savedNote := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+noteToken+"/save", e.aliceCookie, nil), http.StatusOK)
	if shareTestStr(savedNote, "kind") != "note" {
		t.Fatalf("saved note=%+v", savedNote)
	}
	savedNoteID := shareTestStr(shareTestMap(savedNote, "note"), "id")
	if savedNoteID == "" {
		t.Fatalf("saved note missing id")
	}
	row, err := noteFindByID(context.Background(), e.db.SQL, e.aliceID, savedNoteID)
	if err != nil || row == nil {
		t.Fatalf("saved note not in alice space: %v %+v", err, row)
	}
	aliceNotebook := e.createNotebook(e.aliceCookie, map[string]any{"name": "保存目标分类"})
	adminNotebook := e.createNotebook(e.adminCookie, map[string]any{"name": "管理员分类"})
	withNotebook := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+noteToken+"/save", e.aliceCookie, map[string]any{
		"notebookId": shareTestStr(aliceNotebook, "id"),
	}), http.StatusOK)
	if got := shareTestStr(shareTestMap(withNotebook, "note"), "notebookId"); got != shareTestStr(aliceNotebook, "id") {
		t.Fatalf("saved note notebook=%q", got)
	}
	rejectedNote := e.jsonReq(http.MethodPost, "/api/public/shares/"+noteToken+"/save", e.aliceCookie, map[string]any{
		"notebookId": shareTestStr(adminNotebook, "id"),
	})
	if rejectedNote.code != http.StatusBadRequest {
		t.Fatalf("rejected note target=%d %s", rejectedNote.code, rejectedNote.body)
	}

	// 密码分享保存需要先解锁
	passwordShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID, "password": "save-pass"})
	passwordToken := shareTestStr(passwordShare, "token")
	if res := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/save", e.aliceCookie, nil); res.code != http.StatusUnauthorized {
		t.Fatalf("locked save=%d %s", res.code, res.body)
	}
	unlock := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/unlock", "", map[string]any{"password": "save-pass"})
	if unlock.code != http.StatusOK {
		t.Fatalf("save unlock=%d %s", unlock.code, unlock.body)
	}
	unlockCookie := shareTestFindCookie(unlock.cookies, "haven_share_"+passwordToken)
	if unlockCookie == nil {
		t.Fatalf("missing save unlock cookie")
	}
	both := shareTestJoinCookies(e.aliceCookie, shareTestCookieHeader(unlockCookie))
	if res := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/save", both, nil); res.code != http.StatusOK {
		t.Fatalf("unlocked save=%d %s", res.code, res.body)
	}

	// 书签分组与图标保留
	icon := e.uploadIcon()
	group := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "目标书签分享"})
	groupID := shareTestStr(group, "id")
	child := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "目标书签子分组", "parentId": groupID})
	childID := shareTestStr(child, "id")
	sourceBookmark := e.createBookmark(e.adminCookie, map[string]any{
		"title": "指定分组保存", "url": "https://target.example.com/", "groupId": childID, "icon": icon,
	})
	sourceBookmarkID := shareTestStr(sourceBookmark, "id")
	bookmarkShare := e.createShare(e.adminCookie, map[string]any{"kind": "bookmark_group", "target": groupID})
	bookmarkToken := shareTestStr(bookmarkShare, "token")
	aliceGroup := e.createBookmarkGroup(e.aliceCookie, map[string]any{"name": "保存目标分组"})
	aliceGroupID := shareTestStr(aliceGroup, "id")
	adminGroup := e.createBookmarkGroup(e.adminCookie, map[string]any{"name": "管理员分组"})
	adminGroupID := shareTestStr(adminGroup, "id")
	savedBookmark := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+bookmarkToken+"/save", e.aliceCookie, map[string]any{
		"bookmarkId": sourceBookmarkID, "groupId": aliceGroupID,
	}), http.StatusOK)
	bookmarkBody := shareTestMap(savedBookmark, "bookmark")
	if shareTestStr(savedBookmark, "kind") != "bookmark" || shareTestStr(bookmarkBody, "groupId") != aliceGroupID ||
		shareTestStr(bookmarkBody, "icon") != icon {
		t.Fatalf("saved bookmark=%+v", savedBookmark)
	}
	savedGroup := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+bookmarkToken+"/save", e.aliceCookie, map[string]any{
		"groupId": aliceGroupID,
	}), http.StatusOK)
	if shareTestStr(savedGroup, "kind") != "bookmarks" || shareTestNum(savedGroup, "bookmarks") != 1 ||
		shareTestStr(shareTestMap(savedGroup, "group"), "parentId") != aliceGroupID {
		t.Fatalf("saved group=%+v", savedGroup)
	}
	for _, body := range []map[string]any{
		{"bookmarkId": sourceBookmarkID, "groupId": adminGroupID},
		{"groupId": adminGroupID},
	} {
		if res := e.jsonReq(http.MethodPost, "/api/public/shares/"+bookmarkToken+"/save", e.aliceCookie, body); res.code != http.StatusBadRequest {
			t.Fatalf("rejected bookmark save=%d %s body=%v", res.code, res.body, body)
		}
	}
	var copiedIconCount int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM bookmark WHERE user_id = ? AND icon = ? AND deleted_at IS NULL`, e.aliceID, icon).Scan(&copiedIconCount); err != nil {
		t.Fatal(err)
	}
	if copiedIconCount < 2 {
		t.Fatalf("copied icon count=%d", copiedIconCount)
	}
	var copiedRefCount int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM library_ref WHERE owner_type = 'bookmark_icon' AND user_id = ?`, e.aliceID).Scan(&copiedRefCount); err != nil {
		t.Fatal(err)
	}
	if copiedRefCount < 2 {
		t.Fatalf("copied icon refs=%d", copiedRefCount)
	}

	// 文件与目录保存
	e.createDir(e.adminCookie, "/", "save-share")
	e.createFile(e.adminCookie, "/save-share", "saved.txt", "saved content")
	fileShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/save-share/saved.txt"})
	savedFile := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+shareTestStr(fileShare, "token")+"/save", e.aliceCookie, nil), http.StatusOK)
	if shareTestStr(savedFile, "kind") != "file" {
		t.Fatalf("saved file=%+v", savedFile)
	}
	if _, err := e.state.fileResolveExisting(context.Background(), e.aliceID, "/saved.txt"); err != nil {
		t.Fatalf("alice saved.txt missing: %v", err)
	}

	e.createDir(e.adminCookie, "/", "save-dir")
	e.createFile(e.adminCookie, "/save-dir", "inside.txt", "inside")
	dirShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/save-dir"})
	dirToken := shareTestStr(dirShare, "token")
	entrySave := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+dirToken+"/save", e.aliceCookie, map[string]any{
		"entryPath": "inside.txt",
	}), http.StatusOK)
	if shareTestStr(entrySave, "kind") != "file" {
		t.Fatalf("entry save=%+v", entrySave)
	}
	if _, err := e.state.fileResolveExisting(context.Background(), e.aliceID, "/inside.txt"); err != nil {
		t.Fatalf("alice inside.txt missing: %v", err)
	}
	dirSave := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+dirToken+"/save", e.aliceCookie, nil), http.StatusOK)
	if shareTestStr(dirSave, "kind") != "task" {
		t.Fatalf("dir save=%+v", dirSave)
	}
	taskID := shareTestStr(shareTestMap(dirSave, "task"), "id")
	if taskID == "" {
		t.Fatalf("missing dir save task id: %+v", dirSave)
	}
	status := ""
	for i := 0; i < 200; i++ {
		taskRes := e.expect(e.jsonReq(http.MethodGet, "/api/tasks/"+taskID, e.aliceCookie, nil), http.StatusOK)
		status = shareTestStr(taskRes, "status")
		if status == "done" || status == "error" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("dir save task status=%q", status)
	}
	if _, err := e.state.fileResolveExisting(context.Background(), e.aliceID, "/save-dir/inside.txt"); err != nil {
		t.Fatalf("alice saved dir missing: %v", err)
	}
}

func TestSharesPlaylistPublicPrivateTracksAndSave(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	publicPlaylist := e.insertMusicPlaylist(e.adminID, "可见性歌单", "public")
	publicShare := e.createShare(e.adminCookie, map[string]any{"kind": "playlist", "target": publicPlaylist})
	publicToken := shareTestStr(publicShare, "token")
	publicInfo := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+publicToken, "", nil), http.StatusOK)
	if shareTestStr(shareTestMap(publicInfo, "playlist"), "visibility") != "public" {
		t.Fatalf("public playlist info=%+v", publicInfo)
	}
	if tracks, ok := publicInfo["tracks"].([]any); !ok || len(tracks) != 0 {
		t.Fatalf("public playlist tracks=%+v", publicInfo["tracks"])
	}
	publicPlaylistInfo := shareTestMap(publicInfo, "playlist")
	if publicPlaylistInfo["favorite"] != false || shareTestNum(publicPlaylistInfo, "favoriteCount") != 0 {
		t.Fatalf("public playlist favorite initial=%+v", publicPlaylistInfo)
	}
	if _, err := e.db.SQL.Exec(
		"INSERT INTO music_playlist_favorite (user_id, playlist_id, created_at) VALUES (?, ?, ?)",
		e.aliceID, publicPlaylist, int64(1700000000000),
	); err != nil {
		t.Fatal(err)
	}
	publicInfoAlice := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+publicToken, e.aliceCookie, nil), http.StatusOK)
	publicPlaylistInfo = shareTestMap(publicInfoAlice, "playlist")
	if publicPlaylistInfo["favorite"] != true || shareTestNum(publicPlaylistInfo, "favoriteCount") != 1 {
		t.Fatalf("public playlist favorite after=%+v", publicPlaylistInfo)
	}

	audioHash := e.storeMusicBlob([]byte("fake-audio-content"), "audio/wav")
	coverBytes, _ := base64.StdEncoding.DecodeString(shareTestPNGBase64)
	coverHash := e.storeMusicBlob(coverBytes, "image/png")
	videoHash := e.storeMusicBlob([]byte("fake-video-content"), "video/webm")
	privatePlaylist := e.insertMusicPlaylist(e.adminID, "分享歌单", "private")
	privateTrack := e.insertMusicTrack(e.adminID, privatePlaylist, "私有歌曲", "private", audioHash, coverHash, videoHash, "[00:00.00] 歌词")
	defaultShare := e.createShare(e.adminCookie, map[string]any{"kind": "playlist", "target": privatePlaylist})
	defaultToken := shareTestStr(defaultShare, "token")
	defaultInfo := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+defaultToken, "", nil), http.StatusOK)
	if shareTestStr(shareTestMap(defaultInfo, "playlist"), "name") != "分享歌单" ||
		len(shareTestArr(defaultInfo, "tracks")) != 0 || shareTestNum(shareTestMap(defaultInfo, "playlist"), "trackCount") != 0 {
		t.Fatalf("default playlist info=%+v", defaultInfo)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+defaultToken+"/lyrics/"+privateTrack, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("private lyrics default=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+defaultToken+"/stream/"+privateTrack, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("private stream default=%d %s", res.code, res.body)
	}

	privateShare := e.createShare(e.adminCookie, map[string]any{"kind": "playlist", "target": privatePlaylist, "allowPrivateTracks": true})
	privateToken := shareTestStr(privateShare, "token")
	privateInfo := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken, "", nil), http.StatusOK)
	tracks := shareTestArr(privateInfo, "tracks")
	if len(tracks) != 1 {
		t.Fatalf("allow private info=%+v", privateInfo)
	}
	trackView := tracks[0].(map[string]any)
	if !shareTestBool(trackView, "hasLyrics") || !shareTestBool(trackView, "hasVideo") || shareTestStr(trackView, "coverUrl") == "" ||
		shareTestStr(trackView, "streamUrl") == "" || shareTestStr(trackView, "videoUrl") == "" {
		t.Fatalf("private track view=%+v", trackView)
	}
	lyrics := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken+"/lyrics/"+privateTrack, "", nil), http.StatusOK)
	if shareTestStr(lyrics, "lyrics") != "[00:00.00] 歌词" {
		t.Fatalf("lyrics=%+v", lyrics)
	}
	stream := e.do(http.MethodGet, "/api/public/shares/"+privateToken+"/stream/"+privateTrack, "", nil, map[string]string{"Range": "bytes=0-3"})
	if stream.code != http.StatusPartialContent || string(stream.body) != "fake" {
		t.Fatalf("stream=%d %q", stream.code, stream.body)
	}
	video := e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken+"/video/"+privateTrack, "", nil)
	if video.code != http.StatusOK || video.header.Get("Content-Type") != "video/webm" {
		t.Fatalf("video=%d headers=%v", video.code, video.header)
	}
	cover := e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken+"/cover/"+privateTrack, "", nil)
	if cover.code != http.StatusOK || cover.header.Get("Content-Type") != "image/png" {
		t.Fatalf("cover=%d headers=%v", cover.code, cover.header)
	}
	coverThumb := e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken+"/cover/"+privateTrack+"?size=320", "", nil)
	if coverThumb.code != http.StatusOK || !strings.HasPrefix(coverThumb.header.Get("Content-Type"), "image/") {
		t.Fatalf("cover thumb=%d headers=%v", coverThumb.code, coverThumb.header)
	}
	coverThumbCfg, err := png.DecodeConfig(bytes.NewReader(coverThumb.body))
	if err != nil || coverThumbCfg.Width != 320 || coverThumbCfg.Height != 320 {
		t.Fatalf("cover thumb dims=%+v err=%v", coverThumbCfg, err)
	}
	if badCoverThumb := e.jsonReq(http.MethodGet, "/api/public/shares/"+privateToken+"/cover/"+privateTrack+"?size=64", "", nil); badCoverThumb.code != http.StatusBadRequest {
		t.Fatalf("unsupported cover thumb=%d %s", badCoverThumb.code, badCoverThumb.body)
	}

	// 歌单密码保护
	passwordPlaylist := e.insertMusicPlaylist(e.adminID, "密码歌单", "private")
	passwordTrack := e.insertMusicTrack(e.adminID, passwordPlaylist, "密码歌曲", "private", audioHash, "", "", "密码歌词")
	passwordShare := e.createShare(e.adminCookie, map[string]any{
		"kind": "playlist", "target": passwordPlaylist, "allowPrivateTracks": true, "password": "pl-pass",
	})
	passwordToken := shareTestStr(passwordShare, "token")
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/lyrics/"+passwordTrack, "", nil); res.code != http.StatusUnauthorized {
		t.Fatalf("playlist locked lyrics=%d %s", res.code, res.body)
	}
	if res := e.do(http.MethodGet, "/api/public/shares/"+passwordToken+"/stream/"+passwordTrack, "", nil, map[string]string{"X-Share-Password": "bad"}); res.code != http.StatusUnauthorized {
		t.Fatalf("playlist bad header=%d %s", res.code, res.body)
	}
	if res := e.do(http.MethodGet, "/api/public/shares/"+passwordToken+"/lyrics/"+passwordTrack, "", nil, map[string]string{"X-Share-Password": "pl-pass"}); res.code != http.StatusOK {
		t.Fatalf("playlist good header=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/cover/"+passwordTrack, "", nil); res.code != http.StatusUnauthorized {
		t.Fatalf("locked playlist missing cover=%d %s", res.code, res.body)
	}
	unlock := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/unlock", "", map[string]any{"password": "pl-pass"})
	if unlock.code != http.StatusOK {
		t.Fatalf("playlist unlock=%d %s", unlock.code, unlock.body)
	}
	unlockCookie := shareTestFindCookie(unlock.cookies, "haven_share_"+passwordToken)
	if unlockCookie == nil {
		t.Fatalf("missing playlist unlock cookie")
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/lyrics/"+passwordTrack, shareTestCookieHeader(unlockCookie), nil); res.code != http.StatusOK {
		t.Fatalf("playlist unlocked lyrics=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/cover/"+passwordTrack, shareTestCookieHeader(unlockCookie), nil); res.code != http.StatusNotFound {
		t.Fatalf("unlocked password track missing cover=%d %s", res.code, res.body)
	}

	// 保存单曲到无效目标歌单失败时不先复制曲目
	allowShare := e.createShare(e.adminCookie, map[string]any{"kind": "playlist", "target": privatePlaylist, "allowPrivateTracks": true})
	allowToken := shareTestStr(allowShare, "token")
	beforeCount := e.countUserTracks(e.aliceID)
	failed := e.jsonReq(http.MethodPost, "/api/public/shares/"+allowToken+"/save", e.aliceCookie, map[string]any{
		"trackId": privateTrack, "playlistId": id.New(),
	})
	if failed.code != http.StatusNotFound {
		t.Fatalf("invalid target playlist=%d %s", failed.code, failed.body)
	}
	if after := e.countUserTracks(e.aliceID); after != beforeCount {
		t.Fatalf("track copied before invalid target validation: before=%d after=%d", beforeCount, after)
	}
	alicePlaylist := e.insertMusicPlaylist(e.aliceID, "爱丽丝歌单", "private")
	savedTrack := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+allowToken+"/save", e.aliceCookie, map[string]any{
		"trackId": privateTrack, "playlistId": alicePlaylist,
	}), http.StatusOK)
	if shareTestStr(savedTrack, "kind") != "track" || shareTestStr(shareTestMap(savedTrack, "track"), "id") == "" {
		t.Fatalf("saved track=%+v", savedTrack)
	}
	if e.countUserTracks(e.aliceID) != beforeCount+1 {
		t.Fatalf("expected one cloned track")
	}
	var visibility string
	if err := e.db.SQL.QueryRow(`SELECT visibility FROM music_track WHERE user_id = ? LIMIT 1`, e.aliceID).Scan(&visibility); err != nil {
		t.Fatal(err)
	}
	if visibility != "private" {
		t.Fatalf("cloned track visibility=%q", visibility)
	}
	var inPlaylist int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM music_playlist_item WHERE playlist_id = ?`, alicePlaylist).Scan(&inPlaylist); err != nil {
		t.Fatal(err)
	}
	if inPlaylist != 1 {
		t.Fatalf("target playlist items=%d", inPlaylist)
	}
	// 保存到已有目标歌单时，已在目标歌单里的歌曲不应重复占用容量上限
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Music.PlaylistTracks = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	savedAgain := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+allowToken+"/save", e.aliceCookie, map[string]any{
		"playlistId": alicePlaylist,
	}), http.StatusOK)
	if shareTestStr(savedAgain, "kind") != "playlist" {
		t.Fatalf("saved again=%+v", savedAgain)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Music.PlaylistTracks = 2000
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 保存整个歌单
	savedPlaylist := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+allowToken+"/save", e.aliceCookie, nil), http.StatusOK)
	if shareTestStr(savedPlaylist, "kind") != "playlist" {
		t.Fatalf("saved playlist=%+v", savedPlaylist)
	}
	playlistBody := shareTestMap(savedPlaylist, "playlist")
	if shareTestStr(playlistBody, "name") != "分享歌单（分享）" || shareTestStr(playlistBody, "visibility") != "private" {
		t.Fatalf("saved playlist body=%+v", playlistBody)
	}
}

func TestSharesListPaginationFilterMonthlyQuotaEditBatchLimits(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	base := e.expect(e.jsonReq(http.MethodGet, "/api/shares?page=1&pageSize=20", e.adminCookie, nil), http.StatusOK)
	if shareTestNum(base, "page") != 1 || shareTestNum(base, "pageSize") != 20 || shareTestNum(shareTestMap(base, "monthly"), "limit") != 100 {
		t.Fatalf("base list=%+v", base)
	}
	baseTotal := shareTestNum(base, "total")
	baseUsed := shareTestNum(shareTestMap(base, "monthly"), "used")

	note := e.createNote(e.adminCookie, map[string]any{"title": "分页笔记", "content": "分页测试"})
	noteID := shareTestStr(note, "id")
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		s := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID})
		ids = append(ids, shareTestStr(s, "id"))
	}
	first := e.expect(e.jsonReq(http.MethodGet, "/api/shares?page=1&pageSize=2", e.adminCookie, nil), http.StatusOK)
	if len(shareTestArr(first, "items")) != 2 || shareTestNum(first, "total") != baseTotal+3 ||
		shareTestNum(shareTestMap(first, "monthly"), "used") != baseUsed+3 {
		t.Fatalf("first list=%+v", first)
	}
	second := e.expect(e.jsonReq(http.MethodGet, "/api/shares?page=2&pageSize=2", e.adminCookie, nil), http.StatusOK)
	if shareTestNum(second, "page") != 2 || len(shareTestArr(second, "items")) != 1 {
		t.Fatalf("second list=%+v", second)
	}
	cursorFirst := e.expect(e.jsonReq(http.MethodGet, "/api/shares?limit=2", e.adminCookie, nil), http.StatusOK)
	next, _ := cursorFirst["nextCursor"].(string)
	if next == "" {
		t.Fatalf("expected nextCursor: %+v", cursorFirst)
	}
	cursorSecond := e.expect(e.jsonReq(http.MethodGet, "/api/shares?limit=2&cursor="+next, e.adminCookie, nil), http.StatusOK)
	seenIDs := map[string]bool{}
	for _, list := range []map[string]any{cursorFirst, cursorSecond} {
		for _, item := range shareTestArr(list, "items") {
			seenIDs[shareTestStr(item.(map[string]any), "id")] = true
		}
	}
	if len(seenIDs) < 3 {
		t.Fatalf("cursor items=%+v", seenIDs)
	}
	if bad := e.jsonReq(http.MethodGet, "/api/shares?cursor=broken", e.adminCookie, nil); bad.code != http.StatusBadRequest {
		t.Fatalf("broken list cursor=%d", bad.code)
	}

	// 筛选 kind/kinds
	filtered := e.expect(e.jsonReq(http.MethodGet, "/api/shares?kind=note&page=1&pageSize=100", e.adminCookie, nil), http.StatusOK)
	for _, item := range shareTestArr(filtered, "items") {
		if shareTestStr(item.(map[string]any), "kind") != "note" {
			t.Fatalf("kind filter leaked=%+v", item)
		}
	}
	folder := e.createNotebook(e.adminCookie, map[string]any{"name": "分享分类列表"})
	e.createShare(e.adminCookie, map[string]any{"kind": "notebook", "target": shareTestStr(folder, "id")})
	merged := e.expect(e.jsonReq(http.MethodGet, "/api/shares?kinds=note,notebook&page=1&pageSize=100", e.adminCookie, nil), http.StatusOK)
	for _, item := range shareTestArr(merged, "items") {
		kind := shareTestStr(item.(map[string]any), "kind")
		if kind != "note" && kind != "notebook" {
			t.Fatalf("merged kinds leaked=%+v", item)
		}
	}
	if bad := e.jsonReq(http.MethodGet, "/api/shares?kinds=note,unknown", e.adminCookie, nil); bad.code != http.StatusBadRequest {
		t.Fatalf("invalid kinds=%d %s", bad.code, bad.body)
	}
	e.createFile(e.adminCookie, "/", "list-file.txt", "x")
	e.createDir(e.adminCookie, "/", "list-dir")
	fileShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/list-file.txt"})
	dirShare := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/list-dir"})
	if shareTestStr(fileShare, "kind") != "file" || shareTestStr(dirShare, "kind") != "dir" {
		t.Fatalf("file kinds file=%+v dir=%+v", fileShare, dirShare)
	}
	filesList := e.expect(e.jsonReq(http.MethodGet, "/api/shares?kind=file&page=1&pageSize=100", e.adminCookie, nil), http.StatusOK)
	for _, item := range shareTestArr(filesList, "items") {
		kind := shareTestStr(item.(map[string]any), "kind")
		if kind != "file" && kind != "dir" {
			t.Fatalf("kind=file leaked=%+v", item)
		}
	}
	if res := e.jsonReq(http.MethodDelete, "/api/shares/batch", e.adminCookie, map[string]any{"ids": ids}); res.code != http.StatusOK {
		t.Fatalf("batch cleanup=%d %s", res.code, res.body)
	}

	// 编辑分享
	editShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID, "expiresHours": 24})
	editID := shareTestStr(editShare, "id")
	editToken := shareTestStr(editShare, "token")
	beforeExpires := shareTestNum(editShare, "expiresAt")
	updated := e.expect(e.jsonReq(http.MethodPatch, "/api/shares/"+editID, e.adminCookie, map[string]any{
		"expiresHours": 48, "password": "new-pass",
	}), http.StatusOK)
	if !shareTestBool(updated, "hasPassword") || shareTestNum(updated, "expiresAt") <= beforeExpires {
		t.Fatalf("updated=%+v", updated)
	}
	if wrong := e.jsonReq(http.MethodPost, "/api/public/shares/"+editToken+"/unlock", "", map[string]any{"password": "wrong-pass"}); wrong.code != http.StatusUnauthorized {
		t.Fatalf("edited share wrong password=%d", wrong.code)
	}
	if ok := e.jsonReq(http.MethodPost, "/api/public/shares/"+editToken+"/unlock", "", map[string]any{"password": "new-pass"}); ok.code != http.StatusOK {
		t.Fatalf("edited share new password=%d %s", ok.code, ok.body)
	}
	cleared := e.expect(e.jsonReq(http.MethodPatch, "/api/shares/"+editID, e.adminCookie, map[string]any{"password": "", "expiresHours": nil}), http.StatusOK)
	if shareTestBool(cleared, "hasPassword") || cleared["expiresAt"] != nil {
		t.Fatalf("cleared share=%+v", cleared)
	}
	if forbidden := e.jsonReq(http.MethodPatch, "/api/shares/"+editID, e.aliceCookie, map[string]any{"expiresHours": 1}); forbidden.code != http.StatusNotFound {
		t.Fatalf("alice edit admin share=%d", forbidden.code)
	}

	// 批量取消只删除自己的
	firstBatch := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID})
	secondBatch := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID})
	aliceNote := e.createNote(e.aliceCookie, map[string]any{"title": "别人的笔记", "content": "不能被删除"})
	aliceShare := e.createShare(e.aliceCookie, map[string]any{"kind": "note", "target": shareTestStr(aliceNote, "id")})
	batchRes := e.expect(e.jsonReq(http.MethodDelete, "/api/shares/batch", e.adminCookie, map[string]any{"ids": []string{
		shareTestStr(firstBatch, "id"), shareTestStr(secondBatch, "id"), shareTestStr(aliceShare, "id"),
	}}), http.StatusOK)
	if shareTestNum(batchRes, "revoked") != 2 {
		t.Fatalf("batch revoked=%+v", batchRes)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+shareTestStr(firstBatch, "token"), "", nil); res.code != http.StatusNotFound {
		t.Fatalf("revoked batch token=%d", res.code)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+shareTestStr(aliceShare, "token"), "", nil); res.code != http.StatusOK {
		t.Fatalf("alice token should remain=%d", res.code)
	}

	// 月度上限与撤销不释放配额
	bob, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "share_bob", DisplayName: "Bob", PasswordHash: "x", Role: "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	bobCookie := e.cookieFor(bob.ID)
	bobNote := e.createNote(bobCookie, map[string]any{"title": "配额笔记", "content": "x"})
	bobNoteID := shareTestStr(bobNote, "id")
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Shares.MonthlyLimit = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	quotaFirst := e.createShare(bobCookie, map[string]any{"kind": "note", "target": bobNoteID})
	rejected := e.jsonReq(http.MethodPost, "/api/shares", bobCookie, map[string]any{"kind": "note", "target": bobNoteID})
	if rejected.code != http.StatusBadRequest || !strings.Contains(string(rejected.body), "本月最多创建") {
		t.Fatalf("quota rejected=%d %s", rejected.code, rejected.body)
	}
	if res := e.jsonReq(http.MethodDelete, "/api/shares/"+shareTestStr(quotaFirst, "id"), bobCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("quota revoke=%d", res.code)
	}
	rejectedAgain := e.jsonReq(http.MethodPost, "/api/shares", bobCookie, map[string]any{"kind": "note", "target": bobNoteID})
	if rejectedAgain.code != http.StatusBadRequest || !strings.Contains(string(rejectedAgain.body), "本月最多创建") {
		t.Fatalf("quota revoke should keep quota=%d %s", rejectedAgain.code, rejectedAgain.body)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Shares.MonthlyLimit = 0; return nil }); err != nil {
		t.Fatal(err)
	}
	unlimited := e.createShare(bobCookie, map[string]any{"kind": "note", "target": bobNoteID})
	if res := e.jsonReq(http.MethodDelete, "/api/shares/"+shareTestStr(unlimited, "id"), bobCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("unlimited revoke=%d", res.code)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Shares.MonthlyLimit = 100; return nil }); err != nil {
		t.Fatal(err)
	}

	// 有效期上限配置
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Limits.Shares.MaxExpireDays = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodPost, "/api/shares", e.adminCookie, map[string]any{"kind": "note", "target": noteID, "expiresHours": 48}); res.code != http.StatusBadRequest {
		t.Fatalf("max expire reject=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPost, "/api/shares", e.adminCookie, map[string]any{"kind": "note", "target": noteID, "password": "abc"}); res.code != http.StatusBadRequest {
		t.Fatalf("short password reject=%d %s", res.code, res.body)
	}
	okExpire := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID, "expiresHours": 24})
	limits := e.expect(e.jsonReq(http.MethodGet, "/api/shares/limits", e.adminCookie, nil), http.StatusOK)
	if shareTestNum(limits, "maxExpireDays") != 1 {
		t.Fatalf("limits=%+v", limits)
	}
	e.jsonReq(http.MethodDelete, "/api/shares/"+shareTestStr(okExpire, "id"), e.adminCookie, nil)
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Limits.Shares.MaxExpireDays = 400; return nil }); err != nil {
		t.Fatal(err)
	}
	longShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID, "expiresHours": 400 * 24})
	if res := e.jsonReq(http.MethodDelete, "/api/shares/"+shareTestStr(longShare, "id"), e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("long expire delete=%d", res.code)
	}
	if _, err := e.store.Update(func(cfg *config.FileConfig) error { cfg.Limits.Shares.MaxExpireDays = 365; return nil }); err != nil {
		t.Fatal(err)
	}

	// 停用用户
	dave, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "share_dave", DisplayName: "Dave", PasswordHash: "x", Role: "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	daveCookie := e.cookieFor(dave.ID)
	daveNote := e.createNote(daveCookie, map[string]any{"title": "停用分享笔记", "content": "停用测试"})
	daveShare := e.createShare(daveCookie, map[string]any{"kind": "note", "target": shareTestStr(daveNote, "id")})
	daveToken := shareTestStr(daveShare, "token")
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+daveToken, "", nil); res.code != http.StatusOK {
		t.Fatalf("dave active share=%d", res.code)
	}
	if _, err := e.db.Users.SetStatus(context.Background(), dave.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+daveToken, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("dave disabled share=%d", res.code)
	}
	if _, err := e.db.Users.SetStatus(context.Background(), dave.ID, "active"); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+daveToken, "", nil); res.code != http.StatusOK {
		t.Fatalf("dave re-enabled share=%d", res.code)
	}

	// 过期分享
	expiredShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": noteID})
	expiredID := shareTestStr(expiredShare, "id")
	expiredToken := shareTestStr(expiredShare, "token")
	if _, err := e.db.SQL.Exec(`UPDATE share SET expires_at = ? WHERE id = ?`, timeutil.NowMs()-1000, expiredID); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+expiredToken, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("expired share=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodPatch, "/api/shares/"+expiredID, e.adminCookie, map[string]any{"password": "still-expired"}); res.code != http.StatusBadRequest {
		t.Fatalf("edit expired share without new expiry=%d %s", res.code, res.body)
	}
	revived := e.expect(e.jsonReq(http.MethodPatch, "/api/shares/"+expiredID, e.adminCookie, map[string]any{"expiresHours": 24}), http.StatusOK)
	revivedToken := shareTestStr(revived, "token")
	if revivedToken == "" || revivedToken == expiredToken {
		t.Fatalf("revived share should rotate token: old=%q new=%q", expiredToken, revivedToken)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+expiredToken, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("old token after revive=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+revivedToken, "", nil); res.code != http.StatusOK {
		t.Fatalf("new token after revive=%d %s", res.code, res.body)
	}

	// 删除父笔记 / 分类 / 书签分组自动撤销
	parentNote := e.createNote(e.adminCookie, map[string]any{"title": "分享父笔记", "content": "父"})
	childNote := e.createNote(e.adminCookie, map[string]any{"title": "分享子笔记", "content": "子", "parentNoteId": shareTestStr(parentNote, "id")})
	childShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": shareTestStr(childNote, "id")})
	if res := e.jsonReq(http.MethodDelete, "/api/notes/"+shareTestStr(parentNote, "id"), e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete parent note=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+shareTestStr(childShare, "token"), "", nil); res.code != http.StatusNotFound {
		t.Fatalf("child note share after delete=%d", res.code)
	}
	folderDelete := e.createNotebook(e.adminCookie, map[string]any{"name": "分享分类删除"})
	folderNote := e.createNote(e.adminCookie, map[string]any{"title": "分类内笔记", "content": "内容", "notebookId": shareTestStr(folderDelete, "id")})
	folderNoteShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": shareTestStr(folderNote, "id")})
	folderShare := e.createShare(e.adminCookie, map[string]any{"kind": "notebook", "target": shareTestStr(folderDelete, "id")})
	if res := e.jsonReq(http.MethodDelete, "/api/notebooks/"+shareTestStr(folderDelete, "id"), e.adminCookie, nil); res.code != http.StatusNoContent {
		t.Fatalf("delete folder=%d %s", res.code, res.body)
	}
	for _, tok := range []string{shareTestStr(folderNoteShare, "token"), shareTestStr(folderShare, "token")} {
		if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+tok, "", nil); res.code != http.StatusNotFound {
			t.Fatalf("share after folder delete=%d", res.code)
		}
	}
}

func TestSharesPublicNotebookLimiterAndValidation(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	root := e.createNotebook(e.adminCookie, map[string]any{"name": "根分类"})
	rootID := shareTestStr(root, "id")
	child := e.createNotebook(e.adminCookie, map[string]any{"name": "子分类", "parentId": rootID})
	childID := shareTestStr(child, "id")
	outside := e.createNotebook(e.adminCookie, map[string]any{"name": "外部分类"})
	outsideID := shareTestStr(outside, "id")
	rootNote := e.createNote(e.adminCookie, map[string]any{"title": "根笔记", "content": "根正文", "notebookId": rootID, "tags": []string{"甲"}})
	childNote := e.createNote(e.adminCookie, map[string]any{"title": "子笔记", "content": "子正文", "notebookId": childID})
	childOfNote := e.createNote(e.adminCookie, map[string]any{"title": "子笔记的子笔记", "content": "孙正文", "parentNoteId": shareTestStr(childNote, "id")})
	outsideNote := e.createNote(e.adminCookie, map[string]any{"title": "外部笔记", "content": "外部正文", "notebookId": outsideID})

	share := e.createShare(e.adminCookie, map[string]any{"kind": "notebook", "target": rootID})
	token := shareTestStr(share, "token")
	info := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token, "", nil), http.StatusOK)
	if shareTestStr(shareTestMap(info, "notebook"), "name") != "根分类" {
		t.Fatalf("notebook info=%+v", info)
	}
	children := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/children", "", nil), http.StatusOK)
	if len(shareTestArr(children, "folders")) != 1 || len(shareTestArr(children, "notes")) != 1 {
		t.Fatalf("root children=%+v", children)
	}
	childChildren := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/children?folderId="+childID, "", nil), http.StatusOK)
	if len(shareTestArr(childChildren, "notes")) != 1 {
		t.Fatalf("child children=%+v", childChildren)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/children?folderId="+outsideID, "", nil); res.code != http.StatusNotFound {
		t.Fatalf("outside folder children=%d %s", res.code, res.body)
	}
	noteChildren := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/children?folderId="+shareTestStr(childNote, "id"), "", nil), http.StatusOK)
	if len(shareTestArr(noteChildren, "notes")) != 1 || shareTestStr(shareTestArr(noteChildren, "notes")[0].(map[string]any), "id") != shareTestStr(childOfNote, "id") {
		t.Fatalf("note children=%+v", noteChildren)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/children?folderId="+shareTestStr(outsideNote, "id"), "", nil); res.code != http.StatusNotFound {
		t.Fatalf("outside note children=%d %s", res.code, res.body)
	}
	noteDetail := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/notes/"+shareTestStr(rootNote, "id"), "", nil), http.StatusOK)
	noteBody := shareTestMap(noteDetail, "note")
	if shareTestStr(noteBody, "content") != "根正文" || len(shareTestArr(noteBody, "tags")) != 1 {
		t.Fatalf("notebook note=%+v", noteBody)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/notebook/notes/"+shareTestStr(outsideNote, "id"), "", nil); res.code != http.StatusNotFound {
		t.Fatalf("outside note detail=%d %s", res.code, res.body)
	}

	passwordShare := e.createShare(e.adminCookie, map[string]any{"kind": "notebook", "target": rootID, "password": "nb-pass"})
	passwordToken := shareTestStr(passwordShare, "token")
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/notebook/notes/"+shareTestStr(rootNote, "id"), "", nil); res.code != http.StatusUnauthorized {
		t.Fatalf("locked notebook note=%d %s", res.code, res.body)
	}
	if res := e.do(http.MethodGet, "/api/public/shares/"+passwordToken+"/notebook/notes/"+shareTestStr(rootNote, "id"), "", nil, map[string]string{"X-Share-Password": "bad"}); res.code != http.StatusUnauthorized {
		t.Fatalf("bad header notebook note=%d", res.code)
	}
	if res := e.do(http.MethodGet, "/api/public/shares/"+passwordToken+"/notebook/notes/"+shareTestStr(rootNote, "id"), "", nil, map[string]string{"X-Share-Password": "nb-pass"}); res.code != http.StatusOK {
		t.Fatalf("good header notebook note=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/notebook/children", "", nil); res.code != http.StatusUnauthorized {
		t.Fatalf("locked notebook children=%d", res.code)
	}
	unlock := e.jsonReq(http.MethodPost, "/api/public/shares/"+passwordToken+"/unlock", "", map[string]any{"password": "nb-pass"})
	if unlock.code != http.StatusOK {
		t.Fatalf("notebook unlock=%d %s", unlock.code, unlock.body)
	}
	cookie := shareTestFindCookie(unlock.cookies, "haven_share_"+passwordToken)
	if cookie == nil {
		t.Fatalf("missing notebook unlock cookie")
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+passwordToken+"/notebook/children", shareTestCookieHeader(cookie), nil); res.code != http.StatusOK {
		t.Fatalf("unlocked notebook children=%d %s", res.code, res.body)
	}

	// token 校验
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/bad", "", nil); res.code != http.StatusBadRequest {
		t.Fatalf("bad token=%d %s", res.code, res.body)
	}
	if res := e.jsonReq(http.MethodGet, "/api/public/shares/"+id.RandomToken(18), "", nil); res.code != http.StatusNotFound {
		t.Fatalf("unknown token=%d %s", res.code, res.body)
	}

	// 解锁限流与 draft-8 响应头
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.RateLimits.ShareUnlockPerMinute = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	limitShare := e.createShare(e.adminCookie, map[string]any{"kind": "note", "target": shareTestStr(rootNote, "id"), "password": "limit-pass"})
	limitToken := shareTestStr(limitShare, "token")
	for i := 0; i < 4; i++ {
		res := e.jsonReq(http.MethodGet, "/api/public/shares/"+limitToken, "", nil)
		if res.code != http.StatusUnauthorized {
			t.Fatalf("GET without header should skip limiter: %d %s", res.code, res.body)
		}
		if res.header.Get("RateLimit") != "" {
			t.Fatalf("skipped request should not have RateLimit header: %v", res.header)
		}
	}
	wrong1 := e.jsonReq(http.MethodPost, "/api/public/shares/"+limitToken+"/unlock", "", map[string]any{"password": "wrong"})
	if wrong1.code != http.StatusUnauthorized {
		t.Fatalf("wrong1=%d", wrong1.code)
	}
	if !strings.Contains(wrong1.header.Get("RateLimit"), `"2-in-1min"`) || !strings.Contains(wrong1.header.Get("RateLimit-Policy"), `"2-in-1min"`) {
		t.Fatalf("draft8 headers=%v", wrong1.header)
	}
	ok := e.jsonReq(http.MethodPost, "/api/public/shares/"+limitToken+"/unlock", "", map[string]any{"password": "limit-pass"})
	if ok.code != http.StatusOK {
		t.Fatalf("limiter success=%d %s", ok.code, ok.body)
	}
	wrong2 := e.jsonReq(http.MethodPost, "/api/public/shares/"+limitToken+"/unlock", "", map[string]any{"password": "wrong"})
	if wrong2.code != http.StatusUnauthorized {
		t.Fatalf("wrong2=%d %s", wrong2.code, wrong2.body)
	}
	wrong3 := e.jsonReq(http.MethodPost, "/api/public/shares/"+limitToken+"/unlock", "", map[string]any{"password": "wrong"})
	if wrong3.code != http.StatusTooManyRequests || e.problemCode(wrong3) != "RATE_LIMITED" || wrong3.header.Get("Retry-After") == "" {
		t.Fatalf("wrong3=%d %s headers=%v", wrong3.code, wrong3.body, wrong3.header)
	}
}

func TestSharesDirectoryHiddenSubpathsAccessible(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	e.createDir(e.adminCookie, "/", "hidden-share")
	e.createFile(e.adminCookie, "/hidden-share", "visible.txt", "visible")
	e.createFile(e.adminCookie, "/hidden-share", ".secret", "top-secret")
	e.createFile(e.adminCookie, "/hidden-share", ".env", "DB_PASSWORD=1")
	e.createDir(e.adminCookie, "/hidden-share", ".git")
	e.createFile(e.adminCookie, "/hidden-share/.git", "config", "[core]")

	share := e.createShare(e.adminCookie, map[string]any{"kind": "file", "target": "/hidden-share"})
	if shareTestStr(share, "kind") != "dir" {
		t.Fatalf("expected dir share: %+v", share)
	}
	token := shareTestStr(share, "token")

	defaultRoot := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token, "", nil), http.StatusOK)
	if len(shareTestArr(defaultRoot, "entries")) != 1 {
		t.Fatalf("default root should hide dotfiles: %+v", defaultRoot)
	}
	shownRoot := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"?showHidden=1", "", nil), http.StatusOK)
	shownNames := map[string]bool{}
	for _, item := range shareTestArr(shownRoot, "entries") {
		shownNames[shareTestStr(item.(map[string]any), "name")] = true
	}
	for _, name := range []string{".secret", ".env", ".git", "visible.txt"} {
		if !shownNames[name] {
			t.Fatalf("showHidden root missing %q: %+v", name, shownRoot)
		}
	}

	// 用户选择分享整个目录时，隐藏文件/目录同样属于分享内容，可正常浏览和下载
	hiddenDir := e.expect(e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"?path=.git", "", nil), http.StatusOK)
	if len(shareTestArr(hiddenDir, "entries")) != 1 {
		t.Fatalf("hidden dir entries=%+v", hiddenDir)
	}
	for _, tc := range []struct{ path, content string }{
		{".secret", "top-secret"},
		{".env", "DB_PASSWORD=1"},
		{".git/config", "[core]"},
		{"visible.txt", "visible"},
	} {
		res := e.jsonReq(http.MethodGet, "/api/public/shares/"+token+"/download?path="+tc.path, "", nil)
		if res.code != http.StatusOK || string(res.body) != tc.content {
			t.Fatalf("download %q = %d %s", tc.path, res.code, res.body)
		}
	}
	saved := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/save", e.aliceCookie, map[string]any{"entryPath": ".secret"}), http.StatusOK)
	if shareTestStr(saved, "kind") != "file" {
		t.Fatalf("hidden entry save=%+v", saved)
	}

	saveRes := e.expect(e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/save", e.aliceCookie, nil), http.StatusOK)
	taskID := shareTestStr(shareTestMap(saveRes, "task"), "id")
	if taskID == "" {
		t.Fatalf("missing dir save task: %+v", saveRes)
	}
	status := ""
	for i := 0; i < 300; i++ {
		taskRes := e.expect(e.jsonReq(http.MethodGet, "/api/tasks/"+taskID, e.aliceCookie, nil), http.StatusOK)
		status = shareTestStr(taskRes, "status")
		if status == "done" || status == "error" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("dir save status=%q", status)
	}
	for _, p := range []string{"/hidden-share/visible.txt", "/hidden-share/.secret", "/hidden-share/.env", "/hidden-share/.git/config"} {
		if _, err := e.state.fileResolveExisting(context.Background(), e.aliceID, p); err != nil {
			t.Fatalf("saved path %q missing: %v", p, err)
		}
	}
}

func TestSharesUnlockCookieInvalidatedBySecretKeyRotation(t *testing.T) {
	e := shareTestNewEnv(t, nil)
	note := e.createNote(e.adminCookie, map[string]any{"title": "rotation", "content": "body", "tags": []string{}})
	share := e.createShare(e.adminCookie, map[string]any{
		"kind": "note", "target": shareTestStr(note, "id"), "password": "open-sesame",
	})
	token := shareTestStr(share, "token")
	unlocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/unlock", "", map[string]any{"password": "open-sesame"})
	if unlocked.code != http.StatusOK {
		t.Fatalf("unlock=%d %s", unlocked.code, unlocked.body)
	}
	cookie := shareTestFindCookie(unlocked.cookies, "haven_share_"+token)
	if cookie == nil {
		t.Fatalf("missing unlock cookie")
	}
	rotated, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.SecretKeys = config.SecretKeysConfig{
			Current: "rotated",
			Keys:    map[string]string{"rotated": strings.Repeat("r", 43)},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rotated.SecretKeys.Current != "rotated" {
		t.Fatalf("secret key did not rotate")
	}
	again := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, shareTestCookieHeader(cookie), nil)
	if again.code != http.StatusUnauthorized {
		t.Fatalf("old unlock cookie should be rejected after rotation: %d %s", again.code, again.body)
	}
	relocked := e.jsonReq(http.MethodPost, "/api/public/shares/"+token+"/unlock", "", map[string]any{"password": "open-sesame"})
	if relocked.code != http.StatusOK {
		t.Fatalf("re-unlock=%d %s", relocked.code, relocked.body)
	}
	newCookie := shareTestFindCookie(relocked.cookies, "haven_share_"+token)
	if newCookie == nil {
		t.Fatalf("missing new unlock cookie")
	}
	reopened := e.jsonReq(http.MethodGet, "/api/public/shares/"+token, shareTestCookieHeader(newCookie), nil)
	if reopened.code != http.StatusOK {
		t.Fatalf("new unlock cookie rejected: %d %s", reopened.code, reopened.body)
	}
}
