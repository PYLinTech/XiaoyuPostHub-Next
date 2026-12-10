import { unzipSync, zipSync } from 'fflate'
import { probeImageHeaderDimensions, toArrayBuffer, toArrayBufferBytes } from '@/lib/binary'

interface IndexedDocxImage {
  idx: number
  contentType: string
  buffer: ArrayBuffer
}

interface ReferencedMedia {
  idx: number
  mediaPath: string
  contentType: string
}

type DocxWorkerRequest =
  | { type: 'render'; id: number; buffer: ArrayBuffer }
  | { type: 'cancel'; id: number }
  | { type: 'extract-original'; id: number; reqId: number; idx: number }
  | { type: 'release'; id: number }

type DocxWorkerResponse =
  | {
      type: 'html'
      id: number
      html: string
      imageCount: number
      inlineImages: IndexedDocxImage[]
    }
  | {
      type: 'image'
      id: number
      idx: number
      contentType: string
      buffer: ArrayBuffer
    }
  | {
      type: 'original'
      id: number
      reqId: number
      ok: true
      contentType: string
      buffer: ArrayBuffer
    }
  | { type: 'original'; id: number; reqId: number; ok: false }
  | { type: 'done'; id: number }
  | { type: 'error'; id: number; error: string }

const TRANSPARENT_PIXEL =
  'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7'
const DOWNSCALE_BYTE_THRESHOLD = 1.5 * 1024 * 1024
const MAX_PREVIEW_IMG_WIDTH = 1600
const MAX_PREVIEW_IMG_HEIGHT = 4096
const SKIP_DOWNSCALE_MIMES = new Set(['image/svg+xml', 'image/gif'])

const workerScope = self as unknown as {
  onmessage: ((event: MessageEvent<DocxWorkerRequest>) => void) | null
  postMessage(message: unknown, transfer?: Transferable[]): void
}

type MammothApi = (typeof import('mammoth/mammoth.browser.min.js'))['default']

let mammothPromise: Promise<MammothApi> | null = null
let activeJobId = 0
let activeArchive: {
  id: number
  bytes: Uint8Array
  idxToMedia: Map<number, { mediaPath: string; contentType: string }>
} | null = null

const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder()

function getMammoth(): Promise<MammothApi> {
  if (!mammothPromise) {
    mammothPromise = import('mammoth/mammoth.browser.min.js')
      .then((mammothMod) => {
        const candidates: unknown[] = [
          mammothMod.default,
          mammothMod,
          (globalThis as unknown as { mammoth?: unknown }).mammoth,
        ]
        const api = candidates.find(
          (c): c is MammothApi =>
            Boolean(c) && typeof (c as { convertToHtml?: unknown }).convertToHtml === 'function',
        )
        if (!api) {
          throw new Error('Word 解析器初始化失败')
        }
        return api
      })
      .catch((err) => {
        mammothPromise = null
        throw err
      })
  }
  return mammothPromise
}

function toUint8Array(raw: unknown): Uint8Array {
  if (raw instanceof Uint8Array) return raw
  if (raw instanceof ArrayBuffer) return new Uint8Array(raw)
  if (ArrayBuffer.isView(raw)) {
    return new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength)
  }
  return new Uint8Array(raw as ArrayLike<number>)
}

function isMediaEntry(name: string): boolean {
  return !name.endsWith('/') && /(?:^|\/)media\//i.test(name)
}

function isUnusedHeavyEntry(name: string): boolean {
  return /(?:^|\/)fonts\//i.test(name) || /^docProps\/thumbnail\./i.test(name)
}

async function encodeCanvasPreview(canvas: OffscreenCanvas): Promise<Blob> {
  try {
    return await canvas.convertToBlob({ type: 'image/webp', quality: 0.86 })
  } catch {
    return await canvas.convertToBlob({ type: 'image/jpeg', quality: 0.86 })
  }
}

async function optimizeImageForPreview(
  bytes: Uint8Array,
  contentType: string,
): Promise<{ contentType: string; buffer: ArrayBuffer }> {
  const normalizedMime = contentType.toLowerCase()
  if (
    SKIP_DOWNSCALE_MIMES.has(normalizedMime) ||
    typeof createImageBitmap !== 'function' ||
    typeof OffscreenCanvas === 'undefined'
  ) {
    return { contentType, buffer: toArrayBuffer(bytes) }
  }

  const dims = probeImageHeaderDimensions(bytes, false)
  const needsDownscale =
    bytes.byteLength > DOWNSCALE_BYTE_THRESHOLD ||
    (dims !== null && (dims.width > MAX_PREVIEW_IMG_WIDTH || dims.height > MAX_PREVIEW_IMG_HEIGHT))

  if (!needsDownscale) {
    return { contentType, buffer: toArrayBuffer(bytes) }
  }

  let bitmap: ImageBitmap | null = null
  try {
    const rawBlob = new Blob([toArrayBufferBytes(bytes)], { type: contentType })
    let scaled = false

    if (dims && (dims.width > MAX_PREVIEW_IMG_WIDTH || dims.height > MAX_PREVIEW_IMG_HEIGHT)) {
      const wScale = MAX_PREVIEW_IMG_WIDTH / dims.width
      const hScale = MAX_PREVIEW_IMG_HEIGHT / dims.height
      const resizeOpts: ImageBitmapOptions =
        wScale <= hScale
          ? { resizeWidth: MAX_PREVIEW_IMG_WIDTH, resizeQuality: 'medium' }
          : { resizeHeight: MAX_PREVIEW_IMG_HEIGHT, resizeQuality: 'medium' }
      bitmap = await createImageBitmap(rawBlob, resizeOpts)
      scaled = true
    } else {
      bitmap = await createImageBitmap(rawBlob)
    }

    const scale = Math.min(1, MAX_PREVIEW_IMG_WIDTH / bitmap.width, MAX_PREVIEW_IMG_HEIGHT / bitmap.height)
    if (scale < 1) scaled = true
    const targetW = Math.max(1, Math.round(bitmap.width * scale))
    const targetH = Math.max(1, Math.round(bitmap.height * scale))

    const canvas = new OffscreenCanvas(targetW, targetH)
    const ctx = canvas.getContext('2d')
    if (!ctx) {
      return { contentType, buffer: toArrayBuffer(bytes) }
    }
    ctx.drawImage(bitmap, 0, 0, targetW, targetH)

    const outBlob = await encodeCanvasPreview(canvas)
    const outBuf = await outBlob.arrayBuffer()
    if (outBuf.byteLength > 0 && (scaled || outBuf.byteLength < bytes.byteLength)) {
      return { contentType: outBlob.type || 'image/webp', buffer: outBuf }
    }
    return { contentType, buffer: toArrayBuffer(bytes) }
  } catch {
    return { contentType, buffer: toArrayBuffer(bytes) }
  } finally {
    bitmap?.close()
  }
}

async function handleRender(id: number, buffer: ArrayBuffer): Promise<void> {
  activeArchive = null
  let zipBytes: Uint8Array | null = new Uint8Array(buffer)
  try {
    const mediaNames: string[] = []
    const xmlFiles = unzipSync(zipBytes, {
      filter: (file) => {
        if (isMediaEntry(file.name)) {
          mediaNames.push(file.name)
          return false
        }
        if (isUnusedHeavyEntry(file.name)) {
          return false
        }
        return true
      },
    })
    if (activeJobId !== id) return

    const mediaNameSet = new Set(mediaNames)
    for (const name of mediaNames) {
      xmlFiles[name] = textEncoder.encode(name)
    }
    const strippedZip = zipSync(xmlFiles, { level: 0 })

    const mammothApi = await getMammoth()
    if (activeJobId !== id) return

    let nextIdx = 0
    const mediaPathToIdx = new Map<string, number>()
    const referencedMedia: ReferencedMedia[] = []
    const inlineImages: IndexedDocxImage[] = []

    const convertImage = mammothApi.images?.imgElement(async (image) => {
      const rawBytes = toUint8Array(await image.readAsArrayBuffer())
      const ct = image.contentType || 'application/octet-stream'
      const maybePath = rawBytes.byteLength <= 512 ? textDecoder.decode(rawBytes) : ''

      let idx: number
      if (maybePath && mediaNameSet.has(maybePath)) {
        const existing = mediaPathToIdx.get(maybePath)
        if (existing !== undefined) {
          idx = existing
        } else {
          idx = nextIdx++
          mediaPathToIdx.set(maybePath, idx)
          referencedMedia.push({ idx, mediaPath: maybePath, contentType: ct })
        }
      } else {
        idx = nextIdx++
        const opt = await optimizeImageForPreview(rawBytes, ct)
        inlineImages.push({ idx, contentType: opt.contentType, buffer: opt.buffer })
      }

      return {
        src: TRANSPARENT_PIXEL,
        'data-xph-img': String(idx),
        class: 'xph-docx-img-pending',
        loading: 'lazy',
        decoding: 'async',
      }
    })

    const res = await mammothApi.convertToHtml(
      { arrayBuffer: toArrayBuffer(strippedZip) },
      convertImage ? { convertImage } : undefined,
    )
    if (activeJobId !== id) return

    const inlineTransfers = Array.from(new Set(inlineImages.map((item) => item.buffer)))
    const htmlReply: DocxWorkerResponse = {
      type: 'html',
      id,
      html: res.value,
      imageCount: nextIdx,
      inlineImages,
    }
    workerScope.postMessage(htmlReply, inlineTransfers)

    if (referencedMedia.length === 0) {
      zipBytes = null
      workerScope.postMessage({ type: 'done', id } satisfies DocxWorkerResponse)
      return
    }

    const idxToMedia = new Map<number, { mediaPath: string; contentType: string }>()
    for (const item of referencedMedia) {
      idxToMedia.set(item.idx, { mediaPath: item.mediaPath, contentType: item.contentType })
    }
    activeArchive = { id, bytes: zipBytes, idxToMedia }

    const neededSet = new Set(referencedMedia.map((m) => m.mediaPath))
    const extracted = unzipSync(zipBytes, {
      filter: (file) => neededSet.has(file.name),
    })
    zipBytes = null

    for (const item of referencedMedia) {
      if (activeJobId !== id) return
      const raw = extracted[item.mediaPath]
      delete extracted[item.mediaPath]
      if (!raw || raw.byteLength === 0) continue

      const out = await optimizeImageForPreview(raw, item.contentType)
      if (activeJobId !== id) return

      const imgReply: DocxWorkerResponse = {
        type: 'image',
        id,
        idx: item.idx,
        contentType: out.contentType,
        buffer: out.buffer,
      }
      workerScope.postMessage(imgReply, [out.buffer])
    }

    if (activeJobId === id) {
      workerScope.postMessage({ type: 'done', id } satisfies DocxWorkerResponse)
    }
  } catch (err) {
    if (activeJobId !== id) return
    activeArchive = null
    zipBytes = null
    const reply: DocxWorkerResponse = {
      type: 'error',
      id,
      error: err instanceof Error ? err.message : String(err),
    }
    workerScope.postMessage(reply)
  }
}

workerScope.onmessage = (event: MessageEvent<DocxWorkerRequest>) => {
  const msg = event.data
  if (!msg) return
  if (msg.type === 'cancel') {
    if (activeJobId === msg.id) {
      activeJobId = 0
    }
    if (activeArchive?.id === msg.id) {
      activeArchive = null
    }
    return
  }
  if (msg.type === 'release') {
    if (activeArchive?.id === msg.id) {
      activeArchive = null
    }
    return
  }
  if (msg.type === 'extract-original') {
    if (!activeArchive || activeArchive.id !== msg.id) {
      workerScope.postMessage({ type: 'original', id: msg.id, reqId: msg.reqId, ok: false } satisfies DocxWorkerResponse)
      return
    }
    const meta = activeArchive.idxToMedia.get(msg.idx)
    if (!meta) {
      workerScope.postMessage({ type: 'original', id: msg.id, reqId: msg.reqId, ok: false } satisfies DocxWorkerResponse)
      return
    }
    try {
      const extracted = unzipSync(activeArchive.bytes, {
        filter: (file) => file.name === meta.mediaPath,
      })
      const raw = extracted[meta.mediaPath]
      if (!raw || raw.byteLength === 0) {
        workerScope.postMessage({ type: 'original', id: msg.id, reqId: msg.reqId, ok: false } satisfies DocxWorkerResponse)
        return
      }
      const outBuf = toArrayBuffer(raw)
      workerScope.postMessage(
        {
          type: 'original',
          id: msg.id,
          reqId: msg.reqId,
          ok: true,
          contentType: meta.contentType,
          buffer: outBuf,
        } satisfies DocxWorkerResponse,
        [outBuf],
      )
    } catch {
      workerScope.postMessage({ type: 'original', id: msg.id, reqId: msg.reqId, ok: false } satisfies DocxWorkerResponse)
    }
    return
  }
  if (msg.type === 'render') {
    activeJobId = msg.id
    void handleRender(msg.id, msg.buffer)
  }
}
