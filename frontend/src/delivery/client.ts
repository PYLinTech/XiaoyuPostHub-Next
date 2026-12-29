import { api } from '@/api/client'
import type { DeliveryPlan } from '@/api/types'
import { getClientPublicKey, hasWebCrypto, unwrapDEK } from '@/crypto/clientkey'
import { decryptXphStream, fetchAndDecryptStream } from '@/crypto/xph'
import { describeError } from '@/lib/async'
import { toArrayBufferBytes } from '@/lib/binary'
import { resolvePlanLocalDecryptLimit } from '@/lib/deliveryLimits'
import { formatBytes } from '@/lib/format'
import { startDownload } from '@/stores/downloads'
import { registerSwStream, unregisterSwStream, waitForSwController } from './sw'

const MAX_INLINE_IMAGE_BYTES = 4 * 1024 * 1024
const BLOB_REVOKE_DELAY_MS = 60 * 1000

export interface DeliveryRequestParams {
  clientPublicKey?: string
  preferMode?: 'proxy_decrypt'
}

export interface ResolvedPreviewStream {
  url: string
  mimeType: string
  mode: DeliveryPlan['mode']
  release: () => void
}

function makeStreamId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `xph-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

function isSameOriginUrl(url: string): boolean {
  try {
    return new URL(url, window.location.href).origin === window.location.origin
  } catch {
    return false
  }
}

export function triggerAnchorDownload(url: string, fileName: string): void {
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = fileName
  anchor.rel = 'noopener'
  anchor.style.display = 'none'
  document.body.appendChild(anchor)
  anchor.click()
  document.body.removeChild(anchor)
}

export function downloadBlob(blob: Blob, fileName: string): void {
  const blobUrl = URL.createObjectURL(blob)
  triggerAnchorDownload(blobUrl, fileName)
  window.setTimeout(() => {
    URL.revokeObjectURL(blobUrl)
  }, BLOB_REVOKE_DELAY_MS)
}

function cipherSourceOf(plan: DeliveryPlan): { sourceUrl: string; keyEnvelope: string } | null {
  const sourceUrl = plan.mode === 'direct' ? plan.url : plan.streamUrl
  const keyEnvelope = plan.encryption?.keyEnvelope
  if (!sourceUrl || !keyEnvelope) return null
  return { sourceUrl, keyEnvelope }
}

function blobToDataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '')
    reader.onerror = () => reject(reader.error ?? new Error('读取图片数据失败'))
    reader.readAsDataURL(blob)
  })
}

export async function buildDeliveryParams(
  options: { requireStream?: boolean; forceProxyDecrypt?: boolean } = {},
): Promise<DeliveryRequestParams> {
  if (options.forceProxyDecrypt || !hasWebCrypto()) {
    return { preferMode: 'proxy_decrypt' }
  }
  if (options.requireStream) {
    const controlled = await waitForSwController()
    if (!controlled) {
      return { preferMode: 'proxy_decrypt' }
    }
  }
  const clientPublicKey = await getClientPublicKey()
  if (!clientPublicKey) {
    return { preferMode: 'proxy_decrypt' }
  }
  return { clientPublicKey }
}

function settleDeliveryPlan(plan: DeliveryPlan, clearSessionOn401 = false): void {
  if (plan.mode === 'proxy_decrypt' || !plan.ticketId) return
  void api
    .post(
      plan.settleUrl || '/api/fs/settle',
      { ticketId: plan.ticketId, bytes: plan.plainSize },
      clearSessionOn401,
    )
    .catch(() => {})
}

async function fetchPlainBuffer(
  url: string,
  expectedSize: number,
  maxBytes: number,
  signal?: AbortSignal,
): Promise<ArrayBuffer> {
  const sameOrigin = isSameOriginUrl(url)
  const resp = await fetch(url, {
    mode: sameOrigin ? 'same-origin' : 'cors',
    credentials: sameOrigin ? 'include' : 'omit',
    signal,
  })
  if (!resp.ok) {
    throw new Error(`读取文件内容失败（HTTP ${resp.status}）`)
  }
  const limitText = `文件体积超过在线预览上限（${formatBytes(maxBytes)}），请下载后查看`
  if (!resp.body) {
    const buf = await resp.arrayBuffer()
    if (buf.byteLength > maxBytes) {
      throw new Error(limitText)
    }
    return buf
  }

  const headerLen = Number(resp.headers.get('Content-Length') || '')
  const knownLen =
    Number.isFinite(headerLen) && headerLen > 0
      ? headerLen
      : expectedSize > 0
        ? expectedSize
        : 0
  if (knownLen > maxBytes) {
    void resp.body.cancel().catch(() => {})
    throw new Error(limitText)
  }

  const reader = resp.body.getReader()
  let prealloc: Uint8Array | null = knownLen > 0 ? new Uint8Array(knownLen) : null
  const extraChunks: Uint8Array[] = []
  let written = 0
  let total = 0

  try {
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      if (!value || value.byteLength === 0) continue
      total += value.byteLength
      if (total > maxBytes) {
        void reader.cancel().catch(() => {})
        throw new Error(limitText)
      }
      if (prealloc && written + value.byteLength <= prealloc.byteLength) {
        prealloc.set(value, written)
        written += value.byteLength
      } else {
        if (prealloc) {
          if (written > 0) extraChunks.push(prealloc.subarray(0, written))
          prealloc = null
        }
        extraChunks.push(value)
      }
    }
  } finally {
    reader.releaseLock()
  }

  if (prealloc) {
    if (written === prealloc.byteLength) {
      return prealloc.buffer as ArrayBuffer
    }
    return prealloc.slice(0, written).buffer
  }

  const merged = new Uint8Array(total)
  let offset = 0
  for (const chunk of extraChunks) {
    merged.set(chunk, offset)
    offset += chunk.byteLength
  }
  return merged.buffer
}

export async function resolvePreviewBuffer(
  plan: DeliveryPlan,
  options: { maxBytes?: number; signal?: AbortSignal; clearSessionOn401?: boolean } = {},
): Promise<ArrayBuffer> {
  const maxBytes = options.maxBytes ?? resolvePlanLocalDecryptLimit(plan)
  if (plan.plainSize > maxBytes) {
    throw new Error(`文件体积超过在线预览上限（${formatBytes(maxBytes)}），请下载后查看`)
  }

  if (plan.mode === 'proxy_decrypt') {
    const url = plan.streamUrl || plan.url || ''
    if (!url) {
      throw new Error('服务端未返回可用预览地址')
    }
    return fetchPlainBuffer(url, plan.plainSize, maxBytes, options.signal)
  }

  const src = cipherSourceOf(plan)
  if (!src) {
    throw new Error('交付计划缺少密文地址或密钥信封')
  }

  const dek = await unwrapDEK(src.keyEnvelope)
  const buf = await fetchAndDecryptStream(src.sourceUrl, dek, {
    maxBytes,
    signal: options.signal,
    sameOrigin: isSameOriginUrl(src.sourceUrl),
  })
  settleDeliveryPlan(plan, options.clearSessionOn401 ?? false)
  return buf
}

export async function resolvePreviewStream(
  plan: DeliveryPlan,
  fallbackName = 'file',
  opts: { signal?: AbortSignal; clearSessionOn401?: boolean } = {},
): Promise<ResolvedPreviewStream> {
  const mime = plan.mimeType || 'application/octet-stream'
  if (plan.mode === 'proxy_decrypt') {
    const url = plan.streamUrl || plan.url || ''
    if (!url) {
      throw new Error('服务端未返回可用预览地址')
    }
    return { url, mimeType: mime, mode: plan.mode, release: () => {} }
  }

  const src = cipherSourceOf(plan)
  if (!src) {
    throw new Error('交付计划缺少密文地址或密钥信封')
  }

  const dek = await unwrapDEK(src.keyEnvelope)
  const name = plan.fileName || fallbackName
  const id = makeStreamId()
  const settleUrl = plan.settleUrl || '/api/fs/settle'

  const registered = await registerSwStream({
    id,
    url: src.sourceUrl,
    rawKey: dek,
    sizePlain: plan.plainSize,
    sizeWire: plan.encryption?.cipherSize ?? plan.plainSize,
    mimeType: mime,
    fileName: name,
    disposition: 'inline',
    expiresAt: plan.expiresAt,
    ticketId: plan.ticketId,
    settleUrl,
  })

  if (registered) {
    let released = false
    return {
      url: `/__xph_stream/${encodeURIComponent(id)}`,
      mimeType: mime,
      mode: plan.mode,
      release: () => {
        if (released) return
        released = true
        void unregisterSwStream(id)
      },
    }
  }

  const localDecryptLimit = resolvePlanLocalDecryptLimit(plan)
  if (plan.plainSize > localDecryptLimit) {
    throw new Error('当前浏览器不支持流式解密大文件预览，请直接下载')
  }

  const buf = await resolvePreviewBuffer(plan, {
    maxBytes: localDecryptLimit,
    signal: opts.signal,
    clearSessionOn401: opts.clearSessionOn401,
  })
  const blobUrl = URL.createObjectURL(new Blob([buf], { type: mime }))
  let released = false
  return {
    url: blobUrl,
    mimeType: mime,
    mode: plan.mode,
    release: () => {
      if (released) return
      released = true
      URL.revokeObjectURL(blobUrl)
    },
  }
}

export interface DownloadDeliveryOptions {
  fileName: string
  /** 在交付计划返回前用于展示文件大小。 */
  plainSize?: number
  clearSessionOn401?: boolean
  requestPlan: (params: DeliveryRequestParams) => Promise<DeliveryPlan>
}

function triggerPlainPlanDownload(plan: DeliveryPlan, fallbackName: string): void {
  const url = plan.streamUrl || plan.url
  if (!url) {
    throw new Error('服务端未返回下载地址')
  }
  triggerAnchorDownload(url, plan.fileName || fallbackName)
}

// 本地解密上限由服务端 delivery.local_decrypt_max_bytes 配置与交付计划 localDecryptMaxBytes 决定：
// 未超限时本地解密 Blob 原生下载；超限或无 WebCrypto 时走 proxy_decrypt 服务端明文流原生下载。
export async function downloadDelivery(options: DownloadDeliveryOptions): Promise<boolean> {
  const { item, signal, finish } = startDownload(options.fileName || 'download', options.plainSize)
  try {
    const params = await buildDeliveryParams()
    signal.throwIfAborted()
    let plan = await options.requestPlan(params)
    signal.throwIfAborted()
    if (plan.mode !== 'proxy_decrypt' && plan.plainSize > resolvePlanLocalDecryptLimit(plan)) {
      plan = await options.requestPlan({ preferMode: 'proxy_decrypt' })
      signal.throwIfAborted()
      if (plan.mode !== 'proxy_decrypt') {
        throw new Error('服务端未返回可用的明文下载计划')
      }
    }

    item.fileName = plan.fileName || item.fileName
    item.size = plan.plainSize
    if (plan.mode === 'proxy_decrypt') {
      triggerPlainPlanDownload(plan, item.fileName)
      item.status = 'browser'
      return true
    }

    const src = cipherSourceOf(plan)
    if (!src) {
      throw new Error('交付计划缺少下载链接或密钥信封')
    }

    const dek = await unwrapDEK(src.keyEnvelope)
    const chunks: BlobPart[] = []
    item.status = 'running'
    await decryptXphStream(
      src.sourceUrl,
      dek,
      {
        expectedPlainSize: plan.plainSize,
        expectedCipherSize: plan.encryption?.cipherSize,
        sameOrigin: isSameOriginUrl(src.sourceUrl),
        signal,
        onReceive: (bytes) => { item.received = bytes },
      },
      {
        async write(chunk) {
          chunks.push(toArrayBufferBytes(chunk))
        },
      },
    )
    signal.throwIfAborted()
    downloadBlob(new Blob(chunks, { type: plan.mimeType || 'application/octet-stream' }), item.fileName)
    item.status = 'done'
    settleDeliveryPlan(plan, options.clearSessionOn401 ?? false)
    return true
  } catch (err) {
    if (signal.aborted) {
      item.status = 'canceled'
      return false
    }
    item.status = 'error'
    item.errorMessage = describeError(err)
    throw err
  } finally {
    finish()
  }
}

export async function resolveInlineImageUrl(
  plan: DeliveryPlan,
  clearSessionOn401 = false,
): Promise<string> {
  if (plan.plainSize > MAX_INLINE_IMAGE_BYTES) {
    return ''
  }
  if (plan.mode === 'proxy_decrypt') {
    if (!(plan.streamUrl || plan.url)) {
      return ''
    }
  } else if (!cipherSourceOf(plan)) {
    return ''
  }

  const buf = await resolvePreviewBuffer(plan, {
    maxBytes: MAX_INLINE_IMAGE_BYTES,
    clearSessionOn401,
  })
  return blobToDataUrl(new Blob([buf], { type: plan.mimeType || 'image/png' }))
}
