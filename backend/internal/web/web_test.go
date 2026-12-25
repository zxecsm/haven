package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/web"
)

var buildIDRe = regexp.MustCompile(`<meta name="haven-build" content="([a-f0-9]{16})">`)

func newStore(t *testing.T) *config.Store {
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
	return store
}

func doGet(handler http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestWebBuildInjectionAndHotReplace(t *testing.T) {
	publicDir := t.TempDir()
	indexPath := filepath.Join(publicDir, "index.html")
	writeIndex := func(html string) {
		if err := os.WriteFile(indexPath, []byte(html), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeIndex("<html><head><title>v1</title></head><body>v1</body></html>")
	store := newStore(t)
	handler := web.Handler(web.Options{PublicDir: publicDir, Config: store})

	first := doGet(handler, http.MethodGet, "/", nil)
	if first.Code != 200 {
		t.Fatalf("status=%d body=%s", first.Code, first.Body.String())
	}
	if first.Header().Get("Cache-Control") != "no-cache" || !strings.HasPrefix(first.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("headers=%v", first.Header())
	}
	m := buildIDRe.FindStringSubmatch(first.Body.String())
	if len(m) != 2 {
		t.Fatalf("missing build meta: %s", first.Body.String())
	}
	firstID := m[1]
	if !strings.Contains(first.Body.String(), `<meta name="haven-build" content="`+firstID+`">`+"\n</head>") {
		t.Fatalf("build meta placement wrong: %s", first.Body.String())
	}
	// 稳定
	second := doGet(handler, http.MethodGet, "/", nil)
	if m2 := buildIDRe.FindStringSubmatch(second.Body.String()); len(m2) != 2 || m2[1] != firstID {
		t.Fatalf("build id not stable")
	}

	// 热替换
	writeIndex("<html><head><title>v2</title></head><body>v2-a-longer-body-to-bust-the-cache</body></html>")
	third := doGet(handler, http.MethodGet, "/", nil)
	m3 := buildIDRe.FindStringSubmatch(third.Body.String())
	if len(m3) != 2 || m3[1] == firstID {
		t.Fatalf("build id should change: %v", m3)
	}
	if !strings.Contains(third.Body.String(), "v2-a-longer-body-to-bust-the-cache") {
		t.Fatalf("hot replace body not served: %s", third.Body.String())
	}

	// /index.html 走同样注入
	indexRes := doGet(handler, http.MethodGet, "/index.html", nil)
	if indexRes.Code != 200 || !buildIDRe.MatchString(indexRes.Body.String()) {
		t.Fatalf("index.html injection failed: %d %s", indexRes.Code, indexRes.Body.String())
	}
	// SPA 回退与 /api 排除
	spa := doGet(handler, http.MethodGet, "/notes/123", nil)
	if spa.Code != 200 || !strings.Contains(spa.Body.String(), "haven-build") {
		t.Fatalf("SPA fallback failed: %d", spa.Code)
	}
	api := doGet(handler, http.MethodGet, "/api/does-not-exist", nil)
	if api.Code != 404 {
		t.Fatalf("web should not handle /api: %d", api.Code)
	}
	// HEAD 无 body
	head := doGet(handler, http.MethodHead, "/", nil)
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("HEAD failed: %d len=%d", head.Code, head.Body.Len())
	}
}

func TestCustomCodeInjectionAndConfigUpdate(t *testing.T) {
	publicDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(publicDir, "index.html"), []byte("<html><head><title>x</title></head><body>body</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newStore(t)
	handler := web.Handler(web.Options{PublicDir: publicDir, Config: store})

	base := doGet(handler, http.MethodGet, "/", nil).Body.String()
	if strings.Contains(base, "haven-custom-code") {
		t.Fatalf("unexpected custom marker without config")
	}
	if _, err := store.Update(func(cfg *config.FileConfig) error {
		cfg.CustomHead = "<script>window.customHead=1</script>"
		cfg.CustomBody = "<script>window.customBody=1</script>"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	res := doGet(handler, http.MethodGet, "/", nil).Body.String()
	if !strings.Contains(res, `<meta name="haven-custom-code" content="1">`+"\n") {
		t.Fatalf("missing custom marker: %s", res)
	}
	headIdx := strings.Index(res, "<script>window.customHead=1</script>")
	markerIdx := strings.Index(res, "haven-custom-code")
	buildIdx := strings.Index(res, "haven-build")
	if !(buildIdx >= 0 && markerIdx > buildIdx && headIdx > markerIdx && headIdx < strings.Index(res, "</head>")) {
		t.Fatalf("injection order wrong: %s", res)
	}
	if !strings.Contains(res, "<script>window.customBody=1</script>\n</body>") {
		t.Fatalf("custom body injection wrong: %s", res)
	}
	// 清除后立即生效
	if _, err := store.Update(func(cfg *config.FileConfig) error {
		cfg.CustomHead = ""
		cfg.CustomBody = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cleared := doGet(handler, http.MethodGet, "/", nil).Body.String()
	if strings.Contains(cleared, "window.customHead") || strings.Contains(cleared, "haven-custom-code") {
		t.Fatalf("custom injection not cleared: %s", cleared)
	}
}

func TestStaticAssetCachingAndETag(t *testing.T) {
	publicDir := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(publicDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("index.html", "<html><head></head><body>x</body></html>")
	mustWrite("assets/index-DiwrgTda.js", "console.log(1)")
	mustWrite("icons/icon-192.png", "png")
	mustWrite("favicon.ico", "ico")
	mustWrite("manifest.json", "{}")
	mustWrite("sw.js", "// sw")
	handler := web.Handler(web.Options{PublicDir: publicDir, Config: newStore(t)})

	hashed := doGet(handler, http.MethodGet, "/assets/index-DiwrgTda.js", nil)
	if hashed.Code != 200 {
		t.Fatalf("hashed asset status=%d", hashed.Code)
	}
	cc := hashed.Header().Get("Cache-Control")
	if !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
		t.Fatalf("hashed cache-control=%q", cc)
	}
	if etag := hashed.Header().Get("ETag"); etag == "" {
		t.Fatalf("missing etag")
	} else {
		notModified := doGet(handler, http.MethodGet, "/assets/index-DiwrgTda.js", map[string]string{"If-None-Match": etag})
		if notModified.Code != http.StatusNotModified {
			t.Fatalf("expected 304, got %d", notModified.Code)
		}
	}
	for _, url := range []string{"/icons/icon-192.png", "/favicon.ico", "/manifest.json", "/sw.js"} {
		res := doGet(handler, http.MethodGet, url, nil)
		if res.Code != 200 {
			t.Fatalf("%s status=%d", url, res.Code)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s cache-control=%q", url, got)
		}
	}
	// /assets/index-*.js 已存在时直接返回静态文件；不存在的资源回退 SPA
	missing := doGet(handler, http.MethodGet, "/assets/index-missing.js", nil)
	if missing.Code != 200 || !strings.Contains(missing.Body.String(), "haven-build") {
		t.Fatalf("missing asset should fallback to index: %d", missing.Code)
	}
}

func TestWatchWebBuild(t *testing.T) {
	publicDir := t.TempDir()
	indexPath := filepath.Join(publicDir, "index.html")
	if err := os.WriteFile(indexPath, []byte("<html><head><title>v1</title></head><body>v1</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if build := web.CurrentWebBuild(publicDir); build == nil || !regexp.MustCompile(`^[a-f0-9]{16}$`).MatchString(build.ID) {
		t.Fatalf("bad build: %+v", build)
	}
	changed := make(chan string, 1)
	stop := web.WatchWebBuild(publicDir, func(build web.WebBuild) {
		changed <- build.ID
	}, 15*time.Millisecond)
	defer stop()
	if err := os.WriteFile(indexPath, []byte("<html><head><title>v3</title></head><body>v3-longer</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-changed:
		if !regexp.MustCompile(`^[a-f0-9]{16}$`).MatchString(id) {
			t.Fatalf("bad changed id=%q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not fire")
	}
}

func TestMissingIndexBehaviors(t *testing.T) {
	// Handler 创建时缺少 index -> 根路径提示
	emptyDir := t.TempDir()
	handler := web.Handler(web.Options{PublicDir: emptyDir})
	root := doGet(handler, http.MethodGet, "/", nil)
	if root.Code != 200 {
		t.Fatalf("hint status=%d", root.Code)
	}
	var hint struct {
		Name string `json:"name"`
		Hint string `json:"hint"`
	}
	if err := json.Unmarshal(root.Body.Bytes(), &hint); err != nil {
		t.Fatalf("hint json: %v body=%s", err, root.Body.String())
	}
	if hint.Name != "haven-server" || !strings.Contains(hint.Hint, "http://localhost:5556") {
		t.Fatalf("hint=%+v", hint)
	}
	if other := doGet(handler, http.MethodGet, "/other", nil); other.Code != 404 {
		t.Fatalf("non-root should 404 in hint mode: %d", other.Code)
	}

	// Handler 创建后 index 被删除 -> 503
	publicDir := t.TempDir()
	indexPath := filepath.Join(publicDir, "index.html")
	if err := os.WriteFile(indexPath, []byte("<html><head></head><body>x</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	live := web.Handler(web.Options{PublicDir: publicDir})
	if err := os.Remove(indexPath); err != nil {
		t.Fatal(err)
	}
	gone := doGet(live, http.MethodGet, "/", nil)
	if gone.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing build status=%d", gone.Code)
	}
	if gone.Body.String() != "前端构建不存在，请检查 HAVEN_PUBLIC_DIR" {
		t.Fatalf("missing build body=%q", gone.Body.String())
	}
}

func TestEmbeddedFrontendFallback(t *testing.T) {
	if build := web.CurrentWebBuild(""); build == nil {
		t.Skip("embedded frontend not built; build web and copy dist into backend/internal/web/public")
	}
	handler := web.Handler(web.Options{})
	res := doGet(handler, http.MethodGet, "/", nil)
	if res.Code != 200 {
		t.Fatalf("embedded root status=%d", res.Code)
	}
	if !buildIDRe.MatchString(res.Body.String()) {
		t.Fatalf("embedded index missing build meta")
	}
}
