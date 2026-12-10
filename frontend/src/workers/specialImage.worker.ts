import { probeImageHeaderDimensions, toArrayBuffer } from '@/lib/binary'

type SpecialImageWorkerRequest =
  | { type: 'open-decoded'; id: number; ext: 'tif' | 'tiff' | 'psd'; buffer: ArrayBuffer }
  | { type: 'open-raster'; id: number; mimeType: string; buffer: ArrayBuffer }
  | {
      type: 'crop'
      id: number
      reqId: number
      sx: number
      sy: number
      sw: number
      sh: number
      outW: number
      outH: number
    }
  | { type: 'release'; id: number }

type SpecialImageWorkerResponse =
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

type CropRequest = Extract<SpecialImageWorkerRequest, { type: 'crop' }>

type ActiveImageSource =
  | { id: number; kind: 'rgba'; width: number; height: number; rgba: Uint8ClampedArray<ArrayBuffer> }
  | { id: number; kind: 'blob'; width: number; height: number; blob: Blob }

const BASE_MAX_DIM = 2048
const MAX_TILE_DIM = 2400

const workerScope = self as unknown as {
  onmessage: ((event: MessageEvent<SpecialImageWorkerRequest>) => void) | null
  postMessage(message: unknown, transfer?: Transferable[]): void
}

let activeSource: ActiveImageSource | null = null
let latestOpenId = 0
let latestCropReqId = 0
let cropBusy = false
let queuedCrop: CropRequest | null = null

function toClampedArrayBuffer(rgba: ArrayLike<number> | ArrayBufferView): Uint8ClampedArray<ArrayBuffer> {
  if (rgba instanceof Uint8ClampedArray && rgba.buffer instanceof ArrayBuffer) {
    return rgba as Uint8ClampedArray<ArrayBuffer>
  }
  if (ArrayBuffer.isView(rgba) && rgba.buffer instanceof ArrayBuffer) {
    return new Uint8ClampedArray(rgba.buffer, rgba.byteOffset, rgba.byteLength)
  }
  return new Uint8ClampedArray(rgba as ArrayLike<number>)
}

function probeRasterDimensions(bytes: Uint8Array): { width: number; height: number } | null {
  return probeImageHeaderDimensions(bytes, true)
}

async function encodeCanvasBlob(canvas: OffscreenCanvas, quality: number): Promise<Blob> {
  try {
    return await canvas.convertToBlob({ type: 'image/webp', quality })
  } catch {
    return await canvas.convertToBlob({ type: 'image/png' })
  }
}

async function decodeToRawRgba(
  ext: 'tif' | 'tiff' | 'psd',
  buffer: ArrayBuffer,
): Promise<{ width: number; height: number; rgba: Uint8ClampedArray<ArrayBuffer> }> {
  if (ext === 'tif' || ext === 'tiff') {
    const utifMod = await import('utif2')
    const utif =
      (utifMod as unknown as { default?: typeof utifMod }).default ??
      utifMod
    const ifds = utif.decode(buffer)
    if (!ifds.length) {
      throw new Error('未在 TIFF 文件中找到图像帧')
    }
    utif.decodeImage(buffer, ifds[0])
    const rawRgba = utif.toRGBA8(ifds[0])
    return {
      width: ifds[0].width,
      height: ifds[0].height,
      rgba: toClampedArrayBuffer(rawRgba),
    }
  }

  const { default: Psd } = await import('@webtoon/psd')
  const psd = Psd.parse(buffer)
  const composite = await psd.composite()
  return {
    width: psd.width,
    height: psd.height,
    rgba: toClampedArrayBuffer(composite),
  }
}

async function drawImageDataToCanvas(
  rgba: Uint8ClampedArray<ArrayBuffer>,
  sw: number,
  sh: number,
  outW: number,
  outH: number,
  resizeQuality: ResizeQuality,
): Promise<OffscreenCanvas> {
  const imageData = new ImageData(rgba, sw, sh)
  const canvas = new OffscreenCanvas(outW, outH)
  const ctx = canvas.getContext('2d')
  if (!ctx) {
    throw new Error('Worker 无法获取 2D 上下文')
  }
  if (outW !== sw || outH !== sh) {
    if (typeof createImageBitmap === 'function') {
      const bitmap = await createImageBitmap(imageData, {
        resizeWidth: outW,
        resizeHeight: outH,
        resizeQuality,
      })
      try {
        ctx.drawImage(bitmap, 0, 0, outW, outH)
      } finally {
        bitmap.close()
      }
      return canvas
    }
    const srcCanvas = new OffscreenCanvas(sw, sh)
    const srcCtx = srcCanvas.getContext('2d')
    if (!srcCtx) {
      throw new Error('Worker 无法获取 2D 上下文')
    }
    srcCtx.putImageData(imageData, 0, 0)
    ctx.drawImage(srcCanvas, 0, 0, outW, outH)
    return canvas
  }
  ctx.putImageData(imageData, 0, 0)
  return canvas
}

async function handleOpenDecoded(id: number, ext: 'tif' | 'tiff' | 'psd', buffer: ArrayBuffer): Promise<void> {
  activeSource = null
  try {
    const { width, height, rgba } = await decodeToRawRgba(ext, buffer)
    if (latestOpenId !== id) return
    if (width <= 0 || height <= 0) {
      throw new Error('无效图片尺寸')
    }

    const scale = Math.min(1, BASE_MAX_DIM / Math.max(width, height))
    const baseWidth = Math.max(1, Math.round(width * scale))
    const baseHeight = Math.max(1, Math.round(height * scale))
    const canRefine = typeof OffscreenCanvas !== 'undefined' && (width > baseWidth || height > baseHeight)

    if (typeof OffscreenCanvas !== 'undefined') {
      const canvas = await drawImageDataToCanvas(rgba, width, height, baseWidth, baseHeight, 'medium')
      if (latestOpenId !== id) return
      const blob = await encodeCanvasBlob(canvas, 0.88)
      if (latestOpenId !== id) return
      const encoded = await blob.arrayBuffer()
      if (latestOpenId !== id) return
      if (canRefine) {
        activeSource = { id, kind: 'rgba', width, height, rgba }
      }
      const reply: SpecialImageWorkerResponse = {
        type: 'opened',
        id,
        ok: true,
        origWidth: width,
        origHeight: height,
        baseWidth,
        baseHeight,
        canRefine,
        baseKind: 'encoded',
        mimeType: blob.type || 'image/webp',
        buffer: encoded,
      }
      workerScope.postMessage(reply, [encoded])
      return
    }

    if (latestOpenId !== id) return
    const copy = new Uint8ClampedArray(rgba)
    const reply: SpecialImageWorkerResponse = {
      type: 'opened',
      id,
      ok: true,
      origWidth: width,
      origHeight: height,
      baseWidth: width,
      baseHeight: height,
      canRefine: false,
      baseKind: 'rgba',
      mimeType: 'image/x-rgba',
      buffer: copy.buffer,
    }
    workerScope.postMessage(reply, [copy.buffer])
  } catch (err) {
    if (latestOpenId !== id) return
    activeSource = null
    workerScope.postMessage({
      type: 'opened',
      id,
      ok: false,
      error: err instanceof Error ? err.message : String(err),
    } satisfies SpecialImageWorkerResponse)
  }
}

async function handleOpenRaster(id: number, mimeType: string, buffer: ArrayBuffer): Promise<void> {
  activeSource = null
  let bitmap: ImageBitmap | null = null
  try {
    const bytes = new Uint8Array(buffer)
    const blob = new Blob([bytes], { type: mimeType })
    let dims = probeRasterDimensions(bytes)

    if (!dims && typeof createImageBitmap === 'function') {
      bitmap = await createImageBitmap(blob)
      if (latestOpenId !== id) return
      dims = { width: bitmap.width, height: bitmap.height }
    }

    if (
      !dims ||
      typeof OffscreenCanvas === 'undefined' ||
      typeof createImageBitmap !== 'function' ||
      Math.max(dims.width, dims.height) <= BASE_MAX_DIM
    ) {
      if (latestOpenId !== id) return
      const origWidth = dims?.width ?? 0
      const origHeight = dims?.height ?? 0
      const outBuf = toArrayBuffer(bytes)
      workerScope.postMessage(
        {
          type: 'opened',
          id,
          ok: true,
          origWidth,
          origHeight,
          baseWidth: origWidth,
          baseHeight: origHeight,
          canRefine: false,
          baseKind: 'encoded',
          mimeType,
          buffer: outBuf,
        } satisfies SpecialImageWorkerResponse,
        [outBuf],
      )
      return
    }

    const scale = Math.min(1, BASE_MAX_DIM / Math.max(dims.width, dims.height))
    const baseWidth = Math.max(1, Math.round(dims.width * scale))
    const baseHeight = Math.max(1, Math.round(dims.height * scale))

    if (!bitmap) {
      const resizeOpts: ImageBitmapOptions =
        dims.width >= dims.height
          ? { resizeWidth: baseWidth, resizeQuality: 'medium' }
          : { resizeHeight: baseHeight, resizeQuality: 'medium' }
      bitmap = await createImageBitmap(blob, resizeOpts)
      if (latestOpenId !== id) return
    }

    const canvas = new OffscreenCanvas(baseWidth, baseHeight)
    const ctx = canvas.getContext('2d')
    if (!ctx) {
      throw new Error('Worker 无法获取 2D 上下文')
    }
    ctx.drawImage(bitmap, 0, 0, baseWidth, baseHeight)
    const outBlob = await encodeCanvasBlob(canvas, 0.88)
    if (latestOpenId !== id) return
    const encoded = await outBlob.arrayBuffer()
    if (latestOpenId !== id) return

    activeSource = {
      id,
      kind: 'blob',
      width: dims.width,
      height: dims.height,
      blob,
    }

    workerScope.postMessage(
      {
        type: 'opened',
        id,
        ok: true,
        origWidth: dims.width,
        origHeight: dims.height,
        baseWidth,
        baseHeight,
        canRefine: true,
        baseKind: 'encoded',
        mimeType: outBlob.type || 'image/webp',
        buffer: encoded,
      } satisfies SpecialImageWorkerResponse,
      [encoded],
    )
  } catch (err) {
    if (latestOpenId !== id) return
    activeSource = null
    workerScope.postMessage({
      type: 'opened',
      id,
      ok: false,
      error: err instanceof Error ? err.message : String(err),
    } satisfies SpecialImageWorkerResponse)
  } finally {
    bitmap?.close()
  }
}

async function handleCrop(req: CropRequest): Promise<void> {
  const { id, reqId } = req
  const src = activeSource
  if (!src || src.id !== id || typeof OffscreenCanvas === 'undefined' || latestCropReqId !== reqId) {
    workerScope.postMessage({
      type: 'cropped',
      id,
      reqId,
      ok: false,
      error: '原图缓存不可用',
    } satisfies SpecialImageWorkerResponse)
    return
  }

  let bitmap: ImageBitmap | null = null
  try {
    const sx = Math.max(0, Math.min(src.width - 1, Math.floor(req.sx)))
    const sy = Math.max(0, Math.min(src.height - 1, Math.floor(req.sy)))
    const sw = Math.max(1, Math.min(src.width - sx, Math.ceil(req.sw)))
    const sh = Math.max(1, Math.min(src.height - sy, Math.ceil(req.sh)))

    const maxOutScale = Math.min(1, MAX_TILE_DIM / Math.max(1, req.outW, req.outH))
    const outW = Math.max(1, Math.min(sw, Math.round(req.outW * maxOutScale)))
    const outH = Math.max(1, Math.min(sh, Math.round(req.outH * maxOutScale)))

    let canvas: OffscreenCanvas
    if (src.kind === 'rgba') {
      const cropRgba = new Uint8ClampedArray(sw * sh * 4)
      const rowBytes = sw * 4
      const stride = src.width * 4
      for (let row = 0; row < sh; row++) {
        const srcStart = (sy + row) * stride + sx * 4
        cropRgba.set(src.rgba.subarray(srcStart, srcStart + rowBytes), row * rowBytes)
      }
      canvas = await drawImageDataToCanvas(cropRgba, sw, sh, outW, outH, 'high')
    } else {
      bitmap = await createImageBitmap(src.blob, sx, sy, sw, sh, {
        resizeWidth: outW,
        resizeHeight: outH,
        resizeQuality: 'high',
      })
      if (latestCropReqId !== reqId || activeSource?.id !== id) {
        workerScope.postMessage({ type: 'cropped', id, reqId, ok: false, error: '已过期' } satisfies SpecialImageWorkerResponse)
        return
      }
      canvas = new OffscreenCanvas(outW, outH)
      const ctx = canvas.getContext('2d')
      if (!ctx) {
        throw new Error('Worker 无法获取 2D 上下文')
      }
      ctx.drawImage(bitmap, 0, 0, outW, outH)
    }

    if (latestCropReqId !== reqId || activeSource?.id !== id) {
      workerScope.postMessage({ type: 'cropped', id, reqId, ok: false, error: '已过期' } satisfies SpecialImageWorkerResponse)
      return
    }
    const outBlob = await encodeCanvasBlob(canvas, 0.92)
    if (latestCropReqId !== reqId || activeSource?.id !== id) {
      workerScope.postMessage({ type: 'cropped', id, reqId, ok: false, error: '已过期' } satisfies SpecialImageWorkerResponse)
      return
    }
    const encoded = await outBlob.arrayBuffer()
    workerScope.postMessage(
      {
        type: 'cropped',
        id,
        reqId,
        ok: true,
        sx,
        sy,
        sw,
        sh,
        outW,
        outH,
        mimeType: outBlob.type || 'image/webp',
        buffer: encoded,
      } satisfies SpecialImageWorkerResponse,
      [encoded],
    )
  } catch (err) {
    workerScope.postMessage({
      type: 'cropped',
      id,
      reqId,
      ok: false,
      error: err instanceof Error ? err.message : String(err),
    } satisfies SpecialImageWorkerResponse)
  } finally {
    bitmap?.close()
  }
}

async function drainCropQueue(): Promise<void> {
  if (cropBusy) return
  cropBusy = true
  try {
    while (queuedCrop) {
      const next = queuedCrop
      queuedCrop = null
      await handleCrop(next)
    }
  } finally {
    cropBusy = false
  }
}

function cancelQueuedCrop(): void {
  if (!queuedCrop) return
  const cancelled = queuedCrop
  queuedCrop = null
  workerScope.postMessage({ type: 'crop-cancelled', id: cancelled.id, reqId: cancelled.reqId })
}

workerScope.onmessage = (event: MessageEvent<SpecialImageWorkerRequest>) => {
  const msg = event.data
  if (!msg) return
  if (msg.type === 'release') {
    if (latestOpenId === msg.id) {
      latestOpenId = 0
    }
    if (activeSource?.id === msg.id) {
      activeSource = null
    }
    if (queuedCrop?.id === msg.id) {
      cancelQueuedCrop()
    }
    return
  }
  if (msg.type === 'open-decoded') {
    latestOpenId = msg.id
    cancelQueuedCrop()
    void handleOpenDecoded(msg.id, msg.ext, msg.buffer)
    return
  }
  if (msg.type === 'open-raster') {
    latestOpenId = msg.id
    cancelQueuedCrop()
    void handleOpenRaster(msg.id, msg.mimeType, msg.buffer)
    return
  }
  if (msg.type === 'crop') {
    cancelQueuedCrop()
    latestCropReqId = msg.reqId
    queuedCrop = msg
    void drainCropQueue()
  }
}
