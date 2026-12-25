package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type cr2Push struct {
	UserID string
	Topic  string
	Data   any
}

type cr2Env struct {
	t      *testing.T
	dir    string
	paths  config.Paths
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine

	mu     sync.Mutex
	pushes []cr2Push

	userID string
	cookie string
}

type cr2Response struct {
	Code   int
	Body   []byte
	Header http.Header
}

func cr2NewEnv(t *testing.T, updateConfig func(*config.FileConfig) error) *cr2Env {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, envCfg)
	if err != nil {
		t.Fatal(err)
	}
	if updateConfig != nil {
		if _, err := store.Update(updateConfig); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	env := &cr2Env{t: t, dir: dir, paths: paths, store: store, db: database}
	deps := Deps{
		Env:    envCfg,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
		DB:     database,
		PushToUser: func(userID, topic string, data any) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.pushes = append(env.pushes, cr2Push{UserID: userID, Topic: topic, Data: data})
		},
	}
	env.state = newServerState(deps)

	user, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     "cr2user",
		DisplayName:  "CR2 User",
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := env.state.session.create(context.Background(), user.ID, sessionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	env.userID = user.ID
	env.cookie = "sid=" + sess.Token

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		env.state.session.attachUser(),
	)
	api := engine.Group("/api")
	env.state.registerClipboardRoutes(api)
	env.state.registerReminderRoutes(api)
	env.engine = engine
	return env
}

func (e *cr2Env) newUser(username string) (string, string) {
	e.t.Helper()
	user, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     username,
		DisplayName:  username,
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	sess, err := e.state.session.create(context.Background(), user.ID, sessionMeta{})
	if err != nil {
		e.t.Fatal(err)
	}
	return user.ID, "sid=" + sess.Token
}

func (e *cr2Env) doAs(method, target, cookie string, body any) cr2Response {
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
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	data, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return cr2Response{Code: res.StatusCode, Body: data, Header: res.Header}
}

func (e *cr2Env) do(method, target string, body any) cr2Response {
	e.t.Helper()
	return e.doAs(method, target, e.cookie, body)
}

func (r cr2Response) mapBody(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.Body)
	}
	return out
}

func (r cr2Response) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var p ProblemDetails
	if err := json.Unmarshal(r.Body, &p); err != nil {
		t.Fatalf("decode problem: %v body=%s", err, r.Body)
	}
	return p
}

func (e *cr2Env) pushesFor(topic string) []cr2Push {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]cr2Push, 0)
	for _, p := range e.pushes {
		if p.Topic == topic {
			out = append(out, p)
		}
	}
	return out
}

func cr2ToMap(t *testing.T, v any) map[string]any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func cr2Num(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		parsed, err := n.Int64()
		if err != nil {
			t.Fatalf("number %v: %v", v, err)
		}
		return parsed
	case int64:
		return n
	case int:
		return int64(n)
	default:
		t.Fatalf("not a number: %T %v", v, v)
		return 0
	}
}

func TestStage2ClipboardHTTPAndPush(t *testing.T) {
	env := cr2NewEnv(t, func(cfg *config.FileConfig) error {
		cfg.Limits.Clipboard.MaxMb = 1
		return nil
	})

	unauthGet := env.doAs(http.MethodGet, "/api/clipboard", "", nil)
	if unauthGet.Code != http.StatusUnauthorized {
		t.Fatalf("unauth get status=%d body=%s", unauthGet.Code, unauthGet.Body)
	}
	unauthPost := env.doAs(http.MethodPost, "/api/clipboard", "", map[string]any{"text": "x"})
	if unauthPost.Code != http.StatusUnauthorized {
		t.Fatalf("unauth post status=%d body=%s", unauthPost.Code, unauthPost.Body)
	}

	empty := env.do(http.MethodGet, "/api/clipboard", nil)
	if empty.Code != http.StatusOK {
		t.Fatalf("empty get status=%d body=%s", empty.Code, empty.Body)
	}
	emptyBody := empty.mapBody(t)
	if emptyBody["text"] != "" || emptyBody["source"] != "" || cr2Num(t, emptyBody["updatedAt"]) != 0 {
		t.Fatalf("empty clipboard=%+v", emptyBody)
	}

	text := "  第一行\n第二行\t结尾  "
	saved := env.do(http.MethodPost, "/api/clipboard", map[string]any{
		"text":         text,
		"source":       "  Windows 客户端  ",
		"clientConnId": "  conn-1  ",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", saved.Code, saved.Body)
	}
	savedBody := saved.mapBody(t)
	if savedBody["text"] != text || savedBody["source"] != "Windows 客户端" {
		t.Fatalf("saved=%+v", savedBody)
	}
	if cr2Num(t, savedBody["updatedAt"]) <= 0 {
		t.Fatalf("updatedAt missing: %+v", savedBody)
	}

	latest := env.do(http.MethodGet, "/api/clipboard", nil)
	latestBody := latest.mapBody(t)
	if latestBody["text"] != text || latestBody["source"] != "Windows 客户端" {
		t.Fatalf("latest=%+v", latestBody)
	}
	if cr2Num(t, latestBody["updatedAt"]) != cr2Num(t, savedBody["updatedAt"]) {
		t.Fatalf("updatedAt mismatch: %+v vs %+v", latestBody, savedBody)
	}

	overwritten := env.do(http.MethodPost, "/api/clipboard", map[string]any{"text": "第二条"})
	if overwritten.Code != http.StatusOK {
		t.Fatalf("overwrite status=%d body=%s", overwritten.Code, overwritten.Body)
	}
	afterOverwrite := env.do(http.MethodGet, "/api/clipboard", nil).mapBody(t)
	if afterOverwrite["text"] != "第二条" || afterOverwrite["source"] != "" {
		t.Fatalf("after overwrite=%+v", afterOverwrite)
	}

	pushes := env.pushesFor("clipboard")
	if len(pushes) != 2 {
		t.Fatalf("expected 2 clipboard pushes, got %d", len(pushes))
	}
	lastPush := pushes[len(pushes)-1]
	if lastPush.UserID != env.userID {
		t.Fatalf("push user=%q want %q", lastPush.UserID, env.userID)
	}
	pushMap := cr2ToMap(t, lastPush.Data)
	if pushMap["text"] != "第二条" || pushMap["source"] != "" || cr2Num(t, pushMap["updatedAt"]) <= 0 {
		t.Fatalf("push data=%+v", pushMap)
	}
	if pushMap["fromConnId"] != "" {
		t.Fatalf("fromConnId should be empty without conn verification: %+v", pushMap)
	}

	emptyText := env.do(http.MethodPost, "/api/clipboard", map[string]any{"text": ""})
	if emptyText.Code != http.StatusBadRequest {
		t.Fatalf("empty text status=%d body=%s", emptyText.Code, emptyText.Body)
	}
	ep := emptyText.problem(t)
	if ep.Code != "CLIPBOARD_EMPTY" || ep.Title != "请求参数不合法" || ep.Detail != "剪贴板内容为空" {
		t.Fatalf("empty problem=%+v", ep)
	}

	missingText := env.do(http.MethodPost, "/api/clipboard", map[string]any{})
	if missingText.Code != http.StatusBadRequest {
		t.Fatalf("missing text status=%d", missingText.Code)
	}
	mp := missingText.problem(t)
	if mp.Code != "VALIDATION_FAILED" || mp.Detail != "text：无效输入：期望 string，实际接收 undefined" {
		t.Fatalf("missing text problem=%+v", mp)
	}

	sourceTooLong := env.do(http.MethodPost, "/api/clipboard", map[string]any{
		"text":   "ok",
		"source": strings.Repeat("a", 81),
	})
	if sourceTooLong.Code != http.StatusBadRequest {
		t.Fatalf("source too long status=%d", sourceTooLong.Code)
	}
	sp := sourceTooLong.problem(t)
	if sp.Code != "VALIDATION_FAILED" || sp.Detail != "source：数值过大：期望 string <=80 字符" {
		t.Fatalf("source too long problem=%+v", sp)
	}

	tooLargeText := strings.Repeat("a", 1024*1024+1)
	tooLarge := env.do(http.MethodPost, "/api/clipboard", map[string]any{"text": tooLargeText})
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large status=%d body=%s", tooLarge.Code, tooLarge.Body)
	}
	tp := tooLarge.problem(t)
	if tp.Code != "CLIPBOARD_TOO_LARGE" || tp.Title != "剪贴板内容过大" || tp.Detail != "剪贴板内容不能超过 1MB" {
		t.Fatalf("too large problem=%+v", tp)
	}

	exactMax := env.do(http.MethodPost, "/api/clipboard", map[string]any{"text": strings.Repeat("b", 1024*1024)})
	if exactMax.Code != http.StatusOK {
		t.Fatalf("exact max status=%d body=%s", exactMax.Code, exactMax.Body)
	}

	// 不同用户互相隔离
	_, peerCookie := env.newUser("cr2clip_peer")
	peerGet := env.doAs(http.MethodGet, "/api/clipboard", peerCookie, nil)
	peerBody := peerGet.mapBody(t)
	if peerGet.Code != http.StatusOK || peerBody["text"] != "" {
		t.Fatalf("peer clipboard=%d %+v", peerGet.Code, peerBody)
	}
	peerSave := env.doAs(http.MethodPost, "/api/clipboard", peerCookie, map[string]any{"text": "peer-secret"})
	if peerSave.Code != http.StatusOK {
		t.Fatalf("peer save=%d %s", peerSave.Code, peerSave.Body)
	}
	if env.doAs(http.MethodGet, "/api/clipboard", peerCookie, nil).mapBody(t)["text"] != "peer-secret" {
		t.Fatal("peer clipboard not saved")
	}
	if env.do(http.MethodGet, "/api/clipboard", nil).mapBody(t)["text"] != strings.Repeat("b", 1024*1024) {
		t.Fatal("clipboard leaked across users")
	}
}
