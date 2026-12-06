//go:build embed_webui

package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler 返回内嵌于二进制的 Vue 3 单页应用静态资源与 SPA 兜底处理器。
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("webui: embed dist missing: " + err.Error())
	}
	indexBytes, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic("webui: index.html missing: " + err.Error())
	}
	fileSrv := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if clean == "" {
			serveIndex(w, indexBytes)
			return
		}
		if clean == "xph-sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			fileSrv.ServeHTTP(w, r)
			return
		}
		if info, statErr := fs.Stat(sub, clean); statErr == nil && !info.IsDir() {
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileSrv.ServeHTTP(w, r)
			return
		}
		serveIndex(w, indexBytes)
	})
}

func serveIndex(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(body)
}
