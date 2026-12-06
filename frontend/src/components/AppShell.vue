<template>
  <div class="flex h-dvh w-screen overflow-hidden bg-white text-gray-900 dark:bg-gray-900 dark:text-gray-100">
    <!-- 移动端抽屉遮罩 -->
    <div
      v-if="drawerOpen"
      class="fixed inset-0 z-40 bg-gray-900/50 backdrop-blur-[1px] lg:hidden"
      @click="drawerOpen = false"
    ></div>

    <!-- 移动端抽屉导航 -->
    <aside
      class="fixed inset-y-0 left-0 z-50 flex w-64 flex-col border-r border-gray-200 bg-white transition-transform duration-200 dark:border-gray-800 dark:bg-gray-950 lg:hidden"
      :class="drawerOpen ? 'translate-x-0' : '-translate-x-full'"
    >
      <div class="flex h-12 items-center justify-between border-b border-gray-200 px-3.5 dark:border-gray-800">
        <router-link :to="isAdminMode ? '/admin/overview' : '/files'" class="flex min-w-0 items-center gap-2.5" @click="drawerOpen = false">
          <img :src="logoUrl" alt="Logo" class="h-7 w-7 shrink-0" />
          <span class="truncate text-sm font-bold text-gray-900 dark:text-white">
            {{ session.setup?.siteName || 'XiaoyuPostHub' }}
          </span>
        </router-link>
        <button
          type="button"
          class="inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-500 hover:bg-gray-100 dark:text-gray-400 dark:hover:bg-gray-800"
          @click="drawerOpen = false"
        >
          <i class="ri-close-line text-lg"></i>
        </button>
      </div>

      <nav class="thin-scroll flex-1 space-y-1 overflow-y-auto px-2.5 py-3">
        <template v-if="!isAdminMode">
          <router-link
            v-for="item in userNavItems"
            :key="item.to"
            :to="item.to"
            class="flex items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition-colors"
            :class="
              route.path.startsWith(item.to)
                ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300'
                : 'text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800'
            "
            @click="drawerOpen = false"
          >
            <i :class="item.icon" class="text-base"></i>
            <span>{{ item.label }}</span>
          </router-link>
          <router-link
            v-if="hasAnyAdminPerm()"
            to="/admin/overview"
            class="mt-2 flex items-center gap-2.5 border-t border-gray-200 px-3 pt-3 pb-2 text-sm font-medium text-gray-700 hover:text-blue-600 dark:border-gray-800 dark:text-gray-300"
            @click="drawerOpen = false"
          >
            <i class="ri-shield-star-line text-base text-blue-600 dark:text-blue-400"></i>
            <span>管理控制台</span>
          </router-link>
        </template>

        <template v-else>
          <router-link
            to="/files"
            class="mb-2 flex items-center gap-2 rounded-lg px-3 py-1.5 text-xs font-medium text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="drawerOpen = false"
          >
            <i class="ri-arrow-left-line"></i>
            <span>返回网盘工作台</span>
          </router-link>
          <template v-for="grp in adminNavGroups" :key="grp.title">
            <div class="px-3 pt-2.5 pb-1 text-[11px] font-semibold tracking-wider text-gray-400 uppercase dark:text-gray-500">
              {{ grp.title }}
            </div>
            <router-link
              v-for="item in grp.items"
              :key="item.to"
              :to="item.to"
              class="flex items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition-colors"
              :class="
                route.path.startsWith(item.to)
                  ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300'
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

      <div v-if="session.user" class="border-t border-gray-200 px-3.5 py-3 dark:border-gray-800">
        <div class="mb-1.5 flex items-center justify-between text-xs">
          <span class="text-gray-500 dark:text-gray-400">存储配额</span>
          <span class="font-medium text-gray-800 dark:text-gray-200">
            {{ formatBytes(session.user.storageUsed) }}
            <template v-if="storageLimit > 0"> / {{ formatBytes(storageLimit) }}</template>
            <template v-else> / 不限</template>
          </span>
        </div>
        <FwbProgress size="sm" :progress="quotaPct" :color="quotaPct > 90 ? 'red' : quotaPct > 75 ? 'yellow' : 'blue'" />
        <div class="mt-2 flex items-center justify-between text-xs text-gray-500">
          <span>{{ session.user.displayName || session.user.account }}</span>
          <FwbBadge size="xs" type="default">{{ session.user.groupName }}</FwbBadge>
        </div>
      </div>
    </aside>

    <!-- 桌面端 56px 主图标导航轨（Rail） -->
    <aside class="hidden w-14 shrink-0 flex-col items-center border-r border-gray-200 bg-gray-50 py-2.5 dark:border-gray-800 dark:bg-gray-950 lg:flex">
      <router-link
        :to="isAdminMode ? '/admin/overview' : '/files'"
        :title="session.setup?.siteName || 'XiaoyuPostHub'"
        class="flex h-10 w-10 items-center justify-center rounded-lg transition-transform hover:scale-105"
      >
        <img :src="logoUrl" alt="Logo" class="h-8 w-8 shrink-0" />
      </router-link>

      <nav class="mt-3 flex flex-1 flex-col items-center gap-1">
        <router-link
          v-for="item in userNavItems"
          :key="item.to"
          :to="item.to"
          :title="item.label"
          class="relative flex h-10 w-10 items-center justify-center rounded-lg text-lg transition-colors"
          :class="
            !isAdminMode && route.path.startsWith(item.to)
              ? 'bg-blue-50 text-blue-600 dark:bg-blue-950/70 dark:text-blue-400'
              : 'text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-gray-100'
          "
        >
          <span
            v-if="!isAdminMode && route.path.startsWith(item.to)"
            class="absolute -left-2 h-5 w-1 rounded-r bg-blue-600 dark:bg-blue-400"
          ></span>
          <i :class="item.icon"></i>
        </router-link>

        <div v-if="hasAnyAdminPerm()" class="my-1.5 h-px w-6 bg-gray-200 dark:bg-gray-800"></div>

        <router-link
          v-if="hasAnyAdminPerm()"
          to="/admin/overview"
          title="系统管理控制台"
          class="relative flex h-10 w-10 items-center justify-center rounded-lg text-lg transition-colors"
          :class="
            isAdminMode
              ? 'bg-blue-50 text-blue-600 dark:bg-blue-950/70 dark:text-blue-400'
              : 'text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-gray-100'
          "
        >
          <span v-if="isAdminMode" class="absolute -left-2 h-5 w-1 rounded-r bg-blue-600 dark:bg-blue-400"></span>
          <i class="ri-shield-star-line"></i>
        </router-link>
      </nav>

      <!-- 底部功能图标 -->
      <div class="flex flex-col items-center gap-1 border-t border-gray-200 pt-2.5 dark:border-gray-800">
        <button
          type="button"
          title="系统公告与通知"
          class="relative flex h-9 w-9 items-center justify-center rounded-lg text-base text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-gray-100"
          @click="annOpen = true"
        >
          <i class="ri-notification-3-line"></i>
          <span
            v-if="unreadAnnCount > 0"
            class="absolute top-1.5 right-1.5 h-2 w-2 rounded-full bg-blue-600 ring-2 ring-gray-50 dark:ring-gray-950"
          ></span>
        </button>

        <button
          type="button"
          :title="session.theme === 'dark' ? '切换浅色主题' : '切换深色主题'"
          class="flex h-9 w-9 items-center justify-center rounded-lg text-base text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-gray-100"
          @click="toggleTheme"
        >
          <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
        </button>

        <button
          type="button"
          :title="`个人设置：${session.user?.displayName || session.user?.account || ''}`"
          class="flex h-9 w-9 items-center justify-center rounded-lg text-xs font-semibold text-blue-700 bg-blue-50 hover:bg-blue-100 dark:bg-blue-950/80 dark:text-blue-300 dark:hover:bg-blue-900/70"
          @click="openProfile"
        >
          {{ userInitial }}
        </button>

        <button
          type="button"
          title="退出登录"
          class="flex h-9 w-9 items-center justify-center rounded-lg text-base text-gray-500 hover:bg-red-50 hover:text-red-600 dark:text-gray-400 dark:hover:bg-red-950/60 dark:hover:text-red-400"
          @click="doLogout"
        >
          <i class="ri-logout-box-r-line"></i>
        </button>
      </div>
    </aside>

    <!-- 主工作区：全宽全高无边距无嵌套卡片 -->
    <div class="flex min-w-0 flex-1 flex-col overflow-hidden bg-white dark:bg-gray-900">
      <!-- 仅移动端顶部条 -->
      <header class="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-gray-200 bg-white px-3 dark:border-gray-800 dark:bg-gray-900 lg:hidden">
        <div class="flex min-w-0 items-center gap-2">
          <button
            type="button"
            class="inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="drawerOpen = true"
          >
            <i class="ri-menu-line text-lg"></i>
          </button>
          <img :src="logoUrl" alt="Logo" class="h-6 w-6 shrink-0" />
          <span class="truncate text-sm font-semibold text-gray-900 dark:text-white">
            {{ pageTitle || session.setup?.siteName || 'XiaoyuPostHub' }}
          </span>
        </div>

        <div class="flex items-center gap-1">
          <button
            type="button"
            class="relative inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="annOpen = true"
          >
            <i class="ri-notification-3-line text-base"></i>
            <span v-if="unreadAnnCount > 0" class="absolute top-1.5 right-1.5 h-1.5 w-1.5 rounded-full bg-blue-600"></span>
          </button>
          <button
            type="button"
            class="inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="toggleTheme"
          >
            <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'" class="text-base"></i>
          </button>
          <button
            type="button"
            class="inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="openProfile"
          >
            <i class="ri-user-3-line text-base"></i>
          </button>
          <button
            type="button"
            class="inline-flex h-8 w-8 items-center justify-center rounded-lg text-gray-600 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-gray-800"
            @click="doLogout"
          >
            <i class="ri-logout-box-r-line text-base"></i>
          </button>
        </div>
      </header>

      <!-- 全幅通知/警告条幅（无圆角卡片间距） -->
      <div
        v-if="activeTicker && !tickerDismissed"
        class="flex shrink-0 items-center justify-between gap-3 border-b border-blue-200 bg-blue-50/90 px-4 py-1.5 text-xs text-blue-900 dark:border-blue-900 dark:bg-blue-950/60 dark:text-blue-200"
      >
        <div class="flex min-w-0 items-center gap-2 truncate">
          <i class="ri-megaphone-line shrink-0 text-blue-600 dark:text-blue-400"></i>
          <span v-if="activeTicker.title" class="font-semibold">{{ activeTicker.title }}：</span>
          <span class="truncate">{{ activeTicker.body }}</span>
        </div>
        <button
          type="button"
          class="shrink-0 rounded p-0.5 text-blue-700 hover:bg-blue-100 dark:text-blue-300 dark:hover:bg-blue-900"
          @click="tickerDismissed = true"
        >
          <i class="ri-close-line"></i>
        </button>
      </div>

      <div
        v-if="session.setup && !session.setup.storageConfigured"
        class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-amber-200 bg-amber-50 px-4 py-1.5 text-xs text-amber-900 dark:border-amber-900 dark:bg-amber-950/50 dark:text-amber-200"
      >
        <div class="flex items-center gap-2">
          <i class="ri-alert-line text-amber-600 dark:text-amber-400"></i>
          <span>系统尚未配置处于「启用」状态的存储池，上传与入站收信暂不可用。</span>
        </div>
        <router-link
          v-if="hasPerm(Perm.AdminStorage)"
          to="/admin/storages"
          class="font-semibold text-amber-800 underline hover:no-underline dark:text-amber-300"
        >
          立即配置存储池 →
        </router-link>
      </div>

      <!-- 主视图插槽：占满剩余 100% 宽高 -->
      <main class="flex min-h-0 flex-1 flex-col overflow-hidden">
        <slot />
      </main>
    </div>

    <!-- 公告列表弹窗 -->
    <FwbModal v-if="annOpen" size="lg" @close="annOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">系统公告与通知</div>
      </template>
      <template #body>
        <div class="divide-y divide-gray-200 dark:divide-gray-800">
          <div v-if="announcements.length === 0" class="py-8 text-center text-sm text-gray-500">暂无公告</div>
          <div v-for="a in announcements" :key="a.id" class="py-3.5 first:pt-0 last:pb-0">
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
          <div v-if="session.user" class="flex items-center justify-between border-b border-gray-200 pb-3 text-xs text-gray-500 dark:border-gray-700 dark:text-gray-400">
            <span>账号：{{ session.user.account }}</span>
            <FwbBadge size="xs" type="default">{{ session.user.groupName }}</FwbBadge>
          </div>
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
import { FwbBadge, FwbButton, FwbInput, FwbModal, FwbProgress } from 'flowbite-vue'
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
const userInitial = computed(() => {
  const name = (session.user?.displayName || session.user?.account || 'U').trim()
  return name.slice(0, 1).toUpperCase()
})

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
