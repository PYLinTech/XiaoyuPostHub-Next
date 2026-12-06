import { hasWebCrypto } from '../crypto/clientkey'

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
      .catch(() => null)
  }
  return registerPromise
}

export async function isSwControlled(): Promise<boolean> {
  const reg = await ensureServiceWorker()
  return Boolean(reg && (navigator.serviceWorker.controller || reg.active))
}

export async function registerSwStream(params: {
  id: string
  url: string
  rawKey: Uint8Array
  sizePlain: number
  sizeWire: number
  mimeType: string
}): Promise<boolean> {
  const reg = await ensureServiceWorker()
  const target = navigator.serviceWorker?.controller || reg?.active
  if (!target) return false

  return new Promise<boolean>((resolve) => {
    const ch = new MessageChannel()
    const timer = setTimeout(() => resolve(false), 1500)
    ch.port1.onmessage = () => {
      clearTimeout(timer)
      resolve(true)
    }
    target.postMessage(
      {
        type: 'REGISTER_STREAM',
        id: params.id,
        url: params.url,
        rawKey: Array.from(params.rawKey),
        sizePlain: params.sizePlain,
        sizeWire: params.sizeWire,
        mimeType: params.mimeType,
      },
      [ch.port2],
    )
  })
}

export async function unregisterSwStream(id: string): Promise<void> {
  const target = navigator.serviceWorker?.controller
  if (target) {
    target.postMessage({ type: 'UNREGISTER_STREAM', id })
  }
}
