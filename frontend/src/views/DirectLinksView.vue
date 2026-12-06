<template>
  <AppShell page-title="直链管理">
    <div class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-xs dark:border-gray-800 dark:bg-gray-900">
      <div v-if="links.length === 0" class="py-16 text-center text-sm text-gray-500 dark:text-gray-400">
        暂无直链。在「我的网盘」右键任意文件即可创建支持外链播放与断点续传的服务端直链。
      </div>

      <div v-else class="overflow-x-auto">
        <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-800/60 dark:text-gray-400">
            <tr>
              <th class="px-4 py-3">文件名 / 直链地址</th>
              <th class="px-4 py-3">下载次数</th>
              <th class="px-4 py-3">已消耗流量</th>
              <th class="px-4 py-3">状态</th>
              <th class="px-4 py-3 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="d in links" :key="d.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-3">
                <div class="flex items-center gap-2.5">
                  <FileKindIcon :name="d.fileName" :size="18" />
                  <div>
                    <div class="font-medium text-gray-900 dark:text-white">{{ d.fileName }}</div>
                    <div class="font-mono text-[11px] text-gray-500">/d/{{ d.token }}</div>
                  </div>
                </div>
              </td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ d.downloads }} / {{ d.maxDownloads || '∞' }}</td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ formatBytes(d.bytesServed) }}</td>
              <td class="px-4 py-3">
                <FwbBadge :type="d.enabled ? 'green' : 'yellow'">{{ d.enabled ? '启用' : '暂停' }}</FwbBadge>
              </td>
              <td class="px-4 py-3 text-right">
                <div class="inline-flex justify-end gap-1.5">
                  <FwbButton size="xs" color="alternative" @click="copyUrl(d.token)">复制直链</FwbButton>
                  <FwbButton size="xs" color="alternative" @click="toggle(d)">{{ d.enabled ? '暂停' : '启用' }}</FwbButton>
                  <FwbButton size="xs" color="red" @click="remove(d)">删除</FwbButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton } from 'flowbite-vue'
import { onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { DirectLink } from '../api/types'
import AppShell from '../components/AppShell.vue'
import FileKindIcon from '../components/FileKindIcon.vue'
import { confirmDialog } from '../stores/dialog'
import { toast } from '../stores/toast'
import { copyText, formatBytes } from '../utils/format'

const links = ref<DirectLink[]>([])

async function load() {
  links.value = (await api.get<DirectLink[]>('/api/direct-links')) || []
}

async function copyUrl(token: string) {
  await copyText(`${location.origin}/d/${token}`)
  toast.success('直链已复制')
}

async function toggle(d: DirectLink) {
  await api.patch(`/api/direct-links/${d.id}`, { enabled: !d.enabled, maxDownloads: d.maxDownloads })
  await load()
}

async function remove(d: DirectLink) {
  const ok = await confirmDialog({
    title: '删除直链',
    message: `删除「${d.fileName}」的直链后，所有外部引用将立即返回 404，确定删除吗？`,
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
  await api.del(`/api/direct-links/${d.id}`)
  await load()
}

onMounted(load)
</script>
