<template>
  <AdminLayout>
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden">
      <header class="flex h-13 shrink-0 items-center justify-between gap-3 border-b border-gray-200 px-4 dark:border-gray-800">
        <div class="flex items-center gap-1 rounded-lg bg-gray-100 p-0.5 dark:bg-gray-800">
          <button
            type="button"
            class="rounded-md px-3 py-1 text-xs font-medium transition-colors"
            :class="tab === 'files' ? 'bg-white text-gray-900 shadow-2xs dark:bg-gray-700 dark:text-white' : 'text-gray-600 hover:text-gray-900 dark:text-gray-400'"
            @click="tab = 'files'"
          >
            物理对象池 ({{ files.length }})
          </button>
          <button
            type="button"
            class="rounded-md px-3 py-1 text-xs font-medium transition-colors"
            :class="tab === 'archive' ? 'bg-white text-gray-900 shadow-2xs dark:bg-gray-700 dark:text-white' : 'text-gray-600 hover:text-gray-900 dark:text-gray-400'"
            @click="tab = 'archive'"
          >
            全站归档回收 ({{ archive.length }})
          </button>
        </div>

        <div class="flex items-center gap-2">
          <template v-if="tab === 'files'">
            <div class="w-40 sm:w-52">
              <FwbInput v-model="fileQ" size="sm" placeholder="checksum / 对象键..." @keydown.enter="loadFiles" />
            </div>
            <div class="hidden w-40 sm:block">
              <FwbSelect v-model="storageFilter" size="sm" :options="storageFilterOptions" @update:model-value="loadFiles" />
            </div>
            <FwbButton size="xs" color="alternative" @click="loadFiles">刷新</FwbButton>
          </template>
          <template v-else>
            <FwbButton size="xs" color="alternative" @click="loadAll">刷新</FwbButton>
          </template>
        </div>
      </header>

      <div class="thin-scroll flex-1 overflow-auto">
        <table v-if="tab === 'files'" class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">Checksum / ObjectKey</th>
              <th class="px-3 py-2.5">存储池</th>
              <th class="px-3 py-2.5">明文 / 密文</th>
              <th class="px-3 py-2.5">引用</th>
              <th class="px-3 py-2.5">状态</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="f in files" :key="f.Checksum" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2">
                <div class="font-mono text-xs text-gray-900 dark:text-white">{{ f.Checksum.slice(0, 20) }}...</div>
                <div class="font-mono text-[11px] text-gray-500">{{ f.ObjectKey }}</div>
              </td>
              <td class="px-3 py-2 font-mono text-xs">{{ f.StorageID }}</td>
              <td class="px-3 py-2 text-xs text-gray-500">{{ formatBytes(f.SizePlain) }} / {{ formatBytes(f.SizeWire) }}</td>
              <td class="px-3 py-2 text-xs">{{ f.RefCount }}</td>
              <td class="px-3 py-2">
                <FwbBadge :type="f.Status === 1 ? 'green' : f.Status === 2 ? 'red' : 'yellow'" size="xs">
                  {{ statusLabel(f.Status) }}
                </FwbBadge>
              </td>
              <td class="px-4 py-2 text-right">
                <div class="inline-flex gap-1.5">
                  <FwbButton size="xs" color="alternative" @click="toggleDisable(f)">{{ f.Status === 2 ? '解封' : '封禁' }}</FwbButton>
                  <FwbButton v-if="f.RefCount === 0 && f.Status !== 4" size="xs" color="red" @click="purgeFile(f.Checksum)">
                    彻底删除
                  </FwbButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>

        <table v-else class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">用户</th>
              <th class="px-3 py-2.5">节点名称</th>
              <th class="px-3 py-2.5">原路径</th>
              <th class="px-3 py-2.5">大小</th>
              <th class="px-3 py-2.5">状态</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="b in archive" :key="b.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2">{{ b.userAccount }}</td>
              <td class="px-3 py-2 font-medium text-gray-900 dark:text-white">{{ b.rootName }}</td>
              <td class="px-3 py-2 font-mono text-xs text-gray-500">{{ b.rootPath }}</td>
              <td class="px-3 py-2 text-xs text-gray-500">{{ formatBytes(b.sizeTotal) }}</td>
              <td class="px-3 py-2"><FwbBadge type="default" size="xs">{{ b.state === 1 ? '保留期' : '已清理' }}</FwbBadge></td>
              <td class="px-4 py-2 text-right">
                <FwbButton v-if="b.state === 1" size="xs" color="blue" @click="restoreArchive(b.id)">代为恢复</FwbButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbInput, FwbSelect } from 'flowbite-vue'
import { computed, onMounted, ref } from 'vue'
import { api } from '../../api/client'
import type { AdminFileRecord, ArchiveBatch, StoragePoolView } from '../../api/types'
import { confirmDialog, promptDialog } from '../../stores/dialog'
import { toast } from '../../stores/toast'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

const tab = ref<'files' | 'archive'>('files')
const storageFilter = ref('')
const fileQ = ref('')
const pools = ref<StoragePoolView[]>([])
const files = ref<AdminFileRecord[]>([])
const archive = ref<ArchiveBatch[]>([])

const storageFilterOptions = computed(() => [
  { name: '全部存储池', value: '' },
  ...pools.value.map((p) => ({ name: p.name, value: p.id })),
])

function statusLabel(s: number): string {
  return ['上传中', '正常', '已封禁', '归档待清', '已物理删'][s] || String(s)
}

async function loadFiles() {
  const sq = storageFilter.value ? `&storageId=${encodeURIComponent(storageFilter.value)}` : ''
  const qq = fileQ.value.trim() ? `&q=${encodeURIComponent(fileQ.value.trim())}` : ''
  const res = await api.get<{ items: AdminFileRecord[] }>(`/api/admin/files?limit=100${sq}${qq}`)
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
  let reason = ''
  if (next === 2) {
    const r = await promptDialog({
      title: '封禁物理文件',
      label: '封禁原因',
      defaultValue: f.DisableReason || '违规内容',
      required: false,
    })
    if (r === null) return
    reason = r || 'admin disabled'
  }
  await api.patch(`/api/admin/files/${f.Checksum}/status`, { status: next, reason })
  toast.success('文件状态已更新')
  await loadFiles()
}

async function purgeFile(checksum: string) {
  const ok = await confirmDialog({
    title: '彻底清理物理对象',
    message: '确定从底层存储池与数据库彻底删除该无引用对象吗？操作不可恢复。',
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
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
  toast.success('已代为恢复')
  await loadAll()
}

onMounted(loadAll)
</script>
