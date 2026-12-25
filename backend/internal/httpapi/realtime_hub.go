package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/web"
)

const (
	realtimeHistorySize           = 500
	realtimeMaxBufferedBytes      = 1024 * 1024
	realtimeMaxConnectionsPerUser = 10
	realtimeMaxTopicsPerClient    = 50
	realtimeMaxTopicsPerMessage   = 20
	realtimeMaxReplayEvents       = 200
	realtimeMaxTopicLength        = 128
	realtimeMaxMessageBytes       = 64 * 1024
	realtimeSendQueueSize         = 256
	realtimeWriteWait             = 10 * time.Second
	realtimeCloseFallbackDelay    = 250 * time.Millisecond
	realtimeShutdownWait          = 500 * time.Millisecond
	realtimeDefaultHeartbeat      = 30 * time.Second
)

// realtimeHeartbeatInterval 可在测试中调小以验证心跳/会话失效逻辑。
var realtimeHeartbeatInterval = realtimeDefaultHeartbeat

type realtimeDevice struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Volume float64 `json:"volume"`
	Rate   float64 `json:"rate"`
}

type realtimeHavenMessage struct {
	T          string   `json:"t"`
	ConnID     string   `json:"connId"`
	ServerTime int64    `json:"serverTime"`
	Topics     []string `json:"topics"`
	BuildID    *string  `json:"buildId"`
}

type realtimeEventMessage struct {
	T     string `json:"t"`
	Topic string `json:"topic"`
	Seq   int64  `json:"seq"`
	Ts    int64  `json:"ts"`
	Data  any    `json:"data"`
}

type realtimePongMessage struct {
	T  string `json:"t"`
	ID any    `json:"id,omitempty"`
}

type realtimeResyncMessage struct {
	T      string   `json:"t"`
	Topics []string `json:"topics"`
}

type realtimeByeMessage struct {
	T      string `json:"t"`
	Reason string `json:"reason"`
}

type realtimeHistoryEntry struct {
	seq int64
	raw []byte
}

type realtimeCloseDirective struct {
	bye    []byte
	code   int
	reason string
}

type realtimeClient struct {
	id           string
	userID       string
	sessionID    string
	expiresAt    atomic.Int64
	conn         *websocket.Conn
	out          chan []byte
	ctrl         chan realtimeCloseDirective
	stop         chan struct{}
	stopOnce     sync.Once
	writerDone   chan struct{}
	removed      atomic.Bool
	alive        atomic.Bool
	pendingBytes atomic.Int64
	closeQueued  atomic.Bool

	// 以下字段受 hub.mu 保护。
	topics     map[string]struct{}
	topicOrder []string
	device     *realtimeDevice
}

type realtimeDetachInfo struct {
	detached    bool
	userID      string
	lastForUser bool
	hadDevice   bool
}

type realtimeEviction struct {
	client *realtimeClient
	info   realtimeDetachInfo
}

type realtimeHub struct {
	state *serverState

	mu           sync.Mutex
	clients      map[string]*realtimeClient
	byUser       map[string][]*realtimeClient
	history      map[string][]realtimeHistoryEntry
	sequence     int64
	shuttingDown bool
	shutdownDone bool
	presenceHook func(userID string, online bool)

	heartbeatStarted bool
	stopCh           chan struct{}
	wg               sync.WaitGroup
}

func newRealtimeHub(state *serverState) *realtimeHub {
	return &realtimeHub{
		state:   state,
		clients: make(map[string]*realtimeClient),
		byUser:  make(map[string][]*realtimeClient),
		history: make(map[string][]realtimeHistoryEntry),
		stopCh:  make(chan struct{}),
	}
}

func realtimeMustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return data
}

func realtimeFiniteNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

func realtimeNormalizeTopics(raw any) []string {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	limit := len(arr)
	if limit > realtimeMaxTopicsPerMessage {
		limit = realtimeMaxTopicsPerMessage
	}
	out := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for i := 0; i < limit; i++ {
		item, ok := arr[i].(string)
		if !ok {
			continue
		}
		topic := strings.TrimSpace(item)
		if topic == "" || jsLength(topic) > realtimeMaxTopicLength {
			continue
		}
		if _, exists := seen[topic]; exists {
			continue
		}
		seen[topic] = struct{}{}
		out = append(out, topic)
	}
	return out
}

func realtimeOriginAllowed(r *http.Request) bool {
	if r == nil {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	host := strings.ToLower(strings.TrimSpace(r.Host))
	if host == "" {
		return false
	}
	return originHostMatches(origin, host)
}

func realtimeSanitizeCloseReason(reason string) string {
	const maxCloseReasonBytes = 123
	if len(reason) <= maxCloseReasonBytes {
		return reason
	}
	for len(reason) > maxCloseReasonBytes {
		_, size := utf8.DecodeLastRuneInString(reason)
		if size <= 0 {
			return ""
		}
		reason = reason[:len(reason)-size]
	}
	return reason
}

func (s *serverState) realtimeBuildID() *string {
	if s == nil {
		return nil
	}
	build := web.CurrentWebBuild(s.env.PublicDir)
	if build == nil {
		return nil
	}
	buildID := build.ID
	return &buildID
}

func (s *serverState) registerRealtimeRoutes(engine *gin.Engine) {
	if s == nil || engine == nil {
		return
	}
	engine.GET("/ws", s.handleRealtimeWS)
}

func (s *serverState) setPresenceChangeHook(fn func(userID string, online bool)) {
	if s == nil || s.realtime == nil {
		return
	}
	s.realtime.mu.Lock()
	s.realtime.presenceHook = fn
	s.realtime.mu.Unlock()
}

func (s *serverState) isUserOnline(userID string) bool {
	if s == nil || s.realtime == nil {
		return false
	}
	return s.realtime.isUserOnline(userID)
}

func (s *serverState) onlineUserIDs() []string {
	if s == nil || s.realtime == nil {
		return nil
	}
	return s.realtime.onlineUserIDs()
}

func (s *serverState) onlineCount() int {
	if s == nil || s.realtime == nil {
		return 0
	}
	return s.realtime.onlineCount()
}

func (s *serverState) isUserConnection(userID, connID string) bool {
	if s == nil || s.realtime == nil {
		return false
	}
	return s.realtime.isUserConnection(userID, connID)
}

func (s *serverState) publish(topic string, data any) {
	if s == nil || s.realtime == nil {
		return
	}
	s.realtime.emitEvent(topic, data, nil, "", "")
}

func (s *serverState) publishToUser(userID, topic string, data any, excludeConnID string) {
	if s == nil || s.realtime == nil {
		return
	}
	targets := map[string]struct{}{userID: {}}
	s.realtime.emitEvent(topic, data, targets, excludeConnID, "")
}

func (s *serverState) publishToUsers(userIDs []string, topic string, data any, excludeConnID string) {
	if s == nil || s.realtime == nil {
		return
	}
	targets := make(map[string]struct{}, len(userIDs))
	for _, userID := range userIDs {
		targets[userID] = struct{}{}
	}
	s.realtime.emitEvent(topic, data, targets, excludeConnID, "")
}

func (s *serverState) publishToUserExceptSession(userID, topic string, data any, excludeSessionID string) {
	if s == nil || s.realtime == nil {
		return
	}
	targets := map[string]struct{}{userID: {}}
	s.realtime.emitEvent(topic, data, targets, "", excludeSessionID)
}

func (s *serverState) closeRealtimeConnections(userID, reason string) {
	if s == nil || s.realtime == nil {
		return
	}
	if reason == "" {
		reason = "account changed"
	}
	s.realtime.closeUserConnections(userID, reason)
}

func (s *serverState) closeRealtimeSession(sessionID, reason string) {
	if s == nil || s.realtime == nil {
		return
	}
	if reason == "" {
		reason = "session revoked"
	}
	s.realtime.closeSessionConnections(sessionID, reason)
}

func (s *serverState) closeRealtimeOtherSessions(userID, keepSessionID, reason string) {
	if s == nil || s.realtime == nil {
		return
	}
	if reason == "" {
		reason = "session revoked"
	}
	s.realtime.closeOtherSessionConnections(userID, keepSessionID, reason)
}

func (s *serverState) shutdownRealtime(reason string) {
	if s == nil || s.realtime == nil {
		return
	}
	if reason == "" {
		reason = "shutdown"
	}
	s.realtime.shutdown(reason)
	s.stopPresenceNotifications()
}

func (h *realtimeHub) isUserOnline(userID string) bool {
	if h == nil || userID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.byUser[userID]) > 0
}

func (h *realtimeHub) onlineUserIDs() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	out := make([]string, 0, len(h.byUser))
	for userID, list := range h.byUser {
		if len(list) > 0 {
			out = append(out, userID)
		}
	}
	h.mu.Unlock()
	sort.Strings(out)
	return out
}

func (h *realtimeHub) onlineCount() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *realtimeHub) isUserConnection(userID, connID string) bool {
	if h == nil || userID == "" || connID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	client := h.clients[connID]
	return client != nil && client.userID == userID && !client.removed.Load()
}

func (h *realtimeHub) isShuttingDown() bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.shuttingDown
}

func (h *realtimeHub) emitEvent(topic string, data any, targets map[string]struct{}, excludeConnID, excludeSessionID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.sequence++
	seq := h.sequence
	ts := timeutil.NowMs()
	event := realtimeEventMessage{T: "event", Topic: topic, Seq: seq, Ts: ts, Data: data}
	raw, err := json.Marshal(event)
	if err != nil {
		event.Data = nil
		raw, _ = json.Marshal(event)
	}
	if targets == nil {
		list := append(h.history[topic], realtimeHistoryEntry{seq: seq, raw: raw})
		if len(list) > realtimeHistorySize {
			list = list[len(list)-realtimeHistorySize:]
		}
		h.history[topic] = list
	}

	var slow []realtimeClientGone
	for _, client := range h.clients {
		if client.removed.Load() {
			continue
		}
		if _, subscribed := client.topics[topic]; !subscribed {
			continue
		}
		if targets != nil {
			if _, ok := targets[client.userID]; !ok {
				continue
			}
		}
		if excludeConnID != "" && client.id == excludeConnID {
			continue
		}
		if excludeSessionID != "" && client.sessionID == excludeSessionID {
			continue
		}
		if !client.enqueue(raw) {
			info := h.detachLocked(client)
			slow = append(slow, realtimeClientGone{client: client, info: info, hook: h.presenceHook, shuttingDown: h.shuttingDown})
		}
	}
	h.mu.Unlock()

	for _, item := range slow {
		item.client.forceClose()
		h.runDetachEffects(item.info, item.hook, item.shuttingDown)
	}
}

type realtimeClientGone struct {
	client       *realtimeClient
	info         realtimeDetachInfo
	hook         func(userID string, online bool)
	shuttingDown bool
}

func (h *realtimeHub) detachLocked(client *realtimeClient) realtimeDetachInfo {
	info := realtimeDetachInfo{}
	if client == nil || client.removed.Load() {
		return info
	}
	client.removed.Store(true)
	info.detached = true
	info.userID = client.userID
	if client.device != nil {
		info.hadDevice = true
		client.device = nil
	}
	delete(h.clients, client.id)
	list := h.byUser[client.userID]
	if len(list) > 0 {
		remaining := make([]*realtimeClient, 0, len(list))
		for _, item := range list {
			if item != client {
				remaining = append(remaining, item)
			}
		}
		if len(remaining) == 0 {
			delete(h.byUser, client.userID)
			info.lastForUser = true
		} else {
			h.byUser[client.userID] = remaining
		}
	}
	return info
}

func realtimeCallPresence(hook func(userID string, online bool), userID string, online bool) {
	if hook == nil {
		return
	}
	defer func() { _ = recover() }()
	hook(userID, online)
}

func (h *realtimeHub) runDetachEffects(info realtimeDetachInfo, hook func(userID string, online bool), shuttingDown bool) {
	if !info.detached || shuttingDown {
		return
	}
	if info.lastForUser {
		realtimeCallPresence(hook, info.userID, false)
	}
	if info.hadDevice {
		h.broadcastDevices(info.userID)
	}
}

func (h *realtimeHub) removeClient(client *realtimeClient) {
	if h == nil || client == nil {
		return
	}
	h.mu.Lock()
	info := h.detachLocked(client)
	hook := h.presenceHook
	shuttingDown := h.shuttingDown
	h.mu.Unlock()
	client.forceClose()
	h.runDetachEffects(info, hook, shuttingDown)
}

func (h *realtimeHub) closeNow(client *realtimeClient, code int, reason string) {
	if h == nil || client == nil {
		return
	}
	h.mu.Lock()
	info := h.detachLocked(client)
	hook := h.presenceHook
	shuttingDown := h.shuttingDown
	h.mu.Unlock()
	if !info.detached {
		return
	}
	bye := realtimeMustJSON(realtimeByeMessage{T: "bye", Reason: reason})
	h.gracefulClose(client, bye, code, reason)
	h.runDetachEffects(info, hook, shuttingDown)
}

func (h *realtimeHub) closeUserConnections(userID, reason string) {
	h.mu.Lock()
	snapshot := append([]*realtimeClient(nil), h.byUser[userID]...)
	h.mu.Unlock()
	for _, client := range snapshot {
		h.closeNow(client, 4001, reason)
	}
}

func (h *realtimeHub) closeSessionConnections(sessionID, reason string) {
	h.mu.Lock()
	var snapshot []*realtimeClient
	for _, client := range h.clients {
		if client.sessionID == sessionID {
			snapshot = append(snapshot, client)
		}
	}
	h.mu.Unlock()
	for _, client := range snapshot {
		h.closeNow(client, 4001, reason)
	}
}

func (h *realtimeHub) closeOtherSessionConnections(userID, keepSessionID, reason string) {
	h.mu.Lock()
	var snapshot []*realtimeClient
	for _, client := range h.byUser[userID] {
		if client.sessionID == keepSessionID {
			continue
		}
		snapshot = append(snapshot, client)
	}
	h.mu.Unlock()
	for _, client := range snapshot {
		h.closeNow(client, 4001, reason)
	}
}

func (h *realtimeHub) shutdown(reason string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.shuttingDown {
		h.mu.Unlock()
		return
	}
	h.shuttingDown = true
	h.shutdownDone = true
	select {
	case <-h.stopCh:
	default:
		close(h.stopCh)
	}
	snapshot := make([]*realtimeClient, 0, len(h.clients))
	for _, client := range h.clients {
		snapshot = append(snapshot, client)
	}
	for _, client := range snapshot {
		h.detachLocked(client)
	}
	h.mu.Unlock()

	bye := realtimeMustJSON(realtimeByeMessage{T: "bye", Reason: reason})
	for _, client := range snapshot {
		h.gracefulClose(client, bye, websocket.CloseGoingAway, reason)
	}
	if len(snapshot) == 0 {
		return
	}

	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(realtimeShutdownWait)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
	}
	for _, client := range snapshot {
		client.forceClose()
	}
	shortWait := time.NewTimer(100 * time.Millisecond)
	defer shortWait.Stop()
	select {
	case <-done:
	case <-shortWait.C:
	}
}

func (c *realtimeClient) enqueue(data []byte) bool {
	if c == nil || c.removed.Load() {
		return false
	}
	select {
	case <-c.stop:
		return false
	default:
	}
	// 慢客户端只丢弃当前事件并保留连接（对齐旧实现），避免消息突发时踢人造成重连风暴。
	if len(c.out) >= cap(c.out) {
		return true
	}
	size := int64(len(data))
	pending := c.pendingBytes.Load()
	if pending > 0 && pending+size > realtimeMaxBufferedBytes {
		return true
	}
	select {
	case c.out <- data:
		c.pendingBytes.Add(size)
		return true
	case <-c.stop:
		return false
	default:
		return true
	}
}

func (c *realtimeClient) forceClose() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		close(c.stop)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

func (h *realtimeHub) gracefulClose(client *realtimeClient, bye []byte, code int, reason string) {
	if client == nil {
		return
	}
	if client.closeQueued.Swap(true) {
		client.forceClose()
		return
	}
	directive := realtimeCloseDirective{bye: bye, code: code, reason: reason}
	select {
	case client.ctrl <- directive:
	default:
		client.forceClose()
		return
	}
	time.AfterFunc(realtimeCloseFallbackDelay, func() {
		client.forceClose()
	})
}

func (h *realtimeHub) writePump(client *realtimeClient) {
	defer func() {
		close(client.writerDone)
		h.removeClient(client)
	}()
	writeDirective := func(directive realtimeCloseDirective) {
		if len(directive.bye) > 0 {
			_ = client.conn.SetWriteDeadline(time.Now().Add(realtimeWriteWait))
			_ = client.conn.WriteMessage(websocket.TextMessage, directive.bye)
		}
		if directive.code != 0 {
			_ = client.conn.SetWriteDeadline(time.Now().Add(realtimeWriteWait))
			payload := websocket.FormatCloseMessage(directive.code, realtimeSanitizeCloseReason(directive.reason))
			_ = client.conn.WriteMessage(websocket.CloseMessage, payload)
		}
	}
	for {
		// 控制消息（bye + close）优先，不受普通发送队列影响。
		select {
		case directive := <-client.ctrl:
			writeDirective(directive)
			return
		default:
		}
		select {
		case directive := <-client.ctrl:
			writeDirective(directive)
			return
		case message := <-client.out:
			client.pendingBytes.Add(-int64(len(message)))
			_ = client.conn.SetWriteDeadline(time.Now().Add(realtimeWriteWait))
			if err := client.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-client.stop:
			select {
			case directive := <-client.ctrl:
				writeDirective(directive)
			default:
			}
			return
		}
	}
}

func (h *realtimeHub) readPump(client *realtimeClient) {
	defer h.removeClient(client)
	for {
		if client.removed.Load() {
			return
		}
		messageType, data, err := client.conn.ReadMessage()
		if err != nil {
			return
		}
		if messageType != websocket.TextMessage && messageType != websocket.BinaryMessage {
			continue
		}
		h.handleClientMessage(client, data)
	}
}

func (h *realtimeHub) sendOrRemove(client *realtimeClient, data []byte) bool {
	if client.enqueue(data) {
		return true
	}
	h.removeClient(client)
	return false
}

func (h *realtimeHub) encodeHaven(client *realtimeClient) []byte {
	return encodeHavenFor(client.id, h.currentTopicsLocked(client), h.state.realtimeBuildID())
}

func encodeHavenFor(connID string, topics []string, buildID *string) []byte {
	if topics == nil {
		topics = []string{}
	}
	return realtimeMustJSON(realtimeHavenMessage{
		T:          "haven",
		ConnID:     connID,
		ServerTime: timeutil.NowMs(),
		Topics:     topics,
		BuildID:    buildID,
	})
}

func (h *realtimeHub) currentTopicsLocked(client *realtimeClient) []string {
	topics := make([]string, 0, len(client.topicOrder))
	topics = append(topics, client.topicOrder...)
	return topics
}

func (h *realtimeHub) replay(client *realtimeClient, topic string, since float64, budget *int) bool {
	h.mu.Lock()
	list := h.history[topic]
	if len(list) == 0 {
		h.mu.Unlock()
		return true
	}
	first := list[0]
	last := list[len(list)-1]
	if since < float64(first.seq-1) || since > float64(last.seq) {
		h.mu.Unlock()
		resync := realtimeMustJSON(realtimeResyncMessage{T: "resync", Topics: []string{topic}})
		return client.enqueue(resync)
	}
	payloads := make([][]byte, 0, len(list))
	for _, entry := range list {
		if float64(entry.seq) <= since {
			continue
		}
		if *budget <= 0 {
			break
		}
		*budget--
		payloads = append(payloads, entry.raw)
	}
	h.mu.Unlock()
	for _, payload := range payloads {
		if !client.enqueue(payload) {
			return false
		}
	}
	return true
}

func (h *realtimeHub) handleClientMessage(client *realtimeClient, raw []byte) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	message, ok := parsed.(map[string]any)
	if !ok || message == nil {
		return
	}
	msgType, _ := message["t"].(string)
	switch msgType {
	case "sub":
		topics := realtimeNormalizeTopics(message["topics"])
		h.mu.Lock()
		if client.removed.Load() {
			h.mu.Unlock()
			return
		}
		for _, topic := range topics {
			if len(client.topics) >= realtimeMaxTopicsPerClient {
				if _, exists := client.topics[topic]; !exists {
					break
				}
			}
			if _, exists := client.topics[topic]; !exists {
				client.topics[topic] = struct{}{}
				client.topicOrder = append(client.topicOrder, topic)
			}
		}
		currentTopics := h.currentTopicsLocked(client)
		h.mu.Unlock()
		haven := encodeHavenFor(client.id, currentTopics, h.state.realtimeBuildID())
		if !h.sendOrRemove(client, haven) {
			return
		}
		if seq, ok := realtimeFiniteNumber(message["seq"]); ok {
			budget := realtimeMaxReplayEvents
			for _, topic := range topics {
				if budget <= 0 {
					break
				}
				if !h.replay(client, topic, seq, &budget) {
					h.removeClient(client)
					return
				}
			}
		}
	case "unsub":
		topics := realtimeNormalizeTopics(message["topics"])
		h.mu.Lock()
		for _, topic := range topics {
			if _, exists := client.topics[topic]; !exists {
				continue
			}
			delete(client.topics, topic)
			for i, value := range client.topicOrder {
				if value == topic {
					client.topicOrder = append(client.topicOrder[:i], client.topicOrder[i+1:]...)
					break
				}
			}
		}
		h.mu.Unlock()
	case "device":
		deviceID := ""
		if rawID, ok := message["deviceId"].(string); ok {
			deviceID = truncateString(strings.TrimSpace(rawID), 64)
		}
		if deviceID == "" {
			h.mu.Lock()
			if client.removed.Load() {
				h.mu.Unlock()
				return
			}
			client.device = nil
			userID := client.userID
			h.mu.Unlock()
			h.broadcastDevices(userID)
			return
		}
		deviceName := ""
		if rawName, ok := message["deviceName"].(string); ok {
			deviceName = rawName
		}
		deviceName = truncateString(strings.TrimSpace(deviceName), 64)
		if deviceName == "" {
			deviceName = "未命名客户端"
		}
		h.mu.Lock()
		if client.removed.Load() {
			h.mu.Unlock()
			return
		}
		volume := 0.8
		rate := 1.0
		if client.device != nil {
			volume = client.device.Volume
			rate = client.device.Rate
		}
		if value, ok := realtimeFiniteNumber(message["volume"]); ok {
			if value < 0 {
				value = 0
			}
			if value > 1 {
				value = 1
			}
			volume = value
		}
		if value, ok := realtimeFiniteNumber(message["rate"]); ok {
			if value < 0.25 {
				value = 0.25
			}
			if value > 4 {
				value = 4
			}
			rate = value
		}
		client.device = &realtimeDevice{
			ID:     deviceID,
			Name:   deviceName,
			Volume: volume,
			Rate:   rate,
		}
		userID := client.userID
		h.mu.Unlock()
		h.broadcastDevices(userID)
	case "ping":
		var pingID any
		if rawID, ok := message["id"].(string); ok {
			pingID = truncateString(rawID, 128)
		} else if value, ok := realtimeFiniteNumber(message["id"]); ok {
			pingID = value
		}
		payload := realtimeMustJSON(realtimePongMessage{T: "pong", ID: pingID})
		h.sendOrRemove(client, payload)
	}
}

func (h *realtimeHub) broadcastDevices(userID string) {
	if h == nil || h.isShuttingDown() {
		return
	}
	devices := h.listUserDevices(userID)
	h.state.publishToUser(userID, "music", map[string]any{
		"type":    "devices",
		"devices": devices,
	}, "")
}

func (h *realtimeHub) listUserDevices(userID string) []realtimeDevice {
	h.mu.Lock()
	defer h.mu.Unlock()
	byID := make(map[string]realtimeDevice)
	for _, client := range h.byUser[userID] {
		if client.device == nil {
			continue
		}
		byID[client.device.ID] = *client.device
	}
	type sortableDevice struct {
		device realtimeDevice
		key    string
	}
	items := make([]sortableDevice, 0, len(byID))
	for _, device := range byID {
		items = append(items, sortableDevice{device: device, key: sortkey.Pinyin(device.Name)})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].key != items[j].key {
			return items[i].key < items[j].key
		}
		if items[i].device.Name != items[j].device.Name {
			return items[i].device.Name < items[j].device.Name
		}
		return items[i].device.ID < items[j].device.ID
	})
	out := make([]realtimeDevice, 0, len(items))
	for _, item := range items {
		out = append(out, item.device)
	}
	return out
}

func (h *realtimeHub) isUserDeviceOnline(userID, deviceID string) bool {
	if h == nil || userID == "" || deviceID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, client := range h.byUser[userID] {
		if client.device != nil && client.device.ID == deviceID {
			return true
		}
	}
	return false
}

func (h *realtimeHub) sessionDeadline(sessionID string, now int64) (int64, bool) {
	if h == nil || h.state == nil || h.state.db == nil {
		return 0, false
	}
	ctx := context.Background()
	session, err := h.state.db.Sessions.FindByID(ctx, sessionID)
	if err != nil || session == nil {
		return 0, false
	}
	maxLifetimeDays := 60
	if h.state.config != nil {
		if value := h.state.config.Get().Sessions.MaxLifetimeDays; value > 0 {
			maxLifetimeDays = value
		}
	}
	deadline := session.ExpiresAt
	maxExpiresAt := session.CreatedAt + int64(maxLifetimeDays)*dayMs
	if maxExpiresAt < deadline {
		deadline = maxExpiresAt
	}
	if deadline <= now {
		return 0, false
	}
	user, err := h.state.db.Users.FindByID(ctx, session.UserID)
	if err != nil || user == nil || user.Status != "active" {
		return 0, false
	}
	return deadline, true
}

func (c *realtimeClient) ping() error {
	if c == nil || c.conn == nil {
		return websocket.ErrCloseSent
	}
	return c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(realtimeWriteWait))
}

func (h *realtimeHub) runHeartbeat() {
	if h == nil || h.state == nil || h.state.db == nil {
		return
	}
	h.mu.Lock()
	snapshot := make([]*realtimeClient, 0, len(h.clients))
	for _, client := range h.clients {
		if !client.removed.Load() {
			snapshot = append(snapshot, client)
		}
	}
	h.mu.Unlock()
	now := timeutil.NowMs()
	for _, client := range snapshot {
		if client.removed.Load() {
			continue
		}
		deadline, valid := h.sessionDeadline(client.sessionID, now)
		if !valid {
			h.closeNow(client, 4001, "session expired")
			continue
		}
		client.expiresAt.Store(deadline)
		if !client.alive.Swap(false) {
			h.removeClient(client)
			continue
		}
		if err := client.ping(); err != nil {
			h.removeClient(client)
		}
	}
}

func (h *realtimeHub) heartbeatLoop() {
	interval := realtimeHeartbeatInterval
	if interval <= 0 {
		interval = realtimeDefaultHeartbeat
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-h.stopCh:
			return
		case <-ticker.C:
			if h.isShuttingDown() {
				return
			}
			h.runHeartbeat()
		}
	}
}

func (h *realtimeHub) addClient(userID, sessionID string, expiresAt int64, conn *websocket.Conn, connID string, initialHaven []byte) (*realtimeClient, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	if h.shuttingDown {
		h.mu.Unlock()
		return nil, false
	}
	var evicted []realtimeEviction
	for len(h.byUser[userID]) >= realtimeMaxConnectionsPerUser {
		oldest := h.byUser[userID][0]
		info := h.detachLocked(oldest)
		evicted = append(evicted, realtimeEviction{client: oldest, info: info})
	}
	firstDevice := len(h.byUser[userID]) == 0
	client := &realtimeClient{
		id:         connID,
		userID:     userID,
		sessionID:  sessionID,
		conn:       conn,
		out:        make(chan []byte, realtimeSendQueueSize),
		ctrl:       make(chan realtimeCloseDirective, 1),
		stop:       make(chan struct{}),
		writerDone: make(chan struct{}),
		topics:     make(map[string]struct{}),
	}
	client.expiresAt.Store(expiresAt)
	client.alive.Store(true)
	if len(initialHaven) > 0 {
		client.out <- initialHaven
		client.pendingBytes.Add(int64(len(initialHaven)))
	}
	h.clients[client.id] = client
	h.byUser[userID] = append(h.byUser[userID], client)
	h.wg.Add(2)
	hook := h.presenceHook
	startHeartbeat := false
	if !h.heartbeatStarted {
		h.heartbeatStarted = true
		startHeartbeat = true
	}
	h.mu.Unlock()

	for _, item := range evicted {
		h.runDetachEffects(item.info, hook, false)
		bye := realtimeMustJSON(realtimeByeMessage{T: "bye", Reason: "too many connections"})
		h.gracefulClose(item.client, bye, websocket.ClosePolicyViolation, "too many connections")
	}
	if startHeartbeat {
		go h.heartbeatLoop()
	}
	if firstDevice && !h.isShuttingDown() {
		realtimeCallPresence(hook, userID, true)
	}
	return client, true
}

func (s *serverState) handleRealtimeWS(c *gin.Context) {
	if s == nil || s.realtime == nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	h := s.realtime
	if h.isShuttingDown() {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	r := c.Request
	if !realtimeOriginAllowed(r) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	tokenValue := sessionCookieToken(c)
	resolved, err := s.session.resolve(r.Context(), tokenValue)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if resolved == nil || resolved.User == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(c.Writer, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(realtimeMaxMessageBytes)

	connID := id.New()
	buildID := s.realtimeBuildID()
	haven := encodeHavenFor(connID, []string{}, buildID)
	client, ok := h.addClient(resolved.User.ID, resolved.SessionID, resolved.ExpiresAt, conn, connID, haven)
	if !ok || client == nil {
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "shutdown"),
			time.Now().Add(time.Second),
		)
		_ = conn.Close()
		return
	}
	conn.SetPongHandler(func(string) error {
		client.alive.Store(true)
		return nil
	})
	go func() {
		defer h.wg.Done()
		h.writePump(client)
	}()
	go func() {
		defer h.wg.Done()
		h.readPump(client)
	}()
}
