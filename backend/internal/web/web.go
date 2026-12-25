// Package web 内嵌并托管前端构建产物，支持 SPA 回退。
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed all:public
var embedded embed.FS

// Options 控制静态资源来源。
type Options struct {
	// PublicDir 非空时从磁盘目录读取（本地开发/外部目录），否则使用内嵌产物。
	PublicDir string
}

// Handler 返回静态资源处理器；未命中的非文件路径回退到 index.html。
func Handler(opts Options) http.Handler {
	var root fs.FS
	if opts.PublicDir != "" {
		if info, err := os.Stat(opts.PublicDir); err == nil && info.IsDir() {
			root = os.DirFS(opts.PublicDir)
		}
	}
	if root == nil {
		sub, err := fs.Sub(embedded, "public")
		if err == nil {
			root = sub
		}
	}
	index, indexErr := fs.ReadFile(root, "index.html")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		rel := strings.TrimPrefix(clean, "/")
		if rel != "" {
			if f, err := root.Open(rel); err == nil {
				info, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && !info.IsDir() && rel != "index.html" {
					if rel == "sw.js" {
						w.Header().Set("Cache-Control", "no-cache")
					}
					http.FileServer(http.FS(root)).ServeHTTP(w, r)
					return
				}
			}
		}
		if indexErr != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write([]byte("Haven backend is running. Build the frontend with `make web` or `make build`.\n"))
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(index)
		}
	})
}
