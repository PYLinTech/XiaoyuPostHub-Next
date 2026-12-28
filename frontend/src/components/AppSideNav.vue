<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppIcon from '@/components/ui/AppIcon.vue'
import logoUrl from '@/assets/logo.svg'
import { Perm } from '@/api/types'
import { formatBytes } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useAnnouncements } from '@/stores/announcements'
import { useMailStore } from '@/stores/mail'
import { useSession } from '@/stores/session'
import { openProfileModal } from '@/stores/shell'
import { useTheme } from '@/stores/theme'
import { useToasts } from '@/stores/toast'

defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()

const route = useRoute()
const router = useRouter()
const session = useSession()
const annStore = useAnnouncements()
const mailStore = useMailStore()
const theme = useTheme()
const toasts = useToasts()

const themeIcon = computed(() => {
  if (theme.state.mode === 'light') return 'sun'
  if (theme.state.mode === 'dark') return 'moon'
  return 'monitor'
})

const themeLabel = computed(() => {
  if (theme.state.mode === 'light') return '浅色'
  if (theme.state.mode === 'dark') return '深色'
  return '系统'
})

const themeTitle = computed(() => {
  if (theme.state.mode === 'light') return '主题：浅色（点击切换深色）'
  if (theme.state.mode === 'dark') return '主题：深色（点击跟随系统）'
  return '主题：跟随系统（点击切换浅色）'
})

interface NavItem {
  label: string
  to: string
  icon: string
  auth?: boolean
  perm?: number
  match?: string
  badge?: () => number
}

const userItems: NavItem[] = [
  { label: '全部文件', to: '/files', icon: 'folder', auth: true, match: '/files' },
  {
    label: '邮件',
    to: '/mail',
    icon: 'mail',
    auth: true,
    perm: Perm.MailAccess,
    match: '/mail',
    badge: () => mailStore.unreadInbox.value,
  },
  {
    label: '我的分享',
    to: '/shares',
    icon: 'share',
    auth: true,
    perm: Perm.Share,
    match: '/shares',
  },
  {
    label: '直链管理',
    to: '/direct-links',
    icon: 'link',
    auth: true,
    perm: Perm.DirectLink,
    match: '/direct-links',
  },
  {
    label: '回收站',
    to: '/archive',
    icon: 'trash',
    auth: true,
    perm: Perm.ManageOwnNodes,
    match: '/archive',
  },
  {
    label: 'API 密钥',
    to: '/apikeys',
    icon: 'ri-terminal-box-line',
    auth: true,
    perm: Perm.API,
    match: '/apikeys',
  },
  { label: '取件码', to: '/pickup', icon: 'key', match: '/pickup' },
]

function itemVisible(item: NavItem): boolean {
  if (item.to.startsWith('/mail') && !session.mailEnabled.value) {
    return false
  }
  if (item.to.startsWith('/direct-links') && !session.directLinksEnabled.value) {
    return false
  }
  if (item.to.startsWith('/apikeys') && !session.apiEnabled.value) {
    return false
  }
  if (item.auth && !session.state.authenticated) {
    return false
  }
  if (item.perm !== undefined && !session.can(item.perm)) {
    return false
  }
  return true
}

const navItems = computed(() => userItems.filter(itemVisible))

const navBadges = computed<Record<string, number>>(() =>
  Object.fromEntries(navItems.value.map((item) => [item.to, item.badge?.() ?? 0])),
)

const isAdminMode = computed(() => route.path.startsWith('/admin'))

interface AdminNavGroup {
  title: string
  items: Array<{ label: string; to: string; icon: string }>
}

const adminGroups = computed<AdminNavGroup[]>(() => {
  const groups: AdminNavGroup[] = []

  const infra: Array<{ label: string; to: string; icon: string }> = []
  if (session.can(Perm.AdminSystem)) {
    infra.push({ label: '运行概览', to: '/admin/overview', icon: 'chart' })
  }
  if (session.can(Perm.AdminStorage)) {
    infra.push({ label: '存储池管理', to: '/admin/storages', icon: 'hardDrive' })
  }
  if (session.can(Perm.AdminSystem)) {
    infra.push({ label: '数据库维护', to: '/admin/database', icon: 'database' })
  }
  if (infra.length > 0) groups.push({ title: '基础设施', items: infra })

  const accountsData: Array<{ label: string; to: string; icon: string }> = []
  if (session.canAny(Perm.AdminUsers, Perm.AdminGroups)) {
    accountsData.push({ label: '用户与用户组', to: '/admin/users', icon: 'users' })
  }
  if (session.can(Perm.AdminFiles)) {
    accountsData.push({ label: '文件池与回收站', to: '/admin/files', icon: 'folder' })
  }
  if (session.canAny(Perm.AdminMail, Perm.AdminUnbind)) {
    accountsData.push({ label: '全局邮箱管理', to: '/admin/mail', icon: 'mail' })
  }
  if (accountsData.length > 0) groups.push({ title: '账号与数据', items: accountsData })

  const ops: Array<{ label: string; to: string; icon: string }> = []
  if (session.can(Perm.AdminAnnouncements)) {
    ops.push({ label: '公告与通知', to: '/admin/announcements', icon: 'bell' })
  }
  if (session.can(Perm.AdminInvites)) {
    ops.push({ label: '注册邀请码', to: '/admin/invites', icon: 'key' })
  }
  if (session.canAny(Perm.AdminAudit, Perm.AdminSystem)) {
    ops.push({ label: '审计与流量', to: '/admin/audit', icon: 'activity' })
  }
  if (session.can(Perm.AdminSystem)) {
    ops.push({ label: '系统设置', to: '/admin/settings', icon: 'settings' })
  }
  if (ops.length > 0) groups.push({ title: '运营与系统', items: ops })

  return groups
})

watch(
  () => [session.state.authenticated, session.mailEnabled.value, session.can(Perm.MailAccess)] as const,
  ([authed, mailOn, canMail]) => {
    if (authed && mailOn && canMail) {
      void mailStore.refreshUnreadCount()
    } else {
      mailStore.resetMailState()
    }
  },
  { immediate: true },
)

const quota = computed(() => {
  const limit = session.storageLimit.value
  const used = session.storageUsed.value
  if (limit === null) {
    return {
      limit: null as number | null,
      used,
      ratio: 0,
      percent: '0%',
      level: 'normal' as const,
    }
  }
  const ratio = limit > 0 ? Math.min(1, used / limit) : used > 0 ? 1 : 0
  return {
    limit,
    used,
    ratio,
    percent: `${Math.round(ratio * 100)}%`,
    level: ratio >= 0.9 ? ('danger' as const) : ratio >= 0.75 ? ('warn' as const) : ('normal' as const),
  }
})

const avatarInitial = computed(
  () => Array.from(session.state.user?.displayName || session.state.user?.account || '?')[0].toUpperCase(),
)

function isActive(item: NavItem): boolean {
  const prefix = item.match ?? item.to
  return route.path === prefix || route.path.startsWith(`${prefix}/`)
}

async function go(to: string): Promise<void> {
  emit('close')
  if (route.path !== to) {
    await router.push(to)
  }
}

function openAnnouncements(): void {
  emit('close')
  annStore.openAnnouncements()
}

function openProfile(): void {
  emit('close')
  openProfileModal()
}

async function logout(): Promise<void> {
  emit('close')
  await session.logout()
  toasts.success('已退出登录')
  if (router.currentRoute.value.name !== 'login') {
    await router.push('/login')
  }
}

const scrollEl = ref<HTMLElement | null>(null)
const { visible: thumbVisible, style: thumbStyle } = useOverlayScroll(scrollEl, 'y', {
  draggable: false,
  fadeDelay: 700,
})
</script>

<template>
  <aside
    class="shell__sidebar"
    :class="{ 'shell__sidebar--open': open, 'shell__sidebar--admin': isAdminMode }"
  >
    <div class="brand">
      <img class="brand__logo" :src="logoUrl" alt="" width="28" height="28" />
      <span class="brand__text truncate">{{ session.state.siteName }}</span>
    </div>

    <div class="shell__sidebar-mid">
      <nav ref="scrollEl" class="shell__sidebar-scroll ovscroll" aria-label="主导航">
        <template v-if="!isAdminMode">
          <button
            v-for="item in navItems"
            :key="item.to"
            type="button"
            class="nav__item"
            :class="{ 'nav__item--active': isActive(item) }"
            @click="go(item.to)"
          >
            <AppIcon :name="item.icon" :size="18" />
            <span class="truncate">{{ item.label }}</span>
            <span v-if="navBadges[item.to] > 0" class="nav__badge">
              {{ navBadges[item.to] > 99 ? '99+' : navBadges[item.to] }}
            </span>
          </button>

          <template v-if="session.hasAnyAdminPerm.value">
            <div class="nav__divider" />
            <button
              type="button"
              class="nav__item"
              @click="go(session.firstAdminRoute.value)"
            >
              <AppIcon name="shield" :size="18" />
              <span class="truncate">管理中心</span>
              <AppIcon name="chevronRight" :size="15" class="nav__chevron" />
            </button>
          </template>
        </template>

        <template v-else>
          <button type="button" class="nav__item" @click="go('/files')">
            <AppIcon name="folder" :size="18" />
            <span class="truncate">返回网盘</span>
            <AppIcon name="chevronLeft" :size="15" class="nav__chevron" />
          </button>
          <div class="nav__divider" />
          <div v-for="grp in adminGroups" :key="grp.title" class="nav__group">
            <div class="nav__group-title">{{ grp.title }}</div>
            <button
              v-for="item in grp.items"
              :key="item.to"
              type="button"
              class="nav__item"
              :class="{ 'nav__item--active': route.path === item.to || route.path.startsWith(`${item.to}/`) }"
              @click="go(item.to)"
            >
              <AppIcon :name="item.icon" :size="18" />
              <span class="truncate">{{ item.label }}</span>
            </button>
          </div>
        </template>

        <div v-if="session.state.authenticated && !isAdminMode" class="nav__quota">
          <div class="quota">
            <div class="quota__row">
              <span>存储空间</span>
              <span v-if="quota.limit === null" class="quota__infinite" title="不限制">∞</span>
              <span v-else>{{ quota.percent }}</span>
            </div>
            <div v-if="quota.limit !== null" class="meter meter--slim">
              <div
                class="meter__fill"
                :class="{
                  'meter__fill--warn': quota.level === 'warn',
                  'meter__fill--danger': quota.level === 'danger',
                }"
                :style="{ width: quota.percent }"
              />
            </div>
            <div class="quota__text">
              {{ formatBytes(quota.used) }} /
              {{ quota.limit === null ? '不限' : formatBytes(quota.limit) }}
            </div>
          </div>
        </div>
      </nav>

      <div class="ovscroll__track sidebar-track" :class="{ 'ovscroll__track--on': thumbVisible }">
        <div class="ovscroll__thumb sidebar-thumb" :style="thumbStyle" />
      </div>
    </div>

    <div class="nav__foot">
      <div v-if="session.state.authenticated" class="account">
        <button
          type="button"
          class="account__profile"
          title="个人资料与安全设置"
          @click="openProfile"
        >
          <span class="account__avatar">{{ avatarInitial }}</span>
          <span class="account__text">
            <span class="account__name truncate">
              {{ session.state.user?.displayName || session.state.user?.account }}
            </span>
            <span
              v-if="session.state.user?.groupDisplayName"
              class="account__group truncate"
              :title="session.state.user.groupDisplayName"
            >
              {{ session.state.user.groupDisplayName }}
            </span>
          </span>
          <AppIcon name="edit" :size="14" class="account__edit" />
        </button>
        <div class="account__tools">
          <button
            type="button"
            class="account__tool"
            title="系统公告与通知"
            aria-label="系统公告与通知"
            @click="openAnnouncements"
          >
            <span class="account__tool-icon">
              <AppIcon name="bell" :size="14" />
              <span v-if="annStore.unreadCount.value > 0" class="account__tool-dot" />
            </span>
            <span>公告</span>
          </button>
          <button
            type="button"
            class="account__tool"
            :title="themeTitle"
            :aria-label="themeTitle"
            @click="theme.toggleTheme()"
          >
            <AppIcon :name="themeIcon" :size="14" />
            <span>{{ themeLabel }}</span>
          </button>
          <button
            type="button"
            class="account__tool account__tool--danger"
            title="退出登录"
            aria-label="退出登录"
            @click="logout"
          >
            <AppIcon name="logout" :size="14" />
            <span>退出</span>
          </button>
        </div>
      </div>

      <div v-else class="tools">
        <div class="tools__icons">
          <button
            type="button"
            class="toolbtn toolbtn--bell"
            title="系统公告与通知"
            aria-label="系统公告与通知"
            @click="openAnnouncements"
          >
            <AppIcon name="bell" :size="16" />
          </button>
          <button
            type="button"
            class="toolbtn"
            :title="themeTitle"
            :aria-label="themeTitle"
            @click="theme.toggleTheme()"
          >
            <AppIcon :name="themeIcon" :size="16" />
          </button>
        </div>
        <button type="button" class="btn btn--sm btn--ghost" @click="go('/login')">登录</button>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.shell__sidebar {
  background: var(--c-surface-2);
}

.shell__sidebar--admin {
  background: color-mix(in srgb, var(--c-surface) 95%, var(--c-accent-weak));
}

.brand {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-4) var(--sp-4) var(--sp-3);
  min-height: var(--topbar-h);
}

.brand__logo {
  flex: none;
  border-radius: 7px;
}

.brand__text {
  font-size: var(--fs-md);
  font-weight: 680;
  color: var(--c-text);
  min-width: 0;
}

.sidebar-track {
  top: 4px;
  bottom: 4px;
  right: 3px;
  width: 4px;
}

.sidebar-thumb {
  width: 4px;
}

.nav__foot {
  margin: 0 var(--sp-3);
  padding: var(--sp-3) var(--sp-2) var(--sp-1);
  border-top: 1px solid var(--c-border);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.tools {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-1);
}

.account {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 0;
}

.account__profile {
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 6px;
  margin: 0;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.12s ease;
}

.account__profile:hover {
  background: var(--c-hover);
}

.account__avatar {
  width: 30px;
  height: 30px;
  border-radius: 50%;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: var(--fs-sm);
  font-weight: 650;
}

.account__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  font-size: var(--fs-xs);
  line-height: 1.45;
}

.account__name {
  font-size: var(--fs-xs);
  font-weight: 620;
  line-height: 1.35;
}

.account__group {
  color: var(--c-text-faint);
  font-size: 10px;
}

.account__edit {
  flex: none;
  margin-right: 4px;
  color: var(--c-text-faint);
  transition: color 0.12s ease;
}

.account__profile:hover .account__edit {
  color: var(--c-text);
}

.account__tools {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 2px;
  width: 100%;
}

.account__tool {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  height: 28px;
  padding: 0 4px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  font-size: 11.5px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.account__tool:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.account__tool--danger:hover {
  color: var(--c-danger);
  background: var(--c-danger-weak);
}

.account__tool-icon {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.account__tool-dot {
  position: absolute;
  top: -2px;
  right: -2px;
  width: 6px;
  height: 6px;
  min-width: 0;
  padding: 0;
  border-radius: 50%;
  background: var(--c-danger);
}

.tools__icons {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
}

.toolbtn--bell {
  position: relative;
}

.nav__quota {
  margin-top: auto;
  background: var(--c-surface-2);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  padding: var(--sp-2) var(--sp-3) var(--sp-3);
}

.nav__divider {
  flex: none;
  height: 1px;
  margin: var(--sp-1) var(--sp-1);
  background: var(--c-border);
}

.nav__chevron {
  margin-left: auto;
  color: var(--c-text-faint);
}

.nav__group {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-bottom: var(--sp-2);
}

.nav__group-title {
  padding: 6px 10px 3px;
  font-size: 11px;
  font-weight: 620;
  letter-spacing: 0.03em;
  color: var(--c-text-faint);
}

.nav__badge {
  margin-left: auto;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-accent);
  color: var(--c-text-inverse);
  font-size: 10px;
  font-weight: 600;
  line-height: 18px;
  text-align: center;
}

.nav__item--active .nav__badge {
  background: rgba(255, 255, 255, 0.24);
  color: #fff;
}

.quota {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.quota__row {
  display: flex;
  justify-content: space-between;
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

.quota__infinite {
  font-weight: 650;
}

.quota__text {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}
</style>
