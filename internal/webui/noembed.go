//go:build !embed_webui

package webui

import "net/http"

const placeholderHTML = `<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><title>XiaoyuPostHub v2</title></head>
<body style="font-family:system-ui,sans-serif;max-width:680px;margin:64px auto;padding:0 20px;color:#111827">
  <h1>XiaoyuPostHub v2</h1>
  <p>当前以无前端内嵌模式构建，请使用 <code>./build.sh</code> 构建嵌入界面。</p>
  <p>快速健康检查：<a href="/api/setup/status">/api/setup/status</a></p>
</body>
</html>`

// Handler 返回未嵌入前端资源时的占位 SPA 处理器。
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(placeholderHTML))
	})
}
