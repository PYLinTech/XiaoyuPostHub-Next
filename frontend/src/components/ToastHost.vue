<template>
  <div class="toast-host" aria-live="polite">
    <div v-for="t in toastState.items" :key="t.id" class="toast" :class="`toast--${t.kind}`">
      <i :class="t.kind === 'error' ? 'ri-error-warning-line' : t.kind === 'success' ? 'ri-checkbox-circle-line' : 'ri-information-line'"></i>
      <span>{{ t.message }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { toastState } from '../stores/toast'
</script>
