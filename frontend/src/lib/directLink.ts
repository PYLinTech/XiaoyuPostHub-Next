import { escapeHtml } from '@/lib/html'

export type DirectLinkSnippetKind = 'markdown' | 'html' | 'curl'

export function directUrlFor(token: string, origin = window.location.origin): string {
  return `${origin}/d/${encodeURIComponent(token)}`
}

function escapeMarkdownText(raw: string): string {
  return raw.replace(/[\r\n]+/g, ' ').replace(/([\\\[\]()!*_`])/g, '\\$1')
}

function escapeShellDoubleQuoted(raw: string): string {
  return raw.replace(/[\r\n]+/g, ' ').replace(/(["\\$`])/g, '\\$1')
}

export function buildDirectLinkSnippet(
  kind: DirectLinkSnippetKind,
  url: string,
  fileName: string,
  mimeType = '',
): string {
  if (kind === 'markdown') {
    const label = escapeMarkdownText(fileName || 'file')
    return mimeType.startsWith('image/') ? `![${label}](${url})` : `[${label}](${url})`
  }
  if (kind === 'html') {
    const safeUrl = escapeHtml(url)
    const safeName = escapeHtml(fileName || 'download')
    return `<a href="${safeUrl}" download="${safeName}">${safeName}</a>`
  }
  const safeFile = escapeShellDoubleQuoted(fileName || 'download')
  const safeUrl = escapeShellDoubleQuoted(url)
  return `curl -L -o "${safeFile}" "${safeUrl}"`
}
