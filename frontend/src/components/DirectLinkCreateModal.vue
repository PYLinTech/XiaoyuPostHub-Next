<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { CreateDirectLinkRequest, DirectLinkItem, UserNode } from '@/api/types'
import NodeBrowserPanel from '@/components/NodeBrowserPanel.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import SizeUnitInput from '@/components/ui/SizeUnitInput.vue'
import { copyWithToast, describeError, logError } from '@/lib/async'
import {
  buildDirectLinkSnippet,
  DIRECT_IP_LIMIT_UNITS,
  directUrlFor,
  encodeDirectIpLimitBytes,
  type DirectIpLimitUnit,
  type DirectLinkSnippetKind,
} from '@/lib/directLink'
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
  created: [link: DirectLinkItem]
}>()

const toasts = useToasts()

const pickingNode = ref(false)
const selectedNode = ref<UserNode | null>(null)

function startPicking(): void {
  if (submitting.value) return
  pickingNode.value = true
}

function onPickerConfirm(node: UserNode): void {
  if (node.nodeType === 0) {
    selectedNode.value = node
    pickingNode.value = false
  }
}

// ---------------------------------------------------------------- 直链配置与创建结果

const expiryPreset = ref('never')
const downloadsMode = ref<'unlimited' | 'limited'>('unlimited')
const maxDownloads = ref(20)
const ipDailyUnit = ref<DirectIpLimitUnit>('unlimited')
const ipDailyAmount = ref('')
const submitting = ref(false)

const createdLink = ref<DirectLinkItem | null>(null)

const expiryOptions: SelectOption[] = [
  { value: 'never', label: '永不过期' },
  { value: '3600', label: '1 小时' },
  { value: '86400', label: '24 小时' },
  { value: '604800', label: '7 天' },
  { value: '2592000', label: '30 天' },
]

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制次数' },
]

const directUrl = computed(() =>
  createdLink.value ? directUrlFor(createdLink.value.id) : '',
)

function resetState(): void {
  expiryPreset.value = 'never'
  downloadsMode.value = 'unlimited'
  maxDownloads.value = 20
  ipDailyUnit.value = 'unlimited'
  ipDailyAmount.value = ''
  submitting.value = false
  createdLink.value = null
  if (props.initialNode && props.initialNode.nodeType === 0) {
    selectedNode.value = props.initialNode
    pickingNode.value = false
  } else {
    selectedNode.value = null
    pickingNode.value = true
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      resetState()
    }
  },
  { immediate: true },
)

async function submitDirectLink(): Promise<void> {
  if (submitting.value) return
  const target = selectedNode.value
  if (!target || target.nodeType !== 0) {
    toasts.error('请选择一个文件生成直链')
    return
  }

  let expiresAt = 0
  if (expiryPreset.value !== 'never') {
    const parsed = Number.parseInt(expiryPreset.value, 10)
    if (Number.isFinite(parsed) && parsed > 0) {
      expiresAt = Math.floor(Date.now() / 1000) + parsed
    }
  }

  const ipLimit = encodeDirectIpLimitBytes(ipDailyUnit.value, ipDailyAmount.value)
  if (!ipLimit.ok) {
    toasts.error(ipLimit.error)
    return
  }

  const payload: CreateDirectLinkRequest = {
    path: target.path,
    maxHits:
      downloadsMode.value === 'limited' ? Math.max(1, Math.floor(maxDownloads.value || 1)) : 0,
    maxBytesPerIpDaily: ipLimit.bytes,
    expiresAt,
  }

  submitting.value = true
  try {
    const res = await api.post<{ link: DirectLinkItem }>('/api/direct-link', payload)
    createdLink.value = res.link
    emit('created', res.link)
    toasts.success('直链已生成')
  } catch (err) {
    logError('direct-link.create', err)
    toasts.error('生成直链失败', describeError(err))
  } finally {
    submitting.value = false
  }
}

async function copyDirectUrl(): Promise<void> {
  if (!directUrl.value) return
  await copyWithToast(directUrl.value, '直链地址已复制', toasts)
}

async function copySnippet(kind: DirectLinkSnippetKind): Promise<void> {
  const dl = createdLink.value
  const url = directUrl.value
  if (!dl || !url) return
  const text = buildDirectLinkSnippet(kind, url, dl.sourceName, dl.mimeType)
  await copyWithToast(text, `已复制 ${kind.toUpperCase()} 代码`, toasts)
}

function openDirectPage(): void {
  if (!directUrl.value) return
  window.open(directUrl.value, '_blank', 'noopener')
}

const modalTitle = computed(() => {
  if (createdLink.value) return '直链生成成功'
  if (pickingNode.value) return '选择要生成直链的文件'
  return '创建直链'
})
</script>

<template>
  <AppModal
    :open="open"
    :title="modalTitle"
    :busy="submitting"
    @close="emit('close')"
  >
    <!-- 阶段 1：选择文件（仅允许文件，不可选文件夹） -->
    <template v-if="pickingNode && !createdLink">
      <NodeBrowserPanel
        v-model:selected-node="selectedNode"
        :active="open && pickingNode && !createdLink"
        files-only
        @confirm="onPickerConfirm"
      />
    </template>

    <!-- 阶段 2：配置直链参数 -->
    <template v-else-if="!createdLink">
      <form id="direct-link-create-form" class="stack" @submit.prevent="submitDirectLink">
        <div v-if="selectedNode" class="target-card">
          <span class="target-card__icon" aria-hidden="true">
            <FileKindIcon :name="selectedNode.name" :is-folder="false" :size="22" />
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
            更换文件
          </AppButton>
        </div>

        <div class="dlc-card">
          <div class="dl-grid">
            <FormField label="有效期" class="dlc-field">
              <AppSelect v-model="expiryPreset" :options="expiryOptions" :disabled="submitting" />
            </FormField>

            <FormField label="下载次数上限" class="dlc-field">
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

          <FormField
            label="单 IP 每日流量上限"
            hint="按访问者 IP 每日单独计算，与下载次数上限同时生效"
            class="dlc-field"
          >
            <SizeUnitInput
              v-model:amount="ipDailyAmount"
              v-model:unit="ipDailyUnit"
              :options="DIRECT_IP_LIMIT_UNITS"
              placeholder="输入每日流量上限"
              :disabled="submitting"
            />
          </FormField>
        </div>

        <p class="dlc-note">
          <AppIcon name="info" :size="14" class="dlc-note__icon" />
          <span>公网可经 <code>/d/token</code> 直接获取原文件，支持 HTTP Range 分段下载。</span>
        </p>
      </form>
    </template>

    <!-- 阶段 3：创建结果 -->
    <template v-else>
      <div class="stack">
        <div class="result-banner">
          <span class="result-banner__badge" aria-hidden="true">
            <AppIcon name="check" :size="18" />
          </span>
          <div class="result-banner__text">
            <div class="result-banner__title truncate">已为「{{ createdLink.sourceName }}」生成直链</div>
            <div class="result-banner__sub">直链已生效，支持 HTTP Range 分段下载</div>
          </div>
        </div>

        <div class="dlc-card">
          <FormField label="直链地址" class="dlc-field">
            <div class="copy-row">
              <input :value="directUrl" type="text" class="input mono dl-input" readonly />
              <AppButton variant="primary" class="dlc-copy-btn" icon="copy" @click="copyDirectUrl">
                复制直链
              </AppButton>
              <AppButton
                icon="external"
                class="dlc-open-btn"
                title="打开直链"
                aria-label="打开直链"
                @click="openDirectPage"
              />
            </div>
          </FormField>
        </div>

        <div class="snippet-box">
          <span class="snippet-box__label">快捷引用代码</span>
          <div class="snippet-box__btns">
            <button type="button" class="dlc-snip-btn" @click="copySnippet('markdown')">
              <AppIcon name="copy" :size="13" />
              <span>Markdown</span>
            </button>
            <button type="button" class="dlc-snip-btn" @click="copySnippet('html')">
              <AppIcon name="copy" :size="13" />
              <span>HTML</span>
            </button>
            <button type="button" class="dlc-snip-btn" @click="copySnippet('curl')">
              <AppIcon name="copy" :size="13" />
              <span>curl</span>
            </button>
          </div>
        </div>
      </div>
    </template>

    <template #footer>
      <template v-if="pickingNode && !createdLink">
        <span class="faint picker-hint">点击文件夹进入，点击文件选中</span>
        <AppButton @click="emit('close')">取消</AppButton>
        <AppButton
          variant="primary"
          :disabled="!selectedNode || selectedNode.nodeType !== 0"
          @click="pickingNode = false"
        >
          下一步
        </AppButton>
      </template>

      <template v-else-if="!createdLink">
        <AppButton :disabled="submitting" @click="emit('close')">取消</AppButton>
        <AppButton
          type="submit"
          form="direct-link-create-form"
          variant="primary"
          :loading="submitting"
        >
          生成直链
        </AppButton>
      </template>

      <template v-else>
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

.dlc-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.dlc-field :deep(.custom-select),
.dlc-field :deep(.stepper-input),
.dlc-field :deep(.unit-input) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.dl-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

@media (max-width: 560px) {
  .dl-grid {
    grid-template-columns: 1fr;
  }
}

.limit-pair {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.dlc-note {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--c-text-muted);
}

.dlc-note__icon {
  flex: none;
  margin-top: 2px;
  color: var(--c-text-faint);
}

.dl-input {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
  font-size: var(--fs-xs);
}

.dl-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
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
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.result-banner__sub {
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
}

.dlc-copy-btn,
.dlc-open-btn {
  flex: none;
  height: 36px;
}

.snippet-box {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: 10px 14px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.snippet-box__label {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.snippet-box__btns {
  display: flex;
  align-items: center;
  gap: 4px;
}

.dlc-snip-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 9px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 500;
  cursor: pointer;
  transition: background-color 0.12s ease, border-color 0.12s ease, color 0.12s ease;
}

.dlc-snip-btn:hover {
  background: var(--c-hover);
  border-color: var(--c-border-strong);
  color: var(--c-text);
}
</style>
