<template>
  <AppShell page-title="系统管理控制台">
    <div class="flex min-h-0 flex-1 overflow-hidden">
      <!-- 桌面端管理后台二级导航轨（贴边分割线） -->
      <aside class="hidden w-52 shrink-0 flex-col border-r border-gray-200 bg-gray-50/60 dark:border-gray-800 dark:bg-gray-950/60 lg:flex">
        <div class="flex h-13 shrink-0 items-center justify-between border-b border-gray-200 px-3.5 dark:border-gray-800">
          <span class="text-sm font-semibold text-gray-900 dark:text-white">管理控制台</span>
          <router-link
            to="/files"
            class="rounded px-2 py-1 text-xs font-medium text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-800 dark:hover:text-white"
          >
            ← 网盘
          </router-link>
        </div>

        <nav class="thin-scroll flex-1 overflow-y-auto px-2 py-2.5">
          <template v-for="grp in adminNavGroups" :key="grp.title">
            <div class="px-2.5 pt-2.5 pb-1 text-[11px] font-semibold tracking-wider text-gray-400 uppercase first:pt-0 dark:text-gray-500">
              {{ grp.title }}
            </div>
            <router-link
              v-for="item in grp.items"
              :key="item.to"
              :to="item.to"
              class="mb-0.5 flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors"
              :class="
                route.path.startsWith(item.to)
                  ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300'
                  : 'text-gray-700 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'
              "
            >
              <i :class="item.icon" class="text-base"></i>
              <span>{{ item.label }}</span>
            </router-link>
          </template>
        </nav>
      </aside>

      <!-- 右侧管理工作区主列 -->
      <div class="flex min-w-0 flex-1 flex-col overflow-hidden bg-white dark:bg-gray-900">
        <!-- 移动端管理页横向快捷切换 -->
        <div class="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-gray-200 bg-gray-50/70 px-3 py-1.5 dark:border-gray-800 dark:bg-gray-950/60 lg:hidden">
          <router-link
            v-for="item in flatAdminItems"
            :key="item.to"
            :to="item.to"
            class="shrink-0 rounded-md px-2.5 py-1 text-xs font-medium"
            :class="
              route.path.startsWith(item.to)
                ? 'bg-blue-50 text-blue-700 dark:bg-blue-950/70 dark:text-blue-300'
                : 'text-gray-600 hover:bg-gray-200/60 dark:text-gray-300 dark:hover:bg-gray-800'
            "
          >
            {{ item.label }}
          </router-link>
        </div>

        <slot />
      </div>
    </div>
  </AppShell>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { Perm } from '../../api/types'
import AppShell from '../../components/AppShell.vue'
import { hasPerm } from '../../stores/session'

const route = useRoute()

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

const flatAdminItems = computed(() => adminNavGroups.value.flatMap((g) => g.items))
</script>
