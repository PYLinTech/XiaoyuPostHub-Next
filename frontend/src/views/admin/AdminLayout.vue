<template>
  <AppShell page-title="系统管理后台">
    <div class="row--wrap" style="margin-bottom: var(--sp-4)">
      <router-link v-if="hasPerm(Perm.AdminSystem)" class="btn btn--sm" active-class="btn--primary" to="/admin/overview">概览</router-link>
      <router-link v-if="hasPerm(Perm.AdminStorage)" class="btn btn--sm" active-class="btn--primary" to="/admin/storages">存储池管理</router-link>
      <router-link v-if="hasPerm(Perm.AdminUsers) || hasPerm(Perm.AdminGroups)" class="btn btn--sm" active-class="btn--primary" to="/admin/users">用户与组</router-link>
      <router-link v-if="hasPerm(Perm.AdminFiles)" class="btn btn--sm" active-class="btn--primary" to="/admin/files">文件池与归档</router-link>
      <router-link v-if="hasPerm(Perm.AdminMail) || hasPerm(Perm.AdminUnbind)" class="btn btn--sm" active-class="btn--primary" to="/admin/mail">全局邮件</router-link>
      <router-link
        v-if="hasPerm(Perm.AdminInvites) || hasPerm(Perm.AdminAnnouncements) || hasPerm(Perm.AdminAudit) || hasPerm(Perm.AdminSystem)"
        class="btn btn--sm"
        active-class="btn--primary"
        to="/admin/ops"
      >
        运维与设置
      </router-link>
    </div>
    <slot />
  </AppShell>
</template>

<script setup lang="ts">
import { Perm } from '../../api/types'
import AppShell from '../../components/AppShell.vue'
import { hasPerm } from '../../stores/session'
</script>
