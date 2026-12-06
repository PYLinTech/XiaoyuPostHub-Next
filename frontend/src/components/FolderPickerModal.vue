<template>
  <FwbModal v-if="open" size="lg" @close="$emit('close')">
    <template #header>
      <div class="text-base font-semibold text-gray-900 dark:text-white">{{ title || '选择目标目录' }}</div>
    </template>

    <template #body>
      <div class="space-y-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-1 text-sm">
            <FwbButton size="xs" color="alternative" @click="go('/')">根目录</FwbButton>
            <template v-for="seg in segments" :key="seg.path">
              <span class="text-gray-400">/</span>
              <FwbButton size="xs" color="alternative" @click="go(seg.path)">{{ seg.name }}</FwbButton>
            </template>
          </div>
          <FwbButton size="xs" color="blue" outline @click="showNewDir = !showNewDir">
            <i class="ri-folder-add-line mr-1"></i> 新建子目录
          </FwbButton>
        </div>

        <form v-if="showNewDir" class="flex items-center gap-2" @submit.prevent="createSubfolder">
          <FwbInput v-model="newDirName" size="sm" placeholder="输入子文件夹名称" class="flex-1" required />
          <FwbButton size="sm" color="blue" type="submit">创建</FwbButton>
        </form>

        <div class="thin-scroll max-h-64 divide-y divide-gray-100 overflow-y-auto rounded-lg border border-gray-200 dark:divide-gray-700 dark:border-gray-700">
          <div v-if="folders.length === 0" class="py-8 text-center text-sm text-gray-500 dark:text-gray-400">
            当前目录无子文件夹
          </div>
          <button
            v-for="f in folders"
            :key="f.path"
            type="button"
            class="flex w-full items-center gap-2.5 px-3.5 py-2.5 text-left text-sm text-gray-800 hover:bg-gray-50 dark:text-gray-200 dark:hover:bg-gray-700/60"
            @click="go(f.path)"
          >
            <FileKindIcon :name="f.name" is-folder :size="18" />
            <span class="truncate font-medium">{{ f.name }}</span>
          </button>
        </div>

        <div class="text-xs text-gray-500 dark:text-gray-400">
          当前选定目录：<code class="rounded bg-gray-100 px-1.5 py-0.5 font-mono dark:bg-gray-800">{{ curPath }}</code>
        </div>
      </div>
    </template>

    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <FwbButton color="alternative" @click="$emit('close')">取消</FwbButton>
        <FwbButton color="blue" @click="$emit('confirm', curPath)">确定存放到此处</FwbButton>
      </div>
    </template>
  </FwbModal>
</template>

<script setup lang="ts">
import { FwbButton, FwbInput, FwbModal } from 'flowbite-vue'
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { UserNode } from '../api/types'
import { toast } from '../stores/toast'
import FileKindIcon from './FileKindIcon.vue'

const props = defineProps<{ open: boolean; title?: string }>()
defineEmits<{ (e: 'close'): void; (e: 'confirm', path: string): void }>()

const curPath = ref('/')
const folders = ref<UserNode[]>([])
const showNewDir = ref(false)
const newDirName = ref('')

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
  showNewDir.value = false
  newDirName.value = ''
  void load(p)
}

async function createSubfolder() {
  const name = newDirName.value.trim()
  if (!name) return
  const dst = curPath.value === '/' ? `/${name}` : `${curPath.value}/${name}`
  try {
    await api.post('/api/fs/mkdir', { path: dst })
    newDirName.value = ''
    showNewDir.value = false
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
