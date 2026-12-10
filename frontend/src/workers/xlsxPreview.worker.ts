import { parseWorkbookToSheets, type ExcelSheetView } from '@/lib/xlsxCore'

interface XlsxWorkerRequest {
  id: number
  buffer: ArrayBuffer
}

type XlsxWorkerResponse =
  | { id: number; ok: true; sheets: ExcelSheetView[] }
  | { id: number; ok: false; error: string }

const workerScope = self as unknown as {
  onmessage: ((event: MessageEvent<XlsxWorkerRequest>) => void) | null
  postMessage(message: unknown): void
}

type XlsxModule = typeof import('xlsx')
let xlsxPromise: Promise<XlsxModule> | null = null

function getXlsx(): Promise<XlsxModule> {
  if (!xlsxPromise) {
    xlsxPromise = import('xlsx').catch((err) => {
      xlsxPromise = null
      throw err
    })
  }
  return xlsxPromise
}

workerScope.onmessage = (event: MessageEvent<XlsxWorkerRequest>) => {
  const { id, buffer } = event.data
  void (async () => {
    try {
      const XLSX = await getXlsx()
      const sheets = parseWorkbookToSheets(XLSX, buffer)
      workerScope.postMessage({ id, ok: true, sheets } satisfies XlsxWorkerResponse)
    } catch (err) {
      workerScope.postMessage({
        id,
        ok: false,
        error: err instanceof Error ? err.message : String(err),
      } satisfies XlsxWorkerResponse)
    }
  })()
}
