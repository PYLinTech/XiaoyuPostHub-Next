export interface TarEntry {
  path: string
  size: number
  isDir: boolean
  mtime: number
  data: Uint8Array
}

const utf8Decoder = new TextDecoder('utf-8', { fatal: false })

function readTarString(buf: Uint8Array, start: number, len: number): string {
  let end = start
  const max = start + len
  while (end < max && buf[end] !== 0) end++
  return utf8Decoder.decode(buf.subarray(start, end))
}

function readTarOctal(buf: Uint8Array, start: number, len: number): number {
  const raw = readTarString(buf, start, len).trim().replace(/\0+$/, '')
  if (!raw) return 0
  if (!/^[0-7]+$/.test(raw)) return -1
  const val = parseInt(raw, 8)
  return Number.isSafeInteger(val) && val >= 0 ? val : -1
}

function parsePaxPath(data: Uint8Array): string | null {
  const text = utf8Decoder.decode(data)
  for (const line of text.split('\n')) {
    const eq = line.indexOf('=')
    if (eq > 0 && line.slice(line.indexOf(' ') + 1, eq) === 'path') {
      return line.slice(eq + 1)
    }
  }
  return null
}

export function readTarEntries(bytes: Uint8Array): TarEntry[] {
  const entries: TarEntry[] = []
  let offset = 0
  let paxPath: string | null = null
  let longName: string | null = null

  while (offset + 512 <= bytes.byteLength) {
    const header = bytes.subarray(offset, offset + 512)
    let allZero = true
    for (let i = 0; i < 512; i++) {
      if (header[i] !== 0) {
        allZero = false
        break
      }
    }
    if (allZero) break

    const name = readTarString(header, 0, 100)
    const size = readTarOctal(header, 124, 12)
    if (size < 0) break
    const rawMtime = readTarOctal(header, 136, 12)
    const mtime = rawMtime > 0 ? rawMtime * 1000 : 0
    const typeFlag = String.fromCharCode(header[156] || 48)
    const prefix = readTarString(header, 345, 155)

    offset += 512
    const dataEnd = Math.min(bytes.byteLength, offset + size)
    const data = bytes.subarray(offset, dataEnd)
    const padded = Math.ceil(size / 512) * 512
    const nextOffset = offset + padded
    if (!Number.isSafeInteger(nextOffset) || nextOffset < offset) break
    offset = nextOffset

    if (typeFlag === 'x') {
      paxPath = parsePaxPath(data)
      continue
    }
    if (typeFlag === 'L') {
      longName = utf8Decoder.decode(data).replace(/\0+$/, '')
      continue
    }
    if (typeFlag === 'g') {
      continue
    }

    const combined = prefix ? `${prefix}/${name}` : name
    const resolvedPath = (paxPath || longName || combined).replace(/^\/+/, '')
    paxPath = null
    longName = null

    if (!resolvedPath) continue
    const isDir = typeFlag === '5' || resolvedPath.endsWith('/')
    entries.push({
      path: resolvedPath.replace(/\/+$/, ''),
      size,
      isDir,
      mtime,
      data,
    })
  }

  return entries
}
