export interface ExcelSheetView {
  name: string
  rows: string[][]
  colCount: number
}

function formatCellValue(cell: unknown): string {
  if (cell === null || cell === undefined) return ''
  if (cell instanceof Date) return cell.toLocaleString('zh-CN')
  if (typeof cell === 'object') {
    return JSON.stringify(cell)
  }
  return String(cell)
}

/**
 * 解析电子表格字节为规范化二维文本工作表列表（可在主线程与 Worker 共用）。
 */
export function parseWorkbookToSheets(
  XLSX: typeof import('xlsx'),
  buffer: ArrayBuffer,
): ExcelSheetView[] {
  const wb = XLSX.read(buffer, { type: 'array', cellDates: true })
  if (!wb.SheetNames.length) return []
  return wb.SheetNames.map((sheetName) => {
    const ws = wb.Sheets[sheetName]
    const raw = XLSX.utils.sheet_to_json<unknown[]>(ws, { header: 1, defval: '' })
    const rows = raw.map((row) => (Array.isArray(row) ? row.map(formatCellValue) : []))
    let colCount = 0
    for (const row of rows) {
      if (row.length > colCount) colCount = row.length
    }
    return { name: sheetName, rows, colCount }
  })
}
