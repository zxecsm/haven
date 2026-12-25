package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/gorilla/websocket"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/web"
)

type rtHubPresence struct {
	userID string
	online bool
}

type rtHubTestEnv struct {
	t      *testing.T
	state  *serverState
	engine *gin.Engine
	server *httptest.Server
	wsURL  string
	paths  config.Paths
	store  *config.Store
	db     *db.DB
	public string

	presenceCh chan rtHubPresence
}

func rtHubNewEnv(t *testing.T, publicDir string) *rtHubTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off", PublicDir: publicDir}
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
	env := &rtHubTestEnv{
		t:          t,
		paths:      paths,
		store:      store,
		db:         database,
		public:     publicDir,
		presenceCh: make(chan rtHubPresence, 128),
	}
	state := newServerState(Deps{
		Env:    envCfg,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
		DB:     database,
	})
	state.setPresenceChangeHook(func(userID string, online bool) {
		select {
		case env.presenceCh <- rtHubPresence{userID: userID, online: online}:
		default:
		}
	})
	env.state = state

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		TrustMiddleware(state.trust),
		SecurityHeadersMiddleware(),
		CompressionMiddleware(),
		RecoveryMiddleware(zap.NewNop()),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
		VerifyOriginMiddleware(),
		PublicAPIHeadersMiddleware(),
	)
	state.registerRealtimeRoutes(engine)
	api := engine.Group("/api")
	state.registerClipboardRoutes(api)
	env.engine = engine
	env.server = httptest.NewServer(engine)
	env.wsURL = "ws" + strings.TrimPrefix(env.server.URL, "http") + "/ws"
	t.Cleanup(func() {
		state.shutdownRealtime("test")
		env.server.Close()
		_ = database.Close()
	})
	return env
}

func rtHubNewUser(t *testing.T, env *rtHubTestEnv, username string) *db.UserRow {
	t.Helper()
	row, err := env.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     username,
		DisplayName:  username,
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func rtHubNewSession(t *testing.T, env *rtHubTestEnv, userID string) (*sessionResult, string) {
	t.Helper()
	sess, err := env.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "rt-test"})
	if err != nil {
		t.Fatal(err)
	}
	return sess, "sid=" + sess.Token
}

func rtHubNewUserWithSession(t *testing.T, env *rtHubTestEnv, username string) (*db.UserRow, *sessionResult, string) {
	t.Helper()
	user := rtHubNewUser(t, env, username)
	sess, cookie := rtHubNewSession(t, env, user.ID)
	return user, sess, cookie
}

type rtHubWS struct {
	t      *testing.T
	conn   *websocket.Conn
	msgs   chan map[string]any
	closed chan struct{}

	closeMu   sync.Mutex
	closeErr  error
	closeCode int
	closeText string
}

func rtHubDialResponse(env *rtHubTestEnv, cookie, origin string) (*websocket.Conn, *http.Response, error) {
	headers := http.Header{}
	if cookie != "" {
		headers.Set("Cookie", cookie)
	}
	if origin != "" {
		headers.Set("Origin", origin)
	}
	return websocket.DefaultDialer.Dial(env.wsURL, headers)
}

func rtHubDial(t *testing.T, env *rtHubTestEnv, cookie, origin string) *rtHubWS {
	t.Helper()
	conn, resp, err := rtHubDialResponse(env, cookie, origin)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial ws failed: %v status=%d", err, status)
	}
	sock := &rtHubWS{
		t:      t,
		conn:   conn,
		msgs:   make(chan map[string]any, 4096),
		closed: make(chan struct{}),
	}
	go sock.readLoop()
	t.Cleanup(func() {
		_ = conn.Close()
	})
	return sock
}

func (s *rtHubWS) readLoop() {
	defer close(s.closed)
	for {
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			var closeErr *websocket.CloseError
			s.closeMu.Lock()
			s.closeErr = err
			if errors.As(err, &closeErr) {
				s.closeCode = closeErr.Code
				s.closeText = closeErr.Text
			}
			s.closeMu.Unlock()
			return
		}
		var msg map[string]any
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		select {
		case s.msgs <- msg:
		default:
		}
	}
}

func (s *rtHubWS) send(v any) {
	s.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.writeRaw(data); err != nil {
		s.t.Fatalf("write ws message: %v", err)
	}
}

func (s *rtHubWS) writeRaw(data []byte) error {
	_ = s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return s.conn.WriteMessage(websocket.TextMessage, data)
}

func (s *rtHubWS) next(timeout time.Duration) map[string]any {
	s.t.Helper()
	select {
	case msg := <-s.msgs:
		return msg
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case msg := <-s.msgs:
		return msg
	case <-s.closed:
		select {
		case msg := <-s.msgs:
			return msg
		default:
		}
		s.t.Fatalf("websocket closed while waiting for message: %v", s.err())
	case <-timer.C:
		s.t.Fatalf("timeout waiting for websocket message")
	}
	return nil
}

func (s *rtHubWS) nextType(typ string, timeout time.Duration) map[string]any {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			s.t.Fatalf("timeout waiting for message type %q", typ)
		}
		msg := s.next(remaining)
		if msg["t"] == typ {
			return msg
		}
	}
}

func (s *rtHubWS) expectNoMessage(timeout time.Duration) {
	s.t.Helper()
	select {
	case msg := <-s.msgs:
		s.t.Fatalf("unexpected websocket message: %v", msg)
	case <-s.closed:
		s.t.Fatalf("websocket closed unexpectedly: %v", s.err())
	case <-time.After(timeout):
	}
}

func (s *rtHubWS) waitClosed(timeout time.Duration) {
	s.t.Helper()
	select {
	case <-s.closed:
	case <-time.After(timeout):
		s.t.Fatalf("timeout waiting for websocket close")
	}
}

func (s *rtHubWS) err() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.closeErr
}

func (s *rtHubWS) code() int {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.closeCode
}

func (s *rtHubWS) closeClient() {
	_ = s.conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "client"),
		time.Now().Add(time.Second),
	)
	_ = s.conn.Close()
}

func rtHubNum(t *testing.T, value any) float64 {
	t.Helper()
	switch n := value.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		t.Fatalf("not a number: %T %v", value, value)
		return 0
	}
}

func rtHubStrings(t *testing.T, value any) []string {
	t.Helper()
	arr, ok := value.([]any)
	if !ok {
		t.Fatalf("not an array: %T %v", value, value)
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		str, ok := item.(string)
		if !ok {
			t.Fatalf("not a string: %T %v", item, item)
		}
		out = append(out, str)
	}
	return out
}

func rtHubContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func rtHubWait(t *testing.T, timeout time.Duration, cond func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(message)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func rtHubNextPresence(t *testing.T, env *rtHubTestEnv, timeout time.Duration) rtHubPresence {
	t.Helper()
	select {
	case ev := <-env.presenceCh:
		return ev
	case <-time.After(timeout):
		t.Fatal("timeout waiting for presence change")
		return rtHubPresence{}
	}
}

func rtHubExpectPresence(t *testing.T, env *rtHubTestEnv, userID string, online bool, timeout time.Duration) {
	t.Helper()
	ev := rtHubNextPresence(t, env, timeout)
	if ev.userID != userID || ev.online != online {
		t.Fatalf("presence = %+v, want user=%s online=%v", ev, userID, online)
	}
}

func rtHubExpectNoPresence(t *testing.T, env *rtHubTestEnv, timeout time.Duration) {
	t.Helper()
	select {
	case ev := <-env.presenceCh:
		t.Fatalf("unexpected presence change: %+v", ev)
	case <-time.After(timeout):
	}
}

func rtHubSubscribe(t *testing.T, sock *rtHubWS, topics ...string) map[string]any {
	t.Helper()
	sock.send(map[string]any{"t": "sub", "topics": topics})
	haven := sock.nextType("haven", 2*time.Second)
	return haven
}

func rtHubHavenConnID(t *testing.T, msg map[string]any) string {
	t.Helper()
	if msg["t"] != "haven" {
		t.Fatalf("expected haven, got %v", msg)
	}
	connID, _ := msg["connId"].(string)
	if connID == "" {
		t.Fatalf("haven missing connId: %v", msg)
	}
	return connID
}

func TestRealtimeHubHandshakeAuthOriginAndBuildID(t *testing.T) {
	publicDir := t.TempDir()
	indexHTML := "<!doctype html><html><head></head><body>rt</body></html>"
	if err := os.WriteFile(filepath.Join(publicDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	build := web.CurrentWebBuild(publicDir)
	if build == nil {
		t.Fatal("expected build")
	}
	env := rtHubNewEnv(t, publicDir)
	user, _, cookie := rtHubNewUserWithSession(t, env, "rt_hs_user")

	_, resp, err := rtHubDialResponse(env, "", "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth dial err=%v resp=%v", err, resp)
	}
	_, resp, err = rtHubDialResponse(env, "sid=not-a-session", "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad cookie dial err=%v resp=%v", err, resp)
	}
	originHost := strings.TrimPrefix(env.server.URL, "http://")
	_, resp, err = rtHubDialResponse(env, cookie, "http://evil.example")
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin dial err=%v resp=%v", err, resp)
	}

	sock := rtHubDial(t, env, cookie, "http://"+originHost)
	haven := sock.next(2 * time.Second)
	if haven["t"] != "haven" {
		t.Fatalf("expected haven, got %v", haven)
	}
	connID, _ := haven["connId"].(string)
	if connID == "" {
		t.Fatalf("missing connId: %v", haven)
	}
	if rtHubNum(t, haven["serverTime"]) <= 0 {
		t.Fatalf("missing serverTime: %v", haven)
	}
	if topics, ok := haven["topics"].([]any); !ok || len(topics) != 0 {
		t.Fatalf("expected empty topics, got %v", haven["topics"])
	}
	buildID, ok := haven["buildId"].(string)
	if !ok || buildID != build.ID {
		t.Fatalf("buildId = %v, want %q", haven["buildId"], build.ID)
	}
	if !env.state.isUserConnection(user.ID, connID) {
		t.Fatal("isUserConnection should be true for open connection")
	}
	if env.state.isUserConnection(user.ID, "not-a-conn") {
		t.Fatal("isUserConnection should be false for unknown conn")
	}

	// 非浏览器客户端不带 Origin 也允许连接。
	sock2 := rtHubDial(t, env, cookie, "")
	haven2 := sock2.next(2 * time.Second)
	if haven2["t"] != "haven" {
		t.Fatalf("expected haven without origin, got %v", haven2)
	}
}

func TestRealtimeHubBuildIDNull(t *testing.T) {
	env := rtHubNewEnv(t, t.TempDir())
	_, _, cookie := rtHubNewUserWithSession(t, env, "rt_null_build")
	sock := rtHubDial(t, env, cookie, "")
	haven := sock.next(2 * time.Second)
	value, present := haven["buildId"]
	if !present || value != nil {
		t.Fatalf("buildId should be present null, got present=%v value=%v", present, value)
	}
}

func TestRealtimeHubSubPingUnsubAndLimits(t *testing.T) {
	env := rtHubNewEnv(t, "")
	_, _, cookie := rtHubNewUserWithSession(t, env, "rt_sub_user")
	sock := rtHubDial(t, env, cookie, "")
	initial := sock.nextType("haven", 2*time.Second)
	if topics := rtHubStrings(t, initial["topics"]); len(topics) != 0 {
		t.Fatalf("initial topics = %v", topics)
	}

	// 畸形帧直接忽略，不影响连接。
	for _, raw := range []string{"not-json", "null", "[]", "123", `"str"`} {
		if err := sock.writeRaw([]byte(raw)); err != nil {
			t.Fatalf("write raw: %v", err)
		}
	}

	longID := strings.Repeat("x", 200)
	sock.send(map[string]any{"t": "ping", "id": longID})
	pong := sock.nextType("pong", 2*time.Second)
	if id, _ := pong["id"].(string); id != longID[:128] {
		t.Fatalf("pong string id len=%d", len(id))
	}
	sock.send(map[string]any{"t": "ping", "id": 7})
	pong = sock.nextType("pong", 2*time.Second)
	if rtHubNum(t, pong["id"]) != 7 {
		t.Fatalf("pong number id = %v", pong["id"])
	}
	sock.send(map[string]any{"t": "ping"})
	pong = sock.nextType("pong", 2*time.Second)
	if _, exists := pong["id"]; exists {
		t.Fatalf("pong without id should omit id: %v", pong)
	}

	sock.send(map[string]any{
		"t":      "sub",
		"topics": []any{" a ", "a", "", strings.Repeat("t", 129), 12, "b"},
	})
	haven := sock.nextType("haven", 2*time.Second)
	topics := rtHubStrings(t, haven["topics"])
	if len(topics) != 2 || topics[0] != "a" || topics[1] != "b" {
		t.Fatalf("normalized topics = %v", topics)
	}

	makeTopics := func(prefix string, start, count int) []string {
		out := make([]string, 0, count)
		for i := 0; i < count; i++ {
			out = append(out, fmt.Sprintf("%s%d", prefix, start+i))
		}
		return out
	}
	sock.send(map[string]any{"t": "sub", "topics": makeTopics("m", 0, 20)})
	haven = sock.nextType("haven", 2*time.Second)
	if got := rtHubStrings(t, haven["topics"]); len(got) != 22 {
		t.Fatalf("topics after 20 = %d", len(got))
	}
	sock.send(map[string]any{"t": "sub", "topics": makeTopics("m", 20, 20)})
	haven = sock.nextType("haven", 2*time.Second)
	if got := rtHubStrings(t, haven["topics"]); len(got) != 42 {
		t.Fatalf("topics after 40 = %d", len(got))
	}
	sock.send(map[string]any{"t": "unsub", "topics": []string{"a", "m0"}})
	sock.send(map[string]any{"t": "sub", "topics": []string{"newtopic", "m0"}})
	haven = sock.nextType("haven", 2*time.Second)
	topics = rtHubStrings(t, haven["topics"])
	if len(topics) != 42 {
		t.Fatalf("topics after unsub/resub = %d %v", len(topics), topics)
	}
	if rtHubContains(topics, "a") {
		t.Fatalf("unsubscribed topic still present: %v", topics)
	}
	if !rtHubContains(topics, "newtopic") || !rtHubContains(topics, "m0") {
		t.Fatalf("missing resubscribed topics: %v", topics)
	}
	sock.send(map[string]any{"t": "sub", "topics": makeTopics("n", 0, 20)})
	haven = sock.nextType("haven", 2*time.Second)
	topics = rtHubStrings(t, haven["topics"])
	if len(topics) != realtimeMaxTopicsPerClient {
		t.Fatalf("topics should cap at %d, got %d", realtimeMaxTopicsPerClient, len(topics))
	}
	if !rtHubContains(topics, "n0") || rtHubContains(topics, "n19") {
		t.Fatalf("topic cap ordering unexpected: %v", topics)
	}

	// 超过 64KB 的消息关闭连接并完成清理。
	_ = sock.writeRaw(bytes.Repeat([]byte("a"), realtimeMaxMessageBytes+1))
	sock.waitClosed(2 * time.Second)
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 0 }, "online count should return to 0")
}

func TestRealtimeHubBroadcastDirectedAndHistory(t *testing.T) {
	env := rtHubNewEnv(t, "")
	userA, _, cookieA1 := rtHubNewUserWithSession(t, env, "rt_bc_a")
	sessA2, cookieA2 := rtHubNewSession(t, env, userA.ID)
	userB, _, cookieB := rtHubNewUserWithSession(t, env, "rt_bc_b")

	sockA1 := rtHubDial(t, env, cookieA1, "")
	connA1 := rtHubHavenConnID(t, sockA1.nextType("haven", 2*time.Second))
	sockA2 := rtHubDial(t, env, cookieA2, "")
	connA2 := rtHubHavenConnID(t, sockA2.nextType("haven", 2*time.Second))
	sockB := rtHubDial(t, env, cookieB, "")
	_ = rtHubHavenConnID(t, sockB.nextType("haven", 2*time.Second))
	_ = connA2

	rtHubSubscribe(t, sockA1, "news")
	rtHubSubscribe(t, sockA2, "news")
	rtHubSubscribe(t, sockB, "news")

	env.state.publish("news", map[string]any{"v": 1})
	var firstSeq float64
	for i, sock := range []*rtHubWS{sockA1, sockA2, sockB} {
		event := sock.nextType("event", 2*time.Second)
		if event["topic"] != "news" {
			t.Fatalf("event topic = %v", event["topic"])
		}
		seq := rtHubNum(t, event["seq"])
		if seq <= 0 || rtHubNum(t, event["ts"]) <= 0 {
			t.Fatalf("bad event metadata: %v", event)
		}
		if i == 0 {
			firstSeq = seq
		} else if seq != firstSeq {
			t.Fatalf("broadcast seq mismatch: %v vs %v", seq, firstSeq)
		}
		data, _ := event["data"].(map[string]any)
		if rtHubNum(t, data["v"]) != 1 {
			t.Fatalf("event data = %v", event["data"])
		}
	}
	env.state.publish("news", map[string]any{"v": 2})
	for _, sock := range []*rtHubWS{sockA1, sockA2, sockB} {
		event := sock.nextType("event", 2*time.Second)
		if rtHubNum(t, event["seq"]) <= firstSeq {
			t.Fatalf("seq not increasing: %v <= %v", event["seq"], firstSeq)
		}
	}

	env.state.publishToUser(userA.ID, "news", map[string]any{"secret": "a"}, "")
	for _, sock := range []*rtHubWS{sockA1, sockA2} {
		event := sock.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		if data["secret"] != "a" {
			t.Fatalf("directed event data = %v", event["data"])
		}
	}
	sockB.expectNoMessage(120 * time.Millisecond)

	env.state.publishToUser(userA.ID, "news", map[string]any{"only": "a2"}, connA1)
	event := sockA2.nextType("event", 2*time.Second)
	data, _ := event["data"].(map[string]any)
	if data["only"] != "a2" {
		t.Fatalf("excludeConn event data = %v", event["data"])
	}
	sockA1.expectNoMessage(120 * time.Millisecond)

	env.state.publishToUserExceptSession(userA.ID, "news", map[string]any{"only": "a1"}, sessA2.SessionID)
	event = sockA1.nextType("event", 2*time.Second)
	data, _ = event["data"].(map[string]any)
	if data["only"] != "a1" {
		t.Fatalf("excludeSession event data = %v", event["data"])
	}
	sockA2.expectNoMessage(120 * time.Millisecond)

	env.state.publishToUsers([]string{userA.ID, userB.ID}, "news", map[string]any{"both": true}, "")
	for _, sock := range []*rtHubWS{sockA1, sockA2, sockB} {
		event := sock.nextType("event", 2*time.Second)
		data, _ = event["data"].(map[string]any)
		if data["both"] != true {
			t.Fatalf("publishToUsers data = %v", event["data"])
		}
	}

	// 定向事件不进入全局历史：新连接只补发两条全局事件。
	_, _, cookieC := rtHubNewUserWithSession(t, env, "rt_bc_c")
	sockC := rtHubDial(t, env, cookieC, "")
	_ = rtHubHavenConnID(t, sockC.nextType("haven", 2*time.Second))
	sockC.send(map[string]any{"t": "sub", "topics": []string{"news"}, "seq": 0})
	_ = sockC.nextType("haven", 2*time.Second)
	for _, want := range []float64{1, 2} {
		event := sockC.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		if rtHubNum(t, data["v"]) != want {
			t.Fatalf("history replay data = %v, want v=%v", event["data"], want)
		}
	}
	sockC.expectNoMessage(150 * time.Millisecond)
}

func TestRealtimeHubReplayResyncAndBudget(t *testing.T) {
	env := rtHubNewEnv(t, "")
	_, _, cookie := rtHubNewUserWithSession(t, env, "rt_replay_user")

	for i := 0; i < 10; i++ {
		env.state.publish("hist", map[string]any{"i": i})
	}

	sock1 := rtHubDial(t, env, cookie, "")
	_ = sock1.nextType("haven", 2*time.Second)
	sock1.send(map[string]any{"t": "sub", "topics": []string{"hist"}, "seq": 0})
	haven := sock1.nextType("haven", 2*time.Second)
	if topics := rtHubStrings(t, haven["topics"]); len(topics) != 1 || topics[0] != "hist" {
		t.Fatalf("haven topics = %v", topics)
	}
	for i := 0; i < 10; i++ {
		event := sock1.nextType("event", 2*time.Second)
		if event["topic"] != "hist" {
			t.Fatalf("replay topic = %v", event["topic"])
		}
		data, _ := event["data"].(map[string]any)
		if int(rtHubNum(t, data["i"])) != i {
			t.Fatalf("replay i = %v want %d", data["i"], i)
		}
	}

	sock2 := rtHubDial(t, env, cookie, "")
	_ = sock2.nextType("haven", 2*time.Second)
	sock2.send(map[string]any{"t": "sub", "topics": []string{"hist"}, "seq": 5})
	_ = sock2.nextType("haven", 2*time.Second)
	for i := 5; i < 10; i++ {
		event := sock2.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		if int(rtHubNum(t, data["i"])) != i {
			t.Fatalf("partial replay i = %v want %d", data["i"], i)
		}
	}
	sock2.send(map[string]any{"t": "sub", "topics": []string{"hist"}, "seq": 999999})
	_ = sock2.nextType("haven", 2*time.Second)
	resync := sock2.nextType("resync", 2*time.Second)
	if topics := rtHubStrings(t, resync["topics"]); len(topics) != 1 || topics[0] != "hist" {
		t.Fatalf("resync topics = %v", topics)
	}

	// 全局序号当前为 10，topic many 的第一条 seq 为 11；since=10 覆盖请求位置。
	for i := 0; i < 250; i++ {
		env.state.publish("many", map[string]any{"i": i})
	}
	sock3 := rtHubDial(t, env, cookie, "")
	_ = sock3.nextType("haven", 2*time.Second)
	sock3.send(map[string]any{"t": "sub", "topics": []string{"many"}, "seq": 10})
	_ = sock3.nextType("haven", 2*time.Second)
	for i := 0; i < realtimeMaxReplayEvents; i++ {
		event := sock3.nextType("event", 2*time.Second)
		if event["topic"] != "many" {
			t.Fatalf("budget event topic = %v", event["topic"])
		}
		data, _ := event["data"].(map[string]any)
		if int(rtHubNum(t, data["i"])) != i {
			t.Fatalf("budget replay i = %v want %d", data["i"], i)
		}
	}
	sock3.expectNoMessage(150 * time.Millisecond)

	// 历史最多保留 500 条，请求位置已不可覆盖时返回 resync。
	for i := 0; i < 505; i++ {
		env.state.publish("much", map[string]any{"i": i})
	}
	sock4 := rtHubDial(t, env, cookie, "")
	_ = sock4.nextType("haven", 2*time.Second)
	sock4.send(map[string]any{"t": "sub", "topics": []string{"much"}, "seq": 260})
	_ = sock4.nextType("haven", 2*time.Second)
	resync = sock4.nextType("resync", 2*time.Second)
	if topics := rtHubStrings(t, resync["topics"]); len(topics) != 1 || topics[0] != "much" {
		t.Fatalf("history cap resync topics = %v", topics)
	}
}

func TestRealtimeHubPresenceDeviceAndMusic(t *testing.T) {
	env := rtHubNewEnv(t, "")
	userA, _, cookieA1 := rtHubNewUserWithSession(t, env, "rt_presence_a")
	_, cookieA2 := rtHubNewSession(t, env, userA.ID)

	sock1 := rtHubDial(t, env, cookieA1, "")
	conn1 := rtHubHavenConnID(t, sock1.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, userA.ID, true, 2*time.Second)
	if !env.state.isUserOnline(userA.ID) || env.state.onlineCount() != 1 {
		t.Fatalf("online state after first connect: online=%v count=%d", env.state.isUserOnline(userA.ID), env.state.onlineCount())
	}
	if ids := env.state.onlineUserIDs(); len(ids) != 1 || ids[0] != userA.ID {
		t.Fatalf("onlineUserIDs = %v", ids)
	}

	sock2 := rtHubDial(t, env, cookieA2, "")
	conn2 := rtHubHavenConnID(t, sock2.nextType("haven", 2*time.Second))
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)
	if env.state.onlineCount() != 2 || !env.state.isUserConnection(userA.ID, conn1) || !env.state.isUserConnection(userA.ID, conn2) {
		t.Fatal("second connection state mismatch")
	}

	rtHubSubscribe(t, sock1, "music")
	rtHubSubscribe(t, sock2, "music")

	sock1.send(map[string]any{"t": "device", "deviceId": "d1", "deviceName": "客厅音箱", "volume": 1.5, "rate": 0.1})
	for _, sock := range []*rtHubWS{sock1, sock2} {
		event := sock.nextType("event", 2*time.Second)
		if event["topic"] != "music" {
			t.Fatalf("device event topic = %v", event["topic"])
		}
		data, _ := event["data"].(map[string]any)
		if data["type"] != "devices" {
			t.Fatalf("device event type = %v", data["type"])
		}
		devices, _ := data["devices"].([]any)
		if len(devices) != 1 {
			t.Fatalf("devices = %v", data["devices"])
		}
		dev, _ := devices[0].(map[string]any)
		if dev["id"] != "d1" || dev["name"] != "客厅音箱" || rtHubNum(t, dev["volume"]) != 1 || rtHubNum(t, dev["rate"]) != 0.25 {
			t.Fatalf("unexpected device payload: %v", dev)
		}
	}
	list := musicListUserDevicesFn(env.state, userA.ID)
	if len(list) != 1 || list[0].ID != "d1" || list[0].Name != "客厅音箱" || list[0].Volume != 1 || list[0].Rate != 0.25 {
		t.Fatalf("musicListUserDevicesFn = %+v", list)
	}
	if !musicIsUserDeviceOnlineFn(env.state, userA.ID, "d1") || musicIsUserDeviceOnlineFn(env.state, userA.ID, "missing") {
		t.Fatal("musicIsUserDeviceOnlineFn mismatch")
	}

	sock2.send(map[string]any{"t": "device", "deviceId": "d2", "deviceName": "卧室音箱", "volume": 0.5})
	for _, sock := range []*rtHubWS{sock1, sock2} {
		event := sock.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		devices, _ := data["devices"].([]any)
		if len(devices) != 2 {
			t.Fatalf("devices = %v", data["devices"])
		}
		first, _ := devices[0].(map[string]any)
		second, _ := devices[1].(map[string]any)
		if first["id"] != "d1" || second["id"] != "d2" {
			t.Fatalf("device sort unexpected: %v", devices)
		}
		if rtHubNum(t, second["volume"]) != 0.5 || rtHubNum(t, second["rate"]) != 1 {
			t.Fatalf("default/previous device values unexpected: %v", second)
		}
	}

	// 无 deviceId 等价于注销设备，但保持连接。
	sock2.send(map[string]any{"t": "device", "deviceId": "d3", "deviceName": ""})
	for _, sock := range []*rtHubWS{sock1, sock2} {
		event := sock.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		devices, _ := data["devices"].([]any)
		found := false
		for _, raw := range devices {
			dev, _ := raw.(map[string]any)
			if dev["id"] == "d3" {
				found = true
				if dev["name"] != "未命名客户端" {
					t.Fatalf("default device name = %v", dev["name"])
				}
			}
		}
		if !found {
			t.Fatalf("d3 missing from devices: %v", devices)
		}
	}
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)

	sock1.send(map[string]any{"t": "device", "deviceId": ""})
	for _, sock := range []*rtHubWS{sock1, sock2} {
		event := sock.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		devices, _ := data["devices"].([]any)
		if len(devices) != 1 {
			t.Fatalf("after clearing d1 devices = %v", data["devices"])
		}
	}
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)

	// 带设备断开时向同用户其它连接广播最新设备列表，但不触发离线（仍有连接在线）。
	sock2.closeClient()
	event := sock1.nextType("event", 2*time.Second)
	data, _ := event["data"].(map[string]any)
	devices, _ := data["devices"].([]any)
	if len(devices) != 0 {
		t.Fatalf("after disconnect devices = %v", devices)
	}
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 1 }, "expected one connection remaining")
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)

	sock1.closeClient()
	rtHubExpectPresence(t, env, userA.ID, false, 2*time.Second)
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 0 && !env.state.isUserOnline(userA.ID) }, "user should be offline")
}

func TestRealtimeHubMaxConnectionsEviction(t *testing.T) {
	env := rtHubNewEnv(t, "")
	user, _, cookie := rtHubNewUserWithSession(t, env, "rt_evict_user")
	users := make([]*rtHubWS, 0, realtimeMaxConnectionsPerUser)
	connIDs := make([]string, 0, realtimeMaxConnectionsPerUser)
	for i := 0; i < realtimeMaxConnectionsPerUser; i++ {
		sock := rtHubDial(t, env, cookie, "")
		connIDs = append(connIDs, rtHubHavenConnID(t, sock.nextType("haven", 2*time.Second)))
		users = append(users, sock)
		if i == 0 {
			rtHubExpectPresence(t, env, user.ID, true, 2*time.Second)
		}
	}
	if env.state.onlineCount() != realtimeMaxConnectionsPerUser {
		t.Fatalf("online count = %d", env.state.onlineCount())
	}
	extra := rtHubDial(t, env, cookie, "")
	extraConn := rtHubHavenConnID(t, extra.nextType("haven", 2*time.Second))
	if env.state.onlineCount() != realtimeMaxConnectionsPerUser {
		t.Fatalf("online count after eviction = %d", env.state.onlineCount())
	}

	oldest := users[0]
	bye := oldest.next(2 * time.Second)
	if bye["t"] != "bye" || bye["reason"] != "too many connections" {
		t.Fatalf("evicted client message = %v", bye)
	}
	oldest.waitClosed(2 * time.Second)
	if oldest.code() != websocket.ClosePolicyViolation {
		t.Fatalf("evicted close code = %d", oldest.code())
	}
	if env.state.isUserConnection(user.ID, connIDs[0]) {
		t.Fatal("evicted connection still considered open")
	}
	for i := 1; i < len(users); i++ {
		if users[i].code() != 0 {
			t.Fatalf("connection %d unexpectedly closed: code=%d err=%v", i, users[i].code(), users[i].err())
		}
	}
	if extra.code() != 0 {
		t.Fatalf("new connection unexpectedly closed: %v", extra.err())
	}
	_ = extraConn
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)
}

func TestRealtimeHubHeartbeatSessionExpiry(t *testing.T) {
	oldInterval := realtimeHeartbeatInterval
	realtimeHeartbeatInterval = 25 * time.Millisecond
	t.Cleanup(func() { realtimeHeartbeatInterval = oldInterval })

	env := rtHubNewEnv(t, "")
	user1, sess1, cookie1 := rtHubNewUserWithSession(t, env, "rt_hb_user1")
	user2, _, cookie2 := rtHubNewUserWithSession(t, env, "rt_hb_user2")

	sock1 := rtHubDial(t, env, cookie1, "")
	_ = rtHubHavenConnID(t, sock1.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, user1.ID, true, 2*time.Second)
	sock2 := rtHubDial(t, env, cookie2, "")
	_ = rtHubHavenConnID(t, sock2.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, user2.ID, true, 2*time.Second)

	// 会话被删除（退出/trim）后心跳应断开并发送 bye/4001。
	if _, err := env.db.SQL.Exec("DELETE FROM session WHERE id = ?", sess1.SessionID); err != nil {
		t.Fatal(err)
	}
	bye := sock1.nextType("bye", 2*time.Second)
	if bye["reason"] != "session expired" {
		t.Fatalf("expired bye = %v", bye)
	}
	sock1.waitClosed(2 * time.Second)
	if sock1.code() != 4001 {
		t.Fatalf("expired close code = %d", sock1.code())
	}
	rtHubExpectPresence(t, env, user1.ID, false, 2*time.Second)

	// 账号被停用同样立即失效。
	if _, err := env.db.SQL.Exec("UPDATE user SET status = 'disabled' WHERE id = ?", user2.ID); err != nil {
		t.Fatal(err)
	}
	bye = sock2.nextType("bye", 2*time.Second)
	if bye["reason"] != "session expired" {
		t.Fatalf("disabled bye = %v", bye)
	}
	sock2.waitClosed(2 * time.Second)
	if sock2.code() != 4001 {
		t.Fatalf("disabled close code = %d", sock2.code())
	}
	rtHubExpectPresence(t, env, user2.ID, false, 2*time.Second)
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 0 }, "all connections should be closed")
}

func TestRealtimeHubCloseHelpersAndShutdown(t *testing.T) {
	env := rtHubNewEnv(t, "")
	userA, sessA1, cookieA1 := rtHubNewUserWithSession(t, env, "rt_close_a")
	sessA2, cookieA2 := rtHubNewSession(t, env, userA.ID)

	sockA1 := rtHubDial(t, env, cookieA1, "")
	_ = rtHubHavenConnID(t, sockA1.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, userA.ID, true, 2*time.Second)
	sockA2 := rtHubDial(t, env, cookieA2, "")
	_ = rtHubHavenConnID(t, sockA2.nextType("haven", 2*time.Second))

	env.state.closeRealtimeSession(sessA1.SessionID, "session revoked")
	bye := sockA1.nextType("bye", 2*time.Second)
	if bye["reason"] != "session revoked" {
		t.Fatalf("session close bye = %v", bye)
	}
	sockA1.waitClosed(2 * time.Second)
	if sockA1.code() != 4001 {
		t.Fatalf("session close code = %d", sockA1.code())
	}
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)
	if env.state.onlineCount() != 1 {
		t.Fatalf("online count = %d", env.state.onlineCount())
	}

	_, cookieA3 := rtHubNewSession(t, env, userA.ID)
	sockA3 := rtHubDial(t, env, cookieA3, "")
	_ = rtHubHavenConnID(t, sockA3.nextType("haven", 2*time.Second))
	env.state.closeRealtimeOtherSessions(userA.ID, sessA2.SessionID, "password changed")
	bye = sockA3.nextType("bye", 2*time.Second)
	if bye["reason"] != "password changed" {
		t.Fatalf("other session close bye = %v", bye)
	}
	sockA3.waitClosed(2 * time.Second)
	if sockA3.code() != 4001 {
		t.Fatalf("other session close code = %d", sockA3.code())
	}
	rtHubExpectNoPresence(t, env, 100*time.Millisecond)

	env.state.session.closeSession(sessA2.SessionID, "logout")
	bye = sockA2.nextType("bye", 2*time.Second)
	if bye["reason"] != "logout" {
		t.Fatalf("logout bye = %v", bye)
	}
	sockA2.waitClosed(2 * time.Second)
	if sockA2.code() != 4001 {
		t.Fatalf("logout close code = %d", sockA2.code())
	}
	rtHubExpectPresence(t, env, userA.ID, false, 2*time.Second)

	// 账号级关闭
	userB, _, cookieB := rtHubNewUserWithSession(t, env, "rt_close_b")
	sockB := rtHubDial(t, env, cookieB, "")
	_ = rtHubHavenConnID(t, sockB.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, userB.ID, true, 2*time.Second)

	// shutdown 幂等关闭全部连接，bye 1001，且不触发离线 hook。
	userC, _, cookieC := rtHubNewUserWithSession(t, env, "rt_close_c")
	sockC := rtHubDial(t, env, cookieC, "")
	_ = rtHubHavenConnID(t, sockC.nextType("haven", 2*time.Second))
	rtHubExpectPresence(t, env, userC.ID, true, 2*time.Second)
	env.state.shutdownRealtime("shutdown")
	for _, sock := range []*rtHubWS{sockB, sockC} {
		bye := sock.nextType("bye", 2*time.Second)
		if bye["reason"] != "shutdown" {
			t.Fatalf("shutdown bye = %v", bye)
		}
		sock.waitClosed(2 * time.Second)
		if sock.code() != websocket.CloseGoingAway {
			t.Fatalf("shutdown close code = %d", sock.code())
		}
	}
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 0 }, "shutdown should clear connections")
	rtHubExpectNoPresence(t, env, 120*time.Millisecond)
	env.state.shutdownRealtime("shutdown")

	_, resp, err := rtHubDialResponse(env, cookieC, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("dial after shutdown err=%v resp=%v", err, resp)
	}
}

func TestRealtimeHubClipboardConnectionExclusion(t *testing.T) {
	env := rtHubNewEnv(t, "")
	user, _, cookie1 := rtHubNewUserWithSession(t, env, "rt_clip_user")
	_, cookie2 := rtHubNewSession(t, env, user.ID)
	sock1 := rtHubDial(t, env, cookie1, "")
	conn1 := rtHubHavenConnID(t, sock1.nextType("haven", 2*time.Second))
	sock2 := rtHubDial(t, env, cookie2, "")
	_ = rtHubHavenConnID(t, sock2.nextType("haven", 2*time.Second))
	rtHubSubscribe(t, sock1, "clipboard")
	rtHubSubscribe(t, sock2, "clipboard")

	postClipboard := func(cookie string, body map[string]any) map[string]any {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, env.server.URL+"/api/clipboard", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("clipboard status=%d body=%s", resp.StatusCode, raw)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	postClipboard(cookie1, map[string]any{"text": "hello", "source": " Win ", "clientConnId": conn1})
	event := sock2.nextType("event", 2*time.Second)
	if event["topic"] != "clipboard" {
		t.Fatalf("clipboard topic = %v", event["topic"])
	}
	data, _ := event["data"].(map[string]any)
	if data["text"] != "hello" || data["source"] != "Win" || data["fromConnId"] != conn1 || rtHubNum(t, data["updatedAt"]) <= 0 {
		t.Fatalf("clipboard event = %v", data)
	}
	sock1.expectNoMessage(150 * time.Millisecond)

	postClipboard(cookie1, map[string]any{"text": "second", "clientConnId": "forged-conn"})
	for _, sock := range []*rtHubWS{sock1, sock2} {
		event := sock.nextType("event", 2*time.Second)
		data, _ := event["data"].(map[string]any)
		if data["text"] != "second" || data["fromConnId"] != "" {
			t.Fatalf("clipboard forged conn payload = %v", data)
		}
	}
}

func rtHubDialRaw(t *testing.T, env *rtHubTestEnv, cookie string) (*websocket.Conn, string) {
	t.Helper()
	conn, resp, err := rtHubDialResponse(env, cookie, "")
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("raw dial failed: %v status=%d", err, status)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read haven: %v", err)
	}
	var haven map[string]any
	if err := json.Unmarshal(raw, &haven); err != nil {
		t.Fatalf("decode haven: %v", err)
	}
	connID, _ := haven["connId"].(string)
	if connID == "" {
		t.Fatalf("raw haven missing connId: %v", haven)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"t":"sub","topics":["flood"]}`)); err != nil {
		t.Fatalf("raw sub: %v", err)
	}
	_, raw, err = conn.ReadMessage()
	if err != nil {
		t.Fatalf("read sub haven: %v", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, connID
}

func TestRealtimeHubSlowConsumerAndCleanup(t *testing.T) {
	env := rtHubNewEnv(t, "")
	slowUser, _, slowCookie := rtHubNewUserWithSession(t, env, "rt_slow_user")
	fastUser, _, fastCookie := rtHubNewUserWithSession(t, env, "rt_fast_user")
	_, slowID := rtHubDialRaw(t, env, slowCookie)
	fast := rtHubDial(t, env, fastCookie, "")
	fastConnID := rtHubHavenConnID(t, fast.nextType("haven", 2*time.Second))
	rtHubSubscribe(t, fast, "ping")

	payload := strings.Repeat("x", 64*1024)
	dropped := false
	for i := 0; i < 300; i++ {
		env.state.publish("flood", map[string]any{"i": i, "blob": payload})
		if !env.state.isUserConnection(slowUser.ID, slowID) {
			dropped = true
			break
		}
	}
	if !dropped {
		t.Fatal("slow consumer was not disconnected")
	}
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 1 }, "slow client should be removed")
	if !env.state.isUserConnection(fastUser.ID, fastConnID) {
		t.Fatal("fast client should remain connected")
	}

	env.state.publish("ping", map[string]any{"ok": true})
	event := fast.nextType("event", 2*time.Second)
	if event["topic"] != "ping" {
		t.Fatalf("fast client event topic = %v", event["topic"])
	}
	data, _ := event["data"].(map[string]any)
	if data["ok"] != true {
		t.Fatalf("fast client event data = %v", event["data"])
	}

	fast.closeClient()
	rtHubWait(t, 2*time.Second, func() bool { return env.state.onlineCount() == 0 }, "fast client close cleanup")
}
