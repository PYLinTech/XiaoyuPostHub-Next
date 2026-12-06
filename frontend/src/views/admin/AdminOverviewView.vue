<template>
  <AdminLayout>
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden">
      <header class="flex h-13 shrink-0 items-center justify-between gap-3 border-b border-gray-200 px-4 dark:border-gray-800">
        <div class="flex items-center gap-2.5">
          <h1 class="text-sm font-semibold text-gray-900 dark:text-white">系统运行概览</h1>
          <span class="text-xs text-gray-500">核心指标与存储池容量分布</span>
        </div>
        <router-link v-if="hasPerm(Perm.AdminStorage)" to="/admin/storages">
          <FwbButton size="xs" color="alternative">管理存储池 →</FwbButton>
        </router-link>
      </header>

      <!-- 贴合四格指标条带（无嵌套卡片） -->
      <div class="grid shrink-0 grid-cols-2 divide-x divide-y divide-gray-200 border-b border-gray-200 bg-gray-50/40 sm:grid-cols-4 sm:divide-y-0 dark:divide-gray-800 dark:border-gray-800 dark:bg-gray-950/30">
        <div class="px-5 py-4">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">注册用户数</div>
          <div class="mt-1.5 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.users ?? 0 }}</div>
        </div>
        <div class="px-5 py-4">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">物理去重对象</div>
          <div class="mt-1.5 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.files ?? 0 }}</div>
        </div>
        <div class="px-5 py-4">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">密文总占用</div>
          <div class="mt-1.5 text-2xl font-bold text-gray-900 dark:text-white">{{ formatBytes(ov?.wireBytes) }}</div>
        </div>
        <div class="px-5 py-4">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">分享 / 入站邮件</div>
          <div class="mt-1.5 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.shares ?? 0 }} / {{ ov?.mailMessages ?? 0 }}</div>
        </div>
      </div>

      <!-- 存储池容量分布列表 -->
      <div class="thin-scroll flex-1 overflow-auto">
        <div class="border-b border-gray-200 bg-gray-50/70 px-4 py-2 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-900/80 dark:text-gray-400">
          存储池实时容量分布
        </div>
        <div v-if="pools.length === 0" class="px-4 py-12 text-center text-sm text-gray-500">
          暂无存储池。请前往 <router-link to="/admin/storages" class="text-blue-600 hover:underline">存储池管理</router-link> 创建。
        </div>
        <div v-else class="divide-y divide-gray-100 dark:divide-gray-800">
          <div v-for="p in pools" :key="p.id" class="space-y-1.5 px-5 py-3.5 hover:bg-gray-50/60 dark:hover:bg-gray-800/30">
            <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
              <div class="flex items-center gap-2">
                <strong class="text-gray-900 dark:text-white">{{ p.name }}</strong>
                <FwbBadge type="indigo" size="xs">{{ p.driver.toUpperCase() }}</FwbBadge>
                <FwbBadge v-if="p.isDefault" type="green" size="xs">默认</FwbBadge>
              </div>
              <span class="text-xs text-gray-500 dark:text-gray-400">
                {{ p.objectCount }} 对象 · {{ formatBytes(p.usedBytes) }} / {{ p.quotaBytes > 0 ? formatBytes(p.quotaBytes) : '不限' }}
              </span>
            </div>
            <FwbProgress
              size="sm"
              :progress="p.quotaBytes > 0 ? Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100)) : p.usedBytes > 0 ? 12 : 0"
              color="blue"
            />
          </div>
        </div>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbProgress } from 'flowbite-vue'
import { onMounted, ref } from 'vue'
import { api } from '../../api/client'
import { Perm, type StoragePoolView } from '../../api/types'
import { hasPerm } from '../../stores/session'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

interface Overview {
  users: number
  files: number
  plainBytes: number
  wireBytes: number
  shares: number
  mailMessages: number
}

const ov = ref<Overview | null>(null)
const pools = ref<StoragePoolView[]>([])

onMounted(async () => {
  const [o, s] = await Promise.all([
    api.get<Overview>('/api/admin/overview').catch(() => null),
    api.get<StoragePoolView[]>('/api/admin/storages').catch(() => []),
  ])
  ov.value = o
  pools.value = s || []
})
</script>
