<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { UserNode } from '@/api/types'
import AppBreadcrumb from './ui/AppBreadcrumb.vue'
import AppButton from './ui/AppButton.vue'
import AppEmpty from './ui/AppEmpty.vue'
import AppIcon from './ui/AppIcon.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { useToasts } from '@/stores/toast'

const props = withDefaults(
  defineProps<{
    modelValue: string
    blockedPaths?: string[]
  }>(),
  { blockedPaths: () => [] },
)

const emit = defineEmits<{ 'update:modelValue': [path: string] }>()

const toasts = useToasts()
const folders = ref<UserNode[]>([])
const loading = ref(false)
const gate = createRequestGate()
let lastRequestedPath = ''

function isBlocked(path: string): boolean {
  for (const raw of props.blockedPaths) {
    const root = raw.replace(/\/+$/, '')
    if (!root) continue
    if (path === root || path.startsWith(`${root}/`)) {
      return true
    }
  }
  return false
}

async function load(path: string, force = false): Promise<void> {
  const target = path || '/'
  if (!force && target === lastRequestedPath && folders.value.length > 0) {
    return
  }
  lastRequestedPath = target
  const token = gate.next()
  loading.value = true
  try {
    const res = await api.get<{ path: string; items: UserNode[] }>(`/api/fs/list?path=${encodeURIComponent(target)}`)
    if (!gate.isLatest(token)) return
    const items = Array.isArray(res?.items) ? res.items : []
    folders.value = items
      .filter((item) => item.nodeType === 1)
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-Hans-CN'))
    if (target !== props.modelValue) {
      emit('update:modelValue', target)
    }
  } catch (err) {
    if (!gate.isLatest(token)) return
    lastRequestedPath = ''
    logError('folder-picker', err)
    toasts.error('读取目录失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

let syncTimer: number | null = null
function clearSyncTimer(): void {
  if (syncTimer) {
    window.clearTimeout(syncTimer)
    syncTimer = null
  }
}

watch(
  () => props.modelValue,
  (path, prev) => {
    const target = path || '/'
    if (target === lastRequestedPath) return
    clearSyncTimer()
    if (prev === undefined) {
      void load(target, true)
    } else {
      syncTimer = window.setTimeout(() => {
        syncTimer = null
        void load(target, true)
      }, 240)
    }
  },
  { immediate: true },
)

function enterFolder(path: string): void {
  if (isBlocked(path)) return
  clearSyncTimer()
  void load(path, true)
}

onBeforeUnmount(() => {
  clearSyncTimer()
  gate.next()
})
</script>

<template>
  <div class="stack">
    <div class="row row--between">
      <AppBreadcrumb :path="modelValue || '/'" @navigate="load" />
      <AppButton size="sm" icon="refresh" :loading="loading" @click="load(modelValue || '/', true)">
        刷新目录
      </AppButton>
    </div>

    <div class="picker__list">
      <button
        v-for="folder in folders"
        :key="folder.path"
        type="button"
        class="picker__item"
        :disabled="isBlocked(folder.path)"
        :title="isBlocked(folder.path) ? '不可选：自身或其子目录' : folder.name"
        @click="enterFolder(folder.path)"
      >
        <AppIcon name="folder" :size="16" class="picker__folder-icon" />
        <span class="truncate">{{ folder.name }}</span>
        <span class="spacer" />
        <span v-if="isBlocked(folder.path)" class="badge badge--danger">不可选</span>
        <AppIcon v-else name="chevronRight" :size="14" class="faint" />
      </button>

      <div v-if="loading && folders.length === 0" class="picker__loading">
        <span class="spinner" />
        <span class="faint">正在加载目录</span>
      </div>

      <AppEmpty
        v-else-if="!loading && folders.length === 0"
        icon="folder"
        title="暂无子文件夹"
      />
    </div>
  </div>
</template>

<style scoped>
.picker__list {
  height: 280px;
  overflow-y: auto;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  padding: var(--sp-1);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.picker__item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  border: 0;
  background: transparent;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-sm);
  cursor: pointer;
  font-size: var(--fs-sm);
  text-align: left;
  color: var(--c-text);
  min-height: 36px;
}

.picker__item:hover:not(:disabled) {
  background: var(--c-hover);
}

.picker__item:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.picker__folder-icon {
  color: var(--c-accent);
}

.picker__loading {
  margin: auto;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  font-size: var(--fs-sm);
}

@media (max-width: 640px) {
  .picker__item {
    min-height: var(--tap);
  }
}
</style>
