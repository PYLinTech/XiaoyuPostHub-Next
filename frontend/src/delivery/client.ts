import { api } from '@/api/client'
import type { DeliveryPlan } from '@/api/types'
import { getClientPublicKey, hasWebCrypto, unwrapDEK } from '@/crypto/clientkey'
import { decryptAll, fetchAndDecryptStream } from '@/crypto/xph'
import { toArrayBuffer } from '@/lib/binary'
import { formatBytes } from '@/lib/format'
import { registerSwStream, unregisterSwStream, waitForSwController } from './sw'

const MAX_INMEM_PREVIEW_BYTES = 300 * 1024 * 1024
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

async function fetchCipherBytes(url: string, signal?: AbortSignal): Promise<Uint8Array> {
  const sameOrigin = isSameOriginUrl(url)
  const resp = await fetch(url, {
    mode: sameOrigin ? 'same-origin' : 'cors',
    credentials: sameOrigin ? 'include' : 'omit',
    signal,
  })
  if (!resp.ok) {
    throw new Error(`拉取密文失败（HTTP ${resp.status}）`)
  }
  return new Uint8Array(await resp.arrayBuffer())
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
  const maxBytes = options.maxBytes ?? MAX_INMEM_PREVIEW_BYTES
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

  const sourceUrl = plan.mode === 'direct' ? plan.url : plan.streamUrl
  const keyEnvelope = plan.encryption?.keyEnvelope
  if (!sourceUrl || !keyEnvelope) {
    throw new Error('交付计划缺少密文地址或密钥信封')
  }

  const dek = await unwrapDEK(keyEnvelope)
  const buf = await fetchAndDecryptStream(sourceUrl, dek, {
    maxBytes,
    signal: options.signal,
    sameOrigin: isSameOriginUrl(sourceUrl),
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

  const sourceUrl = plan.mode === 'direct' ? plan.url : plan.streamUrl
  const keyEnvelope = plan.encryption?.keyEnvelope
  if (!sourceUrl || !keyEnvelope) {
    throw new Error('交付计划缺少密文地址或密钥信封')
  }

  const dek = await unwrapDEK(keyEnvelope)
  const name = plan.fileName || fallbackName
  const id = makeStreamId()
  const settleUrl = plan.settleUrl || '/api/fs/settle'

  const registered = await registerSwStream({
    id,
    url: sourceUrl,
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

  if (plan.plainSize > MAX_INMEM_PREVIEW_BYTES) {
    throw new Error('当前浏览器不支持流式解密大文件预览，请直接下载')
  }

  const cipher = await fetchCipherBytes(sourceUrl, opts.signal)
  const plain = await decryptAll(cipher, dek, opts.signal)
  const blobUrl = URL.createObjectURL(new Blob([toArrayBuffer(plain)], { type: mime }))
  settleDeliveryPlan(plan, opts.clearSessionOn401 ?? false)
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

export async function downloadWithPlan(
  plan: DeliveryPlan,
  fallbackName = 'download',
  clearSessionOn401 = false,
): Promise<void> {
  const name = plan.fileName || fallbackName
  if (plan.mode === 'proxy_decrypt') {
    const url = plan.streamUrl || plan.url
    if (!url) {
      throw new Error('服务端未返回下载地址')
    }
    triggerAnchorDownload(url, name)
    return
  }

  const sourceUrl = plan.mode === 'direct' ? plan.url : plan.streamUrl
  const keyEnvelope = plan.encryption?.keyEnvelope
  if (!sourceUrl || !keyEnvelope) {
    throw new Error('交付计划缺少下载链接或密钥信封')
  }

  const dek = await unwrapDEK(keyEnvelope)
  const mime = plan.mimeType || 'application/octet-stream'
  const id = makeStreamId()
  const settleUrl = plan.settleUrl || '/api/fs/settle'

  const registered = await registerSwStream({
    id,
    url: sourceUrl,
    rawKey: dek,
    sizePlain: plan.plainSize,
    sizeWire: plan.encryption?.cipherSize ?? plan.plainSize,
    mimeType: mime,
    fileName: name,
    disposition: 'attachment',
    expiresAt: plan.expiresAt,
    ticketId: plan.ticketId,
    settleUrl,
  })

  if (registered) {
    triggerAnchorDownload(`/__xph_stream/${encodeURIComponent(id)}`, name)
    return
  }

  if (plan.plainSize > MAX_INMEM_PREVIEW_BYTES) {
    throw new Error('当前浏览器未能启用流式下载，大文件请刷新页面后重试')
  }

  const cipher = await fetchCipherBytes(sourceUrl)
  const plain = await decryptAll(cipher, dek)
  downloadBlob(new Blob([toArrayBuffer(plain)], { type: mime }), name)
  settleDeliveryPlan(plan, clearSessionOn401)
}

export async function resolveInlineImageUrl(
  plan: DeliveryPlan,
  clearSessionOn401 = false,
): Promise<string> {
  if (plan.plainSize > MAX_INLINE_IMAGE_BYTES) {
    return ''
  }
  if (plan.mode === 'proxy_decrypt') {
    const url = plan.streamUrl || plan.url || ''
    if (!url) {
      return ''
    }
    const buf = await fetchPlainBuffer(url, plan.plainSize, MAX_INLINE_IMAGE_BYTES)
    return blobToDataUrl(
      new Blob([buf], { type: plan.mimeType || 'image/png' }),
    )
  }

  const sourceUrl = plan.mode === 'direct' ? plan.url : plan.streamUrl
  const keyEnvelope = plan.encryption?.keyEnvelope
  if (!sourceUrl || !keyEnvelope) {
    return ''
  }

  const dek = await unwrapDEK(keyEnvelope)
  const cipher = await fetchCipherBytes(sourceUrl)
  const plain = await decryptAll(cipher, dek)
  const dataUrl = await blobToDataUrl(
    new Blob([toArrayBuffer(plain)], { type: plan.mimeType || 'image/png' }),
  )
  settleDeliveryPlan(plan, clearSessionOn401)
  return dataUrl
}
