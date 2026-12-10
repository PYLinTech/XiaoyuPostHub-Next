import { extensionOf } from '@/lib/filekind'

export interface TileCropRequest {
  sx: number
  sy: number
  sw: number
  sh: number
  outW: number
  outH: number
}

export interface HighResTile {
  sx: number
  sy: number
  sw: number
  sh: number
  outW: number
  outH: number
  blobUrl: string
  revoke: () => void
}

export interface ImageTileProvider {
  origWidth: number
  origHeight: number
  baseWidth: number
  baseHeight: number
  baseUrl: string
  canRefine: boolean
  renderRegion(req: TileCropRequest, signal?: AbortSignal): Promise<HighResTile | null>
  dispose(): void
}

type WorkerOpenedMsg =
  | {
      type: 'opened'
      id: number
      ok: true
      origWidth: number
      origHeight: number
      baseWidth: number
      baseHeight: number
      canRefine: boolean
      baseKind: 'encoded' | 'rgba'
      mimeType: string
      buffer: ArrayBuffer
    }
  | { type: 'opened'; id: number; ok: false; error: string }

type WorkerCroppedMsg =
  | {
      type: 'cropped'
      id: number
      reqId: number
      ok: true
      sx: number
      sy: number
      sw: number
      sh: number
      outW: number
      outH: number
      mimeType: string
      buffer: ArrayBuffer
    }
  | { type: 'cropped'; id: number; reqId: number; ok: false; error: string }
  | { type: 'crop-cancelled'; id: number; reqId: number }

type SpecialImageWorkerResponse = WorkerOpenedMsg | WorkerCroppedMsg

interface PendingOpenJob {
  id: number
  settled: boolean
  resolve: (msg: Extract<WorkerOpenedMsg, { ok: true }>) => void
  reject: (err: unknown) => void
  cleanupSignal: () => void
}

interface PendingCropJob {
  id: number
  reqId: number
  settled: boolean
  req: TileCropRequest
  resolve: (tile: HighResTile | null) => void
  reject: (err: unknown) => void
  cleanupSignal: () => void
}

const MAX_STATIC_PREVIEW_DIM = 2048
const LARGE_HEIC_JPEG_THRESHOLD = 2 * 1024 * 1024

let openSeq = 0
let cropSeq = 0
let sharedWorker: Worker | null = null
let pendingOpen: PendingOpenJob | null = null
const pendingCrops = new Map<number, PendingCropJob>()

function failAllPending(err: Error): void {
  if (pendingOpen && !pendingOpen.settled) {
    pendingOpen.settled = true
    const target = pendingOpen
    pendingOpen = null
    target.cleanupSignal()
    target.reject(err)
  }
  for (const job of pendingCrops.values()) {
    if (!job.settled) {
      job.settled = true
      job.cleanupSignal()
      job.reject(err)
    }
  }
  pendingCrops.clear()
}

function getOrCreateWorker(): Worker {
  if (!sharedWorker) {
    sharedWorker = new Worker(new URL('../workers/specialImage.worker.ts', import.meta.url), {
      type: 'module',
    })
    sharedWorker.onmessage = (event: MessageEvent<SpecialImageWorkerResponse>) => {
      const msg = event.data
      if (!msg) return

      if (msg.type === 'opened') {
        const job = pendingOpen
        if (!job || msg.id !== job.id || job.settled) return
        job.settled = true
        pendingOpen = null
        job.cleanupSignal()
        if (msg.ok) {
          job.resolve(msg)
        } else {
          job.reject(new Error(msg.error || '图片解码失败'))
        }
        return
      }

      if (msg.type === 'crop-cancelled') {
        const job = pendingCrops.get(msg.reqId)
        if (!job || job.id !== msg.id || job.settled) return
        job.settled = true
        pendingCrops.delete(msg.reqId)
        job.cleanupSignal()
        job.resolve(null)
        return
      }

      if (msg.type === 'cropped') {
        const job = pendingCrops.get(msg.reqId)
        if (!job || job.id !== msg.id || job.settled) return
        job.settled = true
        pendingCrops.delete(msg.reqId)
        job.cleanupSignal()
        if (!msg.ok) {
          job.resolve(null)
          return
        }
        const blobUrl = URL.createObjectURL(new Blob([msg.buffer], { type: msg.mimeType }))
        job.resolve({
          sx: msg.sx,
          sy: msg.sy,
          sw: msg.sw,
          sh: msg.sh,
          outW: msg.outW,
          outH: msg.outH,
          blobUrl,
          revoke: () => URL.revokeObjectURL(blobUrl),
        })
      }
    }
    sharedWorker.onerror = (err) => {
      const worker = sharedWorker
      sharedWorker = null
      worker?.terminate()
      failAllPending(new Error(err.message || '图片解码线程异常'))
    }
  }
  return sharedWorker
}

async function rgbaToStaticBlobUrl(
  rgba: Uint8ClampedArray,
  width: number,
  height: number,
): Promise<{ blobUrl: string; baseWidth: number; baseHeight: number }> {
  if (width <= 0 || height <= 0) {
    throw new Error('无效图片尺寸')
  }
  const normalized =
    rgba.buffer instanceof ArrayBuffer
      ? (rgba as Uint8ClampedArray<ArrayBuffer>)
      : new Uint8ClampedArray(rgba)

  const scale = Math.min(1, MAX_STATIC_PREVIEW_DIM / Math.max(width, height))
  const targetW = Math.max(1, Math.round(width * scale))
  const targetH = Math.max(1, Math.round(height * scale))

  const canvas = document.createElement('canvas')
  canvas.width = targetW
  canvas.height = targetH
  const ctx = canvas.getContext('2d')
  if (!ctx) {
    throw new Error('浏览器不支持 Canvas 2D 渲染')
  }

  const imageData = new ImageData(normalized, width, height)
  if (scale < 1) {
    const srcCanvas = document.createElement('canvas')
    srcCanvas.width = width
    srcCanvas.height = height
    const srcCtx = srcCanvas.getContext('2d')
    if (!srcCtx) {
      throw new Error('浏览器不支持 Canvas 2D 渲染')
    }
    srcCtx.putImageData(imageData, 0, 0)
    ctx.drawImage(srcCanvas, 0, 0, targetW, targetH)
  } else {
    ctx.putImageData(imageData, 0, 0)
  }

  const blob = await new Promise<Blob>((resolve, reject) => {
    canvas.toBlob(
      (webpOut) => {
        if (webpOut) {
          resolve(webpOut)
          return
        }
        canvas.toBlob((pngOut) => {
          if (pngOut) resolve(pngOut)
          else reject(new Error('图片编码失败'))
        }, 'image/png')
      },
      'image/webp',
      0.9,
    )
  })
  return {
    blobUrl: URL.createObjectURL(blob),
    baseWidth: targetW,
    baseHeight: targetH,
  }
}

function makeStaticProvider(blobUrl: string, width = 0, height = 0): ImageTileProvider {
  let disposed = false
  return {
    origWidth: width,
    origHeight: height,
    baseWidth: width,
    baseHeight: height,
    baseUrl: blobUrl,
    canRefine: false,
    renderRegion: async () => null,
    dispose: () => {
      if (disposed) return
      disposed = true
      URL.revokeObjectURL(blobUrl)
    },
  }
}

function buildWorkerProvider(
  id: number,
  opened: Extract<WorkerOpenedMsg, { ok: true }>,
  baseUrl: string,
): ImageTileProvider {
  let disposed = false

  const provider: ImageTileProvider = {
    origWidth: opened.origWidth,
    origHeight: opened.origHeight,
    baseWidth: opened.baseWidth,
    baseHeight: opened.baseHeight,
    baseUrl,
    canRefine: opened.canRefine,
    renderRegion: (req, signal) => {
      if (disposed || !opened.canRefine || !sharedWorker) {
        return Promise.resolve(null)
      }
      if (signal?.aborted) {
        return Promise.reject(new DOMException('已取消', 'AbortError'))
      }
      const reqId = ++cropSeq
      return new Promise<HighResTile | null>((resolve, reject) => {
        const onAbort = () => {
          if (job.settled) return
          job.settled = true
          pendingCrops.delete(reqId)
          job.cleanupSignal()
          reject(new DOMException('已取消', 'AbortError'))
        }
        const job: PendingCropJob = {
          id,
          reqId,
          settled: false,
          req,
          resolve,
          reject,
          cleanupSignal: () => {
            signal?.removeEventListener('abort', onAbort)
          },
        }
        pendingCrops.set(reqId, job)
        signal?.addEventListener('abort', onAbort, { once: true })
        sharedWorker!.postMessage({
          type: 'crop',
          id,
          reqId,
          sx: req.sx,
          sy: req.sy,
          sw: req.sw,
          sh: req.sh,
          outW: req.outW,
          outH: req.outH,
        })
      })
    },
    dispose: () => {
      if (disposed) return
      disposed = true
      URL.revokeObjectURL(baseUrl)
      for (const [reqId, job] of pendingCrops) {
        if (job.id === id && !job.settled) {
          job.settled = true
          pendingCrops.delete(reqId)
          job.cleanupSignal()
          job.resolve(null)
        }
      }
      sharedWorker?.postMessage({ type: 'release', id })
    },
  }
  return provider
}

async function openInWorker(
  payload:
    | { type: 'open-decoded'; ext: 'tif' | 'tiff' | 'psd'; buffer: ArrayBuffer }
    | { type: 'open-raster'; mimeType: string; buffer: ArrayBuffer },
  signal?: AbortSignal,
): Promise<ImageTileProvider> {
  if (signal?.aborted) {
    throw new DOMException('已取消', 'AbortError')
  }
  if (pendingOpen && !pendingOpen.settled) {
    const prev = pendingOpen
    prev.settled = true
    pendingOpen = null
    prev.cleanupSignal()
    sharedWorker?.postMessage({ type: 'release', id: prev.id })
    prev.reject(new DOMException('已取消', 'AbortError'))
  }
  for (const [reqId, job] of pendingCrops) {
    if (!job.settled) {
      job.settled = true
      pendingCrops.delete(reqId)
      job.cleanupSignal()
      job.resolve(null)
    }
  }

  const id = ++openSeq
  const worker = getOrCreateWorker()
  const opened = await new Promise<Extract<WorkerOpenedMsg, { ok: true }>>((resolve, reject) => {
    const onAbort = () => {
      if (job.settled) return
      job.settled = true
      if (pendingOpen === job) pendingOpen = null
      job.cleanupSignal()
      worker.postMessage({ type: 'release', id })
      reject(new DOMException('已取消', 'AbortError'))
    }
    const job: PendingOpenJob = {
      id,
      settled: false,
      resolve,
      reject,
      cleanupSignal: () => {
        signal?.removeEventListener('abort', onAbort)
      },
    }
    pendingOpen = job
    signal?.addEventListener('abort', onAbort, { once: true })
    worker.postMessage({ ...payload, id }, [payload.buffer])
  })

  if (opened.baseKind === 'rgba') {
    const out = await rgbaToStaticBlobUrl(
      new Uint8ClampedArray(opened.buffer),
      opened.origWidth,
      opened.origHeight,
    )
    return makeStaticProvider(out.blobUrl, out.baseWidth, out.baseHeight)
  }

  const baseUrl = URL.createObjectURL(new Blob([opened.buffer], { type: opened.mimeType }))
  return buildWorkerProvider(id, opened, baseUrl)
}

export async function openRasterTileProvider(
  buffer: ArrayBuffer,
  mimeType: string,
  signal?: AbortSignal,
): Promise<ImageTileProvider> {
  if (signal?.aborted) {
    throw new DOMException('已取消', 'AbortError')
  }
  return openInWorker({ type: 'open-raster', mimeType, buffer }, signal)
}

export async function decodeSpecialImage(
  buffer: ArrayBuffer,
  fileName: string,
  signal?: AbortSignal,
): Promise<ImageTileProvider> {
  if (signal?.aborted) {
    throw new DOMException('已取消', 'AbortError')
  }
  const ext = extensionOf(fileName)

  if (ext === 'heic' || ext === 'heif') {
    const { heicTo } = await import('heic-to')
    if (signal?.aborted) {
      throw new DOMException('已取消', 'AbortError')
    }
    const outBlob = await heicTo({
      blob: new Blob([buffer], { type: ext === 'heif' ? 'image/heif' : 'image/heic' }),
      type: 'image/jpeg',
      quality: 0.9,
    })
    if (signal?.aborted) {
      throw new DOMException('已取消', 'AbortError')
    }
    if (outBlob.size > LARGE_HEIC_JPEG_THRESHOLD) {
      const jpegBuf = await outBlob.arrayBuffer()
      return openRasterTileProvider(jpegBuf, outBlob.type || 'image/jpeg', signal)
    }
    return makeStaticProvider(URL.createObjectURL(outBlob))
  }

  if (ext === 'tif' || ext === 'tiff' || ext === 'psd') {
    return openInWorker({ type: 'open-decoded', ext, buffer }, signal)
  }

  throw new Error(`暂不支持该图片格式（.${ext || 'unknown'}）`)
}
