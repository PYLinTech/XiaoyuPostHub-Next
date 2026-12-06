<template>
  <AppShell page-title="回收站">
    <div class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-xs dark:border-gray-800 dark:bg-gray-900">
      <div v-if="batches.length === 0" class="py-16 text-center text-sm text-gray-500 dark:text-gray-400">
        回收站为空
      </div>

      <div v-else class="overflow-x-auto">
        <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-800/60 dark:text-gray-400">
            <tr>
              <th class="px-4 py-3">名称</th>
              <th class="px-4 py-3">原路径</th>
              <th class="px-4 py-3">大小</th>
              <th class="px-4 py-3">删除时间</th>
              <th class="px-4 py-3">自动彻底清理</th>
              <th class="px-4 py-3 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="b in batches" :key="b.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-3">
                <div class="flex items-center gap-2">
                  <FileKindIcon :name="b.rootName" :is-folder="b.nodeType === 1" :size="18" />
                  <strong class="text-gray-900 dark:text-white">{{ b.rootName }}</strong>
                </div>
              </td>
              <td class="px-4 py-3 font-mono text-xs text-gray-500">{{ b.rootPath }}</td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ formatBytes(b.sizeTotal) }}</td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ formatTime(b.deletedAt) }}</td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ formatTime(b.purgeAt) }}</td>
              <td class="px-4 py-3 text-right">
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
