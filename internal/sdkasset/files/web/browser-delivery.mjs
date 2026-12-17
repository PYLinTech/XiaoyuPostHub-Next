// 浏览器端交付与云下载辅助模块（SDK v6）。
//
// 交付流程与站内前端保持同一套无本地文件系统选择器规则：
// - 明文大小不超过服务端配置的本地解密上限（交付计划中的 localDecryptMaxBytes）
//   且支持 WebCrypto 的 direct / proxy 密文计划：浏览器现场生成临时
//   RSA-OAEP 密钥对，向你的后端申请交付计划（后端用 API Key 转发给站点），随后
//   拉取密文并在本地完成 XPH1 分块 AES-GCM 解密与 SHA-256 校验，生成 Blob 后
//   通过临时 <a> 标签触发浏览器原生下载（60 秒后释放 ObjectURL）。
// - 明文大小超过该上限或无 WebCrypto（非 HTTPS/localhost）：
//   申请 preferMode="proxy_decrypt" 的服务端明文流计划，直接通过临时 <a> 标签
//   触发浏览器原生下载，不经过本地解密，也不上报票据回执（服务端自动结算）。
//
// 云下载 helpers（createCloudDownload / listCloudDownloads / getCloudDownload /
// cancelCloudDownload / retryCloudDownload / deleteCloudDownload / waitCloudDownload）：
// 浏览器中不要把 API Key 硬编码到页面里；建议将 baseUrl 指向你自己的后端代理
// （或留空走同源相对路径），由后端注入 Authorization 头并保持相同路径与响应信封。

const MAGIC = "XPHCRPT1";
const HEADER_SIZE = 64;
const AAD_SIZE = 40;
const TAG_SIZE = 16;
const NONCE_SIZE = 12;
const KEY_SIZE = 32;
const MIN_BLOCK_LOG2 = 9;
const MAX_BLOCK_LOG2 = 26;
const DEFAULT_BATCH_BLOCKS = 8;
const DEFAULT_CONCURRENCY = 6;
const BLOB_REVOKE_DELAY_MS = 60 * 1000;

/**
 * 解析本地解密明文体积上限（单位字节）。
 * 优先取 options.localDecryptMaxBytes，其次取 plan.localDecryptMaxBytes；
 * 必须为有限正数（向下取整），若均未提供或无效则返回 0。
 */
export function resolveLocalDecryptLimit(plan, options = {}) {
  for (const raw of [options?.localDecryptMaxBytes, plan?.localDecryptMaxBytes]) {
    if (typeof raw === "boolean" || raw === null || raw === undefined || raw === "") {
      continue;
    }
    const value = Number(raw);
    if (Number.isFinite(value) && value > 0) {
      const floored = Math.floor(value);
      if (floored > 0) {
        return floored;
      }
    }
  }
  return 0;
}

export class DeliveryError extends Error {
  constructor(message, { code = "", status = 0, detail = "", retryAfter = undefined } = {}) {
    super(message);
    this.name = "DeliveryError";
    this.code = code;
    this.status = status;
    this.detail = detail;
    this.retryAfter = retryAfter;
  }
}

/** 需要 HTTPS（或 localhost）与 WebCrypto；非安全上下文下无法在浏览器本地解密。 */
export function encryptionSupported() {
  return typeof crypto !== "undefined" && !!crypto.subtle && globalThis.isSecureContext;
}

/**
 * 生成一次交付专用的临时 RSA-OAEP 密钥对。
 * 私钥只留在内存里，用完即弃；每次交付都新建。
 */
export async function createClientKeyPair() {
  if (!encryptionSupported()) {
    throw new DeliveryError("当前环境不支持浏览器本地解密（需要 HTTPS 与 WebCrypto）", {
      code: "WEBCRYPTO_UNAVAILABLE",
    });
  }
  const pair = await crypto.subtle.generateKey(
    {
      name: "RSA-OAEP",
      modulusLength: 2048,
      publicExponent: new Uint8Array([0x01, 0x00, 0x01]),
      hash: "SHA-256",
    },
    false,
    ["encrypt", "decrypt"],
  );
  const spki = await crypto.subtle.exportKey("spki", pair.publicKey);
  return {
    /** base64 SPKI DER，提交给你自己的后端并转发给站点的 clientPublicKey。 */
    publicKey: bytesToBase64(new Uint8Array(spki)),
    /** 解开交付计划里的 keyEnvelope，得到 32 字节内容密钥。 */
    async unwrap(envelopeBase64) {
      let raw;
      try {
        raw = await crypto.subtle.decrypt(
          { name: "RSA-OAEP" },
          pair.privateKey,
          base64ToBytes(envelopeBase64),
        );
      } catch (err) {
        throw new DeliveryError(`解开内容密钥失败：${String(err)}`, {
          code: "KEY_UNWRAP_FAILED",
          detail: String(err),
        });
      }
      const dek = new Uint8Array(raw);
      if (dek.byteLength !== KEY_SIZE) {
        throw new DeliveryError(`内容密钥长度应为 ${KEY_SIZE}，实得 ${dek.byteLength}`, {
          code: "INVALID_KEY_LENGTH",
        });
      }
      return dek;
    },
  };
}

/**
 * 向你自己的后端（或站点代理）请求交付计划。
 * 后端应调用站点 /api/fs/download，转发 clientPublicKey / preferMode / clientIp，
 * 再把计划原样返回（其中不包含 API Key）。
 * 兼容统一信封 { ok: true, data: plan } 与直接返回 plan 对象两种形态。
 */
export async function requestDeliveryPlan(
  endpoint,
  path,
  pair,
  { signal, preferMode = "", clientIp = "" } = {},
) {
  const body = { path };
  if (pair && pair.publicKey) {
    body.clientPublicKey = pair.publicKey;
  }
  if (preferMode) {
    body.preferMode = preferMode;
  }
  if (clientIp) {
    body.clientIp = clientIp;
  }

  let res;
  try {
    res = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      signal,
    });
  } catch (err) {
    if (isAbortError(err, signal)) throw err;
    throw new DeliveryError("网络连接失败，请检查网络后重试", {
      code: "network_error",
      detail: String(err),
    });
  }

  return parseJsonResponse(res, `申请交付计划失败：HTTP ${res.status}`);
}

/**
 * 回执交付票据。密文通道（direct / proxy）在传输完成后由客户端上报字节结算；
 * 明文通道（proxy_decrypt）由服务端自动结算，客户端无需也不应回执（调用会返回 403）。
 */
export async function reportSettlement(endpoint, plan, bytes = 0, { signal } = {}) {
  if (!endpoint || !plan?.ticketId || plan.mode === "proxy_decrypt") {
    return true;
  }
  const settledBytes =
    typeof bytes === "number" && Number.isFinite(bytes) && bytes >= 0
      ? Math.trunc(bytes)
      : Number(plan.plainSize || 0);
  try {
    const res = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ticketId: plan.ticketId, bytes: settledBytes }),
      signal,
    });
    return res.ok;
  } catch {
    return false;
  }
}

/**
 * 触发交付计划对应的浏览器原生下载（适用于 proxy_decrypt 明文流计划）。
 */
export function downloadDeliveryPlan(plan) {
  const url = plan?.streamUrl || plan?.url;
  if (!url) {
    throw new DeliveryError("交付计划缺少下载地址", { code: "MISSING_DOWNLOAD_URL" });
  }
  triggerAnchorDownload(url, plan?.fileName || "download.bin");
}

/**
 * 接收一次交付计划：
 * - proxy_decrypt 或 contentForm="plaintext"：直接走浏览器原生下载，不要求 pair，
 *   不进行本地解密，也不回执票据（服务端自动结算）。
 * - direct / proxy 且 contentForm="ciphertext"：依据服务端配置的本地解密上限
 *   （交付计划中的 localDecryptMaxBytes，或 options.localDecryptMaxBytes）判定：
 *   缺少有效上限时抛 code="MISSING_LOCAL_DECRYPT_LIMIT"，明文大小超过该上限时
 *   在发起网络请求前抛 code="EXCEEDS_LOCAL_DECRYPT_LIMIT"；未超限且具备有效密钥对时，
 *   取文件头 → 解密钥 → 分块解密 → SHA-256 校验，返回含 Blob 的结果交给 saveDelivery 触发下载。
 */
export async function receiveDelivery(plan, pair, options = {}) {
  const report = options.onProgress ?? (() => {});
  const signal = options.signal;

  if (plan?.mode === "proxy_decrypt" || plan?.contentForm === "plaintext") {
    downloadDeliveryPlan(plan);
    const plainSize = Number(plan?.plainSize || 0);
    report({
      phase: "delivering",
      bytesDone: plainSize,
      bytesTotal: plainSize,
      message: "已交给浏览器下载（服务端明文流）",
    });
    return {
      mode: plan?.mode || "proxy_decrypt",
      fileName: plan?.fileName || "download.bin",
      mimeType: plan?.mimeType || "",
      bytes: plainSize,
      checksum: plan?.checksum || "",
      blob: null,
      native: true,
    };
  }

  if ((plan?.mode === "direct" || plan?.mode === "proxy") && plan?.contentForm === "ciphertext") {
    const meta = plan.encryption;
    if (!meta) {
      throw new DeliveryError("交付计划声明为密文，但没有提供解密元数据。", {
        code: "MISSING_ENCRYPTION_META",
      });
    }
    if (!plan.checksum) {
      throw new DeliveryError("交付计划缺少明文摘要，无法校验完整性。", {
        code: "MISSING_CHECKSUM",
      });
    }
    const limit = resolveLocalDecryptLimit(plan, options);
    if (limit <= 0) {
      throw new DeliveryError(
        "交付计划缺少 localDecryptMaxBytes（本地解密上限由服务端配置决定，请确认后端已转发站点交付计划或在 options.localDecryptMaxBytes 指定）。",
        { code: "MISSING_LOCAL_DECRYPT_LIMIT" },
      );
    }
    const metaPlainSize = Number(meta.plainSize ?? plan.plainSize ?? 0);
    if (
      metaPlainSize > limit ||
      Number(plan.plainSize || 0) > limit
    ) {
      throw new DeliveryError(
        `明文大小超过服务端配置的本地解密上限（${limit} 字节），浏览器不再本地解密；请在申请交付计划时传入 preferMode: "proxy_decrypt" 走服务端明文流原生下载。`,
        { code: "EXCEEDS_LOCAL_DECRYPT_LIMIT" },
      );
    }
    if (!pair || typeof pair.unwrap !== "function") {
      throw new DeliveryError(
        '缺少浏览器密钥对，无法本地解密；无 WebCrypto 时请申请 preferMode="proxy_decrypt" 的明文计划。',
        { code: "NO_KEY_PAIR" },
      );
    }

    report({ phase: "fetching", bytesDone: 0, bytesTotal: meta.plainSize, message: "正在读取文件头" });
    const headerBytes = await fetchCipherRange(plan, 0, HEADER_SIZE - 1, signal);
    const header = parseXphHeader(headerBytes);
    assertHeaderMatchesMeta(header, meta);

    const dek = await pair.unwrap(meta.keyEnvelope);
    const key = await crypto.subtle.importKey("raw", dek, { name: "AES-GCM" }, false, [
      "decrypt",
    ]);

    const parts = [];
    const hasher = new Sha256();
    let done = 0;

    await decryptAll(
      key,
      header,
      (start, endExclusive, rangeSignal) =>
        fetchCipherRange(plan, start, endExclusive - 1, rangeSignal),
      async (plain) => {
        hasher.update(plain);
        parts.push(plain);
        done += plain.byteLength;
        report({
          phase: "decrypting",
          bytesDone: done,
          bytesTotal: header.plainSize,
          message: "正在本地解密",
        });
      },
      {
        concurrency: options.concurrency ?? DEFAULT_CONCURRENCY,
        batchBlocks: options.batchBlocks ?? DEFAULT_BATCH_BLOCKS,
        signal,
      },
    );
    signal?.throwIfAborted();

    report({
      phase: "verifying",
      bytesDone: done,
      bytesTotal: header.plainSize,
      message: "正在校验完整性",
    });
    const digest = hasher.hex();
    if (digest !== String(plan.checksum).toLowerCase()) {
      throw new DeliveryError(`内容校验失败：期望 ${plan.checksum}，实得 ${digest}`, {
        code: "CHECKSUM_MISMATCH",
      });
    }

    signal?.throwIfAborted();
    report({
      phase: "delivering",
      bytesDone: done,
      bytesTotal: header.plainSize,
      message: "正在准备浏览器下载",
    });
    return {
      fileName: plan.fileName || "download.bin",
      mimeType: plan.mimeType,
      bytes: done,
      checksum: digest,
      blob: new Blob(parts, { type: plan.mimeType || "application/octet-stream" }),
    };
  }

  throw new DeliveryError(
    `不支持的交付计划类型（mode=${plan?.mode ?? "未知"}，contentForm=${plan?.contentForm ?? "未知"}）。` +
      '请申请 direct / proxy 密文计划，或传入 preferMode="proxy_decrypt" 申请服务端明文流计划。',
    { code: "UNSUPPORTED_DELIVERY_MODE" },
  );
}

/**
 * 按块序并发取密文并解密。
 *
 * 与站内前端同一条窗口策略：在途批次最多 concurrency 个，已解密但尚未轮到
 * 交付的批次按序暂存；回调永远按块序执行，避免并发完成顺序把文件拼错。
 */
async function decryptAll(key, header, readRange, onBlock, options = {}) {
  if (header.blockCount === 0) {
    return;
  }
  const concurrency = Math.max(1, options.concurrency ?? DEFAULT_CONCURRENCY);
  const batchBlocks = Math.max(1, options.batchBlocks ?? DEFAULT_BATCH_BLOCKS);
  const batchCount = Math.ceil(header.blockCount / batchBlocks);
  const workController = new AbortController();
  const abortWork = () => workController.abort();
  if (options.signal?.aborted) {
    abortWork();
  } else {
    options.signal?.addEventListener("abort", abortWork, { once: true });
  }
  const signal = workController.signal;

  const pending = new Map();
  let deliverIndex = 0;
  let deliverError = null;
  const windowWaiters = new Set();
  const wakeWindowWaiters = () => {
    for (const wake of [...windowWaiters]) {
      wake();
    }
  };
  const waitForWindow = async (batchIndex) => {
    while (batchIndex >= deliverIndex + concurrency) {
      if (deliverError) {
        return false;
      }
      if (signal.aborted) {
        throw abortError(signal);
      }
      await new Promise((resolve, reject) => {
        const cleanup = () => {
          windowWaiters.delete(wake);
          signal.removeEventListener("abort", abort);
        };
        const wake = () => {
          cleanup();
          resolve();
        };
        const abort = () => {
          cleanup();
          reject(abortError(signal));
        };
        windowWaiters.add(wake);
        signal.addEventListener("abort", abort, { once: true });
        if (signal.aborted) {
          abort();
        }
      });
    }
    return !deliverError;
  };

  // 串成一条 promise 链，保证同一时刻只有一处调用 onBlock，且严格按块序。
  let delivery = Promise.resolve();
  const scheduleDelivery = () => {
    delivery = delivery.then(async () => {
      for (;;) {
        const blocks = pending.get(deliverIndex);
        if (!blocks) {
          return;
        }
        pending.delete(deliverIndex);
        const base = deliverIndex * batchBlocks;
        for (let i = 0; i < blocks.length; i++) {
          if (signal.aborted) {
            throw abortError(signal);
          }
          await onBlock(blocks[i], base + i);
        }
        deliverIndex += 1;
        wakeWindowWaiters();
      }
    });
    // 交付侧失败（如 Blob 分配或处理异常）要立刻让在途 worker 停手。
    void delivery.catch((err) => {
      deliverError ??= err;
      workController.abort();
      wakeWindowWaiters();
    });
  };

  let nextBatch = 0;
  const worker = async () => {
    for (;;) {
      if (signal.aborted) {
        throw abortError(signal);
      }
      if (deliverError) {
        return;
      }
      const batchIndex = nextBatch++;
      if (batchIndex >= batchCount) {
        return;
      }
      if (!(await waitForWindow(batchIndex))) {
        return;
      }
      const first = batchIndex * batchBlocks;
      const last = Math.min(first + batchBlocks, header.blockCount) - 1;
      const start = blockCipherOffset(header, first);
      const end = blockCipherOffset(header, last) + blockCipherLen(header, last);
      const cipher = await readRange(start, end, signal);

      const blocks = [];
      let cursor = 0;
      for (let index = first; index <= last; index++) {
        const length = blockCipherLen(header, index);
        blocks.push(await decryptBlock(key, header, index, cipher.subarray(cursor, cursor + length)));
        cursor += length;
      }
      if (signal.aborted) {
        throw abortError(signal);
      }
      pending.set(batchIndex, blocks);
      scheduleDelivery();
    }
  };

  const workers = Array.from({ length: Math.min(concurrency, batchCount) }, worker);
  try {
    await Promise.all(workers);
    await delivery;
  } catch (err) {
    workController.abort();
    deliverError ??= err;
    await Promise.allSettled(workers);
    await delivery.catch(() => {});
    pending.clear();
    wakeWindowWaiters();
    throw deliverError;
  } finally {
    options.signal?.removeEventListener("abort", abortWork);
  }
}

/** 把内存中的 Blob 结果交给浏览器原生下载，60 秒后释放 ObjectURL。 */
export function saveDelivery(result) {
  if (!result || !result.blob) {
    return false;
  }
  const url = URL.createObjectURL(result.blob);
  triggerAnchorDownload(url, result.fileName || "download.bin");
  const scheduleRevoke =
    typeof globalThis.setTimeout === "function" ? globalThis.setTimeout : setTimeout;
  scheduleRevoke(() => URL.revokeObjectURL(url), BLOB_REVOKE_DELAY_MS);
  return true;
}

// ---------------------------------------------------------------- XPH 解析

export function parseXphHeader(raw) {
  if (raw.byteLength < HEADER_SIZE) {
    throw new DeliveryError(`文件头被截断：需要 ${HEADER_SIZE} 字节，实得 ${raw.byteLength}`, {
      code: "INVALID_XPH_HEADER",
    });
  }
  if (latin1(raw.subarray(0, MAGIC.length)) !== MAGIC) {
    throw new DeliveryError("密文魔数不匹配，对象可能已损坏", {
      code: "INVALID_XPH_MAGIC",
    });
  }
  const algo = raw[8];
  if (algo !== 1) {
    throw new DeliveryError(`不支持的加密算法标识 ${algo}`, {
      code: "UNSUPPORTED_CIPHER_ALGO",
    });
  }
  const blockLog2 = raw[9];
  if (blockLog2 < MIN_BLOCK_LOG2 || blockLog2 > MAX_BLOCK_LOG2) {
    throw new DeliveryError(`非法的块大小指数 ${blockLog2}`, {
      code: "INVALID_BLOCK_LOG2",
    });
  }
  const view = new DataView(raw.buffer, raw.byteOffset, HEADER_SIZE);
  const plainSizeBig = view.getBigUint64(28, true);
  if (plainSizeBig > 1n << 62n) {
    throw new DeliveryError("非法的明文长度", {
      code: "INVALID_PLAIN_SIZE",
    });
  }
  const plainSize = Number(plainSizeBig);
  if (!Number.isSafeInteger(plainSize)) {
    throw new DeliveryError("明文长度超出浏览器可安全表示的范围", {
      code: "INVALID_PLAIN_SIZE",
    });
  }
  const noncePrefix = view.getUint32(36, true);
  const blockSize = 2 ** blockLog2;
  const blockCount = plainSize <= 0 ? 0 : Math.ceil(plainSize / blockSize);
  return {
    raw: raw.subarray(0, HEADER_SIZE),
    aad: raw.subarray(0, AAD_SIZE),
    blockLog2,
    blockSize,
    plainSize,
    noncePrefix,
    blockCount,
    cipherSize: HEADER_SIZE + plainSize + blockCount * TAG_SIZE,
  };
}

function assertHeaderMatchesMeta(header, meta) {
  const problems = [];
  if (header.blockLog2 !== meta.chunkLog2) {
    problems.push(`块大小指数 头=${header.blockLog2} 记录=${meta.chunkLog2}`);
  }
  if (header.plainSize !== meta.plainSize) {
    problems.push(`明文长度 头=${header.plainSize} 记录=${meta.plainSize}`);
  }
  if (header.cipherSize !== meta.cipherSize) {
    problems.push(`密文长度 头=${header.cipherSize} 记录=${meta.cipherSize}`);
  }
  if (header.noncePrefix !== meta.noncePrefix) {
    problems.push(`nonce 前缀 头=${header.noncePrefix} 记录=${meta.noncePrefix}`);
  }
  if (problems.length > 0) {
    throw new DeliveryError(`对象与记录不一致，已中止（${problems.join("；")}）`, {
      code: "HEADER_META_MISMATCH",
    });
  }
}

function blockCipherOffset(header, index) {
  return HEADER_SIZE + index * (header.blockSize + TAG_SIZE);
}

function blockPayloadLen(header, index) {
  if (index < 0 || index >= header.blockCount) {
    return 0;
  }
  if (index < header.blockCount - 1) {
    return header.blockSize;
  }
  return header.plainSize - (header.blockCount - 1) * header.blockSize;
}

function blockCipherLen(header, index) {
  return blockPayloadLen(header, index) + TAG_SIZE;
}

async function decryptBlock(key, header, index, cipherBlock) {
  const expected = blockCipherLen(header, index);
  if (cipherBlock.byteLength !== expected) {
    throw new DeliveryError(`第 ${index} 块密文长度应为 ${expected}，实得 ${cipherBlock.byteLength}`, {
      code: "CIPHER_LENGTH_MISMATCH",
    });
  }
  const nonce = new Uint8Array(NONCE_SIZE);
  const view = new DataView(nonce.buffer);
  view.setUint32(0, header.noncePrefix, false);
  view.setBigUint64(4, BigInt(index), false);
  try {
    const plain = await crypto.subtle.decrypt(
      {
        name: "AES-GCM",
        iv: nonce,
        additionalData: header.aad,
        tagLength: TAG_SIZE * 8,
      },
      key,
      cipherBlock,
    );
    return new Uint8Array(plain);
  } catch {
    throw new DeliveryError(`第 ${index} 块解密认证失败（对象与记录不匹配，或内容被篡改）`, {
      code: "DECRYPT_AUTH_FAILED",
    });
  }
}

// ---------------------------------------------------------------- 取密文

/** 按密文偏移区间取字节，同时支持 direct（plan.url）与 proxy（plan.streamUrl || plan.url）。 */
async function fetchCipherRange(plan, start, endInclusive, signal) {
  const cipherUrl = plan?.mode === "proxy" ? (plan?.streamUrl || plan?.url) : plan?.url;
  if (!cipherUrl) {
    throw new DeliveryError("交付计划缺少密文下载地址", { code: "MISSING_DOWNLOAD_URL" });
  }
  let response;
  try {
    response = await fetch(cipherUrl, {
      headers: { Range: `bytes=${start}-${endInclusive}` },
      signal,
    });
  } catch (err) {
    if (isAbortError(err, signal)) throw err;
    throw new DeliveryError("网络连接失败，请检查网络后重试", {
      code: "network_error",
      detail: String(err),
    });
  }
  if (!response.ok && response.status !== 206) {
    // 取密文失败时，对象存储直出网关或站点代理可能返回 JSON/XML 错误体。
    // 这里尽量把错误码与说明带出来，便于诊断签名过期或网络受限问题。
    let detail = "";
    let parsedCode = "";
    try {
      const text = await response.text();
      try {
        const body = JSON.parse(text);
        const code = body?.code ?? body?.error?.code;
        const message = body?.message ?? body?.error?.message ?? body?.error;
        if (code !== undefined) {
          parsedCode = String(code);
        }
        if (code !== undefined || message) {
          detail = [code !== undefined ? `code ${code}` : "", typeof message === "string" ? message : ""]
            .filter(Boolean)
            .join("：");
        }
      } catch {
        if (text) detail = text.slice(0, 200);
      }
    } catch {
      /* 读体失败不影响抛出状态码 */
    }
    throw new DeliveryError(`取密文失败：HTTP ${response.status}${detail ? `（${detail}）` : ""}`, {
      code: parsedCode || `HTTP_${response.status}`,
      status: response.status,
      detail,
      retryAfter: retryAfterOf(response),
    });
  }
  const buffer = await response.arrayBuffer();
  const expected = endInclusive - start + 1;
  if (buffer.byteLength !== expected) {
    throw new DeliveryError(`密文长度不符：期望 ${expected}，实际 ${buffer.byteLength}`, {
      code: "CIPHER_LENGTH_MISMATCH",
    });
  }
  return new Uint8Array(buffer);
}

// ---------------------------------------------------------------- 云下载

async function cloudDownloadRequest(method, path, {
  baseUrl = "",
  apiKey = "",
  headers = {},
  fetchImpl = fetch,
  signal,
  json = undefined,
} = {}) {
  const prefix = String(baseUrl || "").replace(/\/+$/, "");
  const url = `${prefix}${path}`;
  const reqHeaders = { ...headers };
  if (apiKey) {
    reqHeaders.Authorization = `Bearer ${apiKey}`;
  }
  const init = {
    method,
    headers: reqHeaders,
    signal,
  };
  if (json !== undefined) {
    if (!hasHeaderCaseInsensitive(reqHeaders, "Content-Type")) {
      reqHeaders["Content-Type"] = "application/json";
    }
    init.body = JSON.stringify(json);
  }

  let res;
  try {
    res = await fetchImpl(url, init);
  } catch (err) {
    if (isAbortError(err, signal)) throw err;
    throw new DeliveryError("网络连接失败，请检查网络后重试", {
      code: "network_error",
      detail: String(err),
    });
  }

  return parseJsonResponse(res, `云下载请求失败：HTTP ${res.status}`);
}

/** 创建云下载异步任务，返回新建任务对象（data.task）。 */
export async function createCloudDownload(url, options = {}) {
  const {
    parentPath = "/",
    fileName = "",
    conflictAction = "rename",
    ...conn
  } = options;
  const body = {
    url,
    parentPath: parentPath || "/",
    conflictAction: conflictAction || "rename",
  };
  if (fileName) {
    body.fileName = fileName;
  }
  const data = await cloudDownloadRequest("POST", "/api/cloud-download", {
    ...conn,
    json: body,
  });
  return data?.task;
}

/** 查询云下载任务列表，返回 { items, total }。 */
export async function listCloudDownloads(options = {}) {
  const {
    status = "all",
    limit = 50,
    offset = 0,
    ...conn
  } = options;
  const query = new URLSearchParams({
    status: status || "all",
    limit: String(limit),
    offset: String(offset),
  });
  const data = await cloudDownloadRequest("GET", `/api/cloud-download?${query.toString()}`, conn);
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    total: Number(data?.total ?? 0),
  };
}

/** 获取单条云下载任务详情（data.task）。 */
export async function getCloudDownload(taskId, options = {}) {
  const data = await cloudDownloadRequest(
    "GET",
    `/api/cloud-download/${encodeURIComponent(taskId)}`,
    options,
  );
  return data?.task;
}

/** 取消进行中或排队中的云下载任务（data.task）。 */
export async function cancelCloudDownload(taskId, options = {}) {
  const data = await cloudDownloadRequest(
    "POST",
    `/api/cloud-download/${encodeURIComponent(taskId)}/cancel`,
    options,
  );
  return data?.task;
}

/** 重试失败或已取消的云下载任务（data.task）。 */
export async function retryCloudDownload(taskId, options = {}) {
  const data = await cloudDownloadRequest(
    "POST",
    `/api/cloud-download/${encodeURIComponent(taskId)}/retry`,
    options,
  );
  return data?.task;
}

/** 删除云下载任务记录（不影响已保存的文件），返回响应 data（通常为 { ok: true }）。 */
export async function deleteCloudDownload(taskId, options = {}) {
  return cloudDownloadRequest(
    "DELETE",
    `/api/cloud-download/${encodeURIComponent(taskId)}`,
    options,
  );
}

/**
 * 轮询云下载任务直到进入终态（done / failed / canceled）并返回任务对象。
 * failed / canceled 不视为异常，由调用方检查 task.state 与 task.errorCode / task.error；
 * 仅超时（code="timeout"）、signal 取消或 HTTP/网络请求失败时抛出异常。
 */
export async function waitCloudDownload(
  taskId,
  { pollMs = 1000, timeoutMs = 30 * 60 * 1000, signal, ...options } = {},
) {
  const interval = Number.isFinite(pollMs) && pollMs > 0 ? pollMs : 1000;
  const limit = Number.isFinite(timeoutMs) && timeoutMs > 0 ? timeoutMs : 30 * 60 * 1000;
  const deadline = Date.now() + limit;
  for (;;) {
    if (signal?.aborted) {
      throw abortError(signal);
    }
    const task = await getCloudDownload(taskId, { ...options, signal });
    if (task && (task.state === "done" || task.state === "failed" || task.state === "canceled")) {
      return task;
    }
    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      throw new DeliveryError("等待云下载超时", {
        code: "timeout",
        detail: String(taskId),
      });
    }
    await sleep(Math.min(interval, remaining), signal);
  }
}

// ---------------------------------------------------------------- 工具

function triggerAnchorDownload(url, fileName) {
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = fileName || "download.bin";
  anchor.rel = "noopener";
  anchor.style.display = "none";
  if (typeof document.body.appendChild === "function") {
    document.body.appendChild(anchor);
  } else if (typeof document.body.append === "function") {
    document.body.append(anchor);
  }
  anchor.click();
  if (typeof anchor.remove === "function") {
    anchor.remove();
  } else if (typeof document.body.removeChild === "function") {
    document.body.removeChild(anchor);
  }
}

function hasHeaderCaseInsensitive(headers, name) {
  const lower = name.toLowerCase();
  for (const key of Object.keys(headers)) {
    if (key.toLowerCase() === lower) return true;
  }
  return false;
}

function retryAfterOf(res) {
  const raw = res?.headers?.get?.("Retry-After");
  if (!raw) return undefined;
  const trimmed = String(raw).trim();
  if (!trimmed) return undefined;
  if (/^\d+$/.test(trimmed)) {
    const seconds = Number.parseInt(trimmed, 10);
    return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined;
  }
  const parsedDate = Date.parse(trimmed);
  if (Number.isFinite(parsedDate)) {
    const diff = Math.ceil((parsedDate - Date.now()) / 1000);
    return diff > 0 ? diff : undefined;
  }
  return undefined;
}

function buildDeliveryError(res, parsed, rawText, fallback) {
  const status = Number(res?.status || 0);
  const retryAfter = retryAfterOf(res);
  let code = "";
  let message = fallback;
  let detail = "";

  if (parsed && typeof parsed === "object") {
    if (typeof parsed.error === "string" && parsed.error) {
      message = parsed.error;
      if (parsed.code !== undefined && parsed.code !== null) {
        code = String(parsed.code);
      }
      if (typeof parsed.detail === "string") {
        detail = parsed.detail;
      }
    } else if (parsed.error && typeof parsed.error === "object") {
      if (parsed.error.code !== undefined && parsed.error.code !== null) {
        code = String(parsed.error.code);
      }
      if (typeof parsed.error.message === "string" && parsed.error.message) {
        message = parsed.error.message;
      }
      if (typeof parsed.error.detail === "string") {
        detail = parsed.error.detail;
      }
    } else {
      if (parsed.code !== undefined && parsed.code !== null) {
        code = String(parsed.code);
      }
      if (typeof parsed.message === "string" && parsed.message) {
        message = parsed.message;
      }
      if (typeof parsed.detail === "string") {
        detail = parsed.detail;
      }
    }
  }

  if (!detail && rawText && (!parsed || typeof parsed !== "object" || !parsed.error)) {
    detail = rawText.slice(0, 300);
  }
  if (!code && status > 0) {
    code = `HTTP_${status}`;
  }
  return new DeliveryError(message, { code, status, detail, retryAfter });
}

async function parseJsonResponse(res, fallback) {
  const text = await res.text();
  let parsed = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = null;
    }
  }
  if (!res.ok || parsed?.ok === false) {
    throw buildDeliveryError(res, parsed, text, fallback);
  }
  if (parsed && typeof parsed === "object" && parsed.ok === true && "data" in parsed) {
    return parsed.data;
  }
  return parsed ?? {};
}

function isAbortError(err, signal) {
  return Boolean(signal?.aborted || err?.name === "AbortError");
}

function abortError(signal) {
  if (signal?.reason !== undefined) {
    return signal.reason;
  }
  return new DOMException("已取消", "AbortError");
}

function sleep(ms, signal) {
  if (signal?.aborted) {
    return Promise.reject(abortError(signal));
  }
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

function base64ToBytes(base64) {
  const binary = atob(base64.trim());
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    out[i] = binary.charCodeAt(i);
  }
  return out;
}

function bytesToBase64(bytes) {
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.byteLength; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

function latin1(bytes) {
  let out = "";
  for (let i = 0; i < bytes.byteLength; i++) {
    out += String.fromCharCode(bytes[i]);
  }
  return out;
}

// 增量 SHA-256：按块流式解密时边解密边更新摘要，避免重复扫描整份明文缓冲区。
const K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

class Sha256 {
  constructor() {
    this.state = new Uint32Array([
      0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
      0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
    ]);
    this.buffer = new Uint8Array(64);
    this.bufferLen = 0;
    this.totalLen = 0;
    this.w = new Uint32Array(64);
    this.finished = false;
  }

  update(data) {
    this.totalLen += data.byteLength;
    let offset = 0;
    if (this.bufferLen > 0) {
      const take = Math.min(64 - this.bufferLen, data.byteLength);
      this.buffer.set(data.subarray(0, take), this.bufferLen);
      this.bufferLen += take;
      offset = take;
      if (this.bufferLen === 64) {
        this.compress(this.buffer, 0);
        this.bufferLen = 0;
      }
    }
    while (data.byteLength - offset >= 64) {
      this.compress(data, offset);
      offset += 64;
    }
    if (offset < data.byteLength) {
      this.buffer.set(data.subarray(offset), 0);
      this.bufferLen = data.byteLength - offset;
    }
    return this;
  }

  hex() {
    if (!this.finished) {
      this.finish();
    }
    let out = "";
    for (let i = 0; i < 8; i++) {
      out += this.state[i].toString(16).padStart(8, "0");
    }
    return out;
  }

  finish() {
    const bitsHigh = Math.floor(this.totalLen / 0x20000000);
    const bitsLow = (this.totalLen * 8) >>> 0;
    const padTotal = this.bufferLen < 56 ? 64 - this.bufferLen : 128 - this.bufferLen;
    const pad = new Uint8Array(padTotal);
    pad[0] = 0x80;
    const tail = padTotal - 8;
    pad[tail] = (bitsHigh >>> 24) & 0xff;
    pad[tail + 1] = (bitsHigh >>> 16) & 0xff;
    pad[tail + 2] = (bitsHigh >>> 8) & 0xff;
    pad[tail + 3] = bitsHigh & 0xff;
    pad[tail + 4] = (bitsLow >>> 24) & 0xff;
    pad[tail + 5] = (bitsLow >>> 16) & 0xff;
    pad[tail + 6] = (bitsLow >>> 8) & 0xff;
    pad[tail + 7] = bitsLow & 0xff;

    if (this.bufferLen === 0) {
      this.compress(pad, 0);
    } else {
      const need = 64 - this.bufferLen;
      const block = new Uint8Array(64);
      block.set(this.buffer.subarray(0, this.bufferLen), 0);
      block.set(pad.subarray(0, need), this.bufferLen);
      this.compress(block, 0);
      if (padTotal > need) {
        this.compress(pad, need);
      }
    }
    this.finished = true;
  }

  compress(chunk, offset) {
    const w = this.w;
    for (let i = 0; i < 16; i++) {
      const j = offset + i * 4;
      w[i] = ((chunk[j] << 24) | (chunk[j + 1] << 16) | (chunk[j + 2] << 8) | chunk[j + 3]) >>> 0;
    }
    for (let i = 16; i < 64; i++) {
      const a = w[i - 15];
      const b = w[i - 2];
      const s0 = ((a >>> 7) | (a << 25)) ^ ((a >>> 18) | (a << 14)) ^ (a >>> 3);
      const s1 = ((b >>> 17) | (b << 15)) ^ ((b >>> 19) | (b << 13)) ^ (b >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let [a, b, c, d, e, f, g, h] = this.state;
    for (let i = 0; i < 64; i++) {
      const s1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
      const ch = (e & f) ^ (~e & g);
      const t1 = (h + s1 + ch + K[i] + w[i]) >>> 0;
      const s0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const t2 = (s0 + maj) >>> 0;
      h = g;
      g = f;
      f = e;
      e = (d + t1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (t1 + t2) >>> 0;
    }
    this.state[0] = (this.state[0] + a) >>> 0;
    this.state[1] = (this.state[1] + b) >>> 0;
    this.state[2] = (this.state[2] + c) >>> 0;
    this.state[3] = (this.state[3] + d) >>> 0;
    this.state[4] = (this.state[4] + e) >>> 0;
    this.state[5] = (this.state[5] + f) >>> 0;
    this.state[6] = (this.state[6] + g) >>> 0;
    this.state[7] = (this.state[7] + h) >>> 0;
  }
}
