<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import type {
  DeliveryPolicy,
  ObjectProviderInfo,
  StoragePoolView,
  StorageProbeResult,
  UploadCacheStatusView,
} from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import SizeUnitInput, { type UnitOption } from '@/components/ui/SizeUnitInput.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()

const pools = ref<StoragePoolView[]>([])
const providers = ref<ObjectProviderInfo[]>([])
const loading = ref(false)
const keyword = ref('')

// ---------------------------------------------------------------- 本地上传缓存配置

const cacheUnitOptions: UnitOption[] = [
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
  { value: 'TB', label: 'TB' },
]

const UNIT_FACTOR: Record<string, number> = {
  MB: 1024 * 1024,
  GB: 1024 * 1024 * 1024,
  TB: 1024 * 1024 * 1024 * 1024,
}

const uploadCacheStatus = ref<UploadCacheStatusView | null>(null)
const cacheSaving = ref(false)
const cacheRetrying = ref(false)
const cacheForm = reactive({
  enabled: false,
  dir: '',
  maxAmount: '10',
  maxUnit: 'GB',
})

function applyUploadCacheStatus(st: UploadCacheStatusView): void {
  uploadCacheStatus.value = st
  cacheForm.enabled = st.enabled
  cacheForm.dir = st.dir
  const bytes = st.maxBytes
  if (bytes <= 0) {
    cacheForm.maxAmount = '10'
    cacheForm.maxUnit = 'GB'
  } else if (bytes >= UNIT_FACTOR.TB && bytes % UNIT_FACTOR.TB === 0) {
    cacheForm.maxAmount = String(bytes / UNIT_FACTOR.TB)
    cacheForm.maxUnit = 'TB'
  } else if (bytes >= UNIT_FACTOR.GB && bytes % UNIT_FACTOR.GB === 0) {
    cacheForm.maxAmount = String(bytes / UNIT_FACTOR.GB)
    cacheForm.maxUnit = 'GB'
  } else if (bytes % UNIT_FACTOR.MB === 0) {
    cacheForm.maxAmount = String(bytes / UNIT_FACTOR.MB)
    cacheForm.maxUnit = 'MB'
  } else if (bytes >= UNIT_FACTOR.GB) {
    cacheForm.maxAmount = Number((bytes / UNIT_FACTOR.GB).toFixed(2)).toString()
    cacheForm.maxUnit = 'GB'
  } else {
    cacheForm.maxAmount = Number((bytes / UNIT_FACTOR.MB).toFixed(2)).toString()
    cacheForm.maxUnit = 'MB'
  }
}

const cacheUsagePct = computed(() => {
  const st = uploadCacheStatus.value
  if (!st || st.maxBytes <= 0) return 0
  return Math.min(100, Math.round((st.usedBytes / st.maxBytes) * 100))
})

const cacheBadge = computed(() => {
  const st = uploadCacheStatus.value
  if (!st) return { label: '加载中', cls: '' }
  if (!st.enabled) return { label: '未启用', cls: '' }
  if (!st.healthy) return { label: '目录异常', cls: 'badge--danger' }
  return { label: '已启用', cls: 'badge--success' }
})

const cacheRecentFailures = computed(() =>
  (uploadCacheStatus.value?.queue.recentJobs ?? []).filter((j) => j.state === 'failed'),
)

async function saveUploadCache(): Promise<void> {
  if (cacheSaving.value) return
  const factor = UNIT_FACTOR[cacheForm.maxUnit] ?? UNIT_FACTOR.GB
  const rawNum = Number.parseFloat(cacheForm.maxAmount.trim())
  const maxBytes = Number.isFinite(rawNum) && rawNum > 0 ? Math.round(rawNum * factor) : 0
  if (cacheForm.enabled && (!cacheForm.dir.trim() || maxBytes < UNIT_FACTOR.MB)) {
    toasts.error('参数不完整', '启用本地上传缓存需填写目录并设置至少 1 MB 容量上限')
    return
  }
  cacheSaving.value = true
  try {
    const st = await api.put<UploadCacheStatusView>('/api/admin/upload-cache', {
      enabled: cacheForm.enabled,
      dir: cacheForm.dir.trim(),
      maxBytes,
    })
    applyUploadCacheStatus(st)
    toasts.success('上传缓存配置已保存')
  } catch (err) {
    toasts.error('保存上传缓存配置失败', describeError(err))
  } finally {
    cacheSaving.value = false
  }
}

async function retryUploadCacheSync(): Promise<void> {
  if (cacheRetrying.value) return
  cacheRetrying.value = true
  try {
    const res = await api.post<{ retried: number; status: UploadCacheStatusView }>(
      '/api/admin/upload-cache/retry',
    )
    applyUploadCacheStatus(res.status)
    toasts.success(res.retried > 0 ? `已重新唤醒 ${res.retried} 个同步任务` : '当前没有待重试任务')
  } catch (err) {
    toasts.error('重试失败', describeError(err))
  } finally {
    cacheRetrying.value = false
  }
}

const filteredPools = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return pools.value
  return pools.value.filter(
    (p) =>
      p.name.toLowerCase().includes(q) ||
      p.id.toLowerCase().includes(q) ||
      p.driver.toLowerCase().includes(q),
  )
})

const providerOptions = computed<SelectOption[]>(() =>
  providers.value.map((p) => ({ value: p.id, label: p.name })),
)

const driverOptions: SelectOption[] = [
  { value: 'local', label: '本地磁盘目录 (Local)' },
  { value: 'object', label: '对象存储（腾讯云 COS）' },
]

const statusOptions: SelectOption[] = [
  { value: 'active', label: '启用（读写）' },
  { value: 'readonly', label: '只读（仅下载）' },
  { value: 'disabled', label: '停用（不可读写）' },
]

const policyOptions: SelectOption[] = [
  { value: 'proxy_preferred', label: '代理优先' },
  { value: 'direct_preferred', label: '直出优先（客户端解密/签名直链）' },
  { value: 'proxy_decrypt_only', label: '仅服务端代理流式解密' },
]

const fetchModeOptions: SelectOption[] = [
  { value: 'internal', label: '内网 Endpoint' },
  { value: 'public', label: '公网 Endpoint' },
]

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制容量' },
]

const quotaUnitOptions: SelectOption[] = [
  { value: 'GB', label: 'GB' },
  { value: 'MB', label: 'MB' },
]

async function loadAll(): Promise<void> {
  const token = gate.next()
  loading.value = true
  try {
    const [pList, provList, cacheRes] = await Promise.all([
      api.get<StoragePoolView[] | null>('/api/admin/storages'),
      api.get<ObjectProviderInfo[] | null>('/api/admin/storages/providers'),
      api.get<UploadCacheStatusView>('/api/admin/upload-cache').catch(() => null),
    ])
    if (!gate.isLatest(token)) return
    pools.value = Array.isArray(pList) ? pList : []
    providers.value = Array.isArray(provList) ? provList : []
    if (cacheRes) applyUploadCacheStatus(cacheRes)
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.storages.list', err)
    toasts.error('读取存储池失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

// ---------------------------------------------------------------- 创建 / 编辑弹层

const modalOpen = ref(false)
const editingPool = ref<StoragePoolView | null>(null)
const saveBusy = ref(false)
const probeBusy = ref(false)
const probeResult = ref<StorageProbeResult | null>(null)

const form = reactive({
  name: '',
  driver: 'local' as 'local' | 'object',
  status: 'active' as 'active' | 'readonly' | 'disabled',
  isDefault: false,
  priority: 100,
  deliveryPolicy: 'proxy_preferred' as DeliveryPolicy,
  quotaMode: 'unlimited' as 'unlimited' | 'limited',
  quotaUnit: 'GB' as 'MB' | 'GB',
  quotaGB: 100,
  maxFileMode: 'unlimited' as 'unlimited' | 'limited',
  maxFileMB: 1024,
  chunkMB: 8,
  uploadConcurrency: 3,
  downloadConcurrency: 16,
  verifyOnCreate: true,
  rootDir: './data/blobs',
  atomicWrite: true,
  reserveFreeMB: 512,
  provider: 'cos',
  bucket: '',
  region: '',
  prefix: '',
  accessKeyId: '',
  accessKeySecret: '',
  endpointInternal: '',
  endpointPublic: '',
  serverFetchMode: 'internal' as 'internal' | 'public',
  directDownloadEnabled: true,
  presignTtlSeconds: 600,
})

const isImmutableLocation = computed(() => (editingPool.value?.objectCount ?? 0) > 0)

function openCreate(): void {
  if (saveBusy.value || probeBusy.value) return
  closeContextMenu()
  editingPool.value = null
  probeResult.value = null
  form.name = ''
  form.driver = 'local'
  form.status = 'active'
  form.isDefault = pools.value.length === 0
  form.priority = 100
  form.deliveryPolicy = 'proxy_preferred'
  form.quotaMode = 'unlimited'
  form.quotaUnit = 'GB'
  form.quotaGB = 100
  form.maxFileMode = 'unlimited'
  form.maxFileMB = 1024
  form.chunkMB = 8
  form.uploadConcurrency = 3
  form.downloadConcurrency = 16
  form.verifyOnCreate = true
  form.rootDir = './data/blobs'
  form.atomicWrite = true
  form.reserveFreeMB = 512
  form.provider = providers.value[0]?.id || 'cos'
  form.bucket = ''
  form.region = ''
  form.prefix = ''
  form.accessKeyId = ''
  form.accessKeySecret = ''
  form.endpointInternal = ''
  form.endpointPublic = ''
  form.serverFetchMode = 'internal'
  form.directDownloadEnabled = true
  form.presignTtlSeconds = 600
  modalOpen.value = true
}

function openEdit(p: StoragePoolView): void {
  if (saveBusy.value || probeBusy.value) return
  closeContextMenu()
  editingPool.value = p
  probeResult.value = null
  form.name = p.name
  form.driver = p.driver
  form.status = p.status
  form.isDefault = p.isDefault
  form.priority = p.priority ?? 100
  form.deliveryPolicy = p.deliveryPolicy
  if (p.quotaBytes !== null) {
    form.quotaMode = 'limited'
    if (p.quotaBytes >= 1024 ** 3 && p.quotaBytes % 1024 ** 3 === 0) {
      form.quotaUnit = 'GB'
      form.quotaGB = Math.max(1, Math.round(p.quotaBytes / 1024 ** 3))
    } else {
      form.quotaUnit = 'MB'
      form.quotaGB = Math.max(1, Math.round(p.quotaBytes / 1024 ** 2))
    }
  } else {
    form.quotaMode = 'unlimited'
    form.quotaUnit = 'GB'
    form.quotaGB = 100
  }
  form.maxFileMode = p.maxFileBytes !== null ? 'limited' : 'unlimited'
  form.maxFileMB =
    p.maxFileBytes !== null ? Math.max(1, Math.round(p.maxFileBytes / 1024 ** 2)) : 1024
  form.chunkMB = Math.max(1, Math.round((p.uploadChunkBytes || 8 * 1024 * 1024) / 1024 ** 2))
  form.uploadConcurrency = p.uploadConcurrency ?? 3
  form.downloadConcurrency = p.downloadConcurrency ?? 16
  form.verifyOnCreate = false
  form.rootDir = p.local?.rootDir || './data/blobs'
  form.atomicWrite = p.local?.atomicWrite !== false
  form.reserveFreeMB =
    p.local?.reserveFreeBytes !== undefined && p.local?.reserveFreeBytes !== null
      ? Math.max(0, Math.round(p.local.reserveFreeBytes / 1024 ** 2))
      : 512
  form.provider = p.object?.provider || providers.value[0]?.id || 'cos'
  form.bucket = p.object?.bucket || ''
  form.region = p.object?.region || ''
  form.prefix = p.object?.prefix || ''
  form.accessKeyId = ''
  form.accessKeySecret = ''
  form.endpointInternal = p.object?.endpointInternal || ''
  form.endpointPublic = p.object?.endpointPublic || ''
  form.serverFetchMode = p.object?.serverFetchMode === 'public' ? 'public' : 'internal'
  form.directDownloadEnabled = p.object?.directDownloadEnabled !== false
  form.presignTtlSeconds = p.object?.presignTtlSeconds && p.object.presignTtlSeconds > 0
    ? p.object.presignTtlSeconds
    : 600
  modalOpen.value = true
}

function buildPayload(): Record<string, unknown> {
  const quotaScale = form.quotaUnit === 'MB' ? 1024 ** 2 : 1024 ** 3
  const payload: Record<string, unknown> = {
    name: form.name.trim(),
    driver: form.driver,
    status: form.status,
    isDefault: form.isDefault,
    priority: Number.isFinite(form.priority) ? Math.floor(form.priority) : 100,
    deliveryPolicy: form.deliveryPolicy,
    quotaBytes:
      form.quotaMode === 'limited' ? Math.max(1, Math.floor(form.quotaGB ?? 1)) * quotaScale : null,
    maxFileBytes:
      form.maxFileMode === 'limited'
        ? Math.max(1, Math.floor(form.maxFileMB ?? 1)) * 1024 ** 2
        : null,
    uploadChunkBytes: Math.max(1, Math.floor(form.chunkMB ?? 8)) * 1024 ** 2,
    uploadConcurrency: Math.max(1, Math.floor(form.uploadConcurrency ?? 3)),
    downloadConcurrency: Math.max(1, Math.floor(form.downloadConcurrency ?? 16)),
  }
  if (form.driver === 'local') {
    payload.local = {
      rootDir: form.rootDir.trim(),
      atomicWrite: form.atomicWrite,
      reserveFreeBytes: Math.max(0, Math.floor(form.reserveFreeMB ?? 0)) * 1024 ** 2,
    }
  } else {
    payload.object = {
      provider: form.provider,
      bucket: form.bucket.trim(),
      region: form.region.trim(),
      prefix: form.prefix.trim(),
      accessKeyId: form.accessKeyId.trim(),
      accessKeySecret: form.accessKeySecret.trim(),
      endpointInternal: form.endpointInternal.trim(),
      endpointPublic: form.endpointPublic.trim(),
      serverFetchMode: form.serverFetchMode,
      directDownloadEnabled: form.directDownloadEnabled,
      presignTtlSeconds: Math.max(10, Math.floor(form.presignTtlSeconds ?? 600)),
    }
  }
  if (!editingPool.value) {
    payload.verify = form.verifyOnCreate
  }
  return payload
}

async function probeInline(): Promise<void> {
  if (probeBusy.value || saveBusy.value) return
  probeBusy.value = true
  probeResult.value = null
  try {
    const id = editingPool.value?.id
    const url = id ? `/api/admin/storages/${encodeURIComponent(id)}/probe` : '/api/admin/storages/probe'
    const res = await api.post<StorageProbeResult>(url, buildPayload())
    probeResult.value = res
    if (res.ok) toasts.success(`连通性测试通过（${res.latencyMs}ms）`)
    else toasts.error('连通性测试未通过')
  } catch (err) {
    logError('admin.storages.probe', err)
    toasts.error('连通性测试失败', describeError(err))
  } finally {
    probeBusy.value = false
  }
}

const rowActionBusyId = ref<string | null>(null)

async function probeExisting(p: StoragePoolView): Promise<void> {
  closeContextMenu()
  if (rowActionBusyId.value) return
  rowActionBusyId.value = p.id
  try {
    const res = await api.post<StorageProbeResult>(
      `/api/admin/storages/${encodeURIComponent(p.id)}/probe`,
    )
    if (res.ok) {
      toasts.success(`「${p.name}」连通性正常（${res.latencyMs}ms）`)
    } else {
      toasts.error(`「${p.name}」连通性异常`)
    }
  } catch (err) {
    logError('admin.storages.probeExisting', err)
    toasts.error('连通性测试失败', describeError(err))
  } finally {
    rowActionBusyId.value = null
  }
}

async function submitStorage(): Promise<void> {
  if (saveBusy.value || probeBusy.value) return
  if (!form.name.trim()) {
    toasts.error('请填写存储池名称')
    return
  }
  saveBusy.value = true
  try {
    const payload = buildPayload()
    if (editingPool.value) {
      await api.patch(`/api/admin/storages/${encodeURIComponent(editingPool.value.id)}`, payload)
      toasts.success('存储池配置已更新')
    } else {
      await api.post('/api/admin/storages', payload)
      toasts.success('存储池已创建')
    }
    modalOpen.value = false
    await loadAll()
    void session.reloadSiteInfo()
  } catch (err) {
    logError('admin.storages.save', err)
    toasts.error('保存存储池失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

async function setDefaultPool(p: StoragePoolView): Promise<void> {
  closeContextMenu()
  if (rowActionBusyId.value) return
  rowActionBusyId.value = p.id
  try {
    await api.post(`/api/admin/storages/${encodeURIComponent(p.id)}/default`)
    toasts.success(`已将「${p.name}」设为默认存储池`)
    await loadAll()
    void session.reloadSiteInfo()
  } catch (err) {
    logError('admin.storages.default', err)
    toasts.error('设置默认失败', describeError(err))
  } finally {
    rowActionBusyId.value = null
  }
}

// ---------------------------------------------------------------- 删除与菜单

const deleteOpen = ref(false)
const deleteTarget = ref<StoragePoolView | null>(null)
const deleteBusy = ref(false)

function openDelete(p: StoragePoolView): void {
  if (deleteBusy.value) return
  closeContextMenu()
  deleteTarget.value = p
  deleteOpen.value = true
}

async function doDeletePool(): Promise<void> {
  const target = deleteTarget.value
  if (!target || deleteBusy.value) return
  deleteBusy.value = true
  try {
    await api.del(`/api/admin/storages/${encodeURIComponent(target.id)}`)
    deleteOpen.value = false
    deleteTarget.value = null
    toasts.success('存储池已删除')
    await loadAll()
    void session.reloadSiteInfo()
  } catch (err) {
    logError('admin.storages.delete', err)
    toasts.error('删除存储池失败', describeError(err))
  } finally {
    deleteBusy.value = false
  }
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  close: closeContextMenu,
  openForButton: openMenuForButton,
  openAtEvent: openMenuAtEvent,
} = useContextMenu<{ item: StoragePoolView; x: number; y: number }>()

function openRowMenu(item: StoragePoolView, event: MouseEvent): void {
  if (contextMenu.value?.item.id === item.id) {
    closeContextMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 164)
}

function onRowContextMenu(item: StoragePoolView, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function policyLabel(pol: DeliveryPolicy): string {
  if (pol === 'direct_preferred') return '直出优先'
  if (pol === 'proxy_decrypt_only') return '仅代理流'
  return '代理优先'
}

const poolRows = computed(() =>
  filteredPools.value.map((p) => {
    const pct =
      p.quotaBytes !== null && p.quotaBytes > 0
        ? Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100))
        : null
    return {
      pool: p,
      driverLabel: p.driver === 'local' ? '本地磁盘' : p.object?.provider?.toUpperCase() || '对象存储',
      dotClass:
        p.status === 'active'
          ? 'ac-dot--success'
          : p.status === 'readonly'
            ? 'ac-dot--warn'
            : 'ac-dot--danger',
      statusLabel: p.status === 'active' ? '启用' : p.status === 'readonly' ? '只读' : '停用',
      pct,
      meterTone:
        pct !== null && pct >= 90 ? 'meter__fill--danger' : pct !== null && pct >= 75 ? 'meter__fill--warn' : '',
      policyText: policyLabel(p.deliveryPolicy),
    }
  }),
)

onMounted(() => {
  void loadAll()
})

onBeforeUnmount(() => {
  gate.next()
})

const listEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(listEl, 'y')
</script>

<template>
  <div class="ac-page">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">存储池管理</h1>

        <div class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="ac-search__input"
            placeholder="搜索存储池名称、ID 或驱动…"
            aria-label="搜索存储池"
          />
          <button
            v-if="keyword"
            type="button"
            class="ac-search__clear"
            aria-label="清空"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ac-topbar__right">
        <AppButton size="sm" variant="primary" icon="plus" @click="openCreate">
          新建存储池
        </AppButton>
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="loadAll">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="listEl" class="ac-scroll ovscroll">
        <section class="uc-card" aria-label="本地上传缓存">
          <div class="uc-head">
            <div class="uc-title-wrap">
              <span class="uc-emblem">
                <AppIcon name="hardDrive" :size="16" />
              </span>
              <div>
                <div class="uc-title-row">
                  <strong class="uc-title">本地上传缓存</strong>
                  <span class="badge" :class="cacheBadge.cls">{{ cacheBadge.label }}</span>
                </div>
                <p class="uc-desc">
                  上传至对象存储时先在本地落盘、合并校验并立即交付，随后由后台异步同步至目标存储池并自动清理缓存；缓存未启用或满额时自动直写目标存储。
                </p>
              </div>
            </div>

            <div class="uc-actions">
              <div class="uc-switch-wrap">
                <span class="uc-switch-label">启用</span>
                <button
                  type="button"
                  role="switch"
                  class="ac-switch"
                  :class="{ 'ac-switch--on': cacheForm.enabled }"
                  :aria-checked="cacheForm.enabled"
                  aria-label="启用本地上传缓存"
                  :disabled="cacheSaving"
                  @click="cacheForm.enabled = !cacheForm.enabled"
                >
                  <span class="ac-switch__thumb" />
                </button>
              </div>
              <AppButton size="sm" variant="primary" :loading="cacheSaving" @click="saveUploadCache">
                保存配置
              </AppButton>
            </div>
          </div>

          <div class="uc-fields">
            <FormField label="缓存目录" hint="服务端本地独立绝对路径，不可与本地存储池目录重叠">
              <input
                v-model="cacheForm.dir"
                type="text"
                class="input mono"
                placeholder="/data/upload-cache"
                :disabled="cacheSaving"
              />
            </FormField>

            <FormField label="缓存容量上限" hint="达到上限时新上传将自动直写目标存储池">
              <SizeUnitInput
                v-model:amount="cacheForm.maxAmount"
                v-model:unit="cacheForm.maxUnit"
                :options="cacheUnitOptions"
                placeholder="10"
                :disabled="cacheSaving"
              />
            </FormField>
          </div>

          <div v-if="uploadCacheStatus" class="uc-stats">
            <div class="uc-stat-block">
              <div class="uc-stat-row">
                <span>缓存占用</span>
                <span class="mono">
                  {{ formatBytes(uploadCacheStatus.usedBytes) }}
                  <template v-if="uploadCacheStatus.maxBytes > 0">
                    / {{ formatBytes(uploadCacheStatus.maxBytes) }} ({{ cacheUsagePct }}%)
                  </template>
                </span>
              </div>
              <div class="meter meter--slim">
                <div
                  class="meter__fill"
                  :class="cacheUsagePct >= 90 ? 'meter__fill--danger' : cacheUsagePct >= 75 ? 'meter__fill--warn' : ''"
                  :style="{ width: `${cacheUsagePct}%` }"
                />
              </div>
              <div class="uc-stat-sub">
                暂存 {{ formatBytes(uploadCacheStatus.stagingBytes) }} · 待同步 {{ formatBytes(uploadCacheStatus.pendingSyncBytes) }}
                <template v-if="uploadCacheStatus.diskFreeBytes !== null">
                  · 磁盘剩余 {{ formatBytes(uploadCacheStatus.diskFreeBytes) }}
                </template>
              </div>
            </div>

            <div class="uc-queue">
              <div class="uc-queue-counts">
                <span class="badge">待同步 {{ uploadCacheStatus.queue.pending }}</span>
                <span class="badge" :class="uploadCacheStatus.queue.syncing > 0 ? 'badge--accent' : ''">
                  同步中 {{ uploadCacheStatus.queue.syncing }}
                </span>
                <span class="badge" :class="uploadCacheStatus.queue.failed > 0 ? 'badge--danger' : ''">
                  失败 {{ uploadCacheStatus.queue.failed }}
                </span>
              </div>
              <AppButton
                v-if="uploadCacheStatus.queue.failed > 0"
                size="sm"
                :loading="cacheRetrying"
                @click="retryUploadCacheSync"
              >
                立即重试
              </AppButton>
            </div>
          </div>

          <p v-if="uploadCacheStatus?.healthNote" class="uc-alert">
            {{ uploadCacheStatus.healthNote }}
          </p>

          <div v-if="cacheRecentFailures.length > 0" class="uc-failures">
            <div v-for="job in cacheRecentFailures.slice(0, 3)" :key="job.checksum" class="uc-failure-item">
              <code class="mono truncate">{{ job.objectKey }}</code>
              <span class="uc-failure-err truncate">{{ job.lastError || '同步失败' }}（重试 {{ job.attempts }} 次）</span>
            </div>
          </div>
        </section>

        <div v-if="loading && pools.length === 0" class="ac-empty">
          <span class="spinner" />
          <p class="faint">正在加载存储池…</p>
        </div>

        <div v-else-if="filteredPools.length === 0" class="ac-empty">
          <div class="ac-empty__emblem">
            <AppIcon name="hardDrive" :size="26" />
          </div>
          <p class="ac-empty__title">{{ keyword ? '没有匹配的存储池' : '尚未配置存储池' }}</p>
          <AppButton v-if="!keyword" size="sm" variant="primary" icon="plus" @click="openCreate">
            新建存储池
          </AppButton>
        </div>

        <div v-else class="ac-table">
          <div class="ac-thead st-grid">
            <span>存储池</span>
            <span class="st-col-driver">驱动 / 提供商</span>
            <span class="st-col-status">状态</span>
            <span class="st-col-usage">已用空间 / 对象</span>
            <span class="st-col-policy">交付策略</span>
            <span class="ac-cell ac-cell--right" aria-hidden="true" />
          </div>

          <div
            v-for="row in poolRows"
            :key="row.pool.id"
            class="ac-trow ac-trow--click st-grid"
            :class="{ 'ac-trow--menu': contextMenu?.item.id === row.pool.id }"
            @click="openEdit(row.pool)"
            @contextmenu="onRowContextMenu(row.pool, $event)"
          >
            <div class="ac-cell st-main">
              <span class="st-emblem">
                <AppIcon :name="row.pool.driver === 'local' ? 'hardDrive' : 'cloud'" :size="17" />
              </span>
              <div class="st-text">
                <div class="st-title">
                  <strong class="truncate">{{ row.pool.name }}</strong>
                  <span v-if="row.pool.isDefault" class="badge badge--accent">默认</span>
                </div>
                <code class="st-id truncate mono">{{ row.pool.id }} · 优先级 {{ row.pool.priority }}</code>
              </div>
            </div>

            <div class="ac-cell st-col-driver">
              <span class="badge">{{ row.driverLabel }}</span>
            </div>

            <div class="ac-cell st-col-status">
              <span class="ac-dot-wrap">
                <span class="ac-dot" :class="row.dotClass" />
                <span>{{ row.statusLabel }}</span>
              </span>
            </div>

            <div class="ac-cell st-col-usage">
              <div class="st-usage">
                <span class="mono st-usage__txt">
                  {{ formatBytes(row.pool.usedBytes) }}
                  <template v-if="row.pool.quotaBytes !== null">
                    / {{ formatBytes(row.pool.quotaBytes) }}
                  </template>
                  <template v-else> · {{ row.pool.objectCount }} 对象</template>
                </span>
                <div v-if="row.pct !== null" class="meter meter--slim">
                  <div
                    class="meter__fill"
                    :class="row.meterTone"
                    :style="{ width: `${row.pct}%` }"
                  />
                </div>
              </div>
            </div>

            <div class="ac-cell st-col-policy">
              <span class="st-sub">{{ row.policyText }}</span>
            </div>

            <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
              <button
                type="button"
                class="ac-row-btn"
                title="检测连通性"
                aria-label="检测连通性"
                :disabled="rowActionBusyId === row.pool.id"
                @click="probeExisting(row.pool)"
              >
                <AppIcon name="activity" :size="15" />
              </button>
              <button
                type="button"
                class="ac-row-btn stmenu-trigger"
                title="更多"
                aria-label="更多操作"
                @click="openRowMenu(row.pool, $event)"
              >
                <AppIcon name="ri-more-fill" :size="17" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <span>共 {{ pools.length }} 个存储池</span>
    </footer>

    <!-- 右键/三点菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="ac-menu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="ac-menu__item" role="menuitem" @click="openEdit(contextMenu.item)">
          <AppIcon name="edit" :size="15" />
          <span>编辑配置</span>
        </button>
        <button
          v-if="!contextMenu.item.isDefault"
          type="button"
          class="ac-menu__item"
          role="menuitem"
          @click="setDefaultPool(contextMenu.item)"
        >
          <AppIcon name="check" :size="15" />
          <span>设为默认存储池</span>
        </button>
        <button
          type="button"
          class="ac-menu__item"
          role="menuitem"
          @click="probeExisting(contextMenu.item)"
        >
          <AppIcon name="activity" :size="15" />
          <span>检测连通性</span>
        </button>
        <hr class="ac-menu__sep" />
        <button
          type="button"
          class="ac-menu__item ac-menu__item--danger"
          role="menuitem"
          @click="openDelete(contextMenu.item)"
        >
          <AppIcon name="trash" :size="15" />
          <span>删除存储池</span>
        </button>
      </div>
    </Teleport>

    <!-- 创建/编辑存储池弹层 -->
    <AppModal
      :open="modalOpen"
      :title="editingPool ? `编辑存储池 · ${editingPool.name}` : '新建存储池'"
      width="md"
      :busy="saveBusy || probeBusy"
      @close="modalOpen = false"
    >
      <form id="storage-pool-form" class="stack" @submit.prevent="submitStorage">
        <p v-if="isImmutableLocation" class="notice notice--warn">
          已有物理对象，驱动与存储位置已锁定不可更改。
        </p>

        <div class="ac-form-grid">
          <FormField label="存储池名称" required>
            <input
              v-model="form.name"
              type="text"
              class="input ac-input"
              placeholder="输入存储池名称"
              :disabled="saveBusy"
            />
          </FormField>

          <FormField label="存储驱动">
            <AppSelect
              v-model="form.driver"
              :options="driverOptions"
              :disabled="saveBusy || isImmutableLocation"
            />
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField label="运行状态">
            <AppSelect v-model="form.status" :options="statusOptions" :disabled="saveBusy" />
          </FormField>

          <FormField label="交付策略">
            <AppSelect
              v-model="form.deliveryPolicy"
              :options="policyOptions"
              :disabled="saveBusy"
            />
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField label="容量配额">
            <div class="ac-limit-pair">
              <AppSelect v-model="form.quotaMode" :options="limitOptions" :disabled="saveBusy" />
              <template v-if="form.quotaMode === 'limited'">
                <NumberStepperInput
                  v-model="form.quotaGB"
                  :min="1"
                  :disabled="saveBusy"
                />
                <AppSelect v-model="form.quotaUnit" :options="quotaUnitOptions" :disabled="saveBusy" />
              </template>
            </div>
          </FormField>

          <FormField label="单文件上限 (MB)">
            <div class="ac-limit-pair">
              <AppSelect v-model="form.maxFileMode" :options="limitOptions" :disabled="saveBusy" />
              <NumberStepperInput
                v-if="form.maxFileMode === 'limited'"
                v-model="form.maxFileMB"
                :min="1"
                :disabled="saveBusy"
              />
            </div>
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField label="分片大小 (MB)">
            <NumberStepperInput v-model="form.chunkMB" :min="1" :max="128" :disabled="saveBusy" />
          </FormField>
          <FormField label="上传并发">
            <NumberStepperInput
              v-model="form.uploadConcurrency"
              :min="1"
              :max="64"
              :disabled="saveBusy"
            />
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField label="下载并发">
            <NumberStepperInput
              v-model="form.downloadConcurrency"
              :min="1"
              :max="256"
              :disabled="saveBusy"
            />
          </FormField>
          <FormField label="调度优先级">
            <NumberStepperInput v-model="form.priority" :min="0" :disabled="saveBusy" />
          </FormField>
        </div>

        <!-- 本地驱动参数 -->
        <template v-if="form.driver === 'local'">
          <FormField label="本地根目录" required>
            <input
              v-model="form.rootDir"
              type="text"
              class="input mono ac-input"
              placeholder="输入存储根目录"
              :disabled="saveBusy || isImmutableLocation"
            />
          </FormField>
          <div class="ac-form-grid">
            <FormField label="保留剩余空间 (MB)">
              <NumberStepperInput v-model="form.reserveFreeMB" :min="0" :disabled="saveBusy" />
            </FormField>
            <FormField label="原子写入">
              <div class="st-switch-slot">
                <button
                  type="button"
                  role="switch"
                  class="ac-switch"
                  :class="{ 'ac-switch--on': form.atomicWrite }"
                  :aria-checked="form.atomicWrite"
                  aria-label="原子写入"
                  :disabled="saveBusy"
                  @click="form.atomicWrite = !form.atomicWrite"
                >
                  <span class="ac-switch__thumb" />
                </button>
              </div>
            </FormField>
          </div>
        </template>

        <!-- 对象存储参数 -->
        <template v-else>
          <div class="ac-form-grid">
            <FormField label="对象存储提供商">
              <AppSelect
                v-model="form.provider"
                :options="providerOptions"
                :disabled="saveBusy || isImmutableLocation"
              />
            </FormField>
            <FormField label="Bucket 名称" required>
              <input
                v-model="form.bucket"
                type="text"
                class="input mono ac-input"
                placeholder="输入 Bucket 名称"
                :disabled="saveBusy || isImmutableLocation"
              />
            </FormField>
          </div>

          <div class="ac-form-grid">
            <FormField label="Region" required>
              <input
                v-model="form.region"
                type="text"
                class="input mono ac-input"
                placeholder="输入 Region"
                :disabled="saveBusy || isImmutableLocation"
              />
            </FormField>
            <FormField label="对象前缀">
              <input
                v-model="form.prefix"
                type="text"
                class="input mono ac-input"
                placeholder="输入对象前缀"
                :disabled="saveBusy || isImmutableLocation"
              />
            </FormField>
          </div>

          <div class="ac-form-grid">
            <FormField
              label="AccessKey ID"
              :required="!editingPool || !editingPool.hasAccessKeyId"
            >
              <input
                v-model="form.accessKeyId"
                type="text"
                class="input mono ac-input"
                :placeholder="editingPool?.hasAccessKeyId ? '留空保持不变' : '输入 AccessKey ID'"
                :disabled="saveBusy"
              />
            </FormField>
            <FormField
              label="AccessKey Secret"
              :required="!editingPool || !editingPool.hasAccessKeySecret"
            >
              <input
                v-model="form.accessKeySecret"
                type="password"
                class="input mono ac-input"
                :placeholder="editingPool?.hasAccessKeySecret ? '留空保持不变' : '输入 AccessKey Secret'"
                :disabled="saveBusy"
              />
            </FormField>
          </div>

          <div class="ac-form-grid">
            <FormField label="内网 Endpoint">
              <input
                v-model="form.endpointInternal"
                type="text"
                class="input mono ac-input"
                placeholder="输入内网 Endpoint"
                :disabled="saveBusy"
              />
            </FormField>
            <FormField label="公网 Endpoint">
              <input
                v-model="form.endpointPublic"
                type="text"
                class="input mono ac-input"
                placeholder="输入公网 Endpoint"
                :disabled="saveBusy"
              />
            </FormField>
          </div>

          <div class="ac-form-grid">
            <FormField label="服务端回源方式">
              <AppSelect
                v-model="form.serverFetchMode"
                :options="fetchModeOptions"
                :disabled="saveBusy"
              />
            </FormField>
            <FormField label="允许签名直出下载">
              <div class="st-switch-slot">
                <button
                  type="button"
                  role="switch"
                  class="ac-switch"
                  :class="{ 'ac-switch--on': form.directDownloadEnabled }"
                  :aria-checked="form.directDownloadEnabled"
                  aria-label="允许签名直出下载"
                  :disabled="saveBusy"
                  @click="form.directDownloadEnabled = !form.directDownloadEnabled"
                >
                  <span class="ac-switch__thumb" />
                </button>
              </div>
            </FormField>
          </div>

          <FormField label="直出签名有效期 (秒)">
            <NumberStepperInput
              v-model="form.presignTtlSeconds"
              :min="10"
              :max="86400"
              :disabled="saveBusy"
            />
          </FormField>
        </template>

        <div class="st-switches">
          <div class="st-switch-item">
            <span>设为系统默认存储池</span>
            <button
              type="button"
              role="switch"
              class="ac-switch"
              :class="{ 'ac-switch--on': form.isDefault }"
              :aria-checked="form.isDefault"
              :disabled="saveBusy || probeBusy"
              @click="form.isDefault = !form.isDefault"
            >
              <span class="ac-switch__thumb" />
            </button>
          </div>
          <div v-if="!editingPool" class="st-switch-item">
            <span>创建前执行读写自检</span>
            <button
              type="button"
              role="switch"
              class="ac-switch"
              :class="{ 'ac-switch--on': form.verifyOnCreate }"
              :aria-checked="form.verifyOnCreate"
              :disabled="saveBusy || probeBusy"
              @click="form.verifyOnCreate = !form.verifyOnCreate"
            >
              <span class="ac-switch__thumb" />
            </button>
          </div>
        </div>

        <div v-if="probeResult" class="st-probe" :class="{ 'st-probe--ok': probeResult.ok }">
          <strong v-if="probeResult.ok">探测通过 · 耗时 {{ probeResult.latencyMs }}ms</strong>
          <strong v-else>探测失败</strong>
          <span v-if="probeResult.presignNote"> · {{ probeResult.presignNote }}</span>
        </div>
      </form>

      <template #footer>
        <div class="st-foot">
          <AppButton
            icon="activity"
            :loading="probeBusy"
            :disabled="saveBusy"
            @click="probeInline"
          >
            检测连通性
          </AppButton>
          <span class="spacer" />
          <AppButton :disabled="saveBusy" @click="modalOpen = false">取消</AppButton>
          <AppButton type="submit" form="storage-pool-form" variant="primary" :loading="saveBusy">
            {{ editingPool ? '保存配置' : '创建存储池' }}
          </AppButton>
        </div>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="deleteOpen"
      title="删除存储池"
      :message="`确定删除存储池「${deleteTarget?.name || ''}」吗？`"
      detail="仅当该存储池内物理对象数为 0 时允许删除。"
      confirm-text="删除存储池"
      danger
      :busy="deleteBusy"
      @close="deleteOpen = false"
      @confirm="doDeletePool"
    />
  </div>
</template>

<style scoped>
.uc-card {
  margin: var(--sp-3) var(--sp-4) 0;
  padding: var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.uc-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--sp-3);
  flex-wrap: wrap;
}

.uc-title-wrap {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-3);
  flex: 1;
  min-width: 240px;
}

.uc-emblem {
  width: 34px;
  height: 34px;
  border-radius: var(--r-sm);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.uc-title-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.uc-title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.uc-desc {
  margin: 4px 0 0;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  line-height: 1.45;
}

.uc-actions {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex: none;
}

.uc-switch-wrap {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-2);
}

.uc-switch-label {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.uc-fields {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) minmax(220px, 1fr);
  gap: var(--sp-3);
}

@media (max-width: 760px) {
  .uc-fields {
    grid-template-columns: minmax(0, 1fr);
  }
}

.uc-stats {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-4);
  flex-wrap: wrap;
  padding: var(--sp-3);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  border: 1px solid var(--c-border);
}

.uc-stat-block {
  flex: 1;
  min-width: 240px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.uc-stat-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--fs-xs);
  color: var(--c-text);
}

.uc-stat-sub {
  font-size: 11px;
  color: var(--c-text-faint);
}

.uc-queue {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.uc-queue-counts {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
}

.uc-alert {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-sm);
  background: var(--c-danger-weak);
  color: var(--c-danger);
  font-size: var(--fs-xs);
}

.uc-failures {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  border: 1px solid var(--c-border);
  font-size: var(--fs-xs);
}

.uc-failure-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

.uc-failure-err {
  color: var(--c-danger);
}

.st-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) 104px 80px 168px 96px 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.st-main {
  gap: var(--sp-3);
  overflow: hidden;
}

.st-emblem {
  width: 34px;
  height: 34px;
  border-radius: var(--r-sm);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.st-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.st-title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.st-title strong {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--c-text);
}

.st-id {
  font-size: 11px;
  color: var(--c-text-faint);
}

.st-sub {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.st-usage {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
  min-width: 0;
}

.st-usage__txt {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 980px) {
  .st-grid {
    grid-template-columns: minmax(0, 1.3fr) 80px 144px 68px;
  }

  .st-col-driver,
  .st-col-policy {
    display: none;
  }
}

@media (max-width: 640px) {
  .st-grid {
    grid-template-columns: minmax(0, 1fr) 68px;
  }

  .st-col-status,
  .st-col-usage {
    display: none;
  }
}

.st-switches {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.st-switch-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  font-size: var(--fs-sm);
  color: var(--c-text);
}

.st-probe {
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-md);
  background: var(--c-danger-weak);
  color: var(--c-danger);
  font-size: var(--fs-xs);
}

.st-probe--ok {
  background: var(--c-success-weak);
  color: var(--c-success);
}

.st-switch-slot {
  height: 38px;
  display: flex;
  align-items: center;
}

.st-foot {
  width: 100%;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
}
</style>
