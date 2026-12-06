export function formatBytes(n: number | undefined | null): string {
  if (!n || n <= 0) return '0 B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 && i > 0 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

export function formatTime(unixSec: number | undefined): string {
  if (!unixSec) return '-'
  const d = new Date(unixSec * 1000)
  return d.toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

export function formatDateFull(unixSec: number | undefined): string {
  if (!unixSec) return '-'
  return new Date(unixSec * 1000).toLocaleString('zh-CN', { hour12: false })
}

export function fileExt(name: string): string {
  const idx = name.lastIndexOf('.')
  return idx >= 0 ? name.slice(idx + 1).toLowerCase() : ''
}

export type FilePreviewKind = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'text' | 'binary'

export function classifyFile(name: string): FilePreviewKind {
  const ext = fileExt(name)
  if (['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg', 'bmp', 'avif'].includes(ext)) return 'image'
  if (['mp4', 'webm', 'mov', 'm4v', 'mkv'].includes(ext)) return 'video'
  if (['mp3', 'wav', 'ogg', 'flac', 'aac', 'm4a'].includes(ext)) return 'audio'
  if (ext === 'pdf') return 'pdf'
  if (['md', 'markdown'].includes(ext)) return 'markdown'
  if (['txt', 'log', 'json', 'yaml', 'yml', 'toml', 'xml', 'csv', 'go', 'ts', 'js', 'vue', 'py', 'sh', 'css', 'html', 'sql', 'ini', 'conf'].includes(ext)) {
    return 'text'
  }
  return 'binary'
}

export function fileIconClass(name: string, isFolder: boolean): { icon: string; color: string } {
  if (isFolder) return { icon: 'ri-folder-fill', color: 'var(--c-accent)' }
  const kind = classifyFile(name)
  switch (kind) {
    case 'image': return { icon: 'ri-image-line', color: 'var(--c-success)' }
    case 'video': return { icon: 'ri-film-line', color: 'var(--c-video)' }
    case 'audio': return { icon: 'ri-music-2-line', color: 'var(--c-audio)' }
    case 'pdf': return { icon: 'ri-file-pdf-2-line', color: 'var(--c-danger)' }
    case 'markdown':
    case 'text': return { icon: 'ri-file-code-line', color: 'var(--c-accent)' }
    default: return { icon: 'ri-file-3-line', color: 'var(--c-text-muted)' }
  }
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}
