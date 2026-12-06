<template>
  <div class="fixed top-4 right-4 z-[100] flex w-88 max-w-[calc(100vw-2rem)] flex-col gap-2" aria-live="polite">
    <FwbToast
      v-for="t in toastState.items"
      :key="t.id"
      :type="t.kind === 'error' ? 'danger' : t.kind === 'success' ? 'success' : 'warning'"
      closable
      class="shadow-lg border border-gray-200 dark:border-gray-700"
      @close="dismiss(t.id)"
    >
      <span class="text-sm font-medium">{{ t.message }}</span>
    </FwbToast>
  </div>
</template>

<script setup lang="ts">
import { FwbToast } from 'flowbite-vue'
import { toastState } from '../stores/toast'

function dismiss(id: number) {
  const idx = toastState.items.findIndex((x) => x.id === id)
  if (idx >= 0) toastState.items.splice(idx, 1)
}
</script>
