<template>
  <AppShell page-title="我的邮箱">
    <div class="mail-shell">
      <!-- 左栏：文件夹与我的收件地址 -->
      <aside class="mail-folders">
        <div class="row--between">
          <strong style="font-size: var(--fs-sm)">邮箱目录</strong>
          <button class="btn btn--sm" type="button" @click="addrModalOpen = true">管理地址</button>
        </div>

        <div class="stack--sm">
          <button
            type="button"
            class="nav-item"
            :class="{ active: folder === 'inbox' }"
            style="border: none; background: transparent; text-align: left"
            @click="selectFolder('inbox')"
          >
            <i class="ri-inbox-line"></i> 收件箱
          </button>
          <button
            type="button"
            class="nav-item"
            :class="{ active: folder === 'starred' }"
            style="border: none; background: transparent; text-align: left"
            @click="selectFolder('starred')"
          >
            <i class="ri-star-line"></i> 星标邮件
          </button>
          <button
            type="button"
            class="nav-item"
            :class="{ active: folder === 'archived' }"
            style="border: none; background: transparent; text-align: left"
            @click="selectFolder('archived')"
          >
            <i class="ri-archive-line"></i> 已归档
          </button>
        </div>

        <div style="border-top: 1px solid var(--c-border-line); padding-top: var(--sp-3)">
          <div class="muted" style="font-size: 11px; margin-bottom: 6px">我的邮箱地址 ({{ addresses.length }})</div>
          <div v-if="addresses.length === 0" class="muted" style="font-size: var(--fs-xs)">
            尚未绑定收件地址
          </div>
          <div v-for="a in addresses" :key="a.address" class="row--between" style="padding: 4px 0; font-size: var(--fs-xs)">
            <span class="mono truncate" :title="a.address">{{ a.address }}</span>
            <span class="badge" :class="a.status === 'active' ? 'badge--success' : 'badge--warn'">
              {{ a.status === 'active' ? '收信' : '冻结' }}
            </span>
          </div>
        </div>
      </aside>

      <!-- 中栏：紧凑邮件列表 -->
      <section class="mail-list">
        <div class="mail-list__head">
          <div class="row">
            <input v-model="query" class="input input--sm" placeholder="搜索主题、发件人..." @keydown.enter="loadMessages" />
            <button class="btn btn--sm" type="button" @click="loadMessages"><i class="ri-search-line"></i></button>
          </div>
          <div class="row--between">
            <label class="check" style="font-size: var(--fs-xs)">
              <input v-model="unreadOnly" type="checkbox" @change="loadMessages" />
              <span>仅看未读</span>
            </label>
            <span class="muted" style="font-size: 11px">共 {{ total }} 封</span>
          </div>
        </div>

        <div class="mail-list__scroll">
          <div v-if="loadingList" class="muted" style="padding: 24px; text-align: center">加载中...</div>
          <div v-else-if="items.length === 0" class="muted" style="padding: 36px 16px; text-align: center; font-size: var(--fs-sm)">
            当前视图下暂无邮件
          </div>
          <div
            v-for="it in items"
            :key="it.messageId"
            class="mail-item"
            :class="{ active: activeDetail?.mailbox.messageId === it.messageId }"
            @click="openMessage(it.messageId)"
          >
            <div class="row--between">
              <div class="row truncate" style="min-width: 0">
                <span v-if="!it.isRead" class="mail-dot"></span>
                <strong class="truncate" style="font-size: var(--fs-sm)">{{ it.message.fromName || it.message.fromAddress }}</strong>
              </div>
              <span class="muted" style="font-size: 11px; flex-shrink: 0">{{ formatTime(it.message.sentAt) }}</span>
            </div>
            <div class="row--between">
              <span class="truncate" :style="{ fontWeight: it.isRead ? 400 : 600, fontSize: 'var(--fs-sm)' }">
                {{ it.message.subject || '(无主题)' }}
              </span>
              <i
                :class="it.isStarred ? 'ri-star-fill' : 'ri-star-line'"
                :style="{ color: it.isStarred ? 'var(--c-audio)' : 'var(--c-text-faint)' }"
                @click.stop="toggleStar(it)"
              ></i>
            </div>
            <div class="row--between muted" style="font-size: var(--fs-xs)">
              <span class="truncate">{{ it.message.snippet || '...' }}</span>
              <span v-if="it.message.attachmentCount > 0" class="row" style="gap: 2px; flex-shrink: 0">
                <i class="ri-attachment-2"></i>{{ it.message.attachmentCount }}
              </span>
            </div>
          </div>
        </div>
      </section>

      <!-- 右栏：常驻阅读窗格 -->
      <section class="mail-reader">
        <div v-if="!activeDetail" class="muted" style="margin: auto; text-align: center; padding: 32px">
          <i class="ri-mail-open-line" style="font-size: 36px; display: block; margin-bottom: 8px"></i>
          选择左侧一封邮件开始阅读
        </div>
        <template v-else>
          <div class="mail-reader__toolbar">
            <div class="row">
              <button class="btn btn--sm" type="button" @click="toggleStar(activeDetail.mailbox)">
                <i :class="activeDetail.mailbox.isStarred ? 'ri-star-fill' : 'ri-star-line'"></i>
                {{ activeDetail.mailbox.isStarred ? '取消星标' : '标星' }}
              </button>
              <button class="btn btn--sm" type="button" @click="toggleRead(activeDetail.mailbox)">
                {{ activeDetail.mailbox.isRead ? '标为未读' : '标为已读' }}
              </button>
              <button
                v-if="activeDetail.mailbox.status === 'normal'"
                class="btn btn--sm"
                type="button"
                @click="setStatus(activeDetail.mailbox.messageId, 'archived')"
              >
                归档
              </button>
              <button
                v-else
                class="btn btn--sm"
                type="button"
                @click="setStatus(activeDetail.mailbox.messageId, 'normal')"
              >
                移回收件箱
              </button>
              <button class="btn btn--sm btn--danger" type="button" @click="setStatus(activeDetail.mailbox.messageId, 'released')">
                删除
              </button>
            </div>
            <button
              v-if="activeDetail.htmlBody && activeDetail.textBody"
              class="btn btn--sm btn--ghost"
              type="button"
              @click="preferText = !preferText"
            >
              {{ preferText ? '切换 HTML 视图' : '查看纯文本' }}
            </button>
          </div>

          <div class="mail-reader__header stack--sm">
            <h3 style="margin: 0; font-size: var(--fs-lg)">{{ activeDetail.mailbox.message.subject || '(无主题)' }}</h3>
            <div class="row--between" style="font-size: var(--fs-xs)">
              <div class="row--wrap">
                <span>发件人：<strong>{{ activeDetail.mailbox.message.fromName }}</strong> &lt;{{ activeDetail.mailbox.message.fromAddress }}&gt;</span>
                <span v-if="activeDetail.mailbox.message.spfResult" class="badge" :class="spfBadge(activeDetail.mailbox.message.spfResult)">
                  SPF: {{ activeDetail.mailbox.message.spfResult.toUpperCase() }}
                </span>
              </div>
              <span class="muted">{{ formatDateFull(activeDetail.mailbox.message.sentAt) }}</span>
            </div>
            <div class="muted" style="font-size: var(--fs-xs)">
              收件人：{{ activeDetail.recipients.map((r) => r.address).join(', ') || '-' }}
            </div>
          </div>

          <div class="mail-reader__body">
            <div v-if="activeDetail.htmlBody && !preferText" v-html="sanitizedMailHtml"></div>
            <pre v-else class="mono" style="margin: 0; white-space: pre-wrap; font-size: var(--fs-sm)">{{ activeDetail.textBody || '(空正文)' }}</pre>
          </div>

          <div v-if="attachments.length > 0" class="mail-reader__attachments">
            <div v-for="pt in attachments" :key="pt.id" class="att-chip">
              <i class="ri-attachment-2" style="color: var(--c-accent)"></i>
              <div>
                <div style="font-weight: 500">{{ pt.fileName || `part-${pt.id}` }}</div>
                <div class="muted" style="font-size: 11px">{{ formatBytes(pt.sizePlain) }}</div>
              </div>
              <button class="btn btn--sm" type="button" @click="previewPart(pt)">预览</button>
              <button class="btn btn--sm" type="button" @click="downloadPart(pt)">下载</button>
              <button class="btn btn--sm btn--primary" type="button" @click="openSavePart(pt)">转存网盘</button>
            </div>
          </div>
        </template>
      </section>
    </div>

    <!-- 地址绑定与解绑 Modal -->
    <Modal :open="addrModalOpen" title="我的邮箱地址与解绑申请" @close="addrModalOpen = false">
      <div class="stack">
        <form class="row" @submit.prevent="bindAddress">
          <input v-model="bindForm.localPart" class="input" required placeholder="前缀如 hello" />
          <span>@</span>
          <select v-model="bindForm.domain" class="select" required>
            <option v-for="d in domains" :key="d" :value="d">{{ d }}</option>
          </select>
          <button class="btn btn--primary" type="submit">绑定</button>
        </form>

        <div class="stack--sm">
          <div class="field__label">已绑定地址</div>
          <div v-for="a in addresses" :key="a.address" class="row--between card" style="padding: 10px 12px">
            <span class="mono">{{ a.address }}</span>
            <button class="btn btn--sm" type="button" @click="requestUnbind(a.address)">申请解绑</button>
          </div>
        </div>

        <div v-if="unbindRequests.length > 0" class="stack--sm">
          <div class="field__label">解绑审核记录</div>
          <div v-for="u in unbindRequests" :key="u.id" class="row--between" style="font-size: var(--fs-xs)">
            <span class="mono">{{ u.address }}</span>
            <span class="badge">{{ u.status }}</span>
          </div>
        </div>
      </div>
    </Modal>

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
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { DeliveryPlan, MailAddress, MailboxItem, MailDetailView, MailPart, MailUnbindRequest } from '../api/types'
import AppShell from '../components/AppShell.vue'
import FolderPickerModal from '../components/FolderPickerModal.vue'
import Modal from '../components/Modal.vue'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan, preparePreviewSource } from '../delivery/transfer'
import { toast } from '../stores/toast'
import { formatBytes, formatDateFull, formatTime } from '../utils/format'

const folder = ref<'inbox' | 'starred' | 'archived'>('inbox')
const query = ref('')
const unreadOnly = ref(false)
const loadingList = ref(false)
const items = ref<MailboxItem[]>([])
const total = ref(0)
const activeDetail = ref<MailDetailView | null>(null)
const preferText = ref(false)

const domains = ref<string[]>([])
const addresses = ref<MailAddress[]>([])
const unbindRequests = ref<MailUnbindRequest[]>([])
const addrModalOpen = ref(false)
const bindForm = reactive({ localPart: '', domain: '' })

const saveModal = reactive<{ open: boolean; part: MailPart | null }>({ open: false, part: null })
const preview = reactive<{ open: boolean; part: MailPart | null; plan: DeliveryPlan | null }>({ open: false, part: null, plan: null })

const cidUrls = reactive<Record<string, string>>({})
let cidCleanups: Array<() => void> = []

function clearCidResources() {
  for (const fn of cidCleanups) fn()
  cidCleanups = []
  for (const k of Object.keys(cidUrls)) delete cidUrls[k]
}

const attachments = computed(() => (activeDetail.value?.parts || []).filter((p) => p.kind === 'attachment'))

const sanitizedMailHtml = computed(() => {
  let html = activeDetail.value?.htmlBody || ''
  for (const [cid, url] of Object.entries(cidUrls)) {
    html = html.replaceAll(`cid:${cid}`, url)
  }
  return DOMPurify.sanitize(html, { FORBID_TAGS: ['script', 'style', 'iframe', 'object', 'embed'] })
})

function spfBadge(res: string): string {
  if (res === 'pass') return 'badge--success'
  if (res === 'fail' || res === 'permerror') return 'badge--danger'
  return 'badge--warn'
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

onUnmounted(clearCidResources)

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

async function requestUnbind(address: string) {
  const reason = window.prompt(`申请解绑 ${address}，请填写原因`)
  if (reason === null) return
  try {
    await api.post('/api/mail/unbind-requests', { address, reason })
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
</script>
