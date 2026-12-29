package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type terminalTestEvent struct {
	T         string `json:"t"`
	Data      string `json:"data"`
	Message   string `json:"message"`
	Reason    string `json:"reason"`
	Code      int    `json:"code"`
	Retryable bool   `json:"retryable"`
}

func terminalTestDial(env *sshTestEnv, cookie, hostID, key, origin string) (*websocket.Conn, *http.Response, error) {
	values := url.Values{}
	if hostID != "" {
		values.Set("hostId", hostID)
	}
	if key != "" {
		values.Set("key", key)
	}
	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/ws/terminal"
	if encoded := values.Encode(); encoded != "" {
		wsURL += "?" + encoded
	}
	headers := http.Header{}
	if cookie != "" {
		headers.Set("Cookie", cookie)
	}
	if origin == "" {
		origin = env.server.URL
	}
	headers.Set("Origin", origin)
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 5 * time.Second
	return dialer.Dial(wsURL, headers)
}

func terminalTestSend(t *testing.T, conn *websocket.Conn, payload any) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	if err := conn.WriteJSON(payload); err != nil {
		t.Fatalf("write json: %v", err)
	}
}

func terminalTestReadUntil(t *testing.T, conn *websocket.Conn, timeout time.Duration, cond func([]terminalTestEvent) bool) ([]terminalTestEvent, error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	events := make([]terminalTestEvent, 0)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, data, err := conn.ReadMessage()
		if err != nil {
			return events, err
		}
		var ev terminalTestEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		events = append(events, ev)
		if cond != nil && cond(events) {
			return events, nil
		}
	}
}

func terminalTestWaitEvents(t *testing.T, conn *websocket.Conn, timeout time.Duration, cond func([]terminalTestEvent) bool) []terminalTestEvent {
	t.Helper()
	events, err := terminalTestReadUntil(t, conn, timeout, cond)
	if err != nil {
		t.Fatalf("read terminal events failed: %v events=%+v", err, events)
	}
	return events
}

func terminalTestReadClose(t *testing.T, conn *websocket.Conn, timeout time.Duration) ([]terminalTestEvent, int, string) {
	t.Helper()
	events, err := terminalTestReadUntil(t, conn, timeout, nil)
	if err == nil {
		t.Fatalf("expected connection close, got events=%+v", events)
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return events, closeErr.Code, closeErr.Text
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("timeout waiting for close, events=%+v", events)
	}
	return events, 0, err.Error()
}

func terminalTestEventData(events []terminalTestEvent) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.T == "data" {
			b.WriteString(ev.Data)
		}
	}
	return b.String()
}

func TestTerminalWebSocket(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	cookie, adminID := env.login("admin", sshTestAdminPassword)
	host, port := mock.hostPort()
	hostID := sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "测试终端", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	})

	waitSessionsEmpty := func() {
		sshTestWaitFor(t, 2*time.Second, func() bool {
			mgr := env.state.sshRuntime().terminal
			mgr.mu.Lock()
			defer mgr.mu.Unlock()
			return len(mgr.sessions) == 0 && len(mgr.sessionKeys) == 0 && len(mgr.userCount) == 0
		}, "terminal sessions cleaned")
	}

	t.Run("unauth returns 4001 with error message", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, "", hostID, "unauth", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		events, code, _ := terminalTestReadClose(t, conn, 5*time.Second)
		if code != 4001 {
			t.Fatalf("close code=%d events=%+v", code, events)
		}
		var errorEvent *terminalTestEvent
		for i := range events {
			if events[i].T == "error" {
				errorEvent = &events[i]
				break
			}
		}
		if errorEvent == nil || !strings.Contains(errorEvent.Message, "登录状态已失效") || errorEvent.Retryable {
			t.Fatalf("error event=%+v events=%+v", errorEvent, events)
		}
	})

	t.Run("cross origin upgrade rejected with 403", func(t *testing.T) {
		conn, resp, err := terminalTestDial(env, cookie, hostID, "bad-origin", "http://evil.example")
		if err == nil {
			_ = conn.Close()
			t.Fatal("cross-site origin should not upgrade")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("expected 403, got status=%d err=%v", status, err)
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	})

	t.Run("missing origin upgrade rejected with 403", func(t *testing.T) {
		wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/ws/terminal?hostId=" + hostID
		headers := http.Header{}
		headers.Set("Cookie", cookie)
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err == nil {
			_ = conn.Close()
			t.Fatal("missing origin should not upgrade")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("expected 403, got status=%d err=%v", status, err)
		}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	})

	t.Run("scheme mismatch upgrade rejected with 403", func(t *testing.T) {
		httpsOrigin := strings.Replace(env.server.URL, "http://", "https://", 1)
		conn, resp, err := terminalTestDial(env, cookie, hostID, "scheme-origin", httpsOrigin)
		if err == nil {
			_ = conn.Close()
			t.Fatal("scheme mismatch origin should not upgrade")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("expected 403, got status=%d err=%v", status, err)
		}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	})

	t.Run("missing host returns 4004", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, cookie, "NO_SUCH_HOST", "missing-host", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		events, code, _ := terminalTestReadClose(t, conn, 5*time.Second)
		if code != 4004 {
			t.Fatalf("close code=%d events=%+v", code, events)
		}
		var errorEvent *terminalTestEvent
		for i := range events {
			if events[i].T == "error" {
				errorEvent = &events[i]
				break
			}
		}
		if errorEvent == nil || !strings.Contains(errorEvent.Message, "SSH 配置不存在") || errorEvent.Retryable {
			t.Fatalf("error event=%+v events=%+v", errorEvent, events)
		}
	})

	t.Run("connect initial size UTF-8 split and input echo", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, cookie, hostID, "tab-basic", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		terminalTestSend(t, conn, map[string]any{"t": "resize", "cols": 123, "rows": 41})
		events := terminalTestWaitEvents(t, conn, 5*time.Second, func(events []terminalTestEvent) bool {
			ready := false
			for _, ev := range events {
				if ev.T == "ready" {
					ready = true
				}
			}
			return ready && strings.Contains(terminalTestEventData(events), "你好，终端")
		})
		output := terminalTestEventData(events)
		if !strings.Contains(output, "你好，终端") || strings.Contains(output, "\uFFFD") {
			t.Fatalf("initial output=%q", output)
		}
		sshTestWaitFor(t, 3*time.Second, func() bool {
			cols, rows := mock.size()
			return cols == 123 && rows == 41
		}, "pty size 123x41")
		terminalTestSend(t, conn, map[string]any{"t": "input", "data": "echo hi\r"})
		echoEvents := terminalTestWaitEvents(t, conn, 5*time.Second, func(events []terminalTestEvent) bool {
			return strings.Contains(terminalTestEventData(events), "echo hi")
		})
		if !strings.Contains(terminalTestEventData(echoEvents), "echo hi") {
			t.Fatalf("echo output missing: %+v", echoEvents)
		}
		// 应用层 ping/pong
		terminalTestSend(t, conn, map[string]any{"t": "ping"})
		terminalTestWaitEvents(t, conn, 3*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "pong" {
					return true
				}
			}
			return false
		})
		// 客户端正常关闭应保留 1000
		if err := conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second)); err != nil {
			t.Fatalf("close control: %v", err)
		}
		_, code, _ := terminalTestReadClose(t, conn, 3*time.Second)
		_ = conn.Close()
		if code != 1000 {
			t.Fatalf("client normal close code=%d", code)
		}
		waitSessionsEmpty()
	})

	t.Run("same key reconnect replaces old connection", func(t *testing.T) {
		first, _, err := terminalTestDial(env, cookie, hostID, "tab-reuse", "")
		if err != nil {
			t.Fatalf("dial first: %v", err)
		}
		terminalTestWaitEvents(t, first, 5*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "ready" {
					return true
				}
			}
			return false
		})
		second, _, err := terminalTestDial(env, cookie, hostID, "tab-reuse", "")
		if err != nil {
			t.Fatalf("dial second: %v", err)
		}
		terminalTestWaitEvents(t, second, 5*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "ready" {
					return true
				}
			}
			return false
		})
		_, closeCode, _ := terminalTestReadClose(t, first, 3*time.Second)
		_ = first.Close()
		if closeCode != 4009 {
			t.Fatalf("old connection should close with 4009, got %d", closeCode)
		}
		if err := second.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second)); err != nil {
			t.Fatalf("close second: %v", err)
		}
		_, _, _ = terminalTestReadClose(t, second, 3*time.Second)
		_ = second.Close()
		waitSessionsEmpty()
	})

	t.Run("session close sends 4001 with reason", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, cookie, hostID, "tab-session", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		terminalTestWaitEvents(t, conn, 5*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "ready" {
					return true
				}
			}
			return false
		})
		sessions, err := env.db.Sessions.ListByUser(context.Background(), adminID, time.Now().UnixMilli())
		if err != nil || len(sessions) == 0 {
			t.Fatalf("list login sessions: %v", err)
		}
		env.state.closeSSHSessionConnections(sessions[0].ID, "session revoked")
		events, code, _ := terminalTestReadClose(t, conn, 3*time.Second)
		if code != 4001 {
			t.Fatalf("close code=%d events=%+v", code, events)
		}
		foundReason := false
		for _, ev := range events {
			if ev.T == "close" && ev.Reason == "session revoked" {
				foundReason = true
			}
		}
		if !foundReason {
			t.Fatalf("missing close reason: %+v", events)
		}
		waitSessionsEmpty()
	})

	t.Run("account close sends 4001 with reason", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, cookie, hostID, "tab-revoked", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		terminalTestWaitEvents(t, conn, 5*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "ready" {
					return true
				}
			}
			return false
		})
		env.state.closeSSHUserConnections(adminID, "password changed")
		events, code, _ := terminalTestReadClose(t, conn, 3*time.Second)
		if code != 4001 {
			t.Fatalf("close code=%d events=%+v", code, events)
		}
		foundReason := false
		for _, ev := range events {
			if ev.T == "close" && ev.Reason == "password changed" {
				foundReason = true
			}
		}
		if !foundReason {
			t.Fatalf("missing close reason: %+v", events)
		}
		waitSessionsEmpty()
	})

	t.Run("concurrency and upgrade limits", func(t *testing.T) {
		mgr := env.state.sshRuntime().terminal
		limitUser := "limit-user"
		for i := 0; i < terminalMaxSessionsPerUser; i++ {
			if !mgr.reserveSlot(limitUser) {
				t.Fatalf("reserve slot %d failed", i)
			}
		}
		if mgr.reserveSlot(limitUser) {
			t.Fatalf("reserve slot over limit should fail")
		}
		for i := 0; i < terminalMaxSessionsPerUser; i++ {
			mgr.releaseSlot(limitUser)
		}
		rateUser := "rate-user"
		for i := 0; i < terminalMaxUpgradesPerMinute; i++ {
			if !mgr.allowUpgrade(rateUser) {
				t.Fatalf("upgrade attempt %d failed", i)
			}
		}
		if mgr.allowUpgrade(rateUser) {
			t.Fatalf("upgrade attempt over limit should fail")
		}
	})

	t.Run("shutdown closes with 1012 and releases resources", func(t *testing.T) {
		conn, _, err := terminalTestDial(env, cookie, hostID, "tab-shutdown", "")
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		terminalTestWaitEvents(t, conn, 5*time.Second, func(events []terminalTestEvent) bool {
			for _, ev := range events {
				if ev.T == "ready" {
					return true
				}
			}
			return false
		})
		env.state.shutdownSSH("test")
		_, code, text := terminalTestReadClose(t, conn, 3*time.Second)
		_ = conn.Close()
		if code != 1012 {
			t.Fatalf("shutdown close code=%d text=%q", code, text)
		}
		if text != "shutdown" {
			t.Fatalf("shutdown close text=%q", text)
		}
		waitSessionsEmpty()
		sshTestWaitFor(t, 3*time.Second, func() bool {
			return mock.activeConnectionCount() == 0
		}, "mock ssh connections closed")
	})
}
