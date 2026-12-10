import { hasWebCrypto } from '@/crypto/clientkey'

let registerPromise: Promise<ServiceWorkerRegistration | null> | null = null

export function ensureServiceWorker(): Promise<ServiceWorkerRegistration | null> {
  if (typeof navigator === 'undefined' || !('serviceWorker' in navigator) || !hasWebCrypto()) {
    return Promise.resolve(null)
  }
  if (!registerPromise) {
    registerPromise = navigator.serviceWorker
      .register('/xph-sw.js', { scope: '/' })
      .then(async (reg) => {
        await navigator.serviceWorker.ready
        return reg
      })
      .catch(() => {
        registerPromise = null
        return null
      })
  }
  return registerPromise
}

export async function waitForSwController(timeoutMs = 1500): Promise<boolean> {
  if (typeof navigator === 'undefined' || !('serviceWorker' in navigator) || !hasWebCrypto()) {
    return false
  }
  if (navigator.serviceWorker.controller) {
    return true
  }
  const reg = await ensureServiceWorker()
  if (!reg) return false
  if (navigator.serviceWorker.controller) {
    return true
  }
  return new Promise<boolean>((resolve) => {
    let settled = false
    const done = (ok: boolean) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      navigator.serviceWorker.removeEventListener('controllerchange', onChange)
      resolve(ok)
    }
    const onChange = () => {
      if (navigator.serviceWorker.controller) done(true)
    }
    const timer = setTimeout(() => done(Boolean(navigator.serviceWorker.controller)), timeoutMs)
    navigator.serviceWorker.addEventListener('controllerchange', onChange)
  })
}

export async function registerSwStream(params: {
  id: string
  url: string
  rawKey: Uint8Array
  sizePlain: number
  sizeWire: number
  mimeType: string
  fileName?: string
  disposition?: 'inline' | 'attachment'
  expiresAt?: number
  ticketId?: string
  settleUrl?: string
}): Promise<boolean> {
  const controlled = await waitForSwController()
  const controller = navigator.serviceWorker?.controller
  if (!controlled || !controller) return false

  return new Promise<boolean>((resolve) => {
    const ch = new MessageChannel()
    let settled = false
    const finish = (ok: boolean): void => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      ch.port1.onmessage = null
      try {
        ch.port1.close()
      } catch {
        // 忽略关闭端口异常
      }
      resolve(ok)
    }
    const timer = setTimeout(() => finish(false), 1500)
    ch.port1.onmessage = () => finish(true)
    try {
      controller.postMessage(
        {
          type: 'REGISTER_STREAM',
          id: params.id,
          url: params.url,
          rawKey: new Uint8Array(params.rawKey),
          sizePlain: params.sizePlain,
          sizeWire: params.sizeWire,
          mimeType: params.mimeType,
          fileName: params.fileName || '',
          disposition: params.disposition || 'inline',
          expiresAt: params.expiresAt,
          ticketId: params.ticketId || '',
          settleUrl: params.settleUrl || '',
        },
        [ch.port2],
      )
    } catch {
      finish(false)
    }
  })
}

export async function unregisterSwStream(id: string): Promise<void> {
  if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) return
  const reg = await ensureServiceWorker().catch(() => null)
  const target = navigator.serviceWorker.controller || reg?.active
  if (target) {
    target.postMessage({ type: 'UNREGISTER_STREAM', id })
  }
}
