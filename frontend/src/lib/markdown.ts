import { escapeHtml } from '@/lib/html'

function formatEmphasis(raw: string): string {
  return raw
    .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
    .replace(/(^|[^*])\*([^*\n]+)\*(?!\*)/g, '$1<em>$2</em>')
}

function formatInline(escaped: string): string {
  const protectedSpans: string[] = []
  const stash = (html: string): string => {
    const idx = protectedSpans.push(html) - 1
    return `\u0000SPAN${idx}\u0000`
  }

  let text = escaped.replace(/`([^`\n]+)`/g, (_m, code: string) => stash(`<code>${code}</code>`))
  text = text.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, (_m, label: string, url: string) => {
    return stash(`<a href="${url}" target="_blank" rel="noopener noreferrer">${formatEmphasis(label)}</a>`)
  })
  text = formatEmphasis(text)

  return text.replace(/\u0000SPAN(\d+)\u0000/g, (_m, i: string) => protectedSpans[Number(i)] ?? '')
}

/**
 * 零依赖安全 Markdown 渲染器：先整体转义原始 HTML，仅输出受控标签与 http(s) 链接。
 */
export function renderSafeMarkdown(source: string): string {
  const normalized = (source || '').replace(/\r\n?/g, '\n').trim()
  if (!normalized) return ''

  const lines = normalized.split('\n')
  const out: string[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]

    if (line.trimStart().startsWith('```')) {
      const buf: string[] = []
      i += 1
      while (i < lines.length && !lines[i].trimStart().startsWith('```')) {
        buf.push(escapeHtml(lines[i]))
        i += 1
      }
      if (i < lines.length) i += 1
      out.push(`<pre><code>${buf.join('\n')}</code></pre>`)
      continue
    }

    if (!line.trim()) {
      i += 1
      continue
    }

    const heading = /^(#{1,3})\s+(.*)$/.exec(line)
    if (heading) {
      const level = heading[1].length
      out.push(`<h${level}>${formatInline(escapeHtml(heading[2]))}</h${level}>`)
      i += 1
      continue
    }

    if (/^>\s?/.test(line)) {
      const quoteLines: string[] = []
      while (i < lines.length && /^>\s?/.test(lines[i])) {
        quoteLines.push(formatInline(escapeHtml(lines[i].replace(/^>\s?/, ''))))
        i += 1
      }
      out.push(`<blockquote><p>${quoteLines.join('<br />')}</p></blockquote>`)
      continue
    }

    if (/^[-*+]\s+/.test(line)) {
      const items: string[] = []
      while (i < lines.length && /^[-*+]\s+/.test(lines[i])) {
        items.push(`<li>${formatInline(escapeHtml(lines[i].replace(/^[-*+]\s+/, '')))}</li>`)
        i += 1
      }
      out.push(`<ul>${items.join('')}</ul>`)
      continue
    }

    const para: string[] = []
    while (
      i < lines.length &&
      lines[i].trim() !== '' &&
      !lines[i].trimStart().startsWith('```') &&
      !/^(#{1,3})\s+/.test(lines[i]) &&
      !/^>\s?/.test(lines[i]) &&
      !/^[-*+]\s+/.test(lines[i])
    ) {
      para.push(formatInline(escapeHtml(lines[i])))
      i += 1
    }
    out.push(`<p>${para.join('<br />')}</p>`)
  }

  return out.join('\n')
}
