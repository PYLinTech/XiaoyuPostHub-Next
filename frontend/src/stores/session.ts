import { computed, reactive } from 'vue'
import { api, getToken, setToken, setUnauthorizedHandler } from '@/api/client'
import {
  Perm,
  type AuthSessionResult,
  type ProfileResult,
  type PublicUserView,
  type SetupInitRequest,
  type SetupStatus,
} from '@/api/types'

interface SessionState {
  ready: boolean
  authenticated: boolean
  user: PublicUserView | null
  permissions: number
  setup: SetupStatus | null
  siteName: string
}

const state = reactive<SessionState>({
  ready: false,
  authenticated: false,
  user: null,
  permissions: 0,
  setup: null,
  siteName: 'XiaoyuPostHub-Next',
})

function applyProfile(profile: ProfileResult): void {
  state.authenticated = !profile.isGuest && !!profile.user
  state.user = profile.isGuest ? null : (profile.user ?? null)
  state.permissions = profile.user?.permissions ?? profile.permissions ?? 0
}

const clearListeners = new Set<() => void>()

export function onSessionCleared(fn: () => void): () => void {
  clearListeners.add(fn)
  return () => {
    clearListeners.delete(fn)
  }
}

export function clearSession(): void {
  setToken('')
  state.authenticated = false
  state.user = null
  state.permissions = 0
  for (const fn of clearListeners) {
    try {
      fn()
    } catch {
      // 忽略清理回调错误
    }
  }
}

export async function reloadSiteInfo(): Promise<SetupStatus | null> {
  try {
    const setup = await api.get<SetupStatus>('/api/setup/status', false)
    state.setup = setup
    if (setup.siteName) state.siteName = setup.siteName
    return setup
  } catch {
    return null
  }
}

export async function refreshProfile(): Promise<void> {
  const profile = await api.get<ProfileResult>('/api/auth/profile', false)
  applyProfile(profile)
  if (state.setup?.siteName) state.siteName = state.setup.siteName
}

export async function bootstrap(): Promise<void> {
  await reloadSiteInfo()
  try {
    await refreshProfile()
  } catch {
    if (getToken()) clearSession()
  }
  state.ready = true
}

export async function login(account: string, password: string): Promise<void> {
  const res = await api.post<AuthSessionResult>('/api/auth/login', { account, password }, false)
  setToken(res.token)
  state.authenticated = true
  state.user = res.user
  state.permissions = res.user.permissions
  if (state.setup?.siteName) state.siteName = state.setup.siteName
}

export async function logout(): Promise<void> {
  const revoke = api.post('/api/auth/logout', undefined, false).catch(() => undefined)
  clearSession()
  await revoke
}

export async function register(account: string, password: string, inviteCode: string): Promise<void> {
  await api.post<AuthSessionResult>('/api/auth/register', { account, password, inviteCode }, false)
  // 注册完成后回到登录页手动登录，不自动保留注册签发的会话。
  await api.post('/api/auth/logout', undefined, false).catch(() => undefined)
  clearSession()
}

export async function setupAdmin(payload: SetupInitRequest): Promise<AuthSessionResult> {
  const res = await api.post<AuthSessionResult>('/api/setup', payload, false)
  setToken(res.token)
  state.authenticated = true
  state.user = res.user
  state.permissions = res.user.permissions
  return res
}

export function installUnauthorizedHandler(): void {
  setUnauthorizedHandler(() => {
    if (state.authenticated) {
      clearSession()
    }
  })
}

export function can(bit: number): boolean {
  return (state.permissions & bit) === bit
}

export function canAny(...bits: number[]): boolean {
  return bits.some((b) => (state.permissions & b) === b)
}

const hasAnyAdminPerm = computed(
  () =>
    state.authenticated &&
    canAny(
      Perm.AdminFiles,
      Perm.AdminUsers,
      Perm.AdminGroups,
      Perm.AdminAnnouncements,
      Perm.AdminInvites,
      Perm.AdminStorage,
      Perm.AdminSystem,
      Perm.AdminAudit,
      Perm.AdminMail,
      Perm.AdminUnbind,
    ),
)

const firstAdminRoute = computed(() => {
  if (!state.authenticated) return '/files'
  if (can(Perm.AdminSystem)) return '/admin/overview'
  if (can(Perm.AdminStorage)) return '/admin/storages'
  if (canAny(Perm.AdminUsers, Perm.AdminGroups)) return '/admin/users'
  if (can(Perm.AdminFiles)) return '/admin/files'
  if (canAny(Perm.AdminMail, Perm.AdminUnbind)) return '/admin/mail'
  if (can(Perm.AdminAnnouncements)) return '/admin/announcements'
  if (can(Perm.AdminInvites)) return '/admin/invites'
  if (can(Perm.AdminAudit)) return '/admin/audit'
  return '/files'
})

const storageUsed = computed(() => state.user?.storageUsed ?? 0)
const storageLimit = computed<number | null>(() => {
  if (!state.authenticated || can(Perm.BypassQuota)) {
    return null
  }
  const value = state.user?.quotas?.storage
  return typeof value === 'number' ? value : null
})

const mailStorageUsed = computed(() => state.user?.mailStorageUsed ?? 0)
const mailStorageLimit = computed<number | null>(() => {
  if (!state.authenticated || can(Perm.BypassQuota)) {
    return null
  }
  const value = state.user?.quotas?.mail_storage
  return typeof value === 'number' ? value : null
})

const mailEnabled = computed(() => state.setup?.mailEnabled ?? false)
const directLinksEnabled = computed(() => state.setup?.directLinkEnabled ?? false)
const apiEnabled = computed(() => state.setup?.apiEnabled ?? false)

const sessionStore = Object.freeze({
  state,
  can,
  canAny,
  hasAnyAdminPerm,
  firstAdminRoute,
  storageUsed,
  storageLimit,
  mailStorageUsed,
  mailStorageLimit,
  mailEnabled,
  directLinksEnabled,
  apiEnabled,
  refreshProfile,
  login,
  logout,
  register,
  setupAdmin,
  reloadSiteInfo,
})

export function useSession() {
  return sessionStore
}
