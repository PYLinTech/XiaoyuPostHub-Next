<template>
  <AdminLayout>
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden">
      <!-- 单层 52px 命令栏：内联 Tab 切换 + 搜索 + 新建按钮 -->
      <header class="flex h-13 shrink-0 items-center justify-between gap-3 border-b border-gray-200 px-4 dark:border-gray-800">
        <div class="flex items-center gap-1 rounded-lg bg-gray-100 p-0.5 dark:bg-gray-800">
          <button
            type="button"
            class="rounded-md px-3 py-1 text-xs font-medium transition-colors"
            :class="tab === 'users' ? 'bg-white text-gray-900 shadow-2xs dark:bg-gray-700 dark:text-white' : 'text-gray-600 hover:text-gray-900 dark:text-gray-400'"
            @click="tab = 'users'"
          >
            账号管理 ({{ users.length }})
          </button>
          <button
            type="button"
            class="rounded-md px-3 py-1 text-xs font-medium transition-colors"
            :class="tab === 'groups' ? 'bg-white text-gray-900 shadow-2xs dark:bg-gray-700 dark:text-white' : 'text-gray-600 hover:text-gray-900 dark:text-gray-400'"
            @click="tab = 'groups'"
          >
            用户组与配额 ({{ groups.length }})
          </button>
        </div>

        <div class="flex items-center gap-2">
          <template v-if="tab === 'users'">
            <div class="w-44 sm:w-56">
              <FwbInput v-model="userQ" size="sm" placeholder="搜索账号/昵称..." @keydown.enter="loadUsers" />
            </div>
            <FwbButton size="xs" color="blue" @click="createUserOpen = true">新建用户</FwbButton>
          </template>
          <template v-else>
            <FwbButton size="xs" color="blue" @click="openGroupEditor()">新建用户组</FwbButton>
          </template>
        </div>
      </header>

      <div class="thin-scroll flex-1 overflow-auto">
        <!-- 账号表格 -->
        <table v-if="tab === 'users'" class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">ID / 账号</th>
              <th class="px-3 py-2.5">昵称</th>
              <th class="px-3 py-2.5">所属用户组</th>
              <th class="px-3 py-2.5">网盘 / 邮件占用</th>
              <th class="px-3 py-2.5">状态</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="u in users" :key="u.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2 font-medium text-gray-900 dark:text-white">#{{ u.id }} {{ u.account }}</td>
              <td class="px-3 py-2">{{ u.displayName }}</td>
              <td class="px-3 py-2">
                <FwbSelect
                  size="sm"
                  :model-value="u.groupName"
                  :options="groupSelectOptions"
                  class="w-40"
                  @update:model-value="changeUserGroup(u, String($event))"
                />
              </td>
              <td class="px-3 py-2 text-xs text-gray-500">{{ formatBytes(u.storageUsed) }} / {{ formatBytes(u.mailStorageUsed) }}</td>
              <td class="px-3 py-2">
                <FwbBadge :type="u.status === 1 ? 'green' : 'red'">{{ u.status === 1 ? '正常' : '禁用' }}</FwbBadge>
              </td>
              <td class="px-4 py-2 text-right">
                <div class="inline-flex gap-1.5">
                  <FwbButton size="xs" color="alternative" @click="resetUserPwd(u)">重设密码</FwbButton>
                  <FwbButton size="xs" :color="u.status === 1 ? 'red' : 'green'" @click="toggleUserStatus(u)">
                    {{ u.status === 1 ? '禁用' : '启用' }}
                  </FwbButton>
                </div>
              </td>
            </tr>
          </tbody>
        </table>

        <!-- 用户组表格（告别 2 列嵌套卡片，全宽扁平展示） -->
        <table v-else class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">用户组</th>
              <th class="px-3 py-2.5">默认写入存储池</th>
              <th class="px-3 py-2.5">网盘额度</th>
              <th class="px-3 py-2.5">日 / 月流量</th>
              <th class="px-3 py-2.5">邮箱额度</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="g in groups" :key="g.Name" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2.5">
                <strong class="text-gray-900 dark:text-white">{{ g.DisplayName }}</strong>
                <span class="ml-1.5 font-mono text-xs text-gray-400">({{ g.Name }})</span>
              </td>
              <td class="px-3 py-2.5">
                <FwbBadge type="default" size="xs">{{ g.DefaultStorageID || '跟随站点默认' }}</FwbBadge>
              </td>
              <td class="px-3 py-2.5 text-xs text-gray-600 dark:text-gray-400">{{ formatQuota(g.quotas?.storage) }}</td>
              <td class="px-3 py-2.5 text-xs text-gray-600 dark:text-gray-400">
                {{ formatQuota(g.quotas?.traffic_daily) }} / {{ formatQuota(g.quotas?.traffic_monthly) }}
              </td>
              <td class="px-3 py-2.5 text-xs text-gray-600 dark:text-gray-400">{{ formatQuota(g.quotas?.mail_storage) }}</td>
              <td class="px-4 py-2.5 text-right">
                <FwbButton size="xs" color="blue" outline @click="openGroupEditor(g)">编辑权限与配额</FwbButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <FwbModal v-if="createUserOpen" size="md" @close="createUserOpen = false">
      <template #header><div class="text-base font-semibold">新建用户</div></template>
      <template #body>
        <form id="create-user-form" class="space-y-3" @submit.prevent="submitCreateUser">
          <FwbInput v-model="newUser.account" label="账号" required />
          <FwbInput v-model="newUser.displayName" label="显示名称" />
          <FwbInput v-model="newUser.password" label="密码（至少 8 位）" type="password" minlength="8" required />
          <FwbSelect v-model="newUser.groupName" label="用户组" :options="groupSelectOptions" />
        </form>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <FwbButton color="alternative" @click="createUserOpen = false">取消</FwbButton>
          <FwbButton color="blue" type="submit" form="create-user-form">创建</FwbButton>
        </div>
      </template>
    </FwbModal>

    <FwbModal v-if="groupModalOpen" size="3xl" @close="groupModalOpen = false">
      <template #header><div class="text-base font-semibold">编辑用户组</div></template>
      <template #body>
        <form id="edit-group-form" class="space-y-4" @submit.prevent="saveGroup">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <FwbInput v-model="gForm.Name" label="组标识（英文）" required />
            <FwbInput v-model="gForm.DisplayName" label="显示名称" required />
            <FwbSelect v-model="gForm.DefaultStorageID" label="默认写入存储池" :options="storageSelectOptions" />
          </div>
          <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <FwbInput v-model.number="qMiB.storage" label="网盘 (MiB, -1不限)" type="number" />
            <FwbInput v-model.number="qMiB.traffic_daily" label="日流量 (MiB, -1不限)" type="number" />
            <FwbInput v-model.number="qMiB.traffic_monthly" label="月流量 (MiB, -1不限)" type="number" />
            <FwbInput v-model.number="qMiB.mail_storage" label="邮箱 (MiB, -1不限)" type="number" />
          </div>
          <div>
            <div class="mb-2 text-xs font-semibold text-gray-600 dark:text-gray-400">权限矩阵</div>
            <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
              <FwbCheckbox
                v-for="pl in PermLabels"
                :key="pl.key"
                :model-value="hasPermMask(gForm.Permissions, pl.bit)"
                :label="pl.label"
                @update:model-value="toggleGroupPerm(pl.bit)"
              />
            </div>
          </div>
        </form>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <FwbButton color="alternative" @click="groupModalOpen = false">取消</FwbButton>
          <FwbButton color="blue" type="submit" form="edit-group-form">保存用户组</FwbButton>
        </div>
      </template>
    </FwbModal>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbCheckbox, FwbInput, FwbModal, FwbSelect } from 'flowbite-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import { hasPermMask, PermLabels, type GroupWithQuotas, type PublicUser, type StoragePoolView } from '../../api/types'
import { promptDialog } from '../../stores/dialog'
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

const groupSelectOptions = computed(() => groups.value.map((g) => ({ name: `${g.DisplayName} (${g.Name})`, value: g.Name })))
const storageSelectOptions = computed(() => [
  { name: '跟随站点默认池', value: '' },
  ...pools.value.map((p) => ({ name: `${p.name} (${p.driver})`, value: p.id })),
])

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
  const pwd = await promptDialog({
    title: `重设 ${u.account} 密码`,
    label: '新密码（至少 8 位）',
    inputType: 'password',
    placeholder: '输入新密码',
  })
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
