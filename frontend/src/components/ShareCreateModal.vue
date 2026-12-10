<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api/client'
import {
  Perm,
  type CreateShareRequest,
  type PickupCodeInfo,
  type ShareAccessMode,
  type ShareItem,
  type UserNode,
} from '@/api/types'
import NodeBrowserPanel from '@/components/NodeBrowserPanel.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import { copyWithToast, describeError, logError } from '@/lib/async'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const props = withDefaults(
  defineProps<{
    open: boolean
    initialNode?: UserNode | null
  }>(),
  { initialNode: null },
)

const emit = defineEmits<{
  close: []
  created: [share: ShareItem]
}>()

const session = useSession()
const toasts = useToasts()
const canPickup = computed(() => session.can(Perm.Pickup))

// ---------------------------------------------------------------- 文件/目录选择

const pickingNode = ref(false)
const selectedNode = ref<UserNode | null>(null)

function startPicking(): void {
  if (submitting.value) return
  pickingNode.value = true
}

function onPickerConfirm(node: UserNode): void {
  selectedNode.value = node
  pickingNode.value = false
}

// ---------------------------------------------------------------- 分享配置表单

const accessMode = ref<ShareAccessMode>('public')
const password = ref('')
const showPassword = ref(false)
const expiryPreset = ref('604800')
const customDays = ref(14)
const viewsMode = ref<'unlimited' | 'limited'>('unlimited')
const maxViews = ref(100)
const downloadsMode = ref<'unlimited' | 'limited'>('unlimited')
const maxDownloads = ref(20)
const markdownBody = ref('')
const submitting = ref(false)

const createdShare = ref<ShareItem | null>(null)
const pickupCode = ref<PickupCodeInfo | null>(null)
const pickupBusy = ref(false)

const accessOptions: SelectOption[] = [
  { value: 'public', label: '公开访问（知道链接即可访问）' },
  { value: 'password', label: '密码访问（需输入 4 位以上密码）' },
  { value: 'login', label: '仅登录用户可访问' },
  { value: 'restricted', label: '仅自己可见（私密）' },
]

const expiryOptions: SelectOption[] = [
  { value: 'never', label: '永不过期' },
  { value: '3600', label: '1 小时' },
  { value: '86400', label: '24 小时' },
  { value: '604800', label: '7 天' },
  { value: '2592000', label: '30 天' },
  { value: 'custom', label: '自定义天数' },
]

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制次数' },
]

const shareUrl = computed(() =>
  createdShare.value ? `${window.location.origin}/s/${createdShare.value.id}` : '',
)

function resetForm(node: UserNode | null): void {
  selectedNode.value = node
  pickingNode.value = !node
  accessMode.value = 'public'
  password.value = ''
  showPassword.value = false
  expiryPreset.value = '604800'
  customDays.value = 14
  viewsMode.value = 'unlimited'
  maxViews.value = 100
  downloadsMode.value = 'unlimited'
  maxDownloads.value = 20
  markdownBody.value = ''
  submitting.value = false
  createdShare.value = null
  pickupCode.value = null
  pickupBusy.value = false
}

watch(
  () => [props.open, props.initialNode] as const,
  ([open, node]) => {
    if (open) {
      resetForm(node ?? null)
    }
  },
  { immediate: true },
)

function resolveExpiresInSec(): number | null {
  if (expiryPreset.value === 'never') return null
  if (expiryPreset.value === 'custom') {
    const days = Math.max(1, Math.floor(Number(customDays.value) || 1))
    return days * 86400
  }
  const sec = Number.parseInt(expiryPreset.value, 10)
  return Number.isFinite(sec) && sec > 0 ? sec : null
}

async function submitShare(): Promise<void> {
  if (submitting.value) return
  if (!selectedNode.value) {
    toasts.error('请选择要分享的文件或文件夹')
    return
  }
  if (accessMode.value === 'password' && password.value.length < 4) {
    toasts.error('密码分享至少需要 4 位密码')
    return
  }
  const mv = viewsMode.value === 'limited' ? Math.max(1, Math.floor(maxViews.value || 1)) : 0
  const md =
    downloadsMode.value === 'limited' ? Math.max(1, Math.floor(maxDownloads.value || 1)) : 0
  const expSec = resolveExpiresInSec()
  const expiresAt = expSec ? Math.floor(Date.now() / 1000) + expSec : 0

  submitting.value = true
  try {
    const payload: CreateShareRequest = {
      path: selectedNode.value.path,
      accessMode: accessMode.value,
      password: accessMode.value === 'password' ? password.value : undefined,
      customMarkdown: markdownBody.value.trim(),
      maxViews: mv,
      maxDeliveries: md,
      expiresAt,
    }
    const res = await api.post<{ share: ShareItem }>('/api/share', payload)
    createdShare.value = res.share
    toasts.success('分享已创建')
    emit('created', res.share)
  } catch (err) {
    logError('share.create', err)
    toasts.error('创建分享失败', describeError(err))
  } finally {
    submitting.value = false
  }
}

async function copyShareUrl(): Promise<void> {
  if (!shareUrl.value) return
  await copyWithToast(shareUrl.value, '分享链接已复制', toasts)
}

async function generatePickupCode(): Promise<void> {
  if (!createdShare.value || pickupBusy.value) return
  pickupBusy.value = true
  try {
    const res = await api.post<{ pickup: PickupCodeInfo }>(
      `/api/share/${encodeURIComponent(createdShare.value.id)}/pickup`,
      {},
    )
    pickupCode.value = res.pickup
    toasts.success(`已生成取件码：${res.pickup.code}`)
  } catch (err) {
    logError('share.pickup.create', err)
    toasts.error('生成取件码失败', describeError(err))
  } finally {
    pickupBusy.value = false
  }
}

async function copyPickup(): Promise<void> {
  if (!pickupCode.value) return
  await copyWithToast(pickupCode.value.code, '取件码已复制', toasts)
}

function openSharePage(): void {
  if (!shareUrl.value) return
  window.open(shareUrl.value, '_blank', 'noopener')
}

const modalTitle = computed(() => {
  if (createdShare.value) return '分享创建成功'
  if (pickingNode.value) return '选择要分享的文件或文件夹'
  return '创建分享'
})
</script>

<template>
  <AppModal
    :open="open"
    :title="modalTitle"
    :busy="submitting || pickupBusy"
    @close="emit('close')"
  >
    <!-- 阶段 1：选择文件/文件夹 -->
    <template v-if="pickingNode && !createdShare">
      <NodeBrowserPanel
        v-model:selected-node="selectedNode"
        :active="open && pickingNode && !createdShare"
        @confirm="onPickerConfirm"
      />
    </template>

    <!-- 阶段 2：配置分享参数 -->
    <template v-else-if="!createdShare">
      <form id="share-create-form" class="stack" @submit.prevent="submitShare">
        <div v-if="selectedNode" class="target-card">
          <span class="target-card__icon" aria-hidden="true">
            <FileKindIcon
              :name="selectedNode.name"
              :is-folder="selectedNode.nodeType === 1"
              :size="22"
            />
          </span>
          <div class="target-card__meta">
            <span class="truncate target-card__name">{{ selectedNode.name }}</span>
            <code class="truncate target-card__path mono">{{ selectedNode.path }}</code>
          </div>
          <AppButton
            v-if="!initialNode"
            size="sm"
            variant="ghost"
            :disabled="submitting"
            @click="startPicking"
          >
            更换项目
          </AppButton>
        </div>

        <div class="scm-card">
          <div class="share-grid">
            <FormField label="访问方式" class="scm-field">
              <AppSelect v-model="accessMode" :options="accessOptions" :disabled="submitting" />
            </FormField>

            <FormField label="有效期" class="scm-field">
              <AppSelect v-model="expiryPreset" :options="expiryOptions" :disabled="submitting" />
            </FormField>
          </div>

          <div
            v-if="accessMode === 'password' || expiryPreset === 'custom'"
            class="share-grid"
          >
            <FormField v-if="accessMode === 'password'" label="访问密码" required class="scm-field">
              <div class="input-reveal">
                <input
                  v-model="password"
                  :type="showPassword ? 'text' : 'password'"
                  class="input scm-input"
                  placeholder="至少 4 位字符"
                  :disabled="submitting"
                />
                <button
                  type="button"
                  class="input-reveal__btn"
                  :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                  @click="showPassword = !showPassword"
                >
                  <AppIcon :name="showPassword ? 'ri-eye-off-line' : 'eye'" :size="16" />
                </button>
              </div>
            </FormField>

            <FormField v-if="expiryPreset === 'custom'" label="自定义天数" class="scm-field">
              <NumberStepperInput v-model="customDays" :min="1" :disabled="submitting" />
            </FormField>
          </div>
        </div>

        <div class="scm-card">
          <div class="share-grid">
            <FormField label="查看次数上限" class="scm-field">
              <div class="limit-pair">
                <AppSelect v-model="viewsMode" :options="limitOptions" :disabled="submitting" />
                <NumberStepperInput
                  v-if="viewsMode === 'limited'"
                  v-model="maxViews"
                  :min="1"
                  :disabled="submitting"
                />
              </div>
            </FormField>

            <FormField label="下载次数上限" class="scm-field">
              <div class="limit-pair">
                <AppSelect v-model="downloadsMode" :options="limitOptions" :disabled="submitting" />
                <NumberStepperInput
                  v-if="downloadsMode === 'limited'"
                  v-model="maxDownloads"
                  :min="1"
                  :disabled="submitting"
                />
              </div>
            </FormField>
          </div>

          <FormField label="分享说明（支持 Markdown）" class="scm-field">
            <textarea
              v-model="markdownBody"
              class="textarea scm-textarea"
              rows="3"
              placeholder="输入分享说明"
              :disabled="submitting"
            />
          </FormField>
        </div>
      </form>
    </template>

    <!-- 阶段 3：创建成功结果 -->
    <template v-else>
      <div class="stack">
        <div class="result-banner">
          <span class="result-banner__badge" aria-hidden="true">
            <AppIcon name="check" :size="18" />
          </span>
          <div class="result-banner__text">
            <p class="result-banner__title truncate">{{ createdShare.name }}</p>
            <p class="result-banner__sub">链接已生成，可随时在「我的分享」中管理</p>
          </div>
        </div>

        <div class="scm-card">
          <FormField label="分享链接" class="scm-field">
            <div class="copy-row">
              <input :value="shareUrl" type="text" class="input mono scm-input" readonly />
              <AppButton variant="primary" class="scm-copy-btn" icon="copy" @click="copyShareUrl">
                复制链接
              </AppButton>
            </div>
          </FormField>
        </div>

        <div v-if="canPickup" class="pickup-box">
          <div class="pickup-box__head">
            <span class="pickup-box__label">6 位取件码</span>
            <AppButton
              v-if="!pickupCode"
              size="sm"
              icon="key"
              :loading="pickupBusy"
              @click="generatePickupCode"
            >
              生成取件码
            </AppButton>
          </div>
          <div v-if="pickupCode" class="pickup-box__code-row">
            <code class="mono pickup-box__code">{{ pickupCode.code }}</code>
            <AppButton size="sm" variant="ghost" icon="copy" @click="copyPickup">
              复制取件码
            </AppButton>
          </div>
          <p v-else class="faint pickup-box__hint">
            生成 6 位取件码用于快速提取。
          </p>
        </div>
      </div>
    </template>

    <template #footer>
      <template v-if="pickingNode && !createdShare">
        <span class="faint picker-hint">
          {{ selectedNode ? `已选：${selectedNode.name}` : '单击选择项目，双击进入文件夹' }}
        </span>
        <AppButton @click="emit('close')">取消</AppButton>
        <AppButton
          variant="primary"
          :disabled="!selectedNode"
          @click="pickingNode = false"
        >
          下一步
        </AppButton>
      </template>

      <template v-else-if="!createdShare">
        <AppButton :disabled="submitting" @click="emit('close')">取消</AppButton>
        <AppButton type="submit" form="share-create-form" variant="primary" :loading="submitting">
          创建分享
        </AppButton>
      </template>

      <template v-else>
        <AppButton icon="external" @click="openSharePage">打开分享页</AppButton>
        <AppButton variant="primary" @click="emit('close')">完成创建</AppButton>
      </template>
    </template>
  </AppModal>
</template>

<style scoped>
.picker-hint {
  margin-right: auto;
  font-size: var(--fs-xs);
}

.target-card {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 12px 14px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.target-card__icon {
  width: 36px;
  height: 36px;
  border-radius: var(--r-sm);
  background: var(--c-surface);
  border: 1px solid var(--c-border-line);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.target-card__meta {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.target-card__name {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--c-text);
}

.target-card__path {
  font-size: 11px;
  color: var(--c-text-faint);
}

.scm-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.scm-input {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.scm-textarea {
  background: var(--c-surface);
}

.scm-input:focus,
.scm-textarea:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.scm-field :deep(.custom-select),
.scm-field :deep(.stepper-input) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.share-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

.limit-pair {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.result-banner {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 12px 14px;
  border: 1px solid color-mix(in srgb, var(--c-success) 28%, transparent);
  border-radius: var(--r-md);
  background: var(--c-success-weak);
}

.result-banner__badge {
  width: 34px;
  height: 34px;
  border-radius: var(--r-sm);
  background: color-mix(in srgb, var(--c-success) 16%, transparent);
  color: var(--c-success);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.result-banner__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.result-banner__title {
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.result-banner__sub {
  margin: 0;
  font-size: 11px;
  color: var(--c-text-muted);
}

.copy-row {
  display: flex;
  gap: var(--sp-2);
}

.copy-row .input {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-xs);
}

.scm-copy-btn {
  flex: none;
  height: 36px;
}

.pickup-box {
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.pickup-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.pickup-box__label {
  font-size: var(--fs-sm);
  font-weight: 600;
}

.pickup-box__code-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: 8px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.pickup-box__code {
  font-size: var(--fs-xl);
  font-weight: 700;
  letter-spacing: 0.14em;
  color: var(--c-accent);
}

.pickup-box__hint {
  margin: 0;
  font-size: var(--fs-xs);
}

@media (max-width: 560px) {
  .share-grid {
    grid-template-columns: 1fr;
  }
}
</style>
