package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

const sshTestAdminPassword = "ssh-stage6-admin-123"

type sshTestHookPush struct {
	UserID string
	Topic  string
	Data   any
}

type sshTestHooks struct {
	mu     sync.Mutex
	pushes []sshTestHookPush
}

func (h *sshTestHooks) pushToUser(userID, topic string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pushes = append(h.pushes, sshTestHookPush{UserID: userID, Topic: topic, Data: data})
}

func (h *sshTestHooks) snapshot() []sshTestHookPush {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]sshTestHookPush, len(h.pushes))
	copy(out, h.pushes)
	return out
}

type sshTestEnvOptions struct {
	updateConfig func(*config.FileConfig) error
}

type sshTestEnv struct {
	t      *testing.T
	dir    string
	paths  config.Paths
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine
	server *httptest.Server
	hooks  *sshTestHooks
}

func newSSHTestEnv(t *testing.T, opts sshTestEnvOptions) *sshTestEnv {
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
	if opts.updateConfig != nil {
		if _, err := store.Update(opts.updateConfig); err != nil {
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
	if _, err := db.EnsureInitialUser(context.Background(), database, sshTestAdminPassword, io.Discard, true); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	lib := &library.Service{DB: database, Paths: paths, Config: store}
	hooks := &sshTestHooks{}
	logger := zap.NewNop()
	state := newServerState(Deps{
		Env: envCfg, Paths: paths, Config: store, Logger: logger, DB: database, Library: lib,
		PushToUser: hooks.pushToUser,
	})
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		TrustMiddleware(state.trust),
		RecoveryMiddleware(logger),
		ErrorMiddleware(logger),
		BodyParserMiddleware(),
		state.session.attachUser(),
		VerifyOriginMiddleware(),
	)
	api := engine.Group("/api")
	state.registerAuthRoutes(api)
	state.registerSSHRoutes(api)
	state.registerTerminalWS(engine)
	server := httptest.NewServer(engine)
	e := &sshTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database,
		state: state, engine: engine, server: server, hooks: hooks,
	}
	t.Cleanup(func() {
		state.shutdownSSH("test cleanup")
		state.closeAllSFTPConnections()
		server.Close()
		_ = database.Close()
	})
	return e
}

type sshTestResponse struct {
	code    int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func (r *sshTestResponse) json(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.body)
	}
}

func (r *sshTestResponse) mapBody(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatalf("decode json map: %v body=%s", err, r.body)
	}
	return out
}

func (e *sshTestEnv) doRaw(method, path, contentType string, body io.Reader, cookie string, headers map[string]string) *sshTestResponse {
	e.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.RemoteAddr = "192.0.2.10:12345"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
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
	res := rec.Result()
	data, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &sshTestResponse{code: res.StatusCode, header: res.Header, body: data, cookies: res.Cookies()}
}

func (e *sshTestEnv) do(method, path string, body any, cookie string) *sshTestResponse {
	e.t.Helper()
	if body == nil {
		return e.doRaw(method, path, "", nil, cookie, nil)
	}
	data, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.doRaw(method, path, "application/json", bytes.NewReader(data), cookie, nil)
}

func (e *sshTestEnv) doJSON(t *testing.T, method, path string, body any, cookie string) *sshTestResponse {
	t.Helper()
	return e.do(method, path, body, cookie)
}

func (e *sshTestEnv) upload(path, cookie, field, filename string, data []byte) *sshTestResponse {
	e.t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile(field, filename)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		e.t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		e.t.Fatal(err)
	}
	return e.doRaw(http.MethodPost, path, writer.FormDataContentType(), &buf, cookie, nil)
}

func sshTestCookieFrom(res *sshTestResponse) string {
	for _, c := range res.cookies {
		if c.Name == "sid" {
			return "sid=" + c.Value
		}
	}
	for _, raw := range res.header.Values("Set-Cookie") {
		parts := strings.Split(raw, ";")
		if len(parts) > 0 && strings.HasPrefix(parts[0], "sid=") {
			return strings.TrimSpace(parts[0])
		}
	}
	return ""
}

func (e *sshTestEnv) login(username, passwordVal string) (string, string) {
	e.t.Helper()
	res := e.do(http.MethodPost, "/api/auth/login", map[string]any{"username": username, "password": passwordVal}, "")
	if res.code != http.StatusOK {
		e.t.Fatalf("login %s failed: %d %s", username, res.code, res.body)
	}
	if res.cookies == nil {
		e.t.Fatal("login returned no cookies")
	}
	row, err := e.db.Users.FindByUsername(context.Background(), username)
	if err != nil || row == nil {
		e.t.Fatalf("find user %s: %v", username, err)
	}
	return sshTestCookieFrom(res), row.ID
}

func (e *sshTestEnv) createUser(username, passwordVal string, superadmin bool) (string, string) {
	e.t.Helper()
	hash, err := password.Hash(passwordVal)
	if err != nil {
		e.t.Fatal(err)
	}
	role := "member"
	if superadmin {
		role = "admin"
	}
	userID := id.New()
	if _, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: userID, Username: username, DisplayName: username, PasswordHash: hash,
		Role: role, IsSuperadmin: superadmin,
	}); err != nil {
		e.t.Fatal(err)
	}
	cookie, idValue := e.login(username, passwordVal)
	return idValue, cookie
}

func sshTestCreateHost(t *testing.T, e *sshTestEnv, cookie string, payload map[string]any) string {
	t.Helper()
	res := e.do(http.MethodPost, "/api/ssh/hosts", payload, cookie)
	if res.code != http.StatusCreated {
		t.Fatalf("create host: %d %s", res.code, res.body)
	}
	var out struct {
		ID string `json:"id"`
	}
	res.json(t, &out)
	if out.ID == "" {
		t.Fatalf("create host returned empty id: %s", res.body)
	}
	return out.ID
}

/* ----------------------------- in-process SSH mock ------------------------ */

type sshTestWindowChange struct {
	Cols int
	Rows int
}

type sshTestPtyRequest struct {
	Term   string
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
	Modes  string
}

type sshTestWindowChangePayload struct {
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
}

type sshTestMockSSH struct {
	t        *testing.T
	listener net.Listener
	port     int
	config   *ssh.ServerConfig

	mu            sync.Mutex
	activeConns   map[net.Conn]struct{}
	ptyCols       int
	ptyRows       int
	lastCols      int
	lastRows      int
	windowChanges []sshTestWindowChange
	shellsStarted int
	closed        bool
	wg            sync.WaitGroup
}

func newSSHTestMockServer(t *testing.T) *sshTestMockSSH {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pass" {
				return nil, nil
			}
			return nil, errors.New("authentication failed")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "tester" {
				return nil, nil
			}
			return nil, errors.New("authentication failed")
		},
	}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &sshTestMockSSH{
		t: t, listener: listener, port: listener.Addr().(*net.TCPAddr).Port,
		config: cfg, activeConns: make(map[net.Conn]struct{}),
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				_ = conn.Close()
				return
			}
			m.activeConns[conn] = struct{}{}
			m.mu.Unlock()
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				defer func() {
					_ = conn.Close()
					m.mu.Lock()
					delete(m.activeConns, conn)
					m.mu.Unlock()
				}()
				m.handleConn(conn)
			}()
		}
	}()
	t.Cleanup(m.Close)
	return m
}

func (m *sshTestMockSSH) handleConn(conn net.Conn) {
	sconn, chans, reqs, err := ssh.NewServerConn(conn, m.config)
	if err != nil {
		return
	}
	defer sconn.Close()
	go ssh.DiscardRequests(reqs)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.handleSession(channel, requests)
		}()
	}
}

func (m *sshTestMockSSH) handleSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()
	shellStarted := false
	for req := range requests {
		switch req.Type {
		case "pty-req":
			var payload sshTestPtyRequest
			if err := ssh.Unmarshal(req.Payload, &payload); err == nil {
				m.mu.Lock()
				m.ptyCols = int(payload.Cols)
				m.ptyRows = int(payload.Rows)
				m.lastCols = int(payload.Cols)
				m.lastRows = int(payload.Rows)
				m.mu.Unlock()
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "window-change":
			var payload sshTestWindowChangePayload
			if err := ssh.Unmarshal(req.Payload, &payload); err == nil {
				m.mu.Lock()
				m.lastCols = int(payload.Cols)
				m.lastRows = int(payload.Rows)
				m.windowChanges = append(m.windowChanges, sshTestWindowChange{Cols: int(payload.Cols), Rows: int(payload.Rows)})
				m.mu.Unlock()
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "shell":
			if shellStarted {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			shellStarted = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			m.mu.Lock()
			m.shellsStarted++
			m.mu.Unlock()
			go m.handleShell(channel)
		case "subsystem":
			var payload struct {
				Name string
			}
			if err := ssh.Unmarshal(req.Payload, &payload); err == nil && payload.Name == "sftp" {
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				server := sftp.NewRequestServer(channel, sftp.InMemHandler())
				_ = server.Serve()
				_ = channel.Close()
				return
			}
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (m *sshTestMockSSH) handleShell(channel ssh.Channel) {
	bytesOut := []byte("你好，终端\n")
	_, _ = channel.Write(bytesOut[:2])
	time.AfterFunc(30*time.Millisecond, func() {
		_, _ = channel.Write(bytesOut[2:])
	})
	buf := make([]byte, 4096)
	for {
		n, err := channel.Read(buf)
		if n > 0 {
			_, _ = channel.Write(buf[:n])
			if strings.Contains(string(buf[:n]), "exit\r") {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *sshTestMockSSH) size() (cols, rows int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastCols, m.lastRows
}

func (m *sshTestMockSSH) shellCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shellsStarted
}

func (m *sshTestMockSSH) activeConnectionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.activeConns)
}

func (m *sshTestMockSSH) hostPort() (string, int) {
	return "127.0.0.1", m.port
}

func (m *sshTestMockSSH) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	conns := make([]net.Conn, 0, len(m.activeConns))
	for conn := range m.activeConns {
		conns = append(conns, conn)
	}
	m.mu.Unlock()
	_ = m.listener.Close()
	for _, conn := range conns {
		_ = conn.Close()
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func sshTestWaitFor(t *testing.T, timeout time.Duration, cond func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待条件超时: %s", message)
}
