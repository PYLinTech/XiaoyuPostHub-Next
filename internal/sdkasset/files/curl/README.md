# curl 速查（用户态 API · SDK v6）

站点地址在根目录 `config.json` 中维护，以下 `$BASE` 示例使用该地址。**本速查仅包含用户态接口（无管理中心接口）**，所有网盘路径参数均相对于 API Key 绑定的工作区根目录。

涉及密文解密（`direct` / `proxy` 交付计划）与前端 WebCrypto 的完整交付流程，请运行本包中的 `go/`、`node/` 或 `python/` 示例；`curl` 适合目录管理、`upload` 直传、查看公开信息、以及 `proxy_decrypt` 明文流与 `/d/{token}` 直链下载。

```bash
export XIAOYU_API_KEY="xphk_..."
BASE="http://127.0.0.1:8080"

# 版本查询（公开接口，无需 API Key）
curl -sS "$BASE/api/sdk/version"

# 当前身份与配额
curl -sS "$BASE/api/auth/profile" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 列目录、搜索、属性与统计
curl -sS "$BASE/api/fs/list?path=/" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/fs/search?q=report" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/fs/stat?path=/docs/a.txt" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/fs/stats?path=/docs" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 新建目录 / 重命名 / 移动 / 删除
curl -sS "$BASE/api/fs/mkdir" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"parentPath":"/","name":"docs"}'
curl -sS "$BASE/api/fs/rename" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"path":"/docs/a.txt","newName":"b.txt"}'
curl -sS "$BASE/api/fs/move" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"path":"/docs/b.txt","destParent":"/archive"}'
curl -sS "$BASE/api/fs/delete" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"path":"/archive/b.txt"}'
```

## 上传

小文件可直接用 `multipart/form-data` 直传接口（`POST /api/fs/upload`）；大文件与断点续传请使用 `/api/upload/init` → `/api/upload/{session}/chunk/{index}` → `/api/upload/{session}/complete`：

```bash
# 单次直传（conflictAction 可选 rename / overwrite / skip）
curl -sS -F "parentPath=/docs" -F "conflictAction=rename" -F "file=@./a.txt" \
  -H "Authorization: Bearer $XIAOYU_API_KEY" "$BASE/api/fs/upload"

# 查看当前进行中（receiving / finalizing）的上传任务与单会话状态
curl -sS "$BASE/api/upload/tasks" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/upload/<session>" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 补充 SHA-256 秒传检测
curl -sS -X POST "$BASE/api/upload/<session>/resolve" \
  -H "Authorization: Bearer $XIAOYU_API_KEY" -H "Content-Type: application/json" \
  -d '{"checksum":"<64 位十六进制 SHA-256>"}'

# 取消会话
curl -sS -X POST "$BASE/api/upload/<session>/cancel" -H "Authorization: Bearer $XIAOYU_API_KEY"
```

## 交付计划与下载

`/api/fs/download` 与 `/api/fs/preview` 按目标文件所在存储池及可选 `preferMode` 返回交付计划：
- `preferMode` 可选 `direct` / `proxy` / `proxy_decrypt`；
- 不传 `clientPublicKey` 时直接走 `proxy_decrypt`（服务端流式解密输出明文）；
- 交付计划固定携带 `localDecryptMaxBytes`（单位字节），该阈值由服务端动态配置 `delivery.local_decrypt_max_bytes` 决定（默认 300 MiB，后台管理中心可调，范围 `1 MiB~2 GiB`）；下载用途（`/api/fs/download`）下若明文体积超过该上限，服务端会自动降级返回 `mode=proxy_decrypt`、`contentForm=plaintext` 明文流计划。

```bash
# 申请服务端明文流计划（proxy_decrypt）
curl -sS "$BASE/api/fs/download" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"path":"/docs/a.txt","preferMode":"proxy_decrypt"}'

# 拉取明文流（服务端在流传输完成时自动结算，勿再调用 /api/fs/settle）
curl -fSL "$BASE/api/fs/stream?ticket=<ticketId>" \
  -H "Authorization: Bearer $XIAOYU_API_KEY" -o a.txt

# 申请密文直出/代理计划（可选代传访客 clientIp，仅 API Key 生效）
curl -sS "$BASE/api/fs/download" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"path":"/docs/a.txt","clientPublicKey":"<base64 SPKI>","clientIp":"<访客IP>"}'

# 密文计划（direct / proxy）完成后回执结算；失败请勿回执，等待到期自动退款
# 注意：proxy_decrypt 明文流由服务端自动结算，勿调用 /api/fs/settle（会被拒绝）
curl -sS "$BASE/api/fs/settle" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"ticketId":"<ticketId>","bytes":1024}'
```

## 分享与取件码

```bash
# 创建分享（accessMode: public / password / login / restricted；文件或目录类型由目标节点自动判定）
curl -sS "$BASE/api/share" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"path":"/docs/a.txt","accessMode":"public","maxViews":10,"maxDeliveries":5}'

# 列表与局部更新（支持 path 换绑、disabled、maxViews 等，传 0 可清除上限）
curl -sS "$BASE/api/share?limit=100&offset=0" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X PATCH "$BASE/api/share/<share.id>" \
  -H "Authorization: Bearer $XIAOYU_API_KEY" -H "Content-Type: application/json" \
  -d '{"disabled":true,"expectUpdatedAt":<share.updatedAt>}'

# 访问日志与取件码
curl -sS "$BASE/api/share/<share.id>/accesses?limit=100" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/share/<share.id>/pickup" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"maxUses":1}'
curl -sS "$BASE/api/share/<share.id>/pickup" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X DELETE "$BASE/api/pickup/<pickup.code>" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X DELETE "$BASE/api/share/<share.id>" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 公开访问与取件码解析（支持 download / preview）
curl -sS -X POST "$BASE/api/s/<share.id>/resolve" -H "Content-Type: application/json" -d '{}'
curl -sS -X POST "$BASE/api/s/<share.id>/list" -H "Content-Type: application/json" -d '{"relPath":"/sub"}'
curl -sS -X POST "$BASE/api/p/<code>/resolve"
curl -sS -X POST "$BASE/api/p/<code>/preview" -H "Content-Type: application/json" -d '{}'
```

## 直链（/d/{token}）

```bash
# 创建、列表与修改（expiresAt=0 表示永久，maxHits=0 表示不限）
curl -sS "$BASE/api/direct-link" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" -d '{"path":"/docs/a.txt","expiresAt":0,"maxHits":0}'
curl -sS "$BASE/api/direct-link?limit=100&offset=0" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X PATCH "$BASE/api/direct-link/<link.id>" \
  -H "Authorization: Bearer $XIAOYU_API_KEY" -H "Content-Type: application/json" \
  -d '{"maxHits":10,"expectUpdatedAt":<link.updatedAt>}'
curl -sS "$BASE/api/direct-link/<link.id>/target" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/direct-link/nodes?checksums=<sha256>" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X DELETE "$BASE/api/direct-link/<link.id>" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 下载公开直链（明文输出 + HTTP 206 Range）
curl -fSL "$BASE/d/<link.id>" -o a.txt
curl -fSL -C - "$BASE/d/<link.id>" -o a.txt
curl -fsSI "$BASE/d/<link.id>"
```

## 云下载（Cloud Download）

云下载为服务端异步任务，需用户组「上传」权限与 `fs:write`（查询与列表仅需 `fs:read`），保存路径受 API Key 工作区目录隔离。

```bash
# 创建云下载任务（默认保存到工作区根目录，自动命名，重名策略为 rename）
curl -sS -X POST "$BASE/api/cloud-download" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com/archive.zip"}'

# 创建云下载任务（指定目标目录、自定义文件名与重名策略：rename / overwrite / skip）
curl -sS -X POST "$BASE/api/cloud-download" -H "Authorization: Bearer $XIAOYU_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com/archive.zip","parentPath":"/downloads","fileName":"release.zip","conflictAction":"rename"}'

# 查询任务列表（status 可选 all / active / queued / downloading / saving / done / failed / canceled）
curl -sS "$BASE/api/cloud-download?status=all&limit=50&offset=0" \
  -H "Authorization: Bearer $XIAOYU_API_KEY"

# 查询单条任务详情（用于异步轮询直到 state 进入 done / failed / canceled）
curl -sS "$BASE/api/cloud-download/<task.id>" -H "Authorization: Bearer $XIAOYU_API_KEY"

# 取消排队中或执行中的任务
curl -sS -X POST "$BASE/api/cloud-download/<task.id>/cancel" \
  -H "Authorization: Bearer $XIAOYU_API_KEY"

# 重试失败（failed）或已取消（canceled）的任务
curl -sS -X POST "$BASE/api/cloud-download/<task.id>/retry" \
  -H "Authorization: Bearer $XIAOYU_API_KEY"

# 删除任务记录（不影响已保存到网盘的文件）
curl -sS -X DELETE "$BASE/api/cloud-download/<task.id>" \
  -H "Authorization: Bearer $XIAOYU_API_KEY"
```

说明：
- **异步轮询**：创建后定时请求 `GET /api/cloud-download/<task.id>`，观察 `data.task.state` 从 `queued` → `downloading` → `saving` 进入终态 `done` / `failed` / `canceled`；失败时检查 `data.task.errorCode` 与 `data.task.error`。
- **错误信封与安全错误码**：非 2xx 或业务失败返回 `{"ok":false,"error":{"code":"...","message":"...","detail":"..."}}`；常见安全与限额错误码包括 `invalid_url`、`ssrf_blocked`、`too_many_redirects`、`protocol_downgrade`、`timeout`、`size_limit_exceeded`、`quota_exceeded`、`upstream_http_error`、`conflict`、`permission_denied`。
- **SSRF 与限额摘要**：仅允许公网 `http`/`https`，连接前做 DNS 解析校验防重绑定，重定向最多 5 跳且逐跳校验，禁止 `https`→`http` 降级，错误均脱敏；单文件默认上限 2 GiB（且不超过站点 `upload.max_file_bytes`），每用户活跃 5 / 并发 2、全局活跃 100，总超时 30 分钟、空闲 60 秒，任务记录保留 7 天。

## 回收站与公告

```bash
curl -sS "$BASE/api/archive?limit=100&offset=0" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X POST "$BASE/api/archive/<batch.id>/restore" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X POST "$BASE/api/archive/<batch.id>/clear" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS -X POST "$BASE/api/archive/clear-all" -H "Authorization: Bearer $XIAOYU_API_KEY"
curl -sS "$BASE/api/announcements?kinds=announcement,message" -H "Authorization: Bearer $XIAOYU_API_KEY"
```

## 响应说明

- 返回中的 `stat` 节点详情位于 `data.node` 下（包含 `size`、`nodeType`、`path`、`checksum`、`mtime`、`nodeStatus`）。
- 跨域网页直接以 `fetch`/XHR 请求 `/api/*` 时，需将网页 origin 加入站点「跨域访问」配置；对象存储直出跨域需在存储桶端配置 CORS。
