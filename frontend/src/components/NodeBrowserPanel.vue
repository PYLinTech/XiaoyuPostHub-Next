<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { UserNode } from '@/api/types'
import AppBreadcrumb from '@/components/ui/AppBreadcrumb.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes } from '@/lib/format'
import { useToasts } from '@/stores/toast'

const props = withDefaults(
  defineProps<{
    active: boolean
    filesOnly?: boolean
    selectedNode: UserNode | null
  }>(),
  {
    filesOnly: false,
  },
)

const emit = defineEmits<{
  'update:selectedNode': [node: UserNode | null]
  confirm: [node: UserNode]
}>()

const toasts = useToasts()
const gate = createRequestGate()

const browsePath = ref('/')
const browseNodes = ref<UserNode[]>([])
const browseLoading = ref(false)

async function loadDirectory(path: string): Promise<void> {
  const target = path || '/'
  const token = gate.next()
  browseLoading.value = true
  try {
    const res = await api.get<{ path: string; items: UserNode[] }>(`/api/fs/list?path=${encodeURIComponent(target)}`)
    if (!gate.isLatest(token)) return
    browsePath.value = target
    const items = Array.isArray(res?.items) ? res.items : []
    browseNodes.value = [...items].sort((a, b) => {
      if (a.nodeType !== b.nodeType) return a.nodeType === 1 ? -1 : 1
      return a.name.localeCompare(b.name, 'zh-Hans-CN')
    })
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('node-browser.list', err)
    toasts.error('读取目录失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      browseLoading.value = false
    }
  }
}

function reset(path = '/'): void {
  browsePath.value = path
  void loadDirectory(path)
}

function onRowClick(node: UserNode): void {
  if (props.filesOnly && node.nodeType === 1) {
    void loadDirectory(node.path)
    return
  }
  emit('update:selectedNode', node)
}

function onRowDblClick(node: UserNode): void {
  if (node.nodeType === 1) {
    void loadDirectory(node.path)
    return
  }
  emit('update:selectedNode', node)
  emit('confirm', node)
}

watch(
  () => props.active,
  (active) => {
    if (active) {
      void loadDirectory(browsePath.value || '/')
    } else {
      gate.next()
      browseLoading.value = false
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  gate.next()
})

defineExpose({ reset, loadDirectory })
</script>

<template>
  <div class="stack">
    <div class="row row--between">
      <AppBreadcrumb :path="browsePath" @navigate="loadDirectory" />
      <AppButton
        size="sm"
        icon="refresh"
        :loading="browseLoading"
        @click="loadDirectory(browsePath)"
      >
        刷新目录
      </AppButton>
    </div>

    <div class="node-picker__list">
      <div v-if="browseLoading && browseNodes.length === 0" class="node-picker__loading">
        <span class="spinner" />
        <span class="faint">正在加载目录…</span>
      </div>

      <AppEmpty
        v-else-if="browseNodes.length === 0"
        icon="folder"
        title="当前目录为空"
      />

      <template v-else>
        <div
          v-for="node in browseNodes"
          :key="node.path"
          class="node-picker__item"
          :class="{ 'node-picker__item--selected': selectedNode?.path === node.path }"
        >
          <button
            type="button"
            class="node-picker__trigger"
            @click="onRowClick(node)"
            @dblclick="onRowDblClick(node)"
          >
            <FileKindIcon :name="node.name" :is-folder="node.nodeType === 1" :size="18" />
            <span class="truncate node-picker__name">{{ node.name }}</span>
            <span v-if="node.nodeType === 0" class="node-picker__size mono">
              {{ formatBytes(node.size) }}
            </span>
            <AppIcon
              v-else-if="filesOnly"
              name="chevronRight"
              :size="16"
              class="node-picker__chevron"
            />
          </button>
          <AppButton
            v-if="!filesOnly && node.nodeType === 1"
            size="sm"
            variant="ghost"
            class="node-picker__enter"
            @click="loadDirectory(node.path)"
          >
            进入目录
          </AppButton>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.node-picker__list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-height: 240px;
  max-height: 360px;
  overflow-y: auto;
  padding: var(--sp-1);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.node-picker__loading {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-8) 0;
}

.node-picker__item {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  border-radius: var(--r-sm);
  transition: background-color 0.14s ease;
}

.node-picker__item:hover {
  background: var(--c-hover);
}

.node-picker__item--selected {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.node-picker__trigger {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-3);
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}

.node-picker__enter {
  flex: none;
  margin-right: var(--sp-1);
}

.node-picker__name {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-sm);
  font-weight: 500;
}

.node-picker__size {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.node-picker__chevron {
  color: var(--c-text-faint);
}
</style>
