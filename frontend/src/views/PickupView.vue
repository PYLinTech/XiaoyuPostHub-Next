<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import logoUrl from '@/assets/logo.svg'
import PickupCodeFlow from '@/components/PickupCodeFlow.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'

const router = useRouter()
const session = useSession()
const hasResult = ref(false)
</script>

<template>
  <div v-if="session.state.authenticated" class="pickup-ws">
    <header class="pickup-ws__topbar">
      <div class="pickup-ws__left">
        <button
          type="button"
          class="pickup-ws__burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>
        <h1 class="pickup-ws__title">取件码</h1>
      </div>
    </header>

    <div class="pickup-ws__stage" :class="{ 'pickup-ws__stage--result': hasResult }">
      <PickupCodeFlow @resolved="hasResult = $event">
        <template #header>
          <header class="pickup-ws__card-head">
            <div class="pickup-ws__card-icon">
              <AppIcon name="key" :size="20" />
            </div>
            <h2 class="pickup-ws__card-title">请输入取件码</h2>
          </header>
        </template>
      </PickupCodeFlow>
    </div>
  </div>

  <div v-else class="pickup" :class="{ 'pickup--result': hasResult }">
    <PickupCodeFlow @resolved="hasResult = $event">
      <template #header>
        <header class="pickup__head">
          <img class="pickup__logo" :src="logoUrl" alt="" width="36" height="36" />
          <h1 class="page-head__title">取件码</h1>
          <AppButton variant="ghost" size="sm" @click="router.push('/login')">
            返回登录
          </AppButton>
        </header>
      </template>
    </PickupCodeFlow>
  </div>
</template>

<style scoped>
/* ---------------------------------------------------------------- 工作区模式（已登录） */

.pickup-ws {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-bg);
}

.pickup-ws__topbar {
  height: 52px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}

.pickup-ws__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
}

.pickup-ws__burger {
  display: none;
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.pickup-ws__burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .pickup-ws__burger {
    display: inline-flex;
  }
}

.pickup-ws__title {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--c-text);
}

.pickup-ws__stage {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6) var(--sp-4);
}

.pickup-ws__stage--result {
  justify-content: flex-start;
  padding-top: var(--sp-8);
}

.pickup-ws__card-head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-5) var(--sp-5) 0;
}

.pickup-ws__card-icon {
  width: 40px;
  height: 40px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.pickup-ws__card-title {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--c-text);
  line-height: 1.35;
}

/* ---------------------------------------------------------------- 独立公开模式（未登录） */

.pickup {
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6) var(--sp-4);
}

.pickup--result {
  justify-content: flex-start;
  padding-top: var(--sp-8);
}

.pickup__head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-5) var(--sp-5) 0;
}

.pickup__head .page-head__title {
  flex: 1;
  min-width: 0;
}

.pickup__logo {
  width: 36px;
  height: 36px;
  flex: none;
  display: block;
  animation: enter-mark 0.5s cubic-bezier(0.34, 1.32, 0.64, 1) both;
  animation-delay: 0.1s;
}

@media (prefers-reduced-motion: reduce) {
  .pickup__logo {
    animation: none;
  }
}
</style>
