<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="ctx-menu"
      :style="{ left: clampedX + 'px', top: clampedY + 'px' }"
      @click.stop
    >
      <template v-for="item in items" :key="item.key">
        <button
          v-if="!item.hidden"
          type="button"
          class="ctx-item"
          :class="{ 'ctx-item--danger': item.danger }"
          @click="emit('select', item.key)"
        >
          <i :class="item.icon"></i>
          <span>{{ item.label }}</span>
        </button>
      </template>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted } from 'vue'

export interface ContextMenuItem {
  key: string
  label: string
  icon: string
  danger?: boolean
  hidden?: boolean
}

const props = defineProps<{ open: boolean; x: number; y: number; items: ContextMenuItem[] }>()
const emit = defineEmits<{ (e: 'select', key: string): void; (e: 'close'): void }>()

const clampedX = computed(() => Math.max(8, Math.min(props.x, (window.innerWidth || 1200) - 210)))
const clampedY = computed(() => Math.max(8, Math.min(props.y, (window.innerHeight || 800) - 320)))

function onOutside() {
  if (props.open) emit('close')
}
onMounted(() => window.addEventListener('click', onOutside))
onUnmounted(() => window.removeEventListener('click', onOutside))
</script>
