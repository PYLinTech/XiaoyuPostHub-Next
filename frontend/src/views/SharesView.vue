<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import type { ShareAccessMode, ShareItem } from '@/api/types'
import ShareCreateModal from '@/components/ShareCreateModal.vue'
import ShareDetailModal from '@/components/ShareDetailModal.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type ShareTab = 'all' | 'active' | 'disabled' | 'expired'

const toasts = useToasts()
const listGate = createRequestGate()

const rawShares = ref<ShareItem[]>([])
const loading = ref(false)
const tab = ref<ShareTab>('all')
const keyword = ref('')
const detailShareId = ref<string | null>(null)
const createModalOpen = ref(false)
const togglingId = ref<string | null>(null)

const nowSec = ref(Math.floor(Date.now() / 1000))

function isShareExpired(sh: ShareItem, now = nowSec.value): boolean {
  return sh.expiresAt > 0 && sh.expiresAt <= now
}

function shareStatusInfo(sh: ShareItem, now = nowSec.value): { label: string; dotCls: string } {
  if (sh.disabled) return { label: '已停用', dotCls: 'sdot--disabled' }
  if (isShareExpired(sh, now)) return { label: '已过期', dotCls: 'sdot--expired' }
  return { label: '生效中', dotCls: 'sdot--active' }
}

function accessModeLabel(mode: ShareAccessMode): string {
  if (mode === 'password') return '密码'
  if (mode === 'login') return '登录'
  if (mode === 'restricted') return '私密'
  return '公开'
}

const tabCounts = computed(() => {
  const now = nowSec.value
  let active = 0
  let disabled = 0
  let expired = 0
  for (const sh of rawShares.value) {
    if (sh.disabled) disabled += 1
    else if (isShareExpired(sh, now)) expired += 1
    else active += 1
  }
  return {
    all: rawShares.value.length,
    active,
    disabled,
    expired,
  }
})

const filteredShares = computed(() => {
  const now = nowSec.value
  const q = keyword.value.trim().toLowerCase()
  return rawShares.value
    .filter((sh) => {
      const exp = isShareExpired(sh, now)
      if (tab.value === 'active' && (sh.disabled || exp)) return false
      if (tab.value === 'disabled' && !sh.disabled) return false
      if (tab.value === 'expired' && !(!sh.disabled && exp)) return false
      if (q) {
        return sh.name.toLowerCase().includes(q) || sh.rootPath.toLowerCase().includes(q)
      }
      return true
    })
    .map((sh) => ({
      sh,
      status: shareStatusInfo(sh, now),
      modeLabel: accessModeLabel(sh.accessMode),
      expiryLabel: sh.expiresAt <= 0 ? '永久有效' : formatTime(sh.expiresAt),
    }))
})

const detailShare = computed(
  () => rawShares.value.find((sh) => sh.id === detailShareId.value) ?? null,
)

function shareUrlFor(id: string): string {
  return `${window.location.origin}/s/${id}`
}

async function loadShares(): Promise<void> {
  const token = listGate.next()
  loading.value = true
  try {
    const res = await api.get<{ items?: ShareItem[] } | null>('/api/share')
    if (!listGate.isLatest(token)) return
    nowSec.value = Math.floor(Date.now() / 1000)
    rawShares.value = Array.isArray(res?.items) ? res.items : []
    if (detailShareId.value && !rawShares.value.some((sh) => sh.id === detailShareId.value)) {
      detailShareId.value = null
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('shares.list', err)
    toasts.error('读取分享列表失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

function onShareCreated(share: ShareItem): void {
  nowSec.value = Math.floor(Date.now() / 1000)
  rawShares.value = [share, ...rawShares.value.filter((it) => it.id !== share.id)]
}

function onShareUpdated(updated: ShareItem): void {
  nowSec.value = Math.floor(Date.now() / 1000)
  rawShares.value = rawShares.value.map((item) => (item.id === updated.id ? updated : item))
}

function openDetail(sh: ShareItem): void {
  closeContextMenu()
  detailShareId.value = sh.id
}

async function copyShareUrl(id: string): Promise<void> {
  await copyWithToast(shareUrlFor(id), '分享链接已复制', toasts)
}

function openSharePublic(id: string): void {
  window.open(shareUrlFor(id), '_blank', 'noopener')
}

async function toggleShareStatus(sh: ShareItem): Promise<void> {
  if (togglingId.value) return
  const nextDisabled = !sh.disabled
  togglingId.value = sh.id
  try {
    const res = await api.patch<{ share: ShareItem }>(`/api/share/${encodeURIComponent(sh.id)}`, {
      disabled: nextDisabled,
    })
    onShareUpdated(res.share)
    toasts.success(nextDisabled ? '分享已停用' : '分享已启用')
  } catch (err) {
    logError('share.status', err)
    toasts.error('更新状态失败', describeError(err))
  } finally {
    if (togglingId.value === sh.id) {
      togglingId.value = null
    }
  }
}

// ---------------------------------------------------------------- 删除分享与右键菜单

const deleteOpen = ref(false)
const deleteTarget = ref<ShareItem | null>(null)
const deleteBusy = ref(false)

function openDelete(sh: ShareItem): void {
  closeContextMenu()
  deleteTarget.value = sh
  deleteOpen.value = true
}

async function doDeleteShare(): Promise<void> {
  const target = deleteTarget.value
  if (!target || deleteBusy.value) return
  deleteBusy.value = true
  try {
    await api.del(`/api/share/${encodeURIComponent(target.id)}`)
    rawShares.value = rawShares.value.filter((sh) => sh.id !== target.id)
    if (detailShareId.value === target.id) {
      detailShareId.value = null
    }
    deleteOpen.value = false
    deleteTarget.value = null
    toasts.success('分享已删除')
  } catch (err) {
    logError('share.delete', err)
    toasts.error('删除分享失败', describeError(err))
  } finally {
    deleteBusy.value = false
  }
}

interface ShareContextMenu {
  item: ShareItem
  x: number
  y: number
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  openForButton: openMenuForButton,
  close: closeContextMenu,
} = useContextMenu<ShareContextMenu>()

function openRowButtonMenu(item: ShareItem, event: MouseEvent): void {
  if (contextMenu.value?.item.id === item.id) {
    closeContextMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 168)
}

function onRowContextMenu(item: ShareItem, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function runMenuAction(fn: (item: ShareItem) => void): void {
  const item = contextMenu.value?.item
  closeContextMenu()
  if (item) fn(item)
}

onMounted(() => {
  void loadShares()
})

onBeforeUnmount(() => {
  listGate.next()
})

// ---------------------------------------------------------------- 自绘滚动条

const listEl = ref<HTMLElement | null>(null)
const listScroll = useOverlayScroll(listEl, 'y')
</script>

<template>
  <div class="shares">
    <!-- 顶部命令栏 -->
    <header class="shares-topbar">
      <div class="shares-topbar__left">
        <button
          type="button"
          class="shares-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="shares-search">
          <AppIcon name="search" :size="15" class="shares-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="shares-search__input"
            placeholder="搜索分享名称或路径…"
            aria-label="搜索分享"
          />
          <button
            v-if="keyword"
            type="button"
            class="shares-search__clear"
            aria-label="清空搜索"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="shares-topbar__right">
        <AppButton
          size="sm"
          variant="primary"
          icon="plus"
          class="shares-topbar__btn"
          title="新建分享"
          aria-label="新建分享"
          @click="createModalOpen = true"
        >
          <span class="shares-btn-label">新建分享</span>
        </AppButton>

        <button
          type="button"
          class="shares-iconbtn"
          title="刷新分享"
          aria-label="刷新分享"
          @click="loadShares"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': loading }" />
        </button>
      </div>
    </header>

    <!-- 状态筛选子栏 -->
    <div class="shares-subbar">
      <div class="shares-tabs" role="tablist" aria-label="分享筛选">
        <button
          type="button"
          role="tab"
          class="shares-tab"
          :class="{ 'shares-tab--active': tab === 'all' }"
          :aria-selected="tab === 'all'"
          @click="tab = 'all'"
        >
          <span>全部</span>
          <span class="shares-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="shares-tab"
          :class="{ 'shares-tab--active': tab === 'active' }"
          :aria-selected="tab === 'active'"
          @click="tab = 'active'"
        >
          <span>生效中</span>
          <span class="shares-tab__count">{{ tabCounts.active }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="shares-tab"
          :class="{ 'shares-tab--active': tab === 'disabled' }"
          :aria-selected="tab === 'disabled'"
          @click="tab = 'disabled'"
        >
          <span>已停用</span>
          <span class="shares-tab__count">{{ tabCounts.disabled }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="shares-tab"
          :class="{ 'shares-tab--active': tab === 'expired' }"
          :aria-selected="tab === 'expired'"
          @click="tab = 'expired'"
        >
          <span>已过期</span>
          <span class="shares-tab__count">{{ tabCounts.expired }}</span>
        </button>
      </div>

      <span class="shares-subbar__total">共 {{ filteredShares.length }} 条分享</span>
    </div>

    <!-- 全宽表格式分享列表 -->
    <section class="shares-stage ovscroll-layer ovscroll-layer--y" aria-label="分享列表">
      <div ref="listEl" class="shares-scroll ovscroll">
        <div v-if="loading && rawShares.length === 0" class="shares-empty">
          <span class="spinner" />
          <p class="faint">正在加载分享…</p>
        </div>

        <div v-else-if="filteredShares.length === 0" class="shares-empty">
          <div class="shares-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'share'" :size="26" />
          </div>
          <p class="shares-empty__title">
            {{ keyword || tab !== 'all' ? '没有匹配的分享记录' : '还没有创建分享' }}
          </p>
          <AppButton
            v-if="!keyword && tab === 'all'"
            size="sm"
            variant="primary"
            icon="plus"
            @click="createModalOpen = true"
          >
            新建分享
          </AppButton>
        </div>

        <div v-else class="shares-table">
          <div class="shead sgrid">
            <span class="scell">分享内容</span>
            <span class="scell scell--mode">访问权限</span>
            <span class="scell scell--status">状态</span>
            <span class="scell scell--metrics">浏览 · 下载</span>
            <span class="scell scell--expiry">有效期</span>
            <span class="scell scell--ops" aria-hidden="true" />
          </div>

          <div
            v-for="{ sh, status, modeLabel, expiryLabel } in filteredShares"
            :key="sh.id"
            class="srow sgrid"
            :class="{
              'srow--open': detailShareId === sh.id,
              'srow--menu': contextMenu?.item.id === sh.id,
            }"
            tabindex="0"
            @click="openDetail(sh)"
            @keydown.enter.self="openDetail(sh)"
            @keydown.space.self.prevent="openDetail(sh)"
            @contextmenu="onRowContextMenu(sh, $event)"
          >
            <div class="scell srow__main">
              <FileKindIcon :name="sh.name" :is-folder="sh.kind === 'folder'" :size="20" />
              <div class="srow__text">
                <span class="srow__name truncate">{{ sh.name }}</span>
                <code class="srow__path truncate mono">{{ sh.rootPath }}</code>
                <span class="srow__sub-mobile">
                  <span class="sdot" :class="status.dotCls" />
                  <span>{{ status.label }}</span>
                  <span>·</span>
                  <span>{{ modeLabel }}</span>
                  <span>·</span>
                  <span>
                    {{ sh.views }} 浏览 / {{ sh.deliveries }} 下载
                  </span>
                </span>
              </div>
            </div>

            <div class="scell scell--mode">
              <span class="badge">{{ modeLabel }}</span>
            </div>

            <div class="scell scell--status">
              <span class="srow__status">
                <span class="sdot" :class="status.dotCls" />
                <span>{{ status.label }}</span>
              </span>
            </div>

            <div class="scell scell--metrics">
              <span class="srow__metric" title="浏览次数">
                <AppIcon name="eye" :size="13" />
                <span>{{ sh.views }}{{ sh.maxViews <= 0 ? '' : `/${sh.maxViews}` }}</span>
              </span>
              <span class="srow__metric" title="下载次数">
                <AppIcon name="download" :size="13" />
                <span>{{ sh.deliveries }}{{ sh.maxDeliveries <= 0 ? '' : `/${sh.maxDeliveries}` }}</span>
              </span>
            </div>

            <div class="scell scell--expiry">
              <span class="srow__expiry">{{ expiryLabel }}</span>
            </div>

            <div class="scell scell--ops srow__actions" @click.stop>
              <button
                type="button"
                class="srow__act"
                title="复制链接"
                aria-label="复制链接"
                @click="copyShareUrl(sh.id)"
              >
                <AppIcon name="copy" :size="15" />
              </button>
              <button
                type="button"
                class="srow__act smenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openRowButtonMenu(sh, $event)"
              >
                <AppIcon name="ri-more-fill" :size="17" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="listScroll" />
    </section>

    <!-- 底部状态栏 -->
    <footer class="shares-status">
      <span>共 {{ tabCounts.all }} 条分享 · 生效中 {{ tabCounts.active }} 条</span>
    </footer>

    <!-- 右键上下文菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="smenu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="smenu__item" role="menuitem" @click="runMenuAction(openDetail)">
          <AppIcon name="settings" :size="15" />
          <span>管理分享</span>
        </button>
        <button type="button" class="smenu__item" role="menuitem" @click="runMenuAction((it) => copyShareUrl(it.id))">
          <AppIcon name="copy" :size="15" />
          <span>复制链接</span>
        </button>
        <button type="button" class="smenu__item" role="menuitem" @click="runMenuAction((it) => openSharePublic(it.id))">
          <AppIcon name="external" :size="15" />
          <span>打开分享页</span>
        </button>
        <button type="button" class="smenu__item" role="menuitem" @click="runMenuAction(toggleShareStatus)">
          <AppIcon :name="contextMenu.item.disabled ? 'play' : 'pause'" :size="15" />
          <span>{{ contextMenu.item.disabled ? '启用分享' : '停用分享' }}</span>
        </button>
        <hr class="smenu__sep" />
        <button type="button" class="smenu__item smenu__item--danger" role="menuitem" @click="runMenuAction(openDelete)">
          <AppIcon name="trash" :size="15" />
          <span>删除分享</span>
        </button>
      </div>
    </Teleport>

    <!-- 新建分享弹层 -->
    <ShareCreateModal
      :open="createModalOpen"
      @close="createModalOpen = false"
      @created="onShareCreated"
    />

    <!-- 管理与设置弹层 -->
    <ShareDetailModal
      :open="detailShare !== null"
      :share="detailShare"
      @close="detailShareId = null"
      @updated="onShareUpdated"
      @request-delete="openDelete"
    />

    <!-- 删除确认 -->
    <ConfirmDialog
      :open="deleteOpen"
      title="删除分享"
      :message="`确定删除「${deleteTarget?.name || ''}」的分享链接吗？`"
      detail="删除后链接与取件码立即失效，原文件不受影响。"
      confirm-text="删除分享"
      danger
      :busy="deleteBusy"
      @close="deleteOpen = false"
      @confirm="doDeleteShare"
    />
  </div>
</template>

<style scoped>
.shares {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.shares-topbar {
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

.shares-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.shares-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.shares-burger {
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

.shares-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .shares-burger {
    display: inline-flex;
  }
}

.shares-search {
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

.shares-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.shares-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.shares-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.shares-search__input {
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

.shares-search__input::placeholder {
  color: var(--c-text-faint);
}

.shares-search__clear {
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

.shares-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.shares-iconbtn {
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

.shares-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 状态筛选子栏 */

.shares-subbar {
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

.shares-tabs {
  min-width: 0;
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.shares-tabs::-webkit-scrollbar {
  display: none;
}

.shares-tab {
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

.shares-tab:hover {
  color: var(--c-text);
}

.shares-tab--active {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
}

.shares-tab__count {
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

.shares-tab--active .shares-tab__count {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.shares-subbar__total {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 全宽表格式列表 */

.shares-stage {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.shares-scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.shares-empty {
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

.shares-empty__emblem {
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

.shares-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.shares-table {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
}

.sgrid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 72px 78px 124px 136px 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.shead {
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

.srow {
  min-height: 56px;
  padding-top: 8px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--c-border-line);
  cursor: pointer;
  transition: background-color 0.1s ease;
}

.srow:hover {
  background: var(--c-surface-2);
}

.srow--open,
.srow--open:hover,
.srow--menu,
.srow--menu:hover {
  background: var(--c-accent-weak);
}

.scell {
  min-width: 0;
  display: flex;
  align-items: center;
}

.scell--ops {
  justify-content: flex-end;
}

.srow__main {
  gap: var(--sp-3);
  overflow: hidden;
}

.srow__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.srow__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
}

.srow__path {
  font-size: 11px;
  color: var(--c-text-faint);
}

.srow__sub-mobile {
  display: none;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.srow__status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  white-space: nowrap;
}

.sdot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: none;
}

.sdot--active {
  background: var(--c-success);
}

.sdot--disabled {
  background: var(--c-danger);
}

.sdot--expired {
  background: var(--c-warn);
}

.scell--metrics {
  gap: var(--sp-3);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.srow__metric {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.srow__expiry {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.srow__actions {
  gap: 2px;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.srow:hover .srow__actions,
.srow:focus-within .srow__actions,
.srow--open .srow__actions,
.srow--menu .srow__actions {
  opacity: 1;
}

@media (hover: none) {
  .srow__actions {
    opacity: 1;
  }
}

.srow__act {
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
}

.srow__act:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-accent);
}

.srow__act:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

@media (max-width: 1080px) {
  .sgrid {
    grid-template-columns: minmax(0, 1fr) 72px 78px 124px 68px;
  }

  .scell--expiry {
    display: none;
  }
}

@media (max-width: 860px) {
  .sgrid {
    grid-template-columns: minmax(0, 1fr) 72px 78px 68px;
  }

  .scell--metrics {
    display: none;
  }
}

@media (max-width: 680px) {
  .shares-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .shares-topbar__btn {
    width: var(--control-h-sm);
    padding: 0;
    gap: 0;
  }

  .shares-topbar__btn .shares-btn-label {
    display: none;
  }

  .shares-subbar {
    padding: 0 var(--sp-3);
  }

  .shares-tab {
    padding: 0 var(--sp-2);
  }

  .shares-subbar__total {
    display: none;
  }

  .shead {
    display: none;
  }

  .sgrid {
    grid-template-columns: minmax(0, 1fr) 68px;
    gap: var(--sp-2);
  }

  .scell--mode,
  .scell--status,
  .scell--metrics,
  .scell--expiry,
  .srow__path {
    display: none;
  }

  .srow__sub-mobile {
    display: flex;
  }

  .srow__actions {
    opacity: 1;
  }
}

/* ---------------------------------------------------------------- 底部状态栏 */

.shares-status {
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

.shares-status > span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------------------------------------------------------------- 右键上下文菜单 */

.smenu {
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

.smenu__item {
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

.smenu__item:hover {
  background: var(--c-hover);
}

.smenu__item--danger {
  color: var(--c-danger);
}

.smenu__item--danger:hover {
  background: var(--c-danger-weak);
}

.smenu__sep {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: 4px 6px;
}
</style>
