import { ref } from 'vue'
import { api } from '@/api/client'
import { Perm, type MailListResult } from '@/api/types'
import { createRequestGate } from '@/lib/async'
import { onSessionCleared, useSession } from '@/stores/session'

const unreadInbox = ref(0)
const unreadGate = createRequestGate()

export function resetMailState(): void {
  unreadGate.next()
  unreadInbox.value = 0
}

onSessionCleared(resetMailState)

export async function refreshUnreadCount(): Promise<void> {
  const session = useSession()
  if (!session.state.authenticated || !session.mailEnabled.value || !session.can(Perm.MailAccess)) {
    unreadGate.next()
    unreadInbox.value = 0
    return
  }
  const token = unreadGate.next()
  try {
    const res = await api.get<MailListResult>('/api/mail/messages?status=normal&unread=1&limit=1')
    if (!unreadGate.isLatest(token)) return
    unreadInbox.value = Math.max(0, res?.total ?? 0)
  } catch {
    // 后台刷新未读数失败不打断用户主操作
  }
}

export function adjustUnread(delta: number): void {
  unreadInbox.value = Math.max(0, unreadInbox.value + delta)
}

const mailStore = Object.freeze({
  unreadInbox,
  refreshUnreadCount,
  adjustUnread,
  resetMailState,
})

export function useMailStore() {
  return mailStore
}
