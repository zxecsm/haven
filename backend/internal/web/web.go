// Package web 内嵌并托管前端构建产物，支持 SPA 回退、版本/自定义代码注入与缓存策略。
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
)

//go:embed all:public
var embedded embed.FS

// Options 控制静态资源来源与动态配置。
type Options struct {
	// PublicDir 非空时从磁盘目录读取（本地开发/外部目录），否则使用内嵌产物。
	PublicDir string
	// Config 提供 customHead / customBody 热更新；为零值时不做自定义注入。
	Config *config.Store
}

var hashedAssetRe = regexp.MustCompile(`(?i)/assets/[^/]+-[A-Za-z0-9_-]{8,}\.[a-z0-9]+$`)

func indexExists(publicDir string) bool {
	if publicDir == "" {
		info, err := fs.Stat(embeddedPublicFS(), "index.html")
		return err == nil && !info.IsDir()
	}
	info, err := os.Stat(filepath.Join(publicDir, "index.html"))
	return err == nil && info.Mode().IsRegular()
}

func staticRoot(publicDir string) fs.FS {
	if publicDir != "" {
		if info, err := os.Stat(publicDir); err == nil && info.IsDir() {
			return os.DirFS(publicDir)
		}
		return nil
	}
	return embeddedPublicFS()
}

func renderIndex(html string, build *WebBuild, store *config.Store) string {
	html = strings.Replace(html, "</head>", `<meta name="haven-build" content="`+build.ID+`">`+"\n</head>", 1)
	if store == nil {
		return html
	}
	cfg := store.Get()
	hasCustom := strings.TrimSpace(cfg.CustomHead) != "" || strings.TrimSpace(cfg.CustomBody) != ""
	if hasCustom {
		html = strings.Replace(html, "</head>", `<meta name="haven-custom-code" content="1">`+"\n</head>", 1)
	}
	if strings.TrimSpace(cfg.CustomHead) != "" {
		html = strings.Replace(html, "</head>", cfg.CustomHead+"\n</head>", 1)
	}
	if strings.TrimSpace(cfg.CustomBody) != "" {
		html = strings.Replace(html, "</body>", cfg.CustomBody+"\n</body>", 1)
	}
	return html
}

func sendIndex(w http.ResponseWriter, r *http.Request, opts Options) {
	build := CurrentWebBuild(opts.PublicDir)
	if build == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("前端构建不存在，请检查 HAVEN_PUBLIC_DIR"))
		}
		return
	}
	html := renderIndex(build.HTML, build, opts.Config)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(html))
	}
}

func hintResponse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	data, _ := json.Marshal(struct {
		Name string `json:"name"`
		Hint string `json:"hint"`
	}{
		Name: "haven-server",
		Hint: "前端开发请访问 Vite（默认 http://localhost:5556），API 前缀 /api，实时通道 /ws",
	})
	_, _ = w.Write(data)
}

func serveStatic(w http.ResponseWriter, r *http.Request, root fs.FS, rel string) bool {
	// 拒绝隐藏文件、反斜杠和非法 fs 路径；命中后回退 SPA index（对齐旧版 express.static 的 dotfiles: ignore）。
	if rel == "" || !fs.ValidPath(rel) || strings.Contains(rel, "\\") || strings.ContainsRune(rel, '\x00') {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	info, err := fs.Stat(root, rel)
	if err != nil || info.IsDir() {
		return false
	}
	data, err := fs.ReadFile(root, rel)
	if err != nil {
		return false
	}
	cacheControl := "no-cache"
	if hashedAssetRe.MatchString("/" + rel) {
		cacheControl = "public, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cacheControl)
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	etag := fmt.Sprintf(`W/"%x-%x"`, info.Size(), info.ModTime().UnixMilli())
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	modTime := info.ModTime()
	if info.ModTime().IsZero() {
		modTime = time.Time{}
	}
	http.ServeContent(w, r, rel, modTime, bytes.NewReader(data))
	return true
}

// Handler 返回静态资源处理器；不存在前端产物时仅提供根路径提示。
func Handler(opts Options) http.Handler {
	if !indexExists(opts.PublicDir) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/" {
				hintResponse(w, r)
				return
			}
			http.NotFound(w, r)
		})
	}
	root := staticRoot(opts.PublicDir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		if clean == "/api" || strings.HasPrefix(clean, "/api/") {
			http.NotFound(w, r)
			return
		}
		if clean == "/index.html" {
			sendIndex(w, r, opts)
			return
		}
		rel := strings.TrimPrefix(clean, "/")
		if rel != "" && root != nil {
			if serveStatic(w, r, root, rel) {
				return
			}
		}
		sendIndex(w, r, opts)
	})
}
