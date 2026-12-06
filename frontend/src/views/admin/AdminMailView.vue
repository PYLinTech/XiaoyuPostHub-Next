<template>
  <AdminLayout>
    <div class="grid-2">
      <div class="card card--pad stack">
        <h3 style="margin: 0; font-size: var(--fs-md)">收信域名与组权限</h3>
        <form class="row" @submit.prevent="addDomain">
          <input v-model="newDomain" class="input" required placeholder="例如 pylin.cn" />
          <button class="btn btn--primary" type="submit">添加域名</button>
        </form>
        <div v-for="d in domains" :key="d.domain" class="row--between card" style="padding: 8px 12px">
          <strong class="mono">{{ d.domain }}</strong>
          <button class="btn btn--sm btn--danger" type="button" @click="delDomain(d.domain)">删除</button>
        </div>

        <h4 style="margin: 8px 0 0; font-size: var(--fs-sm)">授予用户组收信域名</h4>
        <form class="row" @submit.prevent="setGroupDomain">
          <select v-model="gdForm.groupName" class="select">
            <option v-for="g in groups" :key="g.Name" :value="g.Name">{{ g.Name }}</option>
          </select>
          <select v-model="gdForm.domain" class="select">
            <option v-for="d in domains" :key="d.domain" :value="d.domain">{{ d.domain }}</option>
          </select>
          <button class="btn btn--primary btn--sm" type="submit">授权</button>
        </form>
        <div v-for="gd in groupDomains" :key="gd.groupName + gd.domain" class="row--between" style="font-size: var(--fs-xs)">
          <span><strong>{{ gd.groupName }}</strong> → <code class="mono">{{ gd.domain }}</code></span>
          <button class="btn btn--sm" type="button" @click="toggleGroupDomain(gd)">
            {{ gd.receiveEnabled ? '允许收信' : '已暂停' }}
          </button>
        </div>
      </div>

      <div class="card card--pad stack">
        <h3 style="margin: 0; font-size: var(--fs-md)">邮箱地址管控 & 解绑审核</h3>
        <div class="field__label">待处理解绑申请 ({{ pendingUnbinds.length }})</div>
        <div v-for="u in pendingUnbinds" :key="u.id" class="row--between card" style="padding: 8px 12px">
          <div>
            <div class="mono">{{ u.address }}</div>
            <div class="muted" style="font-size: 11px">原因：{{ u.reason || '-' }}</div>
          </div>
          <div class="row">
            <button class="btn btn--sm btn--primary" type="button" @click="reviewUnbind(u.id, true)">同意</button>
            <button class="btn btn--sm btn--danger" type="button" @click="reviewUnbind(u.id, false)">驳回</button>
          </div>
        </div>

        <div class="field__label">全部绑定地址 ({{ addresses.length }})</div>
        <div style="max-height: 260px; overflow-y: auto" class="stack--sm">
          <div v-for="a in addresses" :key="a.address" class="row--between" style="font-size: var(--fs-xs); padding: 4px 0">
            <span class="mono">{{ a.address }} (#{{ a.userId }})</span>
            <div class="row">
              <button class="btn btn--sm" type="button" @click="addrAction(a.address, a.status === 'active' ? 'freeze' : 'active')">
                {{ a.status === 'active' ? '冻结' : '解冻' }}
              </button>
              <button class="btn btn--sm btn--danger" type="button" @click="addrAction(a.address, 'delete')">解绑</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { GroupWithQuotas, MailAddress, MailUnbindRequest } from '../../api/types'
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

async function reviewUnbind(id: number, approve: boolean) {
  await api.post(`/api/admin/mail/unbind-requests/${id}/review`, { approve, note: '' })
  toast.success(approve ? '已批准解绑' : '已驳回')
  await loadAll()
}

onMounted(loadAll)
</script>
