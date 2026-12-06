import { reactive } from 'vue'
import { api } from '../api/client'
import { hasPermMask, Perm, type PublicUser, type SetupStatus } from '../api/types'

export type ThemeMode = 'light' | 'dark'

const THEME_KEY = 'xph_theme'

function applyTheme(theme: ThemeMode): void {
  document.documentElement.classList.toggle('dark', theme === 'dark')
  document.documentElement.dataset.theme = theme
  localStorage.setItem(THEME_KEY, theme)
}

function initialTheme(): ThemeMode {
  const saved = localStorage.getItem(THEME_KEY)
  if (saved === 'dark' || saved === 'light') return saved
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

export const session = reactive<{
  loaded: boolean
  setup: SetupStatus | null
  guest: boolean
  user: PublicUser | null
  theme: ThemeMode
}>({
  loaded: false,
  setup: null,
  guest: true,
  user: null,
  theme: initialTheme(),
})

applyTheme(session.theme)

export function toggleTheme(): void {
  session.theme = session.theme === 'dark' ? 'light' : 'dark'
  applyTheme(session.theme)
}

export function hasPerm(bit: bigint): boolean {
  if (!session.user) return false
  return hasPermMask(session.user.permissions, bit)
}

export function hasAnyAdminPerm(): boolean {
  return (
    hasPerm(Perm.AdminStorage) ||
    hasPerm(Perm.AdminFiles) ||
    hasPerm(Perm.AdminUsers) ||
    hasPerm(Perm.AdminGroups) ||
    hasPerm(Perm.AdminMail) ||
    hasPerm(Perm.AdminUnbind) ||
    hasPerm(Perm.AdminInvites) ||
    hasPerm(Perm.AdminAnnouncements) ||
    hasPerm(Perm.AdminAudit) ||
    hasPerm(Perm.AdminSystem)
  )
}

export async function refreshSession(): Promise<void> {
  const [setup, me] = await Promise.all([
    api.get<SetupStatus>('/api/setup/status'),
    api.get<{ guest: boolean; user?: PublicUser }>('/api/auth/me').catch(() => ({ guest: true, user: undefined })),
  ])
  session.setup = setup
  session.guest = me.guest !== false || !me.user
  session.user = me.user || null
  session.loaded = true
  document.title = setup.siteName || 'XiaoyuPostHub'
}

export async function logout(): Promise<void> {
  await api.post('/api/auth/logout')
  session.guest = true
  session.user = null
}
