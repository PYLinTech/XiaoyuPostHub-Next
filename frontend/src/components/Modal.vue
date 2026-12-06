<template>
  <Teleport to="body">
    <div v-if="open" class="modal-backdrop" @mousedown.self="$emit('close')">
      <div class="modal-card" :class="{ 'modal-card--wide': wide }" role="dialog" aria-modal="true">
        <div class="row--between" style="margin-bottom: var(--sp-4)">
          <h3 style="margin: 0; font-size: var(--fs-lg)">{{ title }}</h3>
          <button class="btn btn--ghost btn--icon" type="button" @click="$emit('close')">
            <i class="ri-close-line"></i>
          </button>
        </div>
        <slot />
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted } from 'vue'

const props = defineProps<{ open: boolean; title: string; wide?: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

function onKey(e: KeyboardEvent) {
  if (props.open && e.key === 'Escape') emit('close')
}
onMounted(() => window.addEventListener('keydown', onKey))
onUnmounted(() => window.removeEventListener('keydown', onKey))
</script>
