<template>
  <AdminLayout>
    <div class="space-y-6">
      <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">注册用户数</div>
          <div class="mt-2 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.users ?? 0 }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">物理去重对象</div>
          <div class="mt-2 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.files ?? 0 }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">密文总占用</div>
          <div class="mt-2 text-2xl font-bold text-gray-900 dark:text-white">{{ formatBytes(ov?.wireBytes) }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs font-medium text-gray-500 dark:text-gray-400">分享 / 入站邮件</div>
          <div class="mt-2 text-2xl font-bold text-gray-900 dark:text-white">{{ ov?.shares ?? 0 }} / {{ ov?.mailMessages ?? 0 }}</div>
        </div>
      </div>

      <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
        <div class="mb-4 flex items-center justify-between">
          <h2 class="text-base font-semibold text-gray-900 dark:text-white">存储池实时容量分布</h2>
          <router-link v-if="hasPerm(Perm.AdminStorage)" to="/admin/storages">
            <FwbButton size="xs" color="alternative">管理存储池 →</FwbButton>
          </router-link>
        </div>

        <div v-if="pools.length === 0" class="py-6 text-sm text-gray-500">
          暂无存储池。请前往 <router-link to="/admin/storages" class="text-blue-600 hover:underline">存储池管理</router-link> 创建。
        </div>
        <div v-else class="space-y-4">
          <div v-for="p in pools" :key="p.id" class="space-y-1.5">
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
