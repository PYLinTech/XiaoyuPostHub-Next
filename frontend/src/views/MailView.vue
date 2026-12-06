<template>
  <AppShell page-title="我的邮箱">
    <div class="grid min-h-0 flex-1 grid-cols-1 overflow-hidden bg-white dark:bg-gray-900 lg:grid-cols-[208px_340px_minmax(0,1fr)]">
      <!-- 窗格 1：文件夹 + 地址筛选 + 邮箱空间（贴边分割线） -->
      <aside class="flex min-h-0 flex-col border-b border-gray-200 bg-gray-50/60 dark:border-gray-800 dark:bg-gray-950/60 lg:border-r lg:border-b-0">
        <div class="flex h-13 shrink-0 items-center justify-between border-b border-gray-200 px-3.5 dark:border-gray-800">
          <span class="text-sm font-semibold text-gray-900 dark:text-white">邮箱</span>
          <FwbButton size="xs" color="alternative" @click="addrModalOpen = true">管理地址</FwbButton>
        </div>

        <div class="thin-scroll flex-1 space-y-3 overflow-y-auto px-2 py-2.5">
          <div class="space-y-0.5">
            <button
              type="button"
              class="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors"
              :class="folder === 'inbox' ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300' : 'text-gray-700 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'"
              @click="selectFolder('inbox')"
            >
              <span class="flex items-center gap-2"><i class="ri-inbox-line text-base"></i> 收件箱</span>
              <FwbBadge v-if="unreadCount > 0" type="indigo" size="xs">{{ unreadCount }}</FwbBadge>
            </button>
            <button
              type="button"
              class="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors"
              :class="folder === 'starred' ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300' : 'text-gray-700 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'"
              @click="selectFolder('starred')"
            >
              <i class="ri-star-line text-base text-amber-500"></i> 星标邮件
            </button>
            <button
              type="button"
              class="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors"
              :class="folder === 'archived' ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300' : 'text-gray-700 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'"
              @click="selectFolder('archived')"
            >
              <i class="ri-archive-line text-base"></i> 已归档
            </button>
          </div>

          <div class="border-t border-gray-200 pt-2.5 dark:border-gray-800">
            <div class="mb-1.5 flex items-center justify-between px-2.5 text-[11px] font-semibold tracking-wider text-gray-400 uppercase dark:text-gray-500">
              <span>收件地址 ({{ addresses.length }})</span>
              <button v-if="filterAddress" type="button" class="font-medium text-blue-600 normal-case hover:underline" @click="filterAddress = ''">
                全部
              </button>
            </div>
            <div v-if="addresses.length === 0" class="px-2.5 text-xs text-gray-400">尚未绑定收件地址</div>
            <div class="space-y-0.5">
              <button
                v-for="a in addresses"
                :key="a.address"
                type="button"
                class="flex w-full items-center justify-between gap-1.5 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors"
                :class="filterAddress === a.address ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300' : 'text-gray-700 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'"
                @click="filterAddress = filterAddress === a.address ? '' : a.address"
              >
                <span class="truncate font-mono" :title="a.address">{{ a.address }}</span>
                <span
                  class="h-1.5 w-1.5 shrink-0 rounded-full"
                  :class="a.status === 'active' ? 'bg-emerald-500' : 'bg-amber-500'"
                  :title="a.status === 'active' ? '收信中' : '已冻结'"
                ></span>
              </button>
            </div>
          </div>
        </div>

        <div v-if="session.user" class="shrink-0 border-t border-gray-200 px-3.5 py-2.5 dark:border-gray-800">
          <div class="mb-1 flex justify-between text-[11px] text-gray-500 dark:text-gray-400">
            <span>邮件空间</span>
            <span>{{ formatBytes(session.user.mailStorageUsed) }} / {{ mailLimit > 0 ? formatBytes(mailLimit) : '不限' }}</span>
          </div>
          <FwbProgress size="sm" :progress="mailPct" color="blue" />
        </div>
      </aside>

      <!-- 窗格 2：搜索 + 紧凑邮件列表 -->
      <section class="flex min-h-0 flex-col border-b border-gray-200 bg-white dark:border-gray-800 dark:bg-gray-900 lg:border-r lg:border-b-0">
        <div class="flex h-13 shrink-0 items-center gap-1.5 border-b border-gray-200 px-3 dark:border-gray-800">
          <FwbInput v-model="query" size="sm" placeholder="搜索主题、发件人..." class="min-w-0 flex-1" @keydown.enter="loadMessages">
            <template #prefix>
              <i class="ri-search-line text-gray-400"></i>
            </template>
          </FwbInput>
          <button
            type="button"
            class="shrink-0 rounded-lg border px-2 py-1.5 text-xs font-medium transition-colors"
            :class="unreadOnly ? 'border-blue-500 bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300' : 'border-gray-200 text-gray-600 hover:bg-gray-100 dark:border-gray-700 dark:text-gray-300 dark:hover:bg-gray-800'"
            title="仅看未读"
            @click="unreadOnly = !unreadOnly; void loadMessages()"
          >
            未读
          </button>
          <span class="shrink-0 text-[11px] text-gray-400">{{ total }}</span>
        </div>

        <div class="thin-scroll flex-1 divide-y divide-gray-100 overflow-y-auto dark:divide-gray-800">
          <div v-if="loadingList" class="flex items-center justify-center gap-2 py-12 text-xs text-gray-500">
            <FwbSpinner size="4" color="blue" /> 加载中...
          </div>
          <div v-else-if="visibleItems.length === 0" class="py-12 text-center text-sm text-gray-500">
            暂无符合条件的邮件
          </div>
          <div
            v-for="it in visibleItems"
            :key="it.messageId"
            class="cursor-pointer border-l-2 px-3.5 py-2.5 transition-colors"
            :class="
              activeDetail?.mailbox.messageId === it.messageId
                ? 'border-l-blue-600 bg-blue-50/70 dark:border-l-blue-400 dark:bg-blue-950/40'
                : 'border-l-transparent hover:bg-gray-50 dark:hover:bg-gray-800/50'
            "
            @click="openMessage(it.messageId)"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 items-center gap-1.5">
                <span v-if="!it.isRead" class="h-1.5 w-1.5 shrink-0 rounded-full bg-blue-600"></span>
                <span class="truncate text-xs font-semibold text-gray-900 dark:text-white">
                  {{ it.message.fromName || it.message.fromAddress }}
                </span>
              </div>
              <span class="shrink-0 text-[11px] text-gray-400">{{ formatTime(it.message.sentAt) }}</span>
            </div>
            <div class="mt-0.5 flex items-center justify-between gap-2">
              <span class="truncate text-[13px] text-gray-800 dark:text-gray-200" :class="{ 'font-semibold': !it.isRead }">
                {{ it.message.subject || '(无主题)' }}
              </span>
              <button type="button" class="shrink-0 text-sm" @click.stop="toggleStar(it)">
                <i :class="it.isStarred ? 'ri-star-fill text-amber-400' : 'ri-star-line text-gray-300 dark:text-gray-600'"></i>
              </button>
            </div>
            <div class="mt-0.5 flex items-center justify-between gap-2 text-xs text-gray-500 dark:text-gray-400">
              <span class="truncate">{{ it.message.snippet || '...' }}</span>
              <span v-if="it.message.attachmentCount > 0" class="flex shrink-0 items-center gap-0.5 text-[11px]">
                <i class="ri-attachment-2"></i> {{ it.message.attachmentCount }}
              </span>
            </div>
          </div>
        </div>
      </section>

      <!-- 窗格 3：全高贴边阅读窗格 -->
      <section class="flex min-h-0 min-w-0 flex-col bg-white dark:bg-gray-900">
        <div v-if="!activeDetail" class="m-auto flex flex-col items-center gap-2 p-8 text-center text-gray-400">
          <i class="ri-mail-open-line text-4xl"></i>
          <span class="text-sm">选择左侧一封邮件开始阅读</span>
        </div>

        <template v-else>
          <div class="flex h-13 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-gray-200 px-4 dark:border-gray-800">
            <div class="flex flex-wrap items-center gap-1.5">
              <FwbButton size="xs" color="alternative" @click="toggleStar(activeDetail.mailbox)">
                <i :class="activeDetail.mailbox.isStarred ? 'ri-star-fill text-amber-400' : 'ri-star-line'" class="mr-1"></i>
                {{ activeDetail.mailbox.isStarred ? '取消星标' : '标星' }}
              </FwbButton>
              <FwbButton size="xs" color="alternative" @click="toggleRead(activeDetail.mailbox)">
                {{ activeDetail.mailbox.isRead ? '标为未读' : '标为已读' }}
              </FwbButton>
              <FwbButton
                v-if="activeDetail.mailbox.status === 'normal'"
                size="xs"
                color="alternative"
                @click="setStatus(activeDetail.mailbox.messageId, 'archived')"
              >
                归档
              </FwbButton>
              <FwbButton
                v-else
                size="xs"
                color="alternative"
                @click="setStatus(activeDetail.mailbox.messageId, 'normal')"
              >
                移回收件箱
              </FwbButton>
              <FwbButton size="xs" color="red" @click="confirmDeleteMail(activeDetail.mailbox.messageId)">删除</FwbButton>
            </div>

            <div class="flex items-center gap-1.5">
              <FwbButton
                v-if="activeDetail.htmlBody && !preferText"
                size="xs"
                color="alternative"
                @click="lightPaperMail = !lightPaperMail"
              >
                {{ lightPaperMail ? '自适应暗色' : '白底信纸' }}
              </FwbButton>
              <FwbButton
                v-if="activeDetail.htmlBody && activeDetail.textBody"
                size="xs"
                color="alternative"
                @click="preferText = !preferText"
              >
                {{ preferText ? '切换 HTML' : '纯文本' }}
              </FwbButton>
            </div>
          </div>

          <div class="shrink-0 space-y-1 border-b border-gray-200 px-5 py-3 dark:border-gray-800">
            <h2 class="text-base font-bold text-gray-900 dark:text-white">{{ activeDetail.mailbox.message.subject || '(无主题)' }}</h2>
            <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div class="flex flex-wrap items-center gap-2 text-gray-700 dark:text-gray-300">
                <span>
                  发件人：<strong>{{ activeDetail.mailbox.message.fromName }}</strong> &lt;{{ activeDetail.mailbox.message.fromAddress }}&gt;
                </span>
                <FwbBadge v-if="activeDetail.mailbox.message.spfResult" :type="spfBadge(activeDetail.mailbox.message.spfResult)" size="xs">
                  SPF: {{ activeDetail.mailbox.message.spfResult.toUpperCase() }}
                </FwbBadge>
              </div>
              <span class="text-gray-500">{{ formatDateFull(activeDetail.mailbox.message.sentAt) }}</span>
            </div>
            <div class="text-xs text-gray-500">
              收件人：{{ activeDetail.recipients.map((r) => r.address).join(', ') || '-' }}
            </div>
          </div>

          <div class="thin-scroll flex-1 overflow-y-auto">
            <iframe
              v-if="activeDetail.htmlBody && !preferText"
              :srcdoc="sandboxedMailSrcdoc"
              sandbox="allow-same-origin"
              class="h-full min-h-[320px] w-full border-0"
            />
            <pre
              v-else
              class="whitespace-pre-wrap p-5 font-sans text-sm leading-relaxed text-gray-800 dark:text-gray-200"
            >{{ activeDetail.textBody || '(空正文)' }}</pre>
          </div>

          <div
            v-if="attachments.length > 0"
            class="flex shrink-0 flex-wrap gap-2 border-t border-gray-200 bg-gray-50/70 px-4 py-2.5 dark:border-gray-800 dark:bg-gray-950/50"
          >
            <div
              v-for="pt in attachments"
              :key="pt.id"
              class="flex items-center gap-2.5 rounded-lg border border-gray-200 bg-white px-2.5 py-1.5 dark:border-gray-700 dark:bg-gray-900"
            >
              <FileKindIcon :name="pt.fileName || 'file.bin'" :size="18" />
              <div class="text-xs">
                <div class="font-medium text-gray-900 dark:text-white">{{ pt.fileName || `part-${pt.id}` }}</div>
                <div class="text-[11px] text-gray-500">{{ formatBytes(pt.sizePlain) }}</div>
              </div>
              <div class="flex items-center gap-1">
                <FwbButton size="xs" color="alternative" @click="previewPart(pt)">预览</FwbButton>
                <FwbButton size="xs" color="alternative" @click="downloadPart(pt)">下载</FwbButton>
                <FwbButton size="xs" color="blue" @click="openSavePart(pt)">转存网盘</FwbButton>
              </div>
            </div>
          </div>
        </template>
      </section>
    </div>

    <!-- 地址管理弹窗 -->
    <FwbModal v-if="addrModalOpen" size="lg" @close="addrModalOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">邮箱地址与解绑管理</div>
      </template>
      <template #body>
        <FwbTabs v-model="addrTab" variant="underline">
          <FwbTab name="bind" title="绑定新地址">
            <form class="mt-3 space-y-3" @submit.prevent="bindAddress">
              <div class="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_auto_1fr] sm:items-end">
                <FwbInput v-model="bindForm.localPart" label="邮箱前缀" placeholder="如 hello" required />
                <span class="hidden pb-2.5 text-gray-400 sm:inline">@</span>
                <FwbSelect v-model="bindForm.domain" label="域名" :options="domainSelectOptions" required />
              </div>
              <FwbButton color="blue" type="submit">立即绑定地址</FwbButton>
            </form>
          </FwbTab>

          <FwbTab name="list" title="已绑定地址">
            <div class="mt-3 divide-y divide-gray-200 dark:divide-gray-700">
              <div v-if="addresses.length === 0" class="py-6 text-center text-sm text-gray-500">暂无已绑定地址</div>
              <div v-for="a in addresses" :key="a.address" class="space-y-2 py-2.5">
                <div class="flex items-center justify-between gap-2">
                  <span class="font-mono text-sm font-medium text-gray-900 dark:text-white">{{ a.address }}</span>
                  <FwbButton size="xs" color="alternative" @click="unbindTarget = unbindTarget === a.address ? '' : a.address">
                    申请解绑
                  </FwbButton>
                </div>
                <form v-if="unbindTarget === a.address" class="flex items-center gap-2" @submit.prevent="submitUnbind(a.address)">
                  <FwbInput v-model="unbindReason" size="sm" placeholder="填写解绑说明（可选）" class="flex-1" />
                  <FwbButton size="sm" color="red" type="submit">提交申请</FwbButton>
                </form>
              </div>
            </div>
          </FwbTab>

          <FwbTab name="requests" title="解绑审核记录">
            <div class="mt-3 divide-y divide-gray-200 dark:divide-gray-700">
              <div v-if="unbindRequests.length === 0" class="py-6 text-center text-sm text-gray-500">暂无记录</div>
              <div v-for="u in unbindRequests" :key="u.id" class="flex items-center justify-between py-2.5 text-xs">
                <div>
                  <span class="font-mono font-medium">{{ u.address }}</span>
                  <span v-if="u.reason" class="ml-2 text-gray-500">{{ u.reason }}</span>
                </div>
                <FwbBadge :type="u.status === 'approved' ? 'green' : u.status === 'rejected' ? 'red' : 'yellow'" size="xs">
                  {{ u.status }}
                </FwbBadge>
              </div>
            </div>
          </FwbTab>
        </FwbTabs>
      </template>
    </FwbModal>

    <FolderPickerModal :open="saveModal.open" title="选择附件转存目录" @close="saveModal.open = false" @confirm="confirmSavePart" />
    <PreviewModal
      :open="preview.open"
      :plan="preview.plan"
      allow-fallback
      @close="preview.open = false"
      @fallback-proxy-decrypt="preview.part && previewPart(preview.part, true)"
      @download="preview.part && downloadPart(preview.part)"
    />
  </AppShell>
</template>

<script setup lang="ts">
import DOMPurify from 'dompurify'
import { FwbBadge, FwbButton, FwbInput, FwbModal, FwbProgress, FwbSelect, FwbSpinner, FwbTab, FwbTabs } from 'flowbite-vue'
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { DeliveryPlan, MailAddress, MailboxItem, MailDetailView, MailPart, MailUnbindRequest } from '../api/types'
import AppShell from '../components/AppShell.vue'
import FileKindIcon from '../components/FileKindIcon.vue'
import FolderPickerModal from '../components/FolderPickerModal.vue'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan, preparePreviewSource } from '../delivery/transfer'
import { confirmDialog } from '../stores/dialog'
import { session } from '../stores/session'
import { toast } from '../stores/toast'
import { formatBytes, formatDateFull, formatTime } from '../utils/format'

const folder = ref<'inbox' | 'starred' | 'archived'>('inbox')
const query = ref('')
const unreadOnly = ref(false)
const filterAddress = ref('')
const loadingList = ref(false)
const items = ref<MailboxItem[]>([])
const total = ref(0)
const activeDetail = ref<MailDetailView | null>(null)
const preferText = ref(false)
const lightPaperMail = ref(true)

const domains = ref<string[]>([])
const addresses = ref<MailAddress[]>([])
const unbindRequests = ref<MailUnbindRequest[]>([])
const addrModalOpen = ref(false)
const addrTab = ref('bind')
const bindForm = reactive({ localPart: '', domain: '' })
const unbindTarget = ref('')
const unbindReason = ref('')

const saveModal = reactive<{ open: boolean; part: MailPart | null }>({ open: false, part: null })
const preview = reactive<{ open: boolean; part: MailPart | null; plan: DeliveryPlan | null }>({ open: false, part: null, plan: null })

const cidUrls = reactive<Record<string, string>>({})
let cidCleanups: Array<() => void> = []

const domainSelectOptions = computed(() => domains.value.map((d) => ({ name: d, value: d })))
const unreadCount = computed(() => items.value.filter((i) => !i.isRead).length)
const visibleItems = computed(() => {
  if (!filterAddress.value) return items.value
  const target = filterAddress.value.toLowerCase()
  return items.value.filter(
    (it) =>
      it.message.snippet.toLowerCase().includes(target) ||
      it.message.subject.toLowerCase().includes(target) ||
      activeDetail.value?.recipients.some((r) => r.address.toLowerCase() === target),
  )
})

const mailLimit = computed(() => session.user?.quotas?.mail_storage ?? -1)
const mailPct = computed(() => {
  if (!session.user || mailLimit.value <= 0) return 0
  return Math.min(100, Math.round((session.user.mailStorageUsed / mailLimit.value) * 100))
})

const attachments = computed(() => (activeDetail.value?.parts || []).filter((p) => p.kind === 'attachment'))

const sandboxedMailSrcdoc = computed(() => {
  let html = activeDetail.value?.htmlBody || ''
  for (const [cid, url] of Object.entries(cidUrls)) {
    html = html.replaceAll(`cid:${cid}`, url)
  }
  const clean = DOMPurify.sanitize(html, { FORBID_TAGS: ['script', 'iframe', 'object', 'embed'] })
  const bg = lightPaperMail.value || session.theme === 'light' ? '#ffffff' : '#111827'
  const fg = lightPaperMail.value || session.theme === 'light' ? '#1f2937' : '#e5e7eb'
  return `<!doctype html><html><head><meta charset="utf-8"><style>
    body{margin:20px;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;font-size:14px;line-height:1.6;background:${bg};color:${fg};word-break:break-word}
    img{max-width:100%;height:auto} a{color:#2563eb}
  </style></head><body>${clean}</body></html>`
})

function spfBadge(res: string): 'green' | 'red' | 'yellow' {
  if (res === 'pass') return 'green'
  if (res === 'fail' || res === 'permerror') return 'red'
  return 'yellow'
}

function clearCidResources() {
  for (const fn of cidCleanups) fn()
  cidCleanups = []
  for (const k of Object.keys(cidUrls)) delete cidUrls[k]
}

async function loadMeta() {
  const [doms, addrs, unbinds] = await Promise.all([
    api.get<string[]>('/api/mail/domains').catch(() => []),
    api.get<MailAddress[]>('/api/mail/addresses').catch(() => []),
    api.get<MailUnbindRequest[]>('/api/mail/unbind-requests').catch(() => []),
  ])
  domains.value = doms || []
  addresses.value = addrs || []
  unbindRequests.value = unbinds || []
  if (!bindForm.domain && domains.value.length > 0) bindForm.domain = domains.value[0]
}

async function loadMessages() {
  loadingList.value = true
  try {
    const status = folder.value === 'archived' ? 'archived' : 'normal'
    const starred = folder.value === 'starred' ? '&starred=1' : ''
    const unread = unreadOnly.value ? '&unread=1' : ''
    const q = query.value.trim() ? `&q=${encodeURIComponent(query.value.trim())}` : ''
    const res = await api.get<{ items: MailboxItem[]; total: number }>(`/api/mail/messages?status=${status}${starred}${unread}${q}&limit=50`)
    items.value = res.items || []
    total.value = res.total || 0
  } finally {
    loadingList.value = false
  }
}

function selectFolder(f: 'inbox' | 'starred' | 'archived') {
  folder.value = f
  void loadMessages()
}

async function openMessage(messageId: string) {
  preferText.value = false
  clearCidResources()
  const detail = await api.get<MailDetailView>(`/api/mail/messages/${messageId}`)
  activeDetail.value = detail
  const row = items.value.find((x) => x.messageId === messageId)
  if (row) row.isRead = true

  const inlineParts = (detail.parts || []).filter((p) => p.kind === 'inline' && p.contentId)
  if (inlineParts.length > 0) {
    const clientJwk = await getClientJWK()
    for (const pt of inlineParts) {
      try {
        const plan = await api.post<DeliveryPlan>(
          `/api/mail/messages/${detail.mailbox.messageId}/parts/${pt.id}/delivery`,
          { purpose: 'preview', clientJwk },
        )
        const src = await preparePreviewSource(plan)
        if (src.url) {
          cidUrls[pt.contentId.replace(/^<|>$/g, '')] = src.url
          cidCleanups.push(src.cleanup)
        }
      } catch {
        // ignore inline part error
      }
    }
  }
}

async function toggleStar(mb: MailboxItem) {
  const next = !mb.isStarred
  await api.patch(`/api/mail/messages/${mb.messageId}`, { isStarred: next })
  mb.isStarred = next
  const row = items.value.find((x) => x.messageId === mb.messageId)
  if (row) row.isStarred = next
}

async function toggleRead(mb: MailboxItem) {
  const next = !mb.isRead
  await api.patch(`/api/mail/messages/${mb.messageId}`, { isRead: next })
  mb.isRead = next
  const row = items.value.find((x) => x.messageId === mb.messageId)
  if (row) row.isRead = next
}

async function setStatus(messageId: string, status: 'normal' | 'archived' | 'released') {
  await api.patch(`/api/mail/messages/${messageId}`, { status })
  activeDetail.value = null
  toast.success(status === 'archived' ? '已归档' : status === 'released' ? '已删除' : '已移回收件箱')
  await loadMessages()
}

async function confirmDeleteMail(messageId: string) {
  const ok = await confirmDialog({
    title: '删除邮件',
    message: '确定将此邮件移出收件箱并释放邮箱配额吗？',
    confirmText: '确认删除',
    danger: true,
  })
  if (ok) await setStatus(messageId, 'released')
}

async function previewPart(pt: MailPart, forceProxyDecrypt = false) {
  if (!activeDetail.value) return
  try {
    const clientJwk = forceProxyDecrypt ? undefined : await getClientJWK()
    preview.part = pt
    preview.plan = await api.post<DeliveryPlan>(
      `/api/mail/messages/${activeDetail.value.mailbox.messageId}/parts/${pt.id}/delivery`,
      { purpose: 'preview', preferMode: forceProxyDecrypt ? 'proxy_decrypt' : undefined, clientJwk },
    )
    preview.open = true
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '附件预览失败')
  }
}

async function downloadPart(pt: MailPart) {
  if (!activeDetail.value) return
  try {
    const clientJwk = await getClientJWK()
    const plan = await api.post<DeliveryPlan>(
      `/api/mail/messages/${activeDetail.value.mailbox.messageId}/parts/${pt.id}/delivery`,
      { purpose: 'download', clientJwk },
    )
    await downloadByPlan(plan)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '附件下载失败')
  }
}

function openSavePart(pt: MailPart) {
  saveModal.part = pt
  saveModal.open = true
}

async function confirmSavePart(parentPath: string) {
  if (!activeDetail.value || !saveModal.part) return
  saveModal.open = false
  try {
    await api.post(`/api/mail/messages/${activeDetail.value.mailbox.messageId}/parts/${saveModal.part.id}/save`, { parentPath })
    toast.success(`已转存到网盘 ${parentPath}`)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '转存失败')
  }
}

async function bindAddress() {
  try {
    await api.post('/api/mail/addresses', bindForm)
    bindForm.localPart = ''
    toast.success('绑定成功')
    await loadMeta()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '绑定失败')
  }
}

async function submitUnbind(address: string) {
  try {
    await api.post('/api/mail/unbind-requests', { address, reason: unbindReason.value })
    unbindTarget.value = ''
    unbindReason.value = ''
    toast.success('解绑申请已提交，等待管理员审核')
    await loadMeta()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '提交失败')
  }
}

onMounted(() => {
  void loadMeta()
  void loadMessages()
})
onUnmounted(clearCidResources)
</script>
