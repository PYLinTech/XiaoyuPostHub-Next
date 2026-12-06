<template>
  <AdminLayout>
    <div class="grid grid-cols-1 gap-5 lg:grid-cols-2">
      <div class="space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">收信域名与用户组授权</h3>
        <form class="flex items-center gap-2" @submit.prevent="addDomain">
          <FwbInput v-model="newDomain" placeholder="例如 pylin.cn" class="flex-1" required />
          <FwbButton color="blue" type="submit">添加域名</FwbButton>
        </form>

        <div class="space-y-2">
          <div
            v-for="d in domains"
            :key="d.domain"
            class="flex items-center justify-between rounded-lg border border-gray-200 px-3.5 py-2 dark:border-gray-700"
          >
            <strong class="font-mono text-sm text-gray-900 dark:text-white">{{ d.domain }}</strong>
            <FwbButton size="xs" color="red" @click="delDomain(d.domain)">删除</FwbButton>
          </div>
        </div>

        <hr class="border-gray-200 dark:border-gray-800" />

        <h4 class="text-sm font-semibold text-gray-800 dark:text-gray-200">用户组可用域名矩阵</h4>
        <form class="flex flex-wrap items-center gap-2" @submit.prevent="setGroupDomain">
          <FwbSelect v-model="gdForm.groupName" :options="groupOptions" class="flex-1" />
          <FwbSelect v-model="gdForm.domain" :options="domainOptions" class="flex-1" />
          <FwbButton size="sm" color="blue" type="submit">授权</FwbButton>
        </form>
        <div class="space-y-1.5">
          <div
            v-for="gd in groupDomains"
            :key="gd.groupName + gd.domain"
            class="flex items-center justify-between rounded-lg bg-gray-50 px-3 py-2 text-xs dark:bg-gray-800/60"
          >
            <span>
              <strong>{{ gd.groupName }}</strong> → <code class="font-mono">{{ gd.domain }}</code>
            </span>
            <FwbButton size="xs" :color="gd.receiveEnabled ? 'green' : 'yellow'" @click="toggleGroupDomain(gd)">
              {{ gd.receiveEnabled ? '允许收信' : '已暂停' }}
            </FwbButton>
          </div>
        </div>
      </div>

      <div class="space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">邮箱地址管控 & 解绑审核</h3>

        <div>
          <div class="mb-2 text-xs font-semibold text-gray-500">待审核解绑申请 ({{ pendingUnbinds.length }})</div>
          <div v-if="pendingUnbinds.length === 0" class="rounded-lg bg-gray-50 py-4 text-center text-xs text-gray-500 dark:bg-gray-800/50">
            暂无待审核申请
          </div>
          <div v-else class="space-y-2">
            <div
              v-for="u in pendingUnbinds"
              :key="u.id"
              class="flex items-center justify-between gap-2 rounded-lg border border-gray-200 p-3 dark:border-gray-700"
            >
              <div>
                <div class="font-mono text-sm font-medium">{{ u.address }}</div>
                <div class="text-xs text-gray-500">原因：{{ u.reason || '-' }}</div>
              </div>
              <div class="flex gap-1.5">
                <FwbButton size="xs" color="green" @click="reviewUnbind(u.id, true)">同意</FwbButton>
                <FwbButton size="xs" color="red" @click="reviewUnbind(u.id, false)">驳回</FwbButton>
              </div>
            </div>
          </div>
        </div>

        <div>
          <div class="mb-2 text-xs font-semibold text-gray-500">全部绑定地址 ({{ addresses.length }})</div>
          <div class="thin-scroll max-h-72 space-y-2 overflow-y-auto">
            <div
              v-for="a in addresses"
              :key="a.address"
              class="flex items-center justify-between rounded-lg border border-gray-100 px-3 py-2 text-xs dark:border-gray-800"
            >
              <span class="font-mono text-gray-800 dark:text-gray-200">{{ a.address }} (#{{ a.userId }})</span>
              <div class="flex items-center gap-1.5">
                <FwbButton size="xs" color="alternative" @click="addrAction(a.address, a.status === 'active' ? 'freeze' : 'active')">
                  {{ a.status === 'active' ? '冻结' : '解冻' }}
                </FwbButton>
                <FwbButton size="xs" color="red" @click="confirmDeleteAddr(a.address)">解绑</FwbButton>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbButton, FwbInput, FwbSelect } from 'flowbite-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { GroupWithQuotas, MailAddress, MailUnbindRequest } from '../../api/types'
import { confirmDialog } from '../../stores/dialog'
import { toast } from '../../stores/toast'
import AdminLayout from './AdminLayout.vue'

interface DomainRow { domain: string }
interface GroupDomainRow { groupName: string; domain: string; receiveEnabled: boolean }

const domains = ref<DomainRow[]>([])
const groups = ref<GroupWithQuotas[]>([])
const groupDomains = ref<GroupDomainRow[]>([])
const addresses = ref<MailAddress[]>([])
const unbinds = ref<MailUnbindRequest[]>([])
const newDomain = ref('')
const gdForm = reactive({ groupName: 'normal', domain: '' })

const pendingUnbinds = computed(() => unbinds.value.filter((u) => u.status === 'pending'))
const groupOptions = computed(() => groups.value.map((g) => ({ name: g.Name, value: g.Name })))
const domainOptions = computed(() => domains.value.map((d) => ({ name: d.domain, value: d.domain })))

async function loadAll() {
  const [ds, gs, gds, addrs, ubs] = await Promise.all([
    api.get<DomainRow[]>('/api/admin/mail/domains').catch(() => []),
    api.get<GroupWithQuotas[]>('/api/admin/groups').catch(() => []),
    api.get<GroupDomainRow[]>('/api/admin/mail/group-domains').catch(() => []),
    api.get<MailAddress[]>('/api/admin/mail/addresses').catch(() => []),
    api.get<MailUnbindRequest[]>('/api/admin/mail/unbind-requests').catch(() => []),
  ])
  domains.value = ds || []
  groups.value = gs || []
  groupDomains.value = gds || []
  addresses.value = addrs || []
  unbinds.value = ubs || []
  if (!gdForm.domain && domains.value.length > 0) gdForm.domain = domains.value[0].domain
}

async function addDomain() {
  await api.post('/api/admin/mail/domains', { domain: newDomain.value })
  newDomain.value = ''
  toast.success('域名已添加')
  await loadAll()
}

async function delDomain(d: string) {
  const ok = await confirmDialog({
    title: '删除收信域名',
    message: `确定删除域名「${d}」吗？（已绑定地址需先清空）`,
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
  try {
    await api.del(`/api/admin/mail/domains/${encodeURIComponent(d)}`)
    await loadAll()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '删除失败')
  }
}

async function setGroupDomain() {
  await api.put('/api/admin/mail/group-domains', { ...gdForm, receiveEnabled: true })
  toast.success('已授权')
  await loadAll()
}

async function toggleGroupDomain(gd: GroupDomainRow) {
  await api.put('/api/admin/mail/group-domains', {
    groupName: gd.groupName,
    domain: gd.domain,
    receiveEnabled: !gd.receiveEnabled,
  })
  await loadAll()
}

async function addrAction(address: string, action: string) {
  await api.patch('/api/admin/mail/addresses', { address, action })
  await loadAll()
}

async function confirmDeleteAddr(address: string) {
  const ok = await confirmDialog({
    title: '强制解绑邮箱地址',
    message: `确定解除「${address}」的绑定吗？外部发信人后续将收到拒信。`,
    confirmText: '确认解绑',
    danger: true,
  })
  if (ok) await addrAction(address, 'delete')
}

async function reviewUnbind(id: number, approve: boolean) {
  await api.post(`/api/admin/mail/unbind-requests/${id}/review`, { approve, note: '' })
  toast.success(approve ? '已批准解绑' : '已驳回')
  await loadAll()
}

onMounted(loadAll)
</script>
