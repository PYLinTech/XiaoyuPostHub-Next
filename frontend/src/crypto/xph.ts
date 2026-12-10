import { createStreamReader, toArrayBuffer, toArrayBufferBytes } from '@/lib/binary'

export const MAGIC = 'XPHCRPT1'
export const HEADER_SIZE = 64
export const AAD_SIZE = 40
export const TAG_SIZE = 16
export const ALGO_AES_GCM = 1
export const MIN_BLOCK_LOG2 = 16
export const MAX_BLOCK_LOG2 = 24

export interface XphHeader {
  algo: number
  blockLog2: number
  flags: number
  fileSalt: Uint8Array
  plainSize: number
  noncePrefix: number
  blockSize: number
  blockCount: number
  cipherSize: number
  aad: Uint8Array
}

export function parseHeader(buf: Uint8Array): XphHeader {
  if (buf.byteLength < HEADER_SIZE) {
    throw new Error('xph: 文件头不足 64 字节')
  }
  const magic = new TextDecoder().decode(buf.subarray(0, 8))
  if (magic !== MAGIC) {
    throw new Error(`xph: 非法魔数 ${magic}`)
  }
  const algo = buf[8]
  if (algo !== ALGO_AES_GCM) {
    throw new Error(`xph: 不支持的算法 ${algo}`)
  }
  const blockLog2 = buf[9]
  if (blockLog2 < MIN_BLOCK_LOG2 || blockLog2 > MAX_BLOCK_LOG2) {
    throw new Error(`xph: 非法块指数 ${blockLog2}`)
  }
  const dv = new DataView(buf.buffer, buf.byteOffset, buf.byteLength)
  const flags = dv.getUint16(10, true)
  const fileSalt = new Uint8Array(buf.subarray(12, 28))
  const lo = dv.getUint32(28, true)
  const hi = dv.getUint32(32, true)
  const plainSize = hi * 0x100000000 + lo
  const noncePrefix = dv.getUint32(36, true)

  const blockSize = 1 << blockLog2
  const blockCount = plainSize === 0 ? 0 : Math.ceil(plainSize / blockSize)
  const cipherSize = HEADER_SIZE + plainSize + blockCount * TAG_SIZE

  return {
    algo,
    blockLog2,
    flags,
    fileSalt,
    plainSize,
    noncePrefix,
    blockSize,
    blockCount,
    cipherSize,
    aad: new Uint8Array(buf.subarray(0, AAD_SIZE)),
  }
}

function blockNonce(prefix: number, blockIndex: number): Uint8Array {
  const out = new Uint8Array(12)
  const dv = new DataView(out.buffer)
  dv.setUint32(0, prefix >>> 0, false)
  const hi = Math.floor(blockIndex / 0x100000000)
  const lo = blockIndex >>> 0
  dv.setUint32(4, hi >>> 0, false)
  dv.setUint32(8, lo, false)
  return out
}

export function payloadLen(hdr: XphHeader, index: number): number {
  const rem = hdr.plainSize - index * hdr.blockSize
  if (rem <= 0) return 0
  return Math.min(rem, hdr.blockSize)
}

export function blockCipherOffset(hdr: XphHeader, index: number): number {
  return HEADER_SIZE + index * (hdr.blockSize + TAG_SIZE)
}

export async function importAesGcmKey(rawDek: Uint8Array, usages: KeyUsage[] = ['decrypt']): Promise<CryptoKey> {
  const bytes = new Uint8Array(rawDek.byteLength)
  bytes.set(rawDek)
  return crypto.subtle.importKey('raw', bytes, { name: 'AES-GCM', length: 256 }, false, usages)
}

const DECRYPT_CONCURRENCY = 6

export async function decryptBlock(
  key: CryptoKey,
  hdr: XphHeader,
  blockIndex: number,
  cipherBlock: Uint8Array,
): Promise<Uint8Array> {
  const iv = toArrayBufferBytes(blockNonce(hdr.noncePrefix, blockIndex))
  const aad = toArrayBufferBytes(hdr.aad)
  const data = toArrayBufferBytes(cipherBlock)
  const plain = await crypto.subtle.decrypt(
    { name: 'AES-GCM', iv, additionalData: aad, tagLength: TAG_SIZE * 8 },
    key,
    data,
  )
  return new Uint8Array(plain)
}

export async function decryptAll(
  cipherBytes: Uint8Array,
  rawDek: Uint8Array,
  signal?: AbortSignal,
): Promise<Uint8Array> {
  if (signal?.aborted) {
    throw new DOMException('已取消', 'AbortError')
  }
  const hdr = parseHeader(cipherBytes)
  if (cipherBytes.byteLength !== hdr.cipherSize) {
    throw new Error(`xph: 密文长度不一致 (期望 ${hdr.cipherSize}, 实际 ${cipherBytes.byteLength})`)
  }
  if (hdr.plainSize === 0) return new Uint8Array(0)
  const key = await importAesGcmKey(rawDek, ['decrypt'])
  const out = new Uint8Array(hdr.plainSize)
  const inFlight = new Set<Promise<void>>()
  let firstErr: unknown = null

  for (let i = 0; i < hdr.blockCount; i++) {
    if (signal?.aborted) {
      throw new DOMException('已取消', 'AbortError')
    }
    if (firstErr) break
    const idx = i
    const pLen = payloadLen(hdr, idx)
    const cOff = blockCipherOffset(hdr, idx)
    const cLen = pLen + TAG_SIZE
    const blkCipher = cipherBytes.subarray(cOff, cOff + cLen)

    const p = decryptBlock(key, hdr, idx, blkCipher)
      .then((plainBlock) => {
        out.set(plainBlock, idx * hdr.blockSize)
      })
      .catch((err) => {
        if (!firstErr) firstErr = err
      })
      .finally(() => {
        inFlight.delete(p)
      })
    inFlight.add(p)
    if (inFlight.size >= DECRYPT_CONCURRENCY) {
      await Promise.race(inFlight)
    }
  }
  await Promise.all(inFlight)
  if (firstErr) throw firstErr
  if (signal?.aborted) {
    throw new DOMException('已取消', 'AbortError')
  }
  return out
}

export async function fetchAndDecryptStream(
  url: string,
  rawDek: Uint8Array,
  options: { maxBytes?: number; signal?: AbortSignal; sameOrigin?: boolean } = {},
): Promise<ArrayBuffer> {
  const { maxBytes, signal, sameOrigin = true } = options
  const resp = await fetch(url, {
    mode: sameOrigin ? 'same-origin' : 'cors',
    credentials: sameOrigin ? 'include' : 'omit',
    signal,
  })
  if (!resp.ok) {
    throw new Error(`拉取密文失败（HTTP ${resp.status}）`)
  }
  if (!resp.body) {
    const raw = new Uint8Array(await resp.arrayBuffer())
    const hdr = parseHeader(raw)
    if (maxBytes !== undefined && hdr.plainSize > maxBytes) {
      throw new Error('文件体积超过在线预览上限，请下载后查看')
    }
    const plain = await decryptAll(raw, rawDek, signal)
    return toArrayBuffer(plain)
  }

  const stream = createStreamReader(resp.body.getReader())

  let succeeded = false
  try {
    const hdrBuf = await stream.readExact(HEADER_SIZE)
    if (!hdrBuf) {
      throw new Error('xph: 文件头不足 64 字节')
    }
    const hdr = parseHeader(hdrBuf)
    if (maxBytes !== undefined && hdr.plainSize > maxBytes) {
      throw new Error('文件体积超过在线预览上限，请下载后查看')
    }
    if (hdr.plainSize === 0) {
      succeeded = true
      return new ArrayBuffer(0)
    }

    const key = await importAesGcmKey(rawDek, ['decrypt'])
    const out = new Uint8Array(hdr.plainSize)
    const inFlight = new Set<Promise<void>>()
    let firstErr: unknown = null

    for (let i = 0; i < hdr.blockCount; i++) {
      if (signal?.aborted) {
        throw new DOMException('已取消', 'AbortError')
      }
      if (firstErr) break

      const cLen = payloadLen(hdr, i) + TAG_SIZE
      const blkCipher = await stream.readExact(cLen)
      if (!blkCipher) {
        throw new Error('xph: 密文流意外结束')
      }
      if (firstErr) break

      const idx = i
      const p = decryptBlock(key, hdr, idx, blkCipher)
        .then((plain) => {
          out.set(plain, idx * hdr.blockSize)
        })
        .catch((err) => {
          if (!firstErr) firstErr = err
        })
        .finally(() => {
          inFlight.delete(p)
        })
      inFlight.add(p)
      if (inFlight.size >= DECRYPT_CONCURRENCY) {
        await Promise.race(inFlight)
      }
    }

    await Promise.all(inFlight)
    if (firstErr) throw firstErr
    if (signal?.aborted) {
      throw new DOMException('已取消', 'AbortError')
    }
    succeeded = true
    return out.buffer
  } finally {
    await stream.drainAndRelease(succeeded)
  }
}
