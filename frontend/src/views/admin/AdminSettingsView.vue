<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import type {
  AdminConfigureCryptoKeyRequest,
  AdminConfigureCryptoKeyResult,
  CryptoKeySummary,
  CryptoKeyringView,
  UploadCacheStatusView,
} from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import SizeUnitInput, { type UnitOption } from '@/components/ui/SizeUnitInput.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

const SIZE_UNIT_OPTIONS_MB_GB: UnitOption[] = [
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
]

interface SettingFieldDef {
  key: string
  label: string
  desc: string
  kind: 'text' | 'bool' | 'select' | 'size'
  options?: SelectOption[]
  sizeUnits?: UnitOption[]
  sizeMinBytes?: number
  sizeMaxBytes?: number
  sizePlaceholder?: string
}

const SETTING_GROUPS: Array<{ title: string; items: SettingFieldDef[] }> = [
  {
    title: '站点与功能模块',
    items: [
      {
        key: 'site.name',
        label: '站点名称',
        desc: '',
        kind: 'text',
      },
      {
        key: 'site.system_mode',
        label: '系统运行模式',
        desc: '',
        kind: 'select',
        options: [
          { value: 'both', label: '网盘 + 邮箱' },
          { value: 'files_only', label: '仅网盘模式' },
        ],
      },
      {
        key: 'site.guest_download',
        label: '允许访客下载公开分享',
        desc: '',
        kind: 'bool',
      },
      {
        key: 'site.guest_preview',
        label: '允许访客在线预览分享',
        desc: '',
        kind: 'bool',
      },
      {
        key: 'site.direct_link_enabled',
        label: '启用直链外链功能',
        desc: '允许生成 /d/token 原文件直链',
        kind: 'bool',
      },
      {
        key: 'site.api_enabled',
        label: '启用开放 API 与密钥授权',
        desc: '',
        kind: 'bool',
      },
    ],
  },
  {
    title: '注册与安全认证',
    items: [
      {
        key: 'auth.register_mode',
        label: '新用户注册模式',
        desc: '',
        kind: 'select',
        options: [
          { value: 'invite', label: '仅邀请码注册' },
          { value: 'open', label: '自由开放注册' },
          { value: 'closed', label: '关闭公开注册' },
        ],
      },
      {
        key: 'auth.session_ttl',
        label: '登录会话有效期',
        desc: '时长格式，如 24h、720h',
        kind: 'text',
      },
      {
        key: 'auth.max_fail_delay',
        label: '登录失败退避上限',
        desc: '连续失败最长退避时长',
        kind: 'text',
      },
      {
        key: 'auth.trusted_proxies',
        label: '可信反向代理网段',
        desc: 'CIDR 网段，逗号分隔',
        kind: 'text',
      },
    ],
  },
  {
    title: '上传与交付调度',
    items: [
      {
        key: 'delivery.ticket_ttl',
        label: '交付票据有效期',
        desc: '时长格式，如 15m、1h',
        kind: 'text',
      },
      {
        key: 'delivery.ticket_max_uses',
        label: '单张票据最大请求数',
        desc: '单票据允许的断点分片请求次数',
        kind: 'text',
      },
      {
        key: 'delivery.local_decrypt_max_bytes',
        label: '最大本地解密大小',
        desc: '默认 300 MB（范围 1 MB ~ 2 GB）；明文超过该值的下载由服务端自动改走服务端明文流，浏览器不再本地解密；保存后立即对新建交付计划生效（已打开页面中用于提示的缓存值会在刷新/重新加载站点信息后更新）',
        kind: 'size',
        sizeUnits: SIZE_UNIT_OPTIONS_MB_GB,
        sizeMinBytes: 1048576,
        sizeMaxBytes: 2147483648,
        sizePlaceholder: '300',
      },
      {
        key: 'upload.max_file_bytes',
        label: '单文件体积上限',
        desc: '单位为字节，填 unlimited 表示不限制',
        kind: 'text',
      },
      {
        key: 'upload.session_ttl',
        label: '分片上传任务有效期',
        desc: '未完成任务保留时长',
        kind: 'text',
      },
    ],
  },
  {
    title: '分享、回收站与邮箱',
    items: [
      {
        key: 'share.markdown_max_chars',
        label: '分享说明最大字数',
        desc: '',
        kind: 'text',
      },
      {
        key: 'share.pickup_ttl',
        label: '取件码默认有效期',
        desc: '时长格式，填 unlimited 表示永久有效',
        kind: 'text',
      },
      {
        key: 'archive.retention_days',
        label: '用户回收站保留天数',
        desc: '到期后自动从用户回收站删除并释放空间，设为 0 表示下次维护即清理',
        kind: 'text',
      },
      {
        key: 'archive.system_purge_days',
        label: '系统回收站保留天数',
        desc: '文件与邮件进入系统回收站后到期自动彻底删除，设为 0 表示下次维护即彻底删除',
        kind: 'text',
      },
      {
        key: 'mail.receive_enabled',
        label: '开启 SMTP 入站收信',
        desc: '关闭后拒收外部入站邮件',
        kind: 'bool',
      },
      {
        key: 'mail.max_message_bytes',
        label: '单封邮件体积上限',
        desc: '含附件原始 MIME 字节上限',
        kind: 'text',
      },
      {
        key: 'mail.archive_purge_days',
        label: '已归档邮件自动清理天数',
        desc: '超过天数后彻底清理',
        kind: 'text',
      },
      {
        key: 'mail.auth_policy',
        label: '入站发件认证拦截策略',
        desc: 'SPF / DKIM / DMARC 校验后的处置方式',
        kind: 'select',
        options: [
          { value: 'mark', label: '仅验签打标（不拒收，推荐）' },
          { value: 'reject_dmarc', label: '仅拦截 DMARC p=reject 伪造邮件' },
          { value: 'reject_strict', label: '严格拦截（SPF fail 或 DMARC reject/quarantine）' },
        ],
      },
    ],
  },
  {
    title: 'CORS 跨域策略',
    items: [
      {
        key: 'cors.main_enabled',
        label: '启用主站前端 CORS',
        desc: '独立域部署前端时开启',
        kind: 'bool',
      },
      {
        key: 'cors.main_origins',
        label: '主站允许访问来源',
        desc: '多个来源以逗号分隔，不建议填 *',
        kind: 'text',
      },
      {
        key: 'cors.sdk_enabled',
        label: '启用 SDK / API 跨域',
        desc: '允许开放 API 与直链跨域调用',
        kind: 'bool',
      },
      {
        key: 'cors.sdk_origins',
        label: 'SDK 允许访问来源',
        desc: '支持 * 或逗号分隔 Origin 列表',
        kind: 'text',
      },
    ],
  },
]

const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()

const loading = ref(false)
const saveBusy = ref(false)
const resetBusy = ref(false)
const formLocked = computed(() => loading.value || saveBusy.value || resetBusy.value)
const keyword = ref('')
const activeGroup = ref<string>('all')
const originalSettings = ref<Record<string, string>>({})
const settingsMap = ref<Record<string, string>>({})
const keyring = ref<CryptoKeyringView | null>(null)
const keyringBusy = ref(false)

const CRYPTO_TAB_ID = '__crypto__'
const UPLOAD_GROUP_TITLE = '上传与交付调度'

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
const cacheRetrying = ref(false)
const cacheOrig = reactive({
  enabled: false,
  dir: '',
  maxAmount: '20',
  maxUnit: 'GB',
})
const cacheForm = reactive({
  enabled: false,
  dir: '',
  maxAmount: '20',
  maxUnit: 'GB',
})

function formatCacheMaxFields(bytes: number): { amount: string; unit: string } {
  if (bytes <= 0) return { amount: '20', unit: 'GB' }
  if (bytes >= UNIT_FACTOR.TB && bytes % UNIT_FACTOR.TB === 0) {
    return { amount: String(bytes / UNIT_FACTOR.TB), unit: 'TB' }
  }
  if (bytes >= UNIT_FACTOR.GB && bytes % UNIT_FACTOR.GB === 0) {
    return { amount: String(bytes / UNIT_FACTOR.GB), unit: 'GB' }
  }
  if (bytes % UNIT_FACTOR.MB === 0) {
    return { amount: String(bytes / UNIT_FACTOR.MB), unit: 'MB' }
  }
  if (bytes >= UNIT_FACTOR.GB) {
    return { amount: Number((bytes / UNIT_FACTOR.GB).toFixed(2)).toString(), unit: 'GB' }
  }
  return { amount: Number((bytes / UNIT_FACTOR.MB).toFixed(2)).toString(), unit: 'MB' }
}

function applyUploadCacheStatus(st: UploadCacheStatusView): void {
  uploadCacheStatus.value = st
  const { amount, unit } = formatCacheMaxFields(st.maxBytes)
  Object.assign(cacheOrig, { enabled: st.enabled, dir: st.dir, maxAmount: amount, maxUnit: unit })
  Object.assign(cacheForm, { enabled: st.enabled, dir: st.dir, maxAmount: amount, maxUnit: unit })
}

function computeCacheMaxBytes(): number {
  const factor = UNIT_FACTOR[cacheForm.maxUnit] ?? UNIT_FACTOR.GB
  const rawNum = Number.parseFloat(cacheForm.maxAmount.trim())
  return Number.isFinite(rawNum) && rawNum > 0 ? Math.round(rawNum * factor) : 0
}

const cacheDirtyEnabled = computed(() => cacheForm.enabled !== cacheOrig.enabled)
const cacheDirtyDir = computed(() => cacheForm.dir.trim() !== cacheOrig.dir.trim())
const cacheDirtyMax = computed(
  () => cacheForm.maxAmount.trim() !== cacheOrig.maxAmount.trim() || cacheForm.maxUnit !== cacheOrig.maxUnit,
)
const cacheDirty = computed(() => cacheDirtyEnabled.value || cacheDirtyDir.value || cacheDirtyMax.value)

const cacheStatusPill = computed(() => {
  const st = uploadCacheStatus.value
  if (!st) return { label: '加载中', cls: '' }
  if (!st.enabled) return { label: '未启用', cls: '' }
  if (!st.healthy) return { label: '目录异常', cls: 'ac-status-pill--danger' }
  return { label: '已启用', cls: 'ac-status-pill--success' }
})

const cacheRecentFailures = computed(() =>
  (uploadCacheStatus.value?.queue.recentJobs ?? []).filter((j) => j.state === 'failed'),
)

function matchesUploadCacheQuery(q: string): boolean {
  return (
    '启用本地上传缓存'.includes(q) ||
    '本地上传缓存'.includes(q) ||
    '上传缓存目录'.includes(q) ||
    '缓存容量上限'.includes(q) ||
    'upload.cache_enabled'.includes(q) ||
    'upload.cache_dir'.includes(q) ||
    'upload.cache_max_bytes'.includes(q) ||
    'cache'.includes(q)
  )
}

const showCryptoSection = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (q) {
    return (
      '文件加密密钥'.includes(q) ||
      '密钥组'.includes(q) ||
      '密钥'.includes(q) ||
      '加密'.includes(q) ||
      '随机'.includes(q) ||
      'kek'.includes(q) ||
      'crypto'.includes(q)
    )
  }
  return activeGroup.value === 'all' || activeGroup.value === CRYPTO_TAB_ID
})

const visibleSections = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q && activeGroup.value === CRYPTO_TAB_ID) {
    return []
  }
  const base =
    !q && activeGroup.value !== 'all'
      ? SETTING_GROUPS.filter((g) => g.title === activeGroup.value)
      : SETTING_GROUPS
  return base
    .map((grp) => {
      const items = !q
        ? grp.items
        : grp.items.filter(
            (item) =>
              item.label.toLowerCase().includes(q) ||
              item.desc.toLowerCase().includes(q) ||
              item.key.toLowerCase().includes(q),
          )
      const showCache = grp.title === UPLOAD_GROUP_TITLE && (!q || matchesUploadCacheQuery(q))
      return { title: grp.title, items, showCache }
    })
    .filter((sec) => sec.items.length > 0 || sec.showCache)
})

interface SizeSettingState {
  amount: string
  unit: string
  origAmount: string
  origUnit: string
}

const SIZE_AMOUNT_RE = /^(?:\d+(?:\.\d+)?|\.\d+)$/
const SIZE_SETTING_DEFS: SettingFieldDef[] = SETTING_GROUPS.flatMap((grp) =>
  grp.items.filter((item) => item.kind === 'size'),
)
const SIZE_SETTING_DEF_MAP: Record<string, SettingFieldDef> = Object.fromEntries(
  SIZE_SETTING_DEFS.map((item) => [item.key, item]),
)

const sizeSettings = reactive<Record<string, SizeSettingState>>(
  Object.fromEntries(
    SIZE_SETTING_DEFS.map((def) => {
      const defaultUnit = def.sizeUnits?.[0]?.value ?? 'MB'
      return [
        def.key,
        {
          amount: '',
          unit: defaultUnit,
          origAmount: '',
          origUnit: defaultUnit,
        },
      ]
    }),
  ),
)

function trimTrailingDecimalZeros(value: string): string {
  return value.includes('.') ? value.replace(/\.?0+$/, '') : value
}

function formatSizeSettingFields(
  raw: string | undefined,
  units: UnitOption[] = SIZE_UNIT_OPTIONS_MB_GB,
): { amount: string; unit: string } {
  const defaultUnit = units[0]?.value ?? 'MB'
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return { amount: '', unit: defaultUnit }
  if (!/^\d+$/.test(trimmed)) return { amount: trimmed, unit: defaultUnit }
  const bytes = Number(trimmed)
  if (!Number.isSafeInteger(bytes)) return { amount: trimmed, unit: defaultUnit }

  const hasGB = units.some((u) => u.value === 'GB')
  const hasMB = units.some((u) => u.value === 'MB')

  // >= 1 GiB 且支持 GB 时，优先使用 GB（整数或可精确往返的 1~2 位小数），避免如 1.5 GB 回显为 1536 MB
  if (hasGB && bytes >= UNIT_FACTOR.GB) {
    if (bytes % UNIT_FACTOR.GB === 0) {
      return { amount: String(bytes / UNIT_FACTOR.GB), unit: 'GB' }
    }
    for (let decimals = 1; decimals <= 2; decimals += 1) {
      const candidate = trimTrailingDecimalZeros((bytes / UNIT_FACTOR.GB).toFixed(decimals))
      if (Math.round(Number(candidate) * UNIT_FACTOR.GB) === bytes) {
        return { amount: candidate, unit: 'GB' }
      }
    }
  }
  if (hasMB) {
    if (bytes % UNIT_FACTOR.MB === 0) {
      return { amount: String(bytes / UNIT_FACTOR.MB), unit: 'MB' }
    }
    for (let decimals = 1; decimals <= 7; decimals += 1) {
      const candidate = trimTrailingDecimalZeros((bytes / UNIT_FACTOR.MB).toFixed(decimals))
      if (Math.round(Number(candidate) * UNIT_FACTOR.MB) === bytes) {
        return { amount: candidate, unit: 'MB' }
      }
    }
    return { amount: trimTrailingDecimalZeros((bytes / UNIT_FACTOR.MB).toFixed(7)), unit: 'MB' }
  }
  const factor = UNIT_FACTOR[defaultUnit] ?? UNIT_FACTOR.MB
  return { amount: trimTrailingDecimalZeros((bytes / factor).toFixed(7)), unit: defaultUnit }
}

function formatSizeBound(bytes: number, units: UnitOption[] = SIZE_UNIT_OPTIONS_MB_GB): string {
  const { amount, unit } = formatSizeSettingFields(String(bytes), units)
  return `${amount} ${unit}`
}

function syncSizeSetting(key: string, raw: string | undefined): void {
  const def = SIZE_SETTING_DEF_MAP[key]
  const st = sizeSettings[key]
  if (!def || !st) return
  const { amount, unit } = formatSizeSettingFields(raw, def.sizeUnits ?? SIZE_UNIT_OPTIONS_MB_GB)
  st.amount = amount
  st.unit = unit
  st.origAmount = amount
  st.origUnit = unit
}

function syncAllSizeSettings(map: Record<string, string>): void {
  for (const def of SIZE_SETTING_DEFS) {
    syncSizeSetting(def.key, map[def.key])
  }
}

function setSizeSettingAmount(key: string, amount: string): void {
  const st = sizeSettings[key]
  if (st) st.amount = amount
}

function setSizeSettingUnit(key: string, unit: string): void {
  const st = sizeSettings[key]
  if (st) st.unit = unit
}

function isSizeSettingDirty(key: string): boolean {
  const st = sizeSettings[key]
  if (!st) return false
  return st.amount.trim() !== st.origAmount.trim() || st.unit !== st.origUnit
}

function isSettingItemDirty(item: SettingFieldDef): boolean {
  if (item.kind === 'size') return isSizeSettingDirty(item.key)
  return (settingsMap.value[item.key] ?? '') !== (originalSettings.value[item.key] ?? '')
}

function parseAndValidateSizeSetting(
  def: SettingFieldDef,
  rawAmount: string,
  unit: string,
): { ok: true; bytes: number } | { ok: false; error: string } {
  const units = def.sizeUnits ?? SIZE_UNIT_OPTIONS_MB_GB
  const min = def.sizeMinBytes
  const max = def.sizeMaxBytes
  const rangeHint =
    min !== undefined && max !== undefined
      ? `必须在 ${formatSizeBound(min, units)} ~ ${formatSizeBound(max, units)} 之间（${min} ~ ${max} 字节）`
      : min !== undefined
        ? `不能小于 ${formatSizeBound(min, units)}（${min} 字节）`
        : max !== undefined
          ? `不能大于 ${formatSizeBound(max, units)}（${max} 字节）`
          : '必须为有效非负数值'

  const trimmed = rawAmount.trim()
  if (!SIZE_AMOUNT_RE.test(trimmed)) {
    return { ok: false, error: `${def.label}格式无效，${rangeHint}` }
  }
  const factor = UNIT_FACTOR[unit]
  if (!factor || !units.some((u) => u.value === unit)) {
    return { ok: false, error: `${def.label}单位无效` }
  }
  const bytes = Math.round(Number(trimmed) * factor)
  if (!Number.isFinite(bytes)) {
    return { ok: false, error: `${def.label}${rangeHint}` }
  }
  if ((min !== undefined && bytes < min) || (max !== undefined && bytes > max)) {
    return { ok: false, error: `${def.label}${rangeHint}` }
  }
  return { ok: true, bytes }
}

const dirtySettingKeys = computed(() => {
  const orig = originalSettings.value
  const curr = settingsMap.value
  const keys = new Set([...Object.keys(orig), ...Object.keys(curr)])
  const out: string[] = []
  for (const k of keys) {
    if (k.startsWith('upload.cache_') || k in SIZE_SETTING_DEF_MAP) continue
    if ((curr[k] ?? '') !== (orig[k] ?? '')) {
      out.push(k)
    }
  }
  return out
})

const dirtySizeSettingKeys = computed(() =>
  SIZE_SETTING_DEFS.filter((def) => isSizeSettingDirty(def.key)).map((def) => def.key),
)

const dirtyCount = computed(
  () =>
    dirtySettingKeys.value.length +
    dirtySizeSettingKeys.value.length +
    (cacheDirtyEnabled.value ? 1 : 0) +
    (cacheDirtyDir.value ? 1 : 0) +
    (cacheDirtyMax.value ? 1 : 0),
)

function toggleSettingBool(key: string): void {
  if (formLocked.value) return
  settingsMap.value[key] = settingsMap.value[key] === 'true' ? 'false' : 'true'
}

function discardSettings(): void {
  if (formLocked.value) return
  settingsMap.value = { ...originalSettings.value }
  for (const def of SIZE_SETTING_DEFS) {
    const st = sizeSettings[def.key]
    if (st) {
      st.amount = st.origAmount
      st.unit = st.origUnit
    }
  }
  Object.assign(cacheForm, { ...cacheOrig })
}

async function loadSettings(): Promise<void> {
  if (saveBusy.value || resetBusy.value) return
  const token = gate.next()
  loading.value = true
  try {
    const [res, keysRes, cacheRes] = await Promise.all([
      api.get<Record<string, string>>('/api/admin/settings'),
      api.get<CryptoKeyringView>('/api/admin/crypto/keys'),
      api.get<UploadCacheStatusView>('/api/admin/upload-cache'),
    ])
    if (!gate.isLatest(token)) return
    originalSettings.value = { ...res }
    settingsMap.value = { ...res }
    syncAllSizeSettings(res)
    keyring.value = keysRes
    applyUploadCacheStatus(cacheRes)
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.settings.get', err)
    toasts.error('读取系统设置失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

async function saveSettings(): Promise<void> {
  if (formLocked.value || dirtyCount.value === 0) return
  const sizePatch: Record<string, string> = {}
  for (const key of dirtySizeSettingKeys.value) {
    const def = SIZE_SETTING_DEF_MAP[key]
    const st = sizeSettings[key]
    if (!def || !st) continue
    const parsed = parseAndValidateSizeSetting(def, st.amount, st.unit)
    if (!parsed.ok) {
      toasts.error('参数不合法', parsed.error)
      return
    }
    sizePatch[key] = String(parsed.bytes)
  }
  const needSaveCache = cacheDirty.value
  let cacheMaxBytes = 0
  if (needSaveCache) {
    cacheMaxBytes = computeCacheMaxBytes()
    if (cacheForm.enabled && (!cacheForm.dir.trim() || cacheMaxBytes < UNIT_FACTOR.MB)) {
      toasts.error('参数不完整', '启用本地上传缓存需填写目录并设置至少 1 MB 容量上限')
      return
    }
  }
  const hasSettingPatch = dirtySettingKeys.value.length > 0 || Object.keys(sizePatch).length > 0
  saveBusy.value = true
  try {
    if (hasSettingPatch) {
      const patch: Record<string, string> = {}
      for (const k of dirtySettingKeys.value) {
        patch[k] = settingsMap.value[k] ?? ''
      }
      Object.assign(patch, sizePatch)
      const updated = await api.put<Record<string, string>>('/api/admin/settings', patch)
      originalSettings.value = { ...updated }
      settingsMap.value = { ...updated }
      syncAllSizeSettings(updated)
      void session.reloadSiteInfo()
    }
    if (needSaveCache) {
      const st = await api.put<UploadCacheStatusView>('/api/admin/upload-cache', {
        enabled: cacheForm.enabled,
        dir: cacheForm.dir.trim(),
        maxBytes: cacheMaxBytes,
      })
      applyUploadCacheStatus(st)
      const latest = await api.get<Record<string, string>>('/api/admin/settings')
      originalSettings.value = { ...latest }
      settingsMap.value = { ...latest }
      syncAllSizeSettings(latest)
    }
    toasts.success('系统设置已保存')
  } catch (err) {
    logError('admin.settings.save', err)
    toasts.error('保存系统设置失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

async function retryUploadCacheSync(): Promise<void> {
  if (cacheRetrying.value || formLocked.value) return
  cacheRetrying.value = true
  try {
    const res = await api.post<{ retried: number; status: UploadCacheStatusView }>(
      '/api/admin/upload-cache/retry',
    )
    applyUploadCacheStatus(res.status)
    toasts.success(res.retried > 0 ? `已唤醒 ${res.retried} 个同步任务` : '当前没有失败的同步任务')
  } catch (err) {
    toasts.error('重试失败', describeError(err))
  } finally {
    cacheRetrying.value = false
  }
}

const resetConfirmOpen = ref(false)
const resetTarget = ref<{ key: string; label: string } | null>(null)

function openResetConfirm(item: { key: string; label: string }): void {
  if (formLocked.value) return
  resetTarget.value = item
  resetConfirmOpen.value = true
}

async function doResetSetting(): Promise<void> {
  const target = resetTarget.value
  if (!target || resetBusy.value) return
  resetBusy.value = true
  try {
    await api.post('/api/admin/settings/reset', { key: target.key })
    resetConfirmOpen.value = false
    const latest = await api.get<Record<string, string>>('/api/admin/settings')
    const nextVal = latest[target.key] ?? ''
    originalSettings.value = { ...originalSettings.value, [target.key]: nextVal }
    settingsMap.value = { ...settingsMap.value, [target.key]: nextVal }
    if (target.key in SIZE_SETTING_DEF_MAP) {
      syncSizeSetting(target.key, nextVal)
    }
    toasts.success(`已将「${target.key}」恢复默认`)
    void session.reloadSiteInfo()
  } catch (err) {
    logError('admin.settings.reset', err)
    toasts.error('恢复默认失败', describeError(err))
  } finally {
    resetBusy.value = false
  }
}

// ---------------------------------------------------------------- 文件加密密钥管理

const keyModalOpen = ref(false)
const keyModalSubmitting = ref(false)
const replaceTargetId = ref<number | null>(null)
const keyGeneratedResult = ref<AdminConfigureCryptoKeyResult | null>(null)
const keyForm = reactive({
  mode: 'generate' as 'generate' | 'custom',
  encryptionKey: '',
})

function shortFingerprint(fp: string): string {
  return fp.startsWith('sha256:') ? fp.slice(7) : fp
}

function openCryptoKeyModal(targetId: number | null = null): void {
  if (formLocked.value || keyringBusy.value) return
  keyGeneratedResult.value = null
  replaceTargetId.value = targetId
  keyForm.mode = 'generate'
  keyForm.encryptionKey = ''
  keyModalOpen.value = true
}

function closeCryptoKeyModal(): void {
  if (keyModalSubmitting.value) return
  keyModalOpen.value = false
  keyGeneratedResult.value = null
}

async function submitCryptoKeyConfig(): Promise<void> {
  if (keyModalSubmitting.value) return
  if (keyForm.mode === 'custom') {
    const raw = keyForm.encryptionKey.trim()
    if (!raw) {
      toasts.error('请输入加密密钥，或选择「自动生成」')
      return
    }
    if (/\s/.test(raw)) {
      toasts.error('加密密钥不能包含空格或换行')
      return
    }
  }
  const targetId = replaceTargetId.value
  keyModalSubmitting.value = true
  try {
    const payload: AdminConfigureCryptoKeyRequest = {
      mode: keyForm.mode,
      encryptionKey: keyForm.mode === 'custom' ? keyForm.encryptionKey.trim() : undefined,
    }
    const res =
      targetId !== null
        ? await api.put<AdminConfigureCryptoKeyResult>(`/api/admin/crypto/keys/${targetId}`, payload)
        : await api.post<AdminConfigureCryptoKeyResult>('/api/admin/crypto/keys', payload)
    keyring.value = res.keyring
    if (res.generated && res.encryptionKey) {
      keyGeneratedResult.value = res
      toasts.success(`密钥 #${res.keyId} 已生成，请立即保存`)
    } else {
      keyModalOpen.value = false
      toasts.success(targetId !== null ? `已更换密钥 #${res.keyId}` : `已新增密钥 #${res.keyId}`)
    }
  } catch (err) {
    logError('admin.crypto.configure', err)
    toasts.error('操作失败', describeError(err))
  } finally {
    keyModalSubmitting.value = false
  }
}

async function copyCryptoKeyBackup(): Promise<void> {
  const key = keyGeneratedResult.value?.encryptionKey
  if (!key) return
  await copyWithToast(key, '密钥已复制到剪贴板', toasts, '复制失败，请手动全选复制')
}

const deleteKeyTarget = ref<CryptoKeySummary | null>(null)
const deleteKeyConfirmOpen = ref(false)

function openDeleteKeyConfirm(item: CryptoKeySummary): void {
  if (keyringBusy.value || (keyring.value?.keys.length ?? 0) <= 1 || item.fileCount > 0 || item.uploadTaskCount > 0) return
  deleteKeyTarget.value = item
  deleteKeyConfirmOpen.value = true
}

async function doDeleteCryptoKey(): Promise<void> {
  const target = deleteKeyTarget.value
  if (!target || keyringBusy.value) return
  keyringBusy.value = true
  try {
    const view = await api.del<CryptoKeyringView>(`/api/admin/crypto/keys/${target.id}`)
    keyring.value = view
    deleteKeyConfirmOpen.value = false
    toasts.success(`已删除密钥 #${target.id}`)
  } catch (err) {
    logError('admin.crypto.delete', err)
    toasts.error('删除失败', describeError(err))
  } finally {
    keyringBusy.value = false
  }
}

onMounted(() => {
  void loadSettings()
})

onBeforeUnmount(() => {
  gate.next()
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page ac-page--canvas">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">系统设置</h1>

        <div class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="ac-search__input"
            placeholder="筛选设置项…"
            aria-label="筛选系统设置"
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
        <AppButton
          size="sm"
          variant="primary"
          icon="check"
          class="ac-topbar-cta"
          title="保存设置"
          aria-label="保存设置"
          :disabled="dirtyCount === 0 || formLocked"
          :loading="saveBusy"
          @click="saveSettings"
        >
          <span class="ac-btn-label">保存设置</span>
        </AppButton>

        <button
          type="button"
          class="ac-iconbtn"
          title="刷新"
          aria-label="刷新"
          :disabled="saveBusy || resetBusy"
          @click="loadSettings"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist" aria-label="设置分组">
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': activeGroup === 'all' }"
          :aria-selected="activeGroup === 'all'"
          @click="activeGroup = 'all'"
        >
          <span>全部分组</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': activeGroup === CRYPTO_TAB_ID }"
          :aria-selected="activeGroup === CRYPTO_TAB_ID"
          @click="activeGroup = CRYPTO_TAB_ID"
        >
          <span>文件加密密钥</span>
        </button>
        <button
          v-for="grp in SETTING_GROUPS"
          :key="grp.title"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': activeGroup === grp.title }"
          :aria-selected="activeGroup === grp.title"
          @click="activeGroup = grp.title"
        >
          <span>{{ grp.title }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <div v-if="!showCryptoSection && visibleSections.length === 0" class="ac-empty">
          <div class="ac-empty__emblem">
            <AppIcon name="search" :size="26" />
          </div>
          <p class="ac-empty__title">没有匹配的设置项</p>
          <AppButton size="sm" @click="keyword = ''">清空筛选</AppButton>
        </div>

        <div v-else class="ac-container">
          <section v-if="showCryptoSection" class="ac-section">
            <div class="ac-section__head">
              <h2 class="ac-section__title">文件加密密钥</h2>
              <AppButton
                size="sm"
                variant="primary"
                icon="key"
                :disabled="formLocked || keyringBusy"
                @click="openCryptoKeyModal(null)"
              >
                {{ keyring?.ready ? '新增密钥' : '配置密钥' }}
              </AppButton>
            </div>

            <div class="ac-panel">
              <div class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <span class="ac-setting-row__desc">
                    上传文件时将从以下密钥中随机加密
                  </span>
                </div>
                <span v-if="keyring && !keyring.ready" class="ac-status-pill ac-status-pill--warn">
                  未配置
                </span>
                <span v-else-if="keyring?.ready" class="ac-tag">
                  共 {{ keyring.keyCount }} 个密钥
                </span>
              </div>

              <div v-for="k in keyring?.keys ?? []" :key="k.id" class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <div class="ac-setting-row__top">
                    <span class="ac-setting-row__label">密钥 <span class="mono">#{{ k.id }}</span></span>
                  </div>
                  <span class="ac-setting-row__desc">
                    {{ k.fileCount }} 个文件<template v-if="k.uploadTaskCount > 0"> · {{ k.uploadTaskCount }} 个上传中</template> · 指纹 <span class="mono">{{ shortFingerprint(k.fingerprint) }}</span>
                  </span>
                </div>

                <div v-if="k.fileCount === 0 && k.uploadTaskCount === 0" class="ac-crypto-actions">
                  <AppButton
                    size="sm"
                    :disabled="keyringBusy || formLocked"
                    @click="openCryptoKeyModal(k.id)"
                  >
                    更换
                  </AppButton>
                  <AppButton
                    v-if="(keyring?.keys.length ?? 0) > 1"
                    size="sm"
                    variant="danger"
                    icon="trash"
                    :disabled="keyringBusy || formLocked"
                    @click="openDeleteKeyConfirm(k)"
                  >
                    删除
                  </AppButton>
                </div>
              </div>
            </div>
          </section>

          <section v-for="sec in visibleSections" :key="sec.title" class="ac-section">
            <div class="ac-section__head">
              <h2 class="ac-section__title">{{ sec.title }}</h2>
            </div>

            <div class="ac-panel">
              <div v-for="item in sec.items" :key="item.key" class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <div class="ac-setting-row__top">
                    <span class="ac-setting-row__label" :title="item.key">{{ item.label }}</span>
                    <span
                      v-if="isSettingItemDirty(item)"
                      class="ac-setting-row__dirty"
                      title="已修改尚未保存"
                    />
                    <button
                      type="button"
                      class="ac-setting-row__reset"
                      :disabled="formLocked"
                      :title="`将 ${item.key} 恢复默认值`"
                      @click="openResetConfirm(item)"
                    >
                      恢复默认
                    </button>
                  </div>
                  <span v-if="item.desc" class="ac-setting-row__desc">{{ item.desc }}</span>
                </div>

                <div class="ac-setting-row__ctrl">
                  <button
                    v-if="item.kind === 'bool'"
                    type="button"
                    role="switch"
                    class="ac-switch"
                    :class="{ 'ac-switch--on': settingsMap[item.key] === 'true' }"
                    :aria-checked="settingsMap[item.key] === 'true'"
                    :aria-label="item.label"
                    :disabled="formLocked"
                    @click="toggleSettingBool(item.key)"
                  >
                    <span class="ac-switch__thumb" />
                  </button>
                  <AppSelect
                    v-else-if="item.kind === 'select' && item.options"
                    :model-value="settingsMap[item.key] ?? ''"
                    :options="item.options"
                    :disabled="formLocked"
                    @update:model-value="settingsMap[item.key] = $event"
                  />
                  <SizeUnitInput
                    v-else-if="item.kind === 'size'"
                    :amount="sizeSettings[item.key]?.amount ?? ''"
                    :unit="sizeSettings[item.key]?.unit ?? item.sizeUnits?.[0]?.value ?? 'MB'"
                    :options="item.sizeUnits ?? SIZE_UNIT_OPTIONS_MB_GB"
                    :placeholder="item.sizePlaceholder"
                    :disabled="formLocked"
                    @update:amount="setSizeSettingAmount(item.key, $event)"
                    @update:unit="setSizeSettingUnit(item.key, $event)"
                  />
                  <input
                    v-else
                    v-model="settingsMap[item.key]"
                    type="text"
                    class="input"
                    :disabled="formLocked"
                  />
                </div>
              </div>

              <template v-if="sec.showCache">
                <div class="ac-setting-row">
                  <div class="ac-setting-row__info">
                    <div class="ac-setting-row__top">
                      <span class="ac-setting-row__label" title="upload.cache_enabled">启用本地上传缓存</span>
                      <span v-if="cacheDirtyEnabled" class="ac-setting-row__dirty" title="已修改尚未保存" />
                    </div>
                    <span class="ac-setting-row__desc">
                      上传至对象存储时先在本地落盘、合并校验并立即交付，随后后台异步同步并自动清理缓存
                    </span>
                  </div>
                  <div class="ac-setting-row__ctrl">
                    <button
                      type="button"
                      role="switch"
                      class="ac-switch"
                      :class="{ 'ac-switch--on': cacheForm.enabled }"
                      :aria-checked="cacheForm.enabled"
                      aria-label="启用本地上传缓存"
                      :disabled="formLocked"
                      @click="cacheForm.enabled = !cacheForm.enabled"
                    >
                      <span class="ac-switch__thumb" />
                    </button>
                  </div>
                </div>

                <div class="ac-setting-row">
                  <div class="ac-setting-row__info">
                    <div class="ac-setting-row__top">
                      <span class="ac-setting-row__label" title="upload.cache_dir">本地上传缓存目录</span>
                      <span v-if="cacheDirtyDir" class="ac-setting-row__dirty" title="已修改尚未保存" />
                    </div>
                    <span class="ac-setting-row__desc">
                      服务端本地独立绝对路径（如 /data/upload-cache），不可与本地存储池重叠
                    </span>
                  </div>
                  <div class="ac-setting-row__ctrl">
                    <input
                      v-model="cacheForm.dir"
                      type="text"
                      class="input mono"
                      placeholder="/data/upload-cache"
                      :disabled="formLocked"
                    />
                  </div>
                </div>

                <div class="ac-setting-row">
                  <div class="ac-setting-row__info">
                    <div class="ac-setting-row__top">
                      <span class="ac-setting-row__label" title="upload.cache_max_bytes">本地上传缓存容量上限</span>
                      <span v-if="cacheDirtyMax" class="ac-setting-row__dirty" title="已修改尚未保存" />
                    </div>
                    <span class="ac-setting-row__desc">
                      达到上限时新上传自动直写目标对象存储，不阻塞业务上传
                    </span>
                  </div>
                  <div class="ac-setting-row__ctrl">
                    <SizeUnitInput
                      v-model:amount="cacheForm.maxAmount"
                      v-model:unit="cacheForm.maxUnit"
                      :options="cacheUnitOptions"
                      placeholder="20"
                      :disabled="formLocked"
                    />
                  </div>
                </div>

                <div v-if="uploadCacheStatus" class="ac-setting-row">
                  <div class="ac-setting-row__info">
                    <div class="ac-setting-row__top">
                      <span class="ac-setting-row__label">缓存运行与队列状态</span>
                      <span class="ac-status-pill" :class="cacheStatusPill.cls">{{ cacheStatusPill.label }}</span>
                      <span class="ac-tag">待同步 {{ uploadCacheStatus.queue.pending }}</span>
                      <span v-if="uploadCacheStatus.queue.syncing > 0" class="ac-tag ac-tag--accent">
                        同步中 {{ uploadCacheStatus.queue.syncing }}
                      </span>
                      <span
                        v-if="uploadCacheStatus.queue.failed > 0"
                        class="ac-status-pill ac-status-pill--danger"
                      >
                        失败 {{ uploadCacheStatus.queue.failed }}
                      </span>
                    </div>
                    <span class="ac-setting-row__desc">
                      已用 {{ formatBytes(uploadCacheStatus.usedBytes) }}<template v-if="uploadCacheStatus.maxBytes > 0"> / {{ formatBytes(uploadCacheStatus.maxBytes) }}</template>（暂存 {{ formatBytes(uploadCacheStatus.stagingBytes) }} · 待同步 {{ formatBytes(uploadCacheStatus.pendingSyncBytes) }}<template v-if="uploadCacheStatus.diskFreeBytes !== null"> · 磁盘剩余 {{ formatBytes(uploadCacheStatus.diskFreeBytes) }}</template>）
                    </span>
                    <span v-if="uploadCacheStatus.healthNote" class="ac-setting-row__desc ac-cache-err">
                      {{ uploadCacheStatus.healthNote }}
                    </span>
                    <span v-else-if="cacheRecentFailures.length > 0" class="ac-setting-row__desc ac-cache-err">
                      最近失败：<code class="mono">{{ cacheRecentFailures[0].objectKey }}</code> · {{ cacheRecentFailures[0].lastError || '同步失败' }}
                    </span>
                  </div>
                  <div v-if="uploadCacheStatus.queue.failed > 0" class="ac-crypto-actions">
                    <AppButton
                      size="sm"
                      :loading="cacheRetrying"
                      :disabled="formLocked"
                      @click="retryUploadCacheSync"
                    >
                      立即重试
                    </AppButton>
                  </div>
                </div>
              </template>
            </div>
          </section>

          <div v-if="dirtyCount > 0" class="ac-savebar">
            <span class="ac-savebar__text">
              <span class="ac-dot ac-dot--accent" />
              <span>有 {{ dirtyCount }} 项设置尚未保存</span>
            </span>
            <div class="ac-savebar__actions">
              <AppButton size="sm" :disabled="saveBusy" @click="discardSettings">
                放弃修改
              </AppButton>
              <AppButton size="sm" variant="primary" :loading="saveBusy" @click="saveSettings">
                保存设置
              </AppButton>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <ConfirmDialog
      :open="resetConfirmOpen"
      title="恢复默认设置"
      :message="`确定将「${resetTarget?.label || ''}」恢复为默认值吗？`"
      :detail="resetTarget ? `将立即重置服务端配置项 ${resetTarget.key} 并生效。` : ''"
      confirm-text="恢复默认"
      danger
      :busy="resetBusy"
      @close="resetConfirmOpen = false"
      @confirm="doResetSetting"
    />

    <ConfirmDialog
      :open="deleteKeyConfirmOpen"
      title="删除密钥"
      :message="`确定删除密钥 #${deleteKeyTarget?.id ?? ''} 吗？`"
      detail="删除后无法恢复。"
      confirm-text="删除"
      danger
      :busy="keyringBusy"
      @close="deleteKeyConfirmOpen = false"
      @confirm="doDeleteCryptoKey"
    />

    <AppModal
      :open="keyModalOpen"
      :title="keyGeneratedResult ? '保存新密钥' : replaceTargetId !== null ? `更换密钥 #${replaceTargetId}` : '新增加密密钥'"
      :busy="keyModalSubmitting"
      @close="closeCryptoKeyModal"
    >
      <div v-if="keyGeneratedResult" class="stack">
        <p class="notice notice--warn">
          密钥 <strong>#{{ keyGeneratedResult.keyId }}</strong> 仅显示一次，请立即备份。
        </p>
        <FormField label="密钥内容">
          <div class="ac-keybackup">
            <input
              type="text"
              readonly
              class="input mono ac-keybackup__input"
              :value="keyGeneratedResult.encryptionKey"
              aria-label="新生成的加密密钥"
            />
            <AppButton size="sm" icon="copy" @click="copyCryptoKeyBackup">复制</AppButton>
          </div>
        </FormField>
      </div>

      <form v-else id="crypto-key-form" class="stack" @submit.prevent="submitCryptoKeyConfig">
        <FormField label="生成方式">
          <div class="ac-seg">
            <button
              type="button"
              class="ac-seg__btn"
              :class="{ 'ac-seg__btn--active': keyForm.mode === 'generate' }"
              @click="keyForm.mode = 'generate'"
            >
              自动生成（推荐）
            </button>
            <button
              type="button"
              class="ac-seg__btn"
              :class="{ 'ac-seg__btn--active': keyForm.mode === 'custom' }"
              @click="keyForm.mode = 'custom'"
            >
              手动输入
            </button>
          </div>
        </FormField>

        <FormField
          v-if="keyForm.mode === 'custom'"
          label="密钥内容"
          required
          hint="32 字节 Base64 字符串"
        >
          <input
            v-model="keyForm.encryptionKey"
            type="text"
            class="input mono"
            autocomplete="off"
            spellcheck="false"
            placeholder="粘贴 32 字节 Base64 密钥"
          />
        </FormField>
      </form>

      <template #footer>
        <template v-if="keyGeneratedResult">
          <span class="spacer" />
          <AppButton variant="primary" @click="closeCryptoKeyModal">已保存，关闭</AppButton>
        </template>
        <template v-else>
          <AppButton :disabled="keyModalSubmitting" @click="closeCryptoKeyModal">取消</AppButton>
          <AppButton type="submit" form="crypto-key-form" variant="primary" :loading="keyModalSubmitting">
            {{ replaceTargetId !== null ? '确认更换' : keyForm.mode === 'generate' ? '生成并添加' : '添加密钥' }}
          </AppButton>
        </template>
      </template>
    </AppModal>
  </div>
</template>

<style scoped>
.ac-crypto-actions {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.ac-keybackup {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.ac-keybackup__input {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-xs);
}

.ac-setting-row__ctrl :deep(.unit-input) {
  width: 100%;
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.ac-cache-err {
  color: var(--c-danger);
}
</style>
