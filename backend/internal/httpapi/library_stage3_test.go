package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

var libTestPNG = func() []byte {
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		panic(err)
	}
	return data
}()

type libTestEnv struct {
	t            *testing.T
	dir          string
	paths        config.Paths
	store        *config.Store
	db           *db.DB
	state        *serverState
	engine       *gin.Engine
	admin        *db.UserRow
	member       *db.UserRow
	adminCookie  string
	memberCookie string
}

func libTestNewEnv(t *testing.T) *libTestEnv {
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
	admin, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "lib_admin", DisplayName: "Lib Admin", PasswordHash: "x", Role: "admin", IsSuperadmin: true,
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	member, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: "lib_member", DisplayName: "Lib Member", PasswordHash: "x", Role: "member",
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	state := newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
	})
	state.lib = &library.Service{DB: database, Paths: paths, Config: store}
	adminSess, err := state.session.create(context.Background(), admin.ID, sessionMeta{})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	memberSess, err := state.session.create(context.Background(), member.ID, sessionMeta{})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
	)
	api := engine.Group("/api")
	state.registerLibraryRoutes(api)
	state.registerTaskRoutes(api)
	e := &libTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database, state: state, engine: engine,
		admin: admin, member: member,
		adminCookie: "sid=" + adminSess.Token, memberCookie: "sid=" + memberSess.Token,
	}
	t.Cleanup(func() {
		state.shutdownTasks(1000)
		if m := state.taskManager(); m != nil {
			m.resetMemory()
		}
		_ = database.Close()
	})
	return e
}

type libTestResp struct {
	code int
	body []byte
}

func (r *libTestResp) json(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.body)
	}
}

func (r *libTestResp) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	r.json(t, &p)
	return p
}

func (e *libTestEnv) request(method, path, cookie string, body any) *libTestResp {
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
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return &libTestResp{code: res.StatusCode, body: data}
}

func (e *libTestEnv) doInstant(cookie string, content []byte, mime, purpose string, meta any) *libTestResp {
	e.t.Helper()
	ctx := context.Background()
	stored, err := e.state.lib.StoreBuffer(ctx, content, mime)
	if err != nil {
		e.t.Fatal(err)
	}
	probe := e.request(http.MethodPost, "/api/library/probe", cookie, map[string]any{
		"size": stored.Size, "quickHash": stored.QuickHash,
	})
	if probe.code != 200 {
		e.t.Fatalf("probe failed: %d %s", probe.code, probe.body)
	}
	var probeBody struct {
		Match     bool `json:"match"`
		Challenge struct {
			ID        string `json:"id"`
			Nonce     string `json:"nonce"`
			BlockSize int64  `json:"blockSize"`
			Indices   []int  `json:"indices"`
		} `json:"challenge"`
	}
	probe.json(e.t, &probeBody)
	if !probeBody.Match || probeBody.Challenge.ID == "" {
		e.t.Fatalf("probe did not match: %s", probe.body)
	}
	responses := make([]map[string]any, 0, len(probeBody.Challenge.Indices))
	for _, idx := range probeBody.Challenge.Indices {
		hash, err := library.BlockChallengeHash(e.paths.BlobPath(stored.Hash), idx, probeBody.Challenge.BlockSize, probeBody.Challenge.Nonce)
		if err != nil {
			e.t.Fatal(err)
		}
		responses = append(responses, map[string]any{"index": idx, "hash": hash})
	}
	verify := e.request(http.MethodPost, "/api/library/challenge/verify", cookie, map[string]any{
		"challengeId": probeBody.Challenge.ID, "responses": responses,
	})
	if verify.code != 200 {
		e.t.Fatalf("verify failed: %d %s", verify.code, verify.body)
	}
	var verifyBody struct {
		Passed bool `json:"passed"`
	}
	verify.json(e.t, &verifyBody)
	if !verifyBody.Passed {
		e.t.Fatalf("verify did not pass: %s", verify.body)
	}
	payload := map[string]any{
		"challengeId": probeBody.Challenge.ID, "fullHash": stored.Hash, "purpose": purpose,
	}
	if meta != nil {
		payload["meta"] = meta
	}
	return e.request(http.MethodPost, "/api/library/instant-upload", cookie, payload)
}

func (e *libTestEnv) waitTask(cookie, taskID string) map[string]any {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res := e.request(http.MethodGet, "/api/tasks/"+taskID, cookie, nil)
		if res.code != 200 {
			e.t.Fatalf("task get failed: %d %s", res.code, res.body)
		}
		var body map[string]any
		res.json(e.t, &body)
		status, _ := body["status"].(string)
		if status != "queued" && status != "running" {
			return body
		}
		time.Sleep(15 * time.Millisecond)
	}
	e.t.Fatal("task timeout")
	return nil
}

func TestLibHTTPAuthProbeChallengeVerify(t *testing.T) {
	e := libTestNewEnv(t)

	unauth := e.request(http.MethodPost, "/api/library/probe", "", map[string]any{"size": 1, "quickHash": strings.Repeat("a", 64)})
	if unauth.code != 401 {
		t.Fatalf("unauth probe=%d %s", unauth.code, unauth.body)
	}

	content := []byte(strings.Repeat("haven library content ", 100))
	stored, err := e.state.lib.StoreBuffer(context.Background(), content, "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	badSize := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": 0, "quickHash": stored.QuickHash,
	})
	if badSize.code != 400 || !strings.Contains(badSize.problem(t).Detail, "size：数值过小：期望 number >0") {
		t.Fatalf("bad size=%d %s", badSize.code, badSize.body)
	}
	badHash := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": stored.Size, "quickHash": "bad",
	})
	if badHash.code != 400 || !strings.Contains(badHash.problem(t).Detail, "quickHash：文件校验信息不正确") {
		t.Fatalf("bad quick hash=%d %s", badHash.code, badHash.body)
	}
	noMatch := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": 12345, "quickHash": strings.Repeat("b", 64),
	})
	if noMatch.code != 200 {
		t.Fatalf("no match probe=%d %s", noMatch.code, noMatch.body)
	}
	var noMatchBody map[string]any
	noMatch.json(t, &noMatchBody)
	if noMatchBody["match"] != false {
		t.Fatalf("no match body=%s", noMatch.body)
	}

	probe := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": stored.Size, "quickHash": stored.QuickHash,
	})
	if probe.code != 200 {
		t.Fatalf("probe=%d %s", probe.code, probe.body)
	}
	var probeBody struct {
		Match     bool `json:"match"`
		Challenge struct {
			ID        string `json:"id"`
			Nonce     string `json:"nonce"`
			BlockSize int64  `json:"blockSize"`
			Indices   []int  `json:"indices"`
		} `json:"challenge"`
	}
	probe.json(t, &probeBody)
	if !probeBody.Match || len(probeBody.Challenge.Indices) != 1 || probeBody.Challenge.BlockSize != 1024*1024 {
		t.Fatalf("probe body=%s", probe.body)
	}

	badVerify := e.request(http.MethodPost, "/api/library/challenge/verify", e.adminCookie, map[string]any{
		"challengeId": "bad", "responses": []any{},
	})
	if badVerify.code != 400 || !strings.Contains(badVerify.problem(t).Detail, "challengeId") {
		t.Fatalf("bad verify input=%d %s", badVerify.code, badVerify.body)
	}

	responses := make([]map[string]any, 0, len(probeBody.Challenge.Indices))
	for _, idx := range probeBody.Challenge.Indices {
		hash, err := library.BlockChallengeHash(e.paths.BlobPath(stored.Hash), idx, probeBody.Challenge.BlockSize, probeBody.Challenge.Nonce)
		if err != nil {
			t.Fatal(err)
		}
		responses = append(responses, map[string]any{"index": idx, "hash": hash})
	}
	verify := e.request(http.MethodPost, "/api/library/challenge/verify", e.adminCookie, map[string]any{
		"challengeId": probeBody.Challenge.ID, "responses": responses,
	})
	if verify.code != 200 {
		t.Fatalf("verify=%d %s", verify.code, verify.body)
	}
	var verifyBody map[string]any
	verify.json(t, &verifyBody)
	if verifyBody["passed"] != true {
		t.Fatalf("verify body=%s", verify.body)
	}

	// 物理文件缺失时探测返回 match=false 而不是 500
	missStored, err := e.state.lib.StoreBuffer(context.Background(), []byte("missing-physical-file"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.paths.BlobPath(missStored.Hash)); err != nil {
		t.Fatal(err)
	}
	missProbe := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": missStored.Size, "quickHash": missStored.QuickHash,
	})
	if missProbe.code != 200 {
		t.Fatalf("missing probe=%d %s", missProbe.code, missProbe.body)
	}
	var missBody map[string]any
	missProbe.json(t, &missBody)
	if missBody["match"] != false {
		t.Fatalf("missing probe body=%s", missProbe.body)
	}
}

func TestLibHTTPInstantTargets(t *testing.T) {
	e := libTestNewEnv(t)

	// 书签图标
	iconResp := e.doInstant(e.adminCookie, libTestPNG, "image/png", "bookmark-icon", map[string]any{})
	if iconResp.code != 200 {
		t.Fatalf("bookmark icon=%d %s", iconResp.code, iconResp.body)
	}
	var iconBody struct {
		Matched bool `json:"matched"`
		Result  struct {
			File string `json:"file"`
		} `json:"result"`
	}
	iconResp.json(t, &iconBody)
	if !iconBody.Matched || !library.IsBlobHash(iconBody.Result.File) {
		t.Fatalf("icon body=%s", iconResp.body)
	}
	if !e.state.lib.HasBookmarkIconPreview(context.Background(), e.admin.ID, iconBody.Result.File) {
		t.Fatal("bookmark icon preview ref should be claimed")
	}
	badIcon := e.doInstant(e.adminCookie, []byte("not an image"), "text/plain", "bookmark-icon", map[string]any{})
	if badIcon.code != 400 || badIcon.problem(t).Detail != "图标必须是图片" {
		t.Fatalf("bad icon=%d %s", badIcon.code, badIcon.body)
	}
	bigIcon := e.doInstant(e.adminCookie, bytes.Repeat([]byte("x"), 512*1024+1), "image/png", "bookmark-icon", map[string]any{})
	if bigIcon.code != 400 || bigIcon.problem(t).Detail != "图标不能超过 512KB" {
		t.Fatalf("big icon=%d %s", bigIcon.code, bigIcon.body)
	}

	// 头像
	avatarResp := e.doInstant(e.adminCookie, libTestPNG, "image/png", "avatar", map[string]any{})
	if avatarResp.code != 200 {
		t.Fatalf("avatar=%d %s", avatarResp.code, avatarResp.body)
	}
	var avatarBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	avatarResp.json(t, &avatarBody)
	if !avatarBody.Matched || avatarBody.Result["avatar"] == "" || avatarBody.Result["avatar"] == nil {
		t.Fatalf("avatar body=%s", avatarResp.body)
	}
	userRow, err := e.db.Users.FindByID(context.Background(), e.admin.ID)
	if err != nil || userRow == nil || !library.IsBlobHash(userRow.Avatar) {
		t.Fatalf("user avatar not updated: %+v err=%v", userRow, err)
	}

	// 文件管理器：普通复制与 rename 冲突
	fileContent := []byte("instant file payload")
	fileResp := e.doInstant(e.adminCookie, fileContent, "text/plain", "file", map[string]any{
		"path": "/", "name": "instant-file.txt", "conflict": "rename",
	})
	if fileResp.code != 200 {
		t.Fatalf("file instant=%d %s", fileResp.code, fileResp.body)
	}
	var fileBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	fileResp.json(t, &fileBody)
	if !fileBody.Matched || fileBody.Result["name"] != "instant-file.txt" || fileBody.Result["size"].(float64) != float64(len(fileContent)) {
		t.Fatalf("file body=%s", fileResp.body)
	}
	filePath := filepath.Join(e.dir, "instant-file.txt")
	if data, err := os.ReadFile(filePath); err != nil || !bytes.Equal(data, fileContent) {
		t.Fatalf("instant file missing err=%v data=%q", err, data)
	}
	secondResp := e.doInstant(e.adminCookie, fileContent, "text/plain", "file", map[string]any{
		"path": "/", "name": "instant-file.txt", "conflict": "rename",
	})
	if secondResp.code != 200 {
		t.Fatalf("second file instant=%d %s", secondResp.code, secondResp.body)
	}
	var secondBody struct {
		Result map[string]any `json:"result"`
	}
	secondResp.json(t, &secondBody)
	if secondBody.Result["name"] == "instant-file.txt" || !strings.HasPrefix(secondBody.Result["name"].(string), "instant-file") {
		t.Fatalf("rename conflict body=%s", secondResp.body)
	}
	// 覆盖秒传会清理目标旧元数据（如收藏）
	if _, err := e.db.SQL.Exec(
		`INSERT INTO file_favorite (id, user_id, path, name, kind, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id.New(), e.admin.ID, "/instant-file.txt", "instant-file.txt", "file", time.Now().UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}
	overwriteResp := e.doInstant(e.adminCookie, []byte("overwritten payload"), "text/plain", "file", map[string]any{
		"path": "/", "name": "instant-file.txt", "conflict": "overwrite",
	})
	if overwriteResp.code != 200 {
		t.Fatalf("overwrite file instant=%d %s", overwriteResp.code, overwriteResp.body)
	}
	var favoriteCount int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM file_favorite WHERE user_id = ? AND path = ?`, e.admin.ID, "/instant-file.txt").Scan(&favoriteCount); err != nil {
		t.Fatal(err)
	}
	if favoriteCount != 0 {
		t.Fatalf("overwrite should remove old metadata, favorites=%d", favoriteCount)
	}
	skipResp := e.doInstant(e.adminCookie, fileContent, "text/plain", "file", map[string]any{
		"path": "/", "name": "instant-file.txt", "conflict": "skip",
	})
	if skipResp.code != 200 {
		t.Fatalf("skip file instant=%d %s", skipResp.code, skipResp.body)
	}
	var skipBody struct {
		Result map[string]any `json:"result"`
	}
	skipResp.json(t, &skipBody)
	if skipBody.Result["wasSkipped"] != true {
		t.Fatalf("skip body=%s", skipResp.body)
	}

	// 图床、壁纸（同一 blob 复用）
	imageResp := e.doInstant(e.adminCookie, libTestPNG, "image/png", "image", map[string]any{"title": "tiny"})
	if imageResp.code != 200 {
		t.Fatalf("image=%d %s", imageResp.code, imageResp.body)
	}
	var imageBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	imageResp.json(t, &imageBody)
	if !imageBody.Matched || imageBody.Result["title"] != "tiny" || imageBody.Result["width"].(float64) != 1 {
		t.Fatalf("image body=%s", imageResp.body)
	}
	imageDupResp := e.doInstant(e.adminCookie, libTestPNG, "image/png", "image", map[string]any{"title": "dup"})
	if imageDupResp.code != 200 {
		t.Fatalf("image dup=%d %s", imageDupResp.code, imageDupResp.body)
	}
	var imageDupBody struct {
		Result map[string]any `json:"result"`
	}
	imageDupResp.json(t, &imageDupBody)
	if imageDupBody.Result["duplicate"] != true {
		t.Fatalf("image dup body=%s", imageDupResp.body)
	}

	wallResp := e.doInstant(e.adminCookie, libTestPNG, "image/png", "wallpaper", map[string]any{
		"type": "desktop", "title": "tiny-wallpaper", "visibility": "private",
	})
	if wallResp.code != 200 {
		t.Fatalf("wallpaper=%d %s", wallResp.code, wallResp.body)
	}
	var wallBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	wallResp.json(t, &wallBody)
	if !wallBody.Matched || wallBody.Result["title"] != "tiny-wallpaper" || wallBody.Result["type"] != "desktop" {
		t.Fatalf("wallpaper body=%s", wallResp.body)
	}

	// 音乐（fake mp3）与重复
	musicResp := e.doInstant(e.adminCookie, []byte("fake audio bytes"), "audio/mpeg", "music", map[string]any{
		"filename": "instant-song.mp3", "visibility": "private",
	})
	if musicResp.code != 200 {
		t.Fatalf("music=%d %s", musicResp.code, musicResp.body)
	}
	var musicBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	musicResp.json(t, &musicBody)
	if !musicBody.Matched || musicBody.Result["title"] != "instant-song" || musicBody.Result["duplicate"] != false {
		t.Fatalf("music body=%s", musicResp.body)
	}
	musicDupResp := e.doInstant(e.adminCookie, []byte("fake audio bytes"), "audio/mpeg", "music", map[string]any{
		"filename": "instant-song.mp3", "visibility": "private",
	})
	if musicDupResp.code != 200 {
		t.Fatalf("music dup=%d %s", musicDupResp.code, musicDupResp.body)
	}
	var musicDupBody struct {
		Result map[string]any `json:"result"`
	}
	musicDupResp.json(t, &musicDupBody)
	if musicDupBody.Result["duplicate"] != true {
		t.Fatalf("music dup body=%s", musicDupResp.body)
	}

	// 聊天附件：只建立引用并返回附件信息
	chatResp := e.doInstant(e.adminCookie, []byte("chat instant payload"), "text/plain", "chat", map[string]any{
		"kind": "file", "name": "chat-instant.txt", "mime": "text/plain",
	})
	if chatResp.code != 200 {
		t.Fatalf("chat=%d %s", chatResp.code, chatResp.body)
	}
	var chatBody struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	chatResp.json(t, &chatBody)
	storedChatHash := chatBody.Result["key"]
	if !chatBody.Matched || storedChatHash == "" || chatBody.Result["name"] != "chat-instant.txt" || chatBody.Result["type"] != "file" {
		t.Fatalf("chat body=%s", chatResp.body)
	}
	if e.state.lib.RefHash(context.Background(), "chat", e.admin.ID+":"+storedChatHash.(string)) != storedChatHash {
		t.Fatal("chat upload ref should be set")
	}

	// 完整哈希不匹配 -> matched=false
	hashBlob, err := e.state.lib.StoreBuffer(context.Background(), []byte("hash mismatch payload"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	probe := e.request(http.MethodPost, "/api/library/probe", e.adminCookie, map[string]any{
		"size": hashBlob.Size, "quickHash": hashBlob.QuickHash,
	})
	var probeBody struct {
		Challenge struct {
			ID        string `json:"id"`
			Nonce     string `json:"nonce"`
			BlockSize int64  `json:"blockSize"`
			Indices   []int  `json:"indices"`
		} `json:"challenge"`
	}
	probe.json(t, &probeBody)
	responses := make([]map[string]any, 0, len(probeBody.Challenge.Indices))
	for _, idx := range probeBody.Challenge.Indices {
		hash, err := library.BlockChallengeHash(e.paths.BlobPath(hashBlob.Hash), idx, probeBody.Challenge.BlockSize, probeBody.Challenge.Nonce)
		if err != nil {
			t.Fatal(err)
		}
		responses = append(responses, map[string]any{"index": idx, "hash": hash})
	}
	verify := e.request(http.MethodPost, "/api/library/challenge/verify", e.adminCookie, map[string]any{
		"challengeId": probeBody.Challenge.ID, "responses": responses,
	})
	if verify.code != 200 {
		t.Fatalf("verify=%d %s", verify.code, verify.body)
	}
	mismatch := e.request(http.MethodPost, "/api/library/instant-upload", e.adminCookie, map[string]any{
		"challengeId": probeBody.Challenge.ID, "fullHash": strings.Repeat("f", 64),
		"purpose": "chat", "meta": map[string]any{"kind": "file", "name": "x.txt"},
	})
	if mismatch.code != 200 {
		t.Fatalf("mismatch=%d %s", mismatch.code, mismatch.body)
	}
	var mismatchBody map[string]any
	mismatch.json(t, &mismatchBody)
	if mismatchBody["matched"] != false {
		t.Fatalf("mismatch body=%s", mismatch.body)
	}

	// 无效目标与 meta 校验
	badPurpose := e.request(http.MethodPost, "/api/library/instant-upload", e.adminCookie, map[string]any{
		"challengeId": strings.Repeat("a", 32), "fullHash": strings.Repeat("a", 64), "purpose": "nope",
	})
	if badPurpose.code != 400 || !strings.Contains(badPurpose.problem(t).Detail, "purpose") {
		t.Fatalf("bad purpose=%d %s", badPurpose.code, badPurpose.body)
	}
}

func TestLibHTTPInstantMusicVideo(t *testing.T) {
	e := libTestNewEnv(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	trackID := id.New()
	if _, err := e.db.SQL.ExecContext(ctx,
		`INSERT INTO music_track (id, user_id, title, artist, album, duration, path, cover,
		   video_path, video_size, lyrics, visibility, size, created_at, updated_at)
		 VALUES (?, ?, 'MV 测试', '歌手', '', 10, '', '', '', 0, '', 'private', 1000, ?, ?)`,
		trackID, e.admin.ID, now, now); err != nil {
		t.Fatal(err)
	}
	mv := musicTestMP4(2048, 'V')
	resp := e.doInstant(e.adminCookie, mv, "video/mp4", "music-video", map[string]any{
		"trackId": trackID, "name": "instant-mv.mp4", "mime": "video/mp4",
	})
	if resp.code != 200 {
		t.Fatalf("mv instant=%d %s", resp.code, resp.body)
	}
	var body struct {
		Matched bool           `json:"matched"`
		Result  map[string]any `json:"result"`
	}
	resp.json(t, &body)
	expectedHash := library.FullHashBuffer(mv)
	if !body.Matched || body.Result["hasVideo"] != true ||
		body.Result["videoSize"].(float64) != float64(len(mv)) ||
		!strings.Contains(fmt.Sprint(body.Result["videoUrl"]), "/api/music/video/"+trackID) {
		t.Fatalf("mv instant body=%s", resp.body)
	}
	var videoPath string
	if err := e.db.SQL.QueryRow("SELECT video_path FROM music_track WHERE id = ?", trackID).Scan(&videoPath); err != nil || videoPath != expectedHash {
		t.Fatalf("video_path=%q want=%s err=%v", videoPath, expectedHash, err)
	}
	if e.state.lib.RefHash(ctx, "music_video", trackID) != expectedHash {
		t.Fatal("music_video ref should point to blob")
	}
	if _, err := os.Stat(e.paths.BlobPath(expectedHash)); err != nil {
		t.Fatalf("mv blob missing: %v", err)
	}

	// 非歌曲作者不能秒传挂到别人的歌
	denied := e.doInstant(e.memberCookie, mv, "video/mp4", "music-video", map[string]any{
		"trackId": trackID, "name": "steal.mp4", "mime": "video/mp4",
	})
	if denied.code != http.StatusForbidden || denied.problem(t).Detail != "只能给自己的歌曲上传 MV" {
		t.Fatalf("mv instant denied=%d %s", denied.code, denied.body)
	}
	// 容器内容不符合、扩展名不支持、歌曲 ID 不合法
	bad := e.doInstant(e.adminCookie, []byte("not a video"), "video/mp4", "music-video", map[string]any{
		"trackId": trackID, "name": "bad.mp4", "mime": "video/mp4",
	})
	if bad.code != http.StatusBadRequest || bad.problem(t).Detail != "无法识别的 MV 格式，请使用 MP4 / WebM" {
		t.Fatalf("mv instant bad=%d %s", bad.code, bad.body)
	}
	wrongExt := e.doInstant(e.adminCookie, mv, "video/mp4", "music-video", map[string]any{
		"trackId": trackID, "name": "mv.avi", "mime": "video/x-msvideo",
	})
	if wrongExt.code != http.StatusBadRequest || wrongExt.problem(t).Detail != "MV 只支持 MP4 / WebM 格式" {
		t.Fatalf("mv instant ext=%d %s", wrongExt.code, wrongExt.body)
	}
	badTrack := e.doInstant(e.adminCookie, mv, "video/mp4", "music-video", map[string]any{
		"trackId": "bad", "name": "mv.mp4", "mime": "video/mp4",
	})
	if badTrack.code != http.StatusBadRequest || badTrack.problem(t).Detail != "歌曲 ID 不正确" {
		t.Fatalf("mv instant track=%d %s", badTrack.code, badTrack.body)
	}
}

func TestLibHTTPCleanupRoutesAndTasks(t *testing.T) {
	e := libTestNewEnv(t)

	// 超级管理员权限
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/library/cleanup-preview", nil},
		{http.MethodPost, "/api/library/cleanup", nil},
		{http.MethodPost, "/api/library/cleanup-trash", nil},
		{http.MethodPost, "/api/library/cleanup-thumbnails", map[string]any{"scope": []string{"image-host"}}},
	} {
		unauth := e.request(tc.method, tc.path, "", tc.body)
		if unauth.code != 401 {
			t.Fatalf("unauth %s=%d %s", tc.path, unauth.code, unauth.body)
		}
		denied := e.request(tc.method, tc.path, e.memberCookie, tc.body)
		if denied.code != 403 || denied.problem(t).Detail != "只有超级管理员可以访问" {
			t.Fatalf("member %s=%d %s", tc.path, denied.code, denied.body)
		}
	}

	// 预览：旧的无引用 blob
	ctx := context.Background()
	orphan, err := e.state.lib.StoreBuffer(ctx, []byte("quarantine-me"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-20 * time.Minute).UnixMilli()
	if _, err := e.db.SQL.Exec("UPDATE library_blob SET created_at = ? WHERE hash = ?", old, orphan.Hash); err != nil {
		t.Fatal(err)
	}
	preview := e.request(http.MethodGet, "/api/library/cleanup-preview", e.adminCookie, nil)
	if preview.code != 200 {
		t.Fatalf("preview=%d %s", preview.code, preview.body)
	}
	var previewBody struct {
		Blobs int64 `json:"blobs"`
		Bytes int64 `json:"bytes"`
	}
	preview.json(t, &previewBody)
	if previewBody.Blobs < 1 || previewBody.Bytes < orphan.Size {
		t.Fatalf("preview body=%s", preview.body)
	}

	// 清理文件库异步任务
	started := e.request(http.MethodPost, "/api/library/cleanup", e.adminCookie, nil)
	if started.code != 202 {
		t.Fatalf("cleanup start=%d %s", started.code, started.body)
	}
	var startedBody struct {
		Task struct {
			ID    string `json:"id"`
			App   string `json:"app"`
			Type  string `json:"type"`
			Title string `json:"title"`
		} `json:"task"`
	}
	started.json(t, &startedBody)
	if startedBody.Task.ID == "" || startedBody.Task.App != "library" || startedBody.Task.Type != "library-cleanup" {
		t.Fatalf("started task=%s", started.body)
	}
	done := e.waitTask(e.adminCookie, startedBody.Task.ID)
	if done["status"] != "done" {
		t.Fatalf("cleanup task=%+v", done)
	}
	result, _ := done["result"].(map[string]any)
	if result == nil || result["removedBlobs"].(float64) < 1 || result["trashDir"] == "" {
		t.Fatalf("cleanup result=%+v", done)
	}
	trashDir := result["trashDir"].(string)
	if _, err := os.Stat(e.paths.BlobPath(orphan.Hash)); !os.IsNotExist(err) {
		t.Fatalf("orphan blob should be moved: %v", err)
	}
	relOrphan := filepath.Join(orphan.Hash[0:2], orphan.Hash[2:4], orphan.Hash[4:6], orphan.Hash)
	if _, err := os.Stat(filepath.Join(trashDir, relOrphan)); err != nil {
		t.Fatalf("orphan blob missing from trash: %v", err)
	}

	// 清空临时目录异步任务
	startedTrash := e.request(http.MethodPost, "/api/library/cleanup-trash", e.adminCookie, nil)
	if startedTrash.code != 202 {
		t.Fatalf("cleanup trash start=%d %s", startedTrash.code, startedTrash.body)
	}
	var trashStartBody struct {
		Task struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"task"`
	}
	startedTrash.json(t, &trashStartBody)
	if trashStartBody.Task.Type != "library-trash-cleanup" {
		t.Fatalf("trash task=%s", startedTrash.body)
	}
	trashDone := e.waitTask(e.adminCookie, trashStartBody.Task.ID)
	trashResult, _ := trashDone["result"].(map[string]any)
	if trashDone["status"] != "done" || trashResult == nil || trashResult["removedDirs"].(float64) < 1 || trashResult["freedBytes"].(float64) < 10 {
		t.Fatalf("trash done=%+v", trashDone)
	}
	if _, err := os.Stat(e.paths.TrashLibraryDir); !os.IsNotExist(err) {
		t.Fatalf("trash root should be removed: %v", err)
	}

	// 缩略图清理校验
	for _, body := range []any{
		map[string]any{},
		map[string]any{"scope": []string{}},
		map[string]any{"scope": []string{"bad"}},
		map[string]any{"scope": []string{"chat", "chat", "chat", "chat", "chat", "chat", "chat"}},
	} {
		res := e.request(http.MethodPost, "/api/library/cleanup-thumbnails", e.adminCookie, body)
		if res.code != 400 {
			t.Fatalf("bad thumbnail cleanup body=%s code=%d resp=%s", body, res.code, res.body)
		}
	}
	thumbDir := filepath.Join(e.paths.ThumbnailsDir, "image-host")
	if err := os.MkdirAll(thumbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	thumbFile := filepath.Join(thumbDir, "deadbeef.webp")
	if err := os.WriteFile(thumbFile, []byte("thumb"), 0o600); err != nil {
		t.Fatal(err)
	}
	startedThumb := e.request(http.MethodPost, "/api/library/cleanup-thumbnails", e.adminCookie, map[string]any{
		"scopes": []string{"image-host"},
	})
	if startedThumb.code != 202 {
		t.Fatalf("cleanup thumbs start=%d %s", startedThumb.code, startedThumb.body)
	}
	var thumbStartBody struct {
		Task struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"task"`
	}
	startedThumb.json(t, &thumbStartBody)
	if thumbStartBody.Task.Type != "thumbnail-cleanup" {
		t.Fatalf("thumb task=%s", startedThumb.body)
	}
	thumbDone := e.waitTask(e.adminCookie, thumbStartBody.Task.ID)
	thumbResult, _ := thumbDone["result"].(map[string]any)
	if thumbDone["status"] != "done" || thumbResult == nil || thumbResult["removedFiles"].(float64) < 1 || thumbResult["freedBytes"].(float64) < 5 {
		t.Fatalf("thumb done=%+v", thumbDone)
	}
	if _, err := os.Stat(thumbFile); !os.IsNotExist(err) {
		t.Fatalf("thumb file should be removed: %v", err)
	}
}
