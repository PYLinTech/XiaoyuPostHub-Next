<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import SizeUnitInput, { type UnitOption } from '@/components/ui/SizeUnitInput.vue'
import logoUrl from '@/assets/logo.svg'
import { api } from '@/api/client'
import type { SetupStatus, StoragePoolCreateRequest, SystemMode } from '@/api/types'
import { copyWithToast, describeError, logError } from '@/lib/async'
import { useOverlayScroll } from '@/lib/overlayScroll'
import {
  ACCOUNT_HINT,
  ACCOUNT_PLACEHOLDER,
  PASSWORD_HINT,
  PASSWORD_PLACEHOLDER,
  validateAccount,
  validatePassword,
} from '@/lib/credentials'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const router = useRouter()
const session = useSession()
const toasts = useToasts()

interface SetupCompleteSummary {
  adminAccount: string
  siteName: string
  keyId: number
  encryptionGenerated: boolean
  encryptionKey?: string
  encryptionSummary: string
  storageSummary: string
  storageWarning: string
}

const state = ref<SetupStatus | null>(null)
const loading = ref(true)
const submitting = ref(false)
const checking = ref(false)
const busy = computed(() => submitting.value || checking.value)
const loadFailed = ref(false)
const result = ref<SetupCompleteSummary | null>(null)

const UNIT_BYTES = {
  KB: 1024,
  MB: 1024 ** 2,
  GB: 1024 ** 3,
  TB: 1024 ** 4,
} as const

type QuotaUnit = 'unlimited' | 'MB' | 'GB' | 'TB'
type ChunkUnit = 'KB' | 'MB' | 'GB'

const QUOTA_UNITS: UnitOption[] = [
  { value: 'unlimited', label: '不限制', unlimited: true },
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
  { value: 'TB', label: 'TB' },
]

const CHUNK_UNITS: UnitOption[] = [
  { value: 'KB', label: 'KB' },
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
]

const form = reactive({
  token: '',
  account: '',
  password: '',
  confirm: '',
  siteName: 'XiaoyuPostHub',
  registerMode: 'invite',
  systemMode: 'both' as SystemMode,
  encryptionKey: '',
  storageDriver: 'local' as 'local' | 'object',
  objProvider: 'cos',
  poolName: '本地存储',
  quotaAmount: '',
  quotaUnit: 'unlimited' as QuotaUnit,
  chunkAmount: '8',
  chunkUnit: 'MB' as ChunkUnit,
  uploadConcurrency: 4,
  downloadConcurrency: 16,
  localRootDir: './data/objects',
  objAccessKeyId: '',
  objAccessKeySecret: '',
  objBucket: '',
  objRegion: 'ap-shanghai',
  objEndpointInternal: '',
  objEndpointPublic: '',
})

const storageEnabled = ref(true)
const useCustomKey = ref(false)
const showPassword = ref(false)
const showObjSecret = ref(false)

const objectProviders = computed(() =>
  state.value?.objectProviders?.length
    ? state.value.objectProviders
    : [{ id: 'cos', name: '腾讯云 COS', description: '使用腾讯云对象存储保存文件' }],
)

const objectProviderOptions = computed(() =>
  objectProviders.value.map((p) => ({ value: p.id, label: p.name })),
)

const brandName = computed(() => state.value?.siteName?.trim() || session.state.siteName || 'XiaoyuPostHub')

// ---------------------------------------------------------------- 步骤

type StepId = 'welcome' | 'token' | 'site' | 'admin' | 'mode' | 'register' | 'encryption' | 'storage'

interface Step {
  id: StepId
  title: string
  icon: string
}

const STEPS: Step[] = [
  { id: 'welcome', title: '初始化站点', icon: 'hardDrive' },
  { id: 'token', title: '验证初始化口令', icon: 'key' },
  { id: 'site', title: '配置站点名称', icon: 'hardDrive' },
  { id: 'admin', title: '创建管理员账号', icon: 'user' },
  { id: 'mode', title: '选择站点功能', icon: 'ri-apps-line' },
  { id: 'register', title: '配置注册方式', icon: 'tag' },
  { id: 'encryption', title: '设置文件加密密钥', icon: 'lock' },
  { id: 'storage', title: '配置默认存储', icon: 'cloud' },
]

const index = ref(0)
const step = computed(() => STEPS[Math.min(index.value, STEPS.length - 1)])
const totalSteps = STEPS.length - 1
const isLast = computed(() => index.value >= STEPS.length - 1)
const isFirst = computed(() => index.value === 0)
const progress = computed(() => (index.value <= 0 ? 0 : (index.value / totalSteps) * 100))

const dir = ref<'fwd' | 'back'>('fwd')
const stepBody = ref<HTMLElement | null>(null)
const stepActions = ref<HTMLElement | null>(null)
const stepScroll = useOverlayScroll(stepBody, 'y')

function selectDriver(driver: 'local' | 'object'): void {
  form.storageDriver = driver
  if (driver === 'local' && (!form.poolName || form.poolName === '对象存储')) {
    form.poolName = '本地存储'
  } else if (driver === 'object' && (!form.poolName || form.poolName === '本地存储')) {
    form.poolName = '对象存储'
  }
}

function validateStep(id: StepId): string {
  switch (id) {
    case 'token':
      return form.token.trim() ? '' : '请输入服务端日志中的初始化口令'
    case 'site':
      return form.siteName.trim() ? '' : '请输入站点名称'
    case 'admin': {
      const accountError = validateAccount(form.account)
      if (accountError) return accountError
      const passwordError = validatePassword(form.password)
      if (passwordError) return passwordError
      if (form.password !== form.confirm) return '两次输入的密码不一致'
      return ''
    }
    case 'encryption': {
      if (!useCustomKey.value) return ''
      const trimmed = form.encryptionKey.trim()
      if (!trimmed) return '请输入加密密钥，或选择「自动生成」'
      if (/\s/.test(trimmed)) return '加密密钥不能包含空格或换行'
      return ''
    }
    case 'storage':
      if (!storageEnabled.value) return ''
      if (!form.poolName.trim()) return '请输入存储名称'
      if (form.storageDriver === 'local') {
        if (!form.localRootDir.trim()) return '请输入存储路径'
      } else {
        if (!form.objProvider.trim()) {
          return '请选择对象存储服务商'
        }
        if (!form.objAccessKeyId.trim() || !form.objAccessKeySecret.trim()) {
          return '请填写访问密钥 ID 和 Secret'
        }
        if (!form.objBucket.trim() || !form.objRegion.trim()) {
          return '请填写存储桶名称和所在地域'
        }
        if (!form.objEndpointInternal.trim() && !form.objEndpointPublic.trim()) {
          return '请至少填写内网或公网 Endpoint 之一'
        }
      }
      if (form.quotaUnit !== 'unlimited') {
        const rawQuota = form.quotaAmount.trim()
        const quotaVal = Number(rawQuota)
        if (!rawQuota || !Number.isFinite(quotaVal) || quotaVal <= 0) {
          return '请输入大于 0 的空间上限大小，如需不限制请选择「不限制」'
        }
      }
      {
        const rawChunk = form.chunkAmount.trim()
        const chunkVal = Number(rawChunk)
        const chunkBytes = Math.round(chunkVal * UNIT_BYTES[form.chunkUnit])
        if (
          !rawChunk ||
          !Number.isFinite(chunkVal) ||
          chunkVal <= 0 ||
          chunkBytes < 1024 * 1024 ||
          chunkBytes > 128 * 1024 * 1024
        ) {
          return '存储分片大小需在 1 MB 到 128 MB 之间'
        }
      }
      if (!Number.isFinite(form.uploadConcurrency) || form.uploadConcurrency < 1 || form.uploadConcurrency > 64) {
        return '存储上传总并发数需在 1 到 64 之间'
      }
      if (!Number.isFinite(form.downloadConcurrency) || form.downloadConcurrency < 1 || form.downloadConcurrency > 256) {
        return '存储下载总并发数需在 1 到 256 之间'
      }
      return ''
    default:
      return ''
  }
}

async function validateStepOnServer(id: StepId): Promise<string> {
  if (id !== 'token' && id !== 'admin' && id !== 'encryption') return ''

  checking.value = true
  try {
    await api.post(
      '/api/setup/validate',
      {
        step: id,
        token: form.token.trim(),
        account: form.account.trim(),
        password: form.password,
        encryptionKey: id === 'encryption' && useCustomKey.value ? form.encryptionKey.trim() : '',
      },
      false,
    )
    return ''
  } catch (err) {
    logError('setup-validate', err)
    return describeError(err)
  } finally {
    checking.value = false
  }
}

async function next(): Promise<void> {
  if (busy.value) return
  const current = step.value.id
  const message = validateStep(current)
  if (message) {
    toasts.error(message)
    return
  }
  if (isLast.value) {
    void submit()
    return
  }
  const serverMessage = await validateStepOnServer(current)
  if (serverMessage) {
    toasts.error(serverMessage)
    return
  }
  dir.value = 'fwd'
  index.value += 1
}

function back(): void {
  if (isFirst.value) return
  dir.value = 'back'
  index.value -= 1
}

function onStepEntered(): void {
  const field = stepBody.value?.querySelector<HTMLElement>('input, textarea, select')
  if (field) {
    field.focus()
    return
  }
  const buttons = stepActions.value?.querySelectorAll<HTMLButtonElement>('button')
  buttons?.[buttons.length - 1]?.focus()
}

onMounted(async () => {
  try {
    const info = session.state.setup ?? (await api.get<SetupStatus>('/api/setup/status', false))
    state.value = info
    if (info.siteName) form.siteName = info.siteName
    if (info.registerMode) form.registerMode = info.registerMode
    if (info.systemMode) form.systemMode = info.systemMode
    if (info.objectProviders?.length) form.objProvider = info.objectProviders[0].id
    if (!info.needsSetup) {
      await router.replace('/login')
    }
  } catch (err) {
    logError('setup-state', err)
    loadFailed.value = true
    toasts.error(describeError(err))
  } finally {
    loading.value = false
  }
})

function buildStoragePayload(): StoragePoolCreateRequest {
  const quotaBytes =
    form.quotaUnit === 'unlimited'
      ? null
      : Math.round(Number(form.quotaAmount.trim()) * UNIT_BYTES[form.quotaUnit])
  const uploadChunkBytes = Math.round(Number(form.chunkAmount.trim()) * UNIT_BYTES[form.chunkUnit])
  const uploadConcurrency = Math.round(form.uploadConcurrency)
  const downloadConcurrency = Math.round(form.downloadConcurrency)
  if (form.storageDriver === 'local') {
    return {
      name: form.poolName.trim(),
      driver: 'local',
      status: 'active',
      isDefault: true,
      priority: 100,
      quotaBytes,
      maxFileBytes: null,
      uploadChunkBytes,
      uploadConcurrency,
      downloadConcurrency,
      deliveryPolicy: 'proxy_preferred',
      verify: false,
      local: {
        rootDir: form.localRootDir.trim(),
        atomicWrite: true,
        reserveFreeBytes: 512 * 1024 * 1024,
      },
    }
  }
  return {
    name: form.poolName.trim(),
    driver: 'object',
    status: 'active',
    isDefault: true,
    priority: 100,
    quotaBytes,
    maxFileBytes: null,
    uploadChunkBytes,
    uploadConcurrency,
    downloadConcurrency,
    deliveryPolicy: 'proxy_preferred',
    verify: false,
    object: {
      provider: form.objProvider,
      accessKeyId: form.objAccessKeyId.trim(),
      accessKeySecret: form.objAccessKeySecret.trim(),
      bucket: form.objBucket.trim(),
      region: form.objRegion.trim(),
      prefix: '',
      endpointInternal: form.objEndpointInternal.trim(),
      endpointPublic: form.objEndpointPublic.trim(),
      serverFetchMode: form.objEndpointInternal.trim() ? 'internal' : 'public',
      directDownloadEnabled: false,
      presignTtlSeconds: 600,
    },
  }
}

async function copyGeneratedKey(): Promise<void> {
  const key = result.value?.encryptionKey
  if (!key) return
  await copyWithToast(key, '加密密钥已复制到剪贴板', toasts, '复制失败，请手动全选复制')
}

async function submit(): Promise<void> {
  for (const item of STEPS) {
    const message = validateStep(item.id)
    if (message) {
      toasts.error(message)
      dir.value = 'back'
      index.value = STEPS.indexOf(item)
      return
    }
  }

  submitting.value = true
  try {
    const authRes = await session.setupAdmin({
      token: form.token.trim(),
      account: form.account.trim(),
      password: form.password,
      displayName: form.account.trim(),
      siteName: form.siteName.trim(),
      systemMode: form.systemMode,
      encryptionKey: useCustomKey.value ? form.encryptionKey.trim() : undefined,
    })

    await api
      .put('/api/admin/settings', {
        'auth.register_mode': form.registerMode,
      })
      .catch((err) => {
        logError('setup-register-mode', err)
      })

    let storageSummary = '暂未配置，可稍后在管理后台添加'
    let storageWarning = ''
    if (storageEnabled.value) {
      try {
        await api.post('/api/admin/storages', buildStoragePayload())
        storageSummary = `已就绪（${form.poolName.trim()}）`
      } catch (err) {
        logError('setup-storage', err)
        storageSummary = '暂未启用（原因见下方）'
        storageWarning = describeError(err)
      }
    }

    try {
      const refreshed = await session.reloadSiteInfo()
      if (!refreshed || refreshed.needsSetup) {
        logError('setup-site-info', new Error('site status still incomplete after setup'))
        toasts.info('站点信息刷新未生效，刷新页面后会重新读取')
      }
    } catch (err) {
      logError('setup-site-info', err)
      toasts.info('站点信息刷新失败，刷新页面后会重新读取')
    }

    const keyId = authRes.keyId || 1
    const encryptionGenerated = Boolean(authRes.encryptionGenerated)
    result.value = {
      adminAccount: authRes.user.account,
      siteName: form.siteName.trim(),
      keyId,
      encryptionGenerated,
      encryptionKey: authRes.encryptionKey,
      encryptionSummary: encryptionGenerated ? `自动生成（#${keyId}）` : `自定义密钥（#${keyId}）`,
      storageSummary,
      storageWarning,
    }
  } catch (err) {
    logError('setup-init', err)
    toasts.error(describeError(err))
  } finally {
    submitting.value = false
  }
}

const REGISTER_MODES: Array<{ value: string; title: string; icon: string }> = [
  { value: 'invite', title: '需要邀请码', icon: 'tag' },
  { value: 'open', title: '开放注册', icon: 'users' },
  { value: 'closed', title: '关闭注册', icon: 'lock' },
]

const SYSTEM_MODES: Array<{ value: SystemMode; title: string; icon: string }> = [
  { value: 'both', title: '网盘与邮件（推荐）', icon: 'ri-apps-line' },
  { value: 'files_only', title: '仅网盘', icon: 'folder' },
]
</script>

<template>
  <div class="oobe">
    <RouterLink class="oobe__brand" to="/" :title="brandName">
      <img class="oobe__logo" :src="logoUrl" alt="" width="33" height="33" />
      <span class="oobe__name">{{ brandName }}</span>
    </RouterLink>

    <h1 class="sr-only">初始化站点</h1>

    <main class="oobe__stage">
      <p v-if="loading" class="oobe__loading">
        <span class="spinner" />
        <span class="muted">正在读取站点状态</span>
      </p>

      <p v-else-if="loadFailed" class="oobe__loading">
        <span class="muted">无法读取站点状态，请刷新页面重试</span>
      </p>

      <!-- 完成页：沿用向导的同一个卡片骨架 -->
      <section v-else-if="result" class="oobe__card oobe__card--done">
        <div class="oobe__body">
          <div class="oobe__toprow">
            <span class="oobe__tile oobe__tile--ok">
              <AppIcon name="shield" :size="24" />
            </span>
            <h2 class="oobe__title">初始化完成</h2>
          </div>

          <dl class="oobe__spec">
            <dt>管理员账号</dt>
            <dd>{{ result.adminAccount }}</dd>
            <dt>站点名称</dt>
            <dd>{{ result.siteName }}</dd>
            <dt>加密密钥</dt>
            <dd>{{ result.encryptionSummary }}</dd>
            <dt>文件存储</dt>
            <dd>{{ result.storageSummary }}</dd>
          </dl>

          <div v-if="result.encryptionGenerated && result.encryptionKey" class="oobe__fields">
            <FormField label="加密密钥">
              <template #action>
                <span class="oobe__field-note">仅显示一次，请立即保存</span>
              </template>
              <span class="oobe__keybox">
                <input
                  class="input mono oobe__keyring"
                  readonly
                  type="text"
                  :value="result.encryptionKey"
                  aria-label="生成的文件加密密钥"
                />
                <button
                  type="button"
                  class="oobe__copy"
                  title="复制密钥"
                  aria-label="复制密钥"
                  @click="copyGeneratedKey"
                >
                  <AppIcon name="copy" :size="16" />
                </button>
              </span>
            </FormField>
            <p class="notice notice--warn">
              请妥善备份密钥 #{{ result.keyId }}，丢失后文件将无法解密。
            </p>
          </div>

          <p v-if="result.storageWarning" class="notice notice--warn">
            管理员已创建，但存储未能启用：{{ result.storageWarning }}
            <br />
            这不影响登录使用，稍后可在「管理 → 存储管理」重新配置。
          </p>
        </div>

        <footer class="oobe__actions">
          <span class="spacer" />
          <AppButton variant="primary" icon="logout" @click="router.push('/files')">进入系统</AppButton>
        </footer>
      </section>

      <!-- 向导 -->
      <section v-else class="oobe__card">
        <div
          class="oobe__progress"
          :class="{ 'oobe__progress--idle': step.id === 'welcome' }"
          role="progressbar"
          :aria-hidden="step.id === 'welcome'"
          :aria-valuenow="index"
          :aria-valuemin="0"
          :aria-valuemax="totalSteps"
        >
          <span class="oobe__progress-fill" :style="{ width: `${progress}%` }" />
        </div>

        <div class="ovscroll-layer ovscroll-layer--y oobe__scroll-layer">
          <Transition
            :name="dir === 'back' ? 'step-back' : 'step-fwd'"
            mode="out-in"
            @after-enter="onStepEntered"
          >
            <div
              :key="step.id"
              ref="stepBody"
              class="oobe__body ovscroll"
              :class="{ 'oobe__body--center': step.id === 'welcome' }"
            >
            <!-- 欢迎页：只有 logo 与欢迎语，居中显示 -->
            <div v-if="step.id === 'welcome'" class="oobe__welcome">
              <span class="logo-hop">
                <img class="logo-hop__icon" :src="logoUrl" alt="" width="56" height="56" />
              </span>
              <h2 class="oobe__welcome-title">初始化站点</h2>
            </div>

            <template v-else>
              <div class="oobe__toprow">
                <span class="oobe__tile">
                  <AppIcon :name="step.icon" :size="24" />
                </span>
                <h2 class="oobe__title">{{ step.title }}</h2>
                <span class="oobe__counter faint">{{ index }} / {{ totalSteps }}</span>
              </div>

              <!-- 1 · 初始化口令 -->
              <template v-if="step.id === 'token'">
                <FormField label="初始化口令" required hint="见服务端启动日志中的 SETUP TOKEN">
                  <input
                    v-model="form.token"
                    class="input mono oobe__input"
                    type="text"
                    autocomplete="off"
                    spellcheck="false"
                    placeholder="输入初始化口令"
                    @keydown.enter="(e) => { if (!e.isComposing) void next() }"
                  />
                </FormField>
              </template>

              <!-- 2 · 站点名称 -->
              <template v-else-if="step.id === 'site'">
                <FormField label="站点名称" required>
                  <input
                    v-model="form.siteName"
                    class="input oobe__input"
                    type="text"
                    :placeholder="state?.siteName || '输入站点名称'"
                    @keydown.enter="(e) => { if (!e.isComposing) void next() }"
                  />
                </FormField>
              </template>

              <!-- 3 · 管理员账号 -->
              <template v-else-if="step.id === 'admin'">
                <div class="oobe__fields">
                  <FormField label="管理员账号" required :hint="ACCOUNT_HINT">
                    <input
                      v-model="form.account"
                      class="input oobe__input"
                      type="text"
                      autocomplete="username"
                      :placeholder="ACCOUNT_PLACEHOLDER"
                    />
                  </FormField>
                  <FormField label="管理员密码" required :hint="PASSWORD_HINT">
                    <span class="input-reveal">
                      <input
                        v-model="form.password"
                        class="input oobe__input"
                        :type="showPassword ? 'text' : 'password'"
                        autocomplete="new-password"
                        :placeholder="PASSWORD_PLACEHOLDER"
                      />
                      <button
                        type="button"
                        class="input-reveal__btn"
                        :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                        :aria-pressed="showPassword"
                        :title="showPassword ? '隐藏密码' : '显示密码'"
                        @click="showPassword = !showPassword"
                      >
                        <AppIcon :name="showPassword ? 'ri-eye-off-line' : 'eye'" :size="17" />
                      </button>
                    </span>
                  </FormField>
                  <FormField label="确认密码" required>
                    <input
                      v-model="form.confirm"
                      class="input oobe__input"
                      :type="showPassword ? 'text' : 'password'"
                      autocomplete="new-password"
                      :placeholder="PASSWORD_PLACEHOLDER"
                      @keydown.enter="(e) => { if (!e.isComposing) void next() }"
                    />
                  </FormField>
                </div>
              </template>

              <!-- 4 · 系统模式 -->
              <template v-else-if="step.id === 'mode'">
                <div class="choices">
                  <button
                    v-for="mode in SYSTEM_MODES"
                    :key="mode.value"
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': form.systemMode === mode.value }"
                    :aria-pressed="form.systemMode === mode.value"
                    @click="form.systemMode = mode.value"
                  >
                    <span class="choice__icon"><AppIcon :name="mode.icon" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">{{ mode.title }}</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                </div>
              </template>

              <!-- 5 · 注册模式 -->
              <template v-else-if="step.id === 'register'">
                <div class="choices">
                  <button
                    v-for="mode in REGISTER_MODES"
                    :key="mode.value"
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': form.registerMode === mode.value }"
                    :aria-pressed="form.registerMode === mode.value"
                    @click="form.registerMode = mode.value"
                  >
                    <span class="choice__icon"><AppIcon :name="mode.icon" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">{{ mode.title }}</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                </div>
              </template>

              <!-- 6 · 加密密钥 -->
              <template v-else-if="step.id === 'encryption'">
                <div class="choices">
                  <button
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': !useCustomKey }"
                    :aria-pressed="!useCustomKey"
                    @click="useCustomKey = false"
                  >
                    <span class="choice__icon"><AppIcon name="shield" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">自动生成（推荐）</span>
                      <span class="choice__desc">完成后显示一次，请妥善保存</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                  <button
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': useCustomKey }"
                    :aria-pressed="useCustomKey"
                    @click="useCustomKey = true"
                  >
                    <span class="choice__icon"><AppIcon name="key" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">手动输入密钥</span>
                      <span class="choice__desc">填写 32 字节 Base64 密钥</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                </div>

                <div v-if="useCustomKey" class="oobe__fields">
                  <FormField
                    label="加密密钥"
                    required
                    hint="32 字节 Base64（如 openssl rand -base64 32）"
                  >
                    <input
                      v-model="form.encryptionKey"
                      class="input mono oobe__input"
                      type="text"
                      autocomplete="off"
                      spellcheck="false"
                      placeholder="粘贴 32 字节 Base64 密钥"
                      @keydown.enter="(e) => { if (!e.isComposing) void next() }"
                    />
                  </FormField>
                </div>
              </template>

              <!-- 7 · 存储 -->
              <template v-else>
                <div class="choices">
                  <button
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': !storageEnabled }"
                    :aria-pressed="!storageEnabled"
                    @click="storageEnabled = false"
                  >
                    <span class="choice__icon"><AppIcon name="clock" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">跳过存储配置</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                  <button
                    type="button"
                    class="choice"
                    :class="{ 'choice--on': storageEnabled }"
                    :aria-pressed="storageEnabled"
                    @click="storageEnabled = true"
                  >
                    <span class="choice__icon"><AppIcon name="cloud" :size="20" /></span>
                    <span class="choice__text">
                      <span class="choice__title">立即配置存储</span>
                    </span>
                    <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                  </button>
                </div>

                <div v-if="storageEnabled" class="oobe__fields">
                  <FormField label="存放位置">
                    <div class="choices">
                      <button
                        type="button"
                        class="choice"
                        :class="{ 'choice--on': form.storageDriver === 'local' }"
                        :aria-pressed="form.storageDriver === 'local'"
                        @click="selectDriver('local')"
                      >
                        <span class="choice__icon"><AppIcon name="hardDrive" :size="20" /></span>
                        <span class="choice__text">
                          <span class="choice__title">本地存储</span>
                        </span>
                        <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                      </button>
                      <button
                        type="button"
                        class="choice"
                        :class="{ 'choice--on': form.storageDriver === 'object' }"
                        :aria-pressed="form.storageDriver === 'object'"
                        @click="selectDriver('object')"
                      >
                        <span class="choice__icon"><AppIcon name="cloud" :size="20" /></span>
                        <span class="choice__text">
                          <span class="choice__title">对象存储</span>
                        </span>
                        <span class="choice__check"><AppIcon name="check" :size="16" /></span>
                      </button>
                    </div>
                  </FormField>

                  <FormField label="存储名称" required>
                    <input
                      v-model="form.poolName"
                      class="input oobe__input"
                      type="text"
                      placeholder="输入存储名称"
                    />
                  </FormField>

                  <FormField v-if="form.storageDriver === 'local'" label="存储路径" hint="填写服务端可读可写的目录路径地址" required>
                    <input v-model="form.localRootDir" class="input mono oobe__input" type="text" placeholder="输入存储路径" />
                  </FormField>

                  <template v-else>
                    <FormField label="服务商" required>
                      <AppSelect
                        v-model="form.objProvider"
                        :options="objectProviderOptions"
                        input-class="oobe__input"
                      />
                    </FormField>
                    <FormField label="访问密钥 ID" required>
                      <input v-model="form.objAccessKeyId" class="input mono oobe__input" type="text" autocomplete="off" placeholder="输入 AccessKey ID" />
                    </FormField>
                    <FormField label="访问密钥 Secret" required>
                      <span class="input-reveal">
                        <input
                          v-model="form.objAccessKeySecret"
                          class="input mono oobe__input"
                          :type="showObjSecret ? 'text' : 'password'"
                          autocomplete="new-password"
                          placeholder="输入 AccessKey Secret"
                        />
                        <button
                          type="button"
                          class="input-reveal__btn"
                          :aria-label="showObjSecret ? '隐藏密钥' : '显示密钥'"
                          :aria-pressed="showObjSecret"
                          :title="showObjSecret ? '隐藏密钥' : '显示密钥'"
                          @click="showObjSecret = !showObjSecret"
                        >
                          <AppIcon :name="showObjSecret ? 'ri-eye-off-line' : 'eye'" :size="17" />
                        </button>
                      </span>
                    </FormField>
                    <FormField label="存储桶名称" required>
                      <input v-model="form.objBucket" class="input mono oobe__input" type="text" placeholder="输入存储桶名称" />
                    </FormField>
                    <FormField label="所在地域" required>
                      <input v-model="form.objRegion" class="input mono oobe__input" type="text" placeholder="输入所在地域" />
                    </FormField>
                    <FormField label="内网访问地址" hint="同地域部署可填，免公网流量">
                      <input v-model="form.objEndpointInternal" class="input mono oobe__input" type="text" placeholder="输入内网访问地址" />
                    </FormField>
                    <FormField label="公网访问地址" hint="用于外网直链下载">
                      <input v-model="form.objEndpointPublic" class="input mono oobe__input" type="text" placeholder="输入公网访问地址" />
                    </FormField>
                  </template>

                  <FormField label="空间上限大小">
                    <SizeUnitInput
                      v-model:amount="form.quotaAmount"
                      v-model:unit="form.quotaUnit"
                      :options="QUOTA_UNITS"
                      placeholder="输入空间上限"
                      input-class="oobe__input"
                    />
                  </FormField>

                  <FormField label="存储分片大小">
                    <SizeUnitInput
                      v-model:amount="form.chunkAmount"
                      v-model:unit="form.chunkUnit"
                      :options="CHUNK_UNITS"
                      placeholder="输入分片大小"
                      input-class="oobe__input"
                    />
                  </FormField>

                  <FormField label="存储上传总并发数">
                    <NumberStepperInput
                      v-model="form.uploadConcurrency"
                      :min="1"
                      :max="64"
                      input-class="oobe__input"
                    />
                  </FormField>

                  <FormField label="存储下载总并发数">
                    <NumberStepperInput
                      v-model="form.downloadConcurrency"
                      :min="1"
                      :max="256"
                      input-class="oobe__input"
                    />
                  </FormField>
                </div>
              </template>
            </template>
            </div>
          </Transition>
          <OverlayScrollTrack :scroll="stepScroll" />
        </div>

        <footer ref="stepActions" class="oobe__actions">
          <AppButton v-if="!isFirst" :disabled="busy" @click="back">{{ step.id === 'token' ? '返回' : '上一步' }}</AppButton>
          <span class="spacer" />
          <AppButton variant="primary" :loading="busy" @click="next">
            {{ isLast ? '完成初始化' : step.id === 'welcome' ? '开始初始化' : '下一步' }}
          </AppButton>
        </footer>
      </section>
    </main>
  </div>
</template>

<style scoped>
.oobe {
  position: relative;
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  align-items: center;
  /* 顶部留出品牌的固定位置，避免窄屏时和卡片贴在一起。 */
  padding: 76px var(--sp-4) var(--sp-10);
}

/* 品牌以左上角为锚点：整块可点，回到根页面。 */
.oobe__brand {
  position: absolute;
  top: var(--sp-5);
  left: var(--sp-5);
  max-width: calc(100% - 2 * var(--sp-5));
  display: inline-flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-md);
  color: var(--c-text);
  text-decoration: none;
  transition: background 0.14s ease;
}

.oobe__brand:hover {
  background: var(--c-hover);
  text-decoration: none;
}

.oobe__logo {
  width: 33px;
  height: 33px;
  flex: none;
  display: block;
}

.oobe__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-lg);
  font-weight: 650;
  letter-spacing: -0.01em;
}

.oobe__stage {
  width: min(620px, 100%);
  flex: 1;
  display: flex;
  flex-direction: column;
  justify-content: center;
}

.oobe__loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
}

.oobe__card {
  position: relative;
  display: flex;
  flex-direction: column;
  /* 固定高度：步骤之间的内容量差别很大，卡片跟着内容长高矮下去会让整页跳动。 */
  height: clamp(380px, calc(100dvh - 140px), 540px);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--r-lg);
  box-shadow: var(--shadow-md);
  padding: var(--sp-5) var(--sp-6) var(--sp-5);
  overflow: hidden;
}

@media (max-width: 640px) {
  .oobe {
    padding: 68px var(--sp-3) var(--sp-8);
  }

  .oobe__brand {
    top: var(--sp-4);
    left: var(--sp-4);
    max-width: calc(100% - 2 * var(--sp-4));
  }

  .oobe__card {
    height: auto;
    min-height: 360px;
    max-height: calc(100dvh - 108px);
    padding: var(--sp-5) var(--sp-4) var(--sp-4);
  }

  .oobe__title {
    font-size: var(--fs-lg);
  }
}

.oobe__card--done {
  animation: card-in 0.32s cubic-bezier(0.2, 0.9, 0.25, 1);
}

.oobe__progress {
  position: absolute;
  inset: 0 0 auto 0;
  height: 3px;
  background: var(--c-surface-sunken);
  opacity: 1;
  transition: opacity 0.24s ease;
}

.oobe__progress--idle {
  opacity: 0;
}

.oobe__progress-fill {
  display: block;
  height: 100%;
  background: var(--c-accent);
  border-radius: 0 var(--r-pill) var(--r-pill) 0;
  transition: width 0.36s cubic-bezier(0.2, 0.9, 0.25, 1);
}

.oobe__scroll-layer {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.oobe__toprow {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex: none;
}

.oobe__body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding-inline: var(--sp-3);
  display: flex;
  flex-direction: column;
  gap: var(--sp-6);
  padding-bottom: var(--sp-1);
}

.oobe__body :deep(.field) {
  gap: 6px;
}

.oobe__tile {
  width: 44px;
  height: 44px;
  border-radius: 12px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--c-accent-weak);
  color: var(--c-accent);
  flex: none;
  animation: tile-in 0.34s cubic-bezier(0.2, 0.9, 0.25, 1);
}

.oobe__tile--ok {
  background: var(--c-success-weak);
  color: var(--c-success);
}

.oobe__body--center {
  justify-content: center;
  align-items: center;
  gap: 0;
}

.oobe__welcome {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-5);
  animation: tile-in 0.34s cubic-bezier(0.2, 0.9, 0.25, 1);
}

.oobe__welcome-title {
  font-size: var(--fs-2xl);
  font-weight: 650;
  letter-spacing: -0.02em;
}

.oobe__title {
  font-size: var(--fs-xl);
  font-weight: 650;
  letter-spacing: -0.02em;
  line-height: 1.25;
}

.oobe__toprow .oobe__title {
  flex: 1;
  min-width: 0;
}

.oobe__fields {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
  animation: fields-in 0.22s ease;
}

.oobe__input,
.oobe__fields :deep(.unit-input.oobe__input),
.oobe__fields :deep(.custom-select.oobe__input),
.oobe__fields :deep(.stepper-input.oobe__input) {
  height: 40px;
  min-height: 40px;
}

.oobe__spec {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 6px var(--sp-4);
  font-size: var(--fs-xs);
  animation: fields-in 0.22s ease;
}

.oobe__spec dt {
  color: var(--c-text-muted);
}

.oobe__spec dd {
  margin: 0;
  color: var(--c-text);
  min-width: 0;
  word-break: break-all;
}

.choices {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.choice {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-md);
  background: var(--c-surface);
  text-align: left;
  cursor: pointer;
  transition: border-color 0.14s ease, background 0.14s ease, transform 0.14s ease;
}

.choice:hover {
  border-color: var(--c-accent);
  transform: translateY(-1px);
}

.choice--on {
  border-color: var(--c-accent);
  background: var(--c-accent-weak);
}

.choice__icon {
  width: 36px;
  height: 36px;
  border-radius: var(--r-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--c-surface-sunken);
  color: var(--c-text-muted);
  flex: none;
  transition: color 0.14s ease, background 0.14s ease;
}

.choice--on .choice__icon {
  background: var(--c-surface);
  color: var(--c-accent);
}

.choice__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.choice__title {
  font-size: var(--fs-sm);
  font-weight: 600;
}

.choice__desc {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  line-height: 1.45;
}

.oobe__field-note {
  font-size: var(--fs-xs);
  color: var(--c-warn);
  font-weight: 500;
}

.oobe__keybox {
  position: relative;
  display: flex;
  align-items: center;
}

.oobe__keyring {
  width: 100%;
  height: 40px;
  padding-right: 40px;
  font-size: var(--fs-xs);
}

.oobe__copy {
  position: absolute;
  right: 6px;
  top: 50%;
  transform: translateY(-50%);
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.oobe__copy:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.choice__check {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--c-border-strong);
  color: transparent;
  flex: none;
  transition: all 0.14s ease;
}

.choice--on .choice__check {
  background: var(--c-accent);
  border-color: var(--c-accent);
  color: var(--c-text-inverse);
}

.oobe__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: var(--sp-4);
  padding-top: var(--sp-4);
  border-top: 1px solid var(--c-border);
  flex: none;
}

.oobe__counter {
  margin-left: auto;
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  flex: none;
}

/* 步骤切换：前进从右侧滑入，后退从左侧滑入 */
.step-fwd-enter-active,
.step-back-enter-active {
  transition: opacity 0.2s ease, transform 0.24s cubic-bezier(0.2, 0.9, 0.25, 1);
}

.step-fwd-leave-active,
.step-back-leave-active {
  transition: opacity 0.12s ease, transform 0.12s ease;
}

.step-fwd-enter-from {
  opacity: 0;
  transform: translateX(24px);
}

.step-fwd-leave-to {
  opacity: 0;
  transform: translateX(-14px);
}

.step-back-enter-from {
  opacity: 0;
  transform: translateX(-24px);
}

.step-back-leave-to {
  opacity: 0;
  transform: translateX(14px);
}

@keyframes tile-in {
  from {
    opacity: 0;
    transform: scale(0.86);
  }
}

@keyframes fields-in {
  from {
    opacity: 0;
    transform: translateY(-4px);
  }
}

@keyframes card-in {
  from {
    opacity: 0;
    transform: translateY(8px) scale(0.99);
  }
}

@media (prefers-reduced-motion: reduce) {
  .oobe__tile,
  .oobe__fields,
  .oobe__card--done {
    animation: none;
  }

  .step-fwd-enter-active,
  .step-fwd-leave-active,
  .step-back-enter-active,
  .step-back-leave-active {
    transition: opacity 0.12s ease;
  }

  .step-fwd-enter-from,
  .step-fwd-leave-to,
  .step-back-enter-from,
  .step-back-leave-to {
    transform: none;
  }

  .choice:hover {
    transform: none;
  }
}
</style>
