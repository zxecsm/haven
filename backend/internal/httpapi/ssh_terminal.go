package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	terminalMaxSessionsPerUser   = 20
	terminalMaxUpgradesPerMinute = 240
	terminalUpgradeTimeout       = 10 * time.Second
	terminalHeartbeatInterval    = 25 * time.Second
	terminalHeartbeatTimeout     = 100 * time.Second
	terminalMaxPayload           = 256 * 1024
	terminalMaxTimerDelayMs      = 2_147_483_647
	terminalWriteTimeout         = 10 * time.Second

	terminalCloseSessionInvalid  = 4001
	terminalCloseHostNotFound    = 4004
	terminalCloseTooMany         = 4029
	terminalCloseSessionReplaced = 4009
	terminalCloseServerRestart   = 1012
)

var (
	terminalKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	terminalUpgrader   = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     func(*http.Request) bool { return true },
	}
)

type terminalManager struct {
	state *serverState

	mu               sync.Mutex
	sessions         map[*terminalSession]struct{}
	userCount        map[string]int
	sessionKeys      map[string]*terminalSession
	upgradeAttempts  map[string][]int64
	closing          bool
	heartbeatStarted bool
	heartbeatStop    chan struct{}
}

type terminalSession struct {
	mgr *terminalManager

	ws *websocket.Conn

	userID    string
	sessionID string
	hostID    string
	key       string
	cfg       *sshConnectConfig

	// 受 mu 保护
	mu          sync.Mutex
	closed      bool
	cleaned     bool
	slotHeld    bool
	expiresAt   int64
	lastSeenAt  int64
	cols        int
	rows        int
	expiryTimer *time.Timer
	cancel      context.CancelFunc
	sshConn     *sshConnection
	sshSession  *ssh.Session
	stdin       io.WriteCloser

	writeMu sync.Mutex
}

func newTerminalManager(s *serverState) *terminalManager {
	return &terminalManager{
		state:           s,
		sessions:        make(map[*terminalSession]struct{}),
		userCount:       make(map[string]int),
		sessionKeys:     make(map[string]*terminalSession),
		upgradeAttempts: make(map[string][]int64),
	}
}

func terminalKeyOf(userID, key string) string {
	return userID + "\x00" + key
}

func (m *terminalManager) maxSessionsPerUser() int {
	limit := terminalMaxSessionsPerUser
	if m != nil && m.state != nil {
		limit = m.state.sshSettings().MaxTerminalSessionsPerUser
	}
	if limit <= 0 {
		limit = terminalMaxSessionsPerUser
	}
	return limit
}

func (m *terminalManager) reserveSlot(userID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.userCount[userID] >= m.maxSessionsPerUser() {
		return false
	}
	m.userCount[userID]++
	return true
}

// reserveSlotForKey 允许同一 key 的重连在新会话就绪前短暂多占一个槽位，
// 这样新会话建立失败时旧会话仍能保留，成功后再由旧会话释放槽位。
func (m *terminalManager) reserveSlotForKey(userID, key string) bool {
	if key == "" {
		return m.reserveSlot(userID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := m.maxSessionsPerUser()
	if m.userCount[userID] >= limit {
		if _, ok := m.sessionKeys[terminalKeyOf(userID, key)]; !ok {
			return false
		}
		if m.userCount[userID] > limit {
			return false
		}
	}
	m.userCount[userID]++
	return true
}

func (m *terminalManager) releaseSlot(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if count := m.userCount[userID]; count <= 1 {
		delete(m.userCount, userID)
	} else {
		m.userCount[userID] = count - 1
	}
}

func (m *terminalManager) allowUpgrade(userID string) bool {
	now := timeutil.NowMs()
	windowStart := now - 60_000
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.upgradeAttempts[userID]
	kept := make([]int64, 0, len(list)+1)
	for _, at := range list {
		if at > windowStart {
			kept = append(kept, at)
		}
	}
	if len(kept) >= terminalMaxUpgradesPerMinute {
		m.upgradeAttempts[userID] = kept
		return false
	}
	kept = append(kept, now)
	m.upgradeAttempts[userID] = kept
	return true
}

/* -------------------------------- WebSocket IO ---------------------------- */

func terminalTruncateReason(reason string) string {
	if len(reason) > 120 {
		// 按 UTF-8 字符边界截断，避免 close reason 非法
		runes := []rune(reason)
		out := make([]rune, 0, len(runes))
		total := 0
		for _, r := range runes {
			size := len(string(r))
			if total+size > 120 {
				break
			}
			out = append(out, r)
			total += size
		}
		return string(out)
	}
	return reason
}

func (m *terminalManager) sendJSON(sess *terminalSession, payload any) bool {
	conn := sess.ws
	if conn == nil {
		return false
	}
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
	if err := conn.WriteJSON(payload); err != nil {
		return false
	}
	return true
}

func (m *terminalManager) sendControlPing(sess *terminalSession) {
	conn := sess.ws
	if conn == nil {
		return
	}
	_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(terminalWriteTimeout))
}

func (m *terminalManager) sendAndClose(sess *terminalSession, payload any, code int, reason string) {
	conn := sess.ws
	if conn == nil {
		return
	}
	sess.writeMu.Lock()
	if conn != nil {
		deadline := time.Now().Add(2 * time.Second)
		_ = conn.SetWriteDeadline(deadline)
		if payload != nil {
			_ = conn.WriteJSON(payload)
		}
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(code, terminalTruncateReason(reason)), deadline)
		_ = conn.Close()
	}
	sess.writeMu.Unlock()
}

func (m *terminalManager) sendData(sess *terminalSession, text string) {
	if text == "" {
		return
	}
	sess.mu.Lock()
	closed := sess.closed
	sess.mu.Unlock()
	if closed {
		return
	}
	if !m.sendJSON(sess, map[string]any{"t": "data", "data": text}) {
		m.closeAbruptly(sess)
	}
}

func (m *terminalManager) endSession(sess *terminalSession, code int, reason string) {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.closed = true
	sess.mu.Unlock()
	m.sendAndClose(sess, map[string]any{"t": "close", "reason": reason}, code, reason)
	m.cleanup(sess)
}

func (m *terminalManager) failSession(sess *terminalSession, message string) {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.closed = true
	sess.mu.Unlock()
	m.sendAndClose(sess, map[string]any{"t": "error", "message": message}, 1011, "terminal error")
	m.cleanup(sess)
}

func (m *terminalManager) cleanup(sess *terminalSession) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	if sess.cleaned {
		sess.mu.Unlock()
		return
	}
	sess.cleaned = true
	sess.closed = true
	timer := sess.expiryTimer
	sess.expiryTimer = nil
	conn := sess.sshConn
	sess.sshConn = nil
	shell := sess.sshSession
	sess.sshSession = nil
	stdin := sess.stdin
	sess.stdin = nil
	cancel := sess.cancel
	sess.cancel = nil
	releaseSlot := sess.slotHeld
	sess.slotHeld = false
	sess.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if releaseSlot {
		m.releaseSlot(sess.userID)
	}
	m.mu.Lock()
	if _, ok := m.sessions[sess]; ok {
		delete(m.sessions, sess)
	}
	if sess.key != "" {
		key := terminalKeyOf(sess.userID, sess.key)
		if m.sessionKeys[key] == sess {
			delete(m.sessionKeys, key)
		}
	}
	m.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if shell != nil {
		_ = shell.Close()
	}
	if conn != nil {
		conn.Close()
	}
	if cancel != nil {
		cancel()
	}
}

func (m *terminalManager) closeAbruptly(sess *terminalSession) {
	if sess == nil {
		return
	}
	m.cleanup(sess)
	if sess.ws != nil {
		_ = sess.ws.Close()
	}
}

func (m *terminalManager) registerSession(sess *terminalSession) {
	keyID := ""
	if sess.key != "" {
		keyID = terminalKeyOf(sess.userID, sess.key)
	}
	m.mu.Lock()
	if keyID != "" {
		if _, exists := m.sessionKeys[keyID]; !exists {
			m.sessionKeys[keyID] = sess
		}
	}
	m.sessions[sess] = struct{}{}
	m.mu.Unlock()
}

// activateKeyedSession 在新终端真正就绪后接管同 key 的旧会话，
// 避免新连接鉴权/拨号失败时误杀仍然可用的旧会话。
func (m *terminalManager) activateKeyedSession(sess *terminalSession) {
	if sess.key == "" {
		return
	}
	keyID := terminalKeyOf(sess.userID, sess.key)
	m.mu.Lock()
	old := m.sessionKeys[keyID]
	m.sessionKeys[keyID] = sess
	m.mu.Unlock()
	if old != nil && old != sess {
		m.endSession(old, terminalCloseSessionReplaced, "session replaced")
	}
}

/* --------------------------------- 过期与心跳 ------------------------------ */

func (m *terminalManager) scheduleExpiry(sess *terminalSession) {
	for {
		sess.mu.Lock()
		if sess.closed {
			sess.mu.Unlock()
			return
		}
		if sess.expiryTimer != nil {
			sess.expiryTimer.Stop()
			sess.expiryTimer = nil
		}
		remaining := sess.expiresAt - timeutil.NowMs()
		if remaining <= 0 {
			sess.mu.Unlock()
			m.endSession(sess, terminalCloseSessionInvalid, "session expired")
			return
		}
		if remaining > terminalMaxTimerDelayMs {
			remaining = terminalMaxTimerDelayMs
		}
		var timer *time.Timer
		timer = time.AfterFunc(time.Duration(remaining)*time.Millisecond, func() {
			sess.mu.Lock()
			if sess.expiryTimer != timer || sess.closed {
				sess.mu.Unlock()
				return
			}
			sess.expiryTimer = nil
			sess.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			deadline := sshSessionDeadline(ctx, m.state, sess.sessionID)
			cancel()
			if deadline == nil {
				m.endSession(sess, terminalCloseSessionInvalid, "session expired")
				return
			}
			sess.mu.Lock()
			if sess.closed {
				sess.mu.Unlock()
				return
			}
			sess.expiresAt = *deadline
			sess.mu.Unlock()
			m.scheduleExpiry(sess)
		})
		sess.expiryTimer = timer
		sess.mu.Unlock()
		return
	}
}

func (m *terminalManager) refreshSessionDeadline(sess *terminalSession) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	deadline := sshSessionDeadline(ctx, m.state, sess.sessionID)
	cancel()
	if deadline == nil {
		m.endSession(sess, terminalCloseSessionInvalid, "session invalid")
		return false
	}
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return false
	}
	changed := sess.expiresAt != *deadline
	if changed {
		sess.expiresAt = *deadline
	}
	sess.mu.Unlock()
	if changed {
		m.scheduleExpiry(sess)
	}
	return true
}

func (m *terminalManager) startHeartbeat() {
	m.mu.Lock()
	if m.heartbeatStarted {
		m.mu.Unlock()
		return
	}
	m.heartbeatStarted = true
	stop := make(chan struct{})
	m.heartbeatStop = stop
	m.mu.Unlock()
	go func() {
		for {
			intervalSec := 25
			if m.state != nil {
				intervalSec = m.state.sshSettings().TerminalHeartbeatIntervalSeconds
			}
			if intervalSec <= 0 {
				intervalSec = 25
			}
			timer := time.NewTimer(time.Duration(intervalSec) * time.Second)
			select {
			case <-stop:
				timer.Stop()
				return
			case <-timer.C:
				m.heartbeatTick()
			}
		}
	}()
}

func (m *terminalManager) heartbeatTick() {
	m.mu.Lock()
	list := make([]*terminalSession, 0, len(m.sessions))
	for sess := range m.sessions {
		list = append(list, sess)
	}
	m.mu.Unlock()
	now := timeutil.NowMs()
	for _, sess := range list {
		sess.mu.Lock()
		if sess.closed {
			sess.mu.Unlock()
			m.cleanup(sess)
			continue
		}
		lastSeen := sess.lastSeenAt
		sess.mu.Unlock()
		timeoutSec := 100
		if m.state != nil {
			timeoutSec = m.state.sshSettings().TerminalHeartbeatTimeoutSeconds
		}
		if timeoutSec <= 0 {
			timeoutSec = 100
		}
		if now-lastSeen > int64(timeoutSec)*1000 {
			m.closeAbruptly(sess)
			continue
		}
		if !m.refreshSessionDeadline(sess) {
			continue
		}
		m.sendControlPing(sess)
		if !m.sendJSON(sess, map[string]any{"t": "ping"}) {
			m.closeAbruptly(sess)
		}
	}
}

/* -------------------------------- 终端连接流程 ------------------------------ */

func (s *serverState) registerTerminalWS(engine *gin.Engine) {
	mgr := s.sshRuntime().terminal
	mgr.startHeartbeat()
	engine.GET("/ws/terminal", s.handleTerminalWS)
}

func terminalSameOrigin(r *http.Request, scheme string) bool {
	if r == nil {
		return false
	}
	values := r.Header.Values("Origin")
	if len(values) != 1 {
		return false
	}
	return originMatchesRequest(values[0], r, scheme)
}

func (m *terminalManager) failUpgrade(c *gin.Context, code int, reason, message string, retryable bool) {
	conn, err := terminalUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	_ = conn.SetWriteDeadline(deadline)
	_ = conn.WriteJSON(map[string]any{
		"t": "error", "code": code, "message": message, "retryable": retryable,
	})
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, terminalTruncateReason(reason)), deadline)
	_ = conn.Close()
}

func sshConnectErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		if appErr.Detail != "" {
			return appErr.Detail
		}
		return appErr.Title
	}
	if mapped := bmkMapNetworkError(err); mapped != nil {
		var mappedErr *apperr.Error
		if errors.As(mapped, &mappedErr) {
			if mappedErr.Detail != "" {
				return mappedErr.Detail
			}
			return mappedErr.Title
		}
	}
	return err.Error()
}

func (s *serverState) handleTerminalWS(c *gin.Context) {
	mgr := s.sshRuntime().terminal
	req := c.Request
	mgr.mu.Lock()
	closing := mgr.closing
	mgr.mu.Unlock()
	if closing {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if !terminalSameOrigin(req, requestProtocol(c)) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	tokenValue := sessionCookieToken(c)
	var resolved *resolvedSession
	if tokenValue != "" {
		ctx, cancel := context.WithTimeout(req.Context(), terminalUpgradeTimeout)
		resolved, _ = s.session.resolve(ctx, tokenValue)
		cancel()
	}
	if resolved == nil {
		mgr.failUpgrade(c, terminalCloseSessionInvalid, "session invalid", "登录状态已失效，请重新登录", false)
		return
	}
	user := resolved.User

	if !mgr.allowUpgrade(user.ID) {
		mgr.failUpgrade(c, terminalCloseTooMany, "too many requests", "连接尝试过于频繁，请稍后再试", true)
		return
	}

	query := req.URL.Query()
	hostID := query.Get("hostId")
	if hostID == "" {
		mgr.failUpgrade(c, terminalCloseHostNotFound, "host not found", "缺少主机参数", false)
		return
	}
	rawKey := query.Get("key")
	key := ""
	if terminalKeyPattern.MatchString(rawKey) {
		key = rawKey
	}

	if !mgr.reserveSlotForKey(user.ID, key) {
		mgr.failUpgrade(c, terminalCloseTooMany, "too many sessions",
			fmt.Sprintf("最多同时打开 %d 个终端", mgr.maxSessionsPerUser()), true)
		return
	}
	slotHeld := true
	releasePending := func() {
		if slotHeld {
			slotHeld = false
			mgr.releaseSlot(user.ID)
		}
	}
	defer func() { releasePending() }()

	cfgCtx, cancelCfg := context.WithTimeout(req.Context(), terminalUpgradeTimeout)
	cfg, err := s.sshResolveConnectConfig(cfgCtx, user.ID, hostID)
	cancelCfg()
	if err != nil {
		releasePending()
		mgr.failUpgrade(c, terminalCloseHostNotFound, "host not found", sshConnectErrorMessage(err), false)
		return
	}
	// 解析配置期间会话可能已被吊销，建立 SSH 前重新确认
	deadline := sshSessionDeadline(req.Context(), s, resolved.SessionID)
	if deadline == nil {
		releasePending()
		mgr.failUpgrade(c, terminalCloseSessionInvalid, "session invalid", "登录状态已失效，请重新登录", false)
		return
	}

	conn, err := terminalUpgrader.Upgrade(c.Writer, req, nil)
	if err != nil {
		releasePending()
		return
	}
	conn.SetReadLimit(terminalMaxPayload)

	sess := &terminalSession{
		mgr: mgr, ws: conn, userID: user.ID, sessionID: resolved.SessionID, hostID: hostID,
		key: key, cfg: cfg, expiresAt: *deadline, lastSeenAt: timeutil.NowMs(),
		cols: 80, rows: 24, slotHeld: true,
	}
	slotHeld = false
	mgr.registerSession(sess)
	mgr.scheduleExpiry(sess)
	go mgr.runTerminalSSH(sess)
	mgr.readLoop(sess)
}

func (m *terminalManager) readLoop(sess *terminalSession) {
	defer func() {
		m.cleanup(sess)
		if sess.ws != nil {
			_ = sess.ws.Close()
		}
	}()
	conn := sess.ws
	conn.SetPongHandler(func(string) error {
		sess.mu.Lock()
		sess.lastSeenAt = timeutil.NowMs()
		sess.mu.Unlock()
		return nil
	})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var parsed any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err != nil {
			continue
		}
		obj, ok := parsed.(map[string]any)
		if !ok {
			continue
		}
		sess.mu.Lock()
		sess.lastSeenAt = timeutil.NowMs()
		sess.mu.Unlock()
		messageType, _ := obj["t"].(string)
		switch messageType {
		case "input":
			if text, ok := obj["data"].(string); ok {
				m.writeInput(sess, text)
			}
		case "resize":
			cols := terminalClampSize(obj["cols"], 80, 20, 500)
			rows := terminalClampSize(obj["rows"], 24, 5, 200)
			m.applyResize(sess, cols, rows)
		case "ping":
			m.sendJSON(sess, map[string]any{"t": "pong"})
		}
	}
}

func terminalNumberValue(v any) float64 {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return 0
		}
		return f
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0
		}
		return f
	case bool:
		if x {
			return 1
		}
		return 0
	default:
		return 0
	}
}

func terminalClampSize(v any, def, minVal, maxVal int) int {
	n := terminalNumberValue(v)
	if n == 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		n = float64(def)
	}
	if n < float64(minVal) {
		n = float64(minVal)
	}
	if n > float64(maxVal) {
		n = float64(maxVal)
	}
	return int(n)
}

func (m *terminalManager) writeInput(sess *terminalSession, text string) {
	sess.mu.Lock()
	if sess.closed || sess.stdin == nil {
		sess.mu.Unlock()
		return
	}
	stdin := sess.stdin
	sess.mu.Unlock()
	_, _ = io.WriteString(stdin, text)
}

func (m *terminalManager) applyResize(sess *terminalSession, cols, rows int) {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.cols = cols
	sess.rows = rows
	sshSession := sess.sshSession
	sess.mu.Unlock()
	if sshSession != nil {
		_ = sshSession.WindowChange(rows, cols)
	}
}

func (m *terminalManager) runTerminalSSH(sess *terminalSession) {
	ctx, cancel := context.WithCancel(context.Background())
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		cancel()
		return
	}
	sess.cancel = cancel
	cfg := sess.cfg
	// 凭据只在建立连接时使用，会话建立后不再保留明文密码/私钥。
	sess.cfg = nil
	sess.mu.Unlock()

	conn, err := m.state.sshDial(ctx, cfg, 9*time.Second)
	if err != nil {
		m.failSession(sess, "SSH 连接失败："+sshConnectErrorMessage(err))
		return
	}
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		conn.Close()
		return
	}
	sess.sshConn = conn
	cols := sess.cols
	rows := sess.rows
	sess.mu.Unlock()

	sshSession, err := conn.client.NewSession()
	if err != nil {
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}
	stdin, err := sshSession.StdinPipe()
	if err != nil {
		_ = sshSession.Close()
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}
	stdoutPipe, err := sshSession.StdoutPipe()
	if err != nil {
		_ = sshSession.Close()
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}
	stderrPipe, err := sshSession.StderrPipe()
	if err != nil {
		_ = sshSession.Close()
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sshSession.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sshSession.Close()
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}
	if err := sshSession.Shell(); err != nil {
		_ = sshSession.Close()
		m.failSession(sess, "打开终端失败："+err.Error())
		return
	}

	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		_ = sshSession.Close()
		conn.Close()
		return
	}
	sess.sshSession = sshSession
	sess.stdin = stdin
	currentCols := sess.cols
	currentRows := sess.rows
	sess.mu.Unlock()

	if currentCols != cols || currentRows != rows {
		_ = sshSession.WindowChange(currentRows, currentCols)
	}
	m.activateKeyedSession(sess)
	m.sendJSON(sess, map[string]any{"t": "ready"})

	go func() {
		_ = conn.client.Wait()
		sess.mu.Lock()
		closed := sess.closed
		sess.mu.Unlock()
		if !closed {
			m.endSession(sess, 1000, "ssh closed")
		}
	}()

	var wg sync.WaitGroup
	outDecoder := &sshUTF8Decoder{}
	errDecoder := &sshUTF8Decoder{}
	wg.Add(2)
	go func() {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, readErr := stdoutPipe.Read(buf)
			if n > 0 {
				if text := outDecoder.Write(buf[:n]); text != "" {
					m.sendData(sess, text)
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, readErr := stderrPipe.Read(buf)
			if n > 0 {
				if text := errDecoder.Write(buf[:n]); text != "" {
					m.sendData(sess, text)
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	wg.Wait()
	if rest := outDecoder.End(); rest != "" {
		m.sendData(sess, rest)
	}
	if rest := errDecoder.End(); rest != "" {
		m.sendData(sess, rest)
	}
	sess.mu.Lock()
	closed := sess.closed
	sess.mu.Unlock()
	if !closed {
		m.endSession(sess, 1000, "shell exited")
	}
}

/* --------------------------------- 关闭钩子 -------------------------------- */

func (m *terminalManager) snapshotSessions() []*terminalSession {
	m.mu.Lock()
	list := make([]*terminalSession, 0, len(m.sessions))
	for sess := range m.sessions {
		list = append(list, sess)
	}
	m.mu.Unlock()
	return list
}

func (m *terminalManager) closeUserTerminals(userID, reason string) {
	for _, sess := range m.snapshotSessions() {
		if sess.userID != userID {
			continue
		}
		m.endSession(sess, terminalCloseSessionInvalid, reason)
	}
}

func (m *terminalManager) closeLoginSessionTerminals(sessionID, reason string) {
	for _, sess := range m.snapshotSessions() {
		if sess.sessionID != sessionID {
			continue
		}
		m.endSession(sess, terminalCloseSessionInvalid, reason)
	}
}

func (m *terminalManager) closeOtherSessionTerminals(userID, keepSessionID, reason string) {
	for _, sess := range m.snapshotSessions() {
		if sess.userID != userID || sess.sessionID == keepSessionID {
			continue
		}
		m.endSession(sess, terminalCloseSessionInvalid, reason)
	}
}

func (m *terminalManager) closeHostTerminals(userID, hostID, reason string) {
	if hostID == "" {
		return
	}
	for _, sess := range m.snapshotSessions() {
		if sess.userID != userID || sess.hostID != hostID {
			continue
		}
		m.endSession(sess, terminalCloseHostNotFound, reason)
	}
}

func (m *terminalManager) shutdown() {
	m.mu.Lock()
	m.closing = true
	stop := m.heartbeatStop
	m.heartbeatStop = nil
	m.heartbeatStarted = false
	m.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	for _, sess := range m.snapshotSessions() {
		sess.mu.Lock()
		alreadyClosed := sess.closed
		sess.mu.Unlock()
		if !alreadyClosed {
			sess.mu.Lock()
			sess.closed = true
			sess.mu.Unlock()
			m.sendAndClose(sess, nil, terminalCloseServerRestart, "shutdown")
		}
		m.cleanup(sess)
	}
	m.mu.Lock()
	m.sessions = make(map[*terminalSession]struct{})
	m.userCount = make(map[string]int)
	m.sessionKeys = make(map[string]*terminalSession)
	m.upgradeAttempts = make(map[string][]int64)
	m.mu.Unlock()
}

/* ------------------------------ serverState 组合钩子 ----------------------- */

func (s *serverState) closeSSHUserConnections(userID, reason string) {
	rt := s.sshRuntime()
	rt.terminal.closeUserTerminals(userID, reason)
	rt.sftp.closeUser(userID)
}

func (s *serverState) closeSSHSessionConnections(sessionID, reason string) {
	rt := s.sshRuntime()
	rt.terminal.closeLoginSessionTerminals(sessionID, reason)
	rt.sftp.closeLoginSession(sessionID)
}

func (s *serverState) closeSSHOtherSessionConnections(userID, keepSessionID, reason string) {
	rt := s.sshRuntime()
	rt.terminal.closeOtherSessionTerminals(userID, keepSessionID, reason)
	rt.sftp.closeOtherSessions(userID, keepSessionID)
}

func (s *serverState) closeSSHHostConnections(userID, hostID, reason string) {
	rt := s.sshRuntime()
	rt.terminal.closeHostTerminals(userID, hostID, reason)
	rt.sftp.closeHost(userID, hostID)
}

func (s *serverState) closeAllSFTPConnections() {
	s.sshRuntime().sftp.closeAll()
}

func (s *serverState) shutdownSSH(reason string) {
	rt := s.sshRuntime()
	rt.terminal.shutdown()
	rt.sftp.closeAll()
}
