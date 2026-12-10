<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import {
  Perm,
  type PickupCodeInfo,
  type ShareAccessLog,
  type ShareAccessMode,
  type ShareItem,
  type UserNode,
} from '@/api/types'
import NodeBrowserPanel from '@/components/NodeBrowserPanel.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatRelative, formatTime, parentPath } from '@/lib/format'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

type DetailTab = 'settings' | 'pickups' | 'accesses'

const props = defineProps<{
  open: boolean
  share: ShareItem | null
}>()

const emit = defineEmits<{
  close: []
  updated: [share: ShareItem]
  requestDelete: [share: ShareItem]
}>()

const session = useSession()
const toasts = useToasts()
const detailGate = createRequestGate()

const canPickup = computed(() => session.can(Perm.Pickup))
const activeTab = ref<DetailTab>('settings')

const editAccessMode = ref<ShareAccessMode>('public')
const editPassword = ref('')
const showEditPassword = ref(false)
const editExpiry = ref('keep')
const editViewsMode = ref<'unlimited' | 'limited'>('unlimited')
const editMaxViews = ref(100)
const editDownloadsMode = ref<'unlimited' | 'limited'>('unlimited')
const editMaxDownloads = ref(20)
const editMarkdown = ref('')
const saveBusy = ref(false)
const toggleBusy = ref(false)

const pickingTarget = ref(false)
const pickedNode = ref<UserNode | null>(null)
const retargetBusy = ref(false)
const browserRef = ref<InstanceType<typeof NodeBrowserPanel> | null>(null)

const pickups = ref<PickupCodeInfo[]>([])
const pickupsLoading = ref(false)
const pickupBusy = ref(false)
const pickupUsesMode = ref<'unlimited' | 'limited'>('unlimited')
const pickupMaxUses = ref(1)
const pickupTtl = ref('default')

const accesses = ref<ShareAccessLog[]>([])
const accessesLoading = ref(false)

const accessOptions: SelectOption[] = [
  { value: 'public', label: '公开访问' },
  { value: 'password', label: '密码访问' },
  { value: 'login', label: '仅登录用户' },
  { value: 'restricted', label: '仅自己可见' },
]

const expiryUpdateOptions: SelectOption[] = [
  { value: 'keep', label: '保持当前有效期' },
  { value: 'never', label: '改为永不过期' },
  { value: '3600', label: '从现在起 1 小时' },
  { value: '86400', label: '从现在起 24 小时' },
  { value: '604800', label: '从现在起 7 天' },
  { value: '2592000', label: '从现在起 30 天' },
]

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制次数' },
]

const pickupTtlOptions: SelectOption[] = [
  { value: 'default', label: '系统默认' },
  { value: '3600', label: '1 小时' },
  { value: '86400', label: '24 小时' },
  { value: '604800', label: '7 天' },
]

function isShareExpired(sh: ShareItem): boolean {
  return sh.expiresAt > 0 && sh.expiresAt <= Math.floor(Date.now() / 1000)
}

const statusBadge = computed<{ label: string; cls: string }>(() => {
  const sh = props.share
  if (!sh) return { label: '', cls: '' }
  if (sh.disabled) return { label: '已停用', cls: 'badge--danger' }
  if (isShareExpired(sh)) return { label: '已过期', cls: 'badge--warn' }
  return { label: '生效中', cls: 'badge--success' }
})

const shareUrl = computed(() =>
  props.share ? `${window.location.origin}/s/${props.share.id}` : '',
)

function syncEditForm(sh: ShareItem): void {
  editAccessMode.value = sh.accessMode
  editPassword.value = ''
  showEditPassword.value = false
  editExpiry.value = 'keep'
  editViewsMode.value = sh.maxViews > 0 ? 'limited' : 'unlimited'
  editMaxViews.value = sh.maxViews > 0 ? sh.maxViews : 100
  editDownloadsMode.value = sh.maxDeliveries > 0 ? 'limited' : 'unlimited'
  editMaxDownloads.value = sh.maxDeliveries > 0 ? sh.maxDeliveries : 20
  editMarkdown.value = sh.customMarkdown || ''
}

async function loadDetailExtras(shareId: string): Promise<void> {
  const token = detailGate.next()
  pickupsLoading.value = canPickup.value
  accessesLoading.value = true

  try {
    const pickupPromise = canPickup.value
      ? api.get<{ items?: PickupCodeInfo[] } | null>(
          `/api/share/${encodeURIComponent(shareId)}/pickup`,
        )
      : Promise.resolve<{ items?: PickupCodeInfo[] } | null>(null)
    const accessPromise = api.get<{ items?: ShareAccessLog[] } | null>(
      `/api/share/${encodeURIComponent(shareId)}/accesses`,
    )
    const [pRes, aRes] = await Promise.all([pickupPromise, accessPromise])
    if (!detailGate.isLatest(token)) return
    pickups.value = Array.isArray(pRes?.items) ? pRes.items : []
    accesses.value = Array.isArray(aRes?.items) ? aRes.items : []
  } catch (err) {
    if (!detailGate.isLatest(token)) return
    logError('share.detail.load', err)
    toasts.error('加载分享附加信息失败', describeError(err))
  } finally {
    if (detailGate.isLatest(token)) {
      pickupsLoading.value = false
      accessesLoading.value = false
    }
  }
}

watch(
  () => [props.open, props.share?.id] as const,
  ([open, id]) => {
    pickingTarget.value = false
    pickedNode.value = null
    if (open && props.share && id) {
      activeTab.value = 'settings'
      syncEditForm(props.share)
      void loadDetailExtras(id)
    } else {
      detailGate.next()
      pickups.value = []
      accesses.value = []
      pickupsLoading.value = false
      accessesLoading.value = false
    }
  },
  { immediate: true },
)

function startRetarget(): void {
  const sh = props.share
  if (!sh || modalBusy.value) return
  pickingTarget.value = true
  pickedNode.value = null
  void nextTick(() => {
    browserRef.value?.reset(parentPath(sh.rootPath))
  })
}

function cancelRetarget(): void {
  if (retargetBusy.value) return
  pickingTarget.value = false
  pickedNode.value = null
}

async function confirmRetarget(nodeOverride?: UserNode): Promise<void> {
  const sh = props.share
  const target = nodeOverride ?? pickedNode.value
  if (!sh || !target || retargetBusy.value) return
  if (target.path === sh.rootPath) {
    cancelRetarget()
    return
  }
  retargetBusy.value = true
  try {
    const res = await api.patch<{ share: ShareItem }>(
      `/api/share/${encodeURIComponent(sh.id)}`,
      { path: target.path },
    )
    pickingTarget.value = false
    pickedNode.value = null
    syncEditForm(res.share)
    emit('updated', res.share)
    toasts.success('分享目标已更新，原链接保持不变')
  } catch (err) {
    logError('share.retarget', err)
    toasts.error('更换分享目标失败', describeError(err))
  } finally {
    retargetBusy.value = false
  }
}

async function copyShareUrl(): Promise<void> {
  if (!shareUrl.value) return
  await copyWithToast(shareUrl.value, '分享链接已复制', toasts)
}

function openPublicPage(): void {
  if (!shareUrl.value) return
  window.open(shareUrl.value, '_blank', 'noopener')
}

async function saveShareSettings(): Promise<void> {
  const sh = props.share
  if (!sh || modalBusy.value) return
  if (
    editAccessMode.value === 'password' &&
    sh.accessMode !== 'password' &&
    editPassword.value.length < 4
  ) {
    toasts.error('切换为密码访问时至少需填写 4 位新密码')
    return
  }
  if (editPassword.value && editPassword.value.length < 4) {
    toasts.error('新密码至少需要 4 位字符')
    return
  }

  const body: Record<string, unknown> = {
    accessMode: editAccessMode.value,
    customMarkdown: editMarkdown.value.trim(),
    maxViews:
      editViewsMode.value === 'limited' ? Math.max(1, Math.floor(editMaxViews.value || 1)) : 0,
    maxDeliveries:
      editDownloadsMode.value === 'limited'
        ? Math.max(1, Math.floor(editMaxDownloads.value || 1))
        : 0,
  }
  if (editPassword.value) {
    body.password = editPassword.value
  }
  if (editExpiry.value === 'never') {
    body.expiresAt = 0
  } else if (editExpiry.value !== 'keep') {
    const sec = Number.parseInt(editExpiry.value, 10)
    if (Number.isFinite(sec) && sec > 0) {
      body.expiresAt = Math.floor(Date.now() / 1000) + sec
    }
  }

  saveBusy.value = true
  try {
    const res = await api.patch<{ share: ShareItem }>(
      `/api/share/${encodeURIComponent(sh.id)}`,
      body,
    )
    syncEditForm(res.share)
    emit('updated', res.share)
    toasts.success('分享设置已保存')
  } catch (err) {
    logError('share.update', err)
    toasts.error('保存设置失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

async function toggleShareStatus(): Promise<void> {
  const sh = props.share
  if (!sh || modalBusy.value) return
  const nextDisabled = !sh.disabled
  toggleBusy.value = true
  try {
    const res = await api.patch<{ share: ShareItem }>(
      `/api/share/${encodeURIComponent(sh.id)}`,
      { disabled: nextDisabled },
    )
    emit('updated', res.share)
    toasts.success(nextDisabled ? '分享已停用' : '分享已启用')
  } catch (err) {
    logError('share.status', err)
    toasts.error('更新状态失败', describeError(err))
  } finally {
    toggleBusy.value = false
  }
}

async function createPickupForShare(): Promise<void> {
  const sh = props.share
  if (!sh || pickupBusy.value) return
  const payload: { maxUses: number | null; ttlSec?: number | null } = {
    maxUses:
      pickupUsesMode.value === 'limited' ? Math.max(1, Math.floor(pickupMaxUses.value || 1)) : null,
  }
  if (pickupTtl.value !== 'default') {
    const sec = Number.parseInt(pickupTtl.value, 10)
    if (Number.isFinite(sec) && sec > 0) payload.ttlSec = sec
  }
  pickupBusy.value = true
  try {
    const res = await api.post<{ pickup: PickupCodeInfo }>(
      `/api/share/${encodeURIComponent(sh.id)}/pickup`,
      payload,
    )
    pickups.value = [res.pickup, ...pickups.value]
    toasts.success(`已生成取件码：${res.pickup.code}`)
  } catch (err) {
    logError('share.pickup.create', err)
    toasts.error('生成取件码失败', describeError(err))
  } finally {
    pickupBusy.value = false
  }
}

const delPickupOpen = ref(false)
const delPickupCode = ref('')
const delPickupBusy = ref(false)

function openDeletePickupConfirm(code: string): void {
  delPickupCode.value = code
  delPickupOpen.value = true
}

async function doDeletePickupCode(): Promise<void> {
  const code = delPickupCode.value
  if (!code || delPickupBusy.value) return
  delPickupBusy.value = true
  try {
    await api.del(`/api/pickup/${encodeURIComponent(code)}`)
    pickups.value = pickups.value.filter((p) => p.code !== code)
    delPickupOpen.value = false
    toasts.success('取件码已删除')
  } catch (err) {
    logError('share.pickup.delete', err)
    toasts.error('删除取件码失败', describeError(err))
  } finally {
    delPickupBusy.value = false
  }
}

async function copyPickup(code: string): Promise<void> {
  await copyWithToast(code, '取件码已复制', toasts)
}

onBeforeUnmount(() => {
  detailGate.next()
})

function requestDeleteCurrent(): void {
  if (modalBusy.value || !props.share) return
  emit('requestDelete', props.share)
}

function actionLabel(action: string): string {
  if (action === 'download') return '下载'
  if (action === 'preview') return '预览'
  return '访问'
}

const modalBusy = computed(() => saveBusy.value || toggleBusy.value || retargetBusy.value)
</script>

<template>
  <AppModal
    :open="open"
    :title="pickingTarget ? '更换分享目标' : share?.name || '管理分享'"
    width="md"
    :busy="modalBusy"
    @close="emit('close')"
  >
    <template #actions>
      <span v-if="share && !pickingTarget" class="badge" :class="statusBadge.cls">
        {{ statusBadge.label }}
      </span>
    </template>

    <div v-if="share && pickingTarget" class="stack">
      <div class="sdm-retarget-banner">
        <AppIcon name="info" :size="14" class="sdm-retarget-banner__icon" />
        <div class="sdm-retarget-banner__text">
          <span>当前绑定：</span>
          <code class="mono truncate">{{ share.rootPath }}</code>
          <span class="faint">（更换后原分享链接保持不变）</span>
        </div>
      </div>

      <NodeBrowserPanel
        ref="browserRef"
        v-model:selected-node="pickedNode"
        :active="open && pickingTarget"
        @confirm="confirmRetarget"
      />
    </div>

    <div v-else-if="share" class="sdm">
      <!-- 顶部概览：路径、快捷动作、分享链接、核心计数 -->
      <section class="sdm-hero">
        <div class="sdm-hero__top">
          <div class="sdm-hero__id">
            <span class="sdm-hero__icon" aria-hidden="true">
              <FileKindIcon
                :name="share.name"
                :is-folder="share.kind === 'folder'"
                :size="20"
              />
            </span>
            <code class="mono truncate sdm-hero__path" :title="share.rootPath">
              {{ share.rootPath }}
            </code>
          </div>
          <div class="sdm-hero__quick">
            <button
              type="button"
              class="sdm-act-btn"
              title="更换分享的文件或文件夹（不改变链接）"
              :disabled="modalBusy"
              @click="startRetarget"
            >
              <AppIcon name="folder" :size="14" />
              <span>更换目标</span>
            </button>
            <button type="button" class="sdm-act-btn" @click="openPublicPage">
              <AppIcon name="external" :size="14" />
              <span>打开</span>
            </button>
            <button
              type="button"
              class="sdm-act-btn"
              :disabled="modalBusy"
              @click="toggleShareStatus"
            >
              <AppIcon :name="share.disabled ? 'play' : 'pause'" :size="14" />
              <span>{{ share.disabled ? '启用' : '停用' }}</span>
            </button>
            <button
              type="button"
              class="sdm-act-btn sdm-act-btn--danger"
              :disabled="modalBusy"
              @click="requestDeleteCurrent"
            >
              <AppIcon name="trash" :size="14" />
              <span>删除</span>
            </button>
          </div>
        </div>

        <div class="sdm-url">
          <input :value="shareUrl" type="text" class="input mono sdm-url__input" readonly />
          <AppButton variant="primary" size="sm" class="sdm-url__copy" icon="copy" @click="copyShareUrl">
            复制链接
          </AppButton>
        </div>

        <div class="sdm-stats">
          <div class="sdm-stat">
            <span class="sdm-stat__label">浏览</span>
            <span class="sdm-stat__val">
              {{ share.views }} / {{ share.maxViews <= 0 ? '不限' : share.maxViews }}
            </span>
          </div>
          <div class="sdm-stat">
            <span class="sdm-stat__label">下载</span>
            <span class="sdm-stat__val">
              {{ share.deliveries }} / {{ share.maxDeliveries <= 0 ? '不限' : share.maxDeliveries }}
            </span>
          </div>
          <div class="sdm-stat">
            <span class="sdm-stat__label">有效期</span>
            <span class="sdm-stat__val">
              {{ share.expiresAt <= 0 ? '永久' : formatTime(share.expiresAt) }}
            </span>
          </div>
          <div class="sdm-stat">
            <span class="sdm-stat__label">创建于</span>
            <span class="sdm-stat__val">{{ formatTime(share.createdAt) }}</span>
          </div>
        </div>
      </section>

      <!-- 弹层内分段标签 -->
      <div class="sdm-tabs" role="tablist" aria-label="分享详情分区">
        <button
          type="button"
          role="tab"
          class="sdm-tab"
          :class="{ 'sdm-tab--active': activeTab === 'settings' }"
          :aria-selected="activeTab === 'settings'"
          @click="activeTab = 'settings'"
        >
          访问设置
        </button>
        <button
          v-if="canPickup"
          type="button"
          role="tab"
          class="sdm-tab"
          :class="{ 'sdm-tab--active': activeTab === 'pickups' }"
          :aria-selected="activeTab === 'pickups'"
          @click="activeTab = 'pickups'"
        >
          <span>取件码</span>
          <span v-if="pickups.length > 0" class="sdm-tab__count">{{ pickups.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="sdm-tab"
          :class="{ 'sdm-tab--active': activeTab === 'accesses' }"
          :aria-selected="activeTab === 'accesses'"
          @click="activeTab = 'accesses'"
        >
          <span>访问记录</span>
          <span v-if="accesses.length > 0" class="sdm-tab__count">{{ accesses.length }}</span>
        </button>
      </div>

      <!-- Tab 1：访问设置 -->
      <form
        v-show="activeTab === 'settings'"
        id="share-detail-settings-form"
        class="sdm-pane stack"
        @submit.prevent="saveShareSettings"
      >
        <div class="sdm-card">
          <div class="sdm-grid">
            <FormField label="访问方式" class="sdm-field">
              <AppSelect
                v-model="editAccessMode"
                :options="accessOptions"
                :disabled="saveBusy"
              />
            </FormField>

            <FormField label="更新有效期" class="sdm-field">
              <AppSelect
                v-model="editExpiry"
                :options="expiryUpdateOptions"
                :disabled="saveBusy"
              />
            </FormField>
          </div>

          <FormField
            v-if="editAccessMode === 'password'"
            :label="share.accessMode === 'password' ? '重设访问密码' : '访问密码'"
            :required="share.accessMode !== 'password'"
            class="sdm-field"
          >
            <div class="input-reveal">
              <input
                v-model="editPassword"
                :type="showEditPassword ? 'text' : 'password'"
                class="input sdm-input"
                :placeholder="
                  share.accessMode === 'password' ? '留空表示保持原密码不变' : '至少 4 位字符'
                "
                :disabled="saveBusy"
              />
              <button
                type="button"
                class="input-reveal__btn"
                :aria-label="showEditPassword ? '隐藏密码' : '显示密码'"
                @click="showEditPassword = !showEditPassword"
              >
                <AppIcon :name="showEditPassword ? 'ri-eye-off-line' : 'eye'" :size="16" />
              </button>
            </div>
          </FormField>

          <div class="sdm-grid">
            <FormField label="查看次数上限" class="sdm-field">
              <div class="sdm-limit">
                <AppSelect
                  v-model="editViewsMode"
                  :options="limitOptions"
                  :disabled="saveBusy"
                />
                <NumberStepperInput
                  v-if="editViewsMode === 'limited'"
                  v-model="editMaxViews"
                  :min="1"
                  :disabled="saveBusy"
                />
              </div>
            </FormField>

            <FormField label="下载次数上限" class="sdm-field">
              <div class="sdm-limit">
                <AppSelect
                  v-model="editDownloadsMode"
                  :options="limitOptions"
                  :disabled="saveBusy"
                />
                <NumberStepperInput
                  v-if="editDownloadsMode === 'limited'"
                  v-model="editMaxDownloads"
                  :min="1"
                  :disabled="saveBusy"
                />
              </div>
            </FormField>
          </div>

          <FormField label="分享说明（支持 Markdown）" class="sdm-field">
            <textarea
              v-model="editMarkdown"
              class="textarea sdm-textarea"
              rows="3"
              placeholder="输入分享说明"
              :disabled="saveBusy"
            />
          </FormField>
        </div>
      </form>

      <!-- Tab 2：取件码 -->
      <div v-if="canPickup" v-show="activeTab === 'pickups'" class="sdm-pane stack">
        <div class="sdm-pickup-gen">
          <div class="sdm-pickup-gen__head">
            <span class="sdm-pickup-gen__title">新建取件码</span>
          </div>
          <div class="sdm-grid">
            <FormField label="可用次数" class="sdm-field">
              <div class="sdm-limit">
                <AppSelect
                  v-model="pickupUsesMode"
                  :options="limitOptions"
                  :disabled="pickupBusy"
                />
                <NumberStepperInput
                  v-if="pickupUsesMode === 'limited'"
                  v-model="pickupMaxUses"
                  :min="1"
                  :disabled="pickupBusy"
                />
              </div>
            </FormField>

            <FormField label="有效期" class="sdm-field">
              <AppSelect
                v-model="pickupTtl"
                :options="pickupTtlOptions"
                :disabled="pickupBusy"
              />
            </FormField>
          </div>

          <div class="row row--end">
            <AppButton
              size="sm"
              variant="primary"
              icon="key"
              :loading="pickupBusy"
              @click="createPickupForShare"
            >
              生成取件码
            </AppButton>
          </div>
        </div>

        <div v-if="pickupsLoading" class="sdm-loading">
          <span class="spinner" />
          <span class="faint">正在加载取件码…</span>
        </div>
        <p v-else-if="pickups.length === 0" class="faint sdm-empty">
          该分享暂未生成取件码
        </p>
        <div v-else class="sdm-sublist">
          <div v-for="pc in pickups" :key="pc.code" class="sdm-sublist__row">
            <code class="mono sdm-code">{{ pc.code }}</code>
            <span class="faint sdm-sublist__meta">
              已用 {{ pc.usedCount }} / {{ pc.maxUses <= 0 ? '不限' : pc.maxUses }} ·
              {{ pc.expiresAt <= 0 ? '永久' : formatTime(pc.expiresAt) }}
            </span>
            <div class="sdm-sublist__actions">
              <button
                type="button"
                class="sdm-act-btn"
                title="复制取件码"
                @click="copyPickup(pc.code)"
              >
                <AppIcon name="copy" :size="14" />
                <span>复制</span>
              </button>
              <button
                type="button"
                class="sdm-act-btn sdm-act-btn--danger"
                title="删除取件码"
                aria-label="删除取件码"
                @click="openDeletePickupConfirm(pc.code)"
              >
                <AppIcon name="trash" :size="14" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- Tab 3：访问记录 -->
      <div v-show="activeTab === 'accesses'" class="sdm-pane stack">
        <div v-if="accessesLoading" class="sdm-loading">
          <span class="spinner" />
          <span class="faint">正在加载记录…</span>
        </div>
        <p v-else-if="accesses.length === 0" class="faint sdm-empty">
          暂无访问记录
        </p>
        <div v-else class="sdm-sublist">
          <div v-for="log in accesses" :key="log.id" class="sdm-sublist__row">
            <span class="sdm-action-tag">{{ actionLabel(log.action) }}</span>
            <span class="truncate sdm-sublist__meta">
              {{ log.actorId || log.actorType }} · {{ log.ip }}
              <template v-if="log.targetPath"> · {{ log.targetPath }}</template>
              <template v-if="log.bytes > 0"> · {{ formatBytes(log.bytes) }}</template>
            </span>
            <span class="faint sdm-sublist__time" :title="formatTime(log.createdAt)">
              {{ formatRelative(log.createdAt) }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <template v-if="pickingTarget || activeTab === 'settings'" #footer>
      <template v-if="pickingTarget">
        <span class="faint sdm-picker-hint">
          {{ pickedNode ? `已选：${pickedNode.name}` : '单击选择文件或文件夹，双击进入文件夹' }}
        </span>
        <AppButton :disabled="retargetBusy" @click="cancelRetarget">取消</AppButton>
        <AppButton
          variant="primary"
          :loading="retargetBusy"
          :disabled="!pickedNode || pickedNode.path === share?.rootPath"
          @click="confirmRetarget()"
        >
          确认更换
        </AppButton>
      </template>

      <div v-else class="sdm-foot">
        <AppButton :disabled="modalBusy" @click="emit('close')">取消</AppButton>
        <AppButton
          type="submit"
          form="share-detail-settings-form"
          variant="primary"
          :loading="saveBusy"
          :disabled="modalBusy"
        >
          保存设置
        </AppButton>
      </div>
    </template>
  </AppModal>

  <ConfirmDialog
    :open="delPickupOpen"
    title="删除取件码"
    :message="`确定删除取件码「${delPickupCode}」吗？`"
    detail="删除后该取件码将立即失效。"
    confirm-text="删除取件码"
    danger
    :busy="delPickupBusy"
    @close="delPickupOpen = false"
    @confirm="doDeletePickupCode"
  />
</template>

<style scoped>
.sdm {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.sdm-hero {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.sdm-hero__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: 12px 14px;
}

.sdm-hero__id {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  flex: 1 1 200px;
}

.sdm-hero__icon {
  width: 32px;
  height: 32px;
  border-radius: var(--r-sm);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.sdm-hero__path {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.sdm-hero__quick {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.sdm-act-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.sdm-act-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.sdm-act-btn--danger:hover:not(:disabled) {
  color: var(--c-danger);
  background: var(--c-danger-weak);
}

.sdm-act-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.sdm-url {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 0 14px 12px;
}

.sdm-url__input {
  flex: 1;
  min-width: 0;
  height: 34px;
  min-height: 34px;
  font-size: var(--fs-xs);
  background: var(--c-surface);
}

.sdm-url__input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.sdm-url__copy {
  flex: none;
  height: 34px;
}

.sdm-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  border-top: 1px solid var(--c-border-line);
}

.sdm-stat {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: 10px 12px;
}

.sdm-stat + .sdm-stat {
  border-left: 1px solid var(--c-border-line);
}

@media (max-width: 540px) {
  .sdm-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .sdm-stat:nth-child(odd) {
    border-left: 0;
  }

  .sdm-stat:nth-child(n + 3) {
    border-top: 1px solid var(--c-border-line);
  }
}

.sdm-stat__label {
  font-size: 11px;
  color: var(--c-text-faint);
}

.sdm-stat__val {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 弹层内分段标签 */
.sdm-tabs {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  padding: 3px;
  border-radius: var(--r-md);
  background: var(--c-surface-sunken);
  border: 1px solid var(--c-border-line);
}

.sdm-tab {
  flex: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 30px;
  padding: 0 var(--sp-3);
  border: 0;
  border-radius: calc(var(--r-md) - 3px);
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 550;
  cursor: pointer;
  transition: background-color 0.14s ease, color 0.14s ease, box-shadow 0.14s ease;
}

.sdm-tab:hover:not(.sdm-tab--active) {
  color: var(--c-text);
}

.sdm-tab--active {
  background: var(--c-surface);
  color: var(--c-text);
  box-shadow: var(--shadow-sm);
}

.sdm-tab__count {
  min-width: 18px;
  height: 16px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: 11px;
  font-weight: 600;
  line-height: 16px;
  font-variant-numeric: tabular-nums;
}

.sdm-pane {
  min-height: 180px;
}

.sdm-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.sdm-input {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.sdm-textarea {
  background: var(--c-surface);
}

.sdm-input:focus,
.sdm-textarea:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.sdm-field :deep(.custom-select),
.sdm-field :deep(.stepper-input) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.sdm-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

@media (max-width: 540px) {
  .sdm-grid {
    grid-template-columns: 1fr;
  }
}

.sdm-limit {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.sdm-pickup-gen {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.sdm-pickup-gen__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.sdm-pickup-gen__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.sdm-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) 0;
  font-size: var(--fs-sm);
}

.sdm-empty {
  padding: var(--sp-6) 0;
  text-align: center;
  font-size: var(--fs-sm);
}

.sdm-sublist {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  overflow: hidden;
  background: var(--c-surface-2);
}

.sdm-sublist__row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 10px 14px;
  border-bottom: 1px solid var(--c-border-line);
  font-size: var(--fs-sm);
  transition: background-color 0.12s ease;
}

.sdm-sublist__row:hover {
  background: color-mix(in srgb, var(--c-hover) 65%, transparent);
}

.sdm-sublist__row:last-child {
  border-bottom: 0;
}

.sdm-action-tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: 11px;
  font-weight: 500;
  white-space: nowrap;
  flex: none;
}

.sdm-code {
  font-size: var(--fs-sm);
  font-weight: 700;
  letter-spacing: 0.1em;
  color: var(--c-accent);
  flex: none;
}

.sdm-sublist__meta {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-muted);
}

.sdm-sublist__time {
  flex: none;
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.sdm-sublist__actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.sdm-picker-hint {
  margin-right: auto;
  font-size: var(--fs-xs);
}

.sdm-retarget-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.sdm-retarget-banner__icon {
  flex: none;
  color: var(--c-accent);
}

.sdm-retarget-banner__text {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}

.sdm-retarget-banner__text code {
  color: var(--c-text);
}

.sdm-foot {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--sp-2);
}
</style>
