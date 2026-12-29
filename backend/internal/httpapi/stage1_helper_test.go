package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/httpapi"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

const testAdminPassword = "admin-pass-123"

type pushRecord struct {
	UserIDs []string
	UserID  string
	Topic   string
	Data    any
	Except  string
}

type closeRecord struct {
	UserID    string
	SessionID string
	Keep      string
	Reason    string
}

type testHooks struct {
	mu              sync.Mutex
	toUser          []pushRecord
	toUsers         []pushRecord
	toUserExcept    []pushRecord
	closeSessions   []closeRecord
	closeUsers      []closeRecord
	closeOtherUsers []closeRecord
}

func (h *testHooks) pushToUser(userID, topic string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toUser = append(h.toUser, pushRecord{UserID: userID, Topic: topic, Data: data})
}

func (h *testHooks) pushToUsers(userIDs []string, topic string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := append([]string(nil), userIDs...)
	h.toUsers = append(h.toUsers, pushRecord{UserIDs: cp, Topic: topic, Data: data})
}

func (h *testHooks) pushToUserExceptSession(userID, topic string, data any, except string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toUserExcept = append(h.toUserExcept, pushRecord{UserID: userID, Topic: topic, Data: data, Except: except})
}

func (h *testHooks) closeSession(sessionID, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeSessions = append(h.closeSessions, closeRecord{SessionID: sessionID, Reason: reason})
}

func (h *testHooks) closeAllUser(userID, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeUsers = append(h.closeUsers, closeRecord{UserID: userID, Reason: reason})
}

func (h *testHooks) closeOtherUser(userID, keep, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeOtherUsers = append(h.closeOtherUsers, closeRecord{UserID: userID, Keep: keep, Reason: reason})
}

func (h *testHooks) snapshot() testHooks {
	h.mu.Lock()
	defer h.mu.Unlock()
	return testHooks{
		toUser:          append([]pushRecord(nil), h.toUser...),
		toUsers:         append([]pushRecord(nil), h.toUsers...),
		toUserExcept:    append([]pushRecord(nil), h.toUserExcept...),
		closeSessions:   append([]closeRecord(nil), h.closeSessions...),
		closeUsers:      append([]closeRecord(nil), h.closeUsers...),
		closeOtherUsers: append([]closeRecord(nil), h.closeOtherUsers...),
	}
}

type testServer struct {
	t            *testing.T
	dir          string
	paths        config.Paths
	env          config.Env
	store        *config.Store
	db           *db.DB
	lib          *library.Service
	engine       http.Handler
	hooks        *testHooks
	logs         *observer.ObservedLogs
	web          http.Handler
	solveCaptcha func(string) ([]httpapi.TestCaptchaPoint, bool)
}

type testServerOptions struct {
	env            *config.Env
	updateConfig   func(*config.FileConfig) error
	web            http.Handler
	skipAdmin      bool
	trustProxy     string
	withObserver   bool
	disableCaptcha bool
}

func newTestServer(t *testing.T, opts testServerOptions) *testServer {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	if opts.env != nil {
		env = *opts.env
	}
	if opts.trustProxy != "" {
		env.TrustProxy = opts.trustProxy
	}
	store, err := config.NewStore(paths, env)
	if err != nil {
		t.Fatal(err)
	}
	if opts.disableCaptcha {
		if _, err := store.Update(func(cfg *config.FileConfig) error {
			cfg.Security.LoginCaptchaEnabled = false
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if opts.updateConfig != nil {
		if _, err := store.Update(opts.updateConfig); err != nil {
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
	if !opts.skipAdmin {
		if _, err := db.EnsureInitialUser(context.Background(), database, testAdminPassword, io.Discard, true); err != nil {
			t.Fatal(err)
		}
	}
	hooks := &testHooks{}
	lib := &library.Service{DB: database, Paths: paths}
	logger := zap.NewNop()
	var logs *observer.ObservedLogs
	if opts.withObserver {
		core, recorded := observer.New(zap.DebugLevel)
		logger = zap.New(core)
		logs = recorded
	}
	webHandler := opts.web
	if webHandler == nil {
		webHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><head></head><body>spa</body></html>"))
		})
	}
	engine, solveCaptcha := httpapi.NewForTest(httpapi.Deps{
		Env:                        env,
		Paths:                      paths,
		Config:                     store,
		Logger:                     logger,
		Web:                        webHandler,
		DB:                         database,
		Library:                    lib,
		PushToUser:                 hooks.pushToUser,
		PushToUsers:                hooks.pushToUsers,
		PushToUserExceptSession:    hooks.pushToUserExceptSession,
		CloseAllSessionConnections: hooks.closeSession,
		CloseAllUserConnections:    hooks.closeAllUser,
		CloseOtherUserConnections:  hooks.closeOtherUser,
	})
	return &testServer{
		t:            t,
		dir:          dir,
		paths:        paths,
		env:          env,
		store:        store,
		db:           database,
		lib:          lib,
		engine:       engine,
		hooks:        hooks,
		logs:         logs,
		web:          webHandler,
		solveCaptcha: solveCaptcha,
	}
}

type response struct {
	code    int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func (r *response) json(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.body)
	}
}

func (r *response) problem(t *testing.T) httpapi.ProblemDetails {
	t.Helper()
	var p httpapi.ProblemDetails
	r.json(t, &p)
	return p
}

type requestOptions struct {
	body        any
	rawBody     []byte
	cookie      string
	headers     map[string]string
	contentType string
	multipart   *multipartPayload
	remoteAddr  string
}

type multipartPayload struct {
	field    string
	filename string
	mime     string
	data     []byte
}

func (s *testServer) do(method, path string, opts requestOptions) *response {
	s.t.Helper()
	var reader io.Reader
	contentType := ""
	if opts.multipart != nil {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		var (
			part io.Writer
			err  error
		)
		if opts.multipart.mime != "" {
			h := make(map[string][]string)
			h["Content-Disposition"] = []string{`form-data; name="` + opts.multipart.field + `"; filename="` + opts.multipart.filename + `"`}
			h["Content-Type"] = []string{opts.multipart.mime}
			part, err = writer.CreatePart(h)
		} else {
			part, err = writer.CreateFormFile(opts.multipart.field, opts.multipart.filename)
		}
		if err != nil {
			s.t.Fatal(err)
		}
		if _, err := part.Write(opts.multipart.data); err != nil {
			s.t.Fatal(err)
		}
		_ = writer.Close()
		reader = &buf
		contentType = writer.FormDataContentType()
	} else if opts.rawBody != nil {
		reader = bytes.NewReader(opts.rawBody)
		if opts.contentType != "" {
			contentType = opts.contentType
		}
	} else if opts.body != nil {
		data, err := json.Marshal(opts.body)
		if err != nil {
			s.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	} else if opts.contentType != "" {
		contentType = opts.contentType
	}
	if opts.contentType != "" {
		contentType = opts.contentType
	}
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if opts.remoteAddr != "" {
		req.RemoteAddr = opts.remoteAddr
	}
	if opts.cookie != "" {
		req.Header.Set("Cookie", opts.cookie)
		req.Header.Set("Origin", "http://example.com")
	}
	for k, v := range opts.headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	// httptest.ResponseRecorder may include gzip; tests explicitly request gzip when testing compression
	return &response{
		code:    res.StatusCode,
		header:  res.Header,
		body:    body,
		cookies: res.Cookies(),
	}
}

func (s *testServer) captchaAnswer() map[string]any {
	s.t.Helper()
	res := s.do(http.MethodGet, "/api/auth/captcha", requestOptions{})
	if res.code != http.StatusOK {
		s.t.Fatalf("captcha status=%d body=%s", res.code, res.body)
	}
	var challenge struct {
		CaptchaID string `json:"captchaId"`
	}
	res.json(s.t, &challenge)
	points, ok := s.solveCaptcha(challenge.CaptchaID)
	if !ok {
		s.t.Fatalf("captcha %q not found", challenge.CaptchaID)
	}
	return map[string]any{"captchaId": challenge.CaptchaID, "captchaPoints": points}
}

func (s *testServer) withCaptcha(body map[string]any) map[string]any {
	s.t.Helper()
	out := make(map[string]any, len(body)+2)
	for k, v := range body {
		out[k] = v
	}
	for k, v := range s.captchaAnswer() {
		out[k] = v
	}
	return out
}

func (s *testServer) login(username, passwordVal string) (string, *response) {
	s.t.Helper()
	res := s.do(http.MethodPost, "/api/auth/login", requestOptions{
		body: map[string]any{"username": username, "password": passwordVal},
	})
	if res.code != http.StatusOK {
		s.t.Fatalf("login %s failed: %d %s", username, res.code, res.body)
	}
	return sessionCookieFrom(res), res
}

func sessionCookieFrom(res *response) string {
	for _, c := range res.cookies {
		if c.Name == "sid" {
			return "sid=" + c.Value
		}
	}
	// fallback parse Set-Cookie header
	for _, raw := range res.header.Values("Set-Cookie") {
		parts := strings.Split(raw, ";")
		if len(parts) > 0 && strings.HasPrefix(parts[0], "sid=") {
			return strings.TrimSpace(parts[0])
		}
	}
	return ""
}

func (s *testServer) createUser(username, displayName, passwordVal, role string, superadmin bool) *db.UserRow {
	s.t.Helper()
	hash, err := password.Hash(passwordVal)
	if err != nil {
		s.t.Fatal(err)
	}
	row, err := s.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           newULID(s.t),
		Username:     username,
		DisplayName:  displayName,
		PasswordHash: hash,
		Role:         role,
		IsSuperadmin: superadmin,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return row
}

func newULID(t *testing.T) string {
	t.Helper()
	return id.New()
}

func gunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func asMap(t *testing.T, v any) map[string]any {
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
