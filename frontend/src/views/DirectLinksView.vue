<template>
  <AppShell page-title="直链管理">
    <div class="card">
      <div v-if="links.length === 0" class="muted" style="padding: 48px; text-align: center">
        暂无直链。在「我的网盘」右键任意文件即可创建支持外链播放与断点续传的服务端直链。
      </div>
      <table v-else class="file-table">
        <thead>
          <tr>
            <th>文件名 / 路径</th>
            <th>下载次数</th>
            <th>已消耗流量</th>
            <th>状态</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="d in links" :key="d.id" class="file-row">
            <td>
              <div><strong>{{ d.fileName }}</strong></div>
              <div class="mono muted" style="font-size: 11px">/d/{{ d.token }}</div>
            </td>
            <td class="muted">{{ d.downloads }} / {{ d.maxDownloads || '∞' }}</td>
            <td class="muted">{{ formatBytes(d.bytesServed) }}</td>
            <td>
              <span class="badge" :class="d.enabled ? 'badge--success' : 'badge--warn'">
                {{ d.enabled ? '启用' : '暂停' }}
              </span>
            </td>
            <td>
              <div class="row" style="justify-content: flex-end">
                <button class="btn btn--sm" type="button" @click="copyUrl(d.token)">复制直链</button>
                <button class="btn btn--sm" type="button" @click="toggle(d)">{{ d.enabled ? '暂停' : '启用' }}</button>
                <button class="btn btn--sm btn--danger" type="button" @click="remove(d.id)">删除</button>
              </div>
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
import type { DirectLink } from '../api/types'
import AppShell from '../components/AppShell.vue'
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

async function remove(id: string) {
  if (!window.confirm('删除后外部引用将立即失效，确定删除？')) return
  await api.del(`/api/direct-links/${id}`)
  await load()
}

onMounted(load)
</script>
