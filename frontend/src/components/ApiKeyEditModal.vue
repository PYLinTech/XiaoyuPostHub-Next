<script setup lang="ts">
import { ref, watch } from 'vue'
import { api } from '@/api/client'
import type { APIKeyRecord, UpdateAPIKeyRequest } from '@/api/types'
import ApiKeyScopePicker from '@/components/ApiKeyScopePicker.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import FormField from '@/components/ui/FormField.vue'
import { parseApiKeyScopes } from '@/lib/apiScopes'
import { describeError, logError } from '@/lib/async'
import { useToasts } from '@/stores/toast'

const props = defineProps<{
  open: boolean
  record: APIKeyRecord | null
}>()

const emit = defineEmits<{
  close: []
  updated: [record: APIKeyRecord]
}>()

const toasts = useToasts()

const name = ref('')
const selectedScopes = ref<string[]>([])
const submitting = ref(false)

function syncFromRecord(record: APIKeyRecord | null): void {
  name.value = record?.name ?? ''
  selectedScopes.value = record ? parseApiKeyScopes(record.scopes) : []
  submitting.value = false
}

watch(
  () => [props.open, props.record] as const,
  ([open, record]) => {
    if (open && record) {
      syncFromRecord(record)
    }
  },
  { immediate: true },
)

async function submitEdit(): Promise<void> {
  if (submitting.value || !props.record) return
  const cleanName = name.value.trim()
  if (!cleanName) {
    toasts.error('请输入密钥名称')
    return
  }

  const payload: UpdateAPIKeyRequest = {
    name: cleanName,
    scopes: [...selectedScopes.value],
  }

  submitting.value = true
  try {
    const res = await api.patch<APIKeyRecord>(
      `/api/api-keys/${encodeURIComponent(props.record.id)}`,
      payload,
    )
    emit('updated', res)
    emit('close')
    toasts.success('API 密钥已更新')
  } catch (err) {
    logError('apikey.update', err)
    toasts.error('更新 API 密钥失败', describeError(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <AppModal
    :open="open"
    title="重命名与调整权限"
    width="md"
    :busy="submitting"
    @close="emit('close')"
  >
    <form
      v-if="record"
      id="apikey-edit-form"
      class="stack"
      @submit.prevent="submitEdit"
    >
      <div class="ake-meta">
        <div class="ake-meta__item">
          <span class="ake-meta__label">
            <AppIcon name="key" :size="12" />
            <span>密钥前缀</span>
          </span>
          <code class="mono ake-meta__val">{{ record.keyPrefix }}…</code>
        </div>
        <div class="ake-meta__item">
          <span class="ake-meta__label">
            <AppIcon name="folder" :size="12" />
            <span>限定工作区</span>
          </span>
          <code class="mono ake-meta__val truncate" :title="record.workspace">{{ record.workspace }}</code>
        </div>
      </div>

      <FormField label="密钥名称" required>
        <input
          v-model="name"
          type="text"
          class="input ake-input"
          placeholder="输入密钥名称"
          :disabled="submitting"
        />
      </FormField>

      <ApiKeyScopePicker v-model="selectedScopes" :disabled="submitting" />
    </form>

    <template #footer>
      <AppButton :disabled="submitting" @click="emit('close')">取消</AppButton>
      <AppButton
        type="submit"
        form="apikey-edit-form"
        variant="primary"
        :loading="submitting"
      >
        保存修改
      </AppButton>
    </template>
  </AppModal>
</template>

<style scoped>
.ake-meta {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.ake-meta__item {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: 10px 14px;
}

.ake-meta__item + .ake-meta__item {
  border-left: 1px solid var(--c-border-line);
}

@media (max-width: 540px) {
  .ake-meta {
    grid-template-columns: 1fr;
  }

  .ake-meta__item + .ake-meta__item {
    border-left: 0;
    border-top: 1px solid var(--c-border-line);
  }
}

.ake-meta__label {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--c-text-faint);
}

.ake-meta__val {
  font-size: var(--fs-xs);
  color: var(--c-text);
}

.ake-input {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.ake-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}
</style>
