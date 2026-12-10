import { getSanitizer } from '@/lib/sanitize'

interface IndexedDocxImage {
  idx: number
  contentType: string
  buffer: ArrayBuffer
}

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

export interface RenderedDocx {
  html: string
  imageCount: number
  initialImages: Map<number, string>
  extractOriginalImage: (idx: number) => Promise<{ buffer: ArrayBuffer; contentType: string } | null>
  revoke: () => void
  done: Promise<void>
}

export interface RenderDocxOptions {
  signal?: AbortSignal
  onImage?: (idx: number, blobUrl: string) => void
}

const DOCX_URI_REGEXP =
  /^(?:(?:https?|mailto|tel):|data:image\/gif;base64,|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i

interface ActiveDocxJob {
  id: number
  disposed: boolean
  htmlSettled: boolean
  workerDone: boolean
  done: Promise<void>
  createdUrls: string[]
  onImage?: (idx: number, blobUrl: string) => void
  resolveHtml: (rendered: RenderedDocx) => void
  rejectHtml: (err: unknown) => void
  resolveDone: () => void
  cleanupSignal: () => void
}

let reqSeq = 0
let extractSeq = 0
let sharedWorker: Worker | null = null
let activeJob: ActiveDocxJob | null = null
const pendingOriginals = new Map<
  number,
  { id: number; resolve: (res: { buffer: ArrayBuffer; contentType: string } | null) => void }
>()

function maybeCleanupSignal(job: ActiveDocxJob): void {
  if (job.disposed || (job.htmlSettled && job.workerDone)) {
    job.cleanupSignal()
  }
}

async function sanitizeDocxHtml(rawHtml: string): Promise<string> {
  const DOMPurify = await getSanitizer()
  return DOMPurify.sanitize(rawHtml, {
    ALLOWED_URI_REGEXP: DOCX_URI_REGEXP,
    ADD_ATTR: ['loading', 'decoding', 'data-xph-img'],
  })
}

function getOrCreateWorker(): Worker {
  if (!sharedWorker) {
    sharedWorker = new Worker(new URL('../workers/docxPreview.worker.ts', import.meta.url), {
      type: 'module',
    })
    sharedWorker.onmessage = (event: MessageEvent<DocxWorkerResponse>) => {
      const msg = event.data
      if (!msg) return

      if (msg.type === 'original') {
        const req = pendingOriginals.get(msg.reqId)
        if (!req || req.id !== msg.id) return
        pendingOriginals.delete(msg.reqId)
        if (msg.ok) {
          req.resolve({ buffer: msg.buffer, contentType: msg.contentType })
        } else {
          req.resolve(null)
        }
        return
      }

      const job = activeJob
      if (!job || msg.id !== job.id || job.disposed) return

      if (msg.type === 'html') {
        void (async () => {
          try {
            const sanitized = await sanitizeDocxHtml(msg.html)
            if (job.disposed) return

            const initialImages = new Map<number, string>()
            for (const item of msg.inlineImages) {
              const url = URL.createObjectURL(new Blob([item.buffer], { type: item.contentType }))
              job.createdUrls.push(url)
              initialImages.set(item.idx, url)
            }

            job.htmlSettled = true
            maybeCleanupSignal(job)
            job.resolveHtml({
              html: sanitized,
              imageCount: msg.imageCount,
              initialImages,
              extractOriginalImage: (idx) => requestOriginalImage(job, idx),
              revoke: () => disposeJob(job, true),
              done: job.done,
            })
          } catch (err) {
            disposeJob(job, true)
            if (!job.htmlSettled) {
              job.htmlSettled = true
              job.rejectHtml(err)
            }
          }
        })()
        return
      }

      if (msg.type === 'image') {
        const blobUrl = URL.createObjectURL(new Blob([msg.buffer], { type: msg.contentType }))
        job.createdUrls.push(blobUrl)
        job.onImage?.(msg.idx, blobUrl)
        return
      }

      if (msg.type === 'done') {
        job.workerDone = true
        if (activeJob === job) activeJob = null
        maybeCleanupSignal(job)
        job.resolveDone()
        return
      }

      if (msg.type === 'error') {
        if (activeJob === job) activeJob = null
        job.cleanupSignal()
        if (!job.htmlSettled) {
          job.htmlSettled = true
          job.rejectHtml(new Error(msg.error || 'Word 文档解析失败'))
        }
        job.resolveDone()
      }
    }
    sharedWorker.onerror = (err) => {
      const worker = sharedWorker
      sharedWorker = null
      worker?.terminate()

      for (const [reqId, pending] of pendingOriginals) {
        pendingOriginals.delete(reqId)
        pending.resolve(null)
      }

      const job = activeJob
      if (!job) return
      activeJob = null
      job.cleanupSignal()
      if (!job.htmlSettled) {
        job.htmlSettled = true
        job.rejectHtml(new Error(err.message || 'Word 解析线程异常'))
      }
      job.resolveDone()
    }
  }
  return sharedWorker
}

function requestOriginalImage(
  job: ActiveDocxJob,
  idx: number,
): Promise<{ buffer: ArrayBuffer; contentType: string } | null> {
  if (job.disposed || !sharedWorker) return Promise.resolve(null)
  const reqId = ++extractSeq
  return new Promise((resolve) => {
    pendingOriginals.set(reqId, { id: job.id, resolve })
    sharedWorker!.postMessage({ type: 'extract-original', id: job.id, reqId, idx })
  })
}

function disposeJob(job: ActiveDocxJob, revokeUrls: boolean): void {
  if (!job.disposed) {
    job.disposed = true
    job.cleanupSignal()
    if (activeJob === job) {
      activeJob = null
      sharedWorker?.postMessage({ type: 'cancel', id: job.id })
    }
    job.resolveDone()
  }
  if (revokeUrls) {
    for (const [reqId, pending] of pendingOriginals) {
      if (pending.id === job.id) {
        pendingOriginals.delete(reqId)
        pending.resolve(null)
      }
    }
    sharedWorker?.postMessage({ type: 'release', id: job.id })
    if (job.createdUrls.length > 0) {
      for (const u of job.createdUrls) {
        URL.revokeObjectURL(u)
      }
      job.createdUrls.length = 0
    }
  }
}

export function renderDocxProgressive(
  buffer: ArrayBuffer,
  options: RenderDocxOptions = {},
): Promise<RenderedDocx> {
  const { signal, onImage } = options
  if (signal?.aborted) {
    return Promise.reject(new DOMException('已取消', 'AbortError'))
  }

  if (activeJob) {
    const prev = activeJob
    if (!prev.htmlSettled) {
      prev.htmlSettled = true
      prev.rejectHtml(new DOMException('已取消', 'AbortError'))
    }
    disposeJob(prev, true)
  }

  const id = ++reqSeq
  const worker = getOrCreateWorker()

  return new Promise<RenderedDocx>((resolveHtml, rejectHtml) => {
    let resolveDone!: () => void
    const donePromise = new Promise<void>((res) => {
      resolveDone = res
    })

    const onAbort = () => {
      if (!job.htmlSettled) {
        job.htmlSettled = true
        rejectHtml(new DOMException('已取消', 'AbortError'))
      }
      disposeJob(job, true)
    }

    const job: ActiveDocxJob = {
      id,
      disposed: false,
      htmlSettled: false,
      workerDone: false,
      done: donePromise,
      createdUrls: [],
      onImage,
      resolveHtml,
      rejectHtml,
      resolveDone,
      cleanupSignal: () => {
        signal?.removeEventListener('abort', onAbort)
      },
    }

    activeJob = job
    signal?.addEventListener('abort', onAbort, { once: true })
    worker.postMessage({ type: 'render', id, buffer }, [buffer])
  })
}
