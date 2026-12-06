<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="fixed z-[90] min-w-[184px] rounded-lg border border-gray-200 bg-white p-1.5 shadow-xl dark:border-gray-700 dark:bg-gray-800"
      :style="{ left: clampedX + 'px', top: clampedY + 'px' }"
      @click.stop
    >
      <template v-for="item in items" :key="item.key">
        <button
          v-if="!item.hidden"
          type="button"
          class="flex w-full items-center gap-2.5 rounded-md px-3 py-1.5 text-left text-sm transition-colors"
          :class="
            item.danger
              ? 'text-red-600 hover:bg-red-50 dark:text-red-400 dark:hover:bg-red-900/30'
              : 'text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-gray-700'
          "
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
const clampedY = computed(() => Math.max(8, Math.min(props.y, (window.innerHeight || 800) - 340)))

function onOutside() {
  if (props.open) emit('close')
}
onMounted(() => window.addEventListener('click', onOutside))
onUnmounted(() => window.removeEventListener('click', onOutside))
</script>
