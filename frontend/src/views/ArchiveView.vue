<template>
  <AppShell page-title="回收站">
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden bg-white dark:bg-gray-900">
      <header class="flex h-13 shrink-0 items-center justify-between gap-3 border-b border-gray-200 px-4 dark:border-gray-800">
        <div class="flex items-center gap-2.5">
          <h1 class="text-sm font-semibold text-gray-900 dark:text-white">回收站</h1>
          <span class="text-xs text-gray-500">共 {{ batches.length }} 项 · 到期前可一键恢复</span>
        </div>
        <FwbButton size="xs" color="alternative" @click="load">
          <i class="ri-refresh-line mr-1"></i> 刷新
        </FwbButton>
      </header>

      <div class="thin-scroll flex-1 overflow-auto">
        <div v-if="batches.length === 0" class="flex h-full flex-col items-center justify-center gap-2 p-8 text-center text-sm text-gray-500 dark:text-gray-400">
          <i class="ri-delete-bin-line text-4xl text-gray-300 dark:text-gray-600"></i>
          <span>回收站为空</span>
        </div>

        <table v-else class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">名称</th>
              <th class="px-4 py-2.5">原路径</th>
              <th class="px-4 py-2.5">大小</th>
              <th class="px-4 py-2.5">删除时间</th>
              <th class="px-4 py-2.5">自动彻底清理</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="b in batches" :key="b.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2.5">
                <div class="flex items-center gap-2">
                  <FileKindIcon :name="b.rootName" :is-folder="b.nodeType === 1" :size="18" />
                  <strong class="text-gray-900 dark:text-white">{{ b.rootName }}</strong>
                </div>
              </td>
              <td class="px-4 py-2.5 font-mono text-xs text-gray-500">{{ b.rootPath }}</td>
              <td class="px-4 py-2.5 text-xs text-gray-500">{{ formatBytes(b.sizeTotal) }}</td>
              <td class="px-4 py-2.5 text-xs text-gray-500">{{ formatTime(b.deletedAt) }}</td>
              <td class="px-4 py-2.5 text-xs text-gray-500">{{ formatTime(b.purgeAt) }}</td>
              <td class="px-4 py-2.5 text-right">
                <FwbButton size="xs" color="blue" @click="restore(b.id)">恢复到原位</FwbButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { FwbButton } from 'flowbite-vue'
import { onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { ArchiveBatch } from '../api/types'
import AppShell from '../components/AppShell.vue'
import FileKindIcon from '../components/FileKindIcon.vue'
import { refreshSession } from '../stores/session'
import { toast } from '../stores/toast'
import { formatBytes, formatTime } from '../utils/format'

const batches = ref<ArchiveBatch[]>([])

async function load() {
  batches.value = (await api.get<ArchiveBatch[]>('/api/archive')) || []
}

async function restore(id: string) {
  try {
    await api.post(`/api/archive/${id}/restore`)
    toast.success('已恢复到原目录')
    await load()
    void refreshSession()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '恢复失败')
  }
}

onMounted(load)
</script>
