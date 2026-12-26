package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zxecsm/haven/backend/internal/config"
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

func indexFS(indexHTML string) fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(indexHTML)},
	}
}

func TestWebBuildInjectionAndSPAFallback(t *testing.T) {
	root := indexFS("<html><head><title>v1</title></head><body>v1</body></html>")
	store := newStore(t)
	h := handler(root, Options{Config: store})

	first := doGet(h, http.MethodGet, "/", nil)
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
	second := doGet(h, http.MethodGet, "/", nil)
	if m2 := buildIDRe.FindStringSubmatch(second.Body.String()); len(m2) != 2 || m2[1] != firstID {
		t.Fatalf("build id not stable")
	}
	// /index.html 走同样注入
	indexRes := doGet(h, http.MethodGet, "/index.html", nil)
	if indexRes.Code != 200 || !buildIDRe.MatchString(indexRes.Body.String()) {
		t.Fatalf("index.html injection failed: %d %s", indexRes.Code, indexRes.Body.String())
	}
	// SPA 回退与 /api 排除
	spa := doGet(h, http.MethodGet, "/notes/123", nil)
	if spa.Code != 200 || !strings.Contains(spa.Body.String(), "haven-build") {
		t.Fatalf("SPA fallback failed: %d", spa.Code)
	}
	api := doGet(h, http.MethodGet, "/api/does-not-exist", nil)
	if api.Code != 404 {
		t.Fatalf("web should not handle /api: %d", api.Code)
	}
	if rootAPI := doGet(h, http.MethodGet, "/api", nil); rootAPI.Code != 404 {
		t.Fatalf("web should not handle /api root: %d", rootAPI.Code)
	}
	// HEAD 无 body
	head := doGet(h, http.MethodHead, "/", nil)
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("HEAD failed: %d len=%d", head.Code, head.Body.Len())
	}
}

func TestCustomCodeInjectionAndConfigUpdate(t *testing.T) {
	root := indexFS("<html><head><title>x</title></head><body>body</body></html>")
	store := newStore(t)
	h := handler(root, Options{Config: store})

	base := doGet(h, http.MethodGet, "/", nil).Body.String()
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
	res := doGet(h, http.MethodGet, "/", nil).Body.String()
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
	cleared := doGet(h, http.MethodGet, "/", nil).Body.String()
	if strings.Contains(cleared, "window.customHead") || strings.Contains(cleared, "haven-custom-code") {
		t.Fatalf("custom injection not cleared: %s", cleared)
	}
}

func TestStaticAssetCachingAndETag(t *testing.T) {
	root := fstest.MapFS{
		"index.html":               &fstest.MapFile{Data: []byte("<html><head></head><body>x</body></html>")},
		"assets/index-DiwrgTda.js": &fstest.MapFile{Data: []byte("console.log(1)")},
		"icons/icon-192.png":       &fstest.MapFile{Data: []byte("png")},
		"favicon.ico":              &fstest.MapFile{Data: []byte("ico")},
		"manifest.json":            &fstest.MapFile{Data: []byte("{}")},
		"sw.js":                    &fstest.MapFile{Data: []byte("// sw")},
	}
	h := handler(root, Options{Config: newStore(t)})

	hashed := doGet(h, http.MethodGet, "/assets/index-DiwrgTda.js", nil)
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
		notModified := doGet(h, http.MethodGet, "/assets/index-DiwrgTda.js", map[string]string{"If-None-Match": etag})
		if notModified.Code != http.StatusNotModified {
			t.Fatalf("expected 304, got %d", notModified.Code)
		}
	}
	for _, url := range []string{"/icons/icon-192.png", "/favicon.ico", "/manifest.json", "/sw.js"} {
		res := doGet(h, http.MethodGet, url, nil)
		if res.Code != 200 {
			t.Fatalf("%s status=%d", url, res.Code)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s cache-control=%q", url, got)
		}
	}
	// /assets/index-*.js 已存在时直接返回静态文件；不存在的资源回退 SPA
	missing := doGet(h, http.MethodGet, "/assets/index-missing.js", nil)
	if missing.Code != 200 || !strings.Contains(missing.Body.String(), "haven-build") {
		t.Fatalf("missing asset should fallback to index: %d", missing.Code)
	}
}

func TestHiddenFileRejected(t *testing.T) {
	root := indexFS("<html><head></head><body>x</body></html>")
	root[".env"] = &fstest.MapFile{Data: []byte("SECRET=1")}
	h := handler(root, Options{})

	res := doGet(h, http.MethodGet, "/.env", nil)
	if res.Code != 200 || res.Body.String() == "SECRET=1" {
		t.Fatalf("hidden file should fallback to index, code=%d body=%s", res.Code, res.Body.String())
	}
}

func TestMissingIndexBehaviors(t *testing.T) {
	// 缺少 index -> 根路径提示，其余 404
	h := handler(fstest.MapFS{}, Options{})
	root := doGet(h, http.MethodGet, "/", nil)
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
	if other := doGet(h, http.MethodGet, "/other", nil); other.Code != 404 {
		t.Fatalf("non-root should 404 in hint mode: %d", other.Code)
	}
}

func TestEmbeddedFrontendFallback(t *testing.T) {
	build := CurrentWebBuild()
	if build == nil {
		t.Skip("embedded frontend not built; build web and copy dist into backend/internal/web/public")
	}
	h := Handler(Options{})
	res := doGet(h, http.MethodGet, "/", nil)
	if res.Code != 200 {
		t.Fatalf("embedded root status=%d", res.Code)
	}
	if !strings.Contains(res.Body.String(), `<meta name="haven-build" content="`+build.ID+`">`) {
		t.Fatalf("embedded index missing build meta")
	}
}
