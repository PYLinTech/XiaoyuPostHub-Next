import { computed, reactive, ref, watch } from 'vue'
import { useSession } from '@/stores/session'

type DownloadStatus = 'preparing' | 'running' | 'done' | 'browser' | 'error' | 'canceled'

interface DownloadItem {
  id: string
  fileName: string
  status: DownloadStatus
  received: number
  size: number | undefined
  errorMessage?: string
}

const items = ref<DownloadItem[]>([])
const activeRequests = new Map<string, AbortController>()
let nextId = 0

function isActive(item: DownloadItem): boolean {
  return item.status === 'preparing' || item.status === 'running'
}

export function startDownload(fileName: string, size?: number) {
  const item = reactive<DownloadItem>({
    id: `down-${++nextId}`,
    fileName,
    status: 'preparing',
    received: 0,
    size,
  })
  const controller = new AbortController()
  activeRequests.set(item.id, controller)
  items.value.unshift(item)
  return { item, signal: controller.signal, finish: () => activeRequests.delete(item.id) }
}

watch(
  () => useSession().state.user?.id,
  () => {
    for (const controller of activeRequests.values()) controller.abort()
    activeRequests.clear()
    items.value = []
  },
  { flush: 'sync' },
)

export function useDownloads() {
  return downloadsStore
}

const downloadsStore = {
  items,
  activeCount: computed(() => items.value.filter(isActive).length),
  cancel(id: string) {
    activeRequests.get(id)?.abort()
  },
  remove(id: string) {
    items.value = items.value.filter((item) => item.id !== id || isActive(item))
  },
  clearFinished() {
    items.value = items.value.filter(isActive)
  },
}
