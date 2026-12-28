<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api } from '@/api/client'
import {
  Perm,
  type GroupWithQuotas,
  type PublicUserView,
  type StoragePoolView,
} from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import SizeUnitInput, { type UnitOption } from '@/components/ui/SizeUnitInput.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { validateAccount, validatePassword } from '@/lib/credentials'
import { formatBytes, formatRelative } from '@/lib/format'
import {
  ADMIN_PERM_MASK,
  canManageGroup,
  canManageUser,
  GroupLevel,
  isAdminPermBit,
  isBuiltinGroup,
  pickDefaultGroupName,
  type GroupActorContext,
} from '@/lib/groups'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { refreshProfile, useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type Tab = 'users' | 'groups'

const PERM_GROUPS = [
  {
    title: '网盘与分享',
    items: [
      { bit: Perm.Upload, label: '上传文件' },
      { bit: Perm.Download, label: '下载文件' },
      { bit: Perm.Preview, label: '在线预览' },
      { bit: Perm.ManageOwnNodes, label: '管理目录与回收站' },
      { bit: Perm.Share, label: '创建分享' },
      { bit: Perm.Pickup, label: '使用/签发取件码' },
      { bit: Perm.DirectLink, label: '创建直链' },
      { bit: Perm.API, label: '创建 API 密钥' },
      { bit: Perm.BypassQuota, label: '免除空间与流量配额' },
    ],
  },
  {
    title: '邮箱能力',
    items: [{ bit: Perm.MailAccess, label: '启用邮箱与收信' }],
  },
  {
    title: '管理中心权限',
    items: [
      { bit: Perm.AdminFiles, label: '文件池与回收站' },
      { bit: Perm.AdminUsers, label: '用户管理' },
      { bit: Perm.AdminGroups, label: '用户组管理' },
      { bit: Perm.AdminStorage, label: '存储池管理' },
      { bit: Perm.AdminMail, label: '全局邮箱管理' },
      { bit: Perm.AdminUnbind, label: '解绑审批' },
      { bit: Perm.AdminInvites, label: '邀请码管理' },
      { bit: Perm.AdminAnnouncements, label: '公告管理' },
      { bit: Perm.AdminAudit, label: '审计日志' },
      { bit: Perm.AdminSystem, label: '概览 / 设置 / 流量 / 数据库' },
    ],
  },
] as const

const QUOTA_METRICS = [
  { key: 'storage', label: '网盘存储配额' },
  { key: 'mail_storage', label: '邮件存储配额' },
  { key: 'traffic_daily', label: '每日下行流量' },
  { key: 'traffic_monthly', label: '每月下行流量' },
  { key: 'direct_traffic_monthly', label: '直链每月流量' },
] as const

const UNIT_BYTES = {
  B: 1,
  KB: 1024,
  MB: 1024 ** 2,
  GB: 1024 ** 3,
  TB: 1024 ** 4,
} as const
type QuotaUnit = keyof typeof UNIT_BYTES | 'unlimited'

const QUOTA_UNITS: UnitOption[] = [
  { value: 'unlimited', label: '不限制', unlimited: true },
  { value: 'B', label: 'B' },
  { value: 'KB', label: 'KB' },
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
  { value: 'TB', label: 'TB' },
]

function decodeQuotaBytes(raw: number | null | undefined): { unit: QuotaUnit; amount: string } {
  if (raw === null || raw === undefined) return { unit: 'unlimited', amount: '' }
  if (raw <= 0) return { unit: 'B', amount: '0' }
  const units: Array<keyof typeof UNIT_BYTES> = ['TB', 'GB', 'MB', 'KB', 'B']
  for (const unit of units) {
    const scale = UNIT_BYTES[unit]
    if (raw % scale === 0) {
      return { unit, amount: String(raw / scale) }
    }
  }
  return { unit: 'B', amount: String(raw) }
}

const session = useSession()
const toasts = useToasts()

const canUsers = computed(() => session.can(Perm.AdminUsers))
const canGroups = computed(() => session.can(Perm.AdminGroups))
const tab = ref<Tab>(canUsers.value ? 'users' : 'groups')

// ---------------------------------------------------------------- 用户列表

const usersGate = createRequestGate()
const users = ref<PublicUserView[]>([])
const usersTotal = ref(0)
const usersLoading = ref(false)
const userQuery = ref('')
const userOffset = ref(0)
const userLimit = 50

const groupsGate = createRequestGate()
const groups = ref<GroupWithQuotas[]>([])
const groupsLoading = ref(false)
const storagePools = ref<StoragePoolView[]>([])

const actorCtx = computed<GroupActorContext>(() => ({
  id: session.state.user?.id,
  groupName: session.state.user?.groupName,
  groupPriority:
    session.state.user?.groupPriority ??
    (session.state.user?.groupName === 'admin' ? GroupLevel.Admin : 0),
  permissions: session.state.permissions,
}))

const isTopAdmin = computed(() => session.state.user?.groupName === 'admin')

const maxEditableGroupLevel = computed(() =>
  isTopAdmin.value ? GroupLevel.MaxCustom : Math.max(0, (actorCtx.value.groupPriority ?? 0) - 1),
)

const canCreateGroup = computed(() => maxEditableGroupLevel.value >= GroupLevel.MinCustom)

function canEditGroup(g: GroupWithQuotas): boolean {
  return canManageGroup(actorCtx.value, g)
}

function canDeleteGroup(g: GroupWithQuotas): boolean {
  return !isBuiltinGroup(g.Name) && canManageGroup(actorCtx.value, g)
}

function canEditUser(u: PublicUserView): boolean {
  return canManageUser(actorCtx.value, u)
}

function isSelfUser(u: PublicUserView): boolean {
  return session.state.user?.id !== undefined && u.id === session.state.user.id
}

const assignableGroups = computed(() =>
  groups.value.filter((g) => g.Name !== 'guest' && canManageGroup(actorCtx.value, g)),
)

const groupOptions = computed<SelectOption[]>(() =>
  assignableGroups.value.map((g) => ({
    value: g.Name,
    label: `${g.DisplayName || g.Name} (${g.Name} · Lv.${g.Priority})`,
  })),
)

const userStatusOptions: SelectOption[] = [
  { value: '1', label: '正常启用' },
  { value: '0', label: '已禁用' },
]

const storageOptions = computed<SelectOption[]>(() => [
  { value: '', label: '跟随系统默认存储池' },
  ...storagePools.value.map((s) => ({ value: s.id, label: `${s.name} (${s.driver})` })),
])

function avatarChar(u: PublicUserView): string {
  return Array.from(u.displayName || u.account || '?')[0].toUpperCase()
}

async function loadUsers(): Promise<void> {
  if (!canUsers.value) return
  const token = usersGate.next()
  usersLoading.value = true
  try {
    const params = new URLSearchParams({
      q: userQuery.value.trim(),
      limit: String(userLimit),
      offset: String(userOffset.value),
    })
    const res = await api.get<{ items: PublicUserView[] | null; total: number }>(
      `/api/admin/users?${params.toString()}`,
    )
    if (!usersGate.isLatest(token)) return
    const items = Array.isArray(res.items) ? res.items : []
    const total = res.total || 0
    if (userOffset.value > 0 && items.length === 0 && total > 0) {
      userOffset.value = Math.max(0, Math.floor((total - 1) / userLimit) * userLimit)
      await loadUsers()
      return
    }
    users.value = items
    usersTotal.value = total
  } catch (err) {
    if (!usersGate.isLatest(token)) return
    logError('admin.users.list', err)
    toasts.error('读取用户列表失败', describeError(err))
  } finally {
    if (usersGate.isLatest(token)) usersLoading.value = false
  }
}

async function loadGroupsAndStorages(): Promise<void> {
  const token = groupsGate.next()
  groupsLoading.value = true
  try {
    const [gRes, sRes] = await Promise.all([
      canGroups.value
        ? api.get<GroupWithQuotas[] | null>('/api/admin/groups')
        : Promise.resolve<GroupWithQuotas[] | null>(null),
      session.can(Perm.AdminStorage)
        ? api.get<StoragePoolView[] | null>('/api/admin/storages')
        : Promise.resolve<StoragePoolView[] | null>(null),
    ])
    if (!groupsGate.isLatest(token)) return
    if (Array.isArray(gRes)) groups.value = gRes
    if (Array.isArray(sRes)) storagePools.value = sRes
  } catch (err) {
    if (!groupsGate.isLatest(token)) return
    logError('admin.groups.list', err)
    if (canGroups.value) toasts.error('读取用户组失败', describeError(err))
  } finally {
    if (groupsGate.isLatest(token)) groupsLoading.value = false
  }
}

function reloadCurrent(): void {
  if (tab.value === 'users') {
    void loadUsers()
  }
  void loadGroupsAndStorages()
}

let searchTimer: number | null = null
watch(userQuery, () => {
  userOffset.value = 0
  if (searchTimer) window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => void loadUsers(), 240)
})

// ---------------------------------------------------------------- 创建 / 编辑用户弹层

const createUserOpen = ref(false)
const createUserBusy = ref(false)
const createUserForm = reactive({
  account: '',
  password: '',
  displayName: '',
  groupName: 'normal',
})

function openCreateUser(): void {
  if (createUserBusy.value) return
  createUserForm.account = ''
  createUserForm.password = ''
  createUserForm.displayName = ''
  createUserForm.groupName = pickDefaultGroupName(assignableGroups.value)
  createUserOpen.value = true
}

async function submitCreateUser(): Promise<void> {
  if (createUserBusy.value) return
  const errMsg =
    validateAccount(createUserForm.account) ||
    validatePassword(createUserForm.password)
  if (errMsg) {
    toasts.error(errMsg)
    return
  }
  createUserBusy.value = true
  try {
    await api.post('/api/admin/users', {
      account: createUserForm.account.trim(),
      password: createUserForm.password,
      displayName: createUserForm.displayName.trim(),
      groupName: createUserForm.groupName,
    })
    createUserOpen.value = false
    toasts.success('用户已创建')
    void loadUsers()
  } catch (err) {
    logError('admin.users.create', err)
    toasts.error('创建用户失败', describeError(err))
  } finally {
    createUserBusy.value = false
  }
}

const editUserOpen = ref(false)
const editingUser = ref<PublicUserView | null>(null)
const editUserBusy = ref(false)
const editUserForm = reactive({
  displayName: '',
  groupName: 'normal',
  status: '1',
  password: '',
})

const isEditingSelf = computed(
  () => editingUser.value !== null && isSelfUser(editingUser.value),
)

function openEditUser(u: PublicUserView): void {
  if (editUserBusy.value || !canEditUser(u)) return
  closeUserMenu()
  editingUser.value = u
  editUserForm.displayName = u.displayName || ''
  editUserForm.groupName = u.groupName
  editUserForm.status = String(u.status)
  editUserForm.password = ''
  editUserOpen.value = true
}

async function submitEditUser(): Promise<void> {
  const u = editingUser.value
  if (!u || editUserBusy.value) return
  if (editUserForm.password) {
    const pwdErr = validatePassword(editUserForm.password)
    if (pwdErr) {
      toasts.error(pwdErr)
      return
    }
  }
  const body: Record<string, unknown> = {
    displayName: editUserForm.displayName.trim(),
  }
  if (!isEditingSelf.value) {
    body.groupName = editUserForm.groupName
    body.status = Number.parseInt(editUserForm.status, 10)
  }
  if (editUserForm.password) {
    body.password = editUserForm.password
  }
  editUserBusy.value = true
  try {
    await api.patch(`/api/admin/users/${u.id}`, body)
    editUserOpen.value = false
    toasts.success('用户信息已保存')
    void loadUsers()
    if (isSelfUser(u)) {
      void refreshProfile()
    }
  } catch (err) {
    logError('admin.users.update', err)
    toasts.error('更新用户失败', describeError(err))
  } finally {
    editUserBusy.value = false
  }
}

const userStatusOpen = ref(false)
const userStatusTarget = ref<PublicUserView | null>(null)
const userStatusBusy = ref(false)

function toggleUserStatus(u: PublicUserView): void {
  if (userStatusBusy.value || !canEditUser(u) || isSelfUser(u)) return
  closeUserMenu()
  userStatusTarget.value = u
  userStatusOpen.value = true
}

async function doToggleUserStatus(): Promise<void> {
  const u = userStatusTarget.value
  if (!u || userStatusBusy.value) return
  const nextStatus = u.status === 1 ? 0 : 1
  userStatusBusy.value = true
  try {
    await api.patch(`/api/admin/users/${u.id}`, { status: nextStatus })
    userStatusOpen.value = false
    userStatusTarget.value = null
    toasts.success(nextStatus === 1 ? `已启用「${u.account}」` : `已禁用「${u.account}」`)
    void loadUsers()
  } catch (err) {
    logError('admin.users.status', err)
    toasts.error('更新用户状态失败', describeError(err))
  } finally {
    userStatusBusy.value = false
  }
}

// ---------------------------------------------------------------- 用户上下文菜单

const {
  menu: userMenu,
  menuEl: userMenuEl,
  close: closeUserMenu,
  openForButton: openMenuForButton,
  openAtEvent: openMenuAtEvent,
} = useContextMenu<{ item: PublicUserView; x: number; y: number }>()

function openUserBtnMenu(item: PublicUserView, event: MouseEvent): void {
  if (!canEditUser(item)) return
  if (userMenu.value?.item.id === item.id) {
    closeUserMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 164)
}

function onUserContextMenu(item: PublicUserView, event: MouseEvent): void {
  if (!canEditUser(item)) return
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

// ---------------------------------------------------------------- 创建 / 编辑 / 删除用户组

const groupModalOpen = ref(false)
const editingGroupName = ref<string | null>(null)
const editingPermExt = ref('')
const groupSaveBusy = ref(false)

interface QuotaFieldState {
  unit: QuotaUnit
  amount: string
}

const groupForm = reactive({
  name: '',
  displayName: '',
  priority: GroupLevel.Normal as number,
  defaultStorageId: '',
  permissions: 0,
  quotas: {
    storage: { unit: 'unlimited', amount: '' } as QuotaFieldState,
    mail_storage: { unit: 'unlimited', amount: '' } as QuotaFieldState,
    traffic_daily: { unit: 'unlimited', amount: '' } as QuotaFieldState,
    traffic_monthly: { unit: 'unlimited', amount: '' } as QuotaFieldState,
    direct_traffic_monthly: { unit: 'unlimited', amount: '' } as QuotaFieldState,
  },
})

const isEditingAdminGroup = computed(() => editingGroupName.value === 'admin')
const isEditingGuestGroup = computed(() => editingGroupName.value === 'guest')
const editableQuotaMetrics = computed(() =>
  isEditingGuestGroup.value
    ? QUOTA_METRICS.filter((m) => m.key !== 'direct_traffic_monthly')
    : QUOTA_METRICS,
)
const groupLevelDisabled = computed(
  () => groupSaveBusy.value || isEditingAdminGroup.value || isEditingGuestGroup.value,
)
const groupLevelMin = computed(() => {
  if (isEditingGuestGroup.value) return GroupLevel.Guest
  if (isEditingAdminGroup.value) return GroupLevel.Admin
  return GroupLevel.MinCustom
})
const groupLevelMax = computed(() => {
  if (isEditingAdminGroup.value) return GroupLevel.Admin
  if (isEditingGuestGroup.value) return GroupLevel.Guest
  return maxEditableGroupLevel.value
})
const groupLevelHint = computed(() => {
  if (isEditingAdminGroup.value) {
    return `固定最高级别（${GroupLevel.Admin}），不可调整`
  }
  if (isEditingGuestGroup.value) {
    return `固定最低级别（${GroupLevel.Guest}），不可调整`
  }
  return `数值越大级别越高，范围 ${GroupLevel.MinCustom}～${maxEditableGroupLevel.value}`
})
const adminPermSectionHint = computed(() => {
  if (isEditingAdminGroup.value) {
    return '系统管理员不可取消管理权限'
  }
  if (isEditingGuestGroup.value) {
    return '访客不可开启管理权限'
  }
  if (!isTopAdmin.value) {
    return '仅可分配自身已有的管理权限'
  }
  return ''
})

function openCreateGroup(): void {
  if (groupSaveBusy.value || !canCreateGroup.value) return
  editingGroupName.value = null
  editingPermExt.value = ''
  groupForm.name = ''
  groupForm.displayName = ''
  groupForm.priority = Math.min(GroupLevel.Normal, maxEditableGroupLevel.value)
  groupForm.defaultStorageId = ''
  groupForm.permissions =
    Perm.Upload | Perm.Download | Perm.Preview | Perm.ManageOwnNodes | Perm.Share | Perm.Pickup
  for (const m of QUOTA_METRICS) {
    groupForm.quotas[m.key].unit = 'unlimited'
    groupForm.quotas[m.key].amount = ''
  }
  groupModalOpen.value = true
}

function openEditGroup(g: GroupWithQuotas): void {
  if (groupSaveBusy.value || !canEditGroup(g)) return
  editingGroupName.value = g.Name
  editingPermExt.value = g.PermissionExt || ''
  groupForm.name = g.Name
  groupForm.displayName = g.DisplayName
  groupForm.priority =
    g.Name === 'admin'
      ? GroupLevel.Admin
      : g.Name === 'guest'
        ? GroupLevel.Guest
        : Math.max(GroupLevel.MinCustom, g.Priority ?? GroupLevel.Normal)
  groupForm.defaultStorageId = g.DefaultStorageID || ''
  groupForm.permissions =
    g.Name === 'admin'
      ? g.Permissions | ADMIN_PERM_MASK
      : g.Name === 'guest'
        ? g.Permissions & ~ADMIN_PERM_MASK
        : g.Permissions
  for (const m of QUOTA_METRICS) {
    const decoded = decodeQuotaBytes(g.quotas?.[m.key])
    groupForm.quotas[m.key].unit = decoded.unit
    groupForm.quotas[m.key].amount = decoded.amount
  }
  groupModalOpen.value = true
}

function hasPermBit(bit: number): boolean {
  return (groupForm.permissions & bit) === bit
}

function isPermDisabled(bit: number): boolean {
  if (groupSaveBusy.value) return true
  if (!isAdminPermBit(bit)) return false
  if (isEditingAdminGroup.value || isEditingGuestGroup.value) return true
  if (!isTopAdmin.value && (session.state.permissions & bit) !== bit) return true
  return false
}

function permDisabledReason(bit: number): string | undefined {
  if (!isAdminPermBit(bit)) return undefined
  if (isEditingAdminGroup.value) return '系统管理员不可取消管理权限'
  if (isEditingGuestGroup.value) return '访客不可开启管理权限'
  if (!isTopAdmin.value && (session.state.permissions & bit) !== bit) {
    return '你当前没有此项管理权限'
  }
  return undefined
}

function togglePermBit(bit: number): void {
  if (isPermDisabled(bit)) return
  groupForm.permissions ^= bit
}

async function submitGroup(): Promise<void> {
  if (groupSaveBusy.value) return
  const gName = (editingGroupName.value ?? groupForm.name).trim()
  if (!gName) {
    toasts.error('请输入用户组标识')
    return
  }
  const priority = Number.isFinite(groupForm.priority) ? Math.floor(groupForm.priority) : Number.NaN
  if (!Number.isFinite(priority) || priority < groupLevelMin.value || priority > groupLevelMax.value) {
    toasts.error(`用户组级别需在 ${groupLevelMin.value}～${groupLevelMax.value} 之间`)
    return
  }
  const quotas: Record<string, number | null> = {}
  for (const m of QUOTA_METRICS) {
    if (isEditingGuestGroup.value && m.key === 'direct_traffic_monthly') {
      quotas[m.key] = null
      continue
    }
    const q = groupForm.quotas[m.key]
    if (q.unit === 'unlimited') {
      quotas[m.key] = null
      continue
    }
    const rawAmt = q.amount.trim()
    const num = Number(rawAmt)
    if (!rawAmt || !Number.isFinite(num) || num < 0) {
      toasts.error(`请填写有效的${m.label}`)
      return
    }
    quotas[m.key] = Math.round(num * UNIT_BYTES[q.unit])
  }
  groupSaveBusy.value = true
  try {
    await api.put(`/api/admin/groups/${encodeURIComponent(gName)}`, {
      Name: gName,
      DisplayName: groupForm.displayName.trim() || gName,
      Permissions: groupForm.permissions,
      PermissionExt: editingPermExt.value,
      Priority: priority,
      DefaultStorageID: groupForm.defaultStorageId,
      quotas,
    })
    groupModalOpen.value = false
    toasts.success('用户组配置已保存')
    void loadGroupsAndStorages()
    if (gName === session.state.user?.groupName) {
      void refreshProfile()
    }
  } catch (err) {
    logError('admin.groups.save', err)
    toasts.error('保存用户组失败', describeError(err))
  } finally {
    groupSaveBusy.value = false
  }
}

const deleteGroupOpen = ref(false)
const deleteGroupTarget = ref<GroupWithQuotas | null>(null)
const deleteGroupBusy = ref(false)

function openDeleteGroup(g: GroupWithQuotas): void {
  if (deleteGroupBusy.value || !canDeleteGroup(g)) return
  deleteGroupTarget.value = g
  deleteGroupOpen.value = true
}

async function doDeleteGroup(): Promise<void> {
  const target = deleteGroupTarget.value
  if (!target || deleteGroupBusy.value) return
  deleteGroupBusy.value = true
  try {
    await api.del(`/api/admin/groups/${encodeURIComponent(target.Name)}`)
    deleteGroupOpen.value = false
    deleteGroupTarget.value = null
    toasts.success('用户组已删除')
    void loadGroupsAndStorages()
  } catch (err) {
    logError('admin.groups.delete', err)
    toasts.error('删除用户组失败', describeError(err))
  } finally {
    deleteGroupBusy.value = false
  }
}

function formatQuotaVal(v: number | null | undefined): string {
  if (v === null || v === undefined) return '不限'
  return formatBytes(v)
}

function storageLabel(id: string): string {
  if (!id) return '跟随默认'
  return storagePools.value.find((s) => s.id === id)?.name || id
}

onMounted(() => {
  void loadGroupsAndStorages()
  if (canUsers.value) void loadUsers()
})

onBeforeUnmount(() => {
  usersGate.next()
  groupsGate.next()
  if (searchTimer) {
    window.clearTimeout(searchTimer)
    searchTimer = null
  }
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">用户与用户组</h1>

        <div v-if="tab === 'users'" class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="userQuery"
            type="text"
            class="ac-search__input"
            placeholder="搜索账号或昵称…"
            aria-label="搜索用户"
          />
          <button
            v-if="userQuery"
            type="button"
            class="ac-search__clear"
            aria-label="清空"
            @click="userQuery = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ac-topbar__right">
        <AppButton
          v-if="tab === 'users' && canUsers"
          size="sm"
          variant="primary"
          icon="plus"
          @click="openCreateUser"
        >
          新建用户
        </AppButton>
        <AppButton
          v-if="tab === 'groups' && canGroups"
          size="sm"
          variant="primary"
          icon="plus"
          :disabled="!canCreateGroup"
          :title="canCreateGroup ? undefined : '当前组级别已为最低，无法新建下级用户组'"
          @click="openCreateGroup"
        >
          新建用户组
        </AppButton>
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="reloadCurrent">
          <AppIcon
            name="refresh"
            :size="16"
            :class="{ 'ac-spin': usersLoading || groupsLoading }"
          />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist">
        <button
          v-if="canUsers"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'users' }"
          :aria-selected="tab === 'users'"
          @click="tab = 'users'"
        >
          <span>用户列表</span>
          <span class="ac-tab__count">{{ usersTotal }}</span>
        </button>
        <button
          v-if="canGroups"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'groups' }"
          :aria-selected="tab === 'groups'"
          @click="tab = 'groups'"
        >
          <span>用户组与配额</span>
          <span class="ac-tab__count">{{ groups.length }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <!-- Tab 1: 用户列表 -->
        <template v-if="tab === 'users'">
          <div v-if="usersLoading && users.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载用户…</p>
          </div>
          <div v-else-if="users.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="users" :size="26" />
            </div>
            <p class="ac-empty__title">没有找到匹配的用户</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead u-grid">
              <span>用户账号</span>
              <span class="u-col-group">用户组</span>
              <span>状态</span>
              <span class="u-col-used">网盘 / 邮件占用</span>
              <span class="u-col-login">最近登录</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>

            <div
              v-for="u in users"
              :key="u.id"
              class="ac-trow u-grid"
              :class="{ 'ac-trow--click': canEditUser(u), 'ac-trow--menu': userMenu?.item.id === u.id }"
              @click="openEditUser(u)"
              @contextmenu="onUserContextMenu(u, $event)"
            >
              <div class="ac-cell u-main">
                <span class="u-avatar">{{ avatarChar(u) }}</span>
                <div class="u-text">
                  <strong class="truncate">{{ u.displayName || u.account }}</strong>
                  <code class="mono truncate u-sub">@{{ u.account }} · #{{ u.id }}</code>
                </div>
              </div>
              <div class="ac-cell u-col-group">
                <span class="badge">{{ u.groupName }}</span>
              </div>
              <div class="ac-cell">
                <span class="ac-dot-wrap">
                  <span
                    class="ac-dot"
                    :class="u.status === 1 ? 'ac-dot--success' : 'ac-dot--danger'"
                  />
                  <span>{{ u.status === 1 ? '正常' : '已禁用' }}</span>
                </span>
              </div>
              <div class="ac-cell u-col-used mono u-num">
                {{ formatBytes(u.storageUsed) }} / {{ formatBytes(u.mailStorageUsed) }}
              </div>
              <div class="ac-cell u-col-login u-sub">
                {{ u.lastLoginAt > 0 ? formatRelative(u.lastLoginAt) : '从未登录' }}
              </div>
              <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
                <button
                  type="button"
                  class="ac-row-btn"
                  :disabled="!canEditUser(u)"
                  :title="canEditUser(u) ? '编辑用户' : '无权操作同级或更高级别的用户'"
                  aria-label="编辑用户"
                  @click="openEditUser(u)"
                >
                  <AppIcon name="edit" :size="15" />
                </button>
                <button
                  type="button"
                  class="ac-row-btn umenu-trigger"
                  :disabled="!canEditUser(u)"
                  :title="canEditUser(u) ? '更多' : '无权操作同级或更高级别的用户'"
                  aria-label="更多操作"
                  @click="openUserBtnMenu(u, $event)"
                >
                  <AppIcon name="ri-more-fill" :size="17" />
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 2: 用户组 -->
        <template v-else>
          <div v-if="groupsLoading && groups.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载用户组…</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead g-grid">
              <span>用户组</span>
              <span class="g-col-prio">级别</span>
              <span class="g-col-stg">默认存储池</span>
              <span class="g-col-quota">配额（网盘 / 邮件 · 常规 / 直链流量）</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>

            <div
              v-for="g in groups"
              :key="g.Name"
              class="ac-trow g-grid"
              :class="{ 'ac-trow--click': canEditGroup(g) }"
              @click="openEditGroup(g)"
            >
              <div class="ac-cell g-main">
                <div class="g-name-row">
                  <strong class="truncate">{{ g.DisplayName || g.Name }}</strong>
                  <span v-if="g.Name === 'admin'" class="badge badge--accent">最高</span>
                  <span v-else-if="isBuiltinGroup(g.Name)" class="badge">预设</span>
                </div>
                <code class="mono u-sub">{{ g.Name }}</code>
              </div>
              <div class="ac-cell g-col-prio mono u-num">{{ g.Priority }}</div>
              <div class="ac-cell g-col-stg u-sub truncate">
                {{ storageLabel(g.DefaultStorageID) }}
              </div>
              <div class="ac-cell g-col-quota g-chips">
                <span class="badge mono">
                  盘 {{ formatQuotaVal(g.quotas?.storage) }} · 邮 {{ formatQuotaVal(g.quotas?.mail_storage) }}
                </span>
                <span class="badge mono">
                  日 {{ formatQuotaVal(g.quotas?.traffic_daily) }} · 月 {{ formatQuotaVal(g.quotas?.traffic_monthly) }}
                </span>
                <span v-if="g.Name !== 'guest'" class="badge mono">
                  直链月 {{ formatQuotaVal(g.quotas?.direct_traffic_monthly) }}
                </span>
              </div>
              <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
                <button
                  type="button"
                  class="ac-row-btn"
                  :disabled="!canEditGroup(g)"
                  :title="canEditGroup(g) ? '编辑用户组' : '无权编辑同级或更高级别的用户组'"
                  @click="openEditGroup(g)"
                >
                  <AppIcon name="edit" :size="15" />
                </button>
                <button
                  type="button"
                  class="ac-row-btn ac-row-btn--danger"
                  :disabled="!canDeleteGroup(g)"
                  :title="
                    isBuiltinGroup(g.Name)
                      ? '预设用户组不可删除'
                      : canDeleteGroup(g)
                        ? '删除用户组'
                        : '无权删除同级或更高级别的用户组'
                  "
                  @click="openDeleteGroup(g)"
                >
                  <AppIcon name="trash" :size="15" />
                </button>
              </div>
            </div>
          </div>
        </template>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <template v-if="tab === 'users'">
        <span>共 {{ usersTotal }} 位用户</span>
        <div v-if="usersTotal > userLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="userOffset === 0 || usersLoading"
            @click="userOffset = Math.max(0, userOffset - userLimit); loadUsers()"
          >
            上一页
          </AppButton>
          <span>
            {{ userOffset + 1 }}–{{ Math.min(usersTotal, userOffset + users.length) }}
          </span>
          <AppButton
            size="sm"
            :disabled="userOffset + userLimit >= usersTotal || usersLoading"
            @click="userOffset += userLimit; loadUsers()"
          >
            下一页
          </AppButton>
        </div>
      </template>
      <span v-else>共 {{ groups.length }} 个用户组</span>
    </footer>

    <!-- 用户右键/三点菜单 -->
    <Teleport to="body">
      <div
        v-if="userMenu"
        ref="userMenuEl"
        class="ac-menu"
        role="menu"
        :style="{ top: `${userMenu.y}px`, left: `${userMenu.x}px` }"
      >
        <button type="button" class="ac-menu__item" role="menuitem" @click="openEditUser(userMenu.item)">
          <AppIcon name="edit" :size="15" />
          <span>编辑用户</span>
        </button>
        <button
          v-if="!isSelfUser(userMenu.item)"
          type="button"
          class="ac-menu__item"
          :class="{ 'ac-menu__item--danger': userMenu.item.status === 1 }"
          role="menuitem"
          @click="toggleUserStatus(userMenu.item)"
        >
          <AppIcon :name="userMenu.item.status === 1 ? 'pause' : 'play'" :size="15" />
          <span>{{ userMenu.item.status === 1 ? '禁用账号' : '启用账号' }}</span>
        </button>
      </div>
    </Teleport>

    <!-- 新建用户弹层 -->
    <AppModal
      :open="createUserOpen"
      title="新建用户"
      width="sm"
      :busy="createUserBusy"
      @close="createUserOpen = false"
    >
      <form id="admin-create-user" class="stack" @submit.prevent="submitCreateUser">
        <FormField label="账号" required>
          <input
            v-model="createUserForm.account"
            type="text"
            class="input ac-input"
            placeholder="输入登录账号"
            :disabled="createUserBusy"
          />
        </FormField>
        <FormField label="显示昵称">
          <input
            v-model="createUserForm.displayName"
            type="text"
            class="input ac-input"
            placeholder="输入显示昵称"
            :disabled="createUserBusy"
          />
        </FormField>
        <FormField label="初始密码" required>
          <input
            v-model="createUserForm.password"
            type="password"
            class="input ac-input"
            placeholder="至少 8 位字符"
            :disabled="createUserBusy"
          />
        </FormField>
        <FormField label="所属用户组">
          <AppSelect
            v-if="groupOptions.length > 0"
            v-model="createUserForm.groupName"
            :options="groupOptions"
            :disabled="createUserBusy"
          />
          <input
            v-else
            v-model="createUserForm.groupName"
            type="text"
            class="input mono ac-input"
            placeholder="输入用户组标识"
            :disabled="createUserBusy"
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="createUserBusy" @click="createUserOpen = false">取消</AppButton>
        <AppButton
          type="submit"
          form="admin-create-user"
          variant="primary"
          :loading="createUserBusy"
        >
          创建用户
        </AppButton>
      </template>
    </AppModal>

    <!-- 编辑用户弹层 -->
    <AppModal
      :open="editUserOpen"
      :title="`编辑用户 · ${editingUser?.account || ''}`"
      width="sm"
      :busy="editUserBusy"
      @close="editUserOpen = false"
    >
      <form id="admin-edit-user" class="stack" @submit.prevent="submitEditUser">
        <FormField label="显示昵称">
          <input
            v-model="editUserForm.displayName"
            type="text"
            class="input ac-input"
            placeholder="输入显示昵称"
            :disabled="editUserBusy"
          />
        </FormField>
        <FormField
          label="用户组"
          :hint="isEditingSelf ? '不可修改当前登录账号的用户组' : ''"
        >
          <AppSelect
            v-if="groupOptions.length > 0"
            v-model="editUserForm.groupName"
            :options="groupOptions"
            :disabled="editUserBusy || isEditingSelf"
          />
          <input
            v-else
            v-model="editUserForm.groupName"
            type="text"
            class="input mono ac-input"
            placeholder="输入用户组标识"
            :disabled="editUserBusy || isEditingSelf"
          />
        </FormField>
        <FormField
          label="账号状态"
          :hint="isEditingSelf ? '不可禁用当前登录的账号' : ''"
        >
          <AppSelect
            v-model="editUserForm.status"
            :options="userStatusOptions"
            :disabled="editUserBusy || isEditingSelf"
          />
        </FormField>
        <FormField label="重置密码（留空不改）">
          <input
            v-model="editUserForm.password"
            type="password"
            class="input ac-input"
            placeholder="至少 8 位字符"
            :disabled="editUserBusy"
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="editUserBusy" @click="editUserOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-edit-user" variant="primary" :loading="editUserBusy">
          保存用户
        </AppButton>
      </template>
    </AppModal>

    <!-- 创建 / 编辑用户组弹层 -->
    <AppModal
      :open="groupModalOpen"
      :title="editingGroupName ? `编辑用户组 · ${editingGroupName}` : '新建用户组'"
      width="md"
      :busy="groupSaveBusy"
      @close="groupModalOpen = false"
    >
      <form id="admin-group-form" class="stack" @submit.prevent="submitGroup">
        <div class="ac-form-grid">
          <FormField label="用户组标识" required>
            <input
              v-model="groupForm.name"
              type="text"
              class="input mono ac-input"
              placeholder="例如 vip、svip"
              :disabled="groupSaveBusy || editingGroupName !== null"
            />
          </FormField>
          <FormField label="显示名称">
            <input
              v-model="groupForm.displayName"
              type="text"
              class="input ac-input"
              placeholder="输入显示名称"
              :disabled="groupSaveBusy"
            />
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField label="默认存储池">
            <AppSelect
              v-model="groupForm.defaultStorageId"
              :options="storageOptions"
              :disabled="groupSaveBusy"
            />
          </FormField>
          <FormField label="级别" :hint="groupLevelHint">
            <NumberStepperInput
              v-model="groupForm.priority"
              :min="groupLevelMin"
              :max="groupLevelMax"
              :disabled="groupLevelDisabled"
            />
          </FormField>
        </div>

        <div class="ac-form-grid">
          <FormField v-for="m in editableQuotaMetrics" :key="m.key" :label="m.label">
            <SizeUnitInput
              v-model:amount="groupForm.quotas[m.key].amount"
              v-model:unit="groupForm.quotas[m.key].unit"
              :options="QUOTA_UNITS"
              placeholder="输入配额数值"
              :disabled="groupSaveBusy"
            />
          </FormField>
        </div>

        <div v-for="pg in PERM_GROUPS" :key="pg.title" class="ug-perm-group">
          <div class="ug-perm-title">
            <span>{{ pg.title }}</span>
            <span
              v-if="pg.title === '管理中心权限' && adminPermSectionHint"
              class="ug-perm-hint"
            >
              {{ adminPermSectionHint }}
            </span>
          </div>
          <div class="ug-perm-grid">
            <button
              v-for="item in pg.items"
              :key="item.bit"
              type="button"
              class="ug-perm"
              :class="{ 'ug-perm--on': hasPermBit(item.bit) }"
              :disabled="isPermDisabled(item.bit)"
              :title="permDisabledReason(item.bit)"
              @click="togglePermBit(item.bit)"
            >
              <span class="ug-perm__box">
                <AppIcon v-if="hasPermBit(item.bit)" name="check" :size="11" />
              </span>
              <span class="truncate">{{ item.label }}</span>
            </button>
          </div>
        </div>
      </form>
      <template #footer>
        <AppButton :disabled="groupSaveBusy" @click="groupModalOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-group-form" variant="primary" :loading="groupSaveBusy">
          保存用户组
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="userStatusOpen"
      :title="userStatusTarget?.status === 1 ? '禁用用户账号' : '启用用户账号'"
      :message="
        userStatusTarget?.status === 1
          ? `确定禁用账号「${userStatusTarget?.account || ''}」吗？`
          : `确定恢复启用账号「${userStatusTarget?.account || ''}」吗？`
      "
      :detail="
        userStatusTarget?.status === 1
          ? '禁用后该用户将无法登录或访问网盘与邮箱。'
          : ''
      "
      :confirm-text="userStatusTarget?.status === 1 ? '禁用账号' : '启用账号'"
      :danger="userStatusTarget?.status === 1"
      :busy="userStatusBusy"
      @close="userStatusOpen = false"
      @confirm="doToggleUserStatus"
    />

    <ConfirmDialog
      :open="deleteGroupOpen"
      title="删除用户组"
      :message="`确定删除用户组「${deleteGroupTarget?.DisplayName || deleteGroupTarget?.Name || ''}」吗？`"
      detail="若有用户或邀请码仍关联该组，删除将失败。"
      confirm-text="删除用户组"
      danger
      :busy="deleteGroupBusy"
      @close="deleteGroupOpen = false"
      @confirm="doDeleteGroup"
    />
  </div>
</template>

<style scoped>
.u-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) 108px 80px 140px 100px 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.g-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.1fr) 72px 124px minmax(200px, 1.4fr) 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.u-main {
  gap: var(--sp-3);
  overflow: hidden;
}

.u-avatar {
  width: 32px;
  height: 32px;
  border-radius: 50%;
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: var(--fs-sm);
  font-weight: 650;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.u-text,
.g-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.u-text strong,
.g-main strong {
  font-size: var(--fs-sm);
  font-weight: 580;
  max-width: 100%;
}

.g-name-row {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
}

.u-sub {
  font-size: 11px;
  color: var(--c-text-faint);
  max-width: 100%;
}

.u-num {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.g-chips {
  min-width: 0;
  overflow: hidden;
  flex-wrap: wrap;
  gap: 4px;
}

@media (max-width: 900px) {
  .u-grid {
    grid-template-columns: minmax(0, 1fr) 92px 80px 68px;
  }

  .u-col-used,
  .u-col-login {
    display: none;
  }

  .g-grid {
    grid-template-columns: minmax(0, 1fr) 160px 68px;
  }

  .g-col-prio,
  .g-col-stg {
    display: none;
  }
}

@media (max-width: 560px) {
  .u-grid {
    grid-template-columns: minmax(0, 1fr) 72px 64px;
  }

  .u-col-group {
    display: none;
  }

  .g-grid {
    grid-template-columns: minmax(0, 1fr) 64px;
  }

  .g-col-quota {
    display: none;
  }
}

.ug-perm-group {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.ug-perm-title {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 6px;
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.ug-perm-hint {
  font-weight: 400;
  color: var(--c-text-faint);
}

.ug-perm-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

@media (max-width: 540px) {
  .ug-perm-grid {
    grid-template-columns: 1fr;
  }
}

.ug-perm {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  font-size: var(--fs-xs);
  color: var(--c-text);
  text-align: left;
  cursor: pointer;
}

.ug-perm--on {
  background: var(--c-accent-weak);
  border-color: var(--c-accent);
  color: var(--c-accent);
  font-weight: 550;
}

.ug-perm:disabled {
  opacity: 0.62;
  cursor: not-allowed;
}

.ac-row-btn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.ug-perm__box {
  width: 15px;
  height: 15px;
  border-radius: 4px;
  border: 1px solid var(--c-border-strong);
  background: var(--c-surface);
  color: var(--c-text-inverse);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.ug-perm--on .ug-perm__box {
  border-color: var(--c-accent);
  background: var(--c-accent);
}
</style>
