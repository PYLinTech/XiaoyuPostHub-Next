<script setup lang="ts">
import { computed, ref } from 'vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import { formatTime } from '@/lib/format'
import { renderSafeMarkdown } from '@/lib/markdown'
import { useAnnouncements } from '@/stores/announcements'
import { useSession } from '@/stores/session'

const session = useSession()
const annStore = useAnnouncements()
const markingAll = ref(false)

const items = computed(() => annStore.state.items)
const loading = computed(() => annStore.state.loading)
const open = computed(() => annStore.state.modalOpen)
const unreadCount = annStore.unreadCount

function kindLabel(kind: string): string {
  if (kind === 'ticker') return '顶部横幅'
  if (kind === 'message') return '站内通知'
  return '系统公告'
}

async function onMarkAllRead(): Promise<void> {
  if (markingAll.value) return
  markingAll.value = true
  try {
    await annStore.markAllRead()
  } finally {
    markingAll.value = false
  }
}
</script>

<template>
  <AppModal
    :open="open"
    title="系统公告与通知"
    width="md"
    @close="annStore.closeAnnouncements()"
  >
    <template #actions>
      <AppButton
        v-if="session.state.authenticated && unreadCount > 0"
        size="sm"
        variant="ghost"
        :loading="markingAll"
        @click="onMarkAllRead"
      >
        全部标为已读
      </AppButton>
      <button
        type="button"
        class="ann-refresh-btn"
        title="刷新公告"
        aria-label="刷新公告"
        :disabled="loading"
        @click="annStore.loadAnnouncements()"
      >
        <AppIcon name="refresh" :size="16" :class="{ 'ann-spin': loading }" />
      </button>
    </template>

    <div v-if="loading && items.length === 0" class="ann-loading">
      <span class="spinner" />
      <span class="faint">正在加载公告…</span>
    </div>

    <AppEmpty
      v-else-if="items.length === 0"
      icon="bell"
      title="暂无系统公告或通知"
    />

    <div v-else class="ann-list">
      <article v-for="a in items" :key="a.id" class="ann-card">
        <header class="ann-card__head">
          <div class="ann-card__title-wrap">
            <span
              v-if="session.state.authenticated && !a.isRead"
              class="ann-dot"
              title="未读"
            />
            <strong class="ann-card__title">{{ a.title || '全站公告' }}</strong>
            <span class="badge">{{ kindLabel(a.kind) }}</span>
            <span v-if="a.pinned" class="badge badge--accent">置顶</span>
          </div>
          <div class="ann-card__meta">
            <span class="faint">{{ formatTime(a.createdAt) }}</span>
            <AppButton
              v-if="session.state.authenticated && !a.isRead"
              size="sm"
              variant="ghost"
              @click="annStore.markRead(a.id)"
            >
              标为已读
            </AppButton>
          </div>
        </header>

        <div class="ann-md" v-html="renderSafeMarkdown(a.body)" />
      </article>
    </div>
  </AppModal>
</template>

<style scoped>
.ann-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-8) 0;
  font-size: var(--fs-sm);
}

.ann-list {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.ann-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.ann-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding-bottom: var(--sp-2);
  border-bottom: 1px solid var(--c-border-line);
}

.ann-card__title-wrap {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.ann-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--c-accent);
  flex: none;
}

.ann-card__title {
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.ann-card__meta {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.ann-md {
  font-size: var(--fs-sm);
  line-height: 1.6;
  color: var(--c-text);
  word-break: break-word;
}

.ann-md :deep(p) {
  margin: var(--sp-1) 0;
}

.ann-md :deep(p:first-child) {
  margin-top: 0;
}

.ann-md :deep(p:last-child) {
  margin-bottom: 0;
}

.ann-md :deep(ul),
.ann-md :deep(ol) {
  margin: var(--sp-1) 0;
  padding-left: var(--sp-5);
}

.ann-md :deep(code) {
  font-family: var(--font-mono);
  font-size: 0.9em;
  padding: 1px 5px;
  border-radius: var(--r-sm);
  background: var(--c-surface-sunken);
}

.ann-md :deep(pre) {
  margin: var(--sp-2) 0;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-md);
  background: var(--c-surface-sunken);
  overflow-x: auto;
}

.ann-md :deep(blockquote) {
  margin: var(--sp-2) 0;
  padding: var(--sp-1) var(--sp-3);
  border-left: 3px solid var(--c-accent);
  color: var(--c-text-muted);
}

.ann-md :deep(a) {
  color: var(--c-accent);
  text-decoration: underline;
}

.ann-md :deep(img) {
  max-width: 100%;
  height: auto;
  border-radius: var(--r-sm);
}

.ann-refresh-btn {
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.ann-refresh-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.ann-refresh-btn:disabled {
  opacity: 0.6;
  cursor: default;
}

.ann-spin {
  animation: ann-rotate 0.8s linear infinite;
}

@keyframes ann-rotate {
  from {
    transform: rotate(0deg);
  }
  to {
    transform: rotate(360deg);
  }
}
</style>
