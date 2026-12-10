import type { ExcelSheetView } from '@/lib/xlsxCore'

export type { ExcelSheetView } from '@/lib/xlsxCore'

type XlsxWorkerResponse =
  | { id: number; ok: true; sheets: ExcelSheetView[] }
  | { id: number; ok: false; error: string }

interface ActiveXlsxJob {
  id: number
  settled: boolean
  resolve: (sheets: ExcelSheetView[]) => void
  reject: (err: unknown) => void
  cleanupSignal: () => void
}

let reqSeq = 0
let sharedWorker: Worker | null = null
let activeJob: ActiveXlsxJob | null = null

function getOrCreateWorker(): Worker {
  if (!sharedWorker) {
    sharedWorker = new Worker(new URL('../workers/xlsxPreview.worker.ts', import.meta.url), {
      type: 'module',
    })
    sharedWorker.onmessage = (event: MessageEvent<XlsxWorkerResponse>) => {
      const msg = event.data
      const job = activeJob
      if (!msg || !job || msg.id !== job.id || job.settled) return
      job.settled = true
      activeJob = null
      job.cleanupSignal()
      if (msg.ok) {
        job.resolve(msg.sheets)
      } else {
        job.reject(new Error(msg.error || '表格解析失败'))
      }
    }
    sharedWorker.onerror = (err) => {
      const worker = sharedWorker
      sharedWorker = null
      worker?.terminate()

      const job = activeJob
      if (!job || job.settled) return
      job.settled = true
      activeJob = null
      job.cleanupSignal()
      job.reject(new Error(err.message || '表格解析线程异常'))
    }
  }
  return sharedWorker
}

export function parseSpreadsheetInWorker(
  buffer: ArrayBuffer,
  signal?: AbortSignal,
): Promise<ExcelSheetView[]> {
  if (signal?.aborted) {
    return Promise.reject(new DOMException('已取消', 'AbortError'))
  }

  if (activeJob && !activeJob.settled) {
    const prev = activeJob
    prev.settled = true
    activeJob = null
    prev.cleanupSignal()
    prev.reject(new DOMException('已取消', 'AbortError'))
  }

  const id = ++reqSeq
  const worker = getOrCreateWorker()

  return new Promise<ExcelSheetView[]>((resolve, reject) => {
    const onAbort = () => {
      if (job.settled) return
      job.settled = true
      if (activeJob === job) activeJob = null
      job.cleanupSignal()
      reject(new DOMException('已取消', 'AbortError'))
    }

    const job: ActiveXlsxJob = {
      id,
      settled: false,
      resolve,
      reject,
      cleanupSignal: () => {
        signal?.removeEventListener('abort', onAbort)
      },
    }

    activeJob = job
    signal?.addEventListener('abort', onAbort, { once: true })
    worker.postMessage({ id, buffer }, [buffer])
  })
}
