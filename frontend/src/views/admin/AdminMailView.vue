<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api } from '@/api/client'
import {
  Perm,
  type GroupMailDomain,
  type GroupWithQuotas,
  type MailAddress,
  type MailDomain,
  type MailInboundLog,
  type MailUnbindRequest,
  type SystemTrashedMail,
} from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime } from '@/lib/format'
import { pickDefaultGroupName } from '@/lib/groups'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type Tab = 'domains' | 'addresses' | 'unbinds' | 'logs' | 'trash'
type AddrAction = 'freeze' | 'active' | 'delete'

const ADDR_ACTION_META: Record<
  AddrAction,
  { title: string; verb: string; confirm: string; detail: string; doneToast: string }
> = {
  delete: {
    title: '删除邮箱地址',
    verb: '删除',
    confirm: '删除地址',
    detail: '删除后该地址将无法继续收信，且无法撤销。',
    doneToast: '已删除邮箱地址',
  },
  freeze: {
    title: '冻结邮箱地址',
    verb: '冻结',
    confirm: '冻结地址',
    detail: '冻结后该地址将暂停接收外部邮件。',
    doneToast: '已冻结邮箱地址',
  },
  active: {
    title: '恢复启用邮箱地址',
    verb: '恢复启用',
    confirm: '恢复启用',
    detail: '',
    doneToast: '已解冻邮箱地址',
  },
}

const session = useSession()
const toasts = useToasts()
const loadGate = createRequestGate()
const unbindGate = createRequestGate()
const logsGate = createRequestGate()
const trashGate = createRequestGate()

const canMail = computed(() => session.can(Perm.AdminMail))
const canUnbind = computed(() => session.can(Perm.AdminUnbind))
const tab = ref<Tab>(canMail.value ? 'domains' : 'unbinds')

const domains = ref<MailDomain[]>([])
const groupRules = ref<GroupMailDomain[]>([])
const groups = ref<GroupWithQuotas[]>([])
const addresses = ref<MailAddress[]>([])
const unbinds = ref<MailUnbindRequest[]>([])
const inboundLogs = ref<MailInboundLog[]>([])
const inboundTotal = ref(0)
const inboundOffset = ref(0)
const inboundLimit = 50
const inboundOutcome = ref('')
const inboundQuery = ref('')
const trashedMails = ref<SystemTrashedMail[]>([])
const trashTotal = ref(0)
const trashTotalBytes = ref(0)
const trashOffset = ref(0)
const trashLimit = 50
const trashQuery = ref('')
const trashLoading = ref(false)
const trashNowSec = ref(Math.floor(Date.now() / 1000))
const mailLoading = ref(false)
const unbindLoading = ref(false)
const logsLoading = ref(false)
const loading = computed(() =>
  tab.value === 'unbinds'
    ? unbindLoading.value
    : tab.value === 'logs'
      ? logsLoading.value
      : tab.value === 'trash'
        ? trashLoading.value
        : mailLoading.value,
)

const addrQuery = ref('')
const unbindStatusFilter = ref('pending')

// 弹层：添加收信域名
const domainModalOpen = ref(false)
const newDomain = ref('')
const domainBusy = ref(false)

// 弹层：配置用户组授权
const ruleModalOpen = ref(false)
const ruleForm = reactive({
  groupName: 'normal',
  domain: '',
  receiveEnabled: true,
})
const ruleBusy = ref(false)

const domainOptions = computed<SelectOption[]>(() =>
  domains.value.map((d) => ({ value: d.domain, label: d.domain })),
)

const groupOptions = computed<SelectOption[]>(() =>
  groups.value.map((g) => ({ value: g.Name, label: `${g.DisplayName || g.Name} (${g.Name})` })),
)

const unbindFilterOptions: SelectOption[] = [
  { value: 'pending', label: '待审批' },
  { value: '', label: '全部记录' },
]

const inboundFilterOptions: SelectOption[] = [
  { value: '', label: '全部结果' },
  { value: 'delivered', label: '已投递' },
  { value: 'rejected', label: '永久拒收' },
  { value: 'temp_error', label: '临时失败' },
]

const filteredAddresses = computed(() => {
  const q = addrQuery.value.trim().toLowerCase()
  if (!q) return addresses.value
  return addresses.value.filter(
    (a) => a.address.toLowerCase().includes(q) || String(a.userId).includes(q),
  )
})

const pendingUnbindCount = computed(
  () => unbinds.value.filter((u) => u.status === 'pending').length,
)

async function fetchUnbinds(): Promise<MailUnbindRequest[]> {
  const qs = unbindStatusFilter.value ? `?status=${encodeURIComponent(unbindStatusFilter.value)}` : ''
  const res = await api.get<MailUnbindRequest[] | null>(`/api/admin/mail/unbind-requests${qs}`)
  return Array.isArray(res) ? res : []
}

async function loadUnbinds(): Promise<void> {
  if (!canUnbind.value) return
  const token = unbindGate.next()
  unbindLoading.value = true
  try {
    const res = await fetchUnbinds()
    if (!unbindGate.isLatest(token)) return
    unbinds.value = res
  } catch (err) {
    if (!unbindGate.isLatest(token)) return
    logError('admin.mail.unbinds', err)
    toasts.error('加载解绑申请失败', describeError(err))
  } finally {
    if (unbindGate.isLatest(token)) {
      unbindLoading.value = false
    }
  }
}

async function loadMailSection(): Promise<void> {
  if (!canMail.value) return
  const token = loadGate.next()
  mailLoading.value = true
  try {
    const [domRes, ruleRes, addrRes, grpRes] = await Promise.all([
      api.get<MailDomain[] | null>('/api/admin/mail/domains'),
      api.get<GroupMailDomain[] | null>('/api/admin/mail/group-domains'),
      api.get<MailAddress[] | null>('/api/admin/mail/addresses'),
      session.can(Perm.AdminGroups)
        ? api.get<GroupWithQuotas[] | null>('/api/admin/groups')
        : Promise.resolve(null),
    ])
    if (!loadGate.isLatest(token)) return
    domains.value = Array.isArray(domRes) ? domRes : []
    if (!ruleForm.domain && domains.value[0]) ruleForm.domain = domains.value[0].domain
    groupRules.value = Array.isArray(ruleRes) ? ruleRes : []
    addresses.value = Array.isArray(addrRes) ? addrRes : []
    if (Array.isArray(grpRes)) {
      groups.value = grpRes
      if (!grpRes.some((g) => g.Name === ruleForm.groupName)) {
        ruleForm.groupName = pickDefaultGroupName(grpRes)
      }
    }
  } catch (err) {
    if (!loadGate.isLatest(token)) return
    logError('admin.mail.load', err)
    toasts.error('加载全局邮箱数据失败', describeError(err))
  } finally {
    if (loadGate.isLatest(token)) {
      mailLoading.value = false
    }
  }
}

async function loadInboundLogs(): Promise<void> {
  if (!canMail.value) return
  const token = logsGate.next()
  logsLoading.value = true
  try {
    const params = new URLSearchParams({
      outcome: inboundOutcome.value,
      q: inboundQuery.value.trim(),
      limit: String(inboundLimit),
      offset: String(inboundOffset.value),
    })
    const res = await api.get<{ items: MailInboundLog[] | null; total: number }>(
      `/api/admin/mail/inbound-logs?${params.toString()}`,
    )
    if (!logsGate.isLatest(token)) return
    inboundLogs.value = Array.isArray(res.items) ? res.items : []
    inboundTotal.value = res.total || 0
  } catch (err) {
    if (!logsGate.isLatest(token)) return
    logError('admin.mail.inbound_logs', err)
    toasts.error('加载入站日志失败', describeError(err))
  } finally {
    if (logsGate.isLatest(token)) {
      logsLoading.value = false
    }
  }
}

let logsTimer: number | null = null
watch(inboundQuery, () => {
  inboundOffset.value = 0
  if (logsTimer) window.clearTimeout(logsTimer)
  logsTimer = window.setTimeout(() => {
    if (tab.value === 'logs') void loadInboundLogs()
  }, 240)
})

function isUrgentMailPurge(purgeAt: number): boolean {
  if (!purgeAt) return false
  return purgeAt - trashNowSec.value < 86400
}

function formatMailPurgeRemaining(purgeAt: number): string {
  if (!purgeAt) return '等待定时删除'
  const diff = purgeAt - trashNowSec.value
  if (diff <= 0) return '即将自动删除'
  if (diff <= 3600) return '1 小时内删除'
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时后删除`
  return `${Math.floor(diff / 86400)} 天后删除`
}

async function loadTrashedMails(): Promise<void> {
  if (!canMail.value) return
  const token = trashGate.next()
  trashLoading.value = true
  try {
    const params = new URLSearchParams({
      q: trashQuery.value.trim(),
      limit: String(trashLimit),
      offset: String(trashOffset.value),
    })
    const res = await api.get<{
      items: SystemTrashedMail[] | null
      total: number
      totalBytes: number
    }>(`/api/admin/mail/trash?${params.toString()}`)
    if (!trashGate.isLatest(token)) return
    trashNowSec.value = Math.floor(Date.now() / 1000)
    const items = Array.isArray(res?.items) ? res.items : []
    const total = res?.total || 0
    if (trashOffset.value > 0 && items.length === 0 && total > 0) {
      trashOffset.value = Math.max(0, Math.floor((total - 1) / trashLimit) * trashLimit)
      await loadTrashedMails()
      return
    }
    trashedMails.value = items
    trashTotal.value = total
    trashTotalBytes.value = res?.totalBytes || 0
  } catch (err) {
    if (!trashGate.isLatest(token)) return
    logError('admin.mail.trash', err)
    toasts.error('加载系统邮件回收站失败', describeError(err))
  } finally {
    if (trashGate.isLatest(token)) {
      trashLoading.value = false
    }
  }
}

let trashTimer: number | null = null
watch(trashQuery, () => {
  trashOffset.value = 0
  if (trashTimer) window.clearTimeout(trashTimer)
  trashTimer = window.setTimeout(() => {
    if (tab.value === 'trash') void loadTrashedMails()
  }, 240)
})

const purgeMailOpen = ref(false)
const purgeMailTarget = ref<SystemTrashedMail | null>(null)
const purgeMailBusy = ref(false)
const purgeAllMailOpen = ref(false)
const purgeAllMailBusy = ref(false)

function openPurgeMail(m: SystemTrashedMail): void {
  if (purgeMailBusy.value || purgeAllMailBusy.value) return
  purgeMailTarget.value = m
  purgeMailOpen.value = true
}

async function doPurgeMail(): Promise<void> {
  const target = purgeMailTarget.value
  if (!target || purgeMailBusy.value) return
  purgeMailBusy.value = true
  try {
    await api.del(`/api/admin/mail/trash/${encodeURIComponent(target.id)}`)
    purgeMailOpen.value = false
    purgeMailTarget.value = null
    toasts.success('已彻底删除邮件')
    void loadTrashedMails()
  } catch (err) {
    logError('admin.mail.trash.purge', err)
    toasts.error('彻底删除邮件失败', describeError(err))
  } finally {
    purgeMailBusy.value = false
  }
}

function openPurgeAllMail(): void {
  if (purgeAllMailBusy.value || purgeMailBusy.value || trashTotal.value === 0) return
  purgeAllMailOpen.value = true
}

async function doPurgeAllMail(): Promise<void> {
  if (purgeAllMailBusy.value) return
  purgeAllMailBusy.value = true
  try {
    const res = await api.post<{ purged: number; freedBytes: number; purgedFiles: number }>(
      '/api/admin/mail/trash/purge-all',
    )
    purgeAllMailOpen.value = false
    trashOffset.value = 0
    toasts.success(
      `已清空系统邮件回收站（共 ${res.purged} 封）`,
      res.freedBytes > 0 ? `已释放 ${formatBytes(res.freedBytes)}` : undefined,
    )
    void loadTrashedMails()
  } catch (err) {
    logError('admin.mail.trash.purgeAll', err)
    toasts.error('清空系统邮件回收站失败', describeError(err))
  } finally {
    purgeAllMailBusy.value = false
  }
}

watch(tab, (next) => {
  if (next === 'logs') void loadInboundLogs()
  else if (next === 'trash') void loadTrashedMails()
})

async function loadAll(): Promise<void> {
  const tasks: Array<Promise<unknown>> = [loadMailSection(), loadUnbinds(), loadTrashedMails()]
  if (tab.value === 'logs') tasks.push(loadInboundLogs())
  await Promise.all(tasks)
}

function openAddDomain(): void {
  if (domainBusy.value) return
  newDomain.value = ''
  domainModalOpen.value = true
}

async function addDomain(): Promise<void> {
  const dom = newDomain.value.trim().toLowerCase()
  if (!dom) {
    toasts.error('请输入有效的收信域名')
    return
  }
  if (domainBusy.value) return
  domainBusy.value = true
  try {
    await api.post('/api/admin/mail/domains', { domain: dom })
    domainModalOpen.value = false
    newDomain.value = ''
    toasts.success(`已添加域名 ${dom}`)
    await loadAll()
  } catch (err) {
    logError('admin.mail.domain.add', err)
    toasts.error('添加域名失败', describeError(err))
  } finally {
    domainBusy.value = false
  }
}

const delDomainOpen = ref(false)
const delDomainTarget = ref('')
const delDomainBusy = ref(false)

function openDelDomain(dom: string): void {
  if (delDomainBusy.value) return
  delDomainTarget.value = dom
  delDomainOpen.value = true
}

async function doDelDomain(): Promise<void> {
  if (!delDomainTarget.value || delDomainBusy.value) return
  delDomainBusy.value = true
  try {
    await api.del(`/api/admin/mail/domains/${encodeURIComponent(delDomainTarget.value)}`)
    delDomainOpen.value = false
    delDomainTarget.value = ''
    toasts.success('域名已移除')
    await loadAll()
  } catch (err) {
    logError('admin.mail.domain.del', err)
    toasts.error('删除域名失败', describeError(err))
  } finally {
    delDomainBusy.value = false
  }
}

function openRuleModal(existing?: GroupMailDomain): void {
  if (ruleBusy.value) return
  if (existing) {
    ruleForm.groupName = existing.groupName
    ruleForm.domain = existing.domain
    ruleForm.receiveEnabled = existing.receiveEnabled
  } else {
    ruleForm.groupName = pickDefaultGroupName(groups.value)
    ruleForm.domain = domains.value[0]?.domain || ''
    ruleForm.receiveEnabled = true
  }
  ruleModalOpen.value = true
}

async function saveGroupRule(): Promise<void> {
  if (!ruleForm.groupName.trim() || !ruleForm.domain) {
    toasts.error('请选择用户组与域名')
    return
  }
  if (ruleBusy.value) return
  ruleBusy.value = true
  try {
    await api.put('/api/admin/mail/group-domains', {
      groupName: ruleForm.groupName.trim(),
      domain: ruleForm.domain,
      receiveEnabled: ruleForm.receiveEnabled,
    })
    ruleModalOpen.value = false
    toasts.success('用户组域名授权已保存')
    await loadAll()
  } catch (err) {
    logError('admin.mail.rule.save', err)
    toasts.error('保存授权失败', describeError(err))
  } finally {
    ruleBusy.value = false
  }
}

const addrConfirmOpen = ref(false)
const addrConfirmTarget = ref<MailAddress | null>(null)
const addrConfirmAction = ref<AddrAction>('freeze')
const addrConfirmBusy = ref(false)

function openAddressConfirm(addr: MailAddress, action: AddrAction): void {
  if (addrConfirmBusy.value) return
  addrConfirmTarget.value = addr
  addrConfirmAction.value = action
  addrConfirmOpen.value = true
}

const addrActionMeta = computed(() => ADDR_ACTION_META[addrConfirmAction.value])
const addrConfirmTitle = computed(() => addrActionMeta.value.title)
const addrConfirmMessage = computed(
  () => `确定${addrActionMeta.value.verb}邮箱地址「${addrConfirmTarget.value?.address || ''}」吗？`,
)
const addrConfirmDetail = computed(() => addrActionMeta.value.detail)
const addrConfirmText = computed(() => addrActionMeta.value.confirm)

async function doAddressAction(): Promise<void> {
  const addr = addrConfirmTarget.value
  if (!addr || addrConfirmBusy.value) return
  const action = addrConfirmAction.value
  addrConfirmBusy.value = true
  try {
    await api.patch('/api/admin/mail/addresses', { address: addr.address, action })
    addrConfirmOpen.value = false
    addrConfirmTarget.value = null
    toasts.success(ADDR_ACTION_META[action].doneToast)
    await loadAll()
  } catch (err) {
    logError('admin.mail.addr', err)
    toasts.error('操作失败', describeError(err))
  } finally {
    addrConfirmBusy.value = false
  }
}

// 解绑审批弹窗
const reviewOpen = ref(false)
const reviewTarget = ref<MailUnbindRequest | null>(null)
const reviewApprove = ref(true)
const reviewNote = ref('')
const reviewBusy = ref(false)

function openReview(req: MailUnbindRequest, approve: boolean): void {
  if (reviewBusy.value) return
  reviewTarget.value = req
  reviewApprove.value = approve
  reviewNote.value = ''
  reviewOpen.value = true
}

async function submitReview(): Promise<void> {
  const req = reviewTarget.value
  if (!req || reviewBusy.value) return
  reviewBusy.value = true
  try {
    await api.post(`/api/admin/mail/unbind-requests/${req.id}/review`, {
      approve: reviewApprove.value,
      note: reviewNote.value.trim(),
    })
    reviewOpen.value = false
    reviewTarget.value = null
    toasts.success(reviewApprove.value ? '已批准解绑' : '已驳回解绑')
    await loadAll()
  } catch (err) {
    logError('admin.mail.review', err)
    toasts.error('审批失败', describeError(err))
  } finally {
    reviewBusy.value = false
  }
}

onMounted(() => {
  void loadAll()
})

onBeforeUnmount(() => {
  loadGate.next()
  unbindGate.next()
  logsGate.next()
  trashGate.next()
  if (logsTimer) {
    window.clearTimeout(logsTimer)
    logsTimer = null
  }
  if (trashTimer) {
    window.clearTimeout(trashTimer)
    trashTimer = null
  }
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page" :class="{ 'ac-page--canvas': tab === 'domains' }">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">全局邮箱管理</h1>

        <div v-if="tab === 'addresses' || tab === 'logs' || tab === 'trash'" class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-if="tab === 'addresses'"
            v-model="addrQuery"
            type="text"
            class="ac-search__input"
            placeholder="搜索邮箱地址或用户 ID…"
          />
          <input
            v-else-if="tab === 'logs'"
            v-model="inboundQuery"
            type="text"
            class="ac-search__input"
            placeholder="搜索 IP、发件人、收件人或详情…"
          />
          <input
            v-else
            v-model="trashQuery"
            type="text"
            class="ac-search__input"
            placeholder="搜索主题、发件人或收件人…"
          />
          <button
            v-if="tab === 'addresses' ? addrQuery : tab === 'logs' ? inboundQuery : trashQuery"
            type="button"
            class="ac-search__clear"
            aria-label="清空"
            @click="tab === 'addresses' ? (addrQuery = '') : tab === 'logs' ? (inboundQuery = '') : (trashQuery = '')"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ac-topbar__right">
        <div v-if="tab === 'unbinds'" class="am-filter-wrap">
          <AppSelect
            v-model="unbindStatusFilter"
            size="sm"
            :options="unbindFilterOptions"
            @update:model-value="loadUnbinds"
          />
        </div>
        <div v-else-if="tab === 'logs'" class="am-filter-wrap">
          <AppSelect
            v-model="inboundOutcome"
            size="sm"
            :options="inboundFilterOptions"
            @update:model-value="() => { inboundOffset = 0; loadInboundLogs() }"
          />
        </div>
        <AppButton
          v-else-if="tab === 'trash'"
          size="sm"
          variant="danger"
          icon="trash"
          :disabled="trashTotal === 0 || purgeAllMailBusy || purgeMailBusy"
          :loading="purgeAllMailBusy"
          @click="openPurgeAllMail"
        >
          清空系统回收站
        </AppButton>

        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="loadAll">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist">
        <button
          v-if="canMail"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'domains' }"
          @click="tab = 'domains'"
        >
          <span>域名与组策略</span>
          <span class="ac-tab__count">{{ domains.length }}</span>
        </button>
        <button
          v-if="canMail"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'addresses' }"
          @click="tab = 'addresses'"
        >
          <span>全局邮箱地址</span>
          <span class="ac-tab__count">{{ addresses.length }}</span>
        </button>
        <button
          v-if="canUnbind"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'unbinds' }"
          @click="tab = 'unbinds'"
        >
          <span>解绑审批</span>
          <span v-if="pendingUnbindCount > 0" class="ac-tab__count">{{ pendingUnbindCount }}</span>
        </button>
        <button
          v-if="canMail"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'logs' }"
          @click="tab = 'logs'"
        >
          <span>入站日志</span>
        </button>
        <button
          v-if="canMail"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'trash' }"
          @click="tab = 'trash'"
        >
          <span>系统回收站</span>
          <span class="ac-tab__count">{{ trashTotal }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <!-- Tab 1: 域名与组策略 -->
        <div v-if="tab === 'domains'" class="ac-container">
          <section class="ac-section">
            <div class="ac-section__head">
              <div>
                <h2 class="ac-section__title">系统收信域名</h2>
                <p class="ac-section__desc">需先将域名 MX 解析指向本服务器</p>
              </div>
              <AppButton size="sm" icon="plus" @click="openAddDomain">添加域名</AppButton>
            </div>

            <div class="ac-panel">
              <div v-if="domains.length === 0" class="am-empty-inline faint">
                暂无收信域名
              </div>
              <div v-else class="ac-table">
                <div class="ac-thead am-domgrid">
                  <span>域名</span>
                  <span class="am-col-time">登记时间</span>
                  <span class="ac-cell ac-cell--right" aria-hidden="true" />
                </div>
                <div v-for="d in domains" :key="d.domain" class="ac-trow am-domgrid">
                  <code class="mono truncate am-dom">{{ d.domain }}</code>
                  <span class="faint am-time am-col-time">{{ formatTime(d.createdAt) }}</span>
                  <div class="ac-cell ac-cell--right ac-row-actions">
                    <button
                      type="button"
                      class="ac-row-btn ac-row-btn--danger"
                      title="移除域名"
                      @click="openDelDomain(d.domain)"
                    >
                      <AppIcon name="trash" :size="15" />
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </section>

          <section class="ac-section">
            <div class="ac-section__head">
              <h2 class="ac-section__title">用户组域名授权策略</h2>
              <AppButton size="sm" icon="plus" @click="openRuleModal()">配置授权策略</AppButton>
            </div>

            <div class="ac-panel">
              <div v-if="groupRules.length === 0" class="am-empty-inline faint">
                暂无用户组域名授权记录
              </div>
              <div v-else class="ac-table">
                <div class="ac-thead am-rgrid">
                  <span>用户组</span>
                  <span>授权域名</span>
                  <span class="am-col-recv">入站收信</span>
                  <span class="am-col-time">更新时间</span>
                  <span class="ac-cell ac-cell--right" aria-hidden="true" />
                </div>
                <div
                  v-for="r in groupRules"
                  :key="`${r.groupName}-${r.domain}`"
                  class="ac-trow ac-trow--click am-rgrid"
                  @click="openRuleModal(r)"
                >
                  <div class="ac-cell">
                    <span class="badge">{{ r.groupName }}</span>
                  </div>
                  <code class="mono truncate am-dom">{{ r.domain }}</code>
                  <div class="ac-cell am-col-recv">
                    <span class="ac-dot-wrap">
                      <span
                        class="ac-dot"
                        :class="r.receiveEnabled ? 'ac-dot--success' : 'ac-dot--danger'"
                      />
                      <span>{{ r.receiveEnabled ? '允许收信' : '已关闭' }}</span>
                    </span>
                  </div>
                  <span class="faint am-time am-col-time">{{ formatTime(r.updatedAt) }}</span>
                  <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
                    <button
                      type="button"
                      class="ac-row-btn"
                      title="修改策略"
                      @click="openRuleModal(r)"
                    >
                      <AppIcon name="edit" :size="15" />
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </section>
        </div>

        <!-- Tab 2: 全局邮箱地址 -->
        <template v-else-if="tab === 'addresses'">
          <div v-if="filteredAddresses.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="mail" :size="26" />
            </div>
            <p class="ac-empty__title">暂无邮箱地址记录</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead am-agrid">
              <span>邮箱地址</span>
              <span class="am-col-uid">所属用户</span>
              <span>状态</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>
            <div v-for="a in filteredAddresses" :key="a.address" class="ac-trow am-agrid">
              <code class="mono truncate am-dom">{{ a.address }}</code>
              <span class="mono faint am-time am-col-uid">#{{ a.userId }}</span>
              <div class="ac-cell">
                <span class="ac-dot-wrap">
                  <span
                    class="ac-dot"
                    :class="a.status === 'active' ? 'ac-dot--success' : 'ac-dot--warn'"
                  />
                  <span>{{ a.status === 'active' ? '正常' : '已冻结' }}</span>
                </span>
              </div>
              <div class="ac-cell ac-cell--right ac-row-actions">
                <button
                  type="button"
                  class="ac-row-btn"
                  :title="a.status === 'active' ? '冻结地址' : '恢复启用'"
                  :aria-label="a.status === 'active' ? '冻结地址' : '恢复启用'"
                  @click="openAddressConfirm(a, a.status === 'active' ? 'freeze' : 'active')"
                >
                  <AppIcon :name="a.status === 'active' ? 'pause' : 'play'" :size="15" />
                </button>
                <button
                  type="button"
                  class="ac-row-btn ac-row-btn--danger"
                  title="删除地址"
                  aria-label="删除地址"
                  @click="openAddressConfirm(a, 'delete')"
                >
                  <AppIcon name="trash" :size="15" />
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 4: 入站日志 -->
        <template v-else-if="tab === 'logs'">
          <div v-if="inboundLogs.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="mail" :size="26" />
            </div>
            <p class="ac-empty__title">暂无入站 SMTP 记录</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead am-lgrid">
              <span>时间 / 来源</span>
              <span>发件 → 收件</span>
              <span>认证</span>
              <span>状态 / 详情</span>
            </div>
            <div v-for="l in inboundLogs" :key="l.id" class="ac-trow am-lgrid">
              <div class="ac-cell am-u-main">
                <span class="faint am-time">{{ formatTime(l.createdAt) }}</span>
                <span class="mono am-time truncate">
                  {{ l.remoteIp || '-' }} · {{ l.tlsUsed ? 'TLS' : '明文' }}
                </span>
              </div>
              <div class="ac-cell am-u-main">
                <span class="mono am-time truncate">{{ l.mailFrom || '<>' }}</span>
                <span class="faint am-time truncate">→ {{ l.recipients || '-' }}</span>
              </div>
              <div class="ac-cell am-u-main">
                <span class="mono am-time">
                  SPF:{{ l.spfResult || '-' }} · DKIM:{{ l.dkimResult || '-' }}
                </span>
                <span class="faint am-time">
                  DMARC:{{ l.dmarcResult || '-' }}{{ l.sizeBytes > 0 ? ` · ${formatBytes(l.sizeBytes)}` : '' }}
                </span>
              </div>
              <div class="ac-cell am-u-main">
                <span class="ac-dot-wrap">
                  <span
                    class="ac-dot"
                    :class="
                      l.outcome === 'delivered'
                        ? 'ac-dot--success'
                        : l.outcome === 'temp_error'
                          ? 'ac-dot--warn'
                          : 'ac-dot--danger'
                    "
                  />
                  <span class="mono am-time">{{ l.code }} {{ l.stage }}</span>
                </span>
                <span class="faint am-time truncate am-reason">{{ l.detail || '-' }}</span>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 5: 系统回收站（管理员仅可彻底删除或等待定时删除） -->
        <template v-else-if="tab === 'trash'">
          <div v-if="trashLoading && trashedMails.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载系统回收站…</p>
          </div>
          <div v-else-if="trashedMails.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="trash" :size="26" />
            </div>
            <p class="ac-empty__title">{{ trashQuery ? '未找到匹配邮件' : '系统邮件回收站为空' }}</p>
            <p class="faint">用户从已归档删除或清空邮件，且无其他收件人持有后，将进入此处等待彻底删除。</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead am-tgrid">
              <span>主题与摘要</span>
              <span class="am-col-parties">发件人 / 收件人</span>
              <span class="am-col-size">体积</span>
              <span class="am-col-purge">预计自动删除</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>
            <div v-for="m in trashedMails" :key="m.id" class="ac-trow am-tgrid">
              <div class="ac-cell am-u-main">
                <div class="am-trash-subj-row">
                  <strong class="truncate am-dom">{{ m.subject || '(无主题)' }}</strong>
                  <span v-if="m.attachmentCount > 0" class="badge">{{ m.attachmentCount }} 附件</span>
                </div>
                <span class="faint truncate am-time am-reason">{{ m.snippet || '（无正文摘要）' }}</span>
              </div>
              <div class="ac-cell am-u-main am-col-parties">
                <span class="mono am-time truncate">{{ m.fromAddress || '-' }}</span>
                <span class="faint am-time truncate">→ {{ m.recipients || '-' }}</span>
              </div>
              <div class="ac-cell am-col-size mono am-time">{{ formatBytes(m.sizePlain) }}</div>
              <div class="ac-cell am-col-purge am-u-main">
                <span class="am-time">{{ m.systemPurgeAt ? formatTime(m.systemPurgeAt) : '—' }}</span>
                <span
                  class="badge"
                  :class="isUrgentMailPurge(m.systemPurgeAt) ? 'badge--warn' : ''"
                >
                  {{ formatMailPurgeRemaining(m.systemPurgeAt) }}
                </span>
              </div>
              <div class="ac-cell ac-cell--right">
                <AppButton
                  size="sm"
                  variant="danger"
                  icon="trash"
                  :disabled="purgeMailBusy || purgeAllMailBusy"
                  @click="openPurgeMail(m)"
                >
                  彻底删除
                </AppButton>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 3: 解绑审批 -->
        <template v-else>
          <div v-if="unbinds.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="shield" :size="26" />
            </div>
            <p class="ac-empty__title">暂无解绑申请</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead am-ugrid">
              <span>申请邮箱 / 原因</span>
              <span class="am-col-uid">用户 ID</span>
              <span class="am-col-status">状态</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>
            <div v-for="u in unbinds" :key="u.id" class="ac-trow am-ugrid">
              <div class="ac-cell am-u-main">
                <code class="mono truncate am-dom">{{ u.address }}</code>
                <span class="faint truncate am-time am-reason">{{ u.reason || '未填写申请原因' }}</span>
              </div>
              <span class="mono faint am-time am-col-uid">#{{ u.userId }}</span>
              <div class="ac-cell am-col-status">
                <span class="ac-dot-wrap">
                  <span
                    class="ac-dot"
                    :class="
                      u.status === 'approved'
                        ? 'ac-dot--success'
                        : u.status === 'rejected'
                          ? 'ac-dot--danger'
                          : 'ac-dot--warn'
                    "
                  />
                  <span>
                    {{ u.status === 'approved' ? '已批准' : u.status === 'rejected' ? '已驳回' : '待审批' }}
                  </span>
                </span>
              </div>
              <div class="ac-cell ac-cell--right am-ops">
                <template v-if="u.status === 'pending'">
                  <AppButton size="sm" variant="primary" @click="openReview(u, true)">批准</AppButton>
                  <AppButton size="sm" @click="openReview(u, false)">驳回</AppButton>
                </template>
                <span v-else class="faint am-time">{{ u.note || formatTime(u.reviewedAt) }}</span>
              </div>
            </div>
          </div>
        </template>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer v-if="tab !== 'domains'" class="ac-footer">
      <span v-if="tab === 'addresses'">共 {{ filteredAddresses.length }} 个邮箱地址</span>
      <template v-else-if="tab === 'logs'">
        <span>共 {{ inboundTotal }} 条入站日志（保留近 30 天）</span>
        <div class="am-ops" style="display: inline-flex; margin-left: auto">
          <AppButton
            size="sm"
            :disabled="inboundOffset <= 0 || logsLoading"
            @click="() => { inboundOffset = Math.max(0, inboundOffset - inboundLimit); loadInboundLogs() }"
          >
            上一页
          </AppButton>
          <AppButton
            size="sm"
            :disabled="inboundOffset + inboundLimit >= inboundTotal || logsLoading"
            @click="() => { inboundOffset += inboundLimit; loadInboundLogs() }"
          >
            下一页
          </AppButton>
        </div>
      </template>
      <template v-else-if="tab === 'trash'">
        <span>共 {{ trashTotal }} 封待删除邮件 · 累计 {{ formatBytes(trashTotalBytes) }}</span>
        <div v-if="trashTotal > trashLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="trashOffset <= 0 || trashLoading"
            @click="() => { trashOffset = Math.max(0, trashOffset - trashLimit); loadTrashedMails() }"
          >
            上一页
          </AppButton>
          <span>{{ trashOffset + 1 }}–{{ Math.min(trashTotal, trashOffset + trashedMails.length) }}</span>
          <AppButton
            size="sm"
            :disabled="trashOffset + trashLimit >= trashTotal || trashLoading"
            @click="() => { trashOffset += trashLimit; loadTrashedMails() }"
          >
            下一页
          </AppButton>
        </div>
      </template>
      <span v-else>共 {{ unbinds.length }} 条解绑记录 · 待审批 {{ pendingUnbindCount }} 条</span>
    </footer>

    <!-- 添加域名弹层 -->
    <AppModal
      :open="domainModalOpen"
      title="添加系统收信域名"
      width="sm"
      :busy="domainBusy"
      @close="domainModalOpen = false"
    >
      <form id="admin-add-domain" class="stack" @submit.prevent="addDomain">
        <FormField label="域名后缀" required>
          <input
            v-model="newDomain"
            type="text"
            class="input mono ac-input"
            placeholder="输入域名后缀"
            :disabled="domainBusy"
            autofocus
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="domainBusy" @click="domainModalOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-add-domain" variant="primary" :loading="domainBusy">
          添加域名
        </AppButton>
      </template>
    </AppModal>

    <!-- 用户组授权弹层 -->
    <AppModal
      :open="ruleModalOpen"
      title="配置用户组域名授权"
      width="sm"
      :busy="ruleBusy"
      @close="ruleModalOpen = false"
    >
      <form id="admin-mail-rule" class="stack" @submit.prevent="saveGroupRule">
        <FormField label="用户组">
          <AppSelect
            v-if="groupOptions.length > 0"
            v-model="ruleForm.groupName"
            :options="groupOptions"
            :disabled="ruleBusy"
          />
          <input
            v-else
            v-model="ruleForm.groupName"
            type="text"
            class="input mono ac-input"
            placeholder="输入用户组标识"
            :disabled="ruleBusy"
          />
        </FormField>
        <FormField label="允许绑定域名">
          <AppSelect v-model="ruleForm.domain" :options="domainOptions" :disabled="ruleBusy" />
        </FormField>
        <div class="am-switch-row">
          <span>允许该组在此域名下接收外部邮件</span>
          <button
            type="button"
            role="switch"
            class="ac-switch"
            :class="{ 'ac-switch--on': ruleForm.receiveEnabled }"
            :aria-checked="ruleForm.receiveEnabled"
            :disabled="ruleBusy"
            @click="ruleForm.receiveEnabled = !ruleForm.receiveEnabled"
          >
            <span class="ac-switch__thumb" />
          </button>
        </div>
      </form>
      <template #footer>
        <AppButton :disabled="ruleBusy" @click="ruleModalOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-mail-rule" variant="primary" :loading="ruleBusy">
          保存授权
        </AppButton>
      </template>
    </AppModal>

    <!-- 审批备注弹层 -->
    <AppModal
      :open="reviewOpen"
      :title="reviewApprove ? '批准解绑申请' : '驳回解绑申请'"
      width="sm"
      :busy="reviewBusy"
      @close="reviewOpen = false"
    >
      <form id="admin-unbind-review" class="stack" @submit.prevent="submitReview">
        <p class="faint">目标邮箱：{{ reviewTarget?.address }}</p>
        <FormField label="审批备注（可选）">
          <input
            v-model="reviewNote"
            type="text"
            class="input ac-input"
            placeholder="输入审批备注"
            :disabled="reviewBusy"
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="reviewBusy" @click="reviewOpen = false">取消</AppButton>
        <AppButton
          type="submit"
          form="admin-unbind-review"
          :variant="reviewApprove ? 'primary' : 'danger'"
          :loading="reviewBusy"
        >
          {{ reviewApprove ? '批准解绑' : '驳回申请' }}
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="delDomainOpen"
      title="移除收信域名"
      :message="`确定移除域名「${delDomainTarget}」吗？`"
      confirm-text="移除域名"
      danger
      :busy="delDomainBusy"
      @close="delDomainOpen = false"
      @confirm="doDelDomain"
    />

    <ConfirmDialog
      :open="addrConfirmOpen"
      :title="addrConfirmTitle"
      :message="addrConfirmMessage"
      :detail="addrConfirmDetail"
      :confirm-text="addrConfirmText"
      :danger="addrConfirmAction !== 'active'"
      :busy="addrConfirmBusy"
      @close="addrConfirmOpen = false"
      @confirm="doAddressAction"
    />

    <ConfirmDialog
      :open="purgeMailOpen"
      title="彻底删除邮件"
      :message="`确定彻底删除邮件「${purgeMailTarget?.subject || '(无主题)'}」吗？`"
      detail="删除后无法恢复，将同时清除该邮件已无其他引用的正文与附件数据。"
      confirm-text="彻底删除"
      danger
      :busy="purgeMailBusy"
      @close="purgeMailOpen = false"
      @confirm="doPurgeMail"
    />

    <ConfirmDialog
      :open="purgeAllMailOpen"
      title="清空系统邮件回收站"
      :message="`确定彻底删除系统回收站中的全部 ${trashTotal} 封邮件吗？`"
      :detail="`删除后无法恢复，将立即清除全部待删除邮件及无引用的正文和附件（约 ${formatBytes(trashTotalBytes)}）。`"
      confirm-text="清空系统回收站"
      danger
      :busy="purgeAllMailBusy"
      @close="purgeAllMailOpen = false"
      @confirm="doPurgeAllMail"
    />
  </div>
</template>

<style scoped>
.am-filter-wrap {
  width: 120px;
}

.am-empty-inline {
  padding: var(--sp-6) var(--sp-4);
  text-align: center;
  font-size: var(--fs-sm);
}

.am-domgrid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 156px 56px;
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-rgrid {
  display: grid;
  grid-template-columns: 112px minmax(0, 1fr) 112px 150px 56px;
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-agrid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) 90px 96px 78px;
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-ugrid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) 90px 96px 144px;
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-lgrid {
  display: grid;
  grid-template-columns: 165px minmax(0, 1.3fr) 170px minmax(0, 1fr);
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-tgrid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) minmax(0, 1.1fr) 86px 196px 96px;
  align-items: center;
  gap: var(--sp-3);
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.am-trash-subj-row {
  display: flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
}

.am-dom {
  max-width: 100%;
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
}

.am-time {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.am-reason {
  max-width: 100%;
}

.am-u-main {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.am-ops {
  gap: 4px;
}

.am-switch-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-2) 0;
  font-size: var(--fs-sm);
  color: var(--c-text);
}

@media (max-width: 720px) {
  .am-rgrid {
    grid-template-columns: 84px minmax(0, 1fr) 96px 44px;
  }

  .am-rgrid .am-col-time {
    display: none;
  }

  .am-agrid {
    grid-template-columns: minmax(0, 1fr) 80px 72px;
  }

  .am-agrid .am-col-uid {
    display: none;
  }

  .am-ugrid {
    grid-template-columns: minmax(0, 1fr) 84px 124px;
  }

  .am-ugrid .am-col-uid {
    display: none;
  }

  .am-tgrid {
    grid-template-columns: minmax(0, 1fr) 86px 96px;
  }

  .am-tgrid .am-col-parties,
  .am-tgrid .am-col-purge {
    display: none;
  }
}

@media (max-width: 560px) {
  .am-domgrid {
    grid-template-columns: minmax(0, 1fr) 48px;
  }

  .am-domgrid .am-col-time {
    display: none;
  }

  .am-rgrid {
    grid-template-columns: 72px minmax(0, 1fr) 92px 36px;
    gap: var(--sp-2);
    padding-left: var(--sp-3);
    padding-right: var(--sp-3);
  }

  .am-ugrid {
    grid-template-columns: minmax(0, 1fr) 118px;
  }

  .am-ugrid .am-col-status {
    display: none;
  }
}
</style>
