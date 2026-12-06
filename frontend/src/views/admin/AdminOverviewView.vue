<template>
  <AdminLayout>
    <div class="grid-4" style="margin-bottom: var(--sp-4)">
      <div class="card card--pad">
        <div class="muted" style="font-size: var(--fs-xs)">注册用户</div>
        <div style="font-size: var(--fs-2xl); font-weight: 700; margin-top: 4px">{{ ov?.users ?? 0 }}</div>
      </div>
      <div class="card card--pad">
        <div class="muted" style="font-size: var(--fs-xs)">去重物理对象</div>
        <div style="font-size: var(--fs-2xl); font-weight: 700; margin-top: 4px">{{ ov?.files ?? 0 }}</div>
      </div>
      <div class="card card--pad">
        <div class="muted" style="font-size: var(--fs-xs)">密文总占用</div>
        <div style="font-size: var(--fs-2xl); font-weight: 700; margin-top: 4px">{{ formatBytes(ov?.wireBytes) }}</div>
      </div>
      <div class="card card--pad">
        <div class="muted" style="font-size: var(--fs-xs)">分享 / 入站邮件</div>
        <div style="font-size: var(--fs-2xl); font-weight: 700; margin-top: 4px">{{ ov?.shares ?? 0 }} / {{ ov?.mailMessages ?? 0 }}</div>
      </div>
    </div>

    <div class="card card--pad">
      <h3 style="margin: 0 0 var(--sp-3); font-size: var(--fs-md)">各存储池实时占用</h3>
      <div v-if="pools.length === 0" class="muted">
        暂无存储池。请前往 <router-link to="/admin/storages">存储池管理</router-link> 创建。
      </div>
      <div v-else class="stack">
        <div v-for="p in pools" :key="p.id" class="stack--sm">
          <div class="row--between" style="font-size: var(--fs-sm)">
            <div class="row">
              <strong>{{ p.name }}</strong>
              <span class="badge badge--accent">{{ p.driver.toUpperCase() }}</span>
              <span v-if="p.isDefault" class="badge badge--success">默认</span>
            </div>
            <span class="muted">
              {{ p.objectCount }} 对象 · {{ formatBytes(p.usedBytes) }} / {{ p.quotaBytes > 0 ? formatBytes(p.quotaBytes) : '无上限' }}
            </span>
          </div>
          <div class="progress">
            <div class="progress__bar" :style="{ width: p.quotaBytes > 0 ? Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100)) + '%' : '15%' }"></div>
          </div>
        </div>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../../api/client'
import type { StoragePoolView } from '../../api/types'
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
