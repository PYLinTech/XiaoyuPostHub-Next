<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { APIKeyRecord, CreateAPIKeyRequest, CreateAPIKeyResult } from '@/api/types'
import ApiKeyScopePicker from '@/components/ApiKeyScopePicker.vue'
import FolderPicker from '@/components/FolderPicker.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import FormField from '@/components/ui/FormField.vue'
import { copyWithToast, describeError, logError } from '@/lib/async'
import { useToasts } from '@/stores/toast'

const ttlOptions: SelectOption[] = [
  { value: 'never', label: '永不过期' },
  { value: '86400', label: '1 天' },
  { value: '604800', label: '7 天' },
  { value: '2592000', label: '30 天' },
  { value: '7776000', label: '90 天' },
  { value: '31536000', label: '1 年' },
]

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
  created: [record: APIKeyRecord]
}>()

const toasts = useToasts()

const name = ref('')
const workspace = ref('/')
const pickerOpen = ref(false)
const ttlPreset = ref('never')
const selectedScopes = ref<string[]>([])
const submitting = ref(false)

const createdSecret = ref('')
const createdRecord = ref<APIKeyRecord | null>(null)

const curlExample = computed(() => {
  const key = createdSecret.value || 'xphk_...'
  const origin = window.location.origin
  return `curl -H "Authorization: Bearer ${key}" "${origin}/api/fs/list?path=/"`
})

function resetForm(): void {
  name.value = ''
  workspace.value = '/'
  pickerOpen.value = false
  ttlPreset.value = 'never'
  selectedScopes.value = []
  submitting.value = false
  createdSecret.value = ''
  createdRecord.value = null
}

watch(
  () => props.open,
  (open) => {
    if (open) resetForm()
  },
  { immediate: true },
)

async function submitCreate(): Promise<void> {
  if (submitting.value) return
  const cleanName = name.value.trim()
  if (!cleanName) {
    toasts.error('请输入密钥名称')
    return
  }

  let ttlSec: number | null = null
  if (ttlPreset.value !== 'never') {
    const parsed = Number.parseInt(ttlPreset.value, 10)
    ttlSec = Number.isFinite(parsed) && parsed > 0 ? parsed : null
  }

  const payload: CreateAPIKeyRequest = {
    name: cleanName,
    workspace: workspace.value.trim() || '/',
    scopes: [...selectedScopes.value],
    ttlSec,
  }

  submitting.value = true
  try {
    const res = await api.post<CreateAPIKeyResult>('/api/api-keys', payload)
    createdSecret.value = res.key
    createdRecord.value = res.record
    emit('created', res.record)
    toasts.success('API 密钥已创建')
  } catch (err) {
    logError('apikey.create', err)
    toasts.error('创建 API 密钥失败', describeError(err))
  } finally {
    submitting.value = false
  }
}

async function copySecret(): Promise<void> {
  if (!createdSecret.value) return
  await copyWithToast(createdSecret.value, '完整密钥已复制', toasts)
}

async function copyCurl(): Promise<void> {
  await copyWithToast(curlExample.value, 'cURL 命令已复制', toasts, '复制失败')
}

const modalTitle = computed(() =>
  createdSecret.value ? '请立即保存 API 密钥' : '新建 API 密钥',
)
</script>

<template>
  <AppModal
    :open="open"
    :title="modalTitle"
    width="md"
    :busy="submitting"
    @close="emit('close')"
  >
    <!-- 阶段 1：创建表单 -->
    <form
      v-if="!createdSecret"
      id="apikey-create-form"
      class="stack"
      @submit.prevent="submitCreate"
    >
      <div class="akc-card">
        <div class="akc-grid">
          <FormField label="密钥名称" required>
            <input
              v-model="name"
              type="text"
              class="input akc-input"
              placeholder="输入密钥名称"
              :disabled="submitting"
            />
          </FormField>

          <FormField label="有效期" class="akc-select">
            <AppSelect v-model="ttlPreset" :options="ttlOptions" :disabled="submitting" />
          </FormField>
        </div>

        <FormField label="限定目录工作区">
          <div class="akc-ws-row">
            <input
              v-model="workspace"
              type="text"
              class="input mono akc-input"
              placeholder="输入目录路径"
              :disabled="submitting"
            />
            <AppButton
              class="akc-picker-btn"
              :icon="pickerOpen ? 'chevronDown' : 'folder'"
              :disabled="submitting"
              @click="pickerOpen = !pickerOpen"
            >
              {{ pickerOpen ? '收起目录' : '选择目录' }}
            </AppButton>
          </div>
          <div v-if="pickerOpen" class="akc-picker-box">
            <FolderPicker v-model="workspace" />
          </div>
        </FormField>
      </div>

      <ApiKeyScopePicker v-model="selectedScopes" :disabled="submitting" />
    </form>

    <!-- 阶段 2：一次性展示完整密钥 -->
    <div v-else class="stack">
      <div class="akc-warn">
        <AppIcon name="warning" :size="18" class="akc-warn__icon" />
        <div class="akc-warn__text">
          <strong>完整密钥仅展示一次</strong>
          <span>关闭后系统不再保留明文，仅保留前缀。</span>
        </div>
      </div>

      <FormField :label="`密钥（${createdRecord?.name || ''}）`">
        <div class="akc-copy-row">
          <input :value="createdSecret" type="text" class="input mono akc-input" readonly />
          <AppButton variant="primary" icon="copy" @click="copySecret">复制密钥</AppButton>
        </div>
      </FormField>

      <div class="akc-curl">
        <div class="akc-curl__head">
          <span>快速测试（cURL）</span>
          <AppButton size="sm" variant="ghost" icon="copy" @click="copyCurl">复制命令</AppButton>
        </div>
        <pre class="akc-curl__pre mono">{{ curlExample }}</pre>
      </div>
    </div>

    <template #footer>
      <template v-if="!createdSecret">
        <AppButton :disabled="submitting" @click="emit('close')">取消</AppButton>
        <AppButton
          type="submit"
          form="apikey-create-form"
          variant="primary"
          :loading="submitting"
        >
          生成密钥
        </AppButton>
      </template>
      <template v-else>
        <AppButton variant="primary" @click="emit('close')">确认已保存</AppButton>
      </template>
    </template>
  </AppModal>
</template>

<style scoped>
.akc-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.akc-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

@media (max-width: 540px) {
  .akc-grid {
    grid-template-columns: 1fr;
  }
}

.akc-input {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.akc-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.akc-select :deep(.custom-select) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.akc-ws-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.akc-ws-row .input {
  flex: 1;
  min-width: 0;
}

.akc-picker-btn {
  flex: none;
  height: 36px;
}

.akc-picker-box {
  margin-top: var(--sp-2);
  padding: var(--sp-2);
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.akc-warn {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border-radius: var(--r-md);
  background: var(--c-warn-weak);
  color: var(--c-warn);
}

.akc-warn__icon {
  flex: none;
  margin-top: 2px;
}

.akc-warn__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: var(--fs-xs);
}

.akc-warn__text strong {
  font-size: var(--fs-sm);
}

.akc-copy-row {
  display: flex;
  gap: var(--sp-2);
}

.akc-copy-row .input {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-xs);
}

.akc-curl {
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.akc-curl__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 6px var(--sp-3);
  border-bottom: 1px solid var(--c-border-line);
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.akc-curl__pre {
  margin: 0;
  padding: var(--sp-3);
  font-size: var(--fs-xs);
  color: var(--c-text);
  overflow-x: auto;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
