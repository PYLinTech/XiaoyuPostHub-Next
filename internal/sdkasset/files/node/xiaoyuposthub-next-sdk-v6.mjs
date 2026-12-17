#!/usr/bin/env node
// XiaoyuPostHub-Next Node.js SDK 示例（v6）。
// 站点地址默认从 ../config.json 读取，可在 Client 的 baseUrl 参数覆盖；
// API Key 只来自参数或 XIAOYU_API_KEY。
// 版本查询是公开接口，不需要 API Key；其余请求都需要 Key。
// 所有路径参数都相对于 Key 的工作区，"/" 就是工作区根目录。
// 只做存储集成时直接使用 upload/download，无需创建分享或直链。
// 覆盖文件树、上传任务、下载/预览、云下载、分享与取件码、直链、归档和公告等用户侧操作。

import {
  createDecipheriv, createHash, constants,
  generateKeyPairSync, privateDecrypt, randomUUID,
} from "node:crypto";
import { createReadStream, createWriteStream, readFileSync } from "node:fs";
import { mkdtemp, open, readFile, rename, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { Readable, Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import { fileURLToPath } from "node:url";

const CONFIG_PATH = fileURLToPath(new URL("../config.json", import.meta.url));
const UPLOAD_WORKERS = 3;

export class APIError extends Error {
  constructor(status, message, detail = "", retryAfter = undefined, code = "") {
    super(message);
    this.name = "APIError";
    this.status = status;
    this.detail = detail;
    this.retryAfter = retryAfter;
    this.code = code;
  }
}

function retryAfterOf(res) {
  const raw = res.headers.get("Retry-After");
  if (!raw) return undefined;
  const seconds = Number.parseInt(raw, 10);
  return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined;
}

async function doFetch(url, init) {
  try {
    return await fetch(url, init);
  } catch (err) {
    if (err?.name === "AbortError") throw err;
    throw new APIError(0, "网络连接失败，请检查网络后重试", String(err));
  }
}

function buildAPIError(res, parsed, rawText, fallback = "请求失败") {
  const err = parsed?.error || {};
  return new APIError(
    res.status,
    err.message || fallback,
    err.detail || rawText.slice(0, 300),
    retryAfterOf(res),
    err.code || "",
  );
}

async function responseError(res, fallback = "请求失败") {
  const text = await res.text();
  let parsed = {};
  try { parsed = text ? JSON.parse(text) : {}; } catch { /* 非 JSON 错误页沿用调用方的状态码文案。 */ }
  return buildAPIError(res, parsed, text, fallback);
}

function loadBaseUrl() {
  const cfg = JSON.parse(readFileSync(CONFIG_PATH, "utf8"));
  return String(cfg.baseUrl).replace(/\/+$/, "");
}

/** 只允许 http(s)：交付计划里的地址来自服务端，配置文件也可能被改坏。 */
function requireHttpUrl(raw) {
  const parsed = new URL(raw);
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error(`不支持的地址协议：${parsed.protocol}`);
  }
  return raw;
}

/** 先写同目录临时文件，验证通过后再替换目标，失败不会毁掉已有文件。 */
function tempSibling(dest) {
  return path.join(path.dirname(dest), `.${path.basename(dest)}.xph-${randomUUID()}`);
}

/** 清洗服务端交付计划中的文件名，避免控制字符或路径穿越写出目标目录之外。 */
function sanitizeFileName(raw, fallback = "download.bin") {
  const cleaned = String(raw ?? "")
    .replace(/[\u0000-\u001f\u007f/\\]/g, "")
    .replace(/^[\s.]+|[\s.]+$/g, "");
  if (!cleaned || cleaned === "." || cleaned === "..") return fallback;
  return cleaned;
}

async function resolveDownloadDest(dest, planFileName) {
  let isDir = typeof dest === "string" && (dest.endsWith("/") || dest.endsWith("\\"));
  if (!isDir) {
    try {
      const info = await stat(dest);
      isDir = info.isDirectory();
    } catch { /* 目标尚不存在，按文件路径处理 */ }
  }
  if (!isDir) return dest;
  const baseDir = path.resolve(dest);
  const safeName = sanitizeFileName(planFileName);
  const resolved = path.resolve(baseDir, safeName);
  const rel = path.relative(baseDir, resolved);
  if (!rel || rel === ".." || rel.startsWith(`..${path.sep}`) || path.isAbsolute(rel)) {
    throw new APIError(0, "非法的下载目标文件名", String(planFileName || ""));
  }
  return resolved;
}

function abortError(signal) {
  if (signal?.reason !== undefined) return signal.reason;
  const err = new Error("操作已取消");
  err.name = "AbortError";
  return err;
}

function sleep(ms, signal) {
  if (signal?.aborted) return Promise.reject(abortError(signal));
  return new Promise((resolve, reject) => {
    const onAbort = () => {
      clearTimeout(timer);
      reject(abortError(signal));
    };
    const timer = setTimeout(() => {
      if (signal) signal.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    if (signal) signal.addEventListener("abort", onAbort, { once: true });
  });
}

async function readEnvelope(res) {
  const text = await res.text();
  let parsed = {};
  try { parsed = text ? JSON.parse(text) : {}; } catch { /* 保留原文 */ }
  if (!res.ok || parsed.error) {
    throw buildAPIError(res, parsed, text, `HTTP ${res.status}`);
  }
  return parsed.data ?? {};
}

/** 查询站点公开的示例 SDK 版本；不需要 API Key。 */
export async function sdkVersion(baseUrl = "") {
  const base = (baseUrl || loadBaseUrl()).replace(/\/+$/, "");
  const res = await doFetch(requireHttpUrl(base + "/api/sdk/version"), { method: "GET" });
  const data = await readEnvelope(res);
  return String(data.version || "");
}

export class Client {
  constructor(apiKey = "", baseUrl = "") {
    this.apiKey = apiKey || process.env.XIAOYU_API_KEY || "";
    if (!this.apiKey) throw new Error("缺少 API Key：设置 XIAOYU_API_KEY 或传入 apiKey");
    this.baseUrl = (baseUrl || loadBaseUrl()).replace(/\/+$/, "");
    requireHttpUrl(this.baseUrl);
  }

  async request(method, endpoint, { json, body, headers = {}, signal } = {}) {
    const finalHeaders = { Authorization: `Bearer ${this.apiKey}`, ...headers };
    let payload;
    if (json !== undefined) {
      finalHeaders["Content-Type"] = "application/json";
      payload = JSON.stringify(json);
    } else if (body !== undefined) {
      finalHeaders["Content-Type"] = "application/octet-stream";
      payload = body;
    }
    const init = { method, headers: finalHeaders, body: payload };
    if (signal !== undefined) init.signal = signal;
    const res = await doFetch(this.baseUrl + endpoint, init);
    return readEnvelope(res);
  }

  _resolveUrl(raw) {
    return requireHttpUrl(/^https?:\/\//i.test(raw) ? raw : this.baseUrl + raw);
  }

  _siteUrl(raw) {
    // 认证请求只能发往站内相对路径，避免把 API Key 交给计划里的外部地址。
    if (typeof raw !== "string" || !raw.startsWith("/")) {
      throw new APIError(0, "交付计划的中转地址不正确");
    }
    return requireHttpUrl(this.baseUrl + raw);
  }

  async _saveStream(url, dest, auth = false) {
    // 直连地址可能是跨域的对象存储预签名地址：绝对地址直接用，且绝不附带 Authorization
    // ——把本站令牌发给外部对象存储既没用，也等于主动泄露凭据。
    const target = auth ? this._siteUrl(url) : this._resolveUrl(url);
    const res = await doFetch(target, {
      headers: auth ? { Authorization: `Bearer ${this.apiKey}` } : {},
    });
    if (!res.ok) throw await responseError(res, `下载失败：HTTP ${res.status}`);
    if (!res.body) throw new APIError(0, "响应没有内容");
    await pipeline(Readable.fromWeb(res.body), createWriteStream(dest));
  }

  // ---------------------------------------------------------------- 版本
  sdkVersion() {
    return sdkVersion(this.baseUrl);
  }

  // ---------------------------------------------------------------- 文件树
  profile() { return this.request("GET", "/api/auth/profile"); }
  list(dir = "/") { return this.request("GET", `/api/fs/list?path=${encodeURIComponent(dir)}`); }
  stat(filePath) { return this.request("GET", `/api/fs/stat?path=${encodeURIComponent(filePath)}`); }
  stats(dir = "/") { return this.request("GET", `/api/fs/stats?path=${encodeURIComponent(dir)}`); }
  search(query) { return this.request("GET", `/api/fs/search?q=${encodeURIComponent(query)}`); }
  mkdir(parent, name) { return this.request("POST", "/api/fs/mkdir", { json: { parentPath: parent, name } }); }
  rename(filePath, newName) { return this.request("POST", "/api/fs/rename", { json: { path: filePath, newName } }); }
  move(filePath, destParent) { return this.request("POST", "/api/fs/move", { json: { path: filePath, destParent } }); }
  remove(filePath) { return this.request("POST", "/api/fs/delete", { json: { path: filePath } }); }

  // ---------------------------------------------------------------- 上传
  async uploadDirect(localPath, parent = "/", conflictAction = "rename", storageId = "") {
    const fileBuf = await readFile(localPath);
    const form = new FormData();
    form.append("parentPath", parent);
    form.append("conflictAction", conflictAction);
    if (storageId) form.append("storageId", storageId);
    form.append("file", new Blob([fileBuf]), path.basename(localPath));
    const res = await doFetch(`${this.baseUrl}/api/fs/upload`, {
      method: "POST",
      headers: { Authorization: `Bearer ${this.apiKey}` },
      body: form,
    });
    return readEnvelope(res);
  }
  async upload(localPath, parent = "/", name = "", conflictAction = "rename", pollMs = 1000) {
    const info = await stat(localPath);
    const digest = createHash("sha256");
    for await (const chunk of createReadStream(localPath)) digest.update(chunk);
    const init = await this.request("POST", "/api/upload/init", {
      json: {
        checksum: digest.digest("hex"),
        sizePlain: info.size,
        parentPath: parent,
        name: name || path.basename(localPath),
        conflictAction,
      },
    });
    if (init.dedup) return init;
    const session = encodeURIComponent(init.sessionId);
    const chunkSize = Number(init.chunkSize);
    const received = new Set(init.received || []);
    const pending = [];
    for (let index = 0; index < init.chunkTotal; index++) {
      if (!received.has(index)) pending.push(index);
    }
    let cursor = 0;
    let failure = null;
    const workers = Array.from({ length: Math.min(UPLOAD_WORKERS, pending.length) }, async () => {
      let fh = null;
      try {
        fh = await open(localPath, "r");
        while (!failure) {
          const position = cursor++;
          if (position >= pending.length) return;
          const index = pending[position];
          const length = Math.min(chunkSize, info.size - index * chunkSize);
          if (length < 0 || (length === 0 && (index > 0 || info.size > 0))) {
            throw new APIError(0, "读取本地文件失败：文件在上传过程中被截断", "");
          }
          let buf = Buffer.alloc(0);
          if (length > 0) {
            buf = Buffer.alloc(length);
            const { bytesRead } = await fh.read(buf, 0, length, index * chunkSize);
            if (bytesRead !== length) {
              throw new APIError(0, "读取本地文件失败",
                `偏移 ${index * chunkSize} 期望 ${length} 字节，实得 ${bytesRead} 字节`);
            }
          }
          await this.request("PUT", `/api/upload/${session}/chunk/${index}`, { body: buf });
        }
      } catch (err) {
        failure = failure || err;
      } finally {
        if (fh) await fh.close();
      }
    });
    await Promise.all(workers);
    if (failure) throw failure;
    const done = await this.request("POST", `/api/upload/${session}/complete`);
    if (done?.state === "done") return done;
    if (done?.state === "error") throw new APIError(0, "上传失败", done.error || "");
    const deadline = Date.now() + 300_000;
    while (Date.now() < deadline) {
      const status = await this.request("GET", `/api/upload/${session}`);
      if (status.state === "done") return status;
      if (status.state === "error") throw new APIError(0, "上传失败", status.error || "");
      await new Promise((resolve) => setTimeout(resolve, pollMs));
    }
    throw new APIError(0, "上传收尾超时", session);
  }

  uploadTasks() { return this.request("GET", "/api/upload/tasks"); }
  uploadStatus(session) { return this.request("GET", `/api/upload/${encodeURIComponent(session)}`); }
  cancelUpload(session) { return this.request("POST", `/api/upload/${encodeURIComponent(session)}/cancel`); }
  resolveUpload(session, checksum) {
    return this.request("POST", `/api/upload/${encodeURIComponent(session)}/resolve`, {
      json: { checksum },
    });
  }

  // ---------------------------------------------------------------- 下载
  /**
   * 请求交付计划：只协商通道与密钥，不下载任何字节。
   * 返回计划包含 localDecryptMaxBytes（单位字节），该阈值由服务端动态配置
   * （delivery.local_decrypt_max_bytes）决定，用于指示客户端本地解密的明文上限；
   * 下载用途下明文体积超过该上限时，服务端会自动降级为 proxy_decrypt 明文流计划。
   * clientPublicKey 是 base64 SPKI DER；密文计划会附带用该公钥封装的内容密钥。
   * preferMode 可选 "direct" | "proxy" | "proxy_decrypt"，覆盖默认调度。
   * clientIp 可选，代传终端用户真实地址（仅 API Key 身份生效），将票据绑定至访客网段。
   */
  prepareDownload(filePath, clientPublicKey, preview = false, clientIp = "", preferMode = "") {
    const json = { path: filePath, clientPublicKey };
    if (typeof clientIp === "string" && clientIp.trim()) json.clientIp = clientIp.trim();
    if (typeof preferMode === "string" && preferMode.trim()) json.preferMode = preferMode.trim();
    return this.request("POST", preview ? "/api/fs/preview" : "/api/fs/download", { json });
  }

  /**
   * 回执交付票据（bytes 为实际接收字节；传 0 或省略时按票据预扣全额结算）。
   * 明文通道（proxy_decrypt）由服务端自动结算，客户端回执会被拒绝；密文中转（proxy）仅在非 Range 整包流式传输时自动结算。
   */
  settle(ticketId, bytes = 0) {
    if (!ticketId) return Promise.resolve();
    const n = typeof bytes === "number" && Number.isFinite(bytes) && bytes >= 0 ? Math.trunc(bytes) : 0;
    return this.request("POST", "/api/fs/settle", { json: { ticketId, bytes: n } });
  }

  // 本方法由后端自己取字节，票据按后端自身网段绑定，不接受代传访客 IP。
  async download(filePath, dest, preview = false, preferMode = "") {
    const { privateKey, publicKey } = generateKeyPairSync("rsa", {
      modulusLength: 2048,
      publicKeyEncoding: { type: "spki", format: "der" },
      privateKeyEncoding: { type: "pkcs8", format: "pem" },
    });
    const pubB64 = Buffer.from(publicKey).toString("base64");
    let plan = await this.prepareDownload(
      filePath,
      pubB64,
      preview,
      "",
      preferMode,
    );
    const localDecryptLimit = Number(plan.localDecryptMaxBytes);
    if (
      plan.contentForm !== "plaintext" &&
      Number.isFinite(localDecryptLimit) &&
      localDecryptLimit > 0 &&
      Number(plan.plainSize) > localDecryptLimit
    ) {
      plan = await this.prepareDownload(
        filePath,
        pubB64,
        preview,
        "",
        "proxy_decrypt",
      );
      const retryLimit = Number(plan.localDecryptMaxBytes);
      const retryPlainSize = Number(plan.plainSize);
      if (
        plan.contentForm !== "plaintext" &&
        Number.isFinite(retryLimit) &&
        retryLimit > 0 &&
        Number.isFinite(retryPlainSize) &&
        retryPlainSize > retryLimit
      ) {
        throw new APIError(
          0,
          `明文大小超过服务端配置的本地解密上限（明文 ${retryPlainSize} 字节，上限 ${retryLimit} 字节），且服务端未返回明文流计划`,
        );
      }
    }
    const targetDest = await resolveDownloadDest(dest, plan.fileName);
    if (plan.contentForm === "plaintext") {
      if (!plan.streamUrl) throw new APIError(0, "交付计划缺少可下载地址");
      await this._downloadPlain(plan, targetDest);
      return plan;
    }
    if (!plan.encryption) throw new APIError(0, "交付计划缺少解密材料");
    const tempDir = await mkdtemp(path.join(tmpdir(), "xph-"));
    const cipherPath = path.join(tempDir, "cipher.bin");
    try {
      if (plan.mode === "direct" && plan.url) {
        await this._saveStream(plan.url, cipherPath);
      } else if (plan.streamUrl) {
        await this._saveStream(plan.streamUrl, cipherPath, true);
      } else {
        throw new APIError(0, "交付计划缺少可下载地址");
      }
      await this._decryptFile(cipherPath, targetDest, plan, privateKey);
    } finally {
      // 失败时不回执：密文票据一旦回执即按预扣全额结算，不回执则到期退款。
      await rm(tempDir, { recursive: true, force: true });
    }
    if (plan.ticketId) {
      try {
        await this.settle(plan.ticketId, Number(plan.plainSize || 0));
      } catch { /* 结算失败不影响已落盘文件 */ }
    }
    return plan;
  }

  /** 明文计划由服务端产出，仍要核对长度与摘要，截断的流不能当成功落盘。 */
  async _downloadPlain(plan, dest) {
    const res = await doFetch(this._siteUrl(plan.streamUrl), {
      headers: { Authorization: `Bearer ${this.apiKey}` },
    });
    if (!res.ok) throw await responseError(res, `接收失败：HTTP ${res.status}`);
    const hash = createHash("sha256");
    let done = 0;
    const meter = new Transform({
      transform(chunk, _encoding, callback) {
        hash.update(chunk);
        done += chunk.length;
        callback(null, chunk);
      },
    });
    const tempPath = tempSibling(dest);
    try {
      if (!res.body) throw new APIError(0, "响应没有内容");
      await pipeline(Readable.fromWeb(res.body), meter, createWriteStream(tempPath));
      if (plan.plainSize && done !== Number(plan.plainSize)) {
        throw new APIError(0, `内容长度不一致：期望 ${plan.plainSize} 字节，实得 ${done} 字节`);
      }
      const digest = hash.digest("hex").toLowerCase();
      if (plan.checksum && digest !== String(plan.checksum).toLowerCase()) {
        throw new APIError(0, `内容校验失败：期望 ${plan.checksum}，实得 ${digest}`);
      }
      await rename(tempPath, dest);
    } catch (err) {
      await rm(tempPath, { force: true });
      throw err;
    }
  }

  async _decryptFile(cipherPath, dest, plan, privateKey) {
    const meta = plan.encryption;
    if (!meta?.keyEnvelope) throw new APIError(0, "交付计划缺少解密材料");
    const src = await open(cipherPath, "r");
    const hash = createHash("sha256");
    const tempPath = tempSibling(dest);
    let out = null;
    try {
      const header = Buffer.alloc(64);
      const head = await src.read(header, 0, 64, 0);
      if (head.bytesRead !== 64 || header.subarray(0, 8).toString() !== "XPHCRPT1") {
        throw new APIError(0, "密文文件头无效");
      }
      if (header[8] !== 1) {
        throw new APIError(0, "密文文件头无效", `不支持的加密算法标识 ${header[8]}`);
      }
      const blockLog2 = header[9];
      if (blockLog2 < 9 || blockLog2 > 26) {
        throw new APIError(0, "密文文件头无效", `非法的块大小指数 ${blockLog2}`);
      }
      const plainSizeBig = header.readBigUInt64LE(28);
      if (plainSizeBig > 1n << 62n) {
        throw new APIError(0, "密文文件头无效", "非法的明文长度");
      }
      const plainSize = Number(plainSizeBig);
      if (!Number.isSafeInteger(plainSize)) {
        throw new APIError(0, "密文文件头无效", "明文长度超出可安全处理范围");
      }
      const noncePrefix = header.readUInt32LE(36);
      const blockSize = 2 ** blockLog2;
      const blockCount = plainSize === 0 ? 0 : Math.ceil(plainSize / blockSize);
      const cipherSize = 64 + plainSize + blockCount * 16;

      const problems = [];
      if (Number(meta.chunkLog2) !== blockLog2) {
        problems.push(`块大小指数 头=${blockLog2} 记录=${meta.chunkLog2}`);
      }
      if (Number(meta.plainSize) !== plainSize) {
        problems.push(`明文长度 头=${plainSize} 记录=${meta.plainSize}`);
      }
      if (Number(meta.cipherSize) !== cipherSize) {
        problems.push(`密文长度 头=${cipherSize} 记录=${meta.cipherSize}`);
      }
      if ((Number(meta.noncePrefix) >>> 0) !== noncePrefix) {
        problems.push(`nonce 前缀 头=${noncePrefix} 记录=${meta.noncePrefix}`);
      }
      if (problems.length > 0) {
        throw new APIError(0, "对象与记录不一致，已中止", problems.join("；"));
      }

      const info = await stat(cipherPath);
      if (info.size !== cipherSize) {
        throw new APIError(0, "密文长度与文件头不一致", `头=${cipherSize} 实际=${info.size}`);
      }

      const dek = privateDecrypt(
        { key: privateKey, padding: constants.RSA_PKCS1_OAEP_PADDING, oaepHash: "sha256" },
        Buffer.from(meta.keyEnvelope, "base64"),
      );
      const aad = header.subarray(0, 40);
      const prefix = Buffer.alloc(4);
      prefix.writeUInt32BE(noncePrefix, 0);
      out = await open(tempPath, "w");
      let position = 64;
      let remaining = plainSize;
      let index = 0;
      while (remaining > 0) {
        const take = Math.min(blockSize, remaining);
        const encrypted = Buffer.alloc(take + 16);
        const { bytesRead } = await src.read(encrypted, 0, encrypted.length, position);
        if (bytesRead !== encrypted.length) throw new APIError(0, "密文被截断");
        const counter = Buffer.alloc(8);
        counter.writeBigUInt64BE(BigInt(index));
        const decipher = createDecipheriv("aes-256-gcm", dek, Buffer.concat([prefix, counter]));
        decipher.setAAD(aad);
        decipher.setAuthTag(encrypted.subarray(take));
        const plain = Buffer.concat([decipher.update(encrypted.subarray(0, take)), decipher.final()]);
        await out.write(plain);
        hash.update(plain);
        remaining -= take;
        position += encrypted.length;
        index += 1;
      }
      await out.close();
      out = null;

      const expectedChecksum = plan.checksum || meta.checksum;
      if (expectedChecksum && hash.digest("hex").toLowerCase() !== String(expectedChecksum).toLowerCase()) {
        throw new APIError(0, `内容校验失败：期望 ${expectedChecksum}，实得与明文不一致`);
      }
      await rename(tempPath, dest);
    } catch (err) {
      if (out) {
        try { await out.close(); } catch { /* 关闭失败不覆盖原始错误 */ }
        out = null;
      }
      await rm(tempPath, { force: true });
      throw err;
    } finally {
      await src.close();
      if (out) await out.close();
    }
  }

  // ---------------------------------------------------------------- 分享
  async createShare(filePath, {
    accessMode = "public", password = "", customMarkdown = "",
    expiresAt = 0, maxViews = 0, maxDeliveries = 0,
  } = {}) {
    const data = await this.request("POST", "/api/share", {
      json: {
        path: filePath, accessMode, password,
        customMarkdown, expiresAt, maxViews, maxDeliveries,
      },
    });
    return data.share;
  }

  listShares(limit = 100, offset = 0) {
    return this.request("GET", `/api/share?limit=${encodeURIComponent(limit)}&offset=${encodeURIComponent(offset)}`);
  }
  updateShare(shareId, updates = {}) {
    return this.request("PATCH", `/api/share/${encodeURIComponent(shareId)}`, { json: updates })
      .then((data) => data.share);
  }
  deleteShare(shareId) { return this.request("DELETE", `/api/share/${encodeURIComponent(shareId)}`); }
  listShareAccesses(shareId, limit = 100) {
    const query = new URLSearchParams({ limit: String(limit) });
    return this.request(
      "GET",
      `/api/share/${encodeURIComponent(shareId)}/accesses?${query.toString()}`,
    );
  }
  createPickup(shareId, maxUses = 1, ttlSec = 0) {
    const json = { maxUses };
    if (typeof ttlSec === "number" && Number.isFinite(ttlSec) && ttlSec > 0) {
      json.ttlSec = Math.trunc(ttlSec);
    }
    return this.request("POST", `/api/share/${encodeURIComponent(shareId)}/pickup`, {
      json,
    }).then((data) => data.pickup);
  }
  listPickups(shareId) {
    return this.request("GET", `/api/share/${encodeURIComponent(shareId)}/pickup`);
  }
  deletePickup(code) {
    return this.request("DELETE", `/api/pickup/${encodeURIComponent(code)}`);
  }
  resolveShare(shareId, password = "") {
    return this.request("POST", `/api/s/${encodeURIComponent(shareId)}/resolve`, {
      json: { password },
    });
  }
  listShareNodes(shareId, relPath = "/", password = "") {
    return this.request("POST", `/api/s/${encodeURIComponent(shareId)}/list`, {
      json: { relPath, password },
    });
  }
  prepareShareDownload(shareId, {
    targetPath = "", relPath = "", password = "",
    clientPublicKey = "", preview = false, preferMode = "",
  } = {}) {
    const json = { targetPath, relPath, password, clientPublicKey };
    if (preferMode) json.preferMode = preferMode;
    const action = preview ? "preview" : "download";
    return this.request("POST", `/api/s/${encodeURIComponent(shareId)}/${action}`, { json });
  }
  resolvePickup(code) {
    return this.request("POST", `/api/p/${encodeURIComponent(code)}/resolve`);
  }
  preparePickupDownload(code, {
    targetPath = "", relPath = "", clientPublicKey = "",
    preview = false, preferMode = "",
  } = {}) {
    const json = { targetPath, relPath, clientPublicKey };
    if (preferMode) json.preferMode = preferMode;
    const action = preview ? "preview" : "download";
    return this.request("POST", `/api/p/${encodeURIComponent(code)}/${action}`, { json });
  }
  shareUrl(shareId) { return `${this.baseUrl}/s/${encodeURIComponent(shareId)}`; }

  // ---------------------------------------------------------------- 直链
  async createDirectLink(filePath, expiresAt = 0, maxHits = 0) {
    const data = await this.request("POST", "/api/direct-link", { json: { path: filePath, expiresAt, maxHits } });
    return data.link;
  }

  listDirectLinks(limit = 100, offset = 0) {
    return this.request("GET", `/api/direct-link?limit=${encodeURIComponent(limit)}&offset=${encodeURIComponent(offset)}`);
  }
  updateDirectLink(linkId, updates = {}) {
    return this.request("PATCH", `/api/direct-link/${encodeURIComponent(linkId)}`, { json: updates })
      .then((data) => data.link);
  }
  deleteDirectLink(linkId) {
    return this.request("DELETE", `/api/direct-link/${encodeURIComponent(linkId)}`);
  }
  async directLinkTarget(linkId) {
    const data = await this.request("GET", `/api/direct-link/${encodeURIComponent(linkId)}/target`);
    return data.path;
  }
  listNodeDirectLinks(checksums) {
    const query = new URLSearchParams({ checksums: (checksums || []).join(",") });
    return this.request("GET", `/api/direct-link/nodes?${query.toString()}`);
  }
  directLinkUrl(linkId) { return `${this.baseUrl}/d/${encodeURIComponent(linkId)}`; }

  // ---------------------------------------------------------------- 归档
  listArchive(limit = 100, offset = 0) {
    return this.request("GET", `/api/archive?limit=${encodeURIComponent(limit)}&offset=${encodeURIComponent(offset)}`);
  }
  restoreArchive(batchId) {
    return this.request("POST", `/api/archive/${encodeURIComponent(batchId)}/restore`);
  }
  clearArchive(batchId) {
    return this.request("POST", `/api/archive/${encodeURIComponent(batchId)}/clear`);
  }
  clearAllArchive() { return this.request("POST", "/api/archive/clear-all"); }

  // ---------------------------------------------------------------- 云下载
  async createCloudDownload(url, { parentPath = "/", fileName = "", conflictAction = "rename" } = {}) {
    const json = {
      url,
      parentPath: parentPath || "/",
      conflictAction: conflictAction || "rename",
    };
    if (fileName) json.fileName = fileName;
    const data = await this.request("POST", "/api/cloud-download", { json });
    return data.task;
  }

  listCloudDownloads({ status = "all", limit = 50, offset = 0 } = {}) {
    const query = new URLSearchParams({
      status: status || "all",
      limit: String(limit),
      offset: String(offset),
    });
    return this.request("GET", `/api/cloud-download?${query.toString()}`);
  }

  async getCloudDownload(taskId, { signal } = {}) {
    const data = await this.request("GET", `/api/cloud-download/${encodeURIComponent(taskId)}`, { signal });
    return data.task;
  }

  async cancelCloudDownload(taskId) {
    const data = await this.request("POST", `/api/cloud-download/${encodeURIComponent(taskId)}/cancel`);
    return data.task;
  }

  async retryCloudDownload(taskId) {
    const data = await this.request("POST", `/api/cloud-download/${encodeURIComponent(taskId)}/retry`);
    return data.task;
  }

  deleteCloudDownload(taskId) {
    return this.request("DELETE", `/api/cloud-download/${encodeURIComponent(taskId)}`);
  }

  async waitCloudDownload(taskId, { pollMs = 1000, timeoutMs = 30 * 60 * 1000, signal } = {}) {
    const interval = Number.isFinite(pollMs) && pollMs > 0 ? pollMs : 1000;
    const limit = Number.isFinite(timeoutMs) && timeoutMs > 0 ? timeoutMs : 30 * 60 * 1000;
    const deadline = Date.now() + limit;
    while (true) {
      if (signal?.aborted) throw abortError(signal);
      const task = await this.getCloudDownload(taskId, { signal });
      if (task && (task.state === "done" || task.state === "failed" || task.state === "canceled")) {
        return task;
      }
      const remaining = deadline - Date.now();
      if (remaining <= 0) {
        throw new APIError(0, "等待云下载超时", taskId);
      }
      await sleep(Math.min(interval, remaining), signal);
    }
  }

  // ---------------------------------------------------------------- 公告
  listAnnouncements(kinds = []) {
    const list = Array.isArray(kinds) ? kinds : (kinds ? [kinds] : []);
    const query = new URLSearchParams();
    if (list.length > 0) query.set("kinds", list.join(","));
    const suffix = query.toString() ? `?${query.toString()}` : "";
    return this.request("GET", `/api/announcements${suffix}`);
  }
}

function printUsage() {
  console.error("用法: node xiaoyuposthub-next-sdk-v6.mjs --version");
  console.error("      node xiaoyuposthub-next-sdk-v6.mjs <本地文件> [目标目录]");
  console.error("      node xiaoyuposthub-next-sdk-v6.mjs --cloud-download <url> [parentPath] [--name <name>] [--conflict <rename|overwrite|skip>] [--poll-ms <ms>]");
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2);
  const first = args[0];
  if (first === "--version") {
    console.log(await sdkVersion());
  } else if (first === "--cloud-download") {
    let fileName = "";
    let conflictAction = "rename";
    let pollMs = 1000;
    const positional = [];
    for (let i = 1; i < args.length; i += 1) {
      const arg = args[i];
      if (arg === "--name" && i + 1 < args.length) {
        fileName = args[++i];
      } else if (arg.startsWith("--name=")) {
        fileName = arg.slice("--name=".length);
      } else if (arg === "--conflict" && i + 1 < args.length) {
        conflictAction = args[++i];
      } else if (arg.startsWith("--conflict=")) {
        conflictAction = arg.slice("--conflict=".length);
      } else if (arg === "--poll-ms" && i + 1 < args.length) {
        pollMs = Number(args[++i]);
      } else if (arg.startsWith("--poll-ms=")) {
        pollMs = Number(arg.slice("--poll-ms=".length));
      } else if (arg.startsWith("-")) {
        console.error(`未知选项: ${arg}`);
        printUsage();
        process.exit(2);
      } else {
        positional.push(arg);
      }
    }
    const [targetUrl, parentPath = "/"] = positional;
    if (!targetUrl || !Number.isFinite(pollMs) || pollMs <= 0) {
      printUsage();
      process.exit(2);
    }
    const client = new Client();
    const created = await client.createCloudDownload(targetUrl, {
      parentPath,
      fileName,
      conflictAction,
    });
    const finalTask = await client.waitCloudDownload(created.id, { pollMs });
    console.log(JSON.stringify(finalTask, null, 2));
    if (finalTask?.state !== "done") {
      process.exit(1);
    }
  } else if (first && !first.startsWith("-")) {
    const parent = args[1] || "/";
    const client = new Client();
    const result = await client.upload(first, parent);
    console.log(JSON.stringify(result, null, 2));
  } else {
    printUsage();
    process.exit(2);
  }
}
