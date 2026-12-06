<template>
  <AppShell page-title="我的分享">
    <div class="overflow-hidden rounded-xl border border-gray-200 bg-white shadow-xs dark:border-gray-800 dark:bg-gray-900">
      <div v-if="shares.length === 0" class="py-16 text-center text-sm text-gray-500 dark:text-gray-400">
        暂无分享记录，可在「我的网盘」中选中文件或目录创建分享。
      </div>

      <div v-else class="overflow-x-auto">
        <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-800/60 dark:text-gray-400">
            <tr>
              <th class="px-4 py-3">名称 / 路径</th>
              <th class="px-4 py-3">访问模式</th>
              <th class="px-4 py-3">查看 / 下载</th>
              <th class="px-4 py-3">状态</th>
              <th class="px-4 py-3 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="sh in shares" :key="sh.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-3">
                <div class="flex items-center gap-2.5">
                  <FileKindIcon :name="sh.name" :is-folder="sh.kind === 'folder'" :size="18" />
                  <div>
                    <div class="font-medium text-gray-900 dark:text-white">{{ sh.name }}</div>
                    <div class="font-mono text-[11px] text-gray-500">{{ sh.rootPath }}</div>
                  </div>
                </div>
              </td>
              <td class="px-4 py-3"><FwbBadge type="default">{{ sh.accessMode }}</FwbBadge></td>
              <td class="px-4 py-3 text-xs text-gray-500">{{ sh.views }} / {{ sh.downloads }}</td>
              <td class="px-4 py-3">
                <FwbBadge :type="sh.status === 1 ? 'green' : 'yellow'">{{ sh.status === 1 ? '有效' : '已停用' }}</FwbBadge>
              </td>
              <td class="px-4 py-3 text-right">
                <div class="inline-flex flex-wrap justify-end gap-1.5">
                  <FwbButton size="xs" color="alternative" @click="copyShareLink(sh.id)">复制链接</FwbButton>
                  <FwbButton v-if="hasPerm(Perm.Pickup)" size="xs" color="alternative" @click="openPickups(sh)">取件码</FwbButton>
                  <FwbButton size="xs" color="alternative" @click="toggleShareStatus(sh)">
                    {{ sh.status === 1 ? '停用' : '启用' }}
                  </FwbButton>
                  <FwbButton size="xs" color="red" @click="delShare(sh)">删除</FwbButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <FwbModal v-if="pickupModal.open" size="md" @close="pickupModal.open = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">取件码管理 — {{ pickupModal.shareName }}</div>
      </template>
      <template #body>
        <div class="space-y-4">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs text-gray-500">生成 6 位数字短码供访客快速提取分享</span>
            <FwbButton size="xs" color="blue" @click="genPickup">新建取件码</FwbButton>
          </div>
          <div v-if="pickupModal.items.length === 0" class="py-6 text-center text-sm text-gray-500">暂无取件码</div>
          <div
            v-for="pc in pickupModal.items"
            :key="pc.code"
            class="flex items-center justify-between rounded-lg border border-gray-200 px-3.5 py-2.5 dark:border-gray-700"
          >
            <div class="flex items-center gap-3">
              <strong class="font-mono text-lg tracking-widest text-gray-900 dark:text-white">{{ pc.code }}</strong>
              <span class="text-xs text-gray-500">已用 {{ pc.uses }}/{{ pc.maxUses || '∞' }}</span>
            </div>
            <div class="flex items-center gap-1.5">
              <FwbButton size="xs" color="alternative" @click="copyPickup(pc.code)">复制</FwbButton>
              <FwbButton size="xs" color="red" @click="delPickup(pc.code)">删除</FwbButton>
            </div>
          </div>
        </div>
      </template>
    </FwbModal>
  </AppShell>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbModal } from 'flowbite-vue'
import { onMounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import { Perm, type PickupCode, type Share } from '../api/types'
import AppShell from '../components/AppShell.vue'
import FileKindIcon from '../components/FileKindIcon.vue'
import { confirmDialog } from '../stores/dialog'
import { hasPerm } from '../stores/session'
import { toast } from '../stores/toast'
import { copyText } from '../utils/format'

const shares = ref<Share[]>([])
const pickupModal = reactive<{ open: boolean; shareId: string; shareName: string; items: PickupCode[] }>({
  open: false,
  shareId: '',
  shareName: '',
  items: [],
})

async function load() {
  shares.value = (await api.get<Share[]>('/api/shares')) || []
}

async function copyShareLink(id: string) {
  await copyText(`${location.origin}/s/${id}`)
  toast.success('已复制分享链接')
}

async function copyPickup(code: string) {
  await copyText(code)
  toast.success('已复制取件码')
}

async function toggleShareStatus(sh: Share) {
  await api.patch(`/api/shares/${sh.id}`, { status: sh.status === 1 ? 0 : 1 })
  await load()
}

async function delShare(sh: Share) {
  const ok = await confirmDialog({
    title: '删除分享',
    message: `确定删除「${sh.name}」的分享链接及其关联取件码吗？`,
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
  await api.del(`/api/shares/${sh.id}`)
  await load()
}

async function openPickups(sh: Share) {
  pickupModal.shareId = sh.id
  pickupModal.shareName = sh.name
  pickupModal.open = true
  pickupModal.items = (await api.get<PickupCode[]>(`/api/shares/${sh.id}/pickups`)) || []
}

async function genPickup() {
  await api.post<PickupCode>(`/api/shares/${pickupModal.shareId}/pickup`, { maxUses: 10 })
  pickupModal.items = (await api.get<PickupCode[]>(`/api/shares/${pickupModal.shareId}/pickups`)) || []
  toast.success('已生成新取件码')
}

async function delPickup(code: string) {
  await api.del(`/api/pickups/${code}`)
  pickupModal.items = pickupModal.items.filter((x) => x.code !== code)
}

onMounted(load)
</script>
