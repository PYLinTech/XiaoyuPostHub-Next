import { createRouter, createWebHistory } from 'vue-router'
import { hasAnyAdminPerm, refreshSession, session } from '../stores/session'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', redirect: '/files' },
    { path: '/setup', component: () => import('../views/SetupView.vue'), meta: { public: true } },
    { path: '/login', component: () => import('../views/AuthView.vue'), meta: { public: true } },
    { path: '/register', component: () => import('../views/AuthView.vue'), meta: { public: true } },
    { path: '/s/:id', component: () => import('../views/PublicShareView.vue'), meta: { public: true } },
    { path: '/p/:code', component: () => import('../views/PublicShareView.vue'), meta: { public: true } },

    { path: '/files', component: () => import('../views/FilesView.vue') },
    { path: '/mail', component: () => import('../views/MailView.vue') },
    { path: '/shares', component: () => import('../views/SharesView.vue') },
    { path: '/direct-links', component: () => import('../views/DirectLinksView.vue') },
    { path: '/archive', component: () => import('../views/ArchiveView.vue') },
    { path: '/apikeys', component: () => import('../views/ApiKeysView.vue') },

    { path: '/admin', redirect: '/admin/overview', meta: { admin: true } },
    { path: '/admin/overview', component: () => import('../views/admin/AdminOverviewView.vue'), meta: { admin: true } },
    { path: '/admin/storages', component: () => import('../views/admin/AdminStoragesView.vue'), meta: { admin: true } },
    { path: '/admin/users', component: () => import('../views/admin/AdminUsersGroupsView.vue'), meta: { admin: true } },
    { path: '/admin/files', component: () => import('../views/admin/AdminFilesView.vue'), meta: { admin: true } },
    { path: '/admin/mail', component: () => import('../views/admin/AdminMailView.vue'), meta: { admin: true } },
    { path: '/admin/ops', component: () => import('../views/admin/AdminOpsView.vue'), meta: { admin: true } },

    { path: '/:pathMatch(.*)*', redirect: '/files' },
  ],
})

router.beforeEach(async (to) => {
  if (!session.loaded) {
    await refreshSession().catch(() => undefined)
  }
  if (session.setup?.needsSetup && to.path !== '/setup') {
    return '/setup'
  }
  if (!session.setup?.needsSetup && to.path === '/setup') {
    return session.guest ? '/login' : '/files'
  }
  if (!to.meta.public && session.guest) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }
  if (to.meta.admin && !hasAnyAdminPerm()) {
    return '/files'
  }
  return true
})

export default router
