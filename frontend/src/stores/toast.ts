import { reactive } from 'vue'

export interface ToastItem {
  id: number
  kind: 'info' | 'success' | 'error'
  message: string
}

let seq = 1
export const toastState = reactive<{ items: ToastItem[] }>({ items: [] })

export function pushToast(kind: ToastItem['kind'], message: string, durationMs = 3600): void {
  const id = seq++
  toastState.items.push({ id, kind, message })
  setTimeout(() => {
    const idx = toastState.items.findIndex((t) => t.id === id)
    if (idx >= 0) toastState.items.splice(idx, 1)
  }, durationMs)
}

export const toast = {
  info: (msg: string) => pushToast('info', msg),
  success: (msg: string) => pushToast('success', msg),
  error: (msg: string) => pushToast('error', msg, 5000),
}
