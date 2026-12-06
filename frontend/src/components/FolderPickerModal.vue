<template>
  <Modal :open="open" :title="title || '选择目标目录'" @close="$emit('close')">
    <div class="stack">
      <div class="row--between">
        <div class="row--wrap" style="font-size: var(--fs-sm)">
          <button class="btn btn--ghost btn--sm" type="button" @click="go('/')">根目录</button>
          <template v-for="seg in segments" :key="seg.path">
            <span class="faint">/</span>
            <button class="btn btn--ghost btn--sm" type="button" @click="go(seg.path)">{{ seg.name }}</button>
          </template>
        </div>
        <button class="btn btn--sm" type="button" @click="createSubfolder">
          <i class="ri-folder-add-line"></i> 新建
        </button>
      </div>

      <div class="card" style="max-height: 280px; overflow-y: auto">
        <div v-if="folders.length === 0" class="muted" style="padding: 24px; text-align: center; font-size: var(--fs-sm)">
          当前目录无子文件夹
        </div>
        <div
          v-for="f in folders"
          :key="f.path"
          class="row"
          style="padding: 10px 14px; border-bottom: 1px solid var(--c-border-line); cursor: pointer"
          @click="go(f.path)"
        >
          <i class="ri-folder-fill" style="color: var(--c-accent); font-size: 18px"></i>
          <span>{{ f.name }}</span>
        </div>
      </div>

      <div class="row--between" style="margin-top: var(--sp-2)">
        <span class="muted" style="font-size: var(--fs-xs)">已选位置：<code class="mono">{{ curPath }}</code></span>
        <div class="row">
          <button class="btn" type="button" @click="$emit('close')">取消</button>
          <button class="btn btn--primary" type="button" @click="$emit('confirm', curPath)">确定存放到此目录</button>
        </div>
      </div>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { api } from '../api/client'
import type { UserNode } from '../api/types'
import { toast } from '../stores/toast'

const props = defineProps<{ open: boolean; title?: string }>()
defineEmits<{ (e: 'close'): void; (e: 'confirm', path: string): void }>()

const curPath = ref('/')
const folders = ref<UserNode[]>([])

const segments = computed(() => {
  if (curPath.value === '/') return []
  const parts = curPath.value.slice(1).split('/')
  return parts.map((name, i) => ({ name, path: '/' + parts.slice(0, i + 1).join('/') }))
})

async function load(p: string) {
  const nodes = await api.get<UserNode[]>(`/api/fs/list?path=${encodeURIComponent(p)}`)
  folders.value = (nodes || []).filter((n) => n.nodeType === 1)
}

function go(p: string) {
  curPath.value = p
  void load(p)
}

async function createSubfolder() {
  const name = window.prompt('新文件夹名称')
  if (!name?.trim()) return
  const dst = curPath.value === '/' ? `/${name.trim()}` : `${curPath.value}/${name.trim()}`
  try {
    await api.post('/api/fs/mkdir', { path: dst })
    await load(curPath.value)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建失败')
  }
}

watch(
  () => props.open,
  (v) => {
    if (v) go('/')
  },
)
</script>
