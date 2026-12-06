import { reactive } from 'vue'

export type TransferState = 'queued' | 'running' | 'done' | 'error' | 'cancelled'

export interface TransferItem {
  id: string
  direction: 'upload' | 'download'
  name: string
  size: number
  loaded: number
  state: TransferState
  detail?: string
  controller?: AbortController
}

let seq = 1
export const transferState = reactive<{ items: TransferItem[]; collapsed: boolean }>({
  items: [],
  collapsed: false,
})

export function addTransfer(item: Omit<TransferItem, 'id'>): TransferItem {
  const created = reactive({ ...item, id: `tr-${seq++}` })
  transferState.items.unshift(created)
  transferState.collapsed = false
  return created
}

export function cancelTransfer(id: string): void {
  const it = transferState.items.find((x) => x.id === id)
  if (!it) return
  it.controller?.abort()
  if (it.state === 'running' || it.state === 'queued') {
    it.state = 'cancelled'
  }
}

export function clearCompletedTransfers(): void {
  for (let i = transferState.items.length - 1; i >= 0; i--) {
    const s = transferState.items[i].state
    if (s === 'done' || s === 'error' || s === 'cancelled') {
      transferState.items.splice(i, 1)
    }
  }
}
