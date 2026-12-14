<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '@/api/client'
import {
  Perm,
  type DeliveryPlan,
  type MailAddress,
  type MailboxItem,
  type MailDetailView,
  type MailListResult,
  type MailMessage,
  type MailPart,
  type MailRecipient,
  type UserNode,
} from '@/api/types'
import FilePreviewModal from '@/components/FilePreviewModal.vue'
import FolderPicker from '@/components/FolderPicker.vue'
import MailAddressModal from '@/components/MailAddressModal.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { hasOpenOverlay } from '@/composables/useOverlayStack'
import { buildDeliveryParams, downloadWithPlan, resolveInlineImageUrl } from '@/delivery/client'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime, pad } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { detectPreviewKind, isStreamPreviewKind } from '@/lib/previewKind'
import { getSanitizer } from '@/lib/sanitize'
import { useMailStore } from '@/stores/mail'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useTheme } from '@/stores/theme'
import { useToasts } from '@/stores/toast'

type MailTab = 'inbox' | 'starred' | 'archived'
type BodyMode = 'html' | 'text'

const PAGE_SIZE = 50

const session = useSession()
const mailStore = useMailStore()
const theme = useTheme()
const toasts = useToasts()

const canSaveToDrive = computed(() => session.can(Perm.ManageOwnNodes))
const canDownloadPart = computed(() => session.can(Perm.Download))
const canPreviewPart = computed(() => session.can(Perm.Preview))

// ---------------------------------------------------------------- 地址列表与弹窗

const addresses = ref<MailAddress[]>([])
const addressModalOpen = ref(false)
const selectedAddress = ref('')
const addrFilterOpen = ref(false)
const addrFilterRef = ref<HTMLElement | null>(null)

const activeAddresses = computed(() => addresses.value.filter((a) => a.status === 'active'))
const primaryAddress = computed(() => activeAddresses.value[0]?.address ?? addresses.value[0]?.address ?? '')

const addressesGate = createRequestGate()

async function loadAddresses(): Promise<void> {
  const token = addressesGate.next()
  try {
    const res = await api.get<MailAddress[] | null>('/api/mail/addresses')
    if (!addressesGate.isLatest(token)) return
    addresses.value = Array.isArray(res) ? res : []
  } catch {
    // 地址加载失败不阻塞收件箱列表展示
  }
}

function onAddressesUpdated(next: MailAddress[]): void {
  addresses.value = next
  if (selectedAddress.value && !next.some((a) => a.address === selectedAddress.value)) {
    selectedAddress.value = ''
    void loadMessages(false)
  }
}

function selectFilterAddress(address: string): void {
  addrFilterOpen.value = false
  if (selectedAddress.value === address) return
  selectedAddress.value = address
  savedListScrollTop.value = 0
  clearChecked()
  clearSelection()
  void loadMessages(false)
}

async function copyEmail(address: string): Promise<void> {
  if (!address) return
  await copyWithToast(address, '邮箱地址已复制', toasts)
}

// ---------------------------------------------------------------- 筛选、搜索与邮件列表

const tab = ref<MailTab>('inbox')
const unreadOnly = ref(false)
const searchInput = ref('')
const activeQuery = ref('')
let searchTimer: number | undefined

const listGate = createRequestGate()
const items = ref<MailboxItem[]>([])
const total = ref(0)
const loading = ref(false)
const loadingMore = ref(false)

function buildListUrl(offset: number): string {
  const params = new URLSearchParams()
  params.set('status', tab.value === 'archived' ? 'archived' : 'normal')
  if (tab.value === 'starred') params.set('starred', '1')
  if (tab.value !== 'archived' && unreadOnly.value) params.set('unread', '1')
  if (selectedAddress.value) params.set('address', selectedAddress.value)
  if (activeQuery.value) params.set('q', activeQuery.value)
  params.set('limit', String(PAGE_SIZE))
  params.set('offset', String(offset))
  return `/api/mail/messages?${params.toString()}`
}

async function loadMessages(append = false): Promise<void> {
  const token = listGate.next()
  if (append) loadingMore.value = true
  else loading.value = true

  try {
    const offset = append ? items.value.length : 0
    const res = await api.get<MailListResult>(buildListUrl(offset))
    if (!listGate.isLatest(token)) return
    const nextItems = Array.isArray(res?.items) ? res.items : []
    if (append) {
      const seen = new Set(items.value.map((it) => it.messageId))
      const merged = [...items.value]
      for (const entry of nextItems) {
        if (!seen.has(entry.messageId)) {
          seen.add(entry.messageId)
          merged.push(entry)
        }
      }
      items.value = merged
    } else {
      items.value = nextItems
    }
    total.value = res?.total ?? nextItems.length

    if (!append) {
      savedListScrollTop.value = 0
    }
    pruneCheckedToVisible()
    if (selectedId.value && !items.value.some((it) => it.messageId === selectedId.value)) {
      clearSelection()
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('mail.list', err)
    toasts.error('读取邮件列表失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
      loadingMore.value = false
    }
  }
}

function switchTab(next: MailTab): void {
  if (tab.value === next) return
  tab.value = next
  if (next === 'archived') unreadOnly.value = false
  savedListScrollTop.value = 0
  clearChecked()
  clearSelection()
  void loadMessages(false)
}

function toggleUnreadOnly(): void {
  unreadOnly.value = !unreadOnly.value
  savedListScrollTop.value = 0
  void loadMessages(false)
}

function clearSearch(): void {
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
    searchTimer = undefined
  }
  searchInput.value = ''
  if (activeQuery.value) {
    activeQuery.value = ''
    clearChecked()
    void loadMessages(false)
  }
}

function refreshAll(): void {
  void loadMessages(false)
  void mailStore.refreshUnreadCount()
  if (selectedId.value && detail.value?.mailbox.messageId !== selectedId.value) {
    void loadDetail(selectedId.value)
  }
}

watch(searchInput, (val) => {
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
    searchTimer = undefined
  }
  const trimmed = val.trim()
  if (!trimmed) {
    if (activeQuery.value) {
      activeQuery.value = ''
      clearChecked()
      void loadMessages(false)
    }
    return
  }
  searchTimer = window.setTimeout(() => {
    activeQuery.value = trimmed
    clearChecked()
    void loadMessages(false)
  }, 280)
})

// ---------------------------------------------------------------- 阅读器与内联图片解析

const detailGate = createRequestGate()
const selectedId = ref<string | null>(null)
const detail = ref<MailDetailView | null>(null)
const detailLoading = ref(false)
const bodyMode = ref<BodyMode>('html')
const cidUrlMap = ref<Record<string, string>>({})

const savedListScrollTop = ref(0)

function clearSelection(): void {
  detailGate.next()
  selectedId.value = null
  detail.value = null
  detailLoading.value = false
  cidUrlMap.value = {}
  const targetTop = savedListScrollTop.value
  savedListScrollTop.value = 0
  if (targetTop > 0 && window.innerWidth <= 860) {
    void nextTick(() => {
      if (listEl.value) listEl.value.scrollTop = targetTop
    })
  }
}

function normalizeCid(raw: string): string {
  return raw.trim().replace(/^<|>$/g, '').toLowerCase()
}

async function resolveInlineCids(messageId: string, parts: MailPart[], token: number): Promise<void> {
  const inlineParts = parts.filter((p) => p.kind === 'inline' && p.contentId)
  if (inlineParts.length === 0) return

  const resolved: Record<string, string> = {}
  const params = await buildDeliveryParams()
  if (!detailGate.isLatest(token)) return
  await Promise.all(
    inlineParts.map(async (part) => {
      if (!detailGate.isLatest(token)) return
      try {
        const plan = await api.post<DeliveryPlan>(
          `/api/mail/messages/${encodeURIComponent(messageId)}/parts/${part.id}/delivery`,
          { purpose: 'preview', ...params },
        )
        if (!detailGate.isLatest(token)) return
        const resolvedUrl = await resolveInlineImageUrl(plan, true)
        if (resolvedUrl) {
          resolved[normalizeCid(part.contentId)] = resolvedUrl
        }
      } catch {
        // 个别内联图获取失败不阻断正文阅读
      }
    }),
  )
  if (!detailGate.isLatest(token)) return
  cidUrlMap.value = resolved
}

async function loadDetail(messageId: string): Promise<void> {
  const token = detailGate.next()
  detailLoading.value = true
  cidUrlMap.value = {}
  try {
    const view = await api.get<MailDetailView>(
      `/api/mail/messages/${encodeURIComponent(messageId)}`,
    )
    if (!detailGate.isLatest(token)) return
    detail.value = view

    if (view.htmlBody) bodyMode.value = 'html'
    else if (view.textBody) bodyMode.value = 'text'
    else bodyMode.value = 'html'

    const listRow = items.value.find((it) => it.messageId === messageId)
    if (listRow && !listRow.isRead && view.mailbox.isRead) {
      listRow.isRead = true
      if (listRow.status === 'normal') {
        mailStore.adjustUnread(-1)
      }
    }

    const parts = Array.isArray(view.parts) ? view.parts : []
    void resolveInlineCids(messageId, parts, token)
  } catch (err) {
    if (!detailGate.isLatest(token)) return
    logError('mail.detail', err)
    toasts.error('读取邮件内容失败', describeError(err))
  } finally {
    if (detailGate.isLatest(token)) {
      detailLoading.value = false
    }
  }
}

function selectMessage(item: MailboxItem): void {
  closeContextMenu()
  if (selectedId.value === item.messageId && detail.value) return
  if (!selectedId.value && listEl.value && window.innerWidth <= 860) {
    savedListScrollTop.value = listEl.value.scrollTop
  }
  selectedId.value = item.messageId
  void loadDetail(item.messageId)
}

const activeMailbox = computed(() => detail.value?.mailbox ?? items.value.find((it) => it.messageId === selectedId.value) ?? null)

const attachmentParts = computed(() => {
  const parts = detail.value?.parts
  if (!Array.isArray(parts)) return []
  return parts.filter((p) => p.kind === 'attachment')
})

const toRecipients = computed(() => {
  const recips = detail.value?.recipients
  if (!Array.isArray(recips)) return []
  return recips.filter((r) => r.kind === 'to')
})

const ccRecipients = computed(() => {
  const recips = detail.value?.recipients
  if (!Array.isArray(recips)) return []
  return recips.filter((r) => r.kind === 'cc')
})

const htmlSanitizer = ref<Awaited<ReturnType<typeof getSanitizer>> | null>(null)
void getSanitizer().then((dp) => {
  htmlSanitizer.value = dp
})

const renderedHtmlDoc = computed(() => {
  const raw = detail.value?.htmlBody
  const dp = htmlSanitizer.value
  if (!raw || !dp) return ''
  const replaced = raw.replace(/cid:([^"'\s>)]+)/gi, (full, cid: string) => {
    const mapped = cidUrlMap.value[normalizeCid(cid)]
    return mapped ?? full
  })
  const cleanBody = dp.sanitize(replaced, {
    USE_PROFILES: { html: true },
    ADD_TAGS: ['style'],
    FORBID_TAGS: ['script', 'iframe', 'object', 'embed', 'form', 'meta', 'base'],
  })
  const isDark = theme.state.theme === 'dark'
  const bg = isDark ? '#181b21' : '#ffffff'
  const fg = isDark ? '#e8ebf0' : '#1b1f24'
  const link = isDark ? '#5b8dff' : '#2f6fed'
  const quoteBorder = isDark ? '#3a424e' : '#d0d5dd'
  const quoteFg = isDark ? '#9aa4b2' : '#475467'
  return `<!doctype html>
<html>
<head>
<meta charset="utf-8" />
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src blob: data:; style-src 'unsafe-inline';" />
<meta name="color-scheme" content="${isDark ? 'dark' : 'light'}" />
<base target="_blank" />
<style>
  html, body {
    margin: 0;
    padding: 0;
    background: ${bg};
    color: ${fg};
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
    font-size: 14px;
    line-height: 1.65;
    overflow-wrap: anywhere;
  }
  body {
    padding: 20px 24px;
  }
  img, video {
    max-width: 100%;
    height: auto;
  }
  table {
    max-width: 100%;
  }
  a {
    color: ${link};
  }
  blockquote {
    margin: 12px 0;
    padding: 4px 12px;
    border-left: 3px solid ${quoteBorder};
    color: ${quoteFg};
  }
  pre {
    white-space: pre-wrap;
    word-break: break-word;
  }
</style>
</head>
<body>${cleanBody}</body>
</html>`
})

const SENDER_TONES = ['accent', 'teal', 'violet', 'amber', 'rose', 'slate'] as const

function senderInitial(item: MailboxItem): string {
  const label = item.message.fromName || item.message.fromAddress || '?'
  return Array.from(label.trim())[0]?.toUpperCase() || '?'
}

function senderTone(item: MailboxItem): string {
  const key = (item.message.fromAddress || item.message.fromName || '').toLowerCase()
  let hash = 0
  for (let i = 0; i < key.length; i++) {
    hash = (hash * 31 + key.charCodeAt(i)) >>> 0
  }
  return `avatar--${SENDER_TONES[hash % SENDER_TONES.length]}`
}

function spfStatus(val: string | undefined): 'pass' | 'fail' | null {
  const s = (val || '').toLowerCase()
  if (s === 'pass') return 'pass'
  if (s === 'fail' || s === 'softfail') return 'fail'
  return null
}

function mailAuthSummary(msg: MailMessage): string {
  const parts = [
    `SPF: ${msg.spfResult || 'none'}`,
    `DKIM: ${msg.dkimResult || 'none'}`,
    `DMARC: ${msg.dmarcResult || 'none'}`,
    `传输: ${msg.tlsUsed ? 'STARTTLS 加密' : '明文 SMTP'}`,
  ]
  if (msg.remoteIp) parts.push(`来源 IP: ${msg.remoteIp}`)
  return parts.join(' · ')
}

function formatMailTime(unixSeconds: number | undefined | null): string {
  if (!unixSeconds) return '—'
  const d = new Date(unixSeconds * 1000)
  const now = new Date()
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const startOfMsgDay = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const dayDiff = Math.round((startOfToday - startOfMsgDay) / 86400000)
  const hhmm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  if (dayDiff === 0) return hhmm
  if (dayDiff === 1) return `昨天 ${hhmm}`
  if (d.getFullYear() === now.getFullYear()) return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

function formatRecipient(r: MailRecipient): string {
  if (r.name && r.name.toLowerCase() !== r.address.toLowerCase()) {
    return `${r.name} <${r.address}>`
  }
  return r.address
}

// ---------------------------------------------------------------- 状态更新（已读 / 星标 / 归档 / 删除）

const readBusyIds = new Set<string>()
const starBusyIds = new Set<string>()
const moveBusyIds = new Set<string>()

async function setReadState(item: MailboxItem, nextRead: boolean): Promise<void> {
  const messageId = item.messageId
  if (readBusyIds.has(messageId)) return
  const listRow = items.value.find((it) => it.messageId === messageId)
  const detailRow = detail.value?.mailbox.messageId === messageId ? detail.value.mailbox : null
  const currentRead = listRow?.isRead ?? detailRow?.isRead ?? item.isRead
  if (currentRead === nextRead) return

  readBusyIds.add(messageId)
  const prev = currentRead
  item.isRead = nextRead
  if (listRow) listRow.isRead = nextRead
  if (detailRow) detailRow.isRead = nextRead
  if ((listRow?.status ?? detailRow?.status ?? item.status) === 'normal') {
    mailStore.adjustUnread(nextRead ? -1 : 1)
  }
  try {
    await api.patch(`/api/mail/messages/${encodeURIComponent(messageId)}`, {
      isRead: nextRead,
    })
  } catch (err) {
    item.isRead = prev
    if (listRow) listRow.isRead = prev
    if (detailRow) detailRow.isRead = prev
    if ((listRow?.status ?? detailRow?.status ?? item.status) === 'normal') {
      mailStore.adjustUnread(prev ? -1 : 1)
    }
    logError('mail.read', err)
    toasts.error('更新状态失败', describeError(err))
  } finally {
    readBusyIds.delete(messageId)
  }
}

async function toggleStar(item: MailboxItem): Promise<void> {
  const messageId = item.messageId
  if (starBusyIds.has(messageId)) return
  starBusyIds.add(messageId)
  const listRow = items.value.find((it) => it.messageId === messageId)
  const detailRow = detail.value?.mailbox.messageId === messageId ? detail.value.mailbox : null
  const prev = listRow?.isStarred ?? detailRow?.isStarred ?? item.isStarred
  const next = !prev
  item.isStarred = next
  if (listRow) listRow.isStarred = next
  if (detailRow) detailRow.isStarred = next
  try {
    await api.patch(`/api/mail/messages/${encodeURIComponent(messageId)}`, {
      isStarred: next,
    })
    if (tab.value === 'starred' && !next) {
      items.value = items.value.filter((it) => it.messageId !== messageId)
      total.value = Math.max(0, total.value - 1)
      if (selectedId.value === messageId) {
        clearSelection()
      }
    }
  } catch (err) {
    item.isStarred = prev
    if (listRow) listRow.isStarred = prev
    if (detailRow) detailRow.isStarred = prev
    logError('mail.star', err)
    toasts.error('更新星标失败', describeError(err))
  } finally {
    starBusyIds.delete(messageId)
  }
}

async function moveStatus(item: MailboxItem, nextStatus: 'normal' | 'archived'): Promise<void> {
  if (moveBusyIds.has(item.messageId)) return
  moveBusyIds.add(item.messageId)
  try {
    await api.patch(`/api/mail/messages/${encodeURIComponent(item.messageId)}`, {
      status: nextStatus,
    })
    toasts.success(nextStatus === 'archived' ? '已归档' : '已移回收件箱')
    if (selectedId.value === item.messageId) {
      clearSelection()
    }
    await Promise.all([loadMessages(false), mailStore.refreshUnreadCount()])
  } catch (err) {
    logError('mail.status', err)
    toasts.error('操作失败', describeError(err))
  } finally {
    moveBusyIds.delete(item.messageId)
  }
}

const purgeOpen = ref(false)
const purgeTarget = ref<MailboxItem | null>(null)
const purgeBusy = ref(false)

function openPurgeConfirm(item: MailboxItem): void {
  if (purgeBusy.value) return
  closeContextMenu()
  purgeTarget.value = item
  purgeOpen.value = true
}

async function doPurge(): Promise<void> {
  const target = purgeTarget.value
  if (!target || purgeBusy.value) return
  purgeBusy.value = true
  try {
    await api.patch(`/api/mail/messages/${encodeURIComponent(target.messageId)}`, {
      status: 'released',
    })
    toasts.success('已彻底删除邮件', '邮箱空间已释放')
    purgeOpen.value = false
    purgeTarget.value = null
    if (selectedId.value === target.messageId) {
      clearSelection()
    }
    await Promise.all([
      loadMessages(false),
      mailStore.refreshUnreadCount(),
      session.refreshProfile().catch(() => undefined),
    ])
  } catch (err) {
    logError('mail.purge', err)
    toasts.error('删除失败', describeError(err))
  } finally {
    purgeBusy.value = false
  }
}

// ---------------------------------------------------------------- 已归档批量选择与清空

const checkedIds = ref<Set<string>>(new Set())
const lastCheckedId = ref<string | null>(null)
const batchRestoreBusy = ref(false)
const batchPurgeOpen = ref(false)
const batchPurgeBusy = ref(false)
const clearArchivedOpen = ref(false)
const clearArchivedBusy = ref(false)

const checkedCount = computed(() => checkedIds.value.size)
const allArchivedChecked = computed(
  () => tab.value === 'archived' && items.value.length > 0 && checkedIds.value.size === items.value.length,
)
const someArchivedChecked = computed(
  () => tab.value === 'archived' && checkedIds.value.size > 0 && checkedIds.value.size < items.value.length,
)
const anyArchiveBatchBusy = computed(
  () => purgeBusy.value || batchRestoreBusy.value || batchPurgeBusy.value || clearArchivedBusy.value,
)

const clearArchivedMessage = computed(() => {
  if (selectedAddress.value) {
    return `确定清空「${selectedAddress.value}」下的全部已归档邮件吗？`
  }
  if (activeQuery.value) {
    return '确定清空全部已归档邮件吗？（不仅限于当前搜索结果）'
  }
  return `确定清空全部 ${total.value} 封已归档邮件吗？`
})

function clearChecked(): void {
  if (checkedIds.value.size > 0) {
    checkedIds.value = new Set()
  }
  lastCheckedId.value = null
}

function pruneCheckedToVisible(): void {
  if (tab.value !== 'archived' || checkedIds.value.size === 0) {
    clearChecked()
    return
  }
  const visible = new Set(items.value.map((it) => it.messageId))
  const next = new Set<string>()
  for (const id of checkedIds.value) {
    if (visible.has(id)) next.add(id)
  }
  if (next.size !== checkedIds.value.size) {
    checkedIds.value = next
  }
  if (lastCheckedId.value && !visible.has(lastCheckedId.value)) {
    lastCheckedId.value = null
  }
}

function toggleChecked(messageId: string, event?: MouseEvent): void {
  if (tab.value !== 'archived' || anyArchiveBatchBusy.value) return
  const next = new Set(checkedIds.value)
  const shouldCheck = !next.has(messageId)

  if (event?.shiftKey && lastCheckedId.value) {
    const anchorIdx = items.value.findIndex((it) => it.messageId === lastCheckedId.value)
    const curIdx = items.value.findIndex((it) => it.messageId === messageId)
    if (anchorIdx >= 0 && curIdx >= 0) {
      const [start, end] = anchorIdx < curIdx ? [anchorIdx, curIdx] : [curIdx, anchorIdx]
      for (let i = start; i <= end; i += 1) {
        const id = items.value[i].messageId
        if (shouldCheck) next.add(id)
        else next.delete(id)
      }
      checkedIds.value = next
      lastCheckedId.value = messageId
      return
    }
  }

  if (shouldCheck) next.add(messageId)
  else next.delete(messageId)
  checkedIds.value = next
  lastCheckedId.value = messageId
}

function toggleAllChecked(): void {
  if (tab.value !== 'archived' || anyArchiveBatchBusy.value || items.value.length === 0) return
  if (allArchivedChecked.value) {
    clearChecked()
  } else {
    checkedIds.value = new Set(items.value.map((it) => it.messageId))
    lastCheckedId.value = items.value[items.value.length - 1]?.messageId ?? null
  }
}

async function doBatchRestore(): Promise<void> {
  if (anyArchiveBatchBusy.value || checkedIds.value.size === 0) return
  const ids = Array.from(checkedIds.value)
  batchRestoreBusy.value = true
  try {
    const res = await api.post<{ updated: number }>('/api/mail/messages/batch', {
      messageIds: ids,
      action: 'restore',
    })
    const count = res?.updated ?? ids.length
    if (selectedId.value && checkedIds.value.has(selectedId.value)) {
      clearSelection()
    }
    clearChecked()
    toasts.success(`已将 ${count} 封邮件移回收件箱`)
    await Promise.all([loadMessages(false), mailStore.refreshUnreadCount()])
  } catch (err) {
    logError('mail.batch.restore', err)
    toasts.error('批量移回收件箱失败', describeError(err))
  } finally {
    batchRestoreBusy.value = false
  }
}

function openBatchPurgeConfirm(): void {
  if (anyArchiveBatchBusy.value || checkedIds.value.size === 0) return
  closeContextMenu()
  batchPurgeOpen.value = true
}

async function doBatchPurge(): Promise<void> {
  if (batchPurgeBusy.value || checkedIds.value.size === 0) return
  const ids = Array.from(checkedIds.value)
  batchPurgeBusy.value = true
  try {
    const res = await api.post<{ updated: number }>('/api/mail/messages/batch', {
      messageIds: ids,
      action: 'release',
    })
    const count = res?.updated ?? ids.length
    batchPurgeOpen.value = false
    if (selectedId.value && checkedIds.value.has(selectedId.value)) {
      clearSelection()
    }
    clearChecked()
    toasts.success(`已彻底删除 ${count} 封邮件`, '邮箱空间已释放')
    await Promise.all([
      loadMessages(false),
      mailStore.refreshUnreadCount(),
      session.refreshProfile().catch(() => undefined),
    ])
  } catch (err) {
    logError('mail.batch.purge', err)
    toasts.error('批量删除失败', describeError(err))
  } finally {
    batchPurgeBusy.value = false
  }
}

function openClearArchivedConfirm(): void {
  if (anyArchiveBatchBusy.value || total.value === 0) return
  closeContextMenu()
  clearArchivedOpen.value = true
}

async function doClearArchived(): Promise<void> {
  if (clearArchivedBusy.value) return
  clearArchivedBusy.value = true
  try {
    const res = await api.post<{ cleared: number }>('/api/mail/messages/archived/clear', {
      address: selectedAddress.value || '',
    })
    const count = res?.cleared ?? 0
    clearArchivedOpen.value = false
    clearChecked()
    clearSelection()
    toasts.success(`已清空已归档邮件（共 ${count} 封）`, '邮箱空间已释放')
    await Promise.all([
      loadMessages(false),
      mailStore.refreshUnreadCount(),
      session.refreshProfile().catch(() => undefined),
    ])
  } catch (err) {
    logError('mail.archived.clear', err)
    toasts.error('清空已归档失败', describeError(err))
  } finally {
    clearArchivedBusy.value = false
  }
}

// ---------------------------------------------------------------- 附件操作（预览 / 下载 / 存至网盘）

const busyPartIds = ref<Set<number>>(new Set())
const previewOpen = ref(false)
const previewPartTarget = ref<{ messageId: string; part: MailPart } | null>(null)

function isPartBusy(partId: number): boolean {
  return busyPartIds.value.has(partId)
}

function setPartBusy(partId: number, busy: boolean): void {
  const next = new Set(busyPartIds.value)
  if (busy) next.add(partId)
  else next.delete(partId)
  busyPartIds.value = next
}

function openPartPreview(part: MailPart): void {
  const msgId = detail.value?.mailbox.messageId
  if (!msgId) return
  previewPartTarget.value = { messageId: msgId, part }
  previewOpen.value = true
}

function closePartPreview(): void {
  previewOpen.value = false
  previewPartTarget.value = null
}

async function loadMailPreviewPlan(opts?: { forceProxyDecrypt?: boolean }): Promise<DeliveryPlan> {
  const target = previewPartTarget.value
  if (!target) {
    throw new Error('附件信息已失效')
  }
  const streamPreview = isStreamPreviewKind(
    detectPreviewKind(target.part.fileName || '', target.part.contentType || ''),
  )
  const params = await buildDeliveryParams({
    requireStream: streamPreview,
    forceProxyDecrypt: opts?.forceProxyDecrypt,
  })
  return api.post<DeliveryPlan>(
    `/api/mail/messages/${encodeURIComponent(target.messageId)}/parts/${target.part.id}/delivery`,
    { purpose: 'preview', ...params },
  )
}

async function downloadPart(part: MailPart, messageId?: string): Promise<void> {
  const msgId = messageId ?? detail.value?.mailbox.messageId
  if (!msgId || isPartBusy(part.id)) return
  setPartBusy(part.id, true)
  try {
    const params = await buildDeliveryParams({ requireStream: true })
    const plan = await api.post<DeliveryPlan>(
      `/api/mail/messages/${encodeURIComponent(msgId)}/parts/${part.id}/delivery`,
      { purpose: 'download', ...params },
    )
    await downloadWithPlan(plan, part.fileName || `attachment-${part.id}`, true)
  } catch (err) {
    logError('mail.part.delivery', err)
    toasts.error('下载失败', describeError(err))
  } finally {
    setPartBusy(part.id, false)
  }
}

const saveModalOpen = ref(false)
const savePart = ref<MailPart | null>(null)
const saveDest = ref('/')
const saveBusy = ref(false)

function openSaveToDrive(part: MailPart): void {
  savePart.value = part
  saveDest.value = '/'
  saveModalOpen.value = true
}

async function doSaveToDrive(): Promise<void> {
  if (saveBusy.value) return
  const msgId = detail.value?.mailbox.messageId
  const part = savePart.value
  if (!msgId || !part) return
  saveBusy.value = true
  try {
    const node = await api.post<UserNode>(
      `/api/mail/messages/${encodeURIComponent(msgId)}/parts/${part.id}/save`,
      { parentPath: saveDest.value || '/', conflictAction: 'rename' },
    )
    toasts.success(`已保存到网盘：${node.path}`)
    saveModalOpen.value = false
    savePart.value = null
    void session.refreshProfile().catch(() => undefined)
  } catch (err) {
    logError('mail.part.save', err)
    toasts.error('保存到网盘失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

// ---------------------------------------------------------------- 右键上下文菜单

interface MailContextMenu {
  item: MailboxItem
  x: number
  y: number
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  close: closeContextMenu,
} = useContextMenu<MailContextMenu>()

function onRowContextMenu(item: MailboxItem, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function runMenuAction(fn: (item: MailboxItem) => void): void {
  const item = contextMenu.value?.item
  closeContextMenu()
  if (item) fn(item)
}

// ---------------------------------------------------------------- 键盘快捷键与监听

function onDocumentClick(event: MouseEvent): void {
  const target = event.target as HTMLElement | null
  if (addrFilterOpen.value && addrFilterRef.value && !addrFilterRef.value.contains(target)) {
    addrFilterOpen.value = false
  }
}

function stepSelection(offset: 1 | -1): void {
  if (items.value.length === 0) return
  const idx = selectedId.value
    ? items.value.findIndex((it) => it.messageId === selectedId.value)
    : -1
  const nextIdx =
    idx < 0
      ? offset > 0
        ? 0
        : items.value.length - 1
      : Math.max(0, Math.min(items.value.length - 1, idx + offset))
  selectMessage(items.value[nextIdx])
}

function onDocumentKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    if (addrFilterOpen.value || contextMenu.value) {
      addrFilterOpen.value = false
      closeContextMenu()
      return
    }
    if (checkedCount.value > 0 && !batchPurgeOpen.value && !clearArchivedOpen.value) {
      clearChecked()
    }
    return
  }
  if (event.ctrlKey || event.metaKey || event.altKey) {
    return
  }
  const target = event.target as HTMLElement | null
  const inInput =
    target?.tagName === 'INPUT' ||
    target?.tagName === 'TEXTAREA' ||
    target?.tagName === 'SELECT' ||
    Boolean(target?.isContentEditable)

  if (
    inInput ||
    addressModalOpen.value ||
    saveModalOpen.value ||
    purgeOpen.value ||
    batchPurgeOpen.value ||
    clearArchivedOpen.value ||
    previewOpen.value ||
    hasOpenOverlay()
  ) {
    return
  }

  if (event.key === 'j' || event.key === 'ArrowDown') {
    event.preventDefault()
    stepSelection(1)
  } else if (event.key === 'k' || event.key === 'ArrowUp') {
    event.preventDefault()
    stepSelection(-1)
  } else if (event.key.toLowerCase() === 's' && activeMailbox.value) {
    event.preventDefault()
    void toggleStar(activeMailbox.value)
  } else if (
    event.key.toLowerCase() === 'e' &&
    activeMailbox.value &&
    activeMailbox.value.status === 'normal'
  ) {
    event.preventDefault()
    void moveStatus(activeMailbox.value, 'archived')
  } else if (event.key.toLowerCase() === 'u' && activeMailbox.value) {
    event.preventDefault()
    void setReadState(activeMailbox.value, !activeMailbox.value.isRead)
  }
}

onMounted(() => {
  document.addEventListener('click', onDocumentClick)
  document.addEventListener('keydown', onDocumentKeydown)
  void Promise.all([loadAddresses(), loadMessages(false), mailStore.refreshUnreadCount()])
})

onBeforeUnmount(() => {
  addressesGate.next()
  listGate.next()
  detailGate.next()
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
  }
  document.removeEventListener('click', onDocumentClick)
  document.removeEventListener('keydown', onDocumentKeydown)
})

// ---------------------------------------------------------------- 自绘滚动条

const listEl = ref<HTMLElement | null>(null)
const listScroll = useOverlayScroll(listEl, 'y')

const readerEl = ref<HTMLElement | null>(null)
const readerScroll = useOverlayScroll(readerEl, 'y')
</script>

<template>
  <div class="mail">
    <!-- 统一顶部命令栏 -->
    <header class="mail-topbar">
      <div class="mail-topbar__left">
        <button
          type="button"
          class="mail-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="mail-search">
          <AppIcon name="search" :size="15" class="mail-search__icon" />
          <input
            v-model="searchInput"
            type="text"
            class="mail-search__input"
            placeholder="搜索主题、发件人或正文…"
            aria-label="搜索邮件"
          />
          <button
            v-if="searchInput"
            type="button"
            class="mail-search__clear"
            aria-label="清空搜索"
            @click="clearSearch"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="mail-topbar__right">
        <AppButton
          size="sm"
          icon="settings"
          class="mail-topbar__btn"
          title="管理地址"
          aria-label="管理地址"
          @click="addressModalOpen = true"
        >
          <span class="mail-btn-label">管理地址</span>
        </AppButton>

        <button
          type="button"
          class="mail-iconbtn"
          title="刷新邮件"
          aria-label="刷新邮件"
          @click="refreshAll"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': loading }" />
        </button>
      </div>
    </header>

    <!-- 邮箱子栏：收件箱 / 星标 / 已归档 -->
    <div class="mail-subbar">
      <div class="mail-tabs" role="tablist" aria-label="邮件视图">
        <button
          type="button"
          role="tab"
          class="mail-tab"
          :class="{ 'mail-tab--active': tab === 'inbox' }"
          :aria-selected="tab === 'inbox'"
          @click="switchTab('inbox')"
        >
          <span>收件箱</span>
          <span v-if="mailStore.unreadInbox.value > 0" class="mail-tab__count">
            {{ mailStore.unreadInbox.value > 99 ? '99+' : mailStore.unreadInbox.value }}
          </span>
        </button>

        <button
          type="button"
          role="tab"
          class="mail-tab"
          :class="{ 'mail-tab--active': tab === 'starred' }"
          :aria-selected="tab === 'starred'"
          @click="switchTab('starred')"
        >
          <span>星标</span>
        </button>

        <button
          type="button"
          role="tab"
          class="mail-tab"
          :class="{ 'mail-tab--active': tab === 'archived' }"
          :aria-selected="tab === 'archived'"
          @click="switchTab('archived')"
        >
          <span>已归档</span>
        </button>
      </div>

      <div class="mail-subbar__right">
        <button
          v-if="tab !== 'archived'"
          type="button"
          class="mail-filter-chip"
          :class="{ 'mail-filter-chip--active': unreadOnly }"
          :aria-pressed="unreadOnly"
          @click="toggleUnreadOnly"
        >
          <span>仅看未读</span>
        </button>

        <template v-else-if="checkedCount > 0">
          <div class="mail-batch-bar">
            <span class="mail-batch-pill">
              <span>已选 {{ checkedCount }} 封</span>
              <button
                type="button"
                class="mail-batch-pill__clear"
                title="取消选择"
                aria-label="取消选择"
                :disabled="anyArchiveBatchBusy"
                @click="clearChecked"
              >
                <AppIcon name="close" :size="12" />
              </button>
            </span>
            <AppButton
              size="sm"
              icon="ri-inbox-unarchive-line"
              :loading="batchRestoreBusy"
              :disabled="anyArchiveBatchBusy"
              @click="doBatchRestore"
            >
              移回收件箱
            </AppButton>
            <AppButton
              size="sm"
              variant="danger"
              icon="trash"
              :loading="batchPurgeBusy"
              :disabled="anyArchiveBatchBusy"
              @click="openBatchPurgeConfirm"
            >
              彻底删除
            </AppButton>
          </div>
        </template>

        <template v-else>
          <span class="mail-subbar__total">共 {{ total }} 封</span>
          <AppButton
            size="sm"
            variant="danger"
            icon="trash"
            :disabled="total === 0 || anyArchiveBatchBusy"
            :loading="clearArchivedBusy"
            @click="openClearArchivedConfirm"
          >
            清空已归档
          </AppButton>
        </template>

        <span v-if="tab !== 'archived'" class="mail-subbar__total">共 {{ total }} 封</span>
      </div>
    </div>

    <!-- 主分栏：左侧邮件列表 + 右侧阅读器 -->
    <div class="mail-split" :class="{ 'mail-split--reading': !!selectedId }">
      <section class="mail-list-pane ovscroll-layer ovscroll-layer--y" aria-label="邮件列表">
        <div ref="listEl" class="mail-list ovscroll">
          <div v-if="loading && items.length === 0" class="mail-list__empty">
            <span class="spinner" />
            <p class="faint">正在加载邮件…</p>
          </div>

          <div v-else-if="items.length === 0" class="mail-list__empty">
            <div class="mail-empty__emblem">
              <AppIcon :name="activeQuery ? 'search' : 'mail'" :size="26" />
            </div>
            <p class="mail-empty__title">
              {{
                activeQuery
                  ? '没有匹配的邮件'
                  : tab === 'starred'
                    ? '暂无星标邮件'
                    : tab === 'archived'
                      ? '暂无已归档邮件'
                      : '收件箱为空'
              }}
            </p>
            <AppButton
              v-if="!activeQuery && addresses.length === 0"
              size="sm"
              variant="primary"
              @click="addressModalOpen = true"
            >
              绑定收信地址
            </AppButton>
          </div>

          <template v-else>
            <div v-if="tab === 'archived'" class="mail-selectbar">
              <label class="mail-selectbar__all">
                <span
                  class="mcheck"
                  :class="{
                    'mcheck--checked': allArchivedChecked,
                    'mcheck--indeterminate': someArchivedChecked,
                    'mcheck--disabled': anyArchiveBatchBusy,
                  }"
                >
                  <input
                    type="checkbox"
                    class="mcheck__native"
                    :checked="allArchivedChecked"
                    :indeterminate.prop="someArchivedChecked"
                    :disabled="anyArchiveBatchBusy"
                    aria-label="全选当前已加载的已归档邮件"
                    @change="toggleAllChecked"
                  />
                  <AppIcon
                    v-if="allArchivedChecked"
                    name="check"
                    :size="11"
                    class="mcheck__icon"
                  />
                  <span v-else-if="someArchivedChecked" class="mcheck__dash" />
                </span>
                <span class="mail-selectbar__label">
                  {{
                    checkedCount > 0
                      ? `已选 ${checkedCount} / ${items.length} 封`
                      : items.length < total
                        ? `全选已加载 (${items.length})`
                        : '全选'
                  }}
                </span>
              </label>

              <button
                v-if="checkedCount > 0"
                type="button"
                class="mail-selectbar__cancel"
                :disabled="anyArchiveBatchBusy"
                @click="clearChecked"
              >
                取消选择
              </button>
              <span v-else class="mail-selectbar__hint">Shift 可连选</span>
            </div>

            <div
              v-for="item in items"
              :key="item.messageId"
              class="mrow"
              :class="{
                'mrow--active': selectedId === item.messageId,
                'mrow--archived': tab === 'archived',
                'mrow--checked': tab === 'archived' && checkedIds.has(item.messageId),
                'mrow--unread': !item.isRead,
              }"
              tabindex="0"
              @click="selectMessage(item)"
              @keydown.enter.self="selectMessage(item)"
              @keydown.space.self.prevent="selectMessage(item)"
              @contextmenu="onRowContextMenu(item, $event)"
            >
              <span
                v-if="tab === 'archived'"
                class="mrow__check"
                title="勾选（按住 Shift 可区间连选）"
                @click.stop="toggleChecked(item.messageId, $event)"
              >
                <span
                  class="mcheck"
                  :class="{
                    'mcheck--checked': checkedIds.has(item.messageId),
                    'mcheck--disabled': anyArchiveBatchBusy,
                  }"
                >
                  <input
                    type="checkbox"
                    class="mcheck__native"
                    :checked="checkedIds.has(item.messageId)"
                    :disabled="anyArchiveBatchBusy"
                    :aria-label="`选择邮件 ${item.message.subject || '(无主题)'}`"
                    @click.prevent
                    @keydown.space.stop.prevent="toggleChecked(item.messageId)"
                  />
                  <AppIcon
                    v-if="checkedIds.has(item.messageId)"
                    name="check"
                    :size="11"
                    class="mcheck__icon"
                  />
                </span>
              </span>

              <span
                v-else
                class="mrow__avatar"
                :class="senderTone(item)"
                aria-hidden="true"
              >
                {{ senderInitial(item) }}
              </span>

              <div class="mrow__body">
                <div class="mrow__top">
                  <span class="mrow__sender-wrap">
                    <span v-if="!item.isRead" class="mrow__dot" aria-label="未读" />
                    <span class="truncate mrow__sender">
                      {{ item.message.fromName || item.message.fromAddress || '(未知发件人)' }}
                    </span>
                    <AppIcon
                      v-if="item.message.attachmentCount > 0"
                      name="ri-attachment-2"
                      :size="14"
                      class="mrow__clip"
                    />
                  </span>
                  <span class="mrow__time" :title="formatTime(item.message.sentAt)">
                    {{ formatMailTime(item.message.sentAt) }}
                  </span>
                </div>

                <div class="mrow__mid">
                  <span class="truncate mrow__subject">
                    {{ item.message.subject || '(无主题)' }}
                  </span>
                  <button
                    type="button"
                    class="mrow__star"
                    :class="{ 'mrow__star--on': item.isStarred }"
                    :title="item.isStarred ? '取消星标' : '添加星标'"
                    :aria-label="item.isStarred ? '取消星标' : '添加星标'"
                    @click.stop="toggleStar(item)"
                  >
                    <AppIcon
                      :name="item.isStarred ? 'ri-star-fill' : 'ri-star-line'"
                      :size="14"
                    />
                  </button>
                </div>

                <p class="truncate mrow__snippet">
                  {{ item.message.snippet || '（无正文摘要）' }}
                </p>
              </div>
            </div>

            <div v-if="items.length < total" class="mail-list__more">
              <AppButton size="sm" :loading="loadingMore" @click="loadMessages(true)">
                加载更多（还有 {{ total - items.length }} 封）
              </AppButton>
            </div>
          </template>
        </div>

        <OverlayScrollTrack :scroll="listScroll" />
      </section>

      <section class="mail-reader-pane" aria-label="邮件阅读区">
        <!-- 未选中邮件 -->
        <div v-if="!selectedId" class="reader-idle">
          <div class="mail-empty__emblem">
            <AppIcon name="mail" :size="28" />
          </div>
          <p class="mail-empty__title">选择邮件阅读</p>
          <AppButton
            v-if="!primaryAddress"
            size="sm"
            variant="primary"
            @click="addressModalOpen = true"
          >
            绑定收信地址
          </AppButton>
        </div>

        <!-- 已选中邮件 -->
        <template v-else>
          <header v-if="activeMailbox" class="reader-bar">
            <div class="reader-bar__left">
              <AppButton
                size="sm"
                variant="ghost"
                icon="chevronLeft"
                class="reader-bar__back"
                @click="clearSelection"
              >
                返回列表
              </AppButton>

              <AppButton
                size="sm"
                variant="ghost"
                :icon="activeMailbox.isRead ? 'ri-mail-unread-line' : 'ri-mail-open-line'"
                @click="setReadState(activeMailbox, !activeMailbox.isRead)"
              >
                {{ activeMailbox.isRead ? '标为未读' : '标为已读' }}
              </AppButton>

              <AppButton
                size="sm"
                variant="ghost"
                :icon="activeMailbox.isStarred ? 'ri-star-fill' : 'ri-star-line'"
                @click="toggleStar(activeMailbox)"
              >
                {{ activeMailbox.isStarred ? '取消星标' : '添加星标' }}
              </AppButton>

              <AppButton
                v-if="activeMailbox.status === 'normal'"
                size="sm"
                variant="ghost"
                icon="ri-inbox-archive-line"
                @click="moveStatus(activeMailbox, 'archived')"
              >
                归档邮件
              </AppButton>

              <template v-else-if="activeMailbox.status === 'archived'">
                <AppButton
                  size="sm"
                  variant="ghost"
                  icon="ri-inbox-unarchive-line"
                  @click="moveStatus(activeMailbox, 'normal')"
                >
                  移回收件箱
                </AppButton>
                <AppButton
                  size="sm"
                  variant="ghost"
                  icon="trash"
                  class="reader-bar__danger"
                  @click="openPurgeConfirm(activeMailbox)"
                >
                  彻底删除邮件
                </AppButton>
              </template>
            </div>
          </header>

          <div class="reader-scroll ovscroll-layer ovscroll-layer--y">
            <div ref="readerEl" class="reader-body ovscroll">
              <div v-if="detailLoading && !detail" class="reader-loading">
                <span class="spinner" />
                <p class="faint">正在加载邮件正文…</p>
              </div>

              <template v-else-if="detail">
                <div class="reader__header">
                  <div class="reader__subject-row">
                    <h2 class="reader__subject">
                      {{ detail.mailbox.message.subject || '(无主题)' }}
                    </h2>
                    <span
                      v-if="detail.mailbox.status === 'archived' && detail.mailbox.purgeAt > 0"
                      class="badge badge--warn"
                    >
                      将于 {{ formatTime(detail.mailbox.purgeAt) }} 清理
                    </span>
                  </div>

                  <div class="reader__meta">
                    <span class="reader__avatar" :class="senderTone(detail.mailbox)">
                      {{ senderInitial(detail.mailbox) }}
                    </span>

                    <div class="reader__meta-lines">
                      <div class="reader__sender-line">
                        <span class="reader__sender-name">
                          {{ detail.mailbox.message.fromName || detail.mailbox.message.fromAddress }}
                        </span>
                        <button
                          v-if="
                            detail.mailbox.message.fromName &&
                            detail.mailbox.message.fromAddress &&
                            detail.mailbox.message.fromName.toLowerCase() !==
                              detail.mailbox.message.fromAddress.toLowerCase()
                          "
                          type="button"
                          class="reader__sender-addr"
                          title="复制发件人地址"
                          @click="copyEmail(detail.mailbox.message.fromAddress)"
                        >
                          &lt;{{ detail.mailbox.message.fromAddress }}&gt;
                        </button>
                        <button
                          v-else-if="detail.mailbox.message.fromAddress"
                          type="button"
                          class="reader__sender-copy"
                          title="复制发件人地址"
                          aria-label="复制发件人地址"
                          @click="copyEmail(detail.mailbox.message.fromAddress)"
                        >
                          <AppIcon name="copy" :size="13" />
                        </button>
                        <span
                          v-if="spfStatus(detail.mailbox.message.spfResult) === 'pass'"
                          class="reader__spf reader__spf--pass"
                          :title="mailAuthSummary(detail.mailbox.message)"
                          aria-label="SPF 校验通过"
                        >
                          <AppIcon name="ri-checkbox-circle-fill" :size="14" />
                        </span>
                        <span
                          v-else-if="spfStatus(detail.mailbox.message.spfResult) === 'fail'"
                          class="reader__spf reader__spf--fail"
                          :title="mailAuthSummary(detail.mailbox.message)"
                          aria-label="SPF 校验未通过"
                        >
                          <AppIcon name="ri-error-warning-fill" :size="14" />
                        </span>
                        <span
                          v-if="detail.mailbox.message.dkimResult || detail.mailbox.message.dmarcResult || detail.mailbox.message.tlsUsed"
                          class="reader__auth-pills"
                          :title="mailAuthSummary(detail.mailbox.message)"
                        >
                          <span
                            v-if="detail.mailbox.message.tlsUsed"
                            class="reader__auth-pill reader__auth-pill--pass"
                          >
                            TLS
                          </span>
                          <span
                            v-if="spfStatus(detail.mailbox.message.dkimResult)"
                            class="reader__auth-pill"
                            :class="`reader__auth-pill--${spfStatus(detail.mailbox.message.dkimResult)}`"
                          >
                            DKIM
                          </span>
                          <span
                            v-if="spfStatus(detail.mailbox.message.dmarcResult)"
                            class="reader__auth-pill"
                            :class="`reader__auth-pill--${spfStatus(detail.mailbox.message.dmarcResult)}`"
                          >
                            DMARC
                          </span>
                        </span>
                      </div>

                      <div class="reader__submeta">
                        <span class="reader__time">
                          {{ formatTime(detail.mailbox.message.sentAt) }}
                        </span>
                        <span v-if="toRecipients.length > 0" class="reader__to">
                          <span class="reader__recip-label">收件人：</span>
                          <span class="reader__recip-val">
                            {{ toRecipients.map(formatRecipient).join('、') }}
                          </span>
                        </span>
                      </div>

                      <div v-if="ccRecipients.length > 0" class="reader__cc">
                        <span class="reader__recip-label">抄送：</span>
                        <span class="reader__recip-val">
                          {{ ccRecipients.map(formatRecipient).join('、') }}
                        </span>
                      </div>
                    </div>
                  </div>
                </div>

                <div v-if="attachmentParts.length > 0" class="reader__attachments">
                  <div
                    v-for="part in attachmentParts"
                    :key="part.id"
                    class="att-chip"
                  >
                    <FileKindIcon :name="part.fileName || 'file'" :size="18" />
                    <div class="att-chip__meta">
                      <span class="truncate att-chip__name" :title="part.fileName">
                        {{ part.fileName || `attachment-${part.id}` }}
                      </span>
                      <span class="att-chip__size">{{ formatBytes(part.sizePlain) }}</span>
                    </div>
                    <div class="att-chip__actions">
                      <button
                        v-if="canPreviewPart"
                        type="button"
                        class="att-chip__btn"
                        title="预览附件"
                        aria-label="预览附件"
                        :disabled="isPartBusy(part.id)"
                        @click="openPartPreview(part)"
                      >
                        <AppIcon name="eye" :size="14" />
                      </button>
                      <button
                        v-if="canDownloadPart"
                        type="button"
                        class="att-chip__btn"
                        title="下载附件"
                        aria-label="下载附件"
                        :disabled="isPartBusy(part.id)"
                        @click="downloadPart(part)"
                      >
                        <AppIcon name="download" :size="14" />
                      </button>
                      <button
                        v-if="canSaveToDrive"
                        type="button"
                        class="att-chip__btn"
                        title="存至网盘"
                        aria-label="存至网盘"
                        :disabled="isPartBusy(part.id)"
                        @click="openSaveToDrive(part)"
                      >
                        <AppIcon name="folder" :size="14" />
                      </button>
                    </div>
                  </div>
                </div>

                <div class="reader__content">
                  <button
                    v-if="detail.htmlBody && detail.textBody"
                    type="button"
                    class="reader__mode-btn"
                    :title="bodyMode === 'html' ? '切换为纯文本' : '切换为 HTML 视图'"
                    :aria-label="bodyMode === 'html' ? '切换为纯文本' : '切换为 HTML 视图'"
                    @click="bodyMode = bodyMode === 'html' ? 'text' : 'html'"
                  >
                    <AppIcon
                      :name="bodyMode === 'html' ? 'ri-file-text-line' : 'ri-code-s-slash-line'"
                      :size="15"
                    />
                  </button>
                  <iframe
                    v-if="bodyMode === 'html' && detail.htmlBody"
                    sandbox="allow-popups allow-popups-to-escape-sandbox"
                    referrerpolicy="no-referrer"
                    :srcdoc="renderedHtmlDoc"
                    title="邮件正文"
                    class="reader__iframe"
                  />
                  <pre
                    v-else-if="detail.textBody"
                    class="reader__plain"
                    :class="{ 'reader__plain--with-toggle': Boolean(detail.htmlBody) }"
                  >{{ detail.textBody }}</pre>
                  <p v-else class="faint reader__no-body">此邮件暂无正文内容</p>
                </div>
              </template>
            </div>

            <OverlayScrollTrack :scroll="readerScroll" />
          </div>
        </template>
      </section>
    </div>

    <!-- 底部状态栏 -->
    <footer class="mail-status">
      <div v-if="addresses.length > 0" ref="addrFilterRef" class="addr-filter">
        <button
          type="button"
          class="addr-filter__trigger"
          :class="{ 'addr-filter__trigger--active': !!selectedAddress }"
          aria-haspopup="menu"
          :aria-expanded="addrFilterOpen"
          @click="addrFilterOpen = !addrFilterOpen"
        >
          <span class="truncate">收信地址：{{ selectedAddress || '聚合显示全部地址' }}</span>
          <AppIcon
            :name="addrFilterOpen ? 'ri-arrow-down-s-line' : 'ri-arrow-up-s-line'"
            :size="14"
          />
        </button>

        <div v-if="addrFilterOpen" class="addr-filter__menu" role="menu">
          <button
            type="button"
            class="addr-filter__item"
            :class="{ 'addr-filter__item--active': !selectedAddress }"
            role="menuitem"
            @click="selectFilterAddress('')"
          >
            <span>聚合显示全部地址</span>
            <AppIcon v-if="!selectedAddress" name="check" :size="14" />
          </button>

          <hr class="mmenu__sep" />

          <button
            v-for="item in addresses"
            :key="item.address"
            type="button"
            class="addr-filter__item"
            :class="{ 'addr-filter__item--active': selectedAddress === item.address }"
            role="menuitem"
            @click="selectFilterAddress(item.address)"
          >
            <span class="truncate">{{ item.address }}</span>
            <span v-if="item.status !== 'active'" class="badge badge--danger">已停用</span>
            <AppIcon v-if="selectedAddress === item.address" name="check" :size="14" />
          </button>
        </div>
      </div>

      <button
        v-else
        type="button"
        class="mail-status__bind"
        @click="addressModalOpen = true"
      >
        绑定收信地址
      </button>

      <span class="mail-status__quota">
        邮件空间：{{ formatBytes(session.mailStorageUsed.value) }} /
        {{
          session.mailStorageLimit.value === null
            ? '不限'
            : formatBytes(session.mailStorageLimit.value)
        }}
      </span>
    </footer>

    <!-- 右键上下文菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="mmenu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="mmenu__item" role="menuitem" @click="runMenuAction((item) => setReadState(item, !item.isRead))">
          <AppIcon
            :name="contextMenu.item.isRead ? 'ri-mail-unread-line' : 'ri-mail-open-line'"
            :size="15"
          />
          <span>{{ contextMenu.item.isRead ? '标为未读' : '标为已读' }}</span>
        </button>

        <button type="button" class="mmenu__item" role="menuitem" @click="runMenuAction(toggleStar)">
          <AppIcon
            :name="contextMenu.item.isStarred ? 'ri-star-line' : 'ri-star-fill'"
            :size="15"
          />
          <span>{{ contextMenu.item.isStarred ? '取消星标' : '添加星标' }}</span>
        </button>

        <button
          v-if="contextMenu.item.status === 'normal'"
          type="button"
          class="mmenu__item"
          role="menuitem"
          @click="runMenuAction((item) => moveStatus(item, 'archived'))"
        >
          <AppIcon name="ri-inbox-archive-line" :size="15" />
          <span>归档邮件</span>
        </button>

        <template v-else-if="contextMenu.item.status === 'archived'">
          <button
            type="button"
            class="mmenu__item"
            role="menuitem"
            @click="runMenuAction((item) => moveStatus(item, 'normal'))"
          >
            <AppIcon name="ri-inbox-unarchive-line" :size="15" />
            <span>移回收件箱</span>
          </button>
          <hr class="mmenu__sep" />
          <button
            type="button"
            class="mmenu__item mmenu__item--danger"
            role="menuitem"
            @click="runMenuAction(openPurgeConfirm)"
          >
            <AppIcon name="trash" :size="15" />
            <span>彻底删除邮件</span>
          </button>
        </template>
      </div>
    </Teleport>

    <!-- 邮箱地址管理弹窗 -->
    <MailAddressModal
      :open="addressModalOpen"
      @close="addressModalOpen = false"
      @updated="onAddressesUpdated"
    />

    <!-- 保存附件到网盘弹窗 -->
    <AppModal
      :open="saveModalOpen"
      :title="`保存「${savePart?.fileName || '附件'}」到网盘`"
      :busy="saveBusy"
      @close="saveModalOpen = false"
    >
      <FolderPicker v-model="saveDest" />
      <template #footer>
        <span class="faint mail__save-dest">
          当前目标：<code class="mono">{{ saveDest }}</code>
        </span>
        <AppButton :disabled="saveBusy" @click="saveModalOpen = false">取消</AppButton>
        <AppButton variant="primary" :loading="saveBusy" @click="doSaveToDrive">
          保存到此目录
        </AppButton>
      </template>
    </AppModal>

    <!-- 彻底删除确认 -->
    <ConfirmDialog
      :open="purgeOpen"
      title="彻底删除邮件"
      :message="`确定彻底删除「${purgeTarget?.message.subject || '(无主题)'}」吗？`"
      detail="删除后无法还原，对应邮箱空间将立即释放。"
      confirm-text="彻底删除"
      danger
      :busy="purgeBusy"
      @close="purgeOpen = false"
      @confirm="doPurge"
    />

    <!-- 批量删除确认 -->
    <ConfirmDialog
      :open="batchPurgeOpen"
      title="批量删除邮件"
      :message="`确定彻底删除选中的 ${checkedCount} 封已归档邮件吗？`"
      detail="删除后无法还原，占用的邮箱空间将立即释放。"
      confirm-text="彻底删除"
      danger
      :busy="batchPurgeBusy"
      @close="batchPurgeOpen = false"
      @confirm="doBatchPurge"
    />

    <!-- 清空已归档确认 -->
    <ConfirmDialog
      :open="clearArchivedOpen"
      title="清空已归档"
      :message="clearArchivedMessage"
      detail="清空后无法还原，占用的邮箱空间将立即释放。"
      confirm-text="清空已归档"
      danger
      :busy="clearArchivedBusy"
      @close="clearArchivedOpen = false"
      @confirm="doClearArchived"
    />

    <FilePreviewModal
      :open="previewOpen"
      :file-name="previewPartTarget?.part.fileName || (previewPartTarget ? `attachment-${previewPartTarget.part.id}` : '')"
      :file-size="previewPartTarget?.part.sizePlain ?? null"
      :load-plan="previewPartTarget ? loadMailPreviewPlan : null"
      :downloadable="canDownloadPart"
      @close="closePartPreview"
      @download-file="previewPartTarget && downloadPart(previewPartTarget.part, previewPartTarget.messageId)"
    />
  </div>
</template>

<style scoped>
.mail {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

/* ---------------------------------------------------------------- 顶部命令栏 */

.mail-topbar {
  height: var(--topbar-h);
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface);
}

.mail-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.mail-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.mail-burger {
  display: none;
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.mail-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .mail-burger {
    display: inline-flex;
  }
}

.mail-search {
  position: relative;
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  max-width: 360px;
  height: var(--control-h-sm);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.mail-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.mail-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.mail-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.mail-search__input {
  flex: 1;
  min-width: 0;
  height: 100%;
  min-height: 0;
  border: 0;
  background: transparent;
  padding: 0 var(--sp-2);
  font-size: var(--fs-xs);
  line-height: 1;
  color: var(--c-text);
  outline: none;
}

.mail-search__input::placeholder {
  color: var(--c-text-faint);
}

.mail-search__clear {
  width: 22px;
  height: 22px;
  margin-right: 3px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.mail-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.mail-iconbtn {
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.mail-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 二级子栏 */

.mail-subbar {
  min-height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface);
  flex-wrap: wrap;
}

.mail-tabs {
  min-width: 0;
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.mail-tabs::-webkit-scrollbar {
  display: none;
}

.mail-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: none;
  height: 44px;
  padding: 0 var(--sp-3);
  border: 0;
  border-bottom: 2px solid transparent;
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-sm);
  font-weight: 550;
  white-space: nowrap;
  cursor: pointer;
  transition: color 0.12s ease, border-color 0.12s ease;
}

.mail-tab:hover {
  color: var(--c-text);
}

.mail-tab--active {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
}

.mail-tab__count {
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  line-height: 18px;
  text-align: center;
}

.mail-subbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: 5px 0;
}

.mail-batch-bar {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.mail-batch-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 6px 0 10px;
  border-radius: var(--r-pill);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.mail-batch-pill__clear {
  width: 18px;
  height: 18px;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.mail-batch-pill__clear:hover:not(:disabled) {
  background: color-mix(in srgb, var(--c-accent) 18%, transparent);
}

.mail-filter-chip {
  height: 26px;
  padding: 0 var(--sp-3);
  border-radius: var(--r-pill);
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  cursor: pointer;
}

.mail-filter-chip:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.mail-filter-chip--active {
  border-color: var(--c-accent);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-weight: 550;
}

.mail-subbar__total {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 分栏工作区 */

.mail-split {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

.mail-list-pane {
  width: 360px;
  flex: none;
  display: flex;
  min-height: 0;
  border-right: 1px solid var(--c-border);
  background: var(--c-surface);
}

.mail-list {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.mail-list__empty,
.reader-idle,
.reader-loading {
  flex: 1;
  min-height: 240px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) var(--sp-4);
  text-align: center;
}

.mail-empty__emblem {
  width: 54px;
  height: 54px;
  border-radius: 14px;
  border: 1.5px dashed var(--c-border-strong);
  background: var(--c-surface-2);
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: var(--sp-1);
}

.mail-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.mail-selectbar {
  position: sticky;
  top: 0;
  z-index: 2;
  height: 36px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: 0 var(--sp-4);
  border-left: 3px solid transparent;
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
}

.mail-selectbar__all {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  cursor: pointer;
  user-select: none;
}

.mail-selectbar__label {
  font-size: var(--fs-xs);
  font-weight: 550;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.mail-selectbar__hint {
  font-size: 11px;
  color: var(--c-text-faint);
  white-space: nowrap;
}

.mail-selectbar__cancel {
  border: 0;
  padding: 2px 6px;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
  cursor: pointer;
  white-space: nowrap;
}

.mail-selectbar__cancel:hover:not(:disabled) {
  background: var(--c-hover);
}

.mcheck {
  position: relative;
  width: 16px;
  height: 16px;
  flex: none;
  border-radius: 4px;
  border: 1.5px solid var(--c-border-strong);
  background: var(--c-surface);
  color: #fff;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.mcheck:hover:not(.mcheck--disabled) {
  border-color: var(--c-accent);
}

.mcheck:has(.mcheck__native:focus-visible) {
  outline: 2px solid color-mix(in srgb, var(--c-accent) 45%, transparent);
  outline-offset: 1px;
}

.mcheck--checked,
.mcheck--indeterminate {
  border-color: var(--c-accent);
  background: var(--c-accent);
}

.mcheck--disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.mcheck__native {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  margin: 0;
  opacity: 0;
  cursor: pointer;
}

.mcheck__icon {
  pointer-events: none;
}

.mcheck__dash {
  width: 8px;
  height: 2px;
  border-radius: 1px;
  background: #fff;
  pointer-events: none;
}

.mrow {
  padding: 13px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  border-left: 3px solid transparent;
  display: flex;
  flex-direction: row;
  align-items: flex-start;
  gap: var(--sp-3);
  cursor: pointer;
  user-select: none;
  transition: background-color 0.1s ease, border-color 0.1s ease;
}

.mrow--archived {
  gap: 10px;
}

.mrow__check {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  padding-top: 2px;
  flex: none;
  cursor: pointer;
}

.mrow--checked:not(.mrow--active) {
  background: color-mix(in srgb, var(--c-accent) 7%, var(--c-surface));
  border-left-color: color-mix(in srgb, var(--c-accent) 45%, transparent);
}

.mrow__avatar {
  width: 34px;
  height: 34px;
  margin-top: 2px;
  border-radius: 50%;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-sm);
  font-weight: 650;
}

.avatar--accent {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.avatar--teal {
  background: color-mix(in srgb, var(--c-success) 14%, transparent);
  color: var(--c-success);
}

.avatar--violet {
  background: color-mix(in srgb, var(--c-video) 15%, transparent);
  color: var(--c-video);
}

.avatar--amber {
  background: color-mix(in srgb, var(--c-audio) 15%, transparent);
  color: var(--c-audio);
}

.avatar--rose {
  background: color-mix(in srgb, var(--c-danger) 13%, transparent);
  color: var(--c-danger);
}

.avatar--slate {
  background: var(--c-surface-sunken);
  color: var(--c-text-muted);
}

.mrow__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.mrow:hover {
  background: var(--c-surface-2);
}

.mrow--active,
.mrow--active:hover {
  background: var(--c-accent-weak);
  border-left-color: var(--c-accent);
}

.mrow__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.mrow__sender-wrap {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.mrow__dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--c-accent);
  flex: none;
}

.mrow__sender {
  font-size: 14px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--c-text);
  line-height: 1.35;
  min-width: 0;
}

.mrow--unread .mrow__sender {
  font-weight: 700;
}

.mrow__clip {
  color: var(--c-text-faint);
  flex: none;
}

.mrow__time {
  font-size: 12px;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  flex: none;
}

.mrow__mid {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.mrow__subject {
  font-size: 13px;
  font-weight: 400;
  color: color-mix(in srgb, var(--c-text) 80%, var(--c-text-muted));
  line-height: 1.4;
  flex: 1;
  min-width: 0;
}

.mrow--unread .mrow__subject {
  font-weight: 500;
  color: var(--c-text);
}

.mrow__star {
  width: 22px;
  height: 22px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  opacity: 0;
  transition: opacity 0.12s ease, background-color 0.12s ease, color 0.12s ease;
}

.mrow:hover .mrow__star,
.mrow:focus-within .mrow__star,
.mrow__star--on {
  opacity: 1;
}

.mrow__star:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.mrow__star--on {
  color: var(--c-star);
}

.mrow__star--on:hover {
  color: var(--c-star-hover);
}

@media (hover: none) {
  .mrow__star {
    opacity: 1;
  }
}

.mrow__snippet {
  margin-top: 2px;
  font-size: 12px;
  font-weight: 400;
  color: var(--c-text-faint);
  line-height: 1.45;
}

.mail-list__more {
  padding: var(--sp-3);
  display: flex;
  justify-content: center;
}

/* ---------------------------------------------------------------- 阅读器 */

.mail-reader-pane {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.reader-bar {
  min-height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: 6px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  flex-wrap: wrap;
}

.reader-bar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  flex-wrap: wrap;
}

.reader-bar__back {
  display: none;
}

.reader-bar__danger {
  color: var(--c-danger);
}

.reader-scroll {
  flex: 1;
  min-height: 0;
  display: flex;
}

.reader-body {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  padding: var(--sp-4) var(--sp-5);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.reader__header {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding-bottom: var(--sp-3);
  border-bottom: 1px solid var(--c-border-line);
}

.reader__subject-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.reader__subject {
  font-size: 17px;
  font-weight: 620;
  color: var(--c-text);
  line-height: 1.35;
  word-break: break-word;
}

.reader__meta {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.reader__avatar {
  width: 36px;
  height: 36px;
  border-radius: 50%;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-sm);
  font-weight: 650;
}

.reader__meta-lines {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.reader__sender-line {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
  min-width: 0;
}

.reader__sender-name {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--c-text);
}

.reader__sender-addr {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  border: 0;
  background: transparent;
  padding: 0;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-family: var(--font-mono);
  cursor: pointer;
}

.reader__sender-addr:hover,
.reader__sender-copy:hover {
  color: var(--c-accent);
}

.reader__sender-copy {
  border: 0;
  background: transparent;
  padding: 2px;
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  cursor: pointer;
}

.reader__spf {
  display: inline-flex;
  align-items: center;
  flex: none;
}

.reader__spf--pass {
  color: var(--c-success);
}

.reader__spf--fail {
  color: var(--c-warn);
}

.reader__auth-pills {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}

.reader__auth-pill {
  display: inline-flex;
  align-items: center;
  padding: 0 5px;
  height: 16px;
  border-radius: 4px;
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.02em;
  border: 1px solid var(--c-border);
  color: var(--c-text-muted);
}

.reader__auth-pill--pass {
  color: var(--c-success);
  border-color: color-mix(in srgb, var(--c-success) 35%, transparent);
  background: color-mix(in srgb, var(--c-success) 10%, transparent);
}

.reader__auth-pill--fail {
  color: var(--c-warn);
  border-color: color-mix(in srgb, var(--c-warn) 35%, transparent);
  background: color-mix(in srgb, var(--c-warn) 10%, transparent);
}

.reader__submeta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--sp-3);
  flex-wrap: wrap;
}

.reader__time {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
  white-space: nowrap;
}

.reader__to {
  margin-left: auto;
  display: inline-flex;
  align-items: baseline;
  justify-content: flex-end;
  gap: 2px;
  font-size: 12px;
  text-align: right;
  min-width: 0;
  flex-wrap: wrap;
}

.reader__cc {
  display: flex;
  justify-content: flex-end;
  gap: 2px;
  font-size: 12px;
  text-align: right;
  flex-wrap: wrap;
}

.reader__recip-label {
  color: var(--c-text-faint);
  flex: none;
}

.reader__recip-val {
  color: var(--c-text-muted);
  word-break: break-word;
}

.reader__attachments {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-2);
}

.att-chip {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 8px 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  max-width: 100%;
}

.att-chip__meta {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
  max-width: 220px;
}

.att-chip__name {
  font-size: var(--fs-xs);
  font-weight: 550;
  color: var(--c-text);
}

.att-chip__size {
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

.att-chip__actions {
  display: flex;
  align-items: center;
  gap: 2px;
  margin-left: var(--sp-1);
}

.att-chip__btn {
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.att-chip__btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-accent);
}

.att-chip__btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.reader__content {
  position: relative;
  flex: 1;
  min-height: 260px;
  display: flex;
  flex-direction: column;
}

.reader__mode-btn {
  position: absolute;
  top: 10px;
  right: 12px;
  z-index: 2;
  width: 32px;
  height: 32px;
  border-radius: 50%;
  border: 1px solid var(--c-border);
  background: var(--c-surface);
  color: var(--c-text-muted);
  box-shadow: var(--shadow-sm);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, border-color 0.12s ease, color 0.12s ease;
}

.reader__mode-btn:hover {
  background: var(--c-surface-2);
  border-color: var(--c-accent);
  color: var(--c-accent);
}

.reader__iframe {
  width: 100%;
  min-height: 500px;
  flex: 1;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface);
}

.reader__plain {
  margin: 0;
  font-family: var(--font-sans);
  font-size: var(--fs-sm);
  line-height: 1.7;
  color: var(--c-text);
  white-space: pre-wrap;
  word-break: break-word;
}

.reader__plain--with-toggle {
  padding-right: 44px;
}

.reader__no-body {
  padding: var(--sp-6) 0;
  text-align: center;
  font-size: var(--fs-sm);
}

/* ---------------------------------------------------------------- 状态栏与菜单 */

.mail-status {
  height: 32px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

.addr-filter {
  position: relative;
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
}

.addr-filter__trigger {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  padding: 3px 6px;
  margin-left: -6px;
  color: var(--c-text-muted);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
}

.addr-filter__trigger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.addr-filter__trigger--active {
  color: var(--c-accent);
  font-weight: 550;
}

.addr-filter__menu {
  position: absolute;
  bottom: calc(100% + 6px);
  left: 0;
  z-index: var(--z-popover);
  min-width: 220px;
  max-width: min(320px, calc(100vw - 32px));
  max-height: 260px;
  overflow-y: auto;
  padding: var(--sp-1);
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  box-shadow: var(--shadow-lg);
}

.addr-filter__item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  width: 100%;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-sm);
  text-align: left;
  color: var(--c-text);
  cursor: pointer;
}

.addr-filter__item:hover {
  background: var(--c-hover);
}

.addr-filter__item--active {
  color: var(--c-accent);
  background: var(--c-accent-weak);
  font-weight: 550;
}

.mail-status__bind {
  border: 0;
  background: transparent;
  padding: 0;
  color: var(--c-text-faint);
  font: inherit;
  cursor: pointer;
}

.mail-status__bind:hover {
  color: var(--c-accent);
}

.mail-status__quota {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.mmenu {
  position: fixed;
  z-index: var(--z-popover);
  min-width: 168px;
  padding: var(--sp-1);
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  box-shadow: var(--shadow-md);
}

.mmenu__item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  border: 0;
  background: transparent;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-sm);
  font-size: var(--fs-sm);
  text-align: left;
  color: var(--c-text);
  cursor: pointer;
}

.mmenu__item:hover {
  background: var(--c-hover);
}

.mmenu__item--danger {
  color: var(--c-danger);
}

.mmenu__item--danger:hover {
  background: var(--c-danger-weak);
}

.mmenu__sep {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: var(--sp-1) 0;
}

.mail__save-dest {
  margin-right: auto;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-xs);
}

@media (max-width: 1120px) {
  .mail-list-pane {
    width: 310px;
  }
}

@media (max-width: 860px) {
  .mail-list-pane {
    width: 100%;
    border-right: 0;
  }

  .mail-reader-pane {
    display: none;
  }

  .mail-split--reading .mail-list-pane {
    display: none;
  }

  .mail-split--reading .mail-reader-pane {
    display: flex;
  }

  .reader-bar__back {
    display: inline-flex;
  }

  .reader-body {
    padding: var(--sp-4);
  }
}

@media (max-width: 680px) {
  .mail-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .mail-topbar__btn {
    width: var(--control-h-sm);
    padding: 0;
    gap: 0;
  }

  .mail-topbar__btn .mail-btn-label {
    display: none;
  }

  .mail-subbar {
    padding: 0 var(--sp-3);
  }

  .mail-tab {
    padding: 0 var(--sp-2);
  }

  .mail-subbar__total,
  .mail-selectbar__hint {
    display: none;
  }
}
</style>
