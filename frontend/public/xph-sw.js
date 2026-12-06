/* XiaoyuPostHub v2 Service Worker — 浏览器侧 Range 按块 AES-256-GCM 流式解密 */

const HEADER_SIZE = 64
const AAD_SIZE = 40
const TAG_SIZE = 16
const MAGIC = 'XPHCRPT1'

/** @type {Map<string, { url: string, rawKey: Uint8Array, cryptoKey: CryptoKey | null, sizePlain: number, sizeWire: number, mimeType: string, hdr: any }>} */
const streams = new Map()

self.addEventListener('install', () => {
  self.skipWaiting()
})

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim())
})

self.addEventListener('message', (event) => {
  const msg = event.data || {}
  if (msg.type === 'REGISTER_STREAM' && msg.id) {
    streams.set(msg.id, {
      url: msg.url,
      rawKey: new Uint8Array(msg.rawKey),
      cryptoKey: null,
      sizePlain: msg.sizePlain,
      sizeWire: msg.sizeWire,
      mimeType: msg.mimeType || 'application/octet-stream',
      hdr: null,
    })
    if (event.ports && event.ports[0]) event.ports[0].postMessage({ ok: true })
  } else if (msg.type === 'UNREGISTER_STREAM' && msg.id) {
    streams.delete(msg.id)
  }
})

function parseHeader(buf) {
  const magic = new TextDecoder().decode(buf.subarray(0, 8))
  if (magic !== MAGIC) throw new Error('bad xph magic')
  const blockLog2 = buf[9]
  const dv = new DataView(buf.buffer, buf.byteOffset, buf.byteLength)
  const lo = dv.getUint32(28, true)
  const hi = dv.getUint32(32, true)
  const plainSize = hi * 0x100000000 + lo
  const noncePrefix = dv.getUint32(36, true)
  const blockSize = 1 << blockLog2
  return {
    blockLog2,
    plainSize,
    noncePrefix,
    blockSize,
    aad: new Uint8Array(buf.subarray(0, AAD_SIZE)),
  }
}

function blockNonce(prefix, index) {
  const out = new Uint8Array(12)
  const dv = new DataView(out.buffer)
  dv.setUint32(0, prefix >>> 0, false)
  dv.setUint32(4, Math.floor(index / 0x100000000) >>> 0, false)
  dv.setUint32(8, index >>> 0, false)
  return out
}

function payloadLen(hdr, i) {
  const rem = hdr.plainSize - i * hdr.blockSize
  return rem <= 0 ? 0 : Math.min(rem, hdr.blockSize)
}

function blockCipherOffset(hdr, i) {
  return HEADER_SIZE + i * (hdr.blockSize + TAG_SIZE)
}

async function fetchCipherRange(url, start, end) {
  const res = await fetch(url, {
    headers: { Range: `bytes=${start}-${end}` },
    mode: 'cors',
    credentials: url.startsWith('/') ? 'include' : 'omit',
  })
  if (!res.ok && res.status !== 206) {
    throw new Error(`cipher fetch ${res.status}`)
  }
  return new Uint8Array(await res.arrayBuffer())
}

async function ensureStreamReady(st) {
  if (!st.cryptoKey) {
    st.cryptoKey = await crypto.subtle.importKey('raw', st.rawKey, { name: 'AES-GCM', length: 256 }, false, ['decrypt'])
  }
  if (!st.hdr) {
    const hdrBuf = await fetchCipherRange(st.url, 0, HEADER_SIZE - 1)
    st.hdr = parseHeader(hdrBuf)
  }
}

function parseRangeHeader(hdr, total) {
  if (!hdr) return { start: 0, end: Math.max(0, total - 1), isRange: false }
  const m = /^bytes=(\d*)-(\d*)$/.exec(hdr.trim())
  if (!m || total === 0) return null
  let start = m[1] === '' ? Math.max(0, total - Number(m[2])) : Number(m[1])
  let end = m[2] === '' ? total - 1 : Math.min(total - 1, Number(m[2]))
  if (m[1] === '' && m[2] === '') return null
  if (Number.isNaN(start) || Number.isNaN(end) || start > end || start >= total) return null
  return { start, end, isRange: true }
}

async function handleStreamFetch(id, request) {
  const st = streams.get(id)
  if (!st) return new Response('Stream expired', { status: 404 })

  await ensureStreamReady(st)
  const total = st.hdr.plainSize
  const parsed = parseRangeHeader(request.headers.get('Range'), total)
  if (!parsed) {
    return new Response(null, { status: 416, headers: { 'Content-Range': `bytes */${total}` } })
  }

  if (total === 0) {
    return new Response(new Uint8Array(0), {
      status: 200,
      headers: { 'Content-Type': st.mimeType, 'Content-Length': '0', 'Accept-Ranges': 'bytes' },
    })
  }

  // 单次请求最多拉取并解密 8 MiB，保证 <video> 拖动与内存安全。
  const maxChunk = 8 * 1024 * 1024
  const reqLen = Math.min(parsed.end - parsed.start + 1, maxChunk)
  const actualEnd = parsed.start + reqLen - 1

  const first = Math.floor(parsed.start / st.hdr.blockSize)
  const last = Math.floor(actualEnd / st.hdr.blockSize)
  const cStart = blockCipherOffset(st.hdr, first)
  const cEnd = blockCipherOffset(st.hdr, last) + payloadLen(st.hdr, last) + TAG_SIZE - 1

  const cipherSlice = await fetchCipherRange(st.url, cStart, cEnd)
  const out = new Uint8Array(reqLen)
  const firstSkip = parsed.start - first * st.hdr.blockSize
  let writePos = 0
  let readPos = 0

  for (let b = first; b <= last; b++) {
    const pLen = payloadLen(st.hdr, b)
    const cLen = pLen + TAG_SIZE
    const blkCipher = cipherSlice.subarray(readPos, readPos + cLen)
    readPos += cLen
    const plainBuf = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: blockNonce(st.hdr.noncePrefix, b), additionalData: st.hdr.aad, tagLength: TAG_SIZE * 8 },
      st.cryptoKey,
      blkCipher,
    )
    const plain = new Uint8Array(plainBuf)
    const skip = b === first ? firstSkip : 0
    const take = Math.min(plain.byteLength - skip, reqLen - writePos)
    out.set(plain.subarray(skip, skip + take), writePos)
    writePos += take
  }

  const headers = {
    'Content-Type': st.mimeType,
    'Content-Length': String(out.byteLength),
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'private, no-store',
  }
  if (parsed.isRange || actualEnd < total - 1) {
    headers['Content-Range'] = `bytes ${parsed.start}-${actualEnd}/${total}`
    return new Response(out, { status: 206, headers })
  }
  return new Response(out, { status: 200, headers })
}

self.addEventListener('fetch', (event) => {
  const u = new URL(event.request.url)
  if (u.origin === self.location.origin && u.pathname.startsWith('/__xph_stream/')) {
    const id = u.pathname.slice('/__xph_stream/'.length)
    event.respondWith(
      handleStreamFetch(id, event.request).catch((err) => {
        return new Response(`SW decrypt error: ${err?.message || err}`, { status: 502 })
      }),
    )
  }
})
