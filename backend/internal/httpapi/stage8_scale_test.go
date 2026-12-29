package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestStage8HundredWSConnectionsBroadcast 验证 10 个用户各 10 连接（共 100 WS 连接）的鉴权、订阅与事件广播。
func TestStage8HundredWSConnectionsBroadcast(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	srv := httptest.NewServer(ts.engine)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	const users = 10
	const perUser = 10
	type userGroup struct {
		cookie  string
		clients []*websocket.Conn
	}
	groups := make([]*userGroup, 0, users)
	defer func() {
		for _, g := range groups {
			for _, c := range g.clients {
				_ = c.Close()
			}
		}
	}()

	startDial := time.Now()
	for u := 0; u < users; u++ {
		username := fmt.Sprintf("wsuser%d", u)
		ts.createUser(username, username, "ws-pass-123", "member", false)
		cookie, _ := ts.login(username, "ws-pass-123")
		group := &userGroup{cookie: cookie}
		groups = append(groups, group)
		header := http.Header{}
		header.Set("Cookie", cookie)
		header.Set("Origin", srv.URL)
		for i := 0; i < perUser; i++ {
			c, _, err := websocket.DefaultDialer.Dial(wsURL, header)
			if err != nil {
				t.Fatalf("dial user %d conn %d: %v", u, i, err)
			}
			group.clients = append(group.clients, c)
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			var handshake map[string]any
			if err := c.ReadJSON(&handshake); err != nil {
				t.Fatalf("handshake %d/%d: %v", u, i, err)
			}
			if handshake["t"] != "haven" {
				t.Fatalf("unexpected handshake: %+v", handshake)
			}
			if err := c.WriteJSON(map[string]any{"t": "sub", "topics": []string{"notes"}}); err != nil {
				t.Fatalf("sub %d/%d: %v", u, i, err)
			}
			var subReply map[string]any
			if err := c.ReadJSON(&subReply); err != nil {
				t.Fatalf("sub reply %d/%d: %v", u, i, err)
			}
		}
	}
	dialElapsed := time.Since(startDial)

	start := time.Now()
	for u, group := range groups {
		res := ts.do(http.MethodPost, "/api/notes", requestOptions{
			cookie: group.cookie,
			body:   map[string]any{"title": fmt.Sprintf("WS 100 连接广播 %d", u), "content": "broadcast"},
		})
		if res.code != http.StatusCreated {
			t.Fatalf("create note user %d=%d %s", u, res.code, res.body)
		}
		for i, c := range group.clients {
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, raw, err := c.ReadMessage()
			if err != nil {
				t.Fatalf("read event %d/%d: %v", u, i, err)
			}
			var evt struct {
				T     string `json:"t"`
				Topic string `json:"topic"`
				Seq   int64  `json:"seq"`
				TS    int64  `json:"ts"`
				Data  any    `json:"data"`
			}
			if err := json.Unmarshal(raw, &evt); err != nil {
				t.Fatalf("decode event %d/%d: %v", u, i, err)
			}
			if evt.T != "event" || evt.Topic != "notes" || evt.Seq == 0 || evt.TS == 0 || evt.Data == nil {
				t.Fatalf("bad event %d/%d: %s", u, i, raw)
			}
		}
	}
	t.Logf("ws100: dial+login+sub %v, 10x10 broadcast receive %v", dialElapsed, time.Since(start))
}
