import { computed, reactive } from 'vue'
import { api } from '@/api/client'
import type { Announcement } from '@/api/types'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { onSessionCleared, useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

interface AnnouncementsState {
  items: Announcement[]
  loading: boolean
  modalOpen: boolean
  dismissedTickerIds: number[]
}

const state = reactive<AnnouncementsState>({
  items: [],
  loading: false,
  modalOpen: false,
  dismissedTickerIds: [],
})

const gate = createRequestGate()

onSessionCleared(() => {
  gate.next()
  state.items = []
  state.loading = false
  state.modalOpen = false
  state.dismissedTickerIds = []
})

const unreadCount = computed(() => {
  const session = useSession()
  if (!session.state.authenticated) return 0
  return state.items.filter((a) => !a.isRead).length
})

const activeTickers = computed(() =>
  state.items.filter(
    (a) => a.kind === 'ticker' && !state.dismissedTickerIds.includes(a.id),
  ),
)

async function loadAnnouncements(): Promise<void> {
  const session = useSession()
  const token = gate.next()
  state.loading = true
  try {
    const res = await api.get<{ ticker?: Announcement | null; items: Announcement[] }>(
      '/api/announcements',
      session.state.authenticated,
    )
    if (!gate.isLatest(token)) return
    state.items = Array.isArray(res?.items) ? res.items : []
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('announcements.list', err)
  } finally {
    if (gate.isLatest(token)) {
      state.loading = false
    }
  }
}

async function markRead(id: number): Promise<void> {
  const session = useSession()
  if (!session.state.authenticated) return
  try {
    await api.post(`/api/announcements/${id}/read`)
    state.items = state.items.map((a) => (a.id === id ? { ...a, isRead: true } : a))
  } catch (err) {
    logError('announcements.markRead', err)
    useToasts().error('标记已读失败', describeError(err))
  }
}

async function markAllRead(): Promise<void> {
  const session = useSession()
  if (!session.state.authenticated) return
  const unread = state.items.filter((a) => !a.isRead)
  if (unread.length === 0) return
  await Promise.all(
    unread.map((a) => api.post(`/api/announcements/${a.id}/read`).catch(() => undefined)),
  )
  await loadAnnouncements()
}

function openAnnouncements(): void {
  state.modalOpen = true
  void loadAnnouncements()
}

function closeAnnouncements(): void {
  state.modalOpen = false
}

function dismissActiveTickers(): void {
  const ids = activeTickers.value.map((a) => a.id)
  if (ids.length === 0) return
  state.dismissedTickerIds = Array.from(new Set([...state.dismissedTickerIds, ...ids]))
}

const announcementsStore = Object.freeze({
  state,
  unreadCount,
  activeTickers,
  loadAnnouncements,
  markRead,
  markAllRead,
  openAnnouncements,
  closeAnnouncements,
  dismissActiveTickers,
})

export function useAnnouncements() {
  return announcementsStore
}
