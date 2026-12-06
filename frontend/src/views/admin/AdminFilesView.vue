<template>
  <AdminLayout>
    <div class="row--between" style="margin-bottom: var(--sp-3)">
      <div class="row">
        <button class="btn btn--sm" :class="{ 'btn--primary': tab === 'files' }" type="button" @click="tab = 'files'">物理对象池</button>
        <button class="btn btn--sm" :class="{ 'btn--primary': tab === 'archive' }" type="button" @click="tab = 'archive'">全站归档回收</button>
      </div>
      <div v-if="tab === 'files'" class="row">
        <select v-model="storageFilter" class="select select--sm" @change="loadFiles">
          <option value="">全部存储池</option>
          <option v-for="p in pools" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
      </div>
    </div>

    <div v-if="tab === 'files'" class="card">
      <table class="file-table">
        <thead>
          <tr>
            <th>Checksum / ObjectKey</th>
            <th>存储池</th>
            <th>明文 / 密文</th>
            <th>引用</th>
            <th>状态</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="f in files" :key="f.Checksum" class="file-row">
            <td>
              <div class="mono" style="font-size: 11px">{{ f.Checksum.slice(0, 16) }}...</div>
              <div class="mono muted" style="font-size: 11px">{{ f.ObjectKey }}</div>
            </td>
            <td class="mono" style="font-size: var(--fs-xs)">{{ f.StorageID }}</td>
            <td class="muted" style="font-size: var(--fs-xs)">{{ formatBytes(f.SizePlain) }} / {{ formatBytes(f.SizeWire) }}</td>
            <td>{{ f.RefCount }}</td>
            <td>
              <span class="badge" :class="f.Status === 1 ? 'badge--success' : f.Status === 2 ? 'badge--danger' : 'badge--warn'">
                {{ statusLabel(f.Status) }}
              </span>
            </td>
            <td>
              <div class="row" style="justify-content: flex-end">
                <button class="btn btn--sm" type="button" @click="toggleDisable(f)">{{ f.Status === 2 ? '解封' : '封禁' }}</button>
                <button v-if="f.RefCount === 0 && f.Status !== 4" class="btn btn--sm btn--danger" type="button" @click="purgeFile(f.Checksum)">彻底删除</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-else class="card">
      <table class="file-table">
        <thead>
          <tr>
            <th>用户</th>
            <th>节点名称</th>
            <th>原路径</th>
            <th>大小</th>
            <th>状态</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="b in archive" :key="b.id" class="file-row">
            <td>{{ b.userAccount }}</td>
            <td><strong>{{ b.rootName }}</strong></td>
            <td class="mono muted" style="font-size: 11px">{{ b.rootPath }}</td>
            <td class="muted">{{ formatBytes(b.sizeTotal) }}</td>
            <td><span class="badge">{{ b.state === 1 ? '保留期' : '已清理' }}</span></td>
            <td style="text-align: right">
              <button v-if="b.state === 1" class="btn btn--sm btn--primary" type="button" @click="restoreArchive(b.id)">代为恢复</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../../api/client'
import type { AdminFileRecord, ArchiveBatch, StoragePoolView } from '../../api/types'
import { toast } from '../../stores/toast'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

const tab = ref<'files' | 'archive'>('files')
const storageFilter = ref('')
const pools = ref<StoragePoolView[]>([])
const files = ref<AdminFileRecord[]>([])
const archive = ref<ArchiveBatch[]>([])

function statusLabel(s: number): string {
  return ['上传中', '正常', '已封禁', '归档待清', '已物理删'][s] || String(s)
}

async function loadFiles() {
  const q = storageFilter.value ? `&storageId=${encodeURIComponent(storageFilter.value)}` : ''
  const res = await api.get<{ items: AdminFileRecord[] }>(`/api/admin/files?limit=100${q}`)
  files.value = res.items || []
}

async function loadAll() {
  const [ps, ar] = await Promise.all([
    api.get<StoragePoolView[]>('/api/admin/storages').catch(() => []),
    api.get<ArchiveBatch[]>('/api/admin/archive').catch(() => []),
  ])
  pools.value = ps || []
  archive.value = ar || []
  await loadFiles()
}

async function toggleDisable(f: AdminFileRecord) {
  const next = f.Status === 2 ? 1 : 2
  const reason = next === 2 ? window.prompt('封禁原因', f.DisableReason) || 'admin disabled' : ''
  await api.patch(`/api/admin/files/${f.Checksum}/status`, { status: next, reason })
  toast.success('文件状态已更新')
  await loadFiles()
}

async function purgeFile(checksum: string) {
  if (!window.confirm('确认物理清理该底层对象？不可恢复。')) return
  try {
    await api.del(`/api/admin/files/${checksum}`)
    toast.success('物理对象已清理')
    await loadFiles()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '清理失败')
  }
}

async function restoreArchive(id: string) {
  await api.post(`/api/admin/archive/${id}/restore`)
  toast.success('已恢复')
  await loadAll()
}

onMounted(loadAll)
</script>
