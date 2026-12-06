<template>
  <div class="flex h-dvh overflow-hidden bg-gray-50 dark:bg-gray-950">
    <!-- 移动端抽屉遮罩 -->
    <div
      v-if="drawerOpen"
      class="fixed inset-0 z-40 bg-gray-900/50 backdrop-blur-[1px] lg:hidden"
      @click="drawerOpen = false"
    ></div>

    <!-- 左侧双模式导航栏（用户侧 vs 管理后台侧） -->
    <aside
      class="fixed inset-y-0 left-0 z-50 flex w-64 shrink-0 flex-col border-r border-gray-200 bg-white transition-transform duration-200 dark:border-gray-800 dark:bg-gray-900 lg:static lg:translate-x-0"
      :class="drawerOpen ? 'translate-x-0' : '-translate-x-full'"
    >
      <!-- 品牌头：保留原版 logo.svg -->
      <div class="flex h-14 items-center justify-between border-b border-gray-100 px-4 dark:border-gray-800">
        <router-link :to="isAdminMode ? '/admin/overview' : '/files'" class="flex min-w-0 items-center gap-2.5" @click="drawerOpen = false">
          <img :src="logoUrl" alt="Logo" class="h-8 w-8 shrink-0" />
          <div class="min-w-0">
            <div class="truncate text-sm font-bold text-gray-900 dark:text-white">
              {{ session.setup?.siteName || 'XiaoyuPostHub' }}
            </div>
            <div v-if="isAdminMode" class="text-[11px] font-medium text-blue-600 dark:text-blue-400">管理控制台</div>
          </div>
        </router-link>
        <button
          v-if="isAdminMode"
          type="button"
          class="rounded-md px-2 py-1 text-xs font-medium text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
          @click="goBackUser"
        >
          ← 网盘
        </button>
      </div>

      <!-- 导航项 -->
      <nav class="thin-scroll flex-1 space-y-1 overflow-y-auto px-3 py-4">
        <template v-if="!isAdminMode">
          <router-link
            v-for="item in userNavItems"
            :key="item.to"
            :to="item.to"
            class="flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition-colors"
            :class="
              route.path.startsWith(item.to)
                ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300'
                : 'text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800'
            "
            @click="drawerOpen = false"
          >
            <i :class="item.icon" class="text-base"></i>
            <span>{{ item.label }}</span>
          </router-link>

          <div v-if="hasAnyAdminPerm()" class="pt-3 mt-3 border-t border-gray-100 dark:border-gray-800">
            <router-link
              to="/admin/overview"
              class="flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
              @click="drawerOpen = false"
            >
              <i class="ri-shield-star-line text-base text-blue-600 dark:text-blue-400"></i>
              <span>进入管理后台</span>
            </router-link>
          </div>
        </template>

        <template v-else>
          <template v-for="grp in adminNavGroups" :key="grp.title">
            <div class="px-3 pt-3 pb-1 text-[11px] font-semibold tracking-wider text-gray-400 uppercase dark:text-gray-500">
              {{ grp.title }}
            </div>
            <router-link
              v-for="item in grp.items"
              :key="item.to"
              :to="item.to"
              class="flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition-colors"
              :class="
                route.path.startsWith(item.to)
                  ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300'
                  : 'text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800'
              "
              @click="drawerOpen = false"
            >
              <i :class="item.icon" class="text-base"></i>
              <span>{{ item.label }}</span>
            </router-link>
          </template>
        </template>
      </nav>

      <!-- 配额概览 -->
      <div v-if="session.user" class="border-t border-gray-100 p-3.5 dark:border-gray-800">
        <div class="rounded-lg border border-gray-200 bg-gray-50 p-3 dark:border-gray-700 dark:bg-gray-800/70">
          <div class="mb-1.5 flex items-center justify-between text-xs">
            <span class="text-gray-500 dark:text-gray-400">网盘空间</span>
            <span class="font-medium text-gray-900 dark:text-gray-100">
              {{ formatBytes(session.user.storageUsed) }}
              <template v-if="storageLimit > 0"> / {{ formatBytes(storageLimit) }}</template>
              <template v-else> / 不限</template>
            </span>
          </div>
          <FwbProgress size="sm" :progress="quotaPct" :color="quotaPct > 90 ? 'red' : quotaPct > 75 ? 'yellow' : 'blue'" />
          <div class="mt-2 flex items-center justify-between text-[11px] text-gray-500 dark:text-gray-400">
            <span>用户组</span>
            <FwbBadge size="xs" type="default">{{ session.user.groupName }}</FwbBadge>
          </div>
        </div>
      </div>
    </aside>

    <!-- 右侧主内容区域 -->
    <div class="flex min-w-0 flex-1 flex-col">
      <header class="flex h-14 shrink-0 items-center justify-between gap-3 border-b border-gray-200 bg-white px-4 dark:border-gray-800 dark:bg-gray-900 lg:px-6">
        <div class="flex min-w-0 items-center gap-3">
          <button
            type="button"
            class="inline-flex h-9 w-9 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800 lg:hidden"
            @click="drawerOpen = !drawerOpen"
          >
            <i class="ri-menu-line text-lg"></i>
          </button>
          <slot name="title">
            <h1 class="truncate text-base font-semibold text-gray-900 dark:text-white">{{ pageTitle }}</h1>
          </slot>
        </div>

        <div class="flex items-center gap-2">
          <FwbButton size="sm" color="alternative" @click="annOpen = true">
            <i class="ri-notification-3-line"></i>
            <span class="hidden sm:inline ml-1">公告</span>
            <FwbBadge v-if="unreadAnnCount > 0" type="indigo" size="xs" class="ml-1">{{ unreadAnnCount }}</FwbBadge>
          </FwbButton>

          <FwbButton size="sm" color="alternative" :title="session.theme === 'dark' ? '切换浅色' : '切换深色'" @click="toggleTheme">
            <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
          </FwbButton>

          <FwbButton size="sm" color="alternative" @click="openProfile">
            <i class="ri-user-3-line sm:mr-1"></i>
            <span class="hidden sm:inline">{{ session.user?.displayName || session.user?.account }}</span>
          </FwbButton>

          <FwbButton size="sm" color="alternative" title="退出登录" @click="doLogout">
            <i class="ri-logout-box-r-line"></i>
          </FwbButton>
        </div>
      </header>

      <div class="thin-scroll flex-1 overflow-y-auto">
        <!-- 全站 Ticker 条幅与无存储池告警 -->
        <div class="mx-auto w-full max-w-[1440px] space-y-2 px-4 pt-4 empty:hidden lg:px-6">
          <FwbAlert v-if="activeTicker && !tickerDismissed" type="info" closable @close="tickerDismissed = true">
            <span class="font-medium">{{ activeTicker.title ? activeTicker.title + '：' : '' }}</span>
            <span>{{ activeTicker.body }}</span>
          </FwbAlert>

          <FwbAlert v-if="session.setup && !session.setup.storageConfigured" type="warning">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span>系统尚未配置处于「启用」状态的存储池，上传与入站收信暂不可用。</span>
              <router-link
                v-if="hasPerm(Perm.AdminStorage)"
                to="/admin/storages"
                class="font-semibold underline hover:no-underline"
              >
                立即配置存储池 →
              </router-link>
            </div>
          </FwbAlert>
        </div>

        <main class="mx-auto w-full max-w-[1440px] p-4 lg:p-6">
          <slot />
        </main>
      </div>
    </div>

    <!-- 公告列表弹窗 -->
    <FwbModal v-if="annOpen" size="lg" @close="annOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">系统公告与通知</div>
      </template>
      <template #body>
        <div class="space-y-3">
          <div v-if="announcements.length === 0" class="py-8 text-center text-sm text-gray-500">暂无公告</div>
          <div
            v-for="a in announcements"
            :key="a.id"
            class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-gray-700 dark:bg-gray-800"
          >
            <div class="mb-2 flex items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <strong class="text-sm text-gray-900 dark:text-white">{{ a.title || '全站公告' }}</strong>
                <FwbBadge v-if="a.pinned" type="indigo" size="xs">置顶</FwbBadge>
              </div>
              <FwbButton v-if="!a.isRead" size="xs" color="blue" @click="markRead(a.id)">标为已读</FwbButton>
            </div>
            <MarkdownView :source="a.body" />
          </div>
        </div>
      </template>
    </FwbModal>

    <!-- 个人设置弹窗 -->
    <FwbModal v-if="profileOpen" size="md" @close="profileOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">个人资料与安全设置</div>
      </template>
      <template #body>
        <div class="space-y-5">
          <form class="flex items-end gap-2" @submit.prevent="saveProfile">
            <FwbInput v-model="newDisplayName" label="显示名称" placeholder="输入显示昵称" class="flex-1" required />
            <FwbButton color="blue" type="submit">保存</FwbButton>
          </form>

          <hr class="border-gray-200 dark:border-gray-700" />

          <form class="space-y-3" @submit.prevent="savePassword">
            <div class="text-sm font-medium text-gray-900 dark:text-white">修改登录密码（至少 8 位）</div>
            <FwbInput v-model="oldPwd" type="password" label="当前密码" required />
            <FwbInput v-model="newPwd" type="password" label="新密码" minlength="8" required />
            <FwbButton color="alternative" type="submit">更新密码并重新登录</FwbButton>
          </form>
        </div>
      </template>
    </FwbModal>
  </div>
</template>

<script setup lang="ts">
import { FwbAlert, FwbBadge, FwbButton, FwbInput, FwbModal, FwbProgress } from 'flowbite-vue'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { Perm, type Announcement } from '../api/types'
import logoUrl from '../assets/logo.svg'
import { hasAnyAdminPerm, hasPerm, logout, refreshSession, session, toggleTheme } from '../stores/session'
import { toast } from '../stores/toast'
import { formatBytes } from '../utils/format'
import MarkdownView from './MarkdownView.vue'

defineProps<{ pageTitle?: string }>()

const route = useRoute()
const router = useRouter()
const drawerOpen = ref(false)
const annOpen = ref(false)
const tickerDismissed = ref(false)
const profileOpen = ref(false)
const announcements = ref<Announcement[]>([])

const newDisplayName = ref(session.user?.displayName || '')
const oldPwd = ref('')
const newPwd = ref('')

const isAdminMode = computed(() => route.path.startsWith('/admin'))

const userNavItems = computed(() => {
  const items: Array<{ label: string; to: string; icon: string }> = [
    { label: '我的网盘', to: '/files', icon: 'ri-folder-3-line' },
  ]
  if (session.setup?.mailEnabled && hasPerm(Perm.MailAccess)) {
    items.push({ label: '我的邮箱', to: '/mail', icon: 'ri-mail-line' })
  }
  if (hasPerm(Perm.Share)) {
    items.push({ label: '我的分享', to: '/shares', icon: 'ri-share-line' })
  }
  if (session.setup?.directLinkEnabled && hasPerm(Perm.DirectLink)) {
    items.push({ label: '直链管理', to: '/direct-links', icon: 'ri-links-line' })
  }
  items.push({ label: '回收站', to: '/archive', icon: 'ri-delete-bin-line' })
  if (session.setup?.apiEnabled && hasPerm(Perm.API)) {
    items.push({ label: 'API 密钥', to: '/apikeys', icon: 'ri-key-2-line' })
  }
  return items
})

const adminNavGroups = computed(() => {
  const groups: Array<{ title: string; items: Array<{ label: string; to: string; icon: string }> }> = []

  const core: Array<{ label: string; to: string; icon: string }> = []
  if (hasPerm(Perm.AdminSystem)) core.push({ label: '运行概览', to: '/admin/overview', icon: 'ri-dashboard-3-line' })
  if (hasPerm(Perm.AdminStorage)) core.push({ label: '存储池管理', to: '/admin/storages', icon: 'ri-hard-drive-2-line' })
  if (core.length > 0) groups.push({ title: '基础设施', items: core })

  const data: Array<{ label: string; to: string; icon: string }> = []
  if (hasPerm(Perm.AdminUsers) || hasPerm(Perm.AdminGroups)) {
    data.push({ label: '用户与用户组', to: '/admin/users', icon: 'ri-group-line' })
  }
  if (hasPerm(Perm.AdminFiles)) {
    data.push({ label: '文件池与归档', to: '/admin/files', icon: 'ri-database-2-line' })
  }
  if (hasPerm(Perm.AdminMail) || hasPerm(Perm.AdminUnbind)) {
    data.push({ label: '全局邮箱管理', to: '/admin/mail', icon: 'ri-mail-settings-line' })
  }
  if (data.length > 0) groups.push({ title: '账号与数据', items: data })

  if (
    hasPerm(Perm.AdminInvites) ||
    hasPerm(Perm.AdminAnnouncements) ||
    hasPerm(Perm.AdminAudit) ||
    hasPerm(Perm.AdminSystem)
  ) {
    groups.push({
      title: '运营与维护',
      items: [{ label: '运维与系统设置', to: '/admin/ops', icon: 'ri-settings-4-line' }],
    })
  }
  return groups
})

const storageLimit = computed(() => session.user?.quotas?.storage ?? -1)
const quotaPct = computed(() => {
  if (!session.user || storageLimit.value <= 0) return 0
  return Math.min(100, Math.round((session.user.storageUsed / storageLimit.value) * 100))
})
const unreadAnnCount = computed(() => announcements.value.filter((a) => !a.isRead).length)
const activeTicker = computed(() => announcements.value.find((a) => a.kind === 'ticker'))

function goBackUser() {
  drawerOpen.value = false
  void router.push('/files')
}

function openProfile() {
  newDisplayName.value = session.user?.displayName || ''
  profileOpen.value = true
}

async function loadAnnouncements() {
  announcements.value = (await api.get<Announcement[]>('/api/announcements').catch(() => [])) || []
}

async function markRead(id: number) {
  await api.post(`/api/announcements/${id}/read`)
  const target = announcements.value.find((x) => x.id === id)
  if (target) target.isRead = true
}

async function saveProfile() {
  try {
    await api.patch('/api/auth/profile', { displayName: newDisplayName.value })
    await refreshSession()
    toast.success('昵称已更新')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '保存失败')
  }
}

async function savePassword() {
  try {
    await api.post('/api/auth/password', { oldPassword: oldPwd.value, newPassword: newPwd.value })
    toast.success('密码已修改，请重新登录')
    await refreshSession()
    await router.push('/login')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '修改失败')
  }
}

async function doLogout() {
  await logout()
  await router.push('/login')
}

onMounted(loadAnnouncements)
</script>
