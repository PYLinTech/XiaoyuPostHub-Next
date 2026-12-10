const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || Number.isNaN(bytes)) {
    return '—'
  }
  if (bytes < 1024) {
    return `${bytes} B`
  }
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < UNITS.length - 1) {
    value /= 1024
    unit += 1
  }
  const digits = value >= 100 ? 0 : value >= 10 ? 1 : 2
  return `${value.toFixed(digits)} ${UNITS[unit]}`
}

export const pad = (n: number): string => String(n).padStart(2, '0')

export function formatTime(unixSeconds: number | undefined | null): string {
  if (!unixSeconds) {
    return '—'
  }
  const date = new Date(unixSeconds * 1000)
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function formatDate(unixSeconds: number | undefined | null): string {
  if (!unixSeconds) {
    return '—'
  }
  const date = new Date(unixSeconds * 1000)
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
}

export function baseName(path: string): string {
  const trimmed = path.replace(/\/+$/, '')
  const index = trimmed.lastIndexOf('/')
  return index >= 0 ? trimmed.slice(index + 1) : trimmed
}

export function formatRelative(unixSeconds: number | undefined | null): string {
  if (!unixSeconds) {
    return '—'
  }
  const diff = Math.floor(Date.now() / 1000) - unixSeconds
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  if (diff < 86400 * 7) return `${Math.floor(diff / 86400)} 天前`
  return formatDate(unixSeconds)
}

export function parentPath(path: string): string {
  const trimmed = path.replace(/\/+$/, '')
  if (!trimmed || trimmed === '/') {
    return '/'
  }
  const index = trimmed.lastIndexOf('/')
  return index <= 0 ? '/' : trimmed.slice(0, index)
}

export function joinPath(parent: string, name: string): string {
  const cleanName = name.replace(/^\/+|\/+$/g, '')
  if (!cleanName) {
    return parent || '/'
  }
  const cleanParent = (parent || '/').replace(/\/+$/, '')
  return !cleanParent || cleanParent === '/' ? `/${cleanName}` : `${cleanParent}/${cleanName}`
}

export function pathSegments(path: string): Array<{ name: string; path: string }> {
  const parts = path.split('/').filter(Boolean)
  const result: Array<{ name: string; path: string }> = []
  let acc = ''
  for (const part of parts) {
    acc += `/${part}`
    result.push({ name: part, path: acc })
  }
  return result
}
