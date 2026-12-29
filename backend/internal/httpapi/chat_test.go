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

type chatPushRecord struct {
	UserID  string
	UserIDs []string
	Topic   string
	Data    any
}

type chatTestHooks struct {
	mu      sync.Mutex
	toUser  []chatPushRecord
	toUsers []chatPushRecord
}

func (h *chatTestHooks) pushToUser(userID, topic string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toUser = append(h.toUser, chatPushRecord{UserID: userID, Topic: topic, Data: data})
}

func (h *chatTestHooks) pushToUsers(userIDs []string, topic string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toUsers = append(h.toUsers, chatPushRecord{UserIDs: append([]string(nil), userIDs...), Topic: topic, Data: data})
}

func (h *chatTestHooks) snapshot() ([]chatPushRecord, []chatPushRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]chatPushRecord(nil), h.toUser...), append([]chatPushRecord(nil), h.toUsers...)
}

func (h *chatTestHooks) reset() {
	h.mu.Lock()
	h.toUser = nil
	h.toUsers = nil
	h.mu.Unlock()
}

type chatTestEnv struct {
	t           *testing.T
	dir         string
	paths       config.Paths
	store       *config.Store
	db          *db.DB
	lib         *library.Service
	state       *serverState
	engine      *gin.Engine
	hooks       *chatTestHooks
	admin       *db.UserRow
	adminCookie string
}

type chatTestResponse struct {
	code   int
	header http.Header
	body   []byte
}

func chatTestNewEnv(t *testing.T, update func(*config.FileConfig) error) *chatTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{DataDir: dir, LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, env)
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
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	if _, err := database.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInitialUser(ctx, database, "admin-pass-123", io.Discard, true); err != nil {
		t.Fatal(err)
	}
	admin, err := database.Users.FindByUsername(ctx, "admin")
	if err != nil || admin == nil {
		t.Fatalf("admin seed failed: %v", err)
	}
	hooks := &chatTestHooks{}
	var pushUser func(string, string, any)
	pushUser = hooks.pushToUser
	_ = pushUser
	deps := Deps{
		Env: env, Paths: paths, Config: store, Logger: zap.NewNop(), DB: database,
		PushToUser:  hooks.pushToUser,
		PushToUsers: hooks.pushToUsers,
		PushToUserExceptSession: func(userID, topic string, data any, _ string) {
			hooks.pushToUser(userID, topic, data)
		},
	}
	lib := &library.Service{DB: database, Paths: paths, Config: store}
	deps.Library = lib
	state := newServerState(deps)
	engine := gin.New()
	engine.Use(
		RecoveryMiddleware(zap.NewNop()),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
		VerifyOriginMiddleware(),
	)
	api := engine.Group("/api")
	state.registerChatRoutes(api)
	state.registerUploadRoutes(api)
	adminToken, err := state.session.create(ctx, admin.ID, sessionMeta{UserAgent: "test", IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	resetChatNudgeGuard()
	return &chatTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database, lib: lib,
		state: state, engine: engine, hooks: hooks, admin: admin,
		adminCookie: "sid=" + adminToken.Token,
	}
}

func (e *chatTestEnv) cookieFor(userID string) string {
	e.t.Helper()
	tok, err := e.state.session.create(context.Background(), userID, sessionMeta{UserAgent: "test", IP: "127.0.0.1"})
	if err != nil {
		e.t.Fatal(err)
	}
	return "sid=" + tok.Token
}

func (e *chatTestEnv) createUser(username, displayName string) (*db.UserRow, string) {
	e.t.Helper()
	hash, err := password.Hash("member-pass-123")
	if err != nil {
		e.t.Fatal(err)
	}
	row, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID: id.New(), Username: username, DisplayName: displayName, PasswordHash: hash, Role: "member",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return row, e.cookieFor(row.ID)
}

func (e *chatTestEnv) addFriendship(a, b string) {
	e.t.Helper()
	now := time.Now().UnixMilli()
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		if _, err := e.db.SQL.Exec(
			`INSERT INTO friendship (user_id, friend_id, created_at) VALUES (?, ?, ?)
			 ON CONFLICT(user_id, friend_id) DO NOTHING`, pair[0], pair[1], now); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *chatTestEnv) ensureDirect(a, b string) string {
	e.t.Helper()
	conv, err := e.state.chatEnsureDirectConversation(context.Background(), e.state.chatRepo(), a, b)
	if err != nil {
		e.t.Fatal(err)
	}
	return conv.ID
}

func (e *chatTestEnv) serve(req *http.Request) *chatTestResponse {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &chatTestResponse{code: res.StatusCode, header: res.Header, body: body}
}

func (e *chatTestEnv) req(method, target, cookie string, body any) *chatTestResponse {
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

func (e *chatTestEnv) rawReq(method, target, cookie string, headers map[string]string, body []byte) *chatTestResponse {
	e.t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", "http://example.com")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return e.serve(req)
}

func (e *chatTestEnv) expect(res *chatTestResponse, code int) *chatTestResponse {
	e.t.Helper()
	if res.code != code {
		e.t.Fatalf("status=%d want=%d body=%s", res.code, code, res.body)
	}
	return res
}

func (e *chatTestEnv) expectProblem(res *chatTestResponse, code int, problemCode, detail string) ProblemDetails {
	e.t.Helper()
	if res.code != code {
		e.t.Fatalf("status=%d want=%d body=%s", res.code, code, res.body)
	}
	var p ProblemDetails
	if err := json.Unmarshal(res.body, &p); err != nil {
		e.t.Fatalf("decode problem: %v body=%s", err, res.body)
	}
	if p.Code != problemCode {
		e.t.Fatalf("problem code=%q want=%q body=%s", p.Code, problemCode, res.body)
	}
	if detail != "" && p.Detail != detail {
		e.t.Fatalf("problem detail=%q want=%q", p.Detail, detail)
	}
	return p
}

func chatTestMap(t *testing.T, res *chatTestResponse) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode json: %v body=%s", err, res.body)
	}
	return out
}

func chatTestList(t *testing.T, res *chatTestResponse, field string) []map[string]any {
	t.Helper()
	obj := chatTestMap(t, res)
	raw, _ := obj[field].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		out = append(out, m)
	}
	return out
}

func chatTestStr(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func chatTestNum(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	default:
		return 0
	}
}

func chatTestFindConversationByPeer(t *testing.T, e *chatTestEnv, cookie, peerID string) map[string]any {
	t.Helper()
	res := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", cookie, nil), http.StatusOK)
	items := chatTestList(t, res, "items")
	for _, item := range items {
		if chatTestStr(item, "peerId") == peerID {
			return item
		}
	}
	t.Fatalf("conversation with peer %s not found", peerID)
	return nil
}

func chatTestFindSelfConversation(t *testing.T, e *chatTestEnv, cookie string) map[string]any {
	t.Helper()
	res := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", cookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, res, "items") {
		if self, _ := item["self"].(bool); self {
			return item
		}
	}
	t.Fatalf("self conversation not found")
	return nil
}

func osStat(path string) (os.FileInfo, error) {
	return os.Stat(path)
}

func chatTestPNG() []byte {
	data, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		panic(err)
	}
	return data
}

func (e *chatTestEnv) storeChatBlob(ownerID string, data []byte, mimeValue string) string {
	e.t.Helper()
	stored, err := e.lib.StoreBuffer(context.Background(), data, mimeValue)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.lib.SetRef(context.Background(), "chat", chatUploadOwnerID(ownerID, stored.Hash), ownerID, stored.Hash); err != nil {
		e.t.Fatal(err)
	}
	return stored.Hash
}

func TestChatContactsPaginationPinMuteReadDraft(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	peer1, peer1Cookie := e.createUser("c_friend1", "朋友 1")
	peer2, _ := e.createUser("c_friend2", "朋友 2")
	e.addFriendship(e.admin.ID, peer1.ID)
	e.addFriendship(e.admin.ID, peer2.ID)
	conv1 := e.ensureDirect(e.admin.ID, peer1.ID)
	conv2 := e.ensureDirect(e.admin.ID, peer2.ID)

	// 自会话始终最先
	res := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=2", e.adminCookie, nil), http.StatusOK)
	page := chatTestMap(t, res)
	if chatTestNum(page, "total") != 3 || chatTestNum(page, "page") != 1 || chatTestNum(page, "pageSize") != 2 {
		t.Fatalf("page=%+v", page)
	}
	items := chatTestList(t, res, "items")
	if len(items) != 2 || items[0]["self"] != true {
		t.Fatalf("items=%+v", items)
	}
	selfConvID := chatTestStr(items[0], "id")

	// 页码分页不重不漏
	seen := map[string]bool{}
	for p := 1; p <= 2; p++ {
		r := e.expect(e.req(http.MethodGet, fmt.Sprintf("/api/chat/conversations?page=%d&pageSize=2", p), e.adminCookie, nil), http.StatusOK)
		if chatTestNum(chatTestMap(t, r), "page") != int64(p) {
			t.Fatalf("page mismatch")
		}
		for _, item := range chatTestList(t, r, "items") {
			cid := chatTestStr(item, "id")
			if seen[cid] {
				t.Fatalf("duplicate conversation %s", cid)
			}
			seen[cid] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("seen=%v", seen)
	}

	// 游标分页
	seen = map[string]bool{}
	cursorValue := ""
	for guard := 0; guard < 10; guard++ {
		target := "/api/chat/conversations?limit=2"
		if cursorValue != "" {
			target += "&cursor=" + cursorValue
		}
		r := e.expect(e.req(http.MethodGet, target, e.adminCookie, nil), http.StatusOK)
		body := chatTestMap(t, r)
		for _, item := range chatTestList(t, r, "items") {
			cid := chatTestStr(item, "id")
			if seen[cid] {
				t.Fatalf("duplicate cursor conversation %s", cid)
			}
			seen[cid] = true
		}
		next, _ := body["nextCursor"].(string)
		if next == "" {
			cursorValue = ""
			break
		}
		cursorValue = next
	}
	if len(seen) != 3 {
		t.Fatalf("cursor seen=%v", seen)
	}
	badCursor := e.expect(e.req(http.MethodGet, "/api/chat/conversations?cursor=bad-cursor", e.adminCookie, nil), http.StatusBadRequest)
	e.expectProblem(badCursor, http.StatusBadRequest, "CURSOR_INVALID", "")

	// 搜索不含自会话
	searchRes := e.expect(e.req(http.MethodGet, "/api/chat/conversations?q=friend", e.adminCookie, nil), http.StatusOK)
	if chatTestNum(chatTestMap(t, searchRes), "total") != 2 {
		t.Fatalf("search total=%s", searchRes.body)
	}

	// 发送消息、未读与已读
	sent := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+conv1+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "你好朋友",
	}), http.StatusCreated)
	sentMsg := chatTestMap(t, sent)
	if sentMsg["mine"] != true || sentMsg["fromName"] != "管理员" {
		t.Fatalf("sent=%+v", sentMsg)
	}
	peerConv := chatTestFindConversationByPeer(t, e, peer1Cookie, e.admin.ID)
	if chatTestNum(peerConv, "unread") != 1 {
		t.Fatalf("peer unread=%v", peerConv["unread"])
	}
	read := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+conv1+"/read", peer1Cookie, map[string]any{}), http.StatusOK)
	if chatTestNum(chatTestMap(t, read), "read") != 1 {
		t.Fatalf("read=%s", read.body)
	}
	peerConv = chatTestFindConversationByPeer(t, e, peer1Cookie, e.admin.ID)
	if chatTestNum(peerConv, "unread") != 0 {
		t.Fatalf("unread after read=%v", peerConv["unread"])
	}

	// 草稿保存、列表展示、发送后清除
	draft := e.expect(e.req(http.MethodPatch, "/api/chat/conversations/"+conv1+"/draft", e.adminCookie, map[string]any{"content": "还没发"}), http.StatusOK)
	if chatTestStr(chatTestMap(t, draft), "content") != "还没发" {
		t.Fatalf("draft=%s", draft.body)
	}
	gotDraft := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+conv1+"/draft", e.adminCookie, nil), http.StatusOK)
	if chatTestStr(chatTestMap(t, gotDraft), "content") != "还没发" {
		t.Fatalf("get draft=%s", gotDraft.body)
	}
	if conv := chatTestFindConversationByPeer(t, e, e.adminCookie, peer1.ID); chatTestStr(conv, "draft") != "还没发" {
		t.Fatalf("draft in list=%v", conv["draft"])
	}
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+conv1+"/messages", e.adminCookie, map[string]any{"type": "text", "text": "发出去"}), http.StatusCreated)
	gotDraft = e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+conv1+"/draft", e.adminCookie, nil), http.StatusOK)
	if chatTestStr(chatTestMap(t, gotDraft), "content") != "" || chatTestMap(t, gotDraft)["updatedAt"] != nil {
		t.Fatalf("draft after send=%s", gotDraft.body)
	}

	// 置顶单个和批量；文件传输助手跳过/拒绝
	selfPinned := e.expect(e.req(http.MethodPatch, "/api/chat/conversations/"+selfConvID+"/pinned", e.adminCookie, map[string]any{"pinned": true}), http.StatusBadRequest)
	_ = selfPinned
	batchSelf := e.expect(e.req(http.MethodPost, "/api/chat/conversations/batch/pin", e.adminCookie, map[string]any{
		"conversationIds": []string{selfConvID}, "pinned": true,
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, batchSelf), "updated") != 0 {
		t.Fatalf("batch self pin=%s", batchSelf.body)
	}
	pinned := e.expect(e.req(http.MethodPost, "/api/chat/conversations/batch/pin", e.adminCookie, map[string]any{
		"conversationIds": []string{conv1, conv2}, "pinned": true,
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, pinned), "updated") != 2 {
		t.Fatalf("pin batch=%s", pinned.body)
	}
	list := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", e.adminCookie, nil), http.StatusOK)
	items = chatTestList(t, list, "items")
	if items[0]["self"] != true || items[1]["pinned"] != true || items[2]["pinned"] != true {
		t.Fatalf("pinned order=%+v", items)
	}
	unpinned := e.expect(e.req(http.MethodPatch, "/api/chat/conversations/"+conv1+"/pinned", e.adminCookie, map[string]any{"pinned": false}), http.StatusOK)
	if chatTestStr(chatTestMap(t, unpinned), "conversationId") != conv1 {
		t.Fatalf("unpin single=%s", unpinned.body)
	}
	unpinned = e.expect(e.req(http.MethodPatch, "/api/chat/conversations/"+conv2+"/pinned", e.adminCookie, map[string]any{"pinned": false}), http.StatusOK)

	// 批量免打扰（好友和自会话跳过）
	group := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{"name": "免打扰测试群", "memberIds": []string{peer1.ID}}), http.StatusCreated)
	groupID := chatTestStr(chatTestMap(t, group), "id")
	mute := e.expect(e.req(http.MethodPost, "/api/chat/conversations/batch/mute", e.adminCookie, map[string]any{
		"conversationIds": []string{conv1, groupID, selfConvID}, "muted": true,
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, mute), "updated") != 2 {
		t.Fatalf("mute batch=%s", mute.body)
	}
	if conv := chatTestFindConversationByPeer(t, e, e.adminCookie, peer1.ID); conv["muted"] != true {
		t.Fatalf("muted contact=%+v", conv)
	}
	if self := chatTestFindSelfConversation(t, e, e.adminCookie); self["muted"] != false {
		t.Fatalf("self muted=%+v", self)
	}

	// 全部已读
	e.expect(e.req(http.MethodPost, "/api/chat/read/all", e.adminCookie, map[string]any{}), http.StatusOK)
	unread := e.expect(e.req(http.MethodGet, "/api/chat/unread", e.adminCookie, nil), http.StatusOK)
	if chatTestNum(chatTestMap(t, unread), "count") != 0 {
		t.Fatalf("unread=%s", unread.body)
	}
}

func TestChatMessagesRecallClearForwardReplySearch(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("alice_m", "爱丽丝")
	bob, bobCookie := e.createUser("bob_m", "鲍勃")
	e.addFriendship(e.admin.ID, alice.ID)
	e.addFriendship(e.admin.ID, bob.ID)
	convAlice := e.ensureDirect(e.admin.ID, alice.ID)
	convBob := e.ensureDirect(e.admin.ID, bob.ID)
	_ = bobCookie

	send := func(cookie, conv, text string, extra map[string]any) map[string]any {
		body := map[string]any{"type": "text", "text": text}
		for k, v := range extra {
			body[k] = v
		}
		res := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+conv+"/messages", cookie, body), http.StatusCreated)
		return chatTestMap(t, res)
	}
	first := send(e.adminCookie, convAlice, "原始消息", nil)
	if first["replyTo"] != nil {
		t.Fatalf("replyTo should be null: %+v", first)
	}
	reply := send(aliceCookie, convAlice, "收到", map[string]any{"replyToId": chatTestStr(first, "id")})
	replyTo, _ := reply["replyTo"].(map[string]any)
	if replyTo == nil || replyTo["preview"] != "原始消息" || replyTo["recalled"] != false || replyTo["available"] != true {
		t.Fatalf("reply=%+v", reply)
	}

	// 拒绝跨会话/不存在/已撤回回复
	bobMsg := send(e.adminCookie, convBob, "另一个会话", nil)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages", aliceCookie, map[string]any{
		"type": "text", "text": "跨会话回复", "replyToId": chatTestStr(bobMsg, "id"),
	}), http.StatusBadRequest)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages", aliceCookie, map[string]any{
		"type": "text", "text": "不存在", "replyToId": id.New(),
	}), http.StatusBadRequest)

	// 回复消息撤回后引用变已撤回
	mine := send(aliceCookie, convAlice, "要撤回", nil)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/recall", aliceCookie, map[string]any{
		"ids": []string{chatTestStr(mine, "id")},
	}), http.StatusOK)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "回复已撤回", "replyToId": chatTestStr(mine, "id"),
	}), http.StatusBadRequest)

	orig := send(e.adminCookie, convAlice, "稍后撤回", nil)
	reply2 := send(aliceCookie, convAlice, "引用它", map[string]any{"replyToId": chatTestStr(orig, "id")})
	recalledRes := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/recall", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(orig, "id")},
	}), http.StatusOK)
	recalledBody := chatTestMap(t, recalledRes)
	messages, _ := recalledBody["messages"].([]any)
	foundReply := false
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		if chatTestStr(m, "id") == chatTestStr(reply2, "id") {
			foundReply = true
			rt, _ := m["replyTo"].(map[string]any)
			if rt == nil || rt["recalled"] != true {
				t.Fatalf("reply state=%+v", m)
			}
		}
	}
	if !foundReply {
		t.Fatalf("recall response missing reply update: %s", recalledRes.body)
	}

	// 只能撤回自己的，混合时跳过他人
	otherMsg := send(e.adminCookie, convAlice, "admin 的消息", nil)
	denied := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/recall", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(reply2, "id")},
	}), http.StatusOK)
	if skipped := chatTestNum(chatTestMap(t, denied), "skipped"); skipped != 1 {
		t.Fatalf("denied=%s", denied.body)
	}
	mixedAliceMsg := send(aliceCookie, convAlice, "alice 要撤回", nil)
	mixed := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/recall", aliceCookie, map[string]any{
		"ids": []string{chatTestStr(mixedAliceMsg, "id"), chatTestStr(otherMsg, "id")},
	}), http.StatusOK)
	mixedBody := chatTestMap(t, mixed)
	if chatTestNum(mixedBody, "skipped") != 1 {
		t.Fatalf("mixed=%s", mixed.body)
	}
	if recalled, _ := mixedBody["recalled"].([]any); len(recalled) != 1 {
		t.Fatalf("mixed recalled=%v", mixedBody["recalled"])
	}
	// 列表里撤回消息原地变系统提示
	list := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	items := chatTestList(t, list, "items")
	found := false
	for _, item := range items {
		if chatTestStr(item, "id") == chatTestStr(mixedAliceMsg, "id") {
			found = true
			if item["type"] != "system" || item["content"] != "爱丽丝 撤回了一条消息" || item["fromId"] != "" || item["mine"] != false {
				t.Fatalf("recalled item=%+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("recalled message disappeared")
	}

	// 转发丢弃引用
	reply3 := send(aliceCookie, convAlice, "带引用转发", map[string]any{"replyToId": chatTestStr(otherMsg, "id")})
	forward := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/forward", e.adminCookie, map[string]any{
		"toConversationId": convBob, "ids": []string{chatTestStr(reply3, "id")},
	}), http.StatusOK)
	fwdMsgs := chatTestList(t, forward, "messages")
	if len(fwdMsgs) != 1 || fwdMsgs[0]["content"] != "带引用转发" || fwdMsgs[0]["replyTo"] != nil {
		t.Fatalf("forward=%s", forward.body)
	}
	crossForward := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/forward", e.adminCookie, map[string]any{
		"toConversationId": convBob, "ids": []string{chatTestStr(bobMsg, "id")},
	}), http.StatusBadRequest)
	_ = crossForward

	// 搜索关键字与日期范围、after 游标
	search := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?q=原始", e.adminCookie, nil), http.StatusOK)
	searchItems := chatTestList(t, search, "items")
	if len(searchItems) != 1 || searchItems[0]["content"] != "原始消息" {
		t.Fatalf("search=%s", search.body)
	}
	allRes := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	allItems := chatTestList(t, allRes, "items")
	cut := int64(0)
	if len(allItems) > 0 {
		cut = chatTestNum(allItems[0], "createdAt")
	}
	afterRes := e.expect(e.req(http.MethodGet, fmt.Sprintf("/api/chat/conversations/%s/messages?after=%d&limit=200", convAlice, cut), e.adminCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, afterRes, "items") {
		if chatTestNum(item, "createdAt") <= cut {
			t.Fatalf("after returned old item: %+v", item)
		}
	}
	rangeRes := e.expect(e.req(http.MethodGet, fmt.Sprintf("/api/chat/conversations/%s/messages?from=%d&to=%d", convAlice, 1, time.Now().UnixMilli()+1000), e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, rangeRes, "items")) == 0 {
		t.Fatalf("range search empty")
	}

	// 清空只影响自己，双方清空后回收消息
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/clear", e.adminCookie, map[string]any{}), http.StatusOK)
	adminMsgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, adminMsgs, "items")) != 0 {
		t.Fatalf("clear should hide self messages")
	}
	aliceMsgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", aliceCookie, nil), http.StatusOK)
	if len(chatTestList(t, aliceMsgs, "items")) == 0 {
		t.Fatalf("other view should remain")
	}
	fresh := send(aliceCookie, convAlice, "清空后的新消息", nil)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/clear", aliceCookie, map[string]any{}), http.StatusOK)
	// 管理员仍能看到自己清空后的新消息；alice 清空后旧消息已被双方覆盖
	remaining := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	remainingItems := chatTestList(t, remaining, "items")
	if len(remainingItems) != 1 || chatTestStr(remainingItems[0], "id") != chatTestStr(fresh, "id") {
		t.Fatalf("remaining=%s", remaining.body)
	}
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/clear", e.adminCookie, map[string]any{}), http.StatusOK)
	remaining = e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, remaining, "items")) != 0 {
		t.Fatalf("expected all messages swept: %s", remaining.body)
	}
	// 清空后的 sweep 在后台异步执行，稍等回收完成
	var rowCount int
	var sweepErr error
	for attempt := 0; attempt < 100; attempt++ {
		sweepErr = e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE conversation_id = ?", convAlice).Scan(&rowCount)
		if sweepErr == nil && rowCount == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sweepErr != nil || rowCount != 0 {
		t.Fatalf("message row count=%d err=%v", rowCount, sweepErr)
	}

	// 批量上限校验
	tooMany := make([]string, 5001)
	for i := range tooMany {
		tooMany[i] = id.New()
	}
	over := e.req(http.MethodPost, "/api/chat/conversations/"+convAlice+"/messages/recall", aliceCookie, map[string]any{"ids": tooMany})
	e.expectProblem(over, http.StatusBadRequest, "VALIDATION_FAILED", "")

	// 非成员返回 404
	outsider, outsiderCookie := e.createUser("outsider_m", "外人")
	_ = outsider
	e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convAlice+"/messages", outsiderCookie, nil), http.StatusNotFound)
}

func TestChatSelfDeleteAndClear(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	self := chatTestFindSelfConversation(t, e, e.adminCookie)
	convID := chatTestStr(self, "id")

	alice, _ := e.createUser("self_alice", "爱丽丝")
	e.addFriendship(e.admin.ID, alice.ID)
	directID := e.ensureDirect(e.admin.ID, alice.ID)

	send := func(body map[string]any) map[string]any {
		res := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, body), http.StatusCreated)
		return chatTestMap(t, res)
	}
	keepA := send(map[string]any{"type": "text", "text": "保留一"})
	doomed := send(map[string]any{"type": "text", "text": "删掉我"})
	reply := send(map[string]any{"type": "text", "text": "引用它", "replyToId": chatTestStr(doomed, "id")})
	keepB := send(map[string]any{"type": "text", "text": "保留二"})
	_ = keepA

	// 普通会话不能调用彻底删除
	e.expectProblem(e.req(http.MethodPost, "/api/chat/conversations/"+directID+"/messages/delete", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(doomed, "id")},
	}), http.StatusBadRequest, "BAD_REQUEST", "仅文件传输助手支持删除消息")

	// 文件传输助手：删除只移除目标消息，不留系统提示，也不动其他消息
	delRes := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages/delete", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(doomed, "id"), id.New()},
	}), http.StatusOK)
	delBody := chatTestMap(t, delRes)
	if deleted, _ := delBody["deleted"].([]any); len(deleted) != 1 || deleted[0] != chatTestStr(doomed, "id") {
		t.Fatalf("deleted=%v", delBody["deleted"])
	}
	if chatTestNum(delBody, "skipped") != 1 {
		t.Fatalf("skipped=%s", delRes.body)
	}
	updatedReply := false
	for _, raw := range chatTestList(t, delRes, "messages") {
		if chatTestStr(raw, "id") == chatTestStr(reply, "id") {
			updatedReply = true
			if raw["replyTo"] != nil {
				t.Fatalf("reply should be cleared after target delete: %+v", raw)
			}
		}
	}
	if !updatedReply {
		t.Fatalf("missing updated reply: %s", delRes.body)
	}
	convMap, _ := delBody["conversation"].(map[string]any)
	last, _ := convMap["lastMessage"].(map[string]any)
	if last == nil || chatTestStr(last, "id") != chatTestStr(keepB, "id") {
		t.Fatalf("conversation preview=%+v", convMap)
	}
	list := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convID+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	items := chatTestList(t, list, "items")
	if len(items) != 3 {
		t.Fatalf("items=%s", list.body)
	}
	for _, item := range items {
		if chatTestStr(item, "id") == chatTestStr(doomed, "id") || item["type"] == "system" {
			t.Fatalf("deleted message or recall marker remains: %+v", item)
		}
	}
	var removedRows int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE id = ?", chatTestStr(doomed, "id")).Scan(&removedRows); err != nil || removedRows != 0 {
		t.Fatalf("deleted row count=%d err=%v", removedRows, err)
	}

	// 文件传输助手：清空直接删除全部消息行并释放附件引用
	key := e.storeChatBlob(e.admin.ID, chatTestPNG(), "image/png")
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, map[string]any{
		"type": "image", "key": key, "name": "self.png",
	}), http.StatusCreated)
	var refCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'chat' AND blob_hash = ?", key).Scan(&refCount); err != nil || refCount == 0 {
		t.Fatalf("chat refs before clear=%d err=%v", refCount, err)
	}
	clearRes := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages/clear", e.adminCookie, map[string]any{}), http.StatusOK)
	clearBody := chatTestMap(t, clearRes)
	clearedAt := chatTestNum(clearBody, "clearedAt")
	if clearBody["cleared"] != true || clearedAt <= 0 || chatTestStr(clearBody, "clearedId") != "" {
		t.Fatalf("clear response=%s", clearRes.body)
	}
	emptyList := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convID+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, emptyList, "items")) != 0 {
		t.Fatalf("self clear should remove all messages: %s", emptyList.body)
	}
	var rowCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM chat_message WHERE conversation_id = ?", convID).Scan(&rowCount); err != nil || rowCount != 0 {
		t.Fatalf("message rows after self clear=%d err=%v", rowCount, err)
	}
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'chat' AND blob_hash = ?", key).Scan(&refCount); err != nil || refCount != 0 {
		t.Fatalf("chat refs after self clear=%d err=%v", refCount, err)
	}
	afterClear := chatTestFindSelfConversation(t, e, e.adminCookie)
	clearedLast, _ := afterClear["lastMessage"].(map[string]any)
	if clearedLast == nil || clearedLast["content"] != "聊天记录已清空" || chatTestNum(clearedLast, "createdAt") != clearedAt {
		t.Fatalf("self clear preview=%+v", afterClear)
	}
}

func TestChatAttachmentSecurityAndCleanup(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("alice_a", "爱丽丝")
	bob, bobCookie := e.createUser("bob_a", "鲍勃")
	outsider, outsiderCookie := e.createUser("outsider_a", "外人")
	_ = outsider
	e.addFriendship(e.admin.ID, alice.ID)
	e.addFriendship(e.admin.ID, bob.ID)
	group := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{
		"name": "附件群", "memberIds": []string{alice.ID},
	}), http.StatusCreated)
	groupId := chatTestStr(chatTestMap(t, group), "id")

	// 把图片进文件库并登记聊天引用
	key := e.storeChatBlob(e.admin.ID, chatTestPNG(), "image/png")
	oldText := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "入群前的老消息",
	}), http.StatusCreated)
	oldTextMap := chatTestMap(t, oldText)
	oldAttachment := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages", e.adminCookie, map[string]any{
		"type": "image", "key": key, "name": "old.png",
	}), http.StatusCreated)
	oldAttachmentMap := chatTestMap(t, oldAttachment)
	if oldAttachmentMap["thumbUrl"] == "" || oldAttachmentMap["fileUrl"] == "" {
		t.Fatalf("attachment msg=%+v", oldAttachmentMap)
	}

	// bob 入群前看不到历史/附件/引用
	e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupId+"/members", e.adminCookie, map[string]any{
		"userIds": []string{bob.ID},
	}), http.StatusOK)
	bobMsgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupId+"/messages?limit=200", bobCookie, nil), http.StatusOK)
	bobItems := chatTestList(t, bobMsgs, "items")
	for _, item := range bobItems {
		if chatTestStr(item, "id") == chatTestStr(oldTextMap, "id") || chatTestStr(item, "id") == chatTestStr(oldAttachmentMap, "id") {
			t.Fatalf("new member saw old message: %+v", item)
		}
	}
	sawJoin := false
	for _, item := range bobItems {
		if item["type"] == "system" && strings.Contains(chatTestStr(item, "content"), "加入了群聊") {
			sawJoin = true
		}
	}
	if !sawJoin {
		t.Fatalf("missing join system message: %+v", bobItems)
	}
	e.expect(e.req(http.MethodGet, "/api/chat/file/"+key, bobCookie, nil), http.StatusNotFound)
	e.expect(e.req(http.MethodGet, "/api/chat/thumb/"+key, bobCookie, nil), http.StatusNotFound)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages", bobCookie, map[string]any{
		"type": "text", "text": "引用旧消息", "replyToId": chatTestStr(oldTextMap, "id"),
	}), http.StatusBadRequest)

	// 会话列表不会泄露入群前摘要
	bobConvs := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", bobCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, bobConvs, "items") {
		if chatTestStr(item, "id") == groupId {
			lm, _ := item["lastMessage"].(map[string]any)
			if lm != nil && strings.Contains(chatTestStr(lm, "content"), "入群前的老消息") {
				t.Fatalf("last message leaked old content: %+v", lm)
			}
		}
	}

	// 新消息与成员访问附件
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "入群后的新消息",
	}), http.StatusCreated)
	// 之外用户不可访问
	e.expect(e.req(http.MethodGet, "/api/chat/file/"+key, outsiderCookie, nil), http.StatusNotFound)
	e.expect(e.req(http.MethodGet, "/api/chat/thumb/"+key, outsiderCookie, nil), http.StatusNotFound)
	// alice 仍可见旧附件
	fileRes := e.expect(e.req(http.MethodGet, "/api/chat/file/"+key+"?name=old.png", aliceCookie, nil), http.StatusOK)
	if fileRes.header.Get("Content-Type") != "image/png" || !strings.Contains(fileRes.header.Get("Content-Disposition"), "inline") {
		t.Fatalf("file headers=%v", fileRes.header)
	}
	if !bytes.Equal(fileRes.body, chatTestPNG()) {
		t.Fatalf("file content mismatch")
	}
	partial := e.rawReq(http.MethodGet, "/api/chat/file/"+key, aliceCookie, map[string]string{"Range": "bytes=0-7"}, nil)
	if partial.code != http.StatusPartialContent || partial.header.Get("Content-Range") == "" {
		t.Fatalf("range status=%d headers=%v", partial.code, partial.header)
	}
	download := e.expect(e.req(http.MethodGet, "/api/chat/file/"+key+"?name=old.png&download=1", aliceCookie, nil), http.StatusOK)
	if !strings.Contains(download.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download headers=%v", download.header)
	}
	thumbRes := e.expect(e.req(http.MethodGet, "/api/chat/thumb/"+key, aliceCookie, nil), http.StatusOK)
	if ct := thumbRes.header.Get("Content-Type"); ct != "image/png" && ct != "image/jpeg" {
		t.Fatalf("thumb content-type=%q", ct)
	}

	// 未上传者不能凭 hash 引用
	otherKey := e.storeChatBlob(alice.ID, []byte("alice-only-image"), "image/png")
	_ = otherKey
	stolen := e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages", bobCookie, map[string]any{
		"type": "image", "key": otherKey, "name": "stolen.png",
	})
	if stolen.code != http.StatusBadRequest && stolen.code != http.StatusNotFound {
		// bob 不是群成员仍应可发送；这里是不能引用别人上传的 key，应 400
		t.Fatalf("stolen=%d %s", stolen.code, stolen.body)
	}
	e.expectProblem(stolen, http.StatusBadRequest, "BAD_REQUEST", "附件不存在")

	// 撤回附件消息释放引用但保留 blob/磁盘与缩略图
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupId+"/messages/recall", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(oldAttachmentMap, "id")},
	}), http.StatusOK)
	var refCount int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'chat' AND blob_hash = ?", key).Scan(&refCount); err != nil || refCount != 0 {
		t.Fatalf("chat refs after recall=%d err=%v", refCount, err)
	}
	blob, err := e.lib.BlobPath(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := osStat(blob); err != nil {
		t.Fatalf("blob should remain on disk: %v", err)
	}

	// 群头像必须是自己上传的真实常见图片，拒绝伪装 SVG 和他人 blob
	pngAvatar := e.storeChatBlob(e.admin.ID, chatTestPNG(), "image/png")
	createdAvatar := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{
		"name": "头像群", "avatar": pngAvatar,
	}), http.StatusCreated)
	if chatTestStr(chatTestMap(t, createdAvatar), "avatar") != "/api/chat/avatar/"+pngAvatar {
		t.Fatalf("avatar url=%s", createdAvatar.body)
	}
	avatarRes := e.expect(e.req(http.MethodGet, "/api/chat/avatar/"+pngAvatar, e.adminCookie, nil), http.StatusOK)
	if !strings.Contains(avatarRes.header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("avatar headers=%v", avatarRes.header)
	}
	svgKey := e.storeChatBlob(e.admin.ID, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "image/png")
	disguised := e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{"name": "伪装头像群", "avatar": svgKey})
	e.expectProblem(disguised, http.StatusBadRequest, "BAD_REQUEST", "群头像只支持常见图片格式")
	otherPNG := e.storeChatBlob(alice.ID, append(append([]byte{}, chatTestPNG()...), 0x01, 0x02), "image/png")
	stolenAvatar := e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{"name": "越权头像群", "avatar": otherPNG})
	e.expectProblem(stolenAvatar, http.StatusBadRequest, "BAD_REQUEST", "群头像无效")

	// 退群重加后看不到历史与旧附件
	e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupId+"/leave", aliceCookie, map[string]any{}), http.StatusOK)
	e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupId+"/members", e.adminCookie, map[string]any{
		"userIds": []string{alice.ID},
	}), http.StatusOK)
	aliceRejoined := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupId+"/messages?limit=200", aliceCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, aliceRejoined, "items") {
		if chatTestStr(item, "id") == chatTestStr(oldTextMap, "id") {
			t.Fatalf("rejoined member saw old text")
		}
	}
	e.expect(e.req(http.MethodGet, "/api/chat/file/"+key, aliceCookie, nil), http.StatusNotFound)
}

func TestChatNudgeAndGuard(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("alice_n", "爱丽丝")
	e.addFriendship(e.admin.ID, alice.ID)
	convID := e.ensureDirect(e.admin.ID, alice.ID)
	offline := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/nudge", e.adminCookie, map[string]any{}), http.StatusOK)
	if chatTestMap(t, offline)["online"] != false {
		t.Fatalf("offline nudge=%s", offline.body)
	}
	self := chatTestFindSelfConversation(t, e, e.adminCookie)
	selfNudge := e.req(http.MethodPost, "/api/chat/conversations/"+chatTestStr(self, "id")+"/nudge", e.adminCookie, map[string]any{})
	e.expectProblem(selfNudge, http.StatusBadRequest, "BAD_REQUEST", "不能抖自己")
	group := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{"name": "抖动群"}), http.StatusCreated)
	groupNudge := e.req(http.MethodPost, "/api/chat/conversations/"+chatTestStr(chatTestMap(t, group), "id")+"/nudge", e.adminCookie, map[string]any{})
	e.expectProblem(groupNudge, http.StatusBadRequest, "BAD_REQUEST", "群聊不支持抖一抖")
	// 非好友单聊不能发消息/抖动
	stranger, _ := e.createUser("stranger_n", "陌生人")
	strangerConv := e.ensureDirect(e.admin.ID, stranger.ID)
	e.expectProblem(e.req(http.MethodPost, "/api/chat/conversations/"+strangerConv+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "不在好友列表",
	}), http.StatusForbidden, "FORBIDDEN", "你们还不是朋友，请先发送好友申请")
	// 抖一抖冷却槽
	resetChatNudgeGuard()
	now := time.Now().UnixMilli()
	if slot := takeChatNudgeSlot("a", "b", now); !slot.Allowed {
		t.Fatalf("first nudge should be allowed")
	}
	if slot := takeChatNudgeSlot("a", "b", now+1000); slot.Allowed || slot.RetryAfterMs <= 0 {
		t.Fatalf("second nudge should be limited: %+v", slot)
	}
	if slot := takeChatNudgeSlot("a", "b", now+30_000); !slot.Allowed {
		t.Fatalf("nudge after cooldown should be allowed: %+v", slot)
	}
	// 群列表测试后顺便验证 alice 会话可读
	_ = aliceCookie
}

func TestChatFriendsLifecycle(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("fr_alice", "爱丽丝")
	bob, bobCookie := e.createUser("fr_bob", "鲍勃")

	// 搜索排除自己和好友，分页/游标
	search := e.expect(e.req(http.MethodGet, "/api/chat/friends/search", e.adminCookie, nil), http.StatusOK)
	if chatTestNum(chatTestMap(t, search), "total") != 2 {
		t.Fatalf("search total=%s", search.body)
	}
	searchItems := chatTestList(t, search, "items")
	if searchItems[0]["username"] != "fr_alice" || searchItems[1]["username"] != "fr_bob" {
		t.Fatalf("search items=%+v", searchItems)
	}
	page2 := e.expect(e.req(http.MethodGet, "/api/chat/friends/search?page=99&limit=1", e.adminCookie, nil), http.StatusOK)
	p2 := chatTestMap(t, page2)
	if chatTestNum(p2, "page") != 2 {
		t.Fatalf("page2=%s", page2.body)
	}
	c1 := e.expect(e.req(http.MethodGet, "/api/chat/friends/search?limit=1", e.adminCookie, nil), http.StatusOK)
	next, _ := chatTestMap(t, c1)["nextCursor"].(string)
	if next == "" {
		t.Fatalf("missing nextCursor")
	}
	c2 := e.expect(e.req(http.MethodGet, "/api/chat/friends/search?limit=1&cursor="+next, e.adminCookie, nil), http.StatusOK)
	if chatTestList(t, c2, "items")[0]["username"] != "fr_bob" {
		t.Fatalf("cursor second=%s", c2.body)
	}

	// 发起申请 + 通知 + 双方列表 + 重复冲突
	sent := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", aliceCookie, map[string]any{"userId": e.admin.ID}), http.StatusCreated)
	sentMap := chatTestMap(t, sent)
	if sentMap["accepted"] != false || sentMap["friend"] != nil {
		t.Fatalf("send=%s", sent.body)
	}
	reqObj, _ := sentMap["request"].(map[string]any)
	reqID := chatTestStr(reqObj, "id")
	reqUser, _ := reqObj["user"].(map[string]any)
	if chatTestStr(reqUser, "displayName") != "爱丽丝" {
		t.Fatalf("request user=%+v", reqUser)
	}
	var title, body, app, dedupe, refType, refID string
	if err := e.db.SQL.QueryRow(`SELECT title, body, app, dedupe_key, ref_type, ref_id FROM notification
		WHERE user_id = ? AND kind = 'friend' ORDER BY created_at DESC LIMIT 1`, e.admin.ID).
		Scan(&title, &body, &app, &dedupe, &refType, &refID); err != nil {
		t.Fatal(err)
	}
	if title != "爱丽丝 请求添加你为朋友" || app != "chat" || dedupe != "friend-request:"+alice.ID || refType != "friend" || refID != alice.ID {
		t.Fatalf("friend request notification=%q %q %q %q %q %q", title, body, app, dedupe, refType, refID)
	}
	incoming := e.expect(e.req(http.MethodGet, "/api/chat/friends/requests", e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, incoming, "incoming")) != 1 {
		t.Fatalf("incoming=%s", incoming.body)
	}
	outgoing := e.expect(e.req(http.MethodGet, "/api/chat/friends/requests", aliceCookie, nil), http.StatusOK)
	if len(chatTestList(t, outgoing, "outgoing")) != 1 {
		t.Fatalf("outgoing=%s", outgoing.body)
	}
	again := e.req(http.MethodPost, "/api/chat/friends/requests", aliceCookie, map[string]any{"userId": e.admin.ID})
	e.expectProblem(again, http.StatusConflict, "CONFLICT", "好友申请已发送，等待对方确认")
	searchPending := e.expect(e.req(http.MethodGet, "/api/chat/friends/search?q=alice", e.adminCookie, nil), http.StatusOK)
	aliceItem := chatTestList(t, searchPending, "items")[0]
	if aliceItem["relation"] != "pending_in" || chatTestStr(aliceItem, "requestId") != reqID {
		t.Fatalf("pending relation=%+v", aliceItem)
	}

	// 同意申请
	accepted := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests/"+reqID+"/accept", e.adminCookie, map[string]any{}), http.StatusOK)
	accMap := chatTestMap(t, accepted)
	friendObj, _ := accMap["friend"].(map[string]any)
	convObj, _ := accMap["conversation"].(map[string]any)
	convID := chatTestStr(convObj, "id")
	if chatTestStr(friendObj, "id") != alice.ID || chatTestStr(convObj, "type") != "direct" {
		t.Fatalf("accept=%s", accepted.body)
	}
	// 通知已读标记与 accepted 通知
	var acceptedTitle string
	if err := e.db.SQL.QueryRow(`SELECT title FROM notification WHERE user_id = ? AND kind='friend' AND ref_id = ? ORDER BY created_at DESC LIMIT 1`, alice.ID, e.admin.ID).Scan(&acceptedTitle); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(acceptedTitle, "管理员") || !strings.Contains(acceptedTitle, "已同意") {
		t.Fatalf("accepted notification title=%q", acceptedTitle)
	}
	var readCount int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM notification WHERE user_id = ? AND kind='friend' AND ref_id = ? AND read_at IS NOT NULL`, e.admin.ID, alice.ID).Scan(&readCount); err != nil || readCount == 0 {
		t.Fatalf("markRef read count=%d err=%v", readCount, err)
	}

	// 资料关系
	profile := e.expect(e.req(http.MethodGet, "/api/chat/users/"+alice.ID, e.adminCookie, nil), http.StatusOK)
	pm := chatTestMap(t, profile)
	if pm["relation"] != "friend" || pm["self"] != false || chatTestStr(pm, "conversationId") != convID {
		t.Fatalf("profile=%s", profile.body)
	}
	selfProfile := e.expect(e.req(http.MethodGet, "/api/chat/users/"+alice.ID, aliceCookie, nil), http.StatusOK)
	spm := chatTestMap(t, selfProfile)
	if spm["self"] != true || spm["relation"] != "none" || spm["conversationId"] != nil {
		t.Fatalf("self profile=%s", selfProfile.body)
	}
	e.expect(e.req(http.MethodGet, "/api/chat/users/not-a-user", e.adminCookie, nil), http.StatusBadRequest)

	// 备注只影响自己，优先级 remark > group nickname
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+e.admin.ID, aliceCookie, map[string]any{"remark": "老板"}), http.StatusOK)
	aliceContacts := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", aliceCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, aliceContacts, "items") {
		if chatTestStr(item, "peerId") == e.admin.ID {
			if item["displayName"] != "老板" || item["remark"] != "老板" || item["nickname"] == "老板" {
				t.Fatalf("remark contact=%+v", item)
			}
		}
	}
	adminContacts := e.expect(e.req(http.MethodGet, "/api/chat/conversations?pageSize=200", e.adminCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, adminContacts, "items") {
		if chatTestStr(item, "peerId") == alice.ID {
			if item["displayName"] != "爱丽丝" || item["remark"] != "" {
				t.Fatalf("other side remark=%+v", item)
			}
		}
	}

	// 好友勿扰通知 silent
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+alice.ID+"/muted", e.adminCookie, map[string]any{"muted": true}), http.StatusOK)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", aliceCookie, map[string]any{
		"type": "text", "text": "勿扰测试消息",
	}), http.StatusCreated)
	var payloadText string
	if err := e.db.SQL.QueryRow(`SELECT payload FROM notification WHERE user_id = ? AND kind='chat' AND ref_id = ? ORDER BY created_at DESC LIMIT 1`, e.admin.ID, convID).Scan(&payloadText); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(payloadText), &payload)
	if payload["silent"] != true {
		t.Fatalf("muted payload=%v", payload)
	}
	// 通知标题展示备注（管理员是发送方，alice 的备注不影响 admin 收到的通知）
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+alice.ID+"/muted", e.adminCookie, map[string]any{"muted": false}), http.StatusOK)

	// 删除好友：双方关系解除，会话与历史清空；重新加好友得到新会话
	removed := e.expect(e.req(http.MethodDelete, "/api/chat/friends/"+alice.ID, e.adminCookie, map[string]any{}), http.StatusOK)
	if chatTestMap(t, removed)["removed"] != true {
		t.Fatalf("remove=%s", removed.body)
	}
	e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, nil), http.StatusNotFound)
	_ = bob
	_ = bobCookie

	// 拒绝与撤回
	bobReq := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", bobCookie, map[string]any{"userId": e.admin.ID}), http.StatusCreated)
	bobReqID := chatTestStr(chatTestMap(t, bobReq)["request"].(map[string]any), "id")
	e.expect(e.req(http.MethodPost, "/api/chat/friends/requests/"+bobReqID+"/reject", e.adminCookie, map[string]any{}), http.StatusOK)
	afterReject := e.expect(e.req(http.MethodGet, "/api/chat/friends/requests", e.adminCookie, nil), http.StatusOK)
	if len(chatTestList(t, afterReject, "incoming")) != 0 {
		t.Fatalf("rejected still pending")
	}
	bobAgain := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", bobCookie, map[string]any{"userId": e.admin.ID}), http.StatusCreated)
	bobAgainID := chatTestStr(chatTestMap(t, bobAgain)["request"].(map[string]any), "id")
	e.expect(e.req(http.MethodDelete, "/api/chat/friends/requests/"+bobAgainID, bobCookie, map[string]any{}), http.StatusOK)

	// 反向申请自动接受
	aliceReq := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", aliceCookie, map[string]any{"userId": bob.ID}), http.StatusCreated)
	aliceReqID := chatTestStr(chatTestMap(t, aliceReq)["request"].(map[string]any), "id")
	auto := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", bobCookie, map[string]any{"userId": alice.ID}), http.StatusCreated)
	autoMap := chatTestMap(t, auto)
	if autoMap["accepted"] != true || autoMap["request"] != nil || autoMap["friend"] == nil || autoMap["conversation"] == nil {
		t.Fatalf("auto accept=%s", auto.body)
	}
	var reqStatus string
	if err := e.db.SQL.QueryRow("SELECT status FROM friend_request WHERE id = ?", aliceReqID).Scan(&reqStatus); err != nil || reqStatus != "accepted" {
		t.Fatalf("alice request status=%q err=%v", reqStatus, err)
	}

	// 过期申请静默过期、清理逻辑
	freshReq := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", bobCookie, map[string]any{"userId": e.admin.ID}), http.StatusCreated)
	freshID := chatTestStr(chatTestMap(t, freshReq)["request"].(map[string]any), "id")
	stale := time.Now().UnixMilli() - (chatFriendRequestTTLDays+1)*chatDayMs
	if _, err := e.db.SQL.Exec("UPDATE friend_request SET created_at = ? WHERE id = ?", stale, freshID); err != nil {
		t.Fatal(err)
	}
	expiredList := e.expect(e.req(http.MethodGet, "/api/chat/friends/requests", e.adminCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, expiredList, "incoming") {
		if chatTestStr(item, "id") == freshID {
			t.Fatalf("expired request listed")
		}
	}
	expiredAccept := e.req(http.MethodPost, "/api/chat/friends/requests/"+freshID+"/accept", e.adminCookie, map[string]any{})
	e.expectProblem(expiredAccept, http.StatusNotFound, "NOT_FOUND", "好友申请不存在或已处理")
	if err := e.db.SQL.QueryRow("SELECT status FROM friend_request WHERE id = ?", freshID).Scan(&reqStatus); err != nil || reqStatus != "cancelled" {
		t.Fatalf("expired status=%q err=%v", reqStatus, err)
	}
	cleaned, err := e.state.cleanupExpiredFriendRequests(context.Background())
	if err != nil || cleaned < 0 {
		t.Fatalf("cleanup=%d err=%v", cleaned, err)
	}
	// 终态超过 90 天删除
	if _, err := e.db.SQL.Exec("UPDATE friend_request SET updated_at = ? WHERE id = ?", stale-100*chatDayMs, freshID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.state.cleanupExpiredFriendRequests(context.Background()); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := e.db.SQL.QueryRow("SELECT COUNT(*) FROM friend_request WHERE id = ?", freshID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("finished request remaining=%d err=%v", remaining, err)
	}

	// 批量免打扰/批量删除
	bobReq2 := e.expect(e.req(http.MethodPost, "/api/chat/friends/requests", bobCookie, map[string]any{"userId": e.admin.ID}), http.StatusCreated)
	bobReq2ID := chatTestStr(chatTestMap(t, bobReq2)["request"].(map[string]any), "id")
	// 先清理 alice-bob 关系，避免干扰
	_ = bobReq2ID
	batchMute := e.expect(e.req(http.MethodPost, "/api/chat/friends/batch-mute", e.adminCookie, map[string]any{
		"friendIds": []string{alice.ID, bob.ID}, "muted": true,
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, batchMute), "updated") != 0 { // admin 当前没有好友
		t.Fatalf("batch mute updated=%s", batchMute.body)
	}
	batchDel := e.expect(e.req(http.MethodPost, "/api/chat/friends/batch-delete", e.adminCookie, map[string]any{
		"friendIds": []string{alice.ID},
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, batchDel), "removed") != 0 {
		t.Fatalf("batch delete non-friend should be 0: %s", batchDel.body)
	}
}

func TestChatGroupsCRUDNicknamesLimitsHistory(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("gr_alice", "爱丽丝")
	bob, bobCookie := e.createUser("gr_bob", "鲍勃")
	carol, _ := e.createUser("gr_carol", "卡罗尔")
	e.addFriendship(e.admin.ID, alice.ID)
	e.addFriendship(e.admin.ID, bob.ID)
	e.addFriendship(e.admin.ID, carol.ID)
	e.addFriendship(alice.ID, carol.ID)

	// 动态配置
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Chat.GroupMembers = 3
		cfg.Limits.Chat.Groups = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	usersRes := e.expect(e.req(http.MethodGet, "/api/chat/groups/users", e.adminCookie, nil), http.StatusOK)
	if chatTestNum(chatTestMap(t, usersRes), "maxMembers") != 3 {
		t.Fatalf("maxMembers=%s", usersRes.body)
	}
	// 超过群成员上限
	over := e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{
		"name": "超过上限", "memberIds": []string{alice.ID, bob.ID, carol.ID},
	})
	e.expectProblem(over, http.StatusBadRequest, "BAD_REQUEST", "群成员不能超过 3 人")
	// 建群数量上限
	first := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{
		"name": "测试群", "memberIds": []string{alice.ID, bob.ID},
	}), http.StatusCreated)
	firstMap := chatTestMap(t, first)
	groupID := chatTestStr(firstMap, "id")
	if firstMap["role"] != "owner" || chatTestNum(firstMap, "memberCount") != 3 {
		t.Fatalf("created group=%+v", firstMap)
	}
	second := e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{"name": "第二个群"})
	e.expectProblem(second, http.StatusBadRequest, "BAD_REQUEST", "建群数量已达上限（1）")

	// 群详情、成员、候选
	detail := e.expect(e.req(http.MethodGet, "/api/chat/groups/"+groupID, e.adminCookie, nil), http.StatusOK)
	detailMap := chatTestMap(t, detail)
	if chatTestNum(detailMap, "maxMembers") != 3 || len(chatTestList(t, detail, "members")) != 3 {
		t.Fatalf("detail=%s", detail.body)
	}
	candidates := e.expect(e.req(http.MethodGet, "/api/chat/groups/"+groupID+"/candidates", aliceCookie, nil), http.StatusOK)
	candItems := chatTestList(t, candidates, "items")
	if len(candItems) != 1 || chatTestStr(candItems[0], "id") != carol.ID {
		t.Fatalf("candidates=%s", candidates.body)
	}
	// 普通成员不能邀请成员
	memberInvite := e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/members", aliceCookie, map[string]any{
		"userIds": []string{carol.ID},
	})
	e.expectProblem(memberInvite, http.StatusForbidden, "FORBIDDEN", "只有群主可以邀请成员")
	// 群满后邀请失败（群主邀请）
	overflow := e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/members", e.adminCookie, map[string]any{
		"userIds": []string{carol.ID},
	})
	e.expectProblem(overflow, http.StatusBadRequest, "BAD_REQUEST", "群成员不能超过 3 人")
	// 非群主不能改群资料
	forbidden := e.req(http.MethodPatch, "/api/chat/groups/"+groupID, aliceCookie, map[string]any{"name": "改名"})
	e.expectProblem(forbidden, http.StatusForbidden, "FORBIDDEN", "只有群主可以修改群资料")
	// 群主改名写系统消息
	renamed := e.expect(e.req(http.MethodPatch, "/api/chat/groups/"+groupID, e.adminCookie, map[string]any{
		"name": "改名后的群", "announcement": "  公告内容  ",
	}), http.StatusOK)
	renamedMap := chatTestMap(t, renamed)
	if renamedMap["name"] != "改名后的群" || renamedMap["announcement"] != "公告内容" {
		t.Fatalf("renamed=%s", renamed.body)
	}
	msgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages?limit=200", aliceCookie, nil), http.StatusOK)
	items := chatTestList(t, msgs, "items")
	foundRename := false
	for _, item := range items {
		if item["type"] == "system" && item["content"] == "管理员 将群名修改为「改名后的群」" {
			foundRename = true
		}
	}
	if !foundRename {
		t.Fatalf("missing rename system message: %+v", items)
	}

	// 群昵称权限与展示名优先级
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+alice.ID, e.adminCookie, map[string]any{"remark": ""}), http.StatusOK)
	mine := e.expect(e.req(http.MethodPatch, "/api/chat/groups/"+groupID+"/members/me", aliceCookie, map[string]any{"nickname": "  小爱  "}), http.StatusOK)
	mineMap := chatTestMap(t, mine)
	if mineMap["nickname"] != "小爱" || mineMap["displayName"] != "小爱" {
		t.Fatalf("nickname self=%s", mine.body)
	}
	bobEditAlice := e.req(http.MethodPatch, "/api/chat/groups/"+groupID+"/members/"+alice.ID, bobCookie, map[string]any{"nickname": "乱改"})
	e.expectProblem(bobEditAlice, http.StatusForbidden, "FORBIDDEN", "只有群主可以修改其他成员的群昵称")
	ownerEditBob := e.expect(e.req(http.MethodPatch, "/api/chat/groups/"+groupID+"/members/"+bob.ID, e.adminCookie, map[string]any{"nickname": "小博"}), http.StatusOK)
	if chatTestMap(t, ownerEditBob)["nickname"] != "小博" {
		t.Fatalf("owner edit=%s", ownerEditBob.body)
	}
	tooLong := e.req(http.MethodPatch, "/api/chat/groups/"+groupID+"/members/me", aliceCookie, map[string]any{"nickname": strings.Repeat("a", 33)})
	e.expectProblem(tooLong, http.StatusBadRequest, "VALIDATION_FAILED", "")

	// 好友备注优先于群昵称：admin 给 alice 备注 老板
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+alice.ID, e.adminCookie, map[string]any{"remark": "老板"}), http.StatusOK)
	adminDetail := e.expect(e.req(http.MethodGet, "/api/chat/groups/"+groupID, e.adminCookie, nil), http.StatusOK)
	for _, member := range chatTestList(t, adminDetail, "members") {
		if chatTestStr(member, "userId") == alice.ID {
			if member["displayName"] != "老板" || member["nickname"] != "小爱" {
				t.Fatalf("member display priority=%+v", member)
			}
		}
	}
	bobDetail := e.expect(e.req(http.MethodGet, "/api/chat/groups/"+groupID, bobCookie, nil), http.StatusOK)
	for _, member := range chatTestList(t, bobDetail, "members") {
		if chatTestStr(member, "userId") == alice.ID {
			if member["displayName"] != "小爱" {
				t.Fatalf("bob views alice=%+v", member)
			}
		}
	}
	sent := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupID+"/messages", aliceCookie, map[string]any{
		"type": "text", "text": "群里的消息",
	}), http.StatusCreated)
	sentMap := chatTestMap(t, sent)
	if sentMap["fromName"] != "小爱" {
		t.Fatalf("alice sent=%s", sent.body)
	}
	adminMsgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, adminMsgs, "items") {
		if chatTestStr(item, "id") == chatTestStr(sentMap, "id") && item["fromName"] != "老板" {
			t.Fatalf("admin should see remark: %+v", item)
		}
	}
	bobMsgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages?limit=200", bobCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, bobMsgs, "items") {
		if chatTestStr(item, "id") == chatTestStr(sentMap, "id") && item["fromName"] != "小爱" {
			t.Fatalf("bob should see group nickname: %+v", item)
		}
	}
	// 撤回按查看者解析
	toRecall := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupID+"/messages", aliceCookie, map[string]any{
		"type": "text", "text": "要撤回",
	}), http.StatusCreated)
	recallRes := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+groupID+"/messages/recall", aliceCookie, map[string]any{
		"ids": []string{chatTestStr(chatTestMap(t, toRecall), "id")},
	}), http.StatusOK)
	recallMsgs := chatTestList(t, recallRes, "messages")
	if len(recallMsgs) == 0 || recallMsgs[0]["content"] != "小爱 撤回了一条消息" {
		t.Fatalf("alice recall=%s", recallRes.body)
	}
	adminMsgs = e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	for _, item := range chatTestList(t, adminMsgs, "items") {
		if chatTestStr(item, "id") == chatTestStr(chatTestMap(t, toRecall), "id") && item["content"] != "老板 撤回了一条消息" {
			t.Fatalf("admin recall view=%+v", item)
		}
	}

	// 邀请任意活跃成员可执行：先移除 bob 腾位置，再由群主邀请 carol
	removedBob := e.expect(e.req(http.MethodDelete, "/api/chat/groups/"+groupID+"/members/"+bob.ID, e.adminCookie, map[string]any{}), http.StatusOK)
	if chatTestMap(t, removedBob)["removed"] != true {
		t.Fatalf("remove bob=%s", removedBob.body)
	}
	// 被移除成员看不到会话
	e.expect(e.req(http.MethodGet, "/api/chat/groups/"+groupID, bobCookie, nil), http.StatusNotFound)
	added := e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/members", e.adminCookie, map[string]any{
		"userIds": []string{carol.ID},
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, added), "added") != 1 {
		t.Fatalf("add carol=%s", added.body)
	}
	// 转让群主 / 群主退出限制 / 解散
	ownerLeave := e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/leave", e.adminCookie, map[string]any{})
	e.expectProblem(ownerLeave, http.StatusBadRequest, "BAD_REQUEST", "群主需要先转让群主或解散群聊")
	transferred := e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/transfer", e.adminCookie, map[string]any{"userId": alice.ID}), http.StatusOK)
	if chatTestStr(chatTestMap(t, transferred), "ownerId") != alice.ID {
		t.Fatalf("transfer=%s", transferred.body)
	}
	oldOwnerLeave := e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/leave", e.adminCookie, map[string]any{}), http.StatusOK)
	if chatTestMap(t, oldOwnerLeave)["left"] != true {
		t.Fatalf("leave=%s", oldOwnerLeave.body)
	}
	dissolved := e.expect(e.req(http.MethodPost, "/api/chat/groups/"+groupID+"/dissolve", aliceCookie, map[string]any{}), http.StatusOK)
	if chatTestMap(t, dissolved)["dissolved"] != true {
		t.Fatalf("dissolve=%s", dissolved.body)
	}
	e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages", aliceCookie, nil), http.StatusNotFound)
}

func TestChatConversationPreviewRecallClearAndGroupUsersCursor(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, _ := e.createUser("pv_alice", "爱丽丝")
	bob, _ := e.createUser("pv_bob", "鲍勃")
	e.addFriendship(e.admin.ID, alice.ID)
	e.addFriendship(e.admin.ID, bob.ID)
	convID := e.ensureDirect(e.admin.ID, alice.ID)
	// 预先占位其他会话，使目标会话不在最前也可验证位置不变
	e.ensureDirect(e.admin.ID, bob.ID)

	before := chatTestFindConversationByPeer(t, e, e.adminCookie, alice.ID)
	first := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "第一条",
	}), http.StatusCreated)
	second := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "第二条",
	}), http.StatusCreated)
	_ = first
	secondMap := chatTestMap(t, second)
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages/recall", e.adminCookie, map[string]any{
		"ids": []string{chatTestStr(secondMap, "id")},
	}), http.StatusOK)
	afterRecall := chatTestFindConversationByPeer(t, e, e.adminCookie, alice.ID)
	last, _ := afterRecall["lastMessage"].(map[string]any)
	if last == nil || chatTestStr(last, "id") != chatTestStr(secondMap, "id") || last["type"] != "system" ||
		!strings.HasSuffix(chatTestStr(last, "content"), "撤回了一条消息") ||
		chatTestNum(last, "createdAt") != chatTestNum(secondMap, "createdAt") {
		t.Fatalf("recalled preview=%+v", afterRecall)
	}
	_ = before
	beforeAt := chatTestNum(last, "createdAt")
	// 清空后保留清空提示与原时间
	e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages/clear", e.adminCookie, map[string]any{}), http.StatusOK)
	afterClear := chatTestFindConversationByPeer(t, e, e.adminCookie, alice.ID)
	lastAfter, _ := afterClear["lastMessage"].(map[string]any)
	if lastAfter == nil || lastAfter["content"] != "聊天记录已清空" || chatTestNum(lastAfter, "createdAt") != beforeAt {
		t.Fatalf("clear preview=%+v", afterClear)
	}

	// 建群/候选用户游标分页
	u1 := e.expect(e.req(http.MethodGet, "/api/chat/groups/users?limit=1", e.adminCookie, nil), http.StatusOK)
	u1Map := chatTestMap(t, u1)
	u1Items := chatTestList(t, u1, "items")
	next, _ := u1Map["nextCursor"].(string)
	if len(u1Items) != 1 || u1Items[0]["username"] != "pv_alice" || next == "" || chatTestNum(u1Map, "total") != 2 {
		t.Fatalf("group users page1=%s", u1.body)
	}
	u2 := e.expect(e.req(http.MethodGet, "/api/chat/groups/users?limit=1&cursor="+next, e.adminCookie, nil), http.StatusOK)
	u2Items := chatTestList(t, u2, "items")
	if len(u2Items) != 1 || u2Items[0]["username"] != "pv_bob" || chatTestMap(t, u2)["nextCursor"] != nil {
		t.Fatalf("group users page2=%s", u2.body)
	}
	// 群成员昵称与好友备注展示优先级
	group := e.expect(e.req(http.MethodPost, "/api/chat/groups", e.adminCookie, map[string]any{
		"name": "优先级群", "memberIds": []string{alice.ID},
	}), http.StatusCreated)
	groupID := chatTestStr(chatTestMap(t, group), "id")
	e.expect(e.req(http.MethodPatch, "/api/chat/groups/"+groupID+"/members/me", e.adminCookie, map[string]any{"nickname": "群主大人"}), http.StatusOK)
	e.expect(e.req(http.MethodPatch, "/api/chat/friends/"+alice.ID, e.adminCookie, map[string]any{"remark": ""}), http.StatusOK)
	e.expect(e.req(http.MethodPatch, "/api/chat/groups/"+groupID, e.adminCookie, map[string]any{"name": "改名群"}), http.StatusOK)
	// admin 群昵称同步展示在系统消息
	msgs := e.expect(e.req(http.MethodGet, "/api/chat/conversations/"+groupID+"/messages?limit=200", e.adminCookie, nil), http.StatusOK)
	foundRename := false
	for _, item := range chatTestList(t, msgs, "items") {
		if item["type"] == "system" && strings.Contains(chatTestStr(item, "content"), "将群名修改为「改名群」") {
			foundRename = true
		}
	}
	if !foundRename {
		t.Fatalf("missing group rename system message")
	}
}

func TestChatUploadIntegrationAndRealtimeHooks(t *testing.T) {
	e := chatTestNewEnv(t, nil)
	alice, aliceCookie := e.createUser("alice_u", "爱丽丝")
	e.addFriendship(e.admin.ID, alice.ID)
	convID := e.ensureDirect(e.admin.ID, alice.ID)

	// 通过 uploads 接口上传并直接发送到会话
	data := chatTestPNG()
	initRes := e.expect(e.req(http.MethodPost, "/api/uploads", e.adminCookie, map[string]any{
		"purpose": "chat", "kind": "image", "name": "pic.png", "mime": "image/png",
		"size": len(data), "conversationId": convID,
	}), http.StatusCreated)
	uploadID := chatTestStr(chatTestMap(t, initRes), "id")
	e.expect(e.rawReq(http.MethodPatch, "/api/uploads/"+uploadID+"?offset=0", e.adminCookie, map[string]string{"Content-Type": "application/octet-stream"}, data), http.StatusOK)
	e.hooks.reset()
	completed := e.expect(e.req(http.MethodPost, "/api/uploads/"+uploadID+"/complete", e.adminCookie, nil), http.StatusOK)
	completedMap := chatTestMap(t, completed)
	msg, _ := completedMap["message"].(map[string]any)
	if msg == nil || chatTestStr(msg, "id") != uploadID || msg["type"] != "image" || msg["mine"] != true {
		t.Fatalf("upload complete=%s", completed.body)
	}
	// 实时事件：发送者与接收者都收到 message 事件，mine 分别计算
	toUser, _ := e.hooks.snapshot()
	foundAdmin, foundAlice := false, false
	for _, rec := range toUser {
		if rec.Topic != "chat" {
			continue
		}
		m, _ := rec.Data.(map[string]any)
		if m == nil || m["kind"] != nil || m["message"] == nil {
			continue
		}
		pm, _ := m["message"].(map[string]any)
		if rec.UserID == e.admin.ID && pm["mine"] == true && chatTestStr(pm, "id") == uploadID {
			foundAdmin = true
		}
		if rec.UserID == alice.ID && pm["mine"] == false && chatTestStr(pm, "id") == uploadID {
			foundAlice = true
		}
	}
	if !foundAdmin || !foundAlice {
		t.Fatalf("message events admin=%v alice=%v recs=%+v", foundAdmin, foundAlice, toUser)
	}
	// 上传重试幂等
	retried := e.expect(e.req(http.MethodPost, "/api/uploads/"+uploadID+"/complete", e.adminCookie, nil), http.StatusOK)
	if rmsg, _ := chatTestMap(t, retried)["message"].(map[string]any); rmsg == nil || chatTestStr(rmsg, "id") != uploadID {
		t.Fatalf("upload retry=%s", retried.body)
	}
	// 发送普通消息实时事件 & 撤回事件按查看者解析
	e.hooks.reset()
	sent := e.expect(e.req(http.MethodPost, "/api/chat/conversations/"+convID+"/messages", e.adminCookie, map[string]any{
		"type": "text", "text": "实时消息",
	}), http.StatusCreated)
	_ = sent
	toUser, _ = e.hooks.snapshot()
	aliceEventMineFalse := false
	for _, rec := range toUser {
		if rec.UserID == alice.ID && rec.Topic == "chat" {
			if m, ok := rec.Data.(map[string]any); ok {
				if pm, ok := m["message"].(map[string]any); ok && pm["mine"] == false {
					aliceEventMineFalse = true
				}
			}
		}
	}
	if !aliceEventMineFalse {
		t.Fatalf("missing receiver message event")
	}

	// 未读批量已读事件
	e.hooks.reset()
	readBatch := e.expect(e.req(http.MethodPost, "/api/chat/read/batch", aliceCookie, map[string]any{
		"conversationIds": []string{convID},
	}), http.StatusOK)
	if chatTestNum(chatTestMap(t, readBatch), "conversations") != 1 {
		t.Fatalf("read batch=%s", readBatch.body)
	}
	toUser, _ = e.hooks.snapshot()
	if len(toUser) == 0 || toUser[0].Topic != "chat" {
		t.Fatalf("missing read event: %+v", toUser)
	}
	_ = alice
}
