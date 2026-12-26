package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sync"
)

// WebBuild 描述内嵌前端 index.html 构建。
type WebBuild struct {
	ID   string
	HTML string
}

func embeddedPublicFS() fs.FS {
	sub, err := fs.Sub(embedded, "public")
	if err != nil {
		return embedded
	}
	return sub
}

func loadBuild(root fs.FS) *WebBuild {
	data, err := fs.ReadFile(root, "index.html")
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(data)
	return &WebBuild{
		ID:   hex.EncodeToString(sum[:])[:16],
		HTML: string(data),
	}
}

var embeddedBuild = sync.OnceValue(func() *WebBuild {
	return loadBuild(embeddedPublicFS())
})

// CurrentWebBuild 返回内嵌前端构建信息；未嵌入 index.html 时返回 nil。
func CurrentWebBuild() *WebBuild {
	return embeddedBuild()
}
