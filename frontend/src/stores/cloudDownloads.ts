import { computed, ref } from 'vue'
import { api, ApiError } from '@/api/client'
import type {
  CloudDownloadListResult,
  CloudDownloadState,
  CloudDownloadTask,
  CloudDownloadTaskResult,
  CreateCloudDownloadRequest,
} from '@/api/types'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { onSessionCleared, refreshProfile } from '@/stores/session'
import { useToasts } from '@/stores/toast'

export type CloudDownloadFilter = 'all' | 'active' | 'finished' | 'failed'

type TaskListener = (task: CloudDownloadTask) => void

const POLL_VISIBLE_MS = 1500
const POLL_HIDDEN_MS = 6000
const LIST_LIMIT = 100

const items = ref<CloudDownloadTask[]>([])
const total = ref(0)
const loading = ref(false)
const loaded = ref(false)
const filter = ref<CloudDownloadFilter>('all')
const error = ref('')
const trackedActive = ref<Record<string, CloudDownloadTask>>({})

const listGate = createRequestGate()
const activeGate = createRequestGate()
const knownStates = new Map<string, CloudDownloadState>()
const notifiedDoneIds = new Set<string>()
const notifiedFailedAttempts = new Map<string, number>()
const reconcilingTasks = new Map<string, Promise<void>>()
const completeListeners = new Set<TaskListener>()
const failedListeners = new Set<TaskListener>()

let pollTimer: number | undefined
let polling = false
let pollInFlight = false
let visibilityBound = false
let lastErrorMessage = ''

export function isCloudDownloadActiveState(state: CloudDownloadState): boolean {
  return state === 'queued' || state === 'downloading' || state === 'saving'
}

const activeCount = computed(() => Object.keys(trackedActive.value).length)
const hasActive = computed(() => activeCount.value > 0)

function trackActive(task: CloudDownloadTask): void {
  if (isCloudDownloadActiveState(task.state)) {
    trackedActive.value[task.id] = task
  } else if (task.id in trackedActive.value) {
    delete trackedActive.value[task.id]
  }
}

function untrackActive(id: string): void {
  if (id in trackedActive.value) {
    delete trackedActive.value[id]
  }
}

function taskTitle(task: CloudDownloadTask): string {
  return task.fileName || task.requestedFileName || task.resultPath || task.url || '未命名文件'
}

function emitTaskComplete(task: CloudDownloadTask): void {
  if (notifiedDoneIds.has(task.id)) return
  notifiedDoneIds.add(task.id)
  void refreshProfile().catch(() => undefined)
  useToasts().success(`云下载完成：${task.fileName || task.resultPath || task.requestedFileName || '文件'}`)
  for (const fn of completeListeners) {
    try {
      fn(task)
    } catch {
      // 忽略订阅方错误
    }
  }
}

function emitTaskFailed(task: CloudDownloadTask): void {
  if (notifiedFailedAttempts.get(task.id) === task.attempts) return
  notifiedFailedAttempts.set(task.id, task.attempts)
  const reason = task.error?.trim() || '下载失败'
  useToasts().error(`云下载失败：${taskTitle(task)} - ${reason}`)
  for (const fn of failedListeners) {
    try {
      fn(task)
    } catch {
      // 忽略订阅方错误
    }
  }
}

function applyTaskTransition(task: CloudDownloadTask): void {
  trackActive(task)
  const prev = knownStates.get(task.id)
  knownStates.set(task.id, task.state)
  if (prev === undefined) return
  if (prev !== 'done' && task.state === 'done') {
    emitTaskComplete(task)
  } else if (prev !== 'failed' && task.state === 'failed') {
    emitTaskFailed(task)
  }
}

async function reconcileVanishedTask(id: string): Promise<void> {
  const existing = reconcilingTasks.get(id)
  if (existing) return existing
  const promise = (async () => {
    try {
      const res = await api.get<CloudDownloadTaskResult>(
        `/api/cloud-download/${encodeURIComponent(id)}`,
      )
      if (res?.task && knownStates.has(id)) {
        applyTaskTransition(res.task)
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404 && knownStates.has(id)) {
        untrackActive(id)
        knownStates.delete(id)
      }
      // 忽略其他单项兜底查询错误
    } finally {
      reconcilingTasks.delete(id)
    }
  })()
  reconcilingTasks.set(id, promise)
  return promise
}

function currentPollInterval(): number {
  return typeof document !== 'undefined' && document.hidden ? POLL_HIDDEN_MS : POLL_VISIBLE_MS
}

function clearPollTimer(): void {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer)
    pollTimer = undefined
  }
}

function scheduleNextPoll(): void {
  clearPollTimer()
  if (!polling) return
  pollTimer = window.setTimeout(() => {
    pollTimer = undefined
    void runPollTick()
  }, currentPollInterval())
}

async function runPollTick(): Promise<void> {
  if (!polling) return
  if (pollInFlight) {
    scheduleNextPoll()
    return
  }
  pollInFlight = true
  try {
    const currentFilter = filter.value
    if (currentFilter === 'finished' || currentFilter === 'failed') {
      await fetchActiveTasks()
      if (polling && filter.value === currentFilter) {
        await fetchList(filter.value, true)
      }
    } else {
      await fetchList(currentFilter, true)
    }
  } finally {
    pollInFlight = false
  }
  if (polling && hasActive.value) {
    scheduleNextPoll()
  } else {
    stopPolling()
  }
}

function onVisibilityChange(): void {
  if (!polling) return
  if (typeof document !== 'undefined' && !document.hidden) {
    clearPollTimer()
    void runPollTick()
  } else {
    scheduleNextPoll()
  }
}

export function startPolling(): void {
  if (polling) {
    if (!pollInFlight && pollTimer === undefined) {
      scheduleNextPoll()
    }
    return
  }
  polling = true
  if (!visibilityBound && typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
    visibilityBound = true
  }
  scheduleNextPoll()
}

export function stopPolling(): void {
  polling = false
  clearPollTimer()
  if (visibilityBound && typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
    visibilityBound = false
  }
}

async function fetchActiveTasks(): Promise<void> {
  const token = activeGate.next()
  const prevActiveIds = Object.keys(trackedActive.value)

  try {
    const query = `status=active&limit=${LIST_LIMIT}`
    const res = await api.get<CloudDownloadListResult>(`/api/cloud-download?${query}`)
    if (!activeGate.isLatest(token)) return

    const nextItems = Array.isArray(res?.items) ? res.items : []
    const nextIds = new Set(nextItems.map((it) => it.id))
    for (const task of nextItems) {
      applyTaskTransition(task)
    }

    if (prevActiveIds.length > 0) {
      const vanishedIds = prevActiveIds.filter(
        (id) => !nextIds.has(id) && id in trackedActive.value && knownStates.has(id),
      )
      if (vanishedIds.length > 0) {
        await Promise.all(vanishedIds.map((id) => reconcileVanishedTask(id)))
      }
    }
  } catch (err) {
    if (!activeGate.isLatest(token)) return
    if (err instanceof ApiError && err.status === 401) {
      return
    }
    logError('cloud-download.active', err)
  }
}

async function fetchList(targetFilter: CloudDownloadFilter, silent: boolean): Promise<void> {
  const token = listGate.next()
  const shouldReconcileVanished = targetFilter === 'active' || targetFilter === 'all'
  const prevActiveIds = shouldReconcileVanished ? Object.keys(trackedActive.value) : []

  if (!silent) {
    loading.value = true
  }
  try {
    const query = `status=${encodeURIComponent(targetFilter)}&limit=${LIST_LIMIT}`
    const res = await api.get<CloudDownloadListResult>(`/api/cloud-download?${query}`)
    if (!listGate.isLatest(token)) return

    const nextItems = Array.isArray(res?.items) ? res.items : []
    const nextIds = new Set(nextItems.map((it) => it.id))
    for (const task of nextItems) {
      applyTaskTransition(task)
    }

    items.value = nextItems
    total.value = typeof res?.total === 'number' ? res.total : nextItems.length
    loaded.value = true
    error.value = ''
    lastErrorMessage = ''

    if (prevActiveIds.length > 0) {
      const vanishedIds = prevActiveIds.filter(
        (id) => !nextIds.has(id) && id in trackedActive.value && knownStates.has(id),
      )
      if (vanishedIds.length > 0) {
        await Promise.all(vanishedIds.map((id) => reconcileVanishedTask(id)))
        if (!listGate.isLatest(token)) return
      }
    }

    if (hasActive.value) {
      startPolling()
    } else if (!silent) {
      stopPolling()
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    if (err instanceof ApiError && err.status === 401) {
      return
    }
    logError('cloud-download.list', err)
    const msg = describeError(err)
    error.value = msg
    if (msg !== lastErrorMessage) {
      lastErrorMessage = msg
      useToasts().error('加载云下载任务失败', msg)
    }
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

export async function load(nextFilter?: CloudDownloadFilter): Promise<void> {
  if (nextFilter) {
    filter.value = nextFilter
  }
  const targetFilter = filter.value
  if (targetFilter === 'finished' || targetFilter === 'failed') {
    await Promise.all([fetchActiveTasks(), fetchList(targetFilter, false)])
    if (filter.value === targetFilter) {
      if (hasActive.value) {
        startPolling()
      } else {
        stopPolling()
      }
    }
    return
  }
  await fetchList(targetFilter, false)
}

export async function setFilter(nextFilter: CloudDownloadFilter): Promise<void> {
  await load(nextFilter)
}

export async function refresh(): Promise<void> {
  const targetFilter = filter.value
  if (targetFilter === 'finished' || targetFilter === 'failed') {
    await Promise.all([fetchActiveTasks(), fetchList(targetFilter, true)])
    if (filter.value === targetFilter && hasActive.value) {
      startPolling()
    }
    return
  }
  await fetchList(targetFilter, true)
}

function upsertTask(task: CloudDownloadTask, prepend = false): void {
  const idx = items.value.findIndex((it) => it.id === task.id)
  if (idx >= 0) {
    const next = [...items.value]
    next[idx] = task
    items.value = next
    return
  }
  if (prepend) {
    items.value = [task, ...items.value]
  }
}

export async function create(payload: CreateCloudDownloadRequest): Promise<CloudDownloadTask> {
  const res = await api.post<CloudDownloadTaskResult>('/api/cloud-download', payload)
  const task = res.task
  knownStates.set(task.id, task.state)
  trackActive(task)
  if (filter.value === 'all' || filter.value === 'active') {
    const exists = items.value.some((it) => it.id === task.id)
    upsertTask(task, true)
    if (!exists) {
      total.value += 1
    }
    loaded.value = true
  }
  startPolling()
  void refresh()
  return task
}

export async function cancel(id: string): Promise<CloudDownloadTask> {
  const res = await api.post<CloudDownloadTaskResult>(
    `/api/cloud-download/${encodeURIComponent(id)}/cancel`,
  )
  const task = res.task
  activeGate.next()
  knownStates.set(task.id, task.state)
  trackActive(task)
  upsertTask(task)
  if (!hasActive.value) {
    stopPolling()
  }
  return task
}

export async function retry(id: string): Promise<CloudDownloadTask> {
  const res = await api.post<CloudDownloadTaskResult>(
    `/api/cloud-download/${encodeURIComponent(id)}/retry`,
  )
  const task = res.task
  knownStates.set(task.id, task.state)
  trackActive(task)
  upsertTask(task)
  startPolling()
  return task
}

export async function remove(id: string): Promise<void> {
  await api.del<{ ok: boolean }>(`/api/cloud-download/${encodeURIComponent(id)}`)
  activeGate.next()
  const before = items.value.length
  items.value = items.value.filter((it) => it.id !== id)
  if (items.value.length < before) {
    total.value = Math.max(0, total.value - 1)
  }
  untrackActive(id)
  knownStates.delete(id)
  notifiedDoneIds.delete(id)
  notifiedFailedAttempts.delete(id)
  if (!hasActive.value) {
    stopPolling()
  }
}

export function onTaskComplete(cb: TaskListener): () => void {
  completeListeners.add(cb)
  return () => {
    completeListeners.delete(cb)
  }
}

export function onTaskFailed(cb: TaskListener): () => void {
  failedListeners.add(cb)
  return () => {
    failedListeners.delete(cb)
  }
}

function resetCloudDownloads(): void {
  stopPolling()
  listGate.next()
  activeGate.next()
  items.value = []
  total.value = 0
  loading.value = false
  loaded.value = false
  filter.value = 'all'
  error.value = ''
  lastErrorMessage = ''
  trackedActive.value = {}
  knownStates.clear()
  notifiedDoneIds.clear()
  notifiedFailedAttempts.clear()
  reconcilingTasks.clear()
}

onSessionCleared(resetCloudDownloads)

const cloudDownloadsStore = Object.freeze({
  items,
  total,
  loading,
  loaded,
  filter,
  error,
  activeCount,
  hasActive,
  load,
  setFilter,
  refresh,
  create,
  cancel,
  retry,
  remove,
  startPolling,
  stopPolling,
  onTaskComplete,
  onTaskFailed,
})

export function useCloudDownloads() {
  return cloudDownloadsStore
}
