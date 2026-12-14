import { createRouter, createWebHistory } from 'vue-router'
import { Perm } from '@/api/types'
import { bootstrap, useSession } from '@/stores/session'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    bare?: boolean
    requiresAuth?: boolean
    requiredPerm?: number
    requiredAnyPerm?: number[]
    requiredFeature?: 'mail' | 'directLinks' | 'api'
  }
}

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', redirect: '/files' },
    {
      path: '/setup',
      name: 'setup',
      component: () => import('@/views/SetupView.vue'),
      meta: { title: '初始化', bare: true },
    },
    {
      path: '/login',
      name: 'login',
      component: () => import('@/views/LoginView.vue'),
      meta: { title: '登录', bare: true },
    },
    {
      path: '/register',
      name: 'register',
      component: () => import('@/views/RegisterView.vue'),
      meta: { title: '注册', bare: true },
    },
    {
      path: '/pickup',
      name: 'pickup',
      component: () => import('@/views/PickupView.vue'),
      meta: { title: '取件码' },
    },
    {
      path: '/files/:path(.*)*',
      name: 'files',
      component: () => import('@/views/FilesView.vue'),
      meta: { title: '文件', requiresAuth: true },
    },
    {
      path: '/mail',
      name: 'mail',
      component: () => import('@/views/MailView.vue'),
      meta: {
        title: '邮件',
        requiresAuth: true,
        requiredPerm: Perm.MailAccess,
        requiredFeature: 'mail',
      },
    },
    {
      path: '/shares',
      name: 'shares',
      component: () => import('@/views/SharesView.vue'),
      meta: { title: '我的分享', requiresAuth: true, requiredPerm: Perm.Share },
    },
    {
      path: '/direct-links',
      name: 'direct-links',
      component: () => import('@/views/DirectLinksView.vue'),
      meta: {
        title: '直链管理',
        requiresAuth: true,
        requiredPerm: Perm.DirectLink,
        requiredFeature: 'directLinks',
      },
    },
    {
      path: '/archive',
      name: 'archive',
      component: () => import('@/views/ArchiveView.vue'),
      meta: { title: '回收站', requiresAuth: true, requiredPerm: Perm.ManageOwnNodes },
    },
    {
      path: '/apikeys',
      name: 'apikeys',
      component: () => import('@/views/ApiKeysView.vue'),
      meta: {
        title: 'API 密钥',
        requiresAuth: true,
        requiredPerm: Perm.API,
        requiredFeature: 'api',
      },
    },
    {
      path: '/admin',
      name: 'admin-root',
      component: { render: () => null },
      meta: { requiresAuth: true },
    },
    {
      path: '/admin/overview',
      name: 'admin-overview',
      component: () => import('@/views/admin/AdminOverviewView.vue'),
      meta: { title: '运行概览 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminSystem },
    },
    {
      path: '/admin/storages',
      name: 'admin-storages',
      component: () => import('@/views/admin/AdminStoragesView.vue'),
      meta: { title: '存储池管理 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminStorage },
    },
    {
      path: '/admin/users',
      name: 'admin-users',
      component: () => import('@/views/admin/AdminUsersGroupsView.vue'),
      meta: {
        title: '用户与用户组 · 管理中心',
        requiresAuth: true,
        requiredAnyPerm: [Perm.AdminUsers, Perm.AdminGroups],
      },
    },
    {
      path: '/admin/files',
      name: 'admin-files',
      component: () => import('@/views/admin/AdminFilesView.vue'),
      meta: { title: '文件池与系统回收站 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminFiles },
    },
    {
      path: '/admin/mail',
      name: 'admin-mail',
      component: () => import('@/views/admin/AdminMailView.vue'),
      meta: {
        title: '全局邮箱管理 · 管理中心',
        requiresAuth: true,
        requiredAnyPerm: [Perm.AdminMail, Perm.AdminUnbind],
      },
    },
    {
      path: '/admin/database',
      name: 'admin-database',
      component: () => import('@/views/admin/AdminDatabaseView.vue'),
      meta: { title: '数据库维护 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminSystem },
    },
    {
      path: '/admin/announcements',
      name: 'admin-announcements',
      component: () => import('@/views/admin/AdminAnnouncementsView.vue'),
      meta: {
        title: '公告与通知 · 管理中心',
        requiresAuth: true,
        requiredPerm: Perm.AdminAnnouncements,
      },
    },
    {
      path: '/admin/invites',
      name: 'admin-invites',
      component: () => import('@/views/admin/AdminInvitesView.vue'),
      meta: { title: '注册邀请码 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminInvites },
    },
    {
      path: '/admin/audit',
      name: 'admin-audit',
      component: () => import('@/views/admin/AdminAuditView.vue'),
      meta: {
        title: '审计与流量 · 管理中心',
        requiresAuth: true,
        requiredAnyPerm: [Perm.AdminAudit, Perm.AdminSystem],
      },
    },
    {
      path: '/admin/settings',
      name: 'admin-settings',
      component: () => import('@/views/admin/AdminSettingsView.vue'),
      meta: { title: '系统设置 · 管理中心', requiresAuth: true, requiredPerm: Perm.AdminSystem },
    },
    {
      path: '/s/:id',
      name: 'share-public',
      component: () => import('@/views/SharePublicView.vue'),
      meta: { title: '文件分享', bare: true },
    },
    { path: '/:pathMatch(.*)*', redirect: '/login' },
  ],
})

export function applyDocumentTitle(pageTitle?: string): void {
  const siteName = useSession().state.siteName || 'XiaoyuPostHub'
  document.title = pageTitle ? `${pageTitle} · ${siteName}` : siteName
}

function checkFeatureEnabled(feature: 'mail' | 'directLinks' | 'api', session: ReturnType<typeof useSession>): boolean {
  if (feature === 'mail') return session.mailEnabled.value
  if (feature === 'directLinks') return session.directLinksEnabled.value
  return session.apiEnabled.value
}

router.beforeEach(async (to) => {
  const session = useSession()
  if (!session.state.ready) {
    await bootstrap()
  }

  if (session.state.setup?.needsSetup && to.name !== 'setup') {
    return { name: 'setup' }
  }

  if (to.name === 'setup' && session.state.setup && !session.state.setup.needsSetup) {
    return { name: 'login' }
  }

  if (to.meta.requiresAuth && !session.state.authenticated) {
    return { name: 'login', query: { next: to.fullPath } }
  }

  if ((to.name === 'login' || to.name === 'register') && session.state.authenticated) {
    return { name: 'files' }
  }

  if (session.state.authenticated) {
    if (to.name === 'admin-root') {
      return session.firstAdminRoute.value
    }
    if (to.meta.requiredFeature && !checkFeatureEnabled(to.meta.requiredFeature, session)) {
      return { name: 'files' }
    }
    if (to.meta.requiredPerm !== undefined && !session.can(to.meta.requiredPerm)) {
      if (to.path.startsWith('/admin') && session.hasAnyAdminPerm.value) {
        const target = session.firstAdminRoute.value
        return target === to.path ? { name: 'files' } : target
      }
      return { name: 'files' }
    }
    if (to.meta.requiredAnyPerm && !session.canAny(...to.meta.requiredAnyPerm)) {
      if (to.path.startsWith('/admin') && session.hasAnyAdminPerm.value) {
        const target = session.firstAdminRoute.value
        return target === to.path ? { name: 'files' } : target
      }
      return { name: 'files' }
    }
    if (to.path.startsWith('/admin') && !session.hasAnyAdminPerm.value) {
      return { name: 'files' }
    }
  }

  return true
})

router.afterEach((to) => {
  applyDocumentTitle(to.meta.title)
})
