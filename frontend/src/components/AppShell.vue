<template>
  <div class="app-shell">
    <div v-if="drawerOpen" class="scrim" @click="drawerOpen = false"></div>

    <aside class="sidebar" :class="{ open: drawerOpen }">
      <div class="brand">
        <div class="brand__logo"><i class="ri-cloud-line"></i></div>
        <span class="truncate">{{ session.setup?.siteName || 'XiaoyuPostHub' }}</span>
      </div>

      <nav class="nav-list">
        <router-link class="nav-item" active-class="active" to="/files" @click="drawerOpen = false">
          <i class="ri-folder-3-line"></i> 我的网盘
        </router-link>
        <router-link
          v-if="session.setup?.mailEnabled && hasPerm(Perm.MailAccess)"
          class="nav-item"
          active-class="active"
          to="/mail"
          @click="drawerOpen = false"
        >
          <i class="ri-mail-line"></i> 我的邮箱
        </router-link>
        <router-link
          v-if="hasPerm(Perm.Share)"
          class="nav-item"
          active-class="active"
          to="/shares"
          @click="drawerOpen = false"
        >
          <i class="ri-share-line"></i> 我的分享
        </router-link>
        <router-link
          v-if="session.setup?.directLinkEnabled && hasPerm(Perm.DirectLink)"
          class="nav-item"
          active-class="active"
          to="/direct-links"
          @click="drawerOpen = false"
        >
          <i class="ri-links-line"></i> 直链管理
        </router-link>
        <router-link class="nav-item" active-class="active" to="/archive" @click="drawerOpen = false">
          <i class="ri-delete-bin-line"></i> 回收站
        </router-link>
        <router-link
          v-if="session.setup?.apiEnabled && hasPerm(Perm.API)"
          class="nav-item"
          active-class="active"
          to="/apikeys"
          @click="drawerOpen = false"
        >
          <i class="ri-key-2-line"></i> API 密钥
        </router-link>
        <router-link
          v-if="hasAnyAdminPerm()"
          class="nav-item"
          active-class="active"
          to="/admin/overview"
          @click="drawerOpen = false"
        >
          <i class="ri-shield-star-line"></i> 管理后台
        </router-link>
      </nav>

      <div v-if="session.user" class="quota-box">
        <div class="row--between" style="font-size: var(--fs-xs)">
          <span class="muted">网盘空间</span>
          <span>
            {{ formatBytes(session.user.storageUsed) }}
            <template v-if="storageLimit > 0"> / {{ formatBytes(storageLimit) }}</template>
            <template v-else> / 无限制</template>
          </span>
        </div>
        <div class="progress">
          <div class="progress__bar" :style="{ width: quotaPct + '%' }"></div>
        </div>
        <div class="muted" style="font-size: 11px">
          用户组：<strong style="color: var(--c-text)">{{ session.user.groupName }}</strong>
        </div>
      </div>
    </aside>

    <div class="app-main">
      <header class="topbar">
        <div class="row">
          <button class="btn btn--ghost btn--icon mobile-only" type="button" @click="drawerOpen = !drawerOpen">
            <i class="ri-menu-line"></i>
          </button>
          <slot name="title">
            <strong style="font-size: var(--fs-md)">{{ pageTitle }}</strong>
          </slot>
        </div>

        <div class="row">
          <button class="btn btn--ghost btn--sm" type="button" @click="annOpen = true">
            <i class="ri-notification-3-line"></i>
            <span>公告</span>
            <span v-if="unreadAnnCount > 0" class="badge badge--accent">{{ unreadAnnCount }}</span>
          </button>
          <button class="btn btn--ghost btn--icon" type="button" :title="session.theme === 'dark' ? '切换浅色' : '切换深色'" @click="toggleTheme">
            <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
          </button>
          <button class="btn btn--sm" type="button" @click="profileOpen = true">
            <i class="ri-user-3-line"></i>
            <span>{{ session.user?.displayName || session.user?.account }}</span>
          </button>
          <button class="btn btn--ghost btn--icon" type="button" title="退出登录" @click="doLogout">
            <i class="ri-logout-box-r-line"></i>
          </button>
        </div>
      </header>

      <div v-if="session.setup && !session.setup.storageConfigured" class="banner-warn">
        <div class="row">
          <i class="ri-alert-line"></i>
          <span>系统尚未配置处于「启用」状态的存储池，上传与入站收信暂不可用。</span>
        </div>
        <router-link v-if="hasPerm(Perm.AdminStorage)" class="btn btn--sm btn--primary" to="/admin/storages">
          立即创建存储池
        </router-link>
      </div>

      <main class="page-body">
        <slot />
      </main>
    </div>

    <Modal :open="annOpen" title="系统公告与通知" @close="annOpen = false">
      <div class="stack">
        <div v-if="announcements.length === 0" class="muted" style="padding: 20px; text-align: center">暂无公告</div>
        <div
          v-for="a in announcements"
          :key="a.id"
          class="card card--pad"
          style="padding: 14px"
        >
          <div class="row--between" style="margin-bottom: 6px">
            <strong>{{ a.title || (a.kind === 'ticker' ? '全站通知' : '系统公告') }}</strong>
            <div class="row">
              <span v-if="a.pinned" class="badge badge--accent">置顶</span>
              <button v-if="!a.isRead" class="btn btn--sm" type="button" @click="markRead(a.id)">标为已读</button>
            </div>
          </div>
          <p style="margin: 0; white-space: pre-wrap; font-size: var(--fs-sm)">{{ a.body }}</p>
        </div>
      </div>
    </Modal>

    <Modal :open="profileOpen" title="个人设置" @close="profileOpen = false">
      <div class="stack">
        <div class="field">
          <label class="field__label">显示名称</label>
          <div class="row">
            <input v-model="newDisplayName" class="input" placeholder="输入显示昵称" />
            <button class="btn btn--primary" type="button" @click="saveProfile">保存</button>
          </div>
        </div>
        <hr style="border: none; border-top: 1px solid var(--c-border-line); width: 100%" />
        <div class="field">
          <label class="field__label">修改密码（至少 8 位）</label>
          <input v-model="oldPwd" class="input" type="password" placeholder="当前密码" />
          <input v-model="newPwd" class="input" type="password" placeholder="新密码" />
          <button class="btn" type="button" @click="savePassword">更新密码并重新登录</button>
        </div>
      </div>
    </Modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import { Perm, type Announcement } from '../api/types'
import { hasAnyAdminPerm, hasPerm, logout, refreshSession, session, toggleTheme } from '../stores/session'
import { toast } from '../stores/toast'
import { formatBytes } from '../utils/format'
import Modal from './Modal.vue'

defineProps<{ pageTitle?: string }>()

const router = useRouter()
const drawerOpen = ref(false)
const annOpen = ref(false)
const profileOpen = ref(false)
const announcements = ref<Announcement[]>([])

const newDisplayName = ref(session.user?.displayName || '')
const oldPwd = ref('')
const newPwd = ref('')

const storageLimit = computed(() => session.user?.quotas?.storage ?? -1)
const quotaPct = computed(() => {
  if (!session.user || storageLimit.value <= 0) return 0
  return Math.min(100, Math.round((session.user.storageUsed / storageLimit.value) * 100))
})
const unreadAnnCount = computed(() => announcements.value.filter((a) => !a.isRead).length)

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
