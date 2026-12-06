<template>
  <AppShell page-title="回收站">
    <div class="card">
      <div v-if="batches.length === 0" class="muted" style="padding: 48px; text-align: center">回收站为空</div>
      <table v-else class="file-table">
        <thead>
          <tr>
            <th>名称</th>
            <th>原路径</th>
            <th>大小</th>
            <th>删除时间</th>
            <th>自动清理</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="b in batches" :key="b.id" class="file-row">
            <td><strong>{{ b.rootName }}</strong></td>
            <td class="mono muted" style="font-size: var(--fs-xs)">{{ b.rootPath }}</td>
            <td class="muted">{{ formatBytes(b.sizeTotal) }}</td>
            <td class="muted" style="font-size: var(--fs-xs)">{{ formatTime(b.deletedAt) }}</td>
            <td class="muted" style="font-size: var(--fs-xs)">{{ formatTime(b.purgeAt) }}</td>
            <td style="text-align: right">
              <button class="btn btn--sm btn--primary" type="button" @click="restore(b.id)">恢复到原位</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { ArchiveBatch } from '../api/types'
import AppShell from '../components/AppShell.vue'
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
