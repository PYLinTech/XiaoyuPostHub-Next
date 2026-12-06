// Package webui 在 M2 提供轻量占位首页，将在 M3 替换为嵌入的 Vue 3 完整前端产物。
package webui

import (
	"net/http"
)

const placeholderHTML = `<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><title>XiaoyuPostHub v2</title></head>
<body style="font-family:system-ui,sans-serif;max-width:680px;margin:64px auto;padding:0 20px;color:#111827">
  <h1>XiaoyuPostHub v2</h1>
  <p>后端 API 服务已就绪。完整管理台与网盘/邮箱界面将在 M3 构建并嵌入本二进制文件。</p>
  <p>快速健康检查：<a href="/api/setup/status">/api/setup/status</a></p>
</body>
</html>`

// Handler 返回 SPA 占位处理器；/api/ 与 /d/ 不落入此处。
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(placeholderHTML))
	})
}
