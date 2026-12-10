<script setup lang="ts">
import { computed } from 'vue'
import AppIcon from './AppIcon.vue'
import { pathSegments } from '@/lib/format'

const props = withDefaults(
  defineProps<{
    path: string
    rootLabel?: string
  }>(),
  { rootLabel: '全部文件' },
)

const emit = defineEmits<{ navigate: [path: string] }>()

const segments = computed(() => pathSegments(props.path))
</script>

<template>
  <nav class="breadcrumb" aria-label="路径">
    <button
      type="button"
      class="breadcrumb__item breadcrumb__item--root"
      :class="{ 'breadcrumb__item--current': segments.length === 0 }"
      :aria-current="segments.length === 0 ? 'page' : undefined"
      @click="segments.length > 0 && emit('navigate', '/')"
    >
      <AppIcon name="folder" :size="14" />
      <span>{{ rootLabel }}</span>
    </button>
    <template v-for="(segment, index) in segments" :key="segment.path">
      <AppIcon name="chevronRight" :size="12" class="breadcrumb__sep" />
      <button
        type="button"
        class="breadcrumb__item"
        :class="{ 'breadcrumb__item--current': index === segments.length - 1 }"
        :aria-current="index === segments.length - 1 ? 'page' : undefined"
        @click="index < segments.length - 1 && emit('navigate', segment.path)"
      >
        {{ segment.name }}
      </button>
    </template>
  </nav>
</template>

<style scoped>
.breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  font-size: var(--fs-sm);
  min-width: 0;
  flex-wrap: nowrap;
  overflow: hidden;
}

.breadcrumb__item {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  border: 0;
  background: transparent;
  font: inherit;
  font-size: var(--fs-sm);
  color: var(--c-text-muted);
  padding: 4px 6px;
  border-radius: var(--r-sm);
  cursor: pointer;
  flex: 0 60 auto;
  min-width: 34px;
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.breadcrumb__item:hover:not(.breadcrumb__item--current) {
  background: var(--c-hover);
  color: var(--c-text);
}

.breadcrumb__item--root {
  flex-shrink: 20;
}

.breadcrumb__item--current {
  flex-shrink: 1;
  min-width: 60px;
  max-width: 100%;
  color: var(--c-text);
  font-weight: 600;
  cursor: default;
}

.breadcrumb__sep {
  flex: none;
  color: var(--c-text-faint);
}
</style>
