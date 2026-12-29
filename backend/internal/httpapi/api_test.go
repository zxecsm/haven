package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/httpapi"
	"github.com/zxecsm/haven/backend/internal/httpapi/openapi"
)

func newTestEngine(t *testing.T) http.Handler {
	t.Helper()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, env)
	if err != nil {
		t.Fatal(err)
	}
	return httpapi.New(httpapi.Deps{
		Env:    env,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
		Web: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>placeholder</html>"))
		}),
	})
}

func TestHealth(t *testing.T) {
	engine := newTestEngine(t)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("content-type = %q", ct)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Error("missing X-Request-Id")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing security header")
	}
	var body openapi.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if body.Status != "ok" || body.Time <= 0 {
		t.Fatalf("unexpected health body: %+v", body)
	}
}

func TestGlobalSecurityHeadersIncludeCSP(t *testing.T) {
	engine := newTestEngine(t)
	for _, target := range []string{"/api/health", "/notes"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		csp := rec.Header().Get("Content-Security-Policy")
		if csp == "" || !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "object-src 'none'") {
			t.Fatalf("%s missing global CSP: %q", target, csp)
		}
	}
}

func TestRequestIDPassthroughOnlyWhenSafe(t *testing.T) {
	engine := newTestEngine(t)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("X-Request-Id", "upstream-123")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "upstream-123" {
		t.Errorf("safe request id not passed through: %q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("X-Request-Id", "bad id\r\n<script>")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got == "" || got == "bad id\r\n<script>" {
		t.Errorf("unsafe request id not replaced: %q", got)
	}
}

func TestAPINotFoundProblem(t *testing.T) {
	engine := newTestEngine(t)
	req := httptest.NewRequest(http.MethodGet, "/api/does-not-exist?token=secret", nil)
	req.Header.Set("X-Request-Id", "req-404")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json; charset=utf-8" {
		t.Errorf("content-type = %q", ct)
	}
	var problem httpapi.ProblemDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Type != "about:blank" || problem.Code != "ROUTE_NOT_FOUND" || problem.Status != 404 {
		t.Fatalf("unexpected problem: %+v", problem)
	}
	if problem.RequestID != "req-404" {
		t.Errorf("requestId = %q", problem.RequestID)
	}
	if problem.Instance != "/api/does-not-exist?token=%5Bredacted%5D" {
		t.Errorf("instance not redacted: %q", problem.Instance)
	}
}

func TestNonAPIRouteFallsBackToWeb(t *testing.T) {
	engine := newTestEngine(t)
	req := httptest.NewRequest(http.MethodGet, "/notes", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>placeholder</html>" {
		t.Fatalf("spa fallback failed: status=%d body=%q", rec.Code, rec.Body.String())
	}
}
