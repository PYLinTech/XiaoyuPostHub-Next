import { computed, ref } from 'vue'
import { api, ApiError, getToken, notifyUnauthorized } from '@/api/client'
import type { InitUploadResponse, NodeStatResult, UserNode } from '@/api/types'
import { describeError, logError } from '@/lib/async'
import { baseName, joinPath, parentPath } from '@/lib/format'
import { onSessionCleared, refreshProfile } from '@/stores/session'
import { useToasts } from '@/stores/toast'

export type UploadStatus = 'queued' | 'running' | 'done' | 'error' | 'canceled'
export type UploadPhase = 'hashing' | 'uploading' | 'finishing' | 'done'

export interface UploadItem {
  id: string
  file: File
  parentPath: string
  fileName: string
  status: UploadStatus
  phase: UploadPhase
  sent: number
  ratio: number | null
  dedup: boolean
  taskId?: string
  errorMessage?: string
  canCancel: boolean
}

type CompletionListener = (parentPath: string) => void

let seq = 0
const items = ref<UploadItem[]>([])
const activeAborts = new Map<string, Set<() => void>>()
const listeners = new Set<CompletionListener>()
const MAX_SHA256_BYTES = 64 * 1024 * 1024
const MAX_CONCURRENT_FILES = 2
const CHUNK_RETRY_DELAYS_MS = [1000, 2000, 4000]
const CHUNK_STALL_TIMEOUT_MS = 90_000
const CHUNK_RESPONSE_TIMEOUT_MS = 120_000
let runningFiles = 0

function notifyComplete(parentPath: string): void {
  void refreshProfile().catch(() => undefined)
  for (const fn of listeners) {
    try {
      fn(parentPath)
    } catch {
      // 忽略订阅方错误
    }
  }
}

export function onUploadComplete(fn: CompletionListener): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

async function computeSha256Hex(file: File): Promise<string | undefined> {
  if (!crypto?.subtle || file.size === 0 || file.size > MAX_SHA256_BYTES) {
    return undefined
  }
  try {
    const buffer = await file.arrayBuffer()
    const digest = await crypto.subtle.digest('SHA-256', buffer)
    return Array.from(new Uint8Array(digest))
      .map((byte) => byte.toString(16).padStart(2, '0'))
      .join('')
  } catch {
    return undefined
  }
}

function abortActiveRequests(id: string): void {
  const aborts = activeAborts.get(id)
  if (!aborts) return
  for (const fn of [...aborts]) {
    fn()
  }
  activeAborts.delete(id)
}

function registerAbort(id: string, abortFn: () => void): () => void {
  let set = activeAborts.get(id)
  if (!set) {
    set = new Set()
    activeAborts.set(id, set)
  }
  set.add(abortFn)
  return () => {
    activeAborts.get(id)?.delete(abortFn)
  }
}

function defaultUploadErrorMessage(status: number): string {
  if (status === 408) return '上传分片超时（408），请重试'
  if (status === 413) return '上传体积超出服务端限制（413）'
  if (status === 429) return '请求过于频繁（429），请稍后重试'
  if (status === 502 || status === 503 || status === 504) return `服务端网关暂时不可用（${status}）`
  return status > 0 ? `上传失败（HTTP ${status}）` : '上传失败'
}

function isRetryableChunkError(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    (err.status === 0 ||
      err.status === 408 ||
      err.status === 429 ||
      err.status === 502 ||
      err.status === 503 ||
      err.status === 504)
  )
}

function sleepWithAbort(itemId: string, ms: number): Promise<void> {
  if (ms <= 0) return Promise.resolve()
  return new Promise((resolve, reject) => {
    let unregister = () => {}
    const timer = window.setTimeout(() => {
      unregister()
      resolve()
    }, ms)
    unregister = registerAbort(itemId, () => {
      window.clearTimeout(timer)
      unregister()
      reject(new DOMException('上传已取消', 'AbortError'))
    })
  })
}

function xhrSend(
  itemId: string,
  method: string,
  url: string,
  body: Blob,
  headers: Record<string, string>,
  onProgress?: (loaded: number) => void,
  enableWatchdog = false,
): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open(method, url)
    const token = getToken()
    if (token) {
      xhr.setRequestHeader('Authorization', `Bearer ${token}`)
    }
    for (const [k, v] of Object.entries(headers)) {
      xhr.setRequestHeader(k, v)
    }

    let stallTimer: number | undefined
    let timedOut = false
    const clearWatchdog = () => {
      if (stallTimer !== undefined) {
        window.clearTimeout(stallTimer)
        stallTimer = undefined
      }
    }
    const armWatchdog = (ms: number) => {
      if (!enableWatchdog) return
      clearWatchdog()
      stallTimer = window.setTimeout(() => {
        timedOut = true
        xhr.abort()
      }, ms)
    }

    if (enableWatchdog) {
      xhr.upload.onprogress = (event) => {
        armWatchdog(CHUNK_STALL_TIMEOUT_MS)
        if (onProgress && event.lengthComputable) {
          onProgress(event.loaded)
        }
      }
      xhr.upload.onload = () => {
        armWatchdog(CHUNK_RESPONSE_TIMEOUT_MS)
      }
    } else if (onProgress) {
      xhr.upload.onprogress = (event) => {
        if (event.lengthComputable) {
          onProgress(event.loaded)
        }
      }
    }

    const unregister = registerAbort(itemId, () => xhr.abort())
    xhr.onabort = () => {
      clearWatchdog()
      unregister()
      if (timedOut) {
        reject(new ApiError(408, '分片上传连接无响应，准备重试'))
        return
      }
      reject(new DOMException('上传已取消', 'AbortError'))
    }
    xhr.onerror = () => {
      clearWatchdog()
      unregister()
      reject(new ApiError(0, '网络连接失败，请检查网络后重试'))
    }
    xhr.onload = () => {
      clearWatchdog()
      unregister()
      let payload: { error?: { message?: string; detail?: string }; data?: unknown } | null = null
      if (xhr.responseText) {
        try {
          payload = JSON.parse(xhr.responseText)
        } catch {
          payload = null
        }
      }
      if (xhr.status >= 200 && xhr.status < 300 && !payload?.error) {
        resolve(payload?.data ?? null)
        return
      }
      if (xhr.status === 401) {
        notifyUnauthorized()
      }
      reject(
        new ApiError(
          xhr.status,
          payload?.error?.message ?? defaultUploadErrorMessage(xhr.status),
          payload?.error?.detail,
        ),
      )
    }
    armWatchdog(CHUNK_STALL_TIMEOUT_MS)
    xhr.send(body)
  })
}

async function uploadChunkWithRetry(
  item: UploadItem,
  sessionId: string,
  idx: number,
  slice: Blob,
  isStopped: () => boolean,
  onAttemptProgress: (loaded: number) => void,
  onRetryReset: () => void,
): Promise<void> {
  for (let attempt = 0; ; attempt++) {
    if (isStopped()) return
    try {
      await xhrSend(
        item.id,
        'PUT',
        `/api/upload/${encodeURIComponent(sessionId)}/chunk/${idx}`,
        slice,
        { 'Content-Type': 'application/octet-stream' },
        onAttemptProgress,
        true,
      )
      return
    } catch (err) {
      if (isStopped() || !isRetryableChunkError(err) || attempt >= CHUNK_RETRY_DELAYS_MS.length) {
        throw err
      }
      onRetryReset()
      await sleepWithAbort(item.id, CHUNK_RETRY_DELAYS_MS[attempt])
    }
  }
}

async function runOne(item: UploadItem): Promise<void> {
  const isStopped = (): boolean => item.status === 'canceled' || item.status === 'error'
  if (isStopped()) return

  item.status = 'running'
  item.taskId = undefined
  item.errorMessage = undefined
  item.sent = 0
  item.dedup = false
  item.canCancel = true

  try {
    if (item.file.size === 0) {
      item.phase = 'uploading'
      item.ratio = null
      const url = `/api/fs/upload?parentPath=${encodeURIComponent(item.parentPath)}&fileName=${encodeURIComponent(item.fileName)}&conflict=rename`
      await xhrSend(item.id, 'POST', url, item.file, {
        'Content-Type': 'application/octet-stream',
      })
      if (isStopped()) return
      item.status = 'done'
      item.phase = 'done'
      item.ratio = 1
      item.canCancel = false
      notifyComplete(item.parentPath)
      return
    }

    if (item.file.size <= MAX_SHA256_BYTES && crypto?.subtle) {
      item.phase = 'hashing'
      item.ratio = null
    }
    const checksum = await computeSha256Hex(item.file)
    if (isStopped()) return

    const initRes = await api.post<InitUploadResponse>('/api/upload/init', {
      parentPath: item.parentPath,
      name: item.fileName,
      sizePlain: item.file.size,
      checksum,
      conflictAction: 'rename',
    })
    if (isStopped()) {
      if (initRes.sessionId) {
        void api.post(`/api/upload/${encodeURIComponent(initRes.sessionId)}/cancel`).catch(() => undefined)
      }
      return
    }

    if (initRes.dedup) {
      item.dedup = true
      item.sent = item.file.size
      item.ratio = 1
      item.phase = 'done'
      item.status = 'done'
      item.canCancel = false
      notifyComplete(item.parentPath)
      return
    }

    const sessionId = initRes.sessionId
    if (!sessionId) {
      throw new Error('服务端未返回上传任务')
    }
    item.taskId = sessionId
    item.phase = 'uploading'
    item.ratio = 0

    const chunkSize = initRes.chunkSize || 8 * 1024 * 1024
    const chunkTotal = initRes.chunkTotal || Math.ceil(item.file.size / chunkSize)
    const workerCount = Math.max(1, Math.min(initRes.concurrency || 4, 6, chunkTotal))
    const received = new Set(initRes.received ?? [])
    const chunkProgress = new Array<number>(chunkTotal).fill(0)
    for (const idx of received) {
      const start = idx * chunkSize
      const end = Math.min(item.file.size, start + chunkSize)
      chunkProgress[idx] = Math.max(0, end - start)
    }

    const syncBytes = () => {
      const total = chunkProgress.reduce((sum, n) => sum + n, 0)
      item.sent = Math.min(item.file.size, total)
      item.ratio = item.file.size > 0 ? item.sent / item.file.size : 1
    }
    syncBytes()

    let nextIndex = 0
    const worker = async (workerIdx: number) => {
      if (workerIdx > 0) {
        await sleepWithAbort(item.id, workerIdx * 150)
      }
      while (true) {
        if (isStopped()) return
        const idx = nextIndex++
        if (idx >= chunkTotal) return
        if (received.has(idx)) continue

        const start = idx * chunkSize
        const end = Math.min(item.file.size, start + chunkSize)
        const chunkLen = end - start
        const slice = item.file.slice(start, end)
        await uploadChunkWithRetry(
          item,
          sessionId,
          idx,
          slice,
          isStopped,
          (loaded) => {
            chunkProgress[idx] = Math.min(Math.floor(chunkLen * 0.95), loaded)
            syncBytes()
          },
          () => {
            chunkProgress[idx] = 0
            syncBytes()
          },
        )
        chunkProgress[idx] = chunkLen
        syncBytes()
      }
    }

    await Promise.all(Array.from({ length: workerCount }, (_, workerIdx) => worker(workerIdx)))
    if (isStopped()) return

    item.phase = 'finishing'
    item.canCancel = false
    item.sent = item.file.size
    item.ratio = 1

    await api.post(`/api/upload/${encodeURIComponent(sessionId)}/complete`)
    if (isStopped()) return
    item.status = 'done'
    item.phase = 'done'
    notifyComplete(item.parentPath)
  } catch (err) {
    const statusNow = item.status as UploadStatus
    if (statusNow === 'canceled') {
      item.canCancel = false
      return
    }
    if (err instanceof DOMException && err.name === 'AbortError') {
      item.status = statusNow === 'error' ? 'error' : 'canceled'
      item.canCancel = false
      return
    }
    logError('upload', err)
    const msg = describeError(err)
    item.status = 'error'
    item.canCancel = false
    item.errorMessage = msg
    abortActiveRequests(item.id)
    if (item.taskId) {
      void api.post(`/api/upload/${encodeURIComponent(item.taskId)}/cancel`).catch(() => undefined)
    }
    useToasts().error(`上传失败：${item.fileName}`, msg)
  } finally {
    abortActiveRequests(item.id)
  }
}

function pumpQueue(): void {
  while (runningFiles < MAX_CONCURRENT_FILES) {
    const next = items.value.find((item) => item.status === 'queued')
    if (!next) break
    runningFiles += 1
    void runOne(next).finally(() => {
      runningFiles = Math.max(0, runningFiles - 1)
      pumpQueue()
    })
  }
}

function splitRelPath(path: string): string[] {
  const parts = path.split('/').filter(Boolean)
  if (parts.length === 0 || parts.some((p) => p === '.' || p === '..')) {
    throw new Error(`无效的相对路径：${path}`)
  }
  return parts
}

function collectOrderedDirectories(
  relativePaths: readonly string[],
  explicitDirs: readonly string[],
): string[] {
  const set = new Set<string>()
  for (const dir of explicitDirs) {
    const parts = splitRelPath(dir)
    for (let i = 1; i <= parts.length; i++) {
      set.add(parts.slice(0, i).join('/'))
    }
  }
  for (const rel of relativePaths) {
    const parts = splitRelPath(rel).slice(0, -1)
    for (let i = 1; i <= parts.length; i++) {
      set.add(parts.slice(0, i).join('/'))
    }
  }
  return [...set].sort(
    (a, b) => a.split('/').length - b.split('/').length || a.localeCompare(b),
  )
}

async function ensureDirectories(basePath: string, directories: readonly string[]): Promise<void> {
  if (directories.length === 0) return
  const maxDepth = directories.reduce((max, dir) => Math.max(max, dir.split('/').length), 0)
  for (let depth = 1; depth <= maxDepth; depth++) {
    const level = directories.filter((dir) => dir.split('/').length === depth)
    for (let offset = 0; offset < level.length; offset += 4) {
      await Promise.all(
        level.slice(offset, offset + 4).map(async (dir) => {
          const full = joinPath(basePath, dir)
          try {
            await api.post<{ node: UserNode }>('/api/fs/mkdir', {
              parentPath: parentPath(full),
              name: baseName(full),
            })
          } catch (err) {
            if (!(err instanceof ApiError) || err.status !== 409) {
              throw err
            }
            const stat = await api.get<NodeStatResult>(
              `/api/fs/stat?path=${encodeURIComponent(full)}`,
            )
            if (stat.node.nodeType !== 1) {
              throw err
            }
          }
        }),
      )
    }
  }
}

export async function enqueueFiles(
  files: readonly File[],
  targetDir: string,
  options?: { relativePaths?: string[]; directories?: string[] },
): Promise<string[]> {
  const toasts = useToasts()
  const basePath = targetDir || '/'
  const relPaths = options?.relativePaths ?? files.map((f) => f.name)
  const explicitDirs = options?.directories ?? []
  if (files.length === 0 && explicitDirs.length === 0) return []

  let normalizedRel: string[]
  let directories: string[]
  try {
    normalizedRel = files.map((f, idx) => splitRelPath(relPaths[idx] || f.name).join('/'))
    directories = collectOrderedDirectories(normalizedRel, explicitDirs)
  } catch (err) {
    toasts.error('准备上传失败', describeError(err))
    return []
  }

  if (directories.length > 0) {
    toasts.info(`正在准备 ${directories.length} 个文件夹…`)
    try {
      await ensureDirectories(basePath, directories)
      notifyComplete(basePath)
      if (files.length === 0) {
        toasts.success(`已创建 ${directories.length} 个文件夹`)
        return []
      }
    } catch (err) {
      const msg = describeError(err)
      toasts.error('准备文件夹失败', msg)
      return []
    }
  }

  const ids: string[] = []
  for (let i = 0; i < files.length; i++) {
    const file = files[i]
    const parts = normalizedRel[i].split('/')
    const fileName = parts.pop()!
    const parentPath = parts.length ? joinPath(basePath, parts.join('/')) : basePath
    const id = `up-${++seq}`
    ids.push(id)
    items.value.push({
      id,
      file,
      parentPath,
      fileName,
      status: 'queued',
      phase: 'uploading',
      sent: 0,
      ratio: 0,
      dedup: false,
      canCancel: true,
    })
  }

  pumpQueue()
  return ids
}

export function cancelUpload(id: string): void {
  const item = items.value.find((it) => it.id === id)
  if (!item) return
  if (item.status !== 'queued' && item.status !== 'running') return
  item.status = 'canceled'
  item.canCancel = false
  abortActiveRequests(id)
  if (item.taskId) {
    void api.post(`/api/upload/${encodeURIComponent(item.taskId)}/cancel`).catch(() => undefined)
  }
}

function clearAllUploads(): void {
  for (const item of items.value) {
    if (item.status === 'queued' || item.status === 'running') {
      item.status = 'canceled'
      item.canCancel = false
      abortActiveRequests(item.id)
    }
  }
  items.value = []
}

onSessionCleared(clearAllUploads)

export function retryUpload(id: string): void {
  const item = items.value.find((it) => it.id === id)
  if (!item || item.status !== 'error') return
  item.status = 'queued'
  item.taskId = undefined
  item.phase = 'uploading'
  item.sent = 0
  item.ratio = 0
  item.errorMessage = undefined
  item.canCancel = true
  pumpQueue()
}

export function removeUpload(id: string): void {
  items.value = items.value.filter((it) => it.id !== id)
}

export function clearFinishedUploads(): void {
  items.value = items.value.filter((it) => it.status === 'queued' || it.status === 'running')
}

const activeCount = computed(
  () => items.value.filter((it) => it.status === 'queued' || it.status === 'running').length,
)

const uploadsStore = Object.freeze({
  items,
  activeCount,
  enqueueFiles,
  cancelUpload,
  retryUpload,
  removeUpload,
  clearFinishedUploads,
  onUploadComplete,
})

export function useUploads() {
  return uploadsStore
}
