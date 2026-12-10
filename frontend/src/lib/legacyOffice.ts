import { escapeHtml } from '@/lib/html'
import { getSanitizer } from '@/lib/sanitize'

export interface LegacyPptSlide {
  index: number
  title: string
  paragraphs: string[]
}

function linesToHtml(lines: string[], note?: string): string {
  const blocks = lines
    .map((line) => line.replace(/\s+/g, ' ').trim())
    .filter(Boolean)
    .map((line) => `<p>${escapeHtml(line)}</p>`)
  if (blocks.length === 0) {
    return '<p>未能从文档中提取到可读文本内容，建议下载后查看完整排版。</p>'
  }
  const head = note
    ? `<blockquote><p>${escapeHtml(note)}</p></blockquote>`
    : ''
  return `${head}${blocks.join('\n')}`
}

function decodeRtfToText(raw: string): string {
  let out = ''
  const stack: Array<{ skip: boolean }> = [{ skip: false }]
  const skipDestinations = new Set([
    'fonttbl', 'colortbl', 'stylesheet', 'info', 'pict', 'object', 'fldinst',
    'header', 'footer', 'headerl', 'headerr', 'headerf', 'footerl', 'footerr', 'footerf',
    'listtable', 'listoverridetable', 'revtbl', 'rsidtbl', 'generator', 'xmlnstbl', 'themedata',
    'colorschememapping', 'latentstyles', 'datastore', 'pgdsctbl',
  ])
  const ctrlWordRe = /([a-zA-Z]+)(-?\d+)? ?/y
  let ucSkip = 1
  let i = 0
  while (i < raw.length) {
    const ch = raw[i]
    if (ch === '{') {
      stack.push({ skip: stack[stack.length - 1].skip })
      i++
      continue
    }
    if (ch === '}') {
      if (stack.length > 1) stack.pop()
      i++
      continue
    }
    if (ch === '\r' || ch === '\n') {
      i++
      continue
    }
    const skipping = stack[stack.length - 1].skip
    if (ch === '\\') {
      const next = raw[i + 1]
      if (!next) break
      if (next === '*' && raw[i + 2] === '\\') {
        stack[stack.length - 1].skip = true
        i += 2
        continue
      }
      if (next === '\\' || next === '{' || next === '}') {
        if (!skipping) out += next
        i += 2
        continue
      }
      if (next === '~') {
        if (!skipping) out += ' '
        i += 2
        continue
      }
      if (next === "'" && i + 3 < raw.length) {
        const hexByte = parseInt(raw.slice(i + 2, i + 4), 16)
        if (!skipping && !Number.isNaN(hexByte)) {
          out += String.fromCharCode(hexByte)
        }
        i += 4
        continue
      }
      ctrlWordRe.lastIndex = i + 1
      const m = ctrlWordRe.exec(raw)
      if (m) {
        const word = m[1]
        const param = m[2] !== undefined ? Number(m[2]) : undefined
        i = ctrlWordRe.lastIndex
        if (skipDestinations.has(word)) {
          stack[stack.length - 1].skip = true
          continue
        }
        if (word === 'uc' && param !== undefined) {
          ucSkip = Math.max(0, param)
        } else if (word === 'u' && param !== undefined) {
          const code = param < 0 ? 65536 + param : param
          if (!skipping) out += String.fromCharCode(code)
          // 跳过 \u 后附带的 ANSI 替代字符
          let skipped = 0
          while (skipped < ucSkip && i < raw.length) {
            if (raw[i] === '\\' && raw[i + 1] === "'") {
              i += 4
            } else {
              i++
            }
            skipped++
          }
        } else if (word === 'par' || word === 'line') {
          if (!skipping) out += '\n'
        } else if (word === 'tab') {
          if (!skipping) out += '\t'
        }
        continue
      }
      i += 2
      continue
    }
    if (!skipping) out += ch
    i++
  }
  return out
}

function cleanWordControlText(raw: string): string[] {
  // 处理 Word 域代码 \x13 ... \x14 visible \x15，保留可见文本并分段。
  let cleaned = ''
  let inHiddenField = false
  for (let i = 0; i < raw.length; i++) {
    const code = raw.charCodeAt(i)
    if (code === 0x13) {
      inHiddenField = true
      continue
    }
    if (code === 0x14) {
      inHiddenField = false
      continue
    }
    if (code === 0x15) {
      inHiddenField = false
      continue
    }
    if (inHiddenField) continue
    if (code === 0x0d || code === 0x0b || code === 0x0c) {
      cleaned += '\n'
    } else if (code === 0x07) {
      cleaned += '  '
    } else if (code === 0x09) {
      cleaned += '\t'
    } else if (code >= 0x20) {
      cleaned += raw[i]
    }
  }
  return cleaned.split('\n')
}

function extractWordPieceText(wordBytes: Uint8Array, tableBytes: Uint8Array): string[] | null {
  if (wordBytes.byteLength < 0x54) return null
  const wdv = new DataView(wordBytes.buffer, wordBytes.byteOffset, wordBytes.byteLength)
  const flags = wdv.getUint16(0x000a, true)
  if ((flags & 0x0100) !== 0) {
    throw new Error('该 .doc 文档已加密，请下载后使用密码打开')
  }

  let pos = 0x20
  if (pos + 2 > wordBytes.byteLength) return null
  const csw = wdv.getUint16(pos, true)
  pos += 2 + csw * 2
  if (pos + 2 > wordBytes.byteLength) return null
  const cslw = wdv.getUint16(pos, true)
  const ccpText = cslw > 3 && pos + 2 + 16 <= wordBytes.byteLength
    ? wdv.getInt32(pos + 2 + 3 * 4, true)
    : -1
  pos += 2 + cslw * 4
  if (pos + 2 > wordBytes.byteLength) return null
  const cbRgFcLcb = wdv.getUint16(pos, true)
  const clxPairOff = pos + 2 + 33 * 8
  if (cbRgFcLcb <= 33 || clxPairOff + 8 > wordBytes.byteLength) return null

  const fcClx = wdv.getUint32(clxPairOff, true)
  const lcbClx = wdv.getUint32(clxPairOff + 4, true)
  if (lcbClx === 0 || fcClx + lcbClx > tableBytes.byteLength) return null

  const tdv = new DataView(tableBytes.buffer, tableBytes.byteOffset, tableBytes.byteLength)
  let p = fcClx
  const clxEnd = fcClx + lcbClx
  while (p < clxEnd && tableBytes[p] === 0x01) {
    if (p + 3 > clxEnd) return null
    const cbGrpprl = tdv.getUint16(p + 1, true)
    p += 3 + cbGrpprl
  }
  if (p + 5 > clxEnd || tableBytes[p] !== 0x02) return null
  const plcLen = tdv.getUint32(p + 1, true)
  const plcOff = p + 5
  if (plcLen < 16 || plcOff + plcLen > clxEnd) return null

  const pieces = Math.floor((plcLen - 4) / 12)
  if (pieces <= 0) return null

  const utf16 = new TextDecoder('utf-16le', { fatal: false })
  const win1252 = new TextDecoder('windows-1252', { fatal: false })
  let full = ''

  for (let i = 0; i < pieces; i++) {
    const cpStart = tdv.getInt32(plcOff + i * 4, true)
    const cpEnd = tdv.getInt32(plcOff + (i + 1) * 4, true)
    const chars = cpEnd - cpStart
    if (chars <= 0) continue

    const pcdOff = plcOff + (pieces + 1) * 4 + i * 8
    const fcVal = tdv.getUint32(pcdOff + 2, true)
    const compressed = (fcVal & 0x40000000) !== 0
    if (compressed) {
      const startByte = (fcVal & ~0x40000000) >>> 1
      const endByte = Math.min(wordBytes.byteLength, startByte + chars)
      if (startByte < wordBytes.byteLength) {
        full += win1252.decode(wordBytes.subarray(startByte, endByte))
      }
    } else {
      const startByte = fcVal
      const endByte = Math.min(wordBytes.byteLength, startByte + chars * 2)
      if (startByte < wordBytes.byteLength) {
        full += utf16.decode(wordBytes.subarray(startByte, endByte))
      }
    }
  }

  if (ccpText > 0 && full.length > ccpText) {
    full = full.slice(0, ccpText)
  }
  return cleanWordControlText(full)
}

function scanReadableTextFallback(bytes: Uint8Array): string[] {
  const decoder = new TextDecoder('utf-16le', { fatal: false })
  const text = decoder.decode(bytes.subarray(0, Math.min(bytes.byteLength, 2 * 1024 * 1024)))
  const matches = text.match(/[\u4e00-\u9fa5A-Za-z0-9，。！？；：“”‘’（）()、,.!?;:\s-]{8,}/g)
  if (!matches) return []
  return matches.map((m) => m.trim()).filter(Boolean)
}

export async function extractLegacyDocHtml(buffer: ArrayBuffer): Promise<string> {
  const bytes = new Uint8Array(buffer)
  const prefixText = new TextDecoder('utf-8', { fatal: false })
    .decode(bytes.subarray(0, Math.min(bytes.byteLength, 512)))
    .trimStart()
    .toLowerCase()

  if (prefixText.startsWith('{\\rtf')) {
    const rtfText = new TextDecoder('windows-1252', { fatal: false }).decode(bytes)
    const plain = decodeRtfToText(rtfText)
    return linesToHtml(plain.split('\n'), 'RTF 文档已按文本段落解析')
  }

  if (
    prefixText.startsWith('<html') ||
    prefixText.startsWith('<!doctype') ||
    prefixText.includes('<w:worddocument')
  ) {
    const html = new TextDecoder('utf-8', { fatal: false }).decode(bytes)
    const DOMPurify = await getSanitizer()
    return DOMPurify.sanitize(html)
  }

  const isOle2 =
    bytes.byteLength >= 8 &&
    bytes[0] === 0xd0 &&
    bytes[1] === 0xcf &&
    bytes[2] === 0x11 &&
    bytes[3] === 0xe0

  if (!isOle2) {
    throw new Error('文件不是有效的 Word .doc / RTF 文档格式')
  }

  const cfbMod = await import('cfb')
  const CFB = (cfbMod as unknown as { default?: typeof cfbMod }).default ?? cfbMod
  const container = CFB.read(bytes, { type: 'array' })
  const wordEntry = CFB.find(container, 'WordDocument')
  if (!wordEntry || !wordEntry.content) {
    throw new Error('未在 .doc 容器中找到 WordDocument 数据流')
  }
  const wordBytes = new Uint8Array(wordEntry.content)
  const wdv = new DataView(wordBytes.buffer, wordBytes.byteOffset, wordBytes.byteLength)
  const flags = wordBytes.byteLength >= 12 ? wdv.getUint16(0x000a, true) : 0
  const tableName = (flags & 0x0200) !== 0 ? '1Table' : '0Table'
  const tableEntry = CFB.find(container, tableName)
  const tableBytes = tableEntry?.content ? new Uint8Array(tableEntry.content) : new Uint8Array(0)

  const lines = extractWordPieceText(wordBytes, tableBytes) ?? scanReadableTextFallback(wordBytes)
  return linesToHtml(lines, '旧版二进制 .doc 格式仅提取正文文本段落展示，完整排版请下载查看')
}

export async function extractLegacyPptSlides(buffer: ArrayBuffer): Promise<LegacyPptSlide[]> {
  const bytes = new Uint8Array(buffer)
  const isOle2 =
    bytes.byteLength >= 8 &&
    bytes[0] === 0xd0 &&
    bytes[1] === 0xcf &&
    bytes[2] === 0x11 &&
    bytes[3] === 0xe0
  if (!isOle2) {
    throw new Error('文件不是有效的 PowerPoint .ppt 二进制格式')
  }

  const cfbMod = await import('cfb')
  const CFB = (cfbMod as unknown as { default?: typeof cfbMod }).default ?? cfbMod
  const container = CFB.read(bytes, { type: 'array' })
  const pptEntry = CFB.find(container, 'PowerPoint Document')
  if (!pptEntry || !pptEntry.content) {
    throw new Error('未在 .ppt 容器中找到 PowerPoint Document 数据流')
  }

  const stream = new Uint8Array(pptEntry.content)
  const dv = new DataView(stream.buffer, stream.byteOffset, stream.byteLength)
  const utf16 = new TextDecoder('utf-16le', { fatal: false })
  const latin1 = new TextDecoder('windows-1252', { fatal: false })

  const listSlides: string[][] = []
  const containerSlides: string[][] = []
  let activeListSlide: string[] | null = null

  function walkRecords(start: number, end: number, currentSlideTexts: string[] | null, inSlideList: boolean): void {
    let pos = start
    while (pos + 8 <= end) {
      const verInst = dv.getUint16(pos, true)
      const recVer = verInst & 0x0f
      const recInst = verInst >>> 4
      const recType = dv.getUint16(pos + 2, true)
      const recLen = dv.getUint32(pos + 4, true)
      const bodyStart = pos + 8
      const bodyEnd = Math.min(end, bodyStart + recLen)
      if (bodyEnd < bodyStart) break

      if (recVer === 0x0f) {
        if (recType === 0x0ff0 && recInst === 0) {
          activeListSlide = null
          walkRecords(bodyStart, bodyEnd, null, true)
        } else if (recType === 0x03ee) {
          const bucket: string[] = []
          walkRecords(bodyStart, bodyEnd, bucket, false)
          if (bucket.length > 0) containerSlides.push(bucket)
        } else {
          walkRecords(bodyStart, bodyEnd, currentSlideTexts, inSlideList)
        }
      } else {
        if (inSlideList && recType === 0x03f3) {
          activeListSlide = []
          listSlides.push(activeListSlide)
        } else if (recType === 0x0fa0 || recType === 0x0fa8) {
          const text = (
            recType === 0x0fa0
              ? utf16.decode(stream.subarray(bodyStart, bodyEnd))
              : latin1.decode(stream.subarray(bodyStart, bodyEnd))
          )
            .replace(/\r/g, '\n')
            .replace(/[\x00-\x08\x0b\x0c\x0e-\x1f]/g, '')
            .trim()
          if (text) {
            if (inSlideList && activeListSlide) {
              activeListSlide.push(...text.split('\n').map((s) => s.trim()).filter(Boolean))
            } else if (currentSlideTexts) {
              currentSlideTexts.push(...text.split('\n').map((s) => s.trim()).filter(Boolean))
            }
          }
        }
      }

      if (bodyEnd <= pos) break
      pos = bodyEnd
    }
  }

  walkRecords(0, stream.byteLength, null, false)

  const chosen = listSlides.some((s) => s.length > 0) ? listSlides : containerSlides
  const nonEmpty = chosen.filter((lines) => lines.length > 0)
  if (nonEmpty.length === 0) {
    throw new Error('未能从该 .ppt 文件中提取到幻灯片文本')
  }

  return nonEmpty.map((lines, idx) => ({
    index: idx + 1,
    title: lines[0] ?? `第 ${idx + 1} 页`,
    paragraphs: lines.slice(1),
  }))
}
