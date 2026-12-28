import type { UnitOption } from '@/components/ui/SizeUnitInput.vue'
import { escapeHtml } from '@/lib/html'

export type DirectLinkSnippetKind = 'markdown' | 'html' | 'curl'

export const DIRECT_IP_LIMIT_UNIT_BYTES = {
  KB: 1024,
  MB: 1024 ** 2,
  GB: 1024 ** 3,
  TB: 1024 ** 4,
} as const

export type DirectIpLimitUnit = keyof typeof DIRECT_IP_LIMIT_UNIT_BYTES | 'unlimited'

export const DIRECT_IP_LIMIT_UNITS: UnitOption[] = [
  { value: 'unlimited', label: '不限制', unlimited: true },
  { value: 'KB', label: 'KB/日' },
  { value: 'MB', label: 'MB/日' },
  { value: 'GB', label: 'GB/日' },
  { value: 'TB', label: 'TB/日' },
]

export function decodeDirectIpLimitBytes(raw: number | null | undefined): {
  unit: DirectIpLimitUnit
  amount: string
} {
  if (!raw || raw <= 0) return { unit: 'unlimited', amount: '' }
  const units: Array<keyof typeof DIRECT_IP_LIMIT_UNIT_BYTES> = ['TB', 'GB', 'MB', 'KB']
  for (const unit of units) {
    const scale = DIRECT_IP_LIMIT_UNIT_BYTES[unit]
    if (raw % scale === 0) {
      return { unit, amount: String(raw / scale) }
    }
  }
  const mb = raw / DIRECT_IP_LIMIT_UNIT_BYTES.MB
  if (mb >= 1) {
    return { unit: 'MB', amount: String(Number(mb.toFixed(2))) }
  }
  return { unit: 'KB', amount: String(Number((raw / DIRECT_IP_LIMIT_UNIT_BYTES.KB).toFixed(2))) }
}

export function encodeDirectIpLimitBytes(
  unit: DirectIpLimitUnit,
  rawAmount: string,
): { ok: true; bytes: number } | { ok: false; error: string } {
  if (unit === 'unlimited') return { ok: true, bytes: 0 }
  const trimmed = rawAmount.trim()
  const num = Number(trimmed)
  if (!trimmed || !Number.isFinite(num) || num <= 0) {
    return { ok: false, error: '请填写大于 0 的单 IP 每日流量上限' }
  }
  const bytes = Math.round(num * DIRECT_IP_LIMIT_UNIT_BYTES[unit])
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return { ok: false, error: '单 IP 每日流量上限必须大于 0' }
  }
  return { ok: true, bytes }
}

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
