export interface ZipDirEntry {
  rawPath: string
  path: string
  size: number
  compressedSize: number
  isDir: boolean
}

const EOCD_SIG = 0x06054b50
const ZIP64_EOCD_LOC_SIG = 0x07064b50
const ZIP64_EOCD_SIG = 0x06064b50
const CD_SIG = 0x02014b50
const ZIP64_MAGIC_U32 = 0xffffffff
const ZIP64_MAGIC_U16 = 0xffff

const utf8Decoder = new TextDecoder('utf-8', { fatal: false })
let gbkDecoder: TextDecoder | null | undefined

function getGbkDecoder(): TextDecoder | null {
  if (gbkDecoder !== undefined) return gbkDecoder
  try {
    gbkDecoder = new TextDecoder('gb18030', { fatal: false })
  } catch {
    gbkDecoder = null
  }
  return gbkDecoder
}

function decodeEntryName(rawBytes: Uint8Array, flags: number): string {
  const isUtf8 = (flags & 0x800) !== 0
  const utf8Text = utf8Decoder.decode(rawBytes)
  if (isUtf8 || !utf8Text.includes('\ufffd')) {
    return utf8Text
  }
  const gbk = getGbkDecoder()
  return gbk ? gbk.decode(rawBytes) : utf8Text
}

function readUint64AsSafeNumber(dv: DataView, offset: number): number {
  const lo = dv.getUint32(offset, true)
  const hi = dv.getUint32(offset + 4, true)
  return hi * 0x100000000 + lo
}

export function readZipDirectory(bytes: Uint8Array): ZipDirEntry[] | null {
  const len = bytes.byteLength
  if (len < 22) return null

  const dv = new DataView(bytes.buffer, bytes.byteOffset, len)
  const minOff = Math.max(0, len - 65557)
  let eocdOff = -1
  for (let i = len - 22; i >= minOff; i--) {
    if (
      bytes[i] === 0x50 &&
      bytes[i + 1] === 0x4b &&
      bytes[i + 2] === 0x05 &&
      bytes[i + 3] === 0x06 &&
      dv.getUint32(i, true) === EOCD_SIG &&
      i + 22 + dv.getUint16(i + 20, true) === len
    ) {
      eocdOff = i
      break
    }
  }
  if (eocdOff < 0) return null

  let entryCount = dv.getUint16(eocdOff + 10, true)
  let cdSize = dv.getUint32(eocdOff + 12, true)
  let cdOffset = dv.getUint32(eocdOff + 16, true)

  if (entryCount === ZIP64_MAGIC_U16 || cdSize === ZIP64_MAGIC_U32 || cdOffset === ZIP64_MAGIC_U32) {
    const locOff = eocdOff - 20
    if (locOff < 0 || dv.getUint32(locOff, true) !== ZIP64_EOCD_LOC_SIG) {
      return null
    }
    const zip64EocdOff = readUint64AsSafeNumber(dv, locOff + 8)
    if (zip64EocdOff < 0 || zip64EocdOff + 56 > len || dv.getUint32(zip64EocdOff, true) !== ZIP64_EOCD_SIG) {
      return null
    }
    entryCount = readUint64AsSafeNumber(dv, zip64EocdOff + 32)
    cdSize = readUint64AsSafeNumber(dv, zip64EocdOff + 40)
    cdOffset = readUint64AsSafeNumber(dv, zip64EocdOff + 48)
  }

  if (cdOffset < 0 || cdOffset > len || cdSize < 0) {
    return null
  }
  const cdEnd = Math.min(len, cdOffset + cdSize)
  const out: ZipDirEntry[] = []
  let pos = cdOffset

  for (let idx = 0; idx < entryCount && pos + 46 <= cdEnd; idx++) {
    if (dv.getUint32(pos, true) !== CD_SIG) {
      return null
    }
    const flags = dv.getUint16(pos + 8, true)
    let compressedSize = dv.getUint32(pos + 20, true)
    let size = dv.getUint32(pos + 24, true)
    const nameLen = dv.getUint16(pos + 28, true)
    const extraLen = dv.getUint16(pos + 30, true)
    const commentLen = dv.getUint16(pos + 32, true)
    const extAttrs = dv.getUint32(pos + 38, true)

    const nameStart = pos + 46
    const extraStart = nameStart + nameLen
    const nextPos = extraStart + extraLen + commentLen
    if (nextPos > len) return null

    if ((size === ZIP64_MAGIC_U32 || compressedSize === ZIP64_MAGIC_U32) && extraLen >= 4) {
      let ex = extraStart
      const exEnd = extraStart + extraLen
      while (ex + 4 <= exEnd) {
        const headerId = dv.getUint16(ex, true)
        const dataSize = dv.getUint16(ex + 2, true)
        if (headerId === 0x0001 && ex + 4 + dataSize <= exEnd) {
          let cursor = ex + 4
          if (size === ZIP64_MAGIC_U32 && cursor + 8 <= ex + 4 + dataSize) {
            size = readUint64AsSafeNumber(dv, cursor)
            cursor += 8
          }
          if (compressedSize === ZIP64_MAGIC_U32 && cursor + 8 <= ex + 4 + dataSize) {
            compressedSize = readUint64AsSafeNumber(dv, cursor)
          }
          break
        }
        ex += 4 + dataSize
      }
    }

    const rawPath = decodeEntryName(bytes.subarray(nameStart, nameStart + nameLen), flags)
    const isDir = rawPath.endsWith('/') || (extAttrs & 0x10) !== 0
    const cleanPath = rawPath.replace(/^\/+/, '').replace(/\/+$/, '')

    out.push({
      rawPath,
      path: cleanPath || rawPath,
      size: isDir ? 0 : size,
      compressedSize,
      isDir,
    })
    pos = nextPos
  }

  return out
}
