import { createStreamReader } from '@/lib/binary'
import {
  HEADER_SIZE,
  TAG_SIZE,
  blockCipherOffset,
  decryptBlock,
  importAesGcmKey,
  parseHeader,
  payloadLen,
  type XphHeader,
} from '@/crypto/xph'

const MAX_BATCH_BYTES = 4 * 1024 * 1024
const MAX_CACHED_BLOCKS = 8
const DEFAULT_TTL_MS = 15 * 60 * 1000

interface SwExtendableEvent extends Event {
  waitUntil(promise: Promise<unknown>): void
}

interface SwFetchEvent extends Event {
  readonly request: Request
  respondWith(response: Response | Promise<Response>): void
}

interface SwMessageEvent extends Event {
  readonly data: unknown
  readonly ports: readonly MessagePort[]
}

interface SwGlobalScope {
  readonly location: Location
  readonly clients: { claim(): Promise<void> }
  skipWaiting(): Promise<void>
  addEventListener(type: 'install' | 'activate', listener: (event: SwExtendableEvent) => void): void
  addEventListener(type: 'fetch', listener: (event: SwFetchEvent) => void): void
  addEventListener(type: 'message', listener: (event: SwMessageEvent) => void): void
}

interface RegisterStreamMsg {
  type: 'REGISTER_STREAM'
  id: string
  url: string
  rawKey: number[] | Uint8Array
  sizePlain?: number
  sizeWire?: number
  mimeType?: string
  fileName?: string
  disposition?: 'inline' | 'attachment'
  expiresAt?: number
  ticketId?: string
  settleUrl?: string
}

interface UnregisterStreamMsg {
  type: 'UNREGISTER_STREAM'
  id: string
}

interface SwStreamEntry {
  id: string
  url: string
  rawKey: Uint8Array
  cryptoKey: CryptoKey | null
  sizePlain: number
  sizeWire: number
  mimeType: string
  fileName: string
  disposition: 'inline' | 'attachment'
  expiresAt: number
  ticketId: string
  settleUrl: string
  settled: boolean
  activeReads: number
  bytesRead: number
  hdr: XphHeader | null
  blockCache: Map<number, Uint8Array>
}

const sw = self as unknown as SwGlobalScope
const streams = new Map<string, SwStreamEntry>()

function cacheBlock(st: SwStreamEntry, blockIndex: number, plain: Uint8Array): void {
  if (st.blockCache.has(blockIndex)) {
    st.blockCache.delete(blockIndex)
  }
  st.blockCache.set(blockIndex, plain)
  while (st.blockCache.size > MAX_CACHED_BLOCKS) {
    const oldest = st.blockCache.keys().next().value
    if (oldest === undefined) break
    st.blockCache.delete(oldest)
  }
}

function normalizeExpiresAt(raw?: number): number {
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw <= 0) {
    return Date.now() + DEFAULT_TTL_MS
  }
  return raw < 1e12 ? raw * 1000 : raw
}

function reportSettle(st: SwStreamEntry, bytes: number): void {
  if (st.settled || !st.ticketId || !st.settleUrl) return
  st.settled = true
  const sameOrigin = isSameOriginUrl(st.settleUrl)
  void fetch(st.settleUrl, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ticketId: st.ticketId, bytes: Math.max(0, Math.trunc(bytes)) }),
    mode: sameOrigin ? 'same-origin' : 'cors',
    credentials: sameOrigin ? 'include' : 'omit',
    keepalive: true,
  }).catch(() => {})
}

function pruneExpiredStreams(now = Date.now()): void {
  for (const [id, st] of streams) {
    if (st.activeReads <= 0 && now > st.expiresAt) {
      if (st.bytesRead > 0) {
        reportSettle(st, st.bytesRead)
      }
      st.blockCache.clear()
      streams.delete(id)
    }
  }
}

sw.addEventListener('install', () => {
  void sw.skipWaiting()
})

sw.addEventListener('activate', (event) => {
  event.waitUntil(sw.clients.claim())
})

sw.addEventListener('message', (event) => {
  pruneExpiredStreams()
  const data = event.data as Partial<RegisterStreamMsg | UnregisterStreamMsg> | null
  if (!data || !data.type) return

  if (data.type === 'REGISTER_STREAM' && data.id && data.url && data.rawKey) {
    const rawKey = data.rawKey instanceof Uint8Array ? data.rawKey : new Uint8Array(data.rawKey)
    streams.set(data.id, {
      id: data.id,
      url: data.url,
      rawKey,
      cryptoKey: null,
      sizePlain: typeof data.sizePlain === 'number' ? data.sizePlain : -1,
      sizeWire: typeof data.sizeWire === 'number' ? data.sizeWire : -1,
      mimeType: data.mimeType || 'application/octet-stream',
      fileName: data.fileName || '',
      disposition: data.disposition === 'attachment' ? 'attachment' : 'inline',
      expiresAt: normalizeExpiresAt(data.expiresAt),
      ticketId: data.ticketId || '',
      settleUrl: data.settleUrl || '',
      settled: false,
      activeReads: 0,
      bytesRead: 0,
      hdr: null,
      blockCache: new Map(),
    })
    event.ports?.[0]?.postMessage({ ok: true })
  } else if (data.type === 'UNREGISTER_STREAM' && data.id) {
    const st = streams.get(data.id)
    if (!st) return
    if (st.activeReads > 0) {
      // 仍有读取流未结束时仅标记过期，待流完成后再结算并清理。
      st.expiresAt = 0
      return
    }
    if (st.bytesRead > 0) {
      reportSettle(st, st.bytesRead)
    }
    st.blockCache.clear()
    streams.delete(data.id)
  }
})

function isSameOriginUrl(rawUrl: string): boolean {
  try {
    return new URL(rawUrl, sw.location.href).origin === sw.location.origin
  } catch {
    return false
  }
}

function encodeDisposition(disposition: 'inline' | 'attachment', fileName: string): string {
  const type = disposition === 'attachment' ? 'attachment' : 'inline'
  const name = String(fileName || 'file').replace(/[\r\n]/g, '_')
  const ascii = name.replace(/[^\x20-\x7E]/g, '_').replace(/["\\]/g, '_') || 'file'
  const encoded = encodeURIComponent(name).replace(
    /['()*!]/g,
    (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`,
  )
  return `${type}; filename="${ascii}"; filename*=UTF-8''${encoded}`
}

const ACTIVE_WEB_MIME_TYPES = new Set([
  'text/html',
  'application/xhtml+xml',
  'image/svg+xml',
  'text/javascript',
  'application/javascript',
  'application/ecmascript',
])

function isActiveWebMimeType(mimeType: string): boolean {
  const base = mimeType.split(';', 1)[0].trim().toLowerCase()
  return ACTIVE_WEB_MIME_TYPES.has(base)
}

function buildCommonHeaders(st: SwStreamEntry): Record<string, string> {
  const headers: Record<string, string> = {
    'Content-Type': st.mimeType,
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'private, no-store',
    'X-Content-Type-Options': 'nosniff',
  }
  if (isActiveWebMimeType(st.mimeType)) {
    headers['Content-Security-Policy'] = "default-src 'none'; sandbox"
  }
  if (st.fileName) {
    const disp =
      st.disposition === 'inline' && !isActiveWebMimeType(st.mimeType) ? 'inline' : 'attachment'
    headers['Content-Disposition'] = encodeDisposition(disp, st.fileName)
  }
  return headers
}

async function fetchCipher(url: string, range?: { start: number; end: number }, signal?: AbortSignal): Promise<Response> {
  const sameOrigin = isSameOriginUrl(url)
  const headers: Record<string, string> = {}
  if (range) {
    headers.Range = `bytes=${range.start}-${range.end}`
  }
  const res = await fetch(url, {
    headers: range ? headers : undefined,
    mode: sameOrigin ? 'same-origin' : 'cors',
    credentials: sameOrigin ? 'include' : 'omit',
    signal,
  })
  if (!res.ok && res.status !== 206) {
    throw new Error(`cipher fetch ${res.status}`)
  }
  return res
}

async function fetchCipherRange(url: string, start: number, end: number, signal?: AbortSignal): Promise<Uint8Array> {
  const res = await fetchCipher(url, { start, end }, signal)
  const bytes = new Uint8Array(await res.arrayBuffer())
  const expected = end - start + 1
  if (res.status === 200 && bytes.byteLength >= end + 1) {
    return bytes.subarray(start, end + 1)
  }
  if (bytes.byteLength !== expected) {
    throw new Error(`cipher range length ${bytes.byteLength}, expected ${expected}`)
  }
  return bytes
}

async function ensureCryptoKey(st: SwStreamEntry): Promise<CryptoKey> {
  if (!st.cryptoKey) {
    st.cryptoKey = await importAesGcmKey(st.rawKey, ['decrypt'])
  }
  return st.cryptoKey
}

async function ensureHeader(st: SwStreamEntry, signal?: AbortSignal): Promise<XphHeader> {
  await ensureCryptoKey(st)
  if (!st.hdr) {
    const hdrBuf = await fetchCipherRange(st.url, 0, HEADER_SIZE - 1, signal)
    const hdr = parseHeader(hdrBuf)
    if (st.sizePlain >= 0 && hdr.plainSize !== st.sizePlain) {
      throw new Error(`plainSize mismatch (${hdr.plainSize} != ${st.sizePlain})`)
    }
    st.hdr = hdr
  }
  return st.hdr
}

function parseRangeHeader(hdr: string | null, total: number): { start: number; end: number; isRange: boolean } | null {
  if (!hdr) return { start: 0, end: Math.max(0, total - 1), isRange: false }
  const m = /^bytes=(\d*)-(\d*)$/.exec(hdr.trim())
  if (!m || total === 0) return null
  if (m[1] === '' && m[2] === '') return null
  let start: number
  let end: number
  if (m[1] === '') {
    const suffixLen = Number(m[2])
    if (!Number.isFinite(suffixLen) || suffixLen <= 0) return null
    start = Math.max(0, total - suffixLen)
    end = total - 1
  } else {
    start = Number(m[1])
    end = m[2] === '' ? total - 1 : Math.min(total - 1, Number(m[2]))
  }
  if (Number.isNaN(start) || Number.isNaN(end) || start > end || start >= total) return null
  return { start, end, isRange: true }
}

async function decryptPlainSlice(
  st: SwStreamEntry,
  hdr: XphHeader,
  key: CryptoKey,
  start: number,
  end: number,
  signal?: AbortSignal,
): Promise<Uint8Array> {
  const len = end - start + 1
  const first = Math.floor(start / hdr.blockSize)
  const last = Math.floor(end / hdr.blockSize)

  const blocks = new Map<number, Uint8Array>()
  const missing: number[] = []
  for (let b = first; b <= last; b++) {
    const cached = st.blockCache.get(b)
    if (cached) {
      cacheBlock(st, b, cached)
      blocks.set(b, cached)
    } else {
      missing.push(b)
    }
  }

  if (missing.length > 0) {
    const missFirst = missing[0]
    const missLast = missing[missing.length - 1]
    const cStart = blockCipherOffset(hdr, missFirst)
    const cEnd = blockCipherOffset(hdr, missLast) + payloadLen(hdr, missLast) + TAG_SIZE - 1
    const cipherSlice = await fetchCipherRange(st.url, cStart, cEnd, signal)

    const jobs: Promise<void>[] = []
    let readPos = 0
    for (let b = missFirst; b <= missLast; b++) {
      const pLen = payloadLen(hdr, b)
      const cLen = pLen + TAG_SIZE
      const blkCipher = cipherSlice.subarray(readPos, readPos + cLen)
      readPos += cLen
      if (blocks.has(b)) continue
      const blockIdx = b
      jobs.push(
        decryptBlock(key, hdr, blockIdx, blkCipher).then((plain) => {
          blocks.set(blockIdx, plain)
          cacheBlock(st, blockIdx, plain)
        }),
      )
    }
    await Promise.all(jobs)
  }

  const out = new Uint8Array(len)
  const firstSkip = start - first * hdr.blockSize
  let writePos = 0

  for (let b = first; b <= last; b++) {
    const plain = blocks.get(b)
    if (!plain) {
      throw new Error(`missing decrypted block ${b}`)
    }
    const skip = b === first ? firstSkip : 0
    const take = Math.min(plain.byteLength - skip, len - writePos)
    out.set(plain.subarray(skip, skip + take), writePos)
    writePos += take
  }
  return out
}

async function handleFullGet(st: SwStreamEntry, signal: AbortSignal): Promise<Response> {
  const key = await ensureCryptoKey(st)
  const abortCtrl = new AbortController()
  const onAbort = () => abortCtrl.abort()
  signal.addEventListener('abort', onAbort, { once: true })

  let res: Response
  try {
    res = await fetchCipher(st.url, undefined, abortCtrl.signal)
  } catch (err) {
    signal.removeEventListener('abort', onAbort)
    throw err
  }
  if (!res.body) {
    signal.removeEventListener('abort', onAbort)
    throw new Error('cipher response has no body')
  }

  const rawReader = res.body.getReader()
  const stream = createStreamReader(rawReader)

  let hdr: XphHeader | null = null
  let blockIndex = 0
  let decryptedBytes = 0
  let finished = false
  st.activeReads++

  const finishStream = (shouldSettle: boolean, drainSuccess = false) => {
    if (finished) return
    finished = true
    signal.removeEventListener('abort', onAbort)
    st.activeReads = Math.max(0, st.activeReads - 1)
    if (shouldSettle) {
      st.bytesRead = Math.max(st.bytesRead, decryptedBytes)
      reportSettle(st, decryptedBytes)
    }
    void stream.drainAndRelease(drainSuccess)
    pruneExpiredStreams()
  }

  const body = new ReadableStream<Uint8Array>({
    async pull(controller) {
      try {
        if (!hdr) {
          const hdrBuf = await stream.readExact(HEADER_SIZE)
          if (!hdrBuf) {
            throw new Error('xph header short')
          }
          const parsedHdr = parseHeader(hdrBuf)
          if (st.sizePlain >= 0 && parsedHdr.plainSize !== st.sizePlain) {
            throw new Error(`plainSize mismatch (${parsedHdr.plainSize} != ${st.sizePlain})`)
          }
          hdr = parsedHdr
          st.hdr = parsedHdr
          if (parsedHdr.blockCount === 0) {
            finishStream(true, true)
            controller.close()
            return
          }
        }

        if (blockIndex >= hdr.blockCount) {
          finishStream(true, true)
          controller.close()
          return
        }

        const cLen = payloadLen(hdr, blockIndex) + TAG_SIZE
        const blkCipher = await stream.readExact(cLen)
        if (!blkCipher) {
          throw new Error('xph unexpected eof')
        }
        const plain = await decryptBlock(key, hdr, blockIndex, blkCipher)
        blockIndex++
        decryptedBytes += plain.byteLength
        st.bytesRead = Math.max(st.bytesRead, decryptedBytes)
        controller.enqueue(plain)

        if (blockIndex >= hdr.blockCount) {
          finishStream(true, true)
          controller.close()
        }
      } catch (err) {
        finishStream(decryptedBytes > 0, false)
        controller.error(err)
      }
    },
    cancel() {
      abortCtrl.abort()
      finishStream(decryptedBytes > 0, false)
    },
  })

  const headers = buildCommonHeaders(st)
  if (st.sizePlain >= 0) {
    headers['Content-Length'] = String(st.sizePlain)
  }
  return new Response(body, { status: 200, headers })
}

async function handleStreamFetch(id: string, request: Request): Promise<Response> {
  pruneExpiredStreams()
  const st = streams.get(id)
  if (!st || Date.now() > st.expiresAt) {
    return new Response('Stream expired', { status: 404 })
  }

  const rangeHeader = request.headers.get('Range')
  const baseHeaders = buildCommonHeaders(st)

  if (request.method === 'HEAD') {
    const hdr = await ensureHeader(st, request.signal)
    baseHeaders['Content-Length'] = String(hdr.plainSize)
    return new Response(null, { status: 200, headers: baseHeaders })
  }

  if (!rangeHeader && st.sizePlain !== 0) {
    return handleFullGet(st, request.signal)
  }

  const hdr = await ensureHeader(st, request.signal)
  const key = await ensureCryptoKey(st)
  const total = hdr.plainSize

  const parsed = parseRangeHeader(rangeHeader, total)
  if (!parsed) {
    return new Response(null, { status: 416, headers: { 'Content-Range': `bytes */${total}` } })
  }

  if (total === 0) {
    baseHeaders['Content-Length'] = '0'
    reportSettle(st, 0)
    return new Response(new Uint8Array(0), { status: 200, headers: baseHeaders })
  }

  const reqLen = Math.min(parsed.end - parsed.start + 1, MAX_BATCH_BYTES)
  const actualEnd = parsed.start + reqLen - 1
  st.activeReads++
  try {
    const out = await decryptPlainSlice(st, hdr, key, parsed.start, actualEnd, request.signal)
    st.bytesRead = Math.min(total, st.bytesRead + out.byteLength)
    baseHeaders['Content-Length'] = String(out.byteLength)
    baseHeaders['Content-Range'] = `bytes ${parsed.start}-${actualEnd}/${total}`
    return new Response(out.buffer as ArrayBuffer, { status: 206, headers: baseHeaders })
  } finally {
    st.activeReads = Math.max(0, st.activeReads - 1)
    pruneExpiredStreams()
  }
}

sw.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url)
  if (url.origin !== sw.location.origin) return
  if (!url.pathname.startsWith('/__xph_stream/')) return
  const id = decodeURIComponent(url.pathname.slice('/__xph_stream/'.length))
  event.respondWith(
    handleStreamFetch(id, event.request).catch((err) => {
      const message = err instanceof Error ? err.message : String(err)
      return new Response(`Decrypt stream failed: ${message}`, { status: 502 })
    }),
  )
})
