package httpapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNotifSafeRequestDropsCustomHeadersOnCrossOriginRedirect(t *testing.T) {
	var mu sync.Mutex
	var gotOnce struct {
		header http.Header
		body   string
	}
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 1024)
		n, _ := r.Body.Read(buf)
		mu.Lock()
		gotOnce.header = r.Header.Clone()
		gotOnce.body = string(buf[:n])
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer third.Close()

	// 使用不同 host 字符串（127.0.0.1 vs localhost 的端口差异也可，这里用 127.0.0.1 vs [::1] 不可移植，
	// 直接用两个不同端口的 httptest server 即视为不同源）。
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, third.URL+"/landing", http.StatusFound)
	}))
	defer origin.Close()

	resp, err := notifSafeRequest(nil, origin.URL+"/hook", notifSafeOptions{
		Method:  http.MethodPost,
		Body:    "secret-body",
		HasBody: true,
		Headers: map[string]string{
			"Authorization": "Bearer top-secret",
			"Cookie":        "session=abc",
			"x-api-key":     "key-123",
		},
		MaxRedirects: 3,
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotOnce.header.Get("Authorization") != "" || gotOnce.header.Get("Cookie") != "" || gotOnce.header.Get("x-api-key") != "" {
		t.Fatalf("sensitive headers leaked to cross-origin host: %+v", gotOnce.header)
	}
	if gotOnce.body != "" {
		t.Fatalf("body should be dropped after 302, got %q", gotOnce.body)
	}
}

func TestNotifSafeRequestKeepsHeadersOnSameOriginRedirect(t *testing.T) {
	var mu sync.Mutex
	var gotAuth string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hook" {
			http.Redirect(w, r, "/next", http.StatusFound)
			return
		}
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if _, err := notifSafeRequest(nil, srv.URL+"/hook", notifSafeOptions{
		Method:       http.MethodGet,
		Headers:      map[string]string{"Authorization": "Bearer keep-me"},
		MaxRedirects: 3,
		AllowPrivate: true,
	}); err != nil {
		t.Fatalf("request error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "Bearer keep-me" {
		t.Fatalf("same-origin header lost: %q", gotAuth)
	}
}

func TestNotifSafeRequestStopsCrossOrigin307WithBody(t *testing.T) {
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("cross-origin third host should not be reached for 307 with body")
		w.WriteHeader(http.StatusOK)
	}))
	defer third.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, third.URL+"/landing", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	resp, err := notifSafeRequest(nil, origin.URL+"/hook", notifSafeOptions{
		Method:       http.MethodPost,
		Body:         "secret-body",
		HasBody:      true,
		Headers:      map[string]string{"Authorization": "Bearer top-secret"},
		MaxRedirects: 3,
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 returned as-is, got %d", resp.StatusCode)
	}
}
