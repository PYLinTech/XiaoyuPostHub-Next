<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import type { DirectLinkItem, DirectLinkQuotaSummary } from '@/api/types'
import DirectLinkCreateModal from '@/components/DirectLinkCreateModal.vue'
import DirectLinkDetailModal from '@/components/DirectLinkDetailModal.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { directUrlFor } from '@/lib/directLink'
import { formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type DirectLinkTab = 'all' | 'active' | 'disabled' | 'expired'

const toasts = useToasts()
const listGate = createRequestGate()

const rawLinks = ref<DirectLinkItem[]>([])
const quotaSummary = ref<DirectLinkQuotaSummary | null>(null)
const loading = ref(false)
const tab = ref<DirectLinkTab>('all')
const keyword = ref('')
const detailLinkId = ref<string | null>(null)
const createModalOpen = ref(false)
const togglingId = ref<string | null>(null)

const nowSec = ref(Math.floor(Date.now() / 1000))

function isLinkExpired(dl: DirectLinkItem, now = nowSec.value): boolean {
  return dl.expiresAt > 0 && dl.expiresAt <= now
}

function linkStatusInfo(dl: DirectLinkItem, now = nowSec.value): { label: string; dotCls: string } {
  if (dl.disabled) return { label: '已停用', dotCls: 'sdot--disabled' }
  if (isLinkExpired(dl, now)) return { label: '已过期', dotCls: 'sdot--expired' }
  if (!dl.targetAvailable) return { label: '目标失效', dotCls: 'sdot--expired' }
  return { label: '生效中', dotCls: 'sdot--active' }
}

const tabCounts = computed(() => {
  const now = nowSec.value
  let active = 0
  let disabled = 0
  let expired = 0
  for (const dl of rawLinks.value) {
    if (dl.disabled) disabled += 1
    else if (isLinkExpired(dl, now)) expired += 1
    else active += 1
  }
  return {
    all: rawLinks.value.length,
    active,
    disabled,
    expired,
  }
})

const totalBytesServed = computed(() =>
  rawLinks.value.reduce((acc, dl) => acc + (dl.bytesServed || 0), 0),
)

const monthlyUsedBytes = computed(() => {
  if (quotaSummary.value) return quotaSummary.value.monthlyUsed || 0
  return rawLinks.value.reduce((acc, dl) => acc + (dl.bytesServedMonth || 0), 0)
})

const monthlyLimitBytes = computed<number | null>(() => {
  if (!quotaSummary.value || quotaSummary.value.bypass) return null
  return quotaSummary.value.monthlyLimit
})

const monthlyLimitLabel = computed(() => {
  if (quotaSummary.value?.bypass) return '不限（免配额）'
  const lim = monthlyLimitBytes.value
  if (lim === null) return '不限'
  return formatBytes(lim)
})

const monthlyQuotaPercent = computed<number | null>(() => {
  const lim = monthlyLimitBytes.value
  if (lim === null) return null
  if (lim <= 0) return 100
  return Math.min(100, Math.round((monthlyUsedBytes.value / lim) * 1000) / 10)
})

const monthlyQuotaTone = computed<'normal' | 'warn' | 'danger'>(() => {
  const pct = monthlyQuotaPercent.value
  if (pct === null) return 'normal'
  if (pct >= 100) return 'danger'
  if (pct >= 80) return 'warn'
  return 'normal'
})

const monthlyRemainingLabel = computed(() => {
  const lim = monthlyLimitBytes.value
  if (lim === null) return ''
  const rem = Math.max(0, lim - monthlyUsedBytes.value)
  return `剩余 ${formatBytes(rem)}`
})

const filteredLinks = computed(() => {
  const now = nowSec.value
  const q = keyword.value.trim().toLowerCase()
  return rawLinks.value
    .filter((dl) => {
      const exp = isLinkExpired(dl, now)
      if (tab.value === 'active' && (dl.disabled || exp)) return false
      if (tab.value === 'disabled' && !dl.disabled) return false
      if (tab.value === 'expired' && !(!dl.disabled && exp)) return false
      if (q) {
        return (
          dl.sourceName.toLowerCase().includes(q) ||
          dl.sourcePath.toLowerCase().includes(q) ||
          dl.id.toLowerCase().includes(q)
        )
      }
      return true
    })
    .map((dl) => ({
      dl,
      status: linkStatusInfo(dl, now),
      monthBytesLabel: formatBytes(dl.bytesServedMonth || 0),
      bytesLabel: formatBytes(dl.bytesServed),
      ipDailyLabel:
        dl.maxBytesPerIpDaily > 0 ? `${formatBytes(dl.maxBytesPerIpDaily)}/日` : '',
      expiryLabel: dl.expiresAt <= 0 ? '永久有效' : formatTime(dl.expiresAt),
    }))
})

const detailLink = computed(
  () => rawLinks.value.find((dl) => dl.id === detailLinkId.value) ?? null,
)

async function loadLinks(): Promise<void> {
  const token = listGate.next()
  loading.value = true
  try {
    const res = await api.get<{
      items?: DirectLinkItem[]
      quota?: DirectLinkQuotaSummary
    } | null>('/api/direct-link')
    if (!listGate.isLatest(token)) return
    nowSec.value = Math.floor(Date.now() / 1000)
    rawLinks.value = Array.isArray(res?.items) ? res.items : []
    quotaSummary.value = res?.quota ?? null
    if (detailLinkId.value && !rawLinks.value.some((dl) => dl.id === detailLinkId.value)) {
      detailLinkId.value = null
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('direct-links.list', err)
    toasts.error('读取直链列表失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

function onLinkCreated(link: DirectLinkItem): void {
  nowSec.value = Math.floor(Date.now() / 1000)
  rawLinks.value = [link, ...rawLinks.value.filter((it) => it.id !== link.id)]
}

function onLinkUpdated(link: DirectLinkItem): void {
  nowSec.value = Math.floor(Date.now() / 1000)
  rawLinks.value = rawLinks.value.map((it) => (it.id === link.id ? link : it))
}

function openDetail(dl: DirectLinkItem): void {
  closeContextMenu()
  detailLinkId.value = dl.id
}

async function copyDirectUrl(token: string): Promise<void> {
  await copyWithToast(directUrlFor(token), '直链地址已复制', toasts)
}

function openDirectPublic(token: string): void {
  window.open(directUrlFor(token), '_blank', 'noopener')
}

async function toggleLinkStatus(dl: DirectLinkItem): Promise<void> {
  if (togglingId.value) return

  const nextDisabled = !dl.disabled
  if (!nextDisabled && isLinkExpired(dl)) {
    toasts.error('该直链已过期，请在设置中重新选择有效期')
    openDetail(dl)
    return
  }

  togglingId.value = dl.id
  try {
    const res = await api.patch<{ link: DirectLinkItem }>(
      `/api/direct-link/${encodeURIComponent(dl.id)}`,
      {
        disabled: nextDisabled,
      },
    )
    onLinkUpdated(res.link)
    toasts.success(nextDisabled ? '直链已停用' : '直链已启用')
  } catch (err) {
    logError('direct-link.status', err)
    toasts.error('更新状态失败', describeError(err))
  } finally {
    if (togglingId.value === dl.id) {
      togglingId.value = null
    }
  }
}

// ---------------------------------------------------------------- 删除直链与右键菜单

const deleteOpen = ref(false)
const deleteTarget = ref<DirectLinkItem | null>(null)
const deleteBusy = ref(false)

function openDelete(dl: DirectLinkItem): void {
  closeContextMenu()
  deleteTarget.value = dl
  deleteOpen.value = true
}

async function doDeleteLink(): Promise<void> {
  const target = deleteTarget.value
  if (!target || deleteBusy.value) return
  deleteBusy.value = true
  try {
    await api.del(`/api/direct-link/${encodeURIComponent(target.id)}`)
    rawLinks.value = rawLinks.value.filter((dl) => dl.id !== target.id)
    if (detailLinkId.value === target.id) {
      detailLinkId.value = null
    }
    deleteOpen.value = false
    deleteTarget.value = null
    toasts.success('直链已删除')
  } catch (err) {
    logError('direct-link.delete', err)
    toasts.error('删除直链失败', describeError(err))
  } finally {
    deleteBusy.value = false
  }
}

interface DirectLinkContextMenu {
  item: DirectLinkItem
  x: number
  y: number
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  openForButton: openMenuForButton,
  close: closeContextMenu,
} = useContextMenu<DirectLinkContextMenu>()

function openRowButtonMenu(item: DirectLinkItem, event: MouseEvent): void {
  if (contextMenu.value?.item.id === item.id) {
    closeContextMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 168)
}

function onRowContextMenu(item: DirectLinkItem, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function runMenuAction(fn: (item: DirectLinkItem) => void): void {
  const item = contextMenu.value?.item
  closeContextMenu()
  if (item) fn(item)
}

onMounted(() => {
  void loadLinks()
})

onBeforeUnmount(() => {
  listGate.next()
})

// ---------------------------------------------------------------- 自绘滚动条

const listEl = ref<HTMLElement | null>(null)
const listScroll = useOverlayScroll(listEl, 'y')
</script>

<template>
  <div class="dlinks">
    <!-- 顶部命令栏 -->
    <header class="dl-topbar">
      <div class="dl-topbar__left">
        <button
          type="button"
          class="dl-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="dl-search">
          <AppIcon name="search" :size="15" class="dl-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="dl-search__input"
            placeholder="搜索文件名、路径或 Token…"
            aria-label="搜索直链"
          />
          <button
            v-if="keyword"
            type="button"
            class="dl-search__clear"
            aria-label="清空搜索"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="dl-topbar__right">
        <AppButton
          size="sm"
          variant="primary"
          icon="plus"
          class="dl-topbar__btn"
          title="新建直链"
          aria-label="新建直链"
          @click="createModalOpen = true"
        >
          <span class="dl-btn-label">新建直链</span>
        </AppButton>

        <button
          type="button"
          class="dl-iconbtn"
          title="刷新直链"
          aria-label="刷新直链"
          @click="loadLinks"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': loading }" />
        </button>
      </div>
    </header>

    <!-- 状态筛选与流量额度子栏 -->
    <div class="dl-subbar">
      <div class="dl-tabs" role="tablist" aria-label="直链筛选">
        <button
          type="button"
          role="tab"
          class="dl-tab"
          :class="{ 'dl-tab--active': tab === 'all' }"
          :aria-selected="tab === 'all'"
          @click="tab = 'all'"
        >
          <span>全部</span>
          <span class="dl-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="dl-tab"
          :class="{ 'dl-tab--active': tab === 'active' }"
          :aria-selected="tab === 'active'"
          @click="tab = 'active'"
        >
          <span>生效中</span>
          <span class="dl-tab__count">{{ tabCounts.active }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="dl-tab"
          :class="{ 'dl-tab--active': tab === 'disabled' }"
          :aria-selected="tab === 'disabled'"
          @click="tab = 'disabled'"
        >
          <span>已停用</span>
          <span class="dl-tab__count">{{ tabCounts.disabled }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="dl-tab"
          :class="{ 'dl-tab--active': tab === 'expired' }"
          :aria-selected="tab === 'expired'"
          @click="tab = 'expired'"
        >
          <span>已过期</span>
          <span class="dl-tab__count">{{ tabCounts.expired }}</span>
        </button>
      </div>

      <div class="dl-quota-pill" aria-label="直链流量额度">
        <div
          class="dl-quota-seg"
          :title="
            quotaSummary?.monthPeriod
              ? `${quotaSummary.monthPeriod} (UTC)${monthlyRemainingLabel ? ` · ${monthlyRemainingLabel}` : ''}`
              : '本月直链流量额度'
          "
        >
          <AppIcon name="activity" :size="13" class="dl-quota-icon" />
          <span class="dl-quota-k">本月</span>
          <span class="dl-quota-v mono">
            <strong>{{ formatBytes(monthlyUsedBytes) }}</strong>
            <span class="dl-quota-slash">/</span>
            <span>{{ monthlyLimitLabel }}</span>
          </span>
          <span v-if="monthlyQuotaPercent !== null" class="dl-quota-meter">
            <span class="dl-quota-track">
              <span
                class="dl-quota-fill"
                :class="`dl-quota-fill--${monthlyQuotaTone}`"
                :style="{ width: `${monthlyQuotaPercent}%` }"
              />
            </span>
            <span class="dl-quota-pct mono">{{ monthlyQuotaPercent }}%</span>
          </span>
        </div>

        <span class="dl-quota-divider" aria-hidden="true" />

        <div class="dl-quota-seg" title="当前所有直链的历史累计流出流量">
          <span class="dl-quota-k">累计</span>
          <span class="dl-quota-v mono">
            <strong>{{ formatBytes(totalBytesServed) }}</strong>
          </span>
        </div>
      </div>
    </div>

    <!-- 全宽表格式直链列表 -->
    <section class="dl-stage ovscroll-layer ovscroll-layer--y" aria-label="直链列表">
      <div ref="listEl" class="dl-scroll ovscroll">
        <div v-if="loading && rawLinks.length === 0" class="dl-empty">
          <span class="spinner" />
          <p class="faint">正在加载直链…</p>
        </div>

        <div v-else-if="filteredLinks.length === 0" class="dl-empty">
          <div class="dl-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'link'" :size="26" />
          </div>
          <p class="dl-empty__title">
            {{ keyword || tab !== 'all' ? '没有匹配的直链记录' : '还没有创建直链' }}
          </p>
          <AppButton
            v-if="!keyword && tab === 'all'"
            size="sm"
            variant="primary"
            icon="plus"
            @click="createModalOpen = true"
          >
            新建直链
          </AppButton>
        </div>

        <div v-else class="dl-table">
          <div class="dlhead dlgrid">
            <span class="dlcell">文件</span>
            <span class="dlcell dlcell--status">状态</span>
            <span class="dlcell dlcell--downloads">下载 / 单 IP 日限</span>
            <span class="dlcell dlcell--bytes">本月 / 累计流量</span>
            <span class="dlcell dlcell--expiry">有效期</span>
            <span class="dlcell dlcell--ops" aria-hidden="true" />
          </div>

          <div
            v-for="{ dl, status, monthBytesLabel, bytesLabel, ipDailyLabel, expiryLabel } in filteredLinks"
            :key="dl.id"
            class="dlrow dlgrid"
            :class="{
              'dlrow--open': detailLinkId === dl.id,
              'dlrow--menu': contextMenu?.item.id === dl.id,
            }"
            tabindex="0"
            @click="openDetail(dl)"
            @keydown.enter.self="openDetail(dl)"
            @keydown.space.self.prevent="openDetail(dl)"
            @contextmenu="onRowContextMenu(dl, $event)"
          >
            <div class="dlcell dlrow__main">
              <FileKindIcon :name="dl.sourceName" :is-folder="false" :size="20" />
              <div class="dlrow__text">
                <span class="dlrow__name truncate">{{ dl.sourceName }}</span>
                <code class="dlrow__path truncate mono">{{ dl.sourcePath }}</code>
                <span class="dlrow__sub-mobile">
                  <span class="sdot" :class="status.dotCls" />
                  <span>{{ status.label }}</span>
                  <span>·</span>
                  <span>
                    {{ dl.hits }}{{ dl.maxHits <= 0 ? '' : `/${dl.maxHits}` }} 次
                  </span>
                  <span>·</span>
                  <span>本月 {{ monthBytesLabel }} / 累计 {{ bytesLabel }}</span>
                  <template v-if="ipDailyLabel">
                    <span>·</span>
                    <span>IP ≤ {{ ipDailyLabel }}</span>
                  </template>
                </span>
              </div>
            </div>

            <div class="dlcell dlcell--status">
              <span class="dlrow__status">
                <span class="sdot" :class="status.dotCls" />
                <span>{{ status.label }}</span>
              </span>
            </div>

            <div class="dlcell dlcell--downloads">
              <div class="dlrow__stack">
                <span class="dlrow__metric">
                  <AppIcon name="download" :size="13" />
                  <span>{{ dl.hits }}{{ dl.maxHits <= 0 ? '' : ` / ${dl.maxHits}` }}</span>
                </span>
                <span v-if="ipDailyLabel" class="dlrow__subval mono">
                  IP ≤ {{ ipDailyLabel }}
                </span>
              </div>
            </div>

            <div class="dlcell dlcell--bytes">
              <div class="dlrow__stack">
                <span class="dlrow__bytes mono">本月 {{ monthBytesLabel }}</span>
                <span class="dlrow__subval mono">累计 {{ bytesLabel }}</span>
              </div>
            </div>

            <div class="dlcell dlcell--expiry">
              <span class="dlrow__expiry">{{ expiryLabel }}</span>
            </div>

            <div class="dlcell dlcell--ops dlrow__actions" @click.stop>
              <button
                type="button"
                class="dlrow__act"
                title="复制直链"
                aria-label="复制直链"
                @click="copyDirectUrl(dl.id)"
              >
                <AppIcon name="copy" :size="15" />
              </button>
              <button
                type="button"
                class="dlrow__act dlmenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openRowButtonMenu(dl, $event)"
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
    <footer class="dl-status">
      <span>
        共 {{ tabCounts.all }} 条直链 · 生效中 {{ tabCounts.active }} 条 · 本月直链流量
        {{ formatBytes(monthlyUsedBytes) }} / {{ monthlyLimitLabel }} · 累计消耗
        {{ formatBytes(totalBytesServed) }}
      </span>
    </footer>

    <!-- 右键/三点操作菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="dlmenu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="dlmenu__item" role="menuitem" @click="runMenuAction(openDetail)">
          <AppIcon name="settings" :size="15" />
          <span>管理直链</span>
        </button>
        <button type="button" class="dlmenu__item" role="menuitem" @click="runMenuAction((it) => copyDirectUrl(it.id))">
          <AppIcon name="copy" :size="15" />
          <span>复制直链</span>
        </button>
        <button type="button" class="dlmenu__item" role="menuitem" @click="runMenuAction((it) => openDirectPublic(it.id))">
          <AppIcon name="external" :size="15" />
          <span>打开直链</span>
        </button>
        <button type="button" class="dlmenu__item" role="menuitem" @click="runMenuAction(toggleLinkStatus)">
          <AppIcon :name="contextMenu.item.disabled ? 'play' : 'pause'" :size="15" />
          <span>{{ contextMenu.item.disabled ? '启用直链' : '停用直链' }}</span>
        </button>
        <hr class="dlmenu__sep" />
        <button
          type="button"
          class="dlmenu__item dlmenu__item--danger"
          role="menuitem"
          @click="runMenuAction(openDelete)"
        >
          <AppIcon name="trash" :size="15" />
          <span>删除直链</span>
        </button>
      </div>
    </Teleport>

    <!-- 新建直链弹层 -->
    <DirectLinkCreateModal
      :open="createModalOpen"
      @close="createModalOpen = false"
      @created="onLinkCreated"
    />

    <!-- 管理与设置弹层 -->
    <DirectLinkDetailModal
      :open="detailLink !== null"
      :link="detailLink"
      @close="detailLinkId = null"
      @updated="onLinkUpdated"
      @request-delete="openDelete"
    />

    <!-- 删除确认 -->
    <ConfirmDialog
      :open="deleteOpen"
      title="删除直链"
      :message="`确定删除「${deleteTarget?.sourceName || ''}」的直链吗？`"
      detail="删除后直链立即失效，原文件不受影响。"
      confirm-text="删除直链"
      danger
      :busy="deleteBusy"
      @close="deleteOpen = false"
      @confirm="doDeleteLink"
    />
  </div>
</template>

<style scoped>
.dlinks {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.dl-topbar {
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

.dl-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.dl-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.dl-burger {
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

.dl-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .dl-burger {
    display: inline-flex;
  }
}

.dl-search {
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

.dl-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.dl-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.dl-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.dl-search__input {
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

.dl-search__input::placeholder {
  color: var(--c-text-faint);
}

.dl-search__clear {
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

.dl-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.dl-iconbtn {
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

.dl-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 状态筛选与流量额度子栏 */

.dl-subbar {
  min-height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface);
}

.dl-tabs {
  min-width: 0;
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.dl-tabs::-webkit-scrollbar {
  display: none;
}

.dl-tab {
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

.dl-tab:hover {
  color: var(--c-text);
}

.dl-tab--active {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
}

.dl-tab__count {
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

.dl-tab--active .dl-tab__count {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.dl-quota-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-height: 28px;
  padding: 0 10px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  line-height: 1;
}

.dl-quota-seg {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}

.dl-quota-icon {
  color: var(--c-text-faint);
  flex: none;
}

.dl-quota-k {
  color: var(--c-text-faint);
}

.dl-quota-v {
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.dl-quota-v strong {
  color: var(--c-text);
  font-weight: 600;
}

.dl-quota-slash {
  margin: 0 3px;
  color: var(--c-text-faint);
}

.dl-quota-meter {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-left: 2px;
}

.dl-quota-track {
  display: inline-block;
  width: 56px;
  height: 5px;
  border-radius: var(--r-pill);
  background: var(--c-surface-sunken);
  overflow: hidden;
  vertical-align: middle;
}

.dl-quota-fill {
  display: block;
  height: 100%;
  border-radius: var(--r-pill);
  transition: width 0.2s ease;
}

.dl-quota-fill--normal {
  background: var(--c-accent);
}

.dl-quota-fill--warn {
  background: var(--c-warn);
}

.dl-quota-fill--danger {
  background: var(--c-danger);
}

.dl-quota-pct {
  font-size: 11px;
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
}

.dl-quota-divider {
  width: 1px;
  height: 12px;
  background: var(--c-border-line);
  flex: none;
}

/* ---------------------------------------------------------------- 全宽表格式列表 */

.dl-stage {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.dl-scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.dl-empty {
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

.dl-empty__emblem {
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

.dl-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.dl-table {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
}

.dlgrid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 84px 136px 136px 136px 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.dlhead {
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

.dlrow {
  min-height: 56px;
  padding-top: 8px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--c-border-line);
  cursor: pointer;
  transition: background-color 0.1s ease;
}

.dlrow:hover {
  background: var(--c-surface-2);
}

.dlrow--open,
.dlrow--open:hover,
.dlrow--menu,
.dlrow--menu:hover {
  background: var(--c-accent-weak);
}

.dlcell {
  min-width: 0;
  display: flex;
  align-items: center;
}

.dlcell--ops {
  justify-content: flex-end;
}

.dlrow__main {
  gap: var(--sp-3);
  overflow: hidden;
}

.dlrow__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.dlrow__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
}

.dlrow__path {
  font-size: 11px;
  color: var(--c-text-faint);
}

.dlrow__sub-mobile {
  display: none;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px 5px;
  font-size: 11px;
  line-height: 1.4;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.dlrow__status {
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

.dlrow__stack {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.dlrow__subval {
  font-size: 11px;
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.dlrow__metric {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.dlrow__bytes,
.dlrow__expiry {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.dlrow__actions {
  gap: 2px;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.dlrow:hover .dlrow__actions,
.dlrow:focus-within .dlrow__actions,
.dlrow--open .dlrow__actions,
.dlrow--menu .dlrow__actions {
  opacity: 1;
}

@media (hover: none) {
  .dlrow__actions {
    opacity: 1;
  }
}

.dlrow__act {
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

.dlrow__act:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}

@media (max-width: 1080px) {
  .dlgrid {
    grid-template-columns: minmax(0, 1fr) 76px 116px 124px 64px;
    gap: var(--sp-2);
  }

  .dlcell--expiry {
    display: none;
  }
}

@media (max-width: 960px) {
  .dl-subbar {
    flex-direction: column;
    align-items: stretch;
    gap: 0;
    padding: 0;
  }

  .dl-tabs {
    width: 100%;
    padding: 0 var(--sp-4);
    border-bottom: 1px solid var(--c-border-line);
    box-sizing: border-box;
  }

  .dl-quota-pill {
    width: 100%;
    box-sizing: border-box;
    flex-wrap: wrap;
    min-height: 34px;
    padding: 6px var(--sp-4);
    gap: 6px 12px;
    border: 0;
    border-radius: 0;
    background: var(--c-surface-2);
  }

  .dl-quota-divider {
    height: 10px;
  }
}

@media (max-width: 720px) {
  .dl-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .dl-topbar__btn {
    width: var(--control-h-sm);
    padding: 0;
    gap: 0;
  }

  .dl-topbar__btn .dl-btn-label {
    display: none;
  }

  .dl-tabs {
    padding: 0 var(--sp-3);
  }

  .dl-tab {
    height: 40px;
    padding: 0 var(--sp-2);
    font-size: var(--fs-xs);
  }

  .dl-quota-pill {
    padding: 6px var(--sp-3);
    gap: 6px 10px;
  }

  .dl-quota-track {
    width: 44px;
  }

  .dlhead {
    display: none;
  }

  .dlgrid {
    grid-template-columns: minmax(0, 1fr) 64px;
    gap: var(--sp-2);
    padding-left: var(--sp-3);
    padding-right: var(--sp-3);
  }

  .dlcell--status,
  .dlcell--downloads,
  .dlcell--bytes,
  .dlcell--expiry,
  .dlrow__path {
    display: none;
  }

  .dlrow__sub-mobile {
    display: flex;
  }

  .dlrow__actions {
    opacity: 1;
  }
}

/* ---------------------------------------------------------------- 底部状态栏 */

.dl-status {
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

.dl-status > span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------------------------------------------------------------- 右键/三点操作菜单 */

.dlmenu {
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

.dlmenu__item {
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

.dlmenu__item:hover {
  background: var(--c-hover);
}

.dlmenu__item--danger {
  color: var(--c-danger);
}

.dlmenu__item--danger:hover {
  background: var(--c-danger-weak);
}

.dlmenu__sep {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: 4px 6px;
}
</style>
