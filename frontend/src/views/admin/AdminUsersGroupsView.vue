<template>
  <AdminLayout>
    <div class="row" style="margin-bottom: var(--sp-3)">
      <button class="btn btn--sm" :class="{ 'btn--primary': tab === 'users' }" type="button" @click="tab = 'users'">账号管理</button>
      <button class="btn btn--sm" :class="{ 'btn--primary': tab === 'groups' }" type="button" @click="tab = 'groups'">用户组与配额</button>
    </div>

    <div v-if="tab === 'users'" class="card card--pad stack">
      <div class="row--between">
        <input v-model="userQ" class="input input--sm" style="max-width: 240px" placeholder="搜索账号/昵称..." @keydown.enter="loadUsers" />
        <button class="btn btn--sm btn--primary" type="button" @click="createUserOpen = true">新建用户</button>
      </div>
      <table class="file-table">
        <thead>
          <tr>
            <th>ID / 账号</th>
            <th>昵称</th>
            <th>用户组</th>
            <th>用量（网盘 / 邮件）</th>
            <th>状态</th>
            <th style="text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="u in users" :key="u.id" class="file-row">
            <td><strong>#{{ u.id }}</strong> {{ u.account }}</td>
            <td>{{ u.displayName }}</td>
            <td>
              <select :value="u.groupName" class="select select--sm" style="width: 110px" @change="changeUserGroup(u, ($event.target as HTMLSelectElement).value)">
                <option v-for="g in groups" :key="g.Name" :value="g.Name">{{ g.DisplayName }} ({{ g.Name }})</option>
              </select>
            </td>
            <td class="muted" style="font-size: var(--fs-xs)">{{ formatBytes(u.storageUsed) }} / {{ formatBytes(u.mailStorageUsed) }}</td>
            <td>
              <span class="badge" :class="u.status === 1 ? 'badge--success' : 'badge--danger'">{{ u.status === 1 ? '正常' : '禁用' }}</span>
            </td>
            <td>
              <div class="row" style="justify-content: flex-end">
                <button class="btn btn--sm" type="button" @click="resetUserPwd(u)">改密</button>
                <button class="btn btn--sm" type="button" @click="toggleUserStatus(u)">{{ u.status === 1 ? '禁用' : '启用' }}</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-else class="stack">
      <div class="row" style="justify-content: flex-end">
        <button class="btn btn--sm btn--primary" type="button" @click="openGroupEditor()">新建用户组</button>
      </div>
      <div class="grid-2">
        <div v-for="g in groups" :key="g.Name" class="card card--pad stack--sm">
          <div class="row--between">
            <div>
              <strong>{{ g.DisplayName }}</strong>
              <span class="mono muted" style="margin-left: 6px">({{ g.Name }})</span>
            </div>
            <button class="btn btn--sm" type="button" @click="openGroupEditor(g)">编辑权限与配额</button>
          </div>
          <div class="muted" style="font-size: var(--fs-xs)">
            默认写入存储池：<code>{{ g.DefaultStorageID || '跟随站点默认' }}</code>
          </div>
          <div class="row--wrap muted" style="font-size: 11px">
            <span>存储上限: {{ formatQuota(g.quotas?.storage) }}</span>
            <span>日流量: {{ formatQuota(g.quotas?.traffic_daily) }}</span>
            <span>月流量: {{ formatQuota(g.quotas?.traffic_monthly) }}</span>
            <span>邮箱配额: {{ formatQuota(g.quotas?.mail_storage) }}</span>
          </div>
        </div>
      </div>
    </div>

    <Modal :open="createUserOpen" title="新建用户" @close="createUserOpen = false">
      <form class="stack" @submit.prevent="submitCreateUser">
        <input v-model="newUser.account" class="input" required placeholder="账号" />
        <input v-model="newUser.displayName" class="input" placeholder="显示名称" />
        <input v-model="newUser.password" class="input" type="password" minlength="8" required placeholder="密码 (至少 8 位)" />
        <select v-model="newUser.groupName" class="select">
          <option v-for="g in groups" :key="g.Name" :value="g.Name">{{ g.DisplayName }} ({{ g.Name }})</option>
        </select>
        <button class="btn btn--primary" type="submit">创建用户</button>
      </form>
    </Modal>

    <Modal :open="groupModalOpen" title="编辑用户组" wide @close="groupModalOpen = false">
      <form class="stack" @submit.prevent="saveGroup">
        <div class="grid-3">
          <div class="field">
            <label class="field__label">组标识（英文）</label>
            <input v-model="gForm.Name" class="input mono" required />
          </div>
          <div class="field">
            <label class="field__label">显示名称</label>
            <input v-model="gForm.DisplayName" class="input" required />
          </div>
          <div class="field">
            <label class="field__label">默认写入存储池</label>
            <select v-model="gForm.DefaultStorageID" class="select">
              <option value="">跟随站点默认池</option>
              <option v-for="p in pools" :key="p.id" :value="p.id">{{ p.name }} ({{ p.driver }})</option>
            </select>
          </div>
        </div>

        <div class="grid-4">
          <div class="field"><label class="field__label">网盘空间 (MiB, -1不限)</label><input v-model.number="qMiB.storage" class="input" type="number" /></div>
          <div class="field"><label class="field__label">日流量 (MiB, -1不限)</label><input v-model.number="qMiB.traffic_daily" class="input" type="number" /></div>
          <div class="field"><label class="field__label">月流量 (MiB, -1不限)</label><input v-model.number="qMiB.traffic_monthly" class="input" type="number" /></div>
          <div class="field"><label class="field__label">邮箱空间 (MiB, -1不限)</label><input v-model.number="qMiB.mail_storage" class="input" type="number" /></div>
        </div>

        <div class="field">
          <label class="field__label">权限矩阵</label>
          <div class="grid-3">
            <label v-for="pl in PermLabels" :key="pl.key" class="check">
              <input type="checkbox" :checked="hasPermMask(gForm.Permissions, pl.bit)" @change="toggleGroupPerm(pl.bit)" />
              <span style="font-size: var(--fs-xs)">{{ pl.label }}</span>
            </label>
          </div>
        </div>

        <div class="row" style="justify-content: flex-end">
          <button class="btn" type="button" @click="groupModalOpen = false">取消</button>
          <button class="btn btn--primary" type="submit">保存用户组</button>
        </div>
      </form>
    </Modal>
  </AdminLayout>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import { hasPermMask, PermLabels, type GroupWithQuotas, type PublicUser, type StoragePoolView } from '../../api/types'
import Modal from '../../components/Modal.vue'
import { toast } from '../../stores/toast'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

const tab = ref<'users' | 'groups'>('users')
const userQ = ref('')
const users = ref<PublicUser[]>([])
const groups = ref<GroupWithQuotas[]>([])
const pools = ref<StoragePoolView[]>([])

const createUserOpen = ref(false)
const newUser = reactive({ account: '', displayName: '', password: '', groupName: 'normal' })

const groupModalOpen = ref(false)
const gForm = reactive<GroupWithQuotas>({
  Name: '',
  DisplayName: '',
  Permissions: 0,
  PermissionExt: '',
  Priority: 100,
  DefaultStorageID: '',
  quotas: {},
})
const qMiB = reactive({ storage: -1, traffic_daily: -1, traffic_monthly: -1, mail_storage: -1 })

function formatQuota(v?: number): string {
  if (v === undefined || v < 0) return '不限'
  return formatBytes(v)
}

async function loadUsers() {
  const res = await api.get<{ items: PublicUser[] }>(`/api/admin/users?q=${encodeURIComponent(userQ.value)}&limit=100`)
  users.value = res.items || []
}

async function loadAll() {
  const [gs, ps] = await Promise.all([
    api.get<GroupWithQuotas[]>('/api/admin/groups').catch(() => []),
    api.get<StoragePoolView[]>('/api/admin/storages').catch(() => []),
  ])
  groups.value = gs || []
  pools.value = ps || []
  await loadUsers()
}

async function submitCreateUser() {
  try {
    await api.post('/api/admin/users', newUser)
    createUserOpen.value = false
    toast.success('用户已创建')
    await loadUsers()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建失败')
  }
}

async function changeUserGroup(u: PublicUser, groupName: string) {
  await api.patch(`/api/admin/users/${u.id}`, { groupName })
  toast.success('用户组已变更')
  await loadUsers()
}

async function toggleUserStatus(u: PublicUser) {
  await api.patch(`/api/admin/users/${u.id}`, { status: u.status === 1 ? 0 : 1 })
  await loadUsers()
}

async function resetUserPwd(u: PublicUser) {
  const pwd = window.prompt(`为 ${u.account} 设置新密码（至少 8 位）`)
  if (!pwd) return
  try {
    await api.patch(`/api/admin/users/${u.id}`, { password: pwd })
    toast.success('密码已重置')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '重置失败')
  }
}

function toMiB(v?: number): number {
  if (v === undefined || v < 0) return -1
  return Math.round(v / (1024 * 1024))
}
function fromMiB(v: number): number {
  if (v < 0) return -1
  return Math.round(v) * 1024 * 1024
}

function openGroupEditor(g?: GroupWithQuotas) {
  if (g) {
    Object.assign(gForm, g)
    qMiB.storage = toMiB(g.quotas?.storage)
    qMiB.traffic_daily = toMiB(g.quotas?.traffic_daily)
    qMiB.traffic_monthly = toMiB(g.quotas?.traffic_monthly)
    qMiB.mail_storage = toMiB(g.quotas?.mail_storage)
  } else {
    Object.assign(gForm, { Name: '', DisplayName: '', Permissions: 0, PermissionExt: '', Priority: 100, DefaultStorageID: '', quotas: {} })
    qMiB.storage = 1024
    qMiB.traffic_daily = -1
    qMiB.traffic_monthly = -1
    qMiB.mail_storage = 512
  }
  groupModalOpen.value = true
}

function toggleGroupPerm(bit: bigint) {
  const cur = BigInt(gForm.Permissions || 0)
  gForm.Permissions = Number((cur & bit) !== 0n ? cur ^ bit : cur | bit)
}

async function saveGroup() {
  try {
    gForm.quotas = {
      storage: fromMiB(qMiB.storage),
      traffic_daily: fromMiB(qMiB.traffic_daily),
      traffic_monthly: fromMiB(qMiB.traffic_monthly),
      mail_storage: fromMiB(qMiB.mail_storage),
    }
    await api.put(`/api/admin/groups/${encodeURIComponent(gForm.Name)}`, gForm)
    groupModalOpen.value = false
    toast.success('用户组已保存')
    await loadAll()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '保存失败')
  }
}

onMounted(loadAll)
</script>
