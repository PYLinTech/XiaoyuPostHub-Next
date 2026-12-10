<script setup lang="ts">
import AppButton from './AppButton.vue'
import AppModal from './AppModal.vue'

withDefaults(
  defineProps<{
    open: boolean
    title?: string
    message: string
    detail?: string
    confirmText?: string
    cancelText?: string
    danger?: boolean
    busy?: boolean
  }>(),
  {
    title: '请确认',
    confirmText: '确认',
    cancelText: '取消',
    danger: false,
    busy: false,
  },
)

const emit = defineEmits<{ confirm: []; close: [] }>()
</script>

<template>
  <AppModal :open="open" :title="title" width="sm" :busy="busy" @close="emit('close')">
    <div class="stack">
      <p>{{ message }}</p>
      <p v-if="detail" class="notice notice--warn">{{ detail }}</p>
    </div>
    <template #footer>
      <AppButton :disabled="busy" @click="emit('close')">{{ cancelText }}</AppButton>
      <AppButton
        :variant="danger ? 'danger' : 'primary'"
        :loading="busy"
        @click="emit('confirm')"
      >
        {{ confirmText }}
      </AppButton>
    </template>
  </AppModal>
</template>
