<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ApiError, api } from '@/api/client'
import type { ArchiveBatch } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type ArchiveTab = 'all' | 'files' | 'folders'

const session = useSession()
const toasts = useToasts()
const listGate = createRequestGate()

const rawBatches = ref<ArchiveBatch[]>([])
const loading = ref(false)
const tab = ref<ArchiveTab>('all')
const keyword = ref('')
const detailBatchId = ref<string | null>(null)
const restoringId = ref<string | null>(null)
const clearTarget = ref<ArchiveBatch | null>(null)
const clearingId = ref<string | null>(null)
const clearAllOpen = ref(false)
const clearAllBusy = ref(false)

const anyActionBusy = computed(
  () => restoringId.value !== null || clearingId.value !== null || clearAllBusy.value,
)

const tabCounts = computed(() => {
  let files = 0
  let folders = 0
  for (const b of rawBatches.value) {
    if (b.nodeType === 1) folders += 1
    else files += 1
  }
  return {
    all: rawBatches.value.length,
    files,
    folders,
  }
})

const totalSize = computed(() =>
  rawBatches.value.reduce((acc, b) => acc + (b.sizeTotal || 0), 0),
)

const nowSec = ref(Math.floor(Date.now() / 1000))

function remainingSeconds(purgeAt: number, now = nowSec.value): number {
  return purgeAt - now
}

function isUrgentPurge(purgeAt: number, now = nowSec.value): boolean {
  return remainingSeconds(purgeAt, now) < 86400
}

function formatRemaining(purgeAt: number, now = nowSec.value): string {
  const diff = remainingSeconds(purgeAt, now)
  if (diff <= 3600) return '即将移出'
  if (diff < 86400) {
    return `剩余 ${Math.floor(diff / 3600)} 小时`
  }
  return `剩余 ${Math.floor(diff / 86400)} 天`
}

const filteredBatches = computed(() => {
  const now = nowSec.value
  const q = keyword.value.trim().toLowerCase()
  return rawBatches.value
    .filter((b) => {
      if (tab.value === 'files' && b.nodeType === 1) return false
      if (tab.value === 'folders' && b.nodeType !== 1) return false
      if (q) {
        return b.rootName.toLowerCase().includes(q) || b.rootPath.toLowerCase().includes(q)
      }
      return true
    })
    .map((b) => ({
      b,
      sizeLabel: formatBytes(b.sizeTotal),
      deletedLabel: formatTime(b.deletedAt),
      purgeTitle: `将于 ${formatTime(b.purgeAt)} 自动移出个人回收站`,
      urgent: isUrgentPurge(b.purgeAt, now),
      remainingLabel: formatRemaining(b.purgeAt, now),
    }))
})

const detailBatch = computed(
  () => rawBatches.value.find((b) => b.id === detailBatchId.value) ?? null,
)

async function loadArchive(): Promise<void> {
  const token = listGate.next()
  loading.value = true
  try {
    const res = await api.get<{ items: ArchiveBatch[]; total: number }>('/api/archive')
    if (!listGate.isLatest(token)) return
    nowSec.value = Math.floor(Date.now() / 1000)
    rawBatches.value = Array.isArray(res?.items) ? res.items : []
    if (detailBatchId.value && !rawBatches.value.some((b) => b.id === detailBatchId.value)) {
      detailBatchId.value = null
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('archive.list', err)
    toasts.error('读取回收站失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

async function restoreBatch(batch: ArchiveBatch): Promise<void> {
  if (anyActionBusy.value) return
  restoringId.value = batch.id
  try {
    await api.post(`/api/archive/${encodeURIComponent(batch.id)}/restore`)
    rawBatches.value = rawBatches.value.filter((item) => item.id !== batch.id)
    if (detailBatchId.value === batch.id) {
      detailBatchId.value = null
    }
    toasts.success('已还原到原目录')
    void session.refreshProfile().catch(() => undefined)
  } catch (err) {
    logError('archive.restore', err)
    if (err instanceof ApiError && err.status === 409) {
      toasts.error('还原失败', '原路径已存在同名文件或目录')
    } else {
      toasts.error('还原失败', describeError(err))
    }
  } finally {
    if (restoringId.value === batch.id) {
      restoringId.value = null
    }
  }
}

function openClearConfirm(batch: ArchiveBatch): void {
  if (anyActionBusy.value) return
  closeContextMenu()
  clearTarget.value = batch
}

async function confirmClearBatch(): Promise<void> {
  const batch = clearTarget.value
  if (!batch || anyActionBusy.value) return
  clearingId.value = batch.id
  try {
    await api.post(`/api/archive/${encodeURIComponent(batch.id)}/clear`)
    rawBatches.value = rawBatches.value.filter((item) => item.id !== batch.id)
    if (detailBatchId.value === batch.id) {
      detailBatchId.value = null
    }
    clearTarget.value = null
    toasts.success(`已从回收站删除「${batch.rootName}」`, '已释放存储配额')
    void session.refreshProfile().catch(() => undefined)
  } catch (err) {
    logError('archive.clear', err)
    toasts.error('删除失败', describeError(err))
  } finally {
    if (clearingId.value === batch.id) {
      clearingId.value = null
    }
  }
}

function openClearAllConfirm(): void {
  if (anyActionBusy.value || rawBatches.value.length === 0) return
  closeContextMenu()
  clearAllOpen.value = true
}

async function confirmClearAll(): Promise<void> {
  if (anyActionBusy.value) return
  clearAllBusy.value = true
  try {
    const res = await api.post<{ cleared?: number }>('/api/archive/clear-all')
    const count = res?.cleared ?? rawBatches.value.length
    rawBatches.value = []
    detailBatchId.value = null
    clearAllOpen.value = false
    toasts.success(`已清空回收站（${count} 项）`, '已释放存储配额')
    void session.refreshProfile().catch(() => undefined)
  } catch (err) {
    logError('archive.clearAll', err)
    toasts.error('清空回收站失败', describeError(err))
  } finally {
    clearAllBusy.value = false
  }
}

function openDetail(batch: ArchiveBatch): void {
  closeContextMenu()
  detailBatchId.value = batch.id
}

// ---------------------------------------------------------------- 右键上下文菜单

interface ArchiveContextMenu {
  item: ArchiveBatch
  x: number
  y: number
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  close: closeContextMenu,
} = useContextMenu<ArchiveContextMenu>()

function onRowContextMenu(item: ArchiveBatch, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function runMenuAction(fn: (item: ArchiveBatch) => void): void {
  const item = contextMenu.value?.item
  closeContextMenu()
  if (item) fn(item)
}

onMounted(() => {
  void loadArchive()
})

onBeforeUnmount(() => {
  listGate.next()
})

// ---------------------------------------------------------------- 自绘滚动条

const listEl = ref<HTMLElement | null>(null)
const listScroll = useOverlayScroll(listEl, 'y')
</script>

<template>
  <div class="archive">
    <!-- 顶部命令栏 -->
    <header class="arc-topbar">
      <div class="arc-topbar__left">
        <button
          type="button"
          class="arc-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="arc-search">
          <AppIcon name="search" :size="15" class="arc-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="arc-search__input"
            placeholder="搜索文件名或原路径…"
            aria-label="搜索回收站"
          />
          <button
            v-if="keyword"
            type="button"
            class="arc-search__clear"
            aria-label="清空搜索"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="arc-topbar__right">
        <AppButton
          size="sm"
          variant="danger"
          icon="trash"
          :disabled="rawBatches.length === 0 || anyActionBusy"
          :loading="clearAllBusy"
          @click="openClearAllConfirm"
        >
          清空回收站
        </AppButton>
        <button
          type="button"
          class="arc-iconbtn"
          title="刷新回收站"
          aria-label="刷新回收站"
          @click="loadArchive"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': loading }" />
        </button>
      </div>
    </header>

    <!-- 类型筛选子栏 -->
    <div class="arc-subbar">
      <div class="arc-tabs" role="tablist" aria-label="归档类型筛选">
        <button
          type="button"
          role="tab"
          class="arc-tab"
          :class="{ 'arc-tab--active': tab === 'all' }"
          :aria-selected="tab === 'all'"
          @click="tab = 'all'"
        >
          <span>全部</span>
          <span class="arc-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="arc-tab"
          :class="{ 'arc-tab--active': tab === 'files' }"
          :aria-selected="tab === 'files'"
          @click="tab = 'files'"
        >
          <span>文件</span>
          <span class="arc-tab__count">{{ tabCounts.files }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="arc-tab"
          :class="{ 'arc-tab--active': tab === 'folders' }"
          :aria-selected="tab === 'folders'"
          @click="tab = 'folders'"
        >
          <span>文件夹</span>
          <span class="arc-tab__count">{{ tabCounts.folders }}</span>
        </button>
      </div>

      <span class="arc-subbar__total">共 {{ filteredBatches.length }} 项</span>
    </div>

    <!-- 全宽表格式列表 -->
    <section class="arc-stage ovscroll-layer ovscroll-layer--y" aria-label="回收站列表">
      <div ref="listEl" class="arc-scroll ovscroll">
        <div v-if="loading && rawBatches.length === 0" class="arc-empty">
          <span class="spinner" />
          <p class="faint">正在加载回收站…</p>
        </div>

        <div v-else-if="filteredBatches.length === 0" class="arc-empty">
          <div class="arc-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'trash'" :size="26" />
          </div>
          <p class="arc-empty__title">
            {{ keyword || tab !== 'all' ? '没有匹配的归档记录' : '回收站为空' }}
          </p>
        </div>

        <div v-else class="arc-table">
          <div class="ahead agrid">
            <span class="acell">名称与原路径</span>
            <span class="acell acell--size">大小</span>
            <span class="acell acell--deleted">删除时间</span>
            <span class="acell acell--purge">回收站保留</span>
            <span class="acell acell--ops" aria-hidden="true" />
          </div>

          <div
            v-for="{ b, sizeLabel, deletedLabel, purgeTitle, urgent, remainingLabel } in filteredBatches"
            :key="b.id"
            class="arow agrid"
            :class="{
              'arow--open': detailBatchId === b.id,
              'arow--menu': contextMenu?.item.id === b.id,
            }"
            tabindex="0"
            @click="openDetail(b)"
            @keydown.enter.self="openDetail(b)"
            @keydown.space.self.prevent="openDetail(b)"
            @contextmenu="onRowContextMenu(b, $event)"
          >
            <div class="acell arow__main">
              <FileKindIcon :name="b.rootName" :is-folder="b.nodeType === 1" :size="20" />
              <div class="arow__text">
                <span class="arow__name truncate">{{ b.rootName }}</span>
                <code class="arow__path truncate mono">{{ b.rootPath }}</code>
                <span class="arow__sub-mobile">
                  <span>{{ sizeLabel }}</span>
                  <span>·</span>
                  <span :class="{ 'arow__urgent': urgent }">
                    {{ remainingLabel }}
                  </span>
                </span>
              </div>
            </div>

            <div class="acell acell--size">
              <span class="arow__meta">{{ sizeLabel }}</span>
            </div>

            <div class="acell acell--deleted">
              <span class="arow__meta">{{ deletedLabel }}</span>
            </div>

            <div class="acell acell--purge">
              <span
                class="badge"
                :class="urgent ? 'badge--warn' : ''"
                :title="purgeTitle"
              >
                {{ remainingLabel }}
              </span>
            </div>

            <div class="acell acell--ops" @click.stop>
              <AppButton
                size="sm"
                variant="ghost"
                icon="ri-arrow-go-back-line"
                :loading="restoringId === b.id"
                :disabled="anyActionBusy && restoringId !== b.id"
                @click="restoreBatch(b)"
              >
                还原
              </AppButton>
              <button
                type="button"
                class="arc-row-del"
                title="从回收站删除"
                aria-label="从回收站删除"
                :disabled="anyActionBusy"
                @click="openClearConfirm(b)"
              >
                <AppIcon name="trash" :size="15" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="listScroll" />
    </section>

    <!-- 底部状态栏 -->
    <footer class="arc-status">
      <span>共 {{ rawBatches.length }} 项 · 占用配额 {{ formatBytes(totalSize) }}</span>
    </footer>

    <!-- 右键菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="amenu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="amenu__item" role="menuitem" @click="runMenuAction(openDetail)">
          <AppIcon name="info" :size="15" />
          <span>查看详情</span>
        </button>
        <button type="button" class="amenu__item" role="menuitem" @click="runMenuAction(restoreBatch)">
          <AppIcon name="ri-arrow-go-back-line" :size="15" />
          <span>还原到原目录</span>
        </button>
        <button
          type="button"
          class="amenu__item amenu__item--danger"
          role="menuitem"
          @click="runMenuAction(openClearConfirm)"
        >
          <AppIcon name="trash" :size="15" />
          <span>从回收站删除</span>
        </button>
      </div>
    </Teleport>

    <!-- 归档详情弹层 -->
    <AppModal
      :open="detailBatch !== null"
      title="回收站项目详情"
      width="md"
      :busy="anyActionBusy"
      @close="detailBatchId = null"
    >
      <div v-if="detailBatch" class="arc-detail">
        <div class="arc-hero">
          <span class="arc-hero__icon" aria-hidden="true">
            <FileKindIcon
              :name="detailBatch.rootName"
              :is-folder="detailBatch.nodeType === 1"
              :size="22"
            />
          </span>
          <div class="arc-hero__body">
            <strong class="arc-hero__name truncate">{{ detailBatch.rootName }}</strong>
            <span class="arc-hero__type">{{ detailBatch.nodeType === 1 ? '文件夹' : '文件' }}</span>
          </div>
          <span
            class="arc-ret-pill"
            :class="isUrgentPurge(detailBatch.purgeAt) ? 'arc-ret-pill--warn' : ''"
          >
            {{ formatRemaining(detailBatch.purgeAt) }}
          </span>
        </div>

        <div class="arc-meta">
          <div class="arc-meta__path">
            <span class="arc-meta__label">
              <AppIcon name="folder" :size="12" />
              <span>原路径</span>
            </span>
            <code class="mono arc-meta__path-val truncate" :title="detailBatch.rootPath">
              {{ detailBatch.rootPath }}
            </code>
          </div>
          <div class="arc-meta__grid">
            <div class="arc-meta__cell">
              <span class="arc-meta__label">占用配额</span>
              <span class="arc-meta__val mono">{{ formatBytes(detailBatch.sizeTotal) }}</span>
            </div>
            <div class="arc-meta__cell">
              <span class="arc-meta__label">删除时间</span>
              <span class="arc-meta__val">{{ formatTime(detailBatch.deletedAt) }}</span>
            </div>
            <div class="arc-meta__cell">
              <span class="arc-meta__label">回收站到期时间</span>
              <span class="arc-meta__val">{{ formatTime(detailBatch.purgeAt) }}</span>
            </div>
          </div>
        </div>

        <p class="arc-note">
          <AppIcon name="info" :size="14" class="arc-note__icon" />
          <span>回收站中的项目仍占用您的存储配额；从回收站删除或到期后将立即释放配额且不可再还原。若原路径已存在同名项目，需先处理冲突后再还原。</span>
        </p>
      </div>

      <template #footer>
        <AppButton
          v-if="detailBatch"
          variant="danger"
          icon="trash"
          :disabled="anyActionBusy"
          @click="openClearConfirm(detailBatch)"
        >
          从回收站删除
        </AppButton>
        <div class="arc-modal-spacer" />
        <AppButton :disabled="anyActionBusy" @click="detailBatchId = null">取消</AppButton>
        <AppButton
          v-if="detailBatch"
          variant="primary"
          icon="ri-arrow-go-back-line"
          :loading="restoringId === detailBatch.id"
          :disabled="anyActionBusy && restoringId !== detailBatch.id"
          @click="restoreBatch(detailBatch)"
        >
          还原到原目录
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="clearTarget !== null"
      title="从回收站删除"
      :message="`确定从回收站删除「${clearTarget?.rootName || ''}」吗？`"
      detail="删除后将释放您的存储配额且不可再还原；若无其他引用，文件将进入系统级回收站等待彻底删除。"
      confirm-text="确认删除"
      danger
      :busy="clearingId !== null"
      @close="clearTarget = null"
      @confirm="confirmClearBatch"
    />

    <ConfirmDialog
      :open="clearAllOpen"
      title="清空回收站"
      :message="`确定清空回收站中的全部 ${rawBatches.length} 项（共 ${formatBytes(totalSize)}）吗？`"
      detail="清空后所有项目将从您的回收站永久移除并立即释放存储配额，且无法还原。"
      confirm-text="清空回收站"
      danger
      :busy="clearAllBusy"
      @close="clearAllOpen = false"
      @confirm="confirmClearAll"
    />
  </div>
</template>

<style scoped>
.archive {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.arc-topbar {
  height: var(--topbar-h);
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface);
}

.arc-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.arc-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.arc-burger {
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

.arc-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .arc-burger {
    display: inline-flex;
  }
}

.arc-search {
  position: relative;
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  max-width: 360px;
  height: var(--control-h-sm);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.arc-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.arc-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.arc-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.arc-search__input {
  flex: 1;
  min-width: 0;
  height: 100%;
  min-height: 0;
  border: 0;
  background: transparent;
  padding: 0 var(--sp-2);
  font-size: var(--fs-xs);
  line-height: 1;
  color: var(--c-text);
  outline: none;
}

.arc-search__input::placeholder {
  color: var(--c-text-faint);
}

.arc-search__clear {
  width: 22px;
  height: 22px;
  margin-right: 3px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.arc-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.arc-iconbtn {
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.arc-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 类型筛选子栏 */

.arc-subbar {
  min-height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface);
  flex-wrap: wrap;
}

.arc-tabs {
  min-width: 0;
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.arc-tabs::-webkit-scrollbar {
  display: none;
}

.arc-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: none;
  height: 44px;
  padding: 0 var(--sp-3);
  border: 0;
  border-bottom: 2px solid transparent;
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-sm);
  font-weight: 550;
  white-space: nowrap;
  cursor: pointer;
}

.arc-tab:hover {
  color: var(--c-text);
}

.arc-tab--active {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
}

.arc-tab__count {
  min-width: 18px;
  height: 17px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-surface-sunken);
  color: var(--c-text-faint);
  font-size: 11px;
  font-weight: 600;
  line-height: 17px;
  font-variant-numeric: tabular-nums;
}

.arc-tab--active .arc-tab__count {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.arc-subbar__total {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 全宽表格式列表 */

.arc-stage {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.arc-scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.arc-empty {
  flex: 1;
  min-height: 280px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) var(--sp-4);
  text-align: center;
}

.arc-empty__emblem {
  width: 56px;
  height: 56px;
  border-radius: 14px;
  border: 1.5px dashed var(--c-border-strong);
  background: var(--c-surface-2);
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: var(--sp-1);
}

.arc-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.arc-table {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
}

.agrid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 92px 140px 152px 118px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.ahead {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  height: 36px;
  background: var(--c-surface-2);
  border-bottom: 1px solid var(--c-border-line);
  font-size: var(--fs-xs);
  font-weight: 550;
  color: var(--c-text-muted);
  user-select: none;
}

.arow {
  min-height: 56px;
  padding-top: 8px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--c-border-line);
  cursor: pointer;
  transition: background-color 0.1s ease;
}

.arow:hover {
  background: var(--c-surface-2);
}

.arow--open,
.arow--open:hover,
.arow--menu,
.arow--menu:hover {
  background: var(--c-accent-weak);
}

.acell {
  min-width: 0;
  display: flex;
  align-items: center;
}

.acell--ops {
  justify-content: flex-end;
  gap: 4px;
}

.arc-row-del {
  width: 28px;
  height: 28px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.arc-row-del:hover:not(:disabled) {
  background: var(--c-danger-weak);
  color: var(--c-danger);
}

.arc-row-del:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.arc-modal-spacer {
  flex: 1;
}

.arow__main {
  gap: var(--sp-3);
  overflow: hidden;
}

.arow__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.arow__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
}

.arow__path {
  font-size: 11px;
  color: var(--c-text-faint);
}

.arow__sub-mobile {
  display: none;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.arow__urgent {
  color: var(--c-warn);
  font-weight: 550;
}

.arow__meta {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

@media (max-width: 1080px) {
  .agrid {
    grid-template-columns: minmax(0, 1fr) 92px 152px 118px;
  }

  .acell--deleted {
    display: none;
  }
}

@media (max-width: 820px) {
  .agrid {
    grid-template-columns: minmax(0, 1fr) 152px 118px;
  }

  .acell--size {
    display: none;
  }
}

@media (max-width: 680px) {
  .arc-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .arc-subbar {
    padding: 0 var(--sp-3);
  }

  .arc-tab {
    padding: 0 var(--sp-2);
  }

  .arc-subbar__total {
    display: none;
  }

  .ahead {
    display: none;
  }

  .agrid {
    grid-template-columns: minmax(0, 1fr) 108px;
    gap: var(--sp-2);
  }

  .acell--size,
  .acell--deleted,
  .acell--purge,
  .arow__path {
    display: none;
  }

  .arow__sub-mobile {
    display: flex;
  }
}

/* ---------------------------------------------------------------- 底部状态栏 */

.arc-status {
  height: 32px;
  flex: none;
  display: flex;
  align-items: center;
  padding: 0 var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
}

.arc-status > span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------------------------------------------------------------- 右键菜单 */

.amenu {
  position: fixed;
  z-index: var(--z-popover);
  min-width: 168px;
  padding: 4px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-md);
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.amenu__item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  padding: 7px 10px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-sm);
  text-align: left;
  cursor: pointer;
}

.amenu__item:hover {
  background: var(--c-hover);
}

.amenu__item--danger {
  color: var(--c-danger);
}

.amenu__item--danger:hover {
  background: var(--c-danger-weak);
}

/* ---------------------------------------------------------------- 详情弹层 */

.arc-detail {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.arc-hero {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 12px 14px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.arc-hero__icon {
  width: 38px;
  height: 38px;
  border-radius: var(--r-sm);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.arc-hero__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.arc-hero__name {
  font-size: var(--fs-md);
  font-weight: 620;
  color: var(--c-text);
}

.arc-hero__type {
  font-size: 11px;
  color: var(--c-text-faint);
}

.arc-ret-pill {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--r-pill);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: 11px;
  font-weight: 550;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  flex: none;
}

.arc-ret-pill--warn {
  border-color: color-mix(in srgb, var(--c-warn) 32%, transparent);
  background: var(--c-warn-weak);
  color: var(--c-warn);
}

.arc-meta {
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.arc-meta__path {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 10px 14px;
  border-bottom: 1px solid var(--c-border-line);
}

.arc-meta__path-val {
  min-width: 0;
  font-size: var(--fs-xs);
  color: var(--c-text);
}

.arc-meta__grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

.arc-meta__cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 14px;
  min-width: 0;
}

.arc-meta__cell + .arc-meta__cell {
  border-left: 1px solid var(--c-border-line);
}

@media (max-width: 540px) {
  .arc-meta__path {
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .arc-meta__grid {
    grid-template-columns: 1fr;
  }

  .arc-meta__cell + .arc-meta__cell {
    border-left: 0;
    border-top: 1px solid var(--c-border-line);
  }
}

.arc-meta__label {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  font-size: 11px;
  color: var(--c-text-faint);
}

.arc-meta__val {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text);
}

.arc-note {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--c-text-muted);
}

.arc-note__icon {
  flex: none;
  margin-top: 2px;
  color: var(--c-text-faint);
}
</style>
