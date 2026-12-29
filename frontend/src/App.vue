<script setup lang="ts">
import { computed, watch } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import { Perm } from '@/api/types'
import AnnouncementsModal from '@/components/AnnouncementsModal.vue'
import AppSideNav from '@/components/AppSideNav.vue'
import AppTickerBar from '@/components/AppTickerBar.vue'
import AppToast from '@/components/AppToast.vue'
import ProfileSettingsModal from '@/components/ProfileSettingsModal.vue'
import TransferDock from '@/components/TransferDock.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { applyDocumentTitle } from '@/router'
import { useAnnouncements } from '@/stores/announcements'
import { useSession } from '@/stores/session'
import { closeDrawer, drawerOpen } from '@/stores/shell'

const route = useRoute()
const router = useRouter()
const session = useSession()
const annStore = useAnnouncements()

const isBare = computed(
  () =>
    Boolean(route.meta.bare) ||
    (route.name === 'pickup' && !session.state.authenticated),
)
const viewKey = computed(() => (route.name === 'files' ? 'files' : route.path))

watch(
  () => route.path,
  () => {
    closeDrawer()
  },
)

watch(
  () => session.state.authenticated,
  (authed, was) => {
    if (was && !authed && route.meta.requiresAuth) {
      void router.push({ name: 'login', query: { next: route.fullPath } })
    }
  },
)

watch(
  () => session.state.siteName,
  () => applyDocumentTitle(route.meta.title),
)

watch(
  () => [session.state.ready, session.state.authenticated] as const,
  ([ready]) => {
    if (ready) {
      void annStore.loadAnnouncements()
    }
  },
  { immediate: true },
)
</script>

<template>
  <div v-if="!session.state.ready || route.matched.length === 0" class="boot">
    <span class="spinner" />
    <p class="muted">正在加载</p>
  </div>

  <div v-else-if="isBare" class="bare-shell">
    <AppTickerBar v-if="route.name !== 'setup' && route.name !== 'share-public'" />
    <div class="bare-shell__body">
      <RouterView v-slot="{ Component }">
        <Transition name="route-anim" mode="out-in" appear>
          <div :key="viewKey" class="route-anim">
            <component :is="Component" />
          </div>
        </Transition>
      </RouterView>
    </div>
  </div>

  <div v-else class="shell shell--workspace">
    <AppSideNav :open="drawerOpen" @close="closeDrawer" />
    <button
      v-if="drawerOpen"
      type="button"
      class="scrim"
      aria-label="关闭导航"
      @click="closeDrawer"
    />

    <div class="shell__main">
      <AppTickerBar />

      <div
        v-if="session.state.authenticated && session.state.setup && !session.state.setup.storageConfigured"
        class="shell-warn"
      >
        <div class="shell-warn__main">
          <AppIcon name="warning" :size="14" />
          <span>尚未配置启用中的存储池，上传与收信暂不可用。</span>
        </div>
        <button
          v-if="session.can(Perm.AdminStorage)"
          type="button"
          class="shell-warn__link"
          @click="router.push('/admin/storages')"
        >
          配置存储池
        </button>
      </div>

      <div class="shell__scroll">
        <main class="shell__content">
          <RouterView v-slot="{ Component }">
            <Transition name="route-anim" mode="out-in" appear>
              <div :key="viewKey" class="route-anim">
                <component :is="Component" />
              </div>
            </Transition>
          </RouterView>
        </main>
      </div>
    </div>
  </div>

  <TransferDock
    v-if="session.state.ready && (session.state.authenticated || route.name === 'share-public' || route.name === 'pickup')"
  />
  <AnnouncementsModal />
  <ProfileSettingsModal />
  <AppToast />
</template>

<style scoped>
.boot {
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
}

.bare-shell {
  min-height: 100vh;
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
}

.bare-shell__body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.bare-shell__body :deep(.route-anim) {
  flex: 1;
  display: flex;
  flex-direction: column;
}

.bare-shell__body :deep(.auth),
.bare-shell__body :deep(.pickup),
.bare-shell__body :deep(.sp-shell) {
  flex: 1;
  min-height: 0;
}

.shell-warn {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--sp-2);
  padding: 6px var(--sp-4);
  border-bottom: 1px solid color-mix(in srgb, var(--c-warn) 25%, var(--c-border));
  background: var(--c-warn-weak);
  color: var(--c-warn);
  font-size: var(--fs-xs);
}

.shell-warn__main {
  display: flex;
  align-items: center;
  gap: 6px;
}

.shell-warn__link {
  border: 0;
  padding: 0;
  background: transparent;
  color: inherit;
  font-size: var(--fs-xs);
  font-weight: 600;
  text-decoration: underline;
  cursor: pointer;
}
</style>
