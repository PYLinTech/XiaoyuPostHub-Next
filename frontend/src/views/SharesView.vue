<template>
  <AppShell page-title="我的分享">
    <div class="card">
      <div v-if="shares.length === 0" class="muted" style="padding: 48px; text-align: center">暂无分享记录</div>
      <table v-else class="file-table">
        <thead>
          <tr>
            <th>名称 / 路径</th>
            <th>模式</th>
            <th>查看 / 下载</th>
            <th>状态</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="sh in shares" :key="sh.id" class="file-row">
            <td>
              <div><strong>{{ sh.name }}</strong></div>
              <div class="mono muted" style="font-size: 11px">{{ sh.rootPath }}</div>
            </td>
            <td><span class="badge">{{ sh.accessMode }}</span></td>
            <td class="muted">{{ sh.views }} / {{ sh.downloads }}</td>
            <td>
              <span class="badge" :class="sh.status === 1 ? 'badge--success' : 'badge--warn'">
                {{ sh.status === 1 ? '有效' : '已停用' }}
              </span>
            </td>
            <td>
              <div class="row" style="justify-content: flex-end">
                <button class="btn btn--sm" type="button" @click="copyShareLink(sh.id)">复制链接</button>
                <button v-if="hasPerm(Perm.Pickup)" class="btn btn--sm" type="button" @click="openPickups(sh)">取件码</button>
                <button class="btn btn--sm" type="button" @click="toggleShareStatus(sh)">
                  {{ sh.status === 1 ? '停用' : '启用' }}
                </button>
                <button class="btn btn--sm btn--danger" type="button" @click="delShare(sh.id)">删除</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <Modal :open="pickupModal.open" :title="`取件码管理 — ${pickupModal.shareName}`" @close="pickupModal.open = false">
      <div class="stack">
        <div class="row--between">
          <span class="muted" style="font-size: var(--fs-sm)">生成 6 位数字短码供访客免输长链接直接打开</span>
          <button class="btn btn--sm btn--primary" type="button" @click="genPickup">新建取件码</button>
        </div>
        <div v-if="pickupModal.items.length === 0" class="muted" style="padding: 20px; text-align: center">暂无取件码</div>
        <div
          v-for="pc in pickupModal.items"
          :key="pc.code"
          class="row--between card"
          style="padding: 10px 14px"
        >
          <div class="row">
            <strong class="mono" style="font-size: var(--fs-lg); letter-spacing: 3px">{{ pc.code }}</strong>
            <span class="muted" style="font-size: var(--fs-xs)">已用 {{ pc.uses }}/{{ pc.maxUses || '∞' }}</span>
          </div>
          <div class="row">
            <button class="btn btn--sm" type="button" @click="copyText(pc.code).then(() => toast.success('已复制取件码'))">复制</button>
            <button class="btn btn--sm btn--danger" type="button" @click="delPickup(pc.code)">删除</button>
          </div>
        </div>
      </div>
    </Modal>
  </AppShell>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import { Perm, type PickupCode, type Share } from '../api/types'
import AppShell from '../components/AppShell.vue'
import Modal from '../components/Modal.vue'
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

async function toggleShareStatus(sh: Share) {
  await api.patch(`/api/shares/${sh.id}`, { status: sh.status === 1 ? 0 : 1 })
  await load()
}

async function delShare(id: string) {
  if (!window.confirm('确认删除该分享？')) return
  await api.del(`/api/shares/${id}`)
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
