export interface ByteStreamReader {
  readExact: (n: number) => Promise<Uint8Array | null>
  drainAndRelease: (succeeded: boolean) => Promise<void>
}

/**
 * 为 ReadableStreamDefaultReader 提供精确字节读取与安全释放封装。
 */
export function createStreamReader(
  reader: ReadableStreamDefaultReader<Uint8Array>,
  onChunk?: (bytes: number) => void,
): ByteStreamReader {
  const queue: Uint8Array[] = []
  let queueHeadOffset = 0
  let buffered = 0
  let eof = false

  async function readExact(n: number): Promise<Uint8Array | null> {
    if (n === 0) return new Uint8Array(0)
    while (buffered < n && !eof) {
      const { value, done } = await reader.read()
      if (done) {
        eof = true
        break
      }
      if (value && value.byteLength > 0) {
        queue.push(value)
        buffered += value.byteLength
        onChunk?.(value.byteLength)
      }
    }
    if (buffered < n) return null

    const first = queue[0]
    if (queueHeadOffset === 0 && first && first.byteLength === n) {
      queue.shift()
      buffered -= n
      return first
    }

    const out = new Uint8Array(n)
    let written = 0
    while (written < n && queue.length > 0) {
      const head = queue[0]
      const avail = head.byteLength - queueHeadOffset
      const take = Math.min(avail, n - written)
      out.set(head.subarray(queueHeadOffset, queueHeadOffset + take), written)
      written += take
      buffered -= take
      if (take === avail) {
        queue.shift()
        queueHeadOffset = 0
      } else {
        queueHeadOffset += take
      }
    }
    return out
  }

  async function drainAndRelease(succeeded: boolean): Promise<void> {
    try {
      if (succeeded) {
        while (!eof) {
          const { done } = await reader.read()
          if (done) {
            eof = true
            break
          }
        }
      } else {
        await reader.cancel().catch(() => {})
      }
    } catch {
      // 忽略流排空或取消过程中的网络错误
    } finally {
      try {
        reader.releaseLock()
      } catch {
        // 忽略已释放锁时的异常
      }
    }
  }

  return { readExact, drainAndRelease }
}

/**
 * 若 Uint8Array 独占底层 ArrayBuffer 则零拷贝返回，否则切片复制为独立 ArrayBuffer。
 */
export function toArrayBuffer(view: Uint8Array): ArrayBuffer {
  if (
    view.buffer instanceof ArrayBuffer &&
    view.byteOffset === 0 &&
    view.byteLength === view.buffer.byteLength
  ) {
    return view.buffer
  }
  return view.slice().buffer
}

/**
 * 将 Uint8Array 规范化为底层基于 ArrayBuffer 的视图（排除 SharedArrayBuffer），供 WebCrypto/Blob API 直接使用。
 */
export function toArrayBufferBytes(view: Uint8Array): Uint8Array<ArrayBuffer> {
  if (view.buffer instanceof ArrayBuffer) {
    return view as Uint8Array<ArrayBuffer>
  }
  return view.slice()
}

function parseJpegExifOrientation(bytes: Uint8Array, start: number, len: number): number | null {
  if (len < 14) return null
  if (
    bytes[start] !== 0x45 ||
    bytes[start + 1] !== 0x78 ||
    bytes[start + 2] !== 0x69 ||
    bytes[start + 3] !== 0x66 ||
    bytes[start + 4] !== 0x00 ||
    bytes[start + 5] !== 0x00
  ) {
    return null
  }
  const tiff = start + 6
  const dv = new DataView(bytes.buffer, bytes.byteOffset + tiff, len - 6)
  const marker = dv.getUint16(0, false)
  const le = marker === 0x4949
  const be = marker === 0x4d4d
  if (!le && !be) return null
  if (dv.getUint16(2, le) !== 42) return null
  const ifdOff = dv.getUint32(4, le)
  if (ifdOff + 2 > dv.byteLength) return null
  const entries = dv.getUint16(ifdOff, le)
  for (let i = 0; i < entries; i++) {
    const entryOff = ifdOff + 2 + i * 12
    if (entryOff + 12 > dv.byteLength) break
    if (dv.getUint16(entryOff, le) === 0x0112) {
      return dv.getUint16(entryOff + 8, le)
    }
  }
  return 1
}

/**
 * 快速从 PNG / JPEG 文件头提取图像尺寸（可选考虑 JPEG EXIF 旋转方向）。
 */
export function probeImageHeaderDimensions(
  bytes: Uint8Array,
  respectExifOrientation = false,
): { width: number; height: number } | null {
  if (
    bytes.byteLength >= 24 &&
    bytes[0] === 0x89 &&
    bytes[1] === 0x50 &&
    bytes[2] === 0x4e &&
    bytes[3] === 0x47
  ) {
    const dv = new DataView(bytes.buffer, bytes.byteOffset, 24)
    const width = dv.getUint32(16, false)
    const height = dv.getUint32(20, false)
    if (width > 0 && height > 0) return { width, height }
  }
  if (bytes.byteLength >= 4 && bytes[0] === 0xff && bytes[1] === 0xd8) {
    let offset = 2
    let orientation = 1
    while (offset + 4 <= bytes.byteLength) {
      if (bytes[offset] !== 0xff) break
      const marker = bytes[offset + 1]
      if (marker === 0xd9 || marker === 0xda) break
      if (marker === 0x00 || marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7)) {
        offset += 2
        continue
      }
      const segLen = (bytes[offset + 2] << 8) | bytes[offset + 3]
      if (segLen < 2 || offset + 2 + segLen > bytes.byteLength) break
      if (respectExifOrientation && marker === 0xe1) {
        const parsed = parseJpegExifOrientation(bytes, offset + 4, segLen - 2)
        if (parsed !== null) {
          orientation = parsed
        }
      } else if (marker === 0xc0 || marker === 0xc1 || marker === 0xc2) {
        if (offset + 9 <= bytes.byteLength) {
          const height = (bytes[offset + 5] << 8) | bytes[offset + 6]
          const width = (bytes[offset + 7] << 8) | bytes[offset + 8]
          if (width > 0 && height > 0) {
            return respectExifOrientation && orientation >= 5 && orientation <= 8
              ? { width: height, height: width }
              : { width, height }
          }
        }
        break
      }
      offset += 2 + segLen
    }
  }
  return null
}
