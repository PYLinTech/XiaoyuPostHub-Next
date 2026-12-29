export interface TransferProgressItem {
  id: string
  state: 'active' | 'done' | 'stopped' | 'skipped'
  totalBytes?: number
  transferredBytes: number
}

interface TransferProgress {
  activeSizes: ReadonlyMap<string, number>
  settledBytes: number
  percent: number | null
}

export function summarizeTransferProgress(
  items: readonly TransferProgressItem[],
  previous?: TransferProgress,
): TransferProgress {
  const activeSizes = new Map<string, number>()
  let hasActive = false
  let settledBytes = previous?.settledBytes ?? 0
  let activeTotal = 0
  let activeTransferred = 0

  for (const item of items) {
    if (item.state === 'active') {
      hasActive = true
      const size = item.totalBytes ?? 0
      if (size <= 0 || !Number.isFinite(size)) continue
      activeSizes.set(item.id, size)
      activeTotal += size
      activeTransferred += Math.min(size, Math.max(0, item.transferredBytes))
      continue
    }

    // 已结束的任务留在本轮统计里，清理记录也不会改变正在显示的进度。
    const size = previous?.activeSizes.get(item.id)
    if (size === undefined) continue
    if (item.state === 'done') settledBytes += size
    if (item.state === 'stopped') settledBytes += Math.min(size, Math.max(0, item.transferredBytes))
  }

  const percent = activeTotal > 0
    ? Math.floor((settledBytes + activeTransferred) / (settledBytes + activeTotal) * 100)
    : null
  return { activeSizes, settledBytes: hasActive ? settledBytes : 0, percent }
}
