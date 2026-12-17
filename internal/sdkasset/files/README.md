# XiaoyuPostHub-Next 用户侧 SDK 示例（v6）

本压缩包提供 Python、Node.js、Go 三种语言的客户端示例、Web 浏览器交付与云下载辅助模块、curl 速查，以及两套可运行的交付演示。**所有接口均为用户态能力（不含管理中心接口）**，所有路径都相对于 API Key 绑定的工作区根目录，API Key 只保存在你的服务端。

面向浏览器的交付分为两种接入方式：

1. **后端直连，由后端做中转**：浏览器只访问你的后端。后端用 SDK 取回文件（若返回密文计划则在后端本地解密并校验），再把明文字节转发给浏览器。
2. **后端请求得到地址后，前端直接去拿**：后端只向站点申请交付计划，把对象存储直出计划交给浏览器；浏览器直接从存储池预签名直出地址取密文，并在浏览器本地解密。文件字节不经过站点，也不经过你的后端。

第 2 种里的“地址”是对象存储池签发的预签名密文直出地址（`url`），不是本站 `/d/{token}`，也不是中转流 `streamUrl`。第 1 种在后端内部可能走 `direct`、`proxy` 或 `proxy_decrypt` 三种通道，但浏览器始终只访问你的后端。

## 存储集成建议

如果目标只是把站点当作存储后端，不需要创建分享、直链或浏览器交付：在服务端直接调用上传（`upload` / `uploadDirect`）、云下载（`createCloudDownload` / `waitCloudDownload`）和下载（`download`）即可。站点打开「启用 API 调用」，用户组具备「使用 API」及对应「上传」「下载」权限，Key 勾选对应能力范围（Scopes），就能按工作区路径读写。

列表、属性、搜索、统计和云下载查询等只读接口仅需 `fs:read`；新建目录、重命名、移动、删除、上传、云下载写操作或回收站操作需要 `fs:write` 与用户组对应权限。

## 两种接入方式

### 1. 后端直连，由后端做中转

```text
浏览器 ──▶ 你的后端（鉴权、取回、必要时本地解密） ──▶ XiaoyuPostHub-Next API
                                                   │
                          direct：从对象存储预签名地址取密文
                          proxy：密文经站点流式代理取回
                          proxy_decrypt：站点服务端解密后输出明文流
                                                   │
浏览器 ◀── 明文字节 ◀── 你的后端 ◀── 本地 XPH1 解密 + SHA-256 校验（密文计划）
```

1. 浏览器请求你的后端；你的后端可以先做自己的登录、业务授权或限速。
2. 后端用 SDK 的 `download`（Go `Download`、Node.js `download`、Python `download`）请求 `/api/fs/download` 或 `/api/fs/preview`。
3. SDK 现场生成临时 RSA-2048 密钥对。服务端结合目标文件所在存储池的交付策略与 `preferMode` 返回交付计划：
   - `mode=direct`：返回对象存储预签名密文地址 `url`（`contentForm=ciphertext`），后端直接向对象存储取密文；
   - `mode=proxy`：密文经站点 `/api/fs/stream?ticket=...` 中转（`contentForm=ciphertext`）；
   - `mode=proxy_decrypt`：服务端在流式输出时完成解密（`contentForm=plaintext`），不返回密钥材料。
4. 密文计划由 SDK 在本地核对 `XPHCRPT1` 64 字节文件头、执行 AES-256-GCM 分块解密和 SHA-256 校验；明文计划同样核对长度与 SHA-256，校验通过后再替换目标文件。
5. 你的后端把明文字节转发给浏览器，可在这一层加入逐用户审计与限速。

要点：

- API Key 始终留在后端，浏览器只访问你的服务端接口。
- **文件字节会经过你的后端**，便于做统一鉴权与出口控制，但需要承担后端自身带宽与临时存储开销。
- SDK 的 `download`（Go `Download` / `DownloadWithMode`、Node.js `download`、Python `download`）会根据交付计划中的 `localDecryptMaxBytes` 判断本地解密上限：若收到密文计划且明文体积超过该上限，会自动改用 `preferMode="proxy_decrypt"` 重新申请服务端明文流。
- SDK 的 `download` 在密文计划成功完成后会自动上报 `/api/fs/settle`（传 `{ ticketId, bytes }`）；若中途失败则不上报，票据到期后由站点维护任务自动清理并退回预扣流量额度。明文计划（`proxy_decrypt`）在服务端输出明文流时自动完成结算，客户端无需也不应回执（调用 `/api/fs/settle` 会返回 403）。

示例位置：

- 演示页：`web/relay-delivery.html`
- Go：`go/examples_relay.go`（启动参数 `--serve-relay`）
- Node.js：`node/examples/relay-delivery.mjs`
- Python：`python/examples/relay_delivery.py`

### 2. 后端请求得到地址后，前端直接去拿

```text
浏览器 ──POST /api/delivery/plan──▶ 你的后端 ──POST /api/fs/download──▶ XiaoyuPostHub-Next
   │                                  （带 clientPublicKey + clientIp）        │
   │◀────────── 交付计划：mode=direct、对象存储直出 url、keyEnvelope ──────────┘
   │
   └── Range 请求对象存储预签名地址 url ──▶ 腾讯云 COS
       浏览器本地 XPH1 解密 + SHA-256 校验 ──▶ Blob 触发浏览器原生下载
```

1. 浏览器现场生成一次性的 RSA-OAEP 密钥对，私钥只留在内存里。
2. 浏览器把工作区路径和公钥发给你的后端；后端调用 SDK 请求交付计划（`PrepareDownload` / `prepareDownload` / `prepare_download`），附带浏览器公钥与访客真实 `clientIp`。
3. 当目标文件所在对象存储池配置了公网 Endpoint 且交付策略支持直出（或未禁用直出）时，服务端返回 `mode=direct`、`contentForm=ciphertext`，包含预签名 `url`、用浏览器公钥封装的 `keyEnvelope`、明文 SHA-256 与票据 `ticketId`。
4. 浏览器直接向对象存储 `url` 发起 `Range` 请求取密文，用私钥解开 DEK，按 `XPHCRPT1` 分块做 AES-256-GCM 解密与 SHA-256 校验，通过后生成 Blob 触发浏览器原生下载（60 秒后释放 ObjectURL）。
5. 浏览器将 `{ ticketId, bytes }` 回执给你的后端转发到 `/api/fs/settle`；若取数失败，**不要回执**，等票据过期由站点退回预扣流量额度。

要点：

- 需要目标存储池为允许公网直出下载（`directDownloadEnabled`）且交付策略支持直出（如 `direct_preferred`，或在调用计划时指定允许直出的模式）的对象存储（腾讯云 COS），且存储桶需配置允许你的页面 origin 跨域（CORS `GET`/`HEAD`/`Range`）。
- **本地解密上限由服务端动态配置决定**：站点通过配置项 `delivery.local_decrypt_max_bytes` 统一控制客户端本地解密上限（默认 **300 MiB**，可在后台管理中心「系统设置 → 上传与交付调度 → 最大本地解密大小」调整，范围 `1 MiB~2 GiB`）。所有交付计划均包含 `localDecryptMaxBytes`（单位字节）；对下载用途（`purpose=download`）而言，若文件明文体积超过该上限，服务端会自动降级返回 `mode=proxy_decrypt`、`contentForm=plaintext` 的明文流计划。
- 计划返回 `proxy_decrypt` 明文流时（`/api/fs/stream?ticket=...` 经由站点服务器解密输出并由服务端自动结算），Go 方式 2 示例后端会将其相对 `streamUrl` 转为绝对地址并直接放行给浏览器触发原生下载；若降级为 `proxy` 密文中转计划，示例后端会返回 `409` 提示改走方式 1 后端中转或申请 `proxy_decrypt` 明文流计划。
- 浏览器需要 HTTPS（或 `localhost`）与 WebCrypto。Web SDK 的 `receiveDelivery` 依据 `plan.localDecryptMaxBytes`（或显式传入的 `options.localDecryptMaxBytes`，由 `resolveLocalDecryptLimit` 解析）判定是否允许本地解密：缺失有效上限时抛 `MISSING_LOCAL_DECRYPT_LIMIT`，明文超过上限时在发起网络请求前抛 `EXCEEDS_LOCAL_DECRYPT_LIMIT`。超过上限或环境无 WebCrypto 时，应申请 `preferMode: "proxy_decrypt"` 的服务端明文流计划并走浏览器原生下载（无需密钥对、也不回执票据）；未超过上限的 `direct` / `proxy` 密文计划由浏览器本地解密与 SHA-256 校验后生成 Blob 交给浏览器原生下载（60 秒后自动释放 ObjectURL）。

示例位置：

- 演示页与浏览器模块：`web/direct-delivery.html`、`web/browser-delivery.mjs`
- Go：`go/examples_direct.go`（启动参数 `--serve-direct`）
- Node.js：`node/examples/direct-delivery.mjs`
- Python：`python/examples/direct_delivery.py`

### 两种方式怎么选

| | 后端直连，由后端做中转 | 后端请求得到地址后，前端直接去拿 |
|---|---|---|
| API Key 位置 | 后端 | 后端 |
| 浏览器直接访问 | 你自己的后端 | 对象存储预签名直出地址 |
| 文件字节是否经过你的后端 | 是 | 否 |
| 文件字节是否经过站点服务器 | `proxy` / `proxy_decrypt` 经过；`direct` 由后端直取 | 否（明文不超过 `localDecryptMaxBytes` 密文直出）；超限或无 WebCrypto 回退 `proxy_decrypt` 时经过 |
| 流量与带宽压力 | 你的后端（与站点中转时含站点） | 对象存储公网下行与浏览器内存（受服务端配置的 `localDecryptMaxBytes` 上限约束） |
| 适合场景 | 所有存储驱动（含本地存储池）与强控制出口 | 对象存储池高并发直接下行（上限内本地解密，超过服务端配置上限自动走服务端明文流） |

## 交付票据、来源绑定与结算语义

### 后端 IP ≠ 访客 IP：代传 `clientIp`

- 仅对 **API Key 身份**生效；登录会话/访客已由站点可信代理中间件解析真实 IP。
- `clientIp` 只接受单个合法 IPv4/IPv6 地址；把整段 `X-Forwarded-For` 原样传入会返回 `400`。
- 按前缀绑定：**IPv4 `/24`、IPv6 `/64`**。
- 后端代传 `clientIp` 申请计划后，票据的 `IPPrefix` 绑定到访客网段，流量配额仍计入 API Key 属主；**后端使用自身 API Key 调用 `/api/fs/settle` 时站点同时校验票据属主（`ActorType`/`ActorID`），跨网段回执可直接成功**。
- 方式 2 示例支持环境变量 `TRUSTED_PROXIES`（逗号分隔的 CIDR/IP，默认空）：只有 TCP 对端落在受信网段内时，才从右向左解析 `X-Forwarded-For` 还原终端真实 IP。

### 结算语义

- 客户端回执 `POST /api/fs/settle` 接收 `{"ticketId": "...", "bytes": 1024}`：
  - 若 `bytes <= 0`，按票据预扣全额 `reservedBytes` 记录流量日志；
  - 密文票据（`direct` / `proxy`）在完全不回执时，到期后由后台维护任务清理并**退回预扣流量额度**。因此下载失败时**不要调用 `settle`**，成功完成再回执。
  - 明文流（`proxy_decrypt`）不接受客户端回执（返回 `403`），传输时由服务端自动按实测字节结算。

### 能力（Scopes）与用户组权限

API Key 的实际权限为**所属用户组权限**与 **API Key 能力范围（Scopes）**的交集：

- `fs:read`：列表、属性、`stats`、`search`、分享与归档列表、直链查看、云下载任务列表与详情查询；
- `fs:write`：新建目录、重命名、移动、删除、上传（`/api/fs/upload` 与 `/api/upload/*`）、云下载创建/取消/重试/删除（需同时具备用户组「上传」权限）、归档恢复与清理；
- `delivery:plan`：`/api/fs/download`、`/api/fs/preview`、`settle`、`stream`（同时要求用户组具备下载/预览权限）；
- `share:write`：创建、更新、删除分享与取件码；
- `direct_link:write`：创建、更新、删除直链；
- `mail:read` / `mail:write`：个人邮箱只读与邮件标志更新/附件转存；
- 注意：SDK 仅开放用户态接口，不包含任何管理中心接口。

## 云下载（Cloud Download）

云下载将远程 `http` / `https` 文件由站点服务端异步拉取、分块加密并保存到工作区目标目录，适合离线抓取公网资源。

### 接口列表

| 方法与路径 | 说明 | 所需权限 |
|---|---|---|
| `POST /api/cloud-download` | 创建云下载任务，立即返回任务对象（`data.task`） | 用户组「上传」+ `fs:write` |
| `GET /api/cloud-download` | 查询任务列表，支持 `status`、`limit`、`offset`，返回 `{ items, total }` | `fs:read` |
| `GET /api/cloud-download/{id}` | 查询单条任务详情（`data.task`） | `fs:read` |
| `POST /api/cloud-download/{id}/cancel` | 取消排队中或进行中的任务（`data.task`） | 用户组「上传」+ `fs:write` |
| `POST /api/cloud-download/{id}/retry` | 重试 `failed` 或 `canceled` 状态的任务（`data.task`） | 用户组「上传」+ `fs:write` |
| `DELETE /api/cloud-download/{id}` | 删除任务记录（不影响已保存的文件） | 用户组「上传」+ `fs:write` |

### 状态机、参数与规则

- **状态机**：`queued`（排队中）→ `downloading`（下载中）→ `saving`（加密落盘中）→ `done`（完成）；异常或中断进入 `failed`（失败）或 `canceled`（已取消）。`done` / `failed` / `canceled` 为终态，其中仅 `failed` 与 `canceled` 允许调用 `retry` 重新排队。
- **创建参数**：
  - `url`（必填）：待拉取的公网 `http` / `https` 地址；
  - `parentPath`（可选，默认 `"/"`）：目标目录，受 API Key 工作区根目录隔离约束；
  - `fileName`（可选）：自定义保存文件名；留空时优先从上游响应头 `Content-Disposition` 推断，其次取最终 URL 路径段并自动清洗非法字符；
  - `conflictAction`（可选，默认 `"rename"`）：重名策略，支持 `rename`（自动追加序号）、`overwrite`（覆盖已有文件）或 `skip`（存在同名文件时报错跳过）。
- **数据保留与隔离**：任务按用户与 API Key 工作区隔离；历史任务记录默认保留 **7 天**；删除任务记录仅清理任务表条目，**不会删除已保存到网盘的文件**。

### 限额与超时

- 单文件大小上限默认 **2 GiB**，且不超过站点配置的 `upload.max_file_bytes`；
- 每用户活跃任务（`queued` / `downloading` / `saving`）最多 **5** 个，每用户同时运行并发最多 **2** 个；
- 全站全局活跃任务最多 **100** 个；
- 单任务总超时 **30 分钟**，上游读写空闲超时 **60 秒**。

### SSRF 安全防护

- 仅允许 `http` / `https` 公网地址，拒绝回环地址、私有网段、链路本地地址与云元数据地址；
- 发起连接前执行 DNS 解析校验并直接连接已校验的公网 IP，防止 DNS 重绑定；
- 自动跟随重定向最多 **5 跳**，且**逐跳**校验目标主机与解析 IP；
- 禁止 `https` → `http` 协议降级；
- 返回给客户端的错误信息经过脱敏处理，不暴露内网拓扑或 DNS 细节。

### 错误码表

| 错误码 | 说明 |
|---|---|
| `invalid_url` | URL 格式非法或协议不是 `http`/`https` |
| `ssrf_blocked` | 目标命中回环/私网/链路本地/云元数据等禁止地址 |
| `too_many_redirects` | 重定向次数超过 5 跳上限 |
| `protocol_downgrade` | 重定向试图从 `https` 降级到 `http` |
| `timeout` | 任务总超时（30 分钟）、空闲超时（60 秒）或客户端等待超时 |
| `size_limit_exceeded` | 远程文件超出单文件大小上限（默认 2 GiB / `upload.max_file_bytes`） |
| `quota_exceeded` | 超出用户存储配额、活跃任务上限或全局任务队列上限 |
| `upstream_http_error` | 上游服务器返回非 2xx HTTP 状态码 |
| `network_error` | 连接上游或客户端网络请求失败 |
| `conflict` | 目标存在同名文件且策略为 `skip`，或任务状态不允许当前操作 |
| `file_disabled` | 对应物理文件已被禁用，无法落盘或秒传 |
| `storage_unavailable` | 目标存储池不可用或写入存储失败 |
| `user_disabled` | 当前账号已被禁用 |
| `permission_denied` | 缺少用户组「上传」权限或 API Key 对应 Scope |
| `interrupted` | 任务执行期间服务重启或任务被意外中断 |
| `internal_error` | 服务端内部错误 |

### 四端调用示例

#### Go

```go
task, err := client.CreateCloudDownload(ctx, "https://example.com/archive.zip", CreateCloudDownloadOptions{
	ParentPath:     "/downloads",
	ConflictAction: "rename",
})
if err != nil {
	log.Fatal(err)
}
finalTask, err := client.WaitCloudDownload(ctx, task.ID, WaitCloudDownloadOptions{
	PollInterval: time.Second,
	Timeout:      30 * time.Minute,
})
if err != nil {
	log.Fatal(err)
}
if finalTask.State != "done" {
	log.Fatalf("云下载未成功：state=%s code=%s err=%s", finalTask.State, finalTask.ErrorCode, finalTask.Error)
}
```

#### Node.js

```js
import { Client } from "./xiaoyuposthub-next-sdk-v6.mjs";

const client = new Client();
const created = await client.createCloudDownload("https://example.com/archive.zip", {
  parentPath: "/downloads",
  conflictAction: "rename",
});
const task = await client.waitCloudDownload(created.id, { pollMs: 1000 });
if (task.state !== "done") {
  throw new Error(`云下载失败（${task.state} / ${task.errorCode}）：${task.error}`);
}
```

#### Python

```python
from xiaoyuposthub_next_sdk_v6 import Client

client = Client()
created = client.create_cloud_download(
    "https://example.com/archive.zip",
    parent_path="/downloads",
    conflict_action="rename",
)
task = client.wait_cloud_download(created["id"], poll_interval=1.0)
if task.get("state") != "done":
    raise RuntimeError(f"云下载失败：{task.get('state')} / {task.get('errorCode')} - {task.get('error')}")
```

#### Web（`web/browser-delivery.mjs`）

> **安全提示**：不要把 API Key 放进前端页面或静态脚本中。建议将 `baseUrl` 指向你自己的后端代理（或留空使用同源相对路径），由后端完成用户登录鉴权并注入 `Authorization: Bearer xphk_...`，同时保持 `/api/cloud-download` 路径与统一 JSON 信封不变。

```js
import {
  DeliveryError,
  createCloudDownload,
  waitCloudDownload,
} from "./web/browser-delivery.mjs";

const conn = { baseUrl: "" }; // 指向同源后端代理；代理层注入 API Key
const controller = new AbortController();

try {
  const created = await createCloudDownload("https://example.com/archive.zip", {
    ...conn,
    parentPath: "/downloads",
    conflictAction: "rename",
    signal: controller.signal,
  });
  const task = await waitCloudDownload(created.id, {
    ...conn,
    pollMs: 1000,
    timeoutMs: 10 * 60 * 1000,
    signal: controller.signal,
  });
  if (task.state !== "done") {
    console.error("任务未完成：", task.state, task.errorCode, task.error);
  } else {
    console.log("已保存到：", task.targetPath);
  }
} catch (err) {
  if (err instanceof DeliveryError && err.code === "timeout") {
    console.error("等待云下载超时，任务仍在服务端运行，稍后可继续查询");
  } else if (err instanceof DeliveryError) {
    console.error(`请求失败 [${err.code || err.status}]：`, err.message);
  } else {
    throw err;
  }
}
```

## 准备工作

### 1. 配置站点地址

示例默认从根目录 `config.json` 读取站点地址：

```json
{
  "baseUrl": "http://127.0.0.1:8080/"
}
```

也可以在构造客户端时显式传入（Go `NewClient(apiKey, baseURL)`、Node.js `new Client(apiKey, baseUrl)`、Python `Client(api_key, base_url)`）。

### 2. 创建 API Key

1. 管理员在「系统配置」打开「启用 API 调用」。
2. 确认所属用户组已开启「使用 API Key 调用接口」及所需业务权限。
3. 在「API 密钥」页面选择绑定的工作区目录与能力范围后创建 Key，立即保存以 **`xphk_`** 开头的明文令牌（仅展示一次）。
4. 通过环境变量传入，避免写入代码仓库：

```bash
export XIAOYU_API_KEY="xphk_..."
```

## 运行示例

先设置 `XIAOYU_API_KEY` 与 `config.json` 中的 `baseUrl`：

### Go（Go 1.24+，零第三方依赖）

```bash
cd go
go run . --version
go run . /path/to/file.pdf /
go run . --cloud-download https://example.com/archive.zip --parent /downloads --conflict rename
go run . --serve-relay     # 方式 1 示例，默认 127.0.0.1:8081
go run . --serve-direct    # 方式 2 示例，默认 127.0.0.1:8082
```

### Node.js（Node 18+，零第三方依赖）

```bash
cd node
node xiaoyuposthub-next-sdk-v6.mjs --version
node xiaoyuposthub-next-sdk-v6.mjs /path/to/file.pdf /
node xiaoyuposthub-next-sdk-v6.mjs --cloud-download https://example.com/archive.zip /downloads --conflict rename
node examples/relay-delivery.mjs     # 方式 1 示例，默认 127.0.0.1:8081
node examples/direct-delivery.mjs    # 方式 2 示例，默认 127.0.0.1:8082
```

### Python（Python 3.10+ + `cryptography`）

```bash
pip install cryptography
cd python
python xiaoyuposthub_next_sdk_v6.py --version
python xiaoyuposthub_next_sdk_v6.py /path/to/file.pdf /
python xiaoyuposthub_next_sdk_v6.py --cloud-download https://example.com/archive.zip /downloads --conflict rename
python examples/relay_delivery.py     # 方式 1 示例，默认 127.0.0.1:8081
python examples/direct_delivery.py    # 方式 2 示例，默认 127.0.0.1:8082
```

## 用户态方法清单

三端命名分别遵循 Python `snake_case`、Node.js `camelCase` 与 Go `PascalCase`：

- **身份与版本**：`sdk_version` / `sdkVersion` / `SDKVersion`，`profile` / `profile` / `Profile`
- **文件树与检索**：`list`，`stat`，`stats`，`search`，`mkdir`，`rename`，`move`，`remove`
- **上传**：
  - `upload`：秒传校验 + 分片上传 + 完成收尾与状态轮询（支持 0 字节文件）
  - `upload_direct` / `uploadDirect` / `UploadDirect`：单次 `multipart/form-data` 直传（`POST /api/fs/upload`）
  - `upload_tasks`、`upload_status`、`resolve_upload`、`cancel_upload`
- **云下载**：
  - `create_cloud_download` / `createCloudDownload` / `CreateCloudDownload`
  - `list_cloud_downloads` / `listCloudDownloads` / `ListCloudDownloads`
  - `get_cloud_download` / `getCloudDownload` / `GetCloudDownload`
  - `cancel_cloud_download` / `cancelCloudDownload` / `CancelCloudDownload`
  - `retry_cloud_download` / `retryCloudDownload` / `RetryCloudDownload`
  - `delete_cloud_download` / `deleteCloudDownload` / `DeleteCloudDownload`
  - `wait_cloud_download` / `waitCloudDownload` / `WaitCloudDownload`
  - Web 模块（`web/browser-delivery.mjs`）同步导出同名 `camelCase` 辅助函数。
- **交付与下载**：
  - `prepare_download` / `prepareDownload` / `PrepareDownload`（Go 另提供 `PrepareDownloadWithMode` 支持显式 `preferMode`；Node/Python 可直接传 `preferMode`/`prefer_mode`）
  - `download`：后端自动取回并解密校验，遇到超过 `localDecryptMaxBytes` 的密文计划自动以 `preferMode="proxy_decrypt"` 重新申请，密文计划完成后自动 `settle`
  - `settle`：结算票据（`{ ticketId, bytes }`）
  - Web 模块另导出 `resolveLocalDecryptLimit`、`requestDeliveryPlan`、`receiveDelivery`、`downloadDeliveryPlan`、`saveDelivery`、`reportSettlement`
- **分享与取件码**：
  - 管理态：`create_share`（支持 `maxViews`）、`list_shares`、`update_share`（支持 `path` 换绑、`maxViews` 等）、`delete_share`、`list_share_accesses`、`create_pickup`、`list_pickups`、`delete_pickup`、`share_url`
  - 公开解析态：`resolve_share`、`list_share_nodes`、`prepare_share_download`、`resolve_pickup`、`prepare_pickup_download`（含下载与预览）
- **直链**：`create_direct_link`、`list_direct_links`、`update_direct_link`（支持 `path` 换绑）、`delete_direct_link`、`direct_link_target`、`list_node_direct_links`、`direct_link_url`
- **回收站与公告**：`list_archive`、`restore_archive`、`clear_archive`、`clear_all_archive`、`list_announcements`

## 响应结构约定

- 全部 `/api/*` JSON 接口返回统一信封：`{"ok": true, "data": ...}` 或 `{"ok": false, "error": {"code": "...", "message": "...", "detail": "..."}}`。
- SDK 内部自动解包 `data`；`429` 响应的 `Retry-After` 会透传到 `APIError.retryAfter` / `retry_after` / `RetryAfter`（Web 模块透传到 `DeliveryError.retryAfter`）。
- 公开直链 `$BASE/d/{token}` 直接输出解密后的明文字节流并支持 `HTTP 206 Range`；不返回 JSON。
