<template>
  <div
    v-if="transferState.items.length > 0"
    class="fixed right-5 bottom-5 z-40 w-88 max-w-[calc(100vw-2.5rem)] overflow-hidden rounded-xl border border-gray-200 bg-white shadow-xl dark:border-gray-700 dark:bg-gray-800"
  >
    <div class="flex items-center justify-between border-b border-gray-200 bg-gray-50 px-3.5 py-2.5 dark:border-gray-700 dark:bg-gray-900">
      <div class="flex items-center gap-2 text-sm font-semibold text-gray-900 dark:text-white">
        <i class="ri-arrow-up-down-line text-blue-600 dark:text-blue-400"></i>
        <span>传输队列 ({{ transferState.items.length }})</span>
      </div>
      <div class="flex items-center gap-1">
        <FwbButton size="xs" color="alternative" @click="clearCompletedTransfers">清理</FwbButton>
        <FwbButton size="xs" color="alternative" @click="transferState.collapsed = !transferState.collapsed">
          <i :class="transferState.collapsed ? 'ri-arrow-up-s-line' : 'ri-arrow-down-s-line'"></i>
        </FwbButton>
      </div>
    </div>

    <div v-if="!transferState.collapsed" class="thin-scroll max-h-64 divide-y divide-gray-100 overflow-y-auto dark:divide-gray-700">
      <div v-for="item in transferState.items" :key="item.id" class="space-y-1.5 px-3.5 py-2.5">
        <div class="flex items-center justify-between gap-2">
          <div class="flex min-w-0 items-center gap-2">
            <i
              :class="item.direction === 'upload' ? 'ri-upload-cloud-2-line text-blue-600' : 'ri-download-cloud-2-line text-emerald-600'"
            ></i>
            <span class="truncate text-xs font-medium text-gray-900 dark:text-white">{{ item.name }}</span>
          </div>
          <FwbButton v-if="item.state === 'running'" size="xs" color="alternative" @click="cancelTransfer(item.id)">
            取消
          </FwbButton>
        </div>

        <FwbProgress
          size="sm"
          :progress="pct(item)"
          :color="item.state === 'error' ? 'red' : item.state === 'done' ? 'green' : 'blue'"
        />

        <div class="flex items-center justify-between text-[11px] text-gray-500 dark:text-gray-400">
          <span class="truncate">{{ item.detail || item.state }}</span>
          <span class="shrink-0">{{ formatBytes(item.loaded) }} / {{ formatBytes(item.size) }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { FwbButton, FwbProgress } from 'flowbite-vue'
import { cancelTransfer, clearCompletedTransfers, transferState, type TransferItem } from '../stores/transfers'
import { formatBytes } from '../utils/format'

function pct(item: TransferItem): number {
  if (item.size <= 0) return item.state === 'done' ? 100 : 0
  return Math.min(100, Math.round((item.loaded / item.size) * 100))
}
</script>
