import { ApiError } from '@/api/client'

export function describeError(err: unknown): string {
  if (err instanceof ApiError) {
    const detail = err.detail?.trim()
    if (detail && !err.message.includes(detail)) {
      return `${err.message}：${detail}`
    }
    return err.message
  }
  if (err instanceof Error) {
    return err.message
  }
  return String(err)
}

export function logError(context: string, err: unknown): void {
  if (err instanceof ApiError && err.detail) {
    console.warn(`[${context}] ${err.message} :: ${err.detail}`)
    return
  }
  console.warn(`[${context}]`, err)
}

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 退回至兼容方案
  }
  try {
    const area = document.createElement('textarea')
    area.value = text
    area.setAttribute('readonly', '')
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    area.select()
    const ok = document.execCommand('copy')
    area.remove()
    return ok
  } catch {
    return false
  }
}

export async function copyWithToast(
  text: string,
  successTitle: string,
  toasts: { success: (title: string, msg?: string) => void; error: (title: string, msg?: string) => void },
  errorTitle = '复制失败，请手动复制',
): Promise<boolean> {
  const ok = await copyText(text)
  if (ok) {
    toasts.success(successTitle)
  } else {
    toasts.error(errorTitle)
  }
  return ok
}

export function createRequestGate(): {
  next: () => number
  isLatest: (token: number) => boolean
} {
  let latest = 0
  return {
    next() {
      latest += 1
      return latest
    },
    isLatest(token: number) {
      return token === latest
    },
  }
}
