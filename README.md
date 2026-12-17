# XiaoyuPostHub-Next

**XiaoyuPostHub-Next** 是一套面向自托管场景的加密网盘与入站邮件收信系统，基于 **XPH1（`XPHCRPT1`）分块静态加密** 与 **多存储池调度架构（本地目录 + 腾讯云 COS 对象存储）** 构建，整合网盘文件管理与多格式在线预览、分享/取件码/直链、SMTP 入站收信、用户态 API Key（含多语言 SDK）以及管理中心，支持编译为**单个零 CGO 可执行文件**部署。

---

## 核心特性

### 1. 多存储池与静态加密架构
- **双存储驱动**：同时支持 **本地磁盘存储池（`local`）** 与 **对象存储池（`object`，腾讯云 COS）**，支持多池并存、优先级溢出调度、默认存储池指定、用户组默认池绑定、单文件上限与池容量配额，以及上传/下载并发信号量控制。
- **XPH1 静态加密**：所有文件在写入存储层前均使用每文件独立 256-bit DEK 进行 `XPHCRPT1` 分块 `AES-256-GCM`（默认 1 MiB 块）加密；对象名经 HMAC 混淆处理，不以明文文件名落盘。
- **密钥环（Keyring）**：服务端主密钥文件 `master.key` 封装保护数据库中的存储池凭据与多版本文件 KEK 密钥环（`crypto.keys`）；新文件在有效 KEK 组内随机选用密钥签发信封，支持平滑密钥轮换而不影响历史文件解密。

### 2. 三种自适应交付模式
每次下载或在线预览请求都会统一生成交付计划（`DeliveryPlan`），按存储池交付策略与客户端传入的 RSA-OAEP 临时公钥在三种模式间调度：

| 模式 | 传输内容 | 解密位置 | 适用场景 |
|---|---|---|---|
| **`direct`** | 对象存储预签名密文直出（`url`） | 浏览器 / 客户端 SDK 本地 | 公网对象存储直出，文件字节不经过应用服务器与站点带宽 |
| **`proxy`** | 站点 `/api/fs/stream` 代理密文流 | 浏览器 / 客户端 SDK 本地 | 本地存储池、内网对象存储回源，兼顾流控与零明文出站 |
| **`proxy_decrypt`** | 站点 `/api/fs/stream` 实时解密明文流 | 应用服务端 | 无 WebCrypto 环境、明文体积超过服务端配置的本地解密上限（`delivery.local_decrypt_max_bytes`，默认 300 MiB，后台可调）、`curl` / `/d/{token}` 直链及移动端原生播放 |

> 浏览器端机制：Service Worker（`/__xph_stream/` 客户端路径）仅用于页面内流式预览（按需 HTTP `206 Range` 分块解密），文件下载不经过 SW；客户端本地解密体积上限由后台配置 `delivery.local_decrypt_max_bytes` 决定（默认 300 MiB，可在管理中心「系统设置 → 上传与交付调度」按 `1 MiB~2 GiB` 调整），且通过 `/api/setup/status` 与各交付计划的 `localDecryptMaxBytes` 字段下发。下载时前端直接申请交付计划，服务端按当前配置对超限文件自动降级为 `proxy_decrypt` 服务端明文流并由浏览器原生下载；前端拿到计划后若仍发现密文计划超过 `plan.localDecryptMaxBytes`（例如旧服务端或自定义后端），再以 `preferMode=proxy_decrypt` 重新申请；无 WebCrypto 时直接申请 `proxy_decrypt`；其余 `direct` / `proxy` 且明文不超过该上限的场景，页面直接 `fetch` 密文并在本地流式分块解密后通过 Blob 触发浏览器原生下载（不弹系统文件保存选择器、不使用 File System Access API）；服务端对 `/__xph_stream/*` 显式返回 `404`，不落入 SPA fallback。全站流响应均附带 `Content-Security-Policy: default-src 'none'; sandbox` 与 `X-Content-Type-Options: nosniff`，并在预览活跃 Web MIME 类型时强制按附件（`attachment`）下载。

### 3. 完整业务模块
- **文件管理与在线预览**：目录树管理、SHA-256 秒传去重、断点续传分片上传与单次 `multipart` 直传、全局检索与回收站恢复/清理；前端内置 PDF、Office（`.docx`/`.xlsx`/`.pptx`/`.doc`）、电子书（EPUB/MOBI）、压缩包（ZIP/TAR/7z/RAR）、PSD/HEIC/TIFF/大图分片以及音视频流式预览。
- **云下载**：网盘页提供「云下载」入口，支持填写远程链接、目标目录、可选文件名与重名策略（`rename` / `overwrite` / `skip`），实时展示排队、下载、保存进度与失败原因，并支持取消、重试、移除记录及一键前往目标目录；后端基于异步任务调度提供 6 个 `/api/cloud-download` 端点，内置 SSRF 防护（仅允许公网 `http`/`https`、连接前 DNS 解析校验防重绑定、最多 5 跳逐跳重定向校验、禁止 `https`→`http` 降级、错误脱敏）以及大小/并发/超时限制（单文件默认 2 GiB 且不超过站点上传上限、每用户活跃 5 / 并发 2、全局活跃 100、总超时 30 分钟、空闲 60 秒）；创建/取消/重试/删除需用户组「上传」权限与 `fs:write`（查询需 `fs:read`），遵循工作区隔离，任务记录保留 7 天且移除不影响已保存文件。
- **分享、取件码与直链**：支持 `public` / `password` / `login` / `restricted` 四种访问控制模式、浏览与下载次数上限、Markdown 分享说明、6 位数字取件码，以及支持 HTTP `206 Range` 的 `/d/{token}` 服务端实时解密直链。
- **内置 SMTP 入站收信**：独立 SMTP 收信服务支持 STARTTLS、SPF 校验与按用户组分配邮件域名，自动解析 HTML/纯文本正文与附件并加密入库，前端结合 DOMPurify 与沙箱 iframe 展示并支持一键转存附件至网盘。
- **管理中心**：涵盖系统概览、多存储池配置与连通性探测、用户与用户组/配额管理、物理文件状态与清理、邀请码、公告、邮件域与解绑审核、流量统计与审计日志、系统设置与密钥环管理，以及 SQLite 状态观测、Checkpoint、完整性校验与优化。
- **用户态 API Key 与内置 SDK**：以 `xphk_` 为前缀的受控访问令牌，支持工作区目录隔离与按 Scope（`fs:read`、`fs:write`、`delivery:plan`、`share:write`、`direct_link:write`、`mail:read`、`mail:write`）精细授权；登录用户可在「API 密钥」页面下载内嵌于服务端的 `v6` SDK（包含 Go、Node.js、Python、Web 浏览器模块与 `curl` 速查，仅开放用户态能力，不含任何管理端接口）。

---

## 技术栈与目录结构

- **后端**：Go `1.27.1`、纯 Go SQLite（`modernc.org/sqlite`，零 CGO，`CGO_ENABLED=0`）
- **前端**：Vue `3.5` + TypeScript + Vite `6`（构建产物通过 `//go:embed` 内嵌至主程序）
- **目录说明**：
  - `cmd/xph/`：主服务入口（HTTP API + Web UI + SMTP 入站服务 + 后台维护调度）
  - `cmd/migrate-v1/`：离线数据导入命令行工具（从 v1 SQLite 数据库与加密对象备份导入存储池）
  - `internal/xph/`、`internal/secretbox/`：XPH1 分块加密格式与主密钥/KEK 密钥环封装
  - `internal/storage/`：本地磁盘与腾讯云 COS 对象存储驱动、预签名与并发池控制
  - `internal/store/`：SQLite Schema、事务管理、配额计数与票据状态机
  - `internal/service/`：核心业务编排、交付计划生成与定时清理任务
  - `internal/httpapi/`：HTTP 路由、会话/API Key 鉴权中间件与 REST 接口
  - `internal/sdkasset/`：内嵌用户态 SDK（`v6`）源码与 ZIP 打包器
  - `frontend/`：Web 网盘、邮件与管理控制台前端源码

---

## 构建与部署

### 环境要求
- Go **1.27+**
- Node.js **18+** & npm（构建内嵌前端时使用）

### 一键构建单二进制

```bash
./build.sh
```

`./build.sh` 会在缺少 `frontend/node_modules` 时自动执行 `npm --prefix frontend ci`，随后完成前端类型检查与静态资源构建（输出至 `internal/webui/dist/`），并以 `-tags embed_webui`、`CGO_ENABLED=0` 编译生成单文件可执行程序 `dist/xph`。

### 启动服务

```bash
./dist/xph -data ./data -listen 127.0.0.1:8080 -smtp-listen 127.0.0.1:2525
```

| CLI 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-data` | `XPH_DATA_DIR` | `./data` | 数据目录（SQLite 数据库、主密钥 `master.key`、临时文件及默认本地存储目录） |
| `-listen` | `XPH_LISTEN` | `:8080` | HTTP 服务监听地址 |
| `-smtp-listen` | `XPH_SMTP_LISTEN` | `:25` | 入站 SMTP 监听地址（设为空串可禁用内置 SMTP） |
| `-mail-host` | `XPH_MAIL_HOST` | `xiaoyuposthub` | SMTP EHLO/HELO 对外标识主机名 |

首次启动且数据库尚未初始化时，服务端控制台会打印一次性初始化口令。访问浏览器并按 `/setup` 引导完成站点名称、管理员账号、主加密密钥环与首个存储池配置即可投入使用。

### 开发模式运行

```bash
# 终端 1：启动后端 API（无内嵌前端）
go run ./cmd/xph -data ./data -listen 127.0.0.1:8080 -smtp-listen 127.0.0.1:2525

# 终端 2：安装前端依赖（首次）并启动 Vite 开发服务器
npm --prefix frontend ci
npm --prefix frontend run dev -- --host 127.0.0.1 --port 5173
```

---

## 用户态 API 与 SDK 概览

- **响应信封格式**：所有接口统一返回 JSON 信封 `{"ok": true, "data": ...}` 或 `{"ok": false, "error": {"code": "...", "message": "...", "detail": "..."}}`。
- **工作区目录隔离**：使用 API Key（`Authorization: Bearer xphk_...`）请求时，所有文件路径均在创建密钥时绑定的工作区根目录下自动校验与映射。
- **主要用户态端点**：
  - 身份与状态：`GET /api/sdk/version`、`GET /api/auth/profile`、`GET /api/announcements`、`POST /api/announcements/{id}/read`
  - 文件与目录：`GET /api/fs/list`、`GET /api/fs/stat`、`GET /api/fs/stats`、`GET /api/fs/search`、`POST /api/fs/mkdir`、`POST /api/fs/rename`、`POST /api/fs/move`、`POST /api/fs/delete`
  - 上传与续传：`POST /api/fs/upload`（单次直传）、`POST /api/upload/init`、`PUT /api/upload/{session}/chunk/{index}`、`POST /api/upload/{session}/resolve`、`POST /api/upload/{session}/complete`、`GET /api/upload/tasks`、`GET /api/upload/{session}`、`POST /api/upload/{session}/cancel`
  - 云下载：`POST /api/cloud-download`、`GET /api/cloud-download`、`GET /api/cloud-download/{id}`、`POST /api/cloud-download/{id}/cancel`、`POST /api/cloud-download/{id}/retry`、`DELETE /api/cloud-download/{id}`
  - 交付与结算：`POST /api/fs/download`、`POST /api/fs/preview`、`GET|HEAD /api/fs/stream?ticket=...`、`POST /api/fs/settle`
  - 分享、取件码与直链：`/api/share/*`、`/api/pickup/*`、`/api/s/{id}/*`、`/api/p/{code}/*`、`/api/direct-link/*`、`GET|HEAD /d/{token}`
  - 个人邮箱与回收站：`/api/mail/domains`、`GET|POST /api/mail/addresses`、`/api/mail/unbind-requests`、`/api/mail/messages/*`、`/api/archive/*`

登录 Web 界面后在「API 密钥」页面点击 **下载 SDK**（或请求 `GET /api/api-keys/sdk`）即可获取完整 SDK 压缩包与可运行示例代码。

---

## 离线数据导入工具（`migrate-v1`）

如需从 v1 版本的 `xph.db`、`master.key` 与加密对象备份目录导入存储池，可执行 `cmd/migrate-v1`：

```bash
go run ./cmd/migrate-v1 \
  --src-db /path/to/v1/xph.db \
  --src-master-key /path/to/v1/master.key \
  --upstream-dir /path/to/v1/objects \
  --dst-dir ./data \
  --driver local
```

常用选项说明：
- `--driver`：指定导入目标存储池驱动（`local` 或 `object`）
- `--copy-mode`：对象处理方式（`upload`、`verify-only` 或 `hardlink`）
- `--verify-decrypt`：是否逐个校验证明 `XPHCRPT1` 密文头、DEK 信封及第 0 块可解密性（默认开启）

---

## 验证与测试

```bash
# Go 静态检查与竞态测试
go vet ./... && go test -race -count=1 ./...

# 前端类型检查与生产构建
npm --prefix frontend run typecheck && npm --prefix frontend run build
```
