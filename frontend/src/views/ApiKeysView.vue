<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import type { APIKeyRecord } from '@/api/types'
import { downloadBlob } from '@/delivery/client'
import ApiKeyCreateModal from '@/components/ApiKeyCreateModal.vue'
import ApiKeyEditModal from '@/components/ApiKeyEditModal.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { formatApiKeyScope, formatApiKeyScopeDesc, parseApiKeyScopes } from '@/lib/apiScopes'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatRelative, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type KeyTab = 'all' | 'active' | 'expired'

const toasts = useToasts()
const listGate = createRequestGate()

const rawKeys = ref<APIKeyRecord[]>([])
const loading = ref(false)
const tab = ref<KeyTab>('all')
const keyword = ref('')
const detailKeyId = ref<string | null>(null)
const createModalOpen = ref(false)
const sdkBusy = ref(false)

const nowSec = ref(Math.floor(Date.now() / 1000))

function isKeyExpired(k: APIKeyRecord, now = nowSec.value): boolean {
  return k.expiresAt !== null && k.expiresAt <= now
}

const tabCounts = computed(() => {
  const now = nowSec.value
  let active = 0
  let expired = 0
  for (const k of rawKeys.value) {
    if (isKeyExpired(k, now)) expired += 1
    else active += 1
  }
  return {
    all: rawKeys.value.length,
    active,
    expired,
  }
})

const filteredKeys = computed(() => {
  const now = nowSec.value
  const q = keyword.value.trim().toLowerCase()
  return rawKeys.value
    .filter((k) => {
      const expired = isKeyExpired(k, now)
      if (tab.value === 'active' && expired) return false
      if (tab.value === 'expired' && !expired) return false
      if (q) {
        const scopesMatch = parseApiKeyScopes(k.scopes).some((sc) => {
          const code = sc.toLowerCase()
          const label = formatApiKeyScope(sc).toLowerCase()
          const desc = formatApiKeyScopeDesc(sc).toLowerCase()
          return code.includes(q) || label.includes(q) || desc.includes(q)
        })
        return (
          k.name.toLowerCase().includes(q) ||
          k.keyPrefix.toLowerCase().includes(q) ||
          k.workspace.toLowerCase().includes(q) ||
          k.scopes.toLowerCase().includes(q) ||
          scopesMatch
        )
      }
      return true
    })
    .map((k) => ({
      k,
      expired: isKeyExpired(k, now),
      scopes: parseApiKeyScopes(k.scopes),
      usedTitle: k.lastUsedAt > 0 ? formatTime(k.lastUsedAt) : undefined,
      usedLabel: k.lastUsedAt > 0 ? formatRelative(k.lastUsedAt) : '尚未使用',
      expiryLabel: k.expiresAt === null ? '永不过期' : formatTime(k.expiresAt),
    }))
})

const detailKey = computed(
  () => rawKeys.value.find((k) => k.id === detailKeyId.value) ?? null,
)

async function downloadSdk(): Promise<void> {
  if (sdkBusy.value) return
  sdkBusy.value = true
  try {
    const { blob, contentDisposition } = await api.downloadBlob('/api/api-keys/sdk')
    const match = (contentDisposition || '').match(/filename\*?=(?:UTF-8''|"?)([^";]+)/i)
    const filename = match?.[1]?.replace(/"/g, '').trim() || 'XiaoyuPostHub-Next_SDK_v5.zip'
    downloadBlob(blob, filename)
  } catch (err) {
    logError('apikey.sdk', err)
    toasts.error('下载 SDK 失败', describeError(err))
  } finally {
    sdkBusy.value = false
  }
}

async function loadKeys(): Promise<void> {
  const token = listGate.next()
  loading.value = true
  try {
    const res = await api.get<{ items?: APIKeyRecord[] } | null>('/api/api-keys')
    if (!listGate.isLatest(token)) return
    nowSec.value = Math.floor(Date.now() / 1000)
    rawKeys.value = Array.isArray(res?.items) ? res.items : []
    if (detailKeyId.value && !rawKeys.value.some((k) => k.id === detailKeyId.value)) {
      detailKeyId.value = null
    }
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('apikeys.list', err)
    toasts.error('读取 API 密钥失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

function onKeyCreated(record: APIKeyRecord): void {
  nowSec.value = Math.floor(Date.now() / 1000)
  rawKeys.value = [record, ...rawKeys.value.filter((it) => it.id !== record.id)]
}

const editTarget = ref<APIKeyRecord | null>(null)

function openEdit(k: APIKeyRecord): void {
  closeContextMenu()
  editTarget.value = k
}

function onKeyUpdated(record: APIKeyRecord): void {
  rawKeys.value = rawKeys.value.map((it) => (it.id === record.id ? record : it))
}

function openDetail(k: APIKeyRecord): void {
  closeContextMenu()
  detailKeyId.value = k.id
}

async function copyPrefix(prefix: string): Promise<void> {
  await copyWithToast(prefix, '密钥前缀已复制', toasts, '复制失败')
}

// ---------------------------------------------------------------- 吊销确认与上下文菜单

const revokeOpen = ref(false)
const revokeTarget = ref<APIKeyRecord | null>(null)
const revokeBusy = ref(false)

function openRevoke(k: APIKeyRecord): void {
  closeContextMenu()
  revokeTarget.value = k
  revokeOpen.value = true
}

async function doRevokeKey(): Promise<void> {
  const target = revokeTarget.value
  if (!target || revokeBusy.value) return
  revokeBusy.value = true
  try {
    await api.del(`/api/api-keys/${encodeURIComponent(target.id)}`)
    rawKeys.value = rawKeys.value.filter((k) => k.id !== target.id)
    if (detailKeyId.value === target.id) {
      detailKeyId.value = null
    }
    revokeOpen.value = false
    revokeTarget.value = null
    toasts.success('API 密钥已吊销')
  } catch (err) {
    logError('apikey.revoke', err)
    toasts.error('吊销密钥失败', describeError(err))
  } finally {
    revokeBusy.value = false
  }
}

interface KeyContextMenu {
  item: APIKeyRecord
  x: number
  y: number
}

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  openForButton: openMenuForButton,
  close: closeContextMenu,
} = useContextMenu<KeyContextMenu>()

function openRowButtonMenu(item: APIKeyRecord, event: MouseEvent): void {
  if (contextMenu.value?.item.id === item.id) {
    closeContextMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 168)
}

function onRowContextMenu(item: APIKeyRecord, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

function runMenuAction(fn: (item: APIKeyRecord) => void): void {
  const item = contextMenu.value?.item
  closeContextMenu()
  if (item) fn(item)
}

onMounted(() => {
  void loadKeys()
})

onBeforeUnmount(() => {
  listGate.next()
})

// ---------------------------------------------------------------- 自绘滚动条

const listEl = ref<HTMLElement | null>(null)
const listScroll = useOverlayScroll(listEl, 'y')
</script>

<template>
  <div class="apikeys">
    <!-- 顶部命令栏 -->
    <header class="ak-topbar">
      <div class="ak-topbar__left">
        <button
          type="button"
          class="ak-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="ak-search">
          <AppIcon name="search" :size="15" class="ak-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="ak-search__input"
            placeholder="搜索名称、前缀或目录…"
            aria-label="搜索 API 密钥"
          />
          <button
            v-if="keyword"
            type="button"
            class="ak-search__clear"
            aria-label="清空搜索"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ak-topbar__right">
        <AppButton
          size="sm"
          icon="download"
          class="ak-topbar__btn"
          title="下载 SDK"
          aria-label="下载 SDK"
          :loading="sdkBusy"
          @click="downloadSdk"
        >
          <span class="ak-btn-label">下载 SDK</span>
        </AppButton>

        <AppButton
          size="sm"
          variant="primary"
          icon="plus"
          class="ak-topbar__btn"
          title="新建密钥"
          aria-label="新建密钥"
          @click="createModalOpen = true"
        >
          <span class="ak-btn-label">新建密钥</span>
        </AppButton>

        <button
          type="button"
          class="ak-iconbtn"
          title="刷新密钥"
          aria-label="刷新密钥"
          @click="loadKeys"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': loading }" />
        </button>
      </div>
    </header>

    <!-- 状态筛选子栏 -->
    <div class="ak-subbar">
      <div class="ak-tabs" role="tablist" aria-label="密钥状态筛选">
        <button
          type="button"
          role="tab"
          class="ak-tab"
          :class="{ 'ak-tab--active': tab === 'all' }"
          :aria-selected="tab === 'all'"
          @click="tab = 'all'"
        >
          <span>全部</span>
          <span class="ak-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ak-tab"
          :class="{ 'ak-tab--active': tab === 'active' }"
          :aria-selected="tab === 'active'"
          @click="tab = 'active'"
        >
          <span>生效中</span>
          <span class="ak-tab__count">{{ tabCounts.active }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ak-tab"
          :class="{ 'ak-tab--active': tab === 'expired' }"
          :aria-selected="tab === 'expired'"
          @click="tab = 'expired'"
        >
          <span>已过期</span>
          <span class="ak-tab__count">{{ tabCounts.expired }}</span>
        </button>
      </div>

      <span class="ak-subbar__total">共 {{ filteredKeys.length }} 个密钥</span>
    </div>

    <!-- 全宽表格式列表 -->
    <section class="ak-stage ovscroll-layer ovscroll-layer--y" aria-label="API 密钥列表">
      <div ref="listEl" class="ak-scroll ovscroll">
        <div v-if="loading && rawKeys.length === 0" class="ak-empty">
          <span class="spinner" />
          <p class="faint">正在加载 API 密钥…</p>
        </div>

        <div v-else-if="filteredKeys.length === 0" class="ak-empty">
          <div class="ak-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'ri-terminal-box-line'" :size="26" />
          </div>
          <p class="ak-empty__title">
            {{ keyword || tab !== 'all' ? '没有匹配的 API 密钥' : '还没有创建 API 密钥' }}
          </p>
          <AppButton
            v-if="!keyword && tab === 'all'"
            size="sm"
            variant="primary"
            icon="plus"
            @click="createModalOpen = true"
          >
            新建密钥
          </AppButton>
        </div>

        <div v-else class="ak-table">
          <div class="akhead akgrid">
            <span class="akcell">密钥名称</span>
            <span class="akcell akcell--scope">工作区与权限</span>
            <span class="akcell akcell--status">状态</span>
            <span class="akcell akcell--used">最近使用</span>
            <span class="akcell akcell--expiry">有效期</span>
            <span class="akcell akcell--ops" aria-hidden="true" />
          </div>

          <div
            v-for="{ k, expired, scopes, usedTitle, usedLabel, expiryLabel } in filteredKeys"
            :key="k.id"
            class="akrow akgrid"
            :class="{
              'akrow--open': detailKeyId === k.id,
              'akrow--menu': contextMenu?.item.id === k.id,
            }"
            tabindex="0"
            @click="openDetail(k)"
            @keydown.enter.self="openDetail(k)"
            @keydown.space.self.prevent="openDetail(k)"
            @contextmenu="onRowContextMenu(k, $event)"
          >
            <div class="akcell akrow__main">
              <span class="akrow__emblem" aria-hidden="true">
                <AppIcon name="key" :size="16" />
              </span>
              <div class="akrow__text">
                <span class="akrow__name truncate">{{ k.name }}</span>
                <code class="akrow__prefix truncate mono">{{ k.keyPrefix }}…</code>
                <span class="akrow__sub-mobile">
                  <span
                    class="sdot"
                    :class="expired ? 'sdot--expired' : 'sdot--active'"
                  />
                  <span>{{ expired ? '已过期' : '生效中' }}</span>
                  <span>·</span>
                  <code class="mono">{{ k.workspace }}</code>
                  <span>·</span>
                  <span>
                    {{
                      scopes.length === 0
                        ? '全部权限'
                        : `${scopes.length} 项权限`
                    }}
                  </span>
                </span>
              </div>
            </div>

            <div class="akcell akcell--scope akrow__scope-col">
              <div class="akrow__ws-row">
                <AppIcon name="folder" :size="12" class="akrow__ws-icon" />
                <code class="akrow__ws truncate mono" :title="k.workspace">{{ k.workspace }}</code>
              </div>
              <div class="akrow__pills">
                <span v-if="scopes.length === 0" class="ak-pill ak-pill--all">全部权限</span>
                <template v-else>
                  <span
                    v-for="sc in scopes.slice(0, 2)"
                    :key="sc"
                    class="ak-pill"
                    :title="formatApiKeyScopeDesc(sc)"
                  >
                    {{ formatApiKeyScope(sc) }}
                  </span>
                  <span
                    v-if="scopes.length > 2"
                    class="ak-pill ak-pill--more"
                    :title="scopes.slice(2).map(formatApiKeyScope).join('、')"
                  >
                    +{{ scopes.length - 2 }}
                  </span>
                </template>
              </div>
            </div>

            <div class="akcell akcell--status">
              <span
                class="ak-status-pill"
                :class="expired ? 'ak-status-pill--expired' : 'ak-status-pill--active'"
              >
                <span
                  class="sdot"
                  :class="expired ? 'sdot--expired' : 'sdot--active'"
                />
                <span>{{ expired ? '已过期' : '生效中' }}</span>
              </span>
            </div>

            <div class="akcell akcell--used">
              <span class="akrow__meta" :title="usedTitle">
                {{ usedLabel }}
              </span>
            </div>

            <div class="akcell akcell--expiry">
              <span class="akrow__meta">
                {{ expiryLabel }}
              </span>
            </div>

            <div class="akcell akcell--ops akrow__actions" @click.stop>
              <button
                type="button"
                class="akrow__act"
                title="重命名与调整权限"
                aria-label="重命名与调整权限"
                @click="openEdit(k)"
              >
                <AppIcon name="edit" :size="15" />
              </button>
              <button
                type="button"
                class="akrow__act"
                title="复制前缀"
                aria-label="复制前缀"
                @click="copyPrefix(k.keyPrefix)"
              >
                <AppIcon name="copy" :size="15" />
              </button>
              <button
                type="button"
                class="akrow__act akmenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openRowButtonMenu(k, $event)"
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
    <footer class="ak-status">
      <span>共 {{ tabCounts.all }} 个密钥 · 生效中 {{ tabCounts.active }} 个</span>
    </footer>

    <!-- 右键/三点操作菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="akmenu"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <button type="button" class="akmenu__item" role="menuitem" @click="runMenuAction(openDetail)">
          <AppIcon name="info" :size="15" />
          <span>查看密钥</span>
        </button>
        <button type="button" class="akmenu__item" role="menuitem" @click="runMenuAction(openEdit)">
          <AppIcon name="edit" :size="15" />
          <span>重命名与调整权限</span>
        </button>
        <button type="button" class="akmenu__item" role="menuitem" @click="runMenuAction((it) => copyPrefix(it.keyPrefix))">
          <AppIcon name="copy" :size="15" />
          <span>复制前缀</span>
        </button>
        <hr class="akmenu__sep" />
        <button
          type="button"
          class="akmenu__item akmenu__item--danger"
          role="menuitem"
          @click="runMenuAction(openRevoke)"
        >
          <AppIcon name="trash" :size="15" />
          <span>吊销密钥</span>
        </button>
      </div>
    </Teleport>

    <!-- 新建密钥弹层 -->
    <ApiKeyCreateModal
      :open="createModalOpen"
      @close="createModalOpen = false"
      @created="onKeyCreated"
    />

    <!-- 编辑密钥弹层 -->
    <ApiKeyEditModal
      :open="editTarget !== null"
      :record="editTarget"
      @close="editTarget = null"
      @updated="onKeyUpdated"
    />

    <!-- 密钥详情弹层 -->
    <AppModal
      :open="detailKey !== null"
      title="API 密钥详情"
      width="md"
      @close="detailKeyId = null"
    >
      <div v-if="detailKey" class="ak-detail">
        <div class="akd-hero">
          <span class="akd-hero__emblem" aria-hidden="true">
            <AppIcon name="key" :size="18" />
          </span>
          <div class="akd-hero__body">
            <strong class="akd-hero__name truncate">{{ detailKey.name }}</strong>
            <div class="akd-hero__sub">
              <code class="mono akd-hero__prefix">{{ detailKey.keyPrefix }}…</code>
              <button
                type="button"
                class="akd-copy-btn"
                title="复制前缀"
                aria-label="复制前缀"
                @click="copyPrefix(detailKey.keyPrefix)"
              >
                <AppIcon name="copy" :size="13" />
              </button>
            </div>
          </div>
          <span
            class="ak-status-pill"
            :class="isKeyExpired(detailKey) ? 'ak-status-pill--expired' : 'ak-status-pill--active'"
          >
            <span
              class="sdot"
              :class="isKeyExpired(detailKey) ? 'sdot--expired' : 'sdot--active'"
            />
            <span>{{ isKeyExpired(detailKey) ? '已过期' : '生效中' }}</span>
          </span>
        </div>

        <div class="akd-meta">
          <div class="akd-meta__ws">
            <span class="akd-meta__label">
              <AppIcon name="folder" :size="12" />
              <span>限定工作区</span>
            </span>
            <code class="mono akd-meta__ws-val truncate" :title="detailKey.workspace">
              {{ detailKey.workspace }}
            </code>
          </div>
          <div class="akd-meta__grid">
            <div class="akd-meta__cell">
              <span class="akd-meta__label">创建时间</span>
              <span class="akd-meta__val">{{ formatTime(detailKey.createdAt) }}</span>
            </div>
            <div class="akd-meta__cell">
              <span class="akd-meta__label">最近使用</span>
              <span class="akd-meta__val">
                {{ detailKey.lastUsedAt > 0 ? formatTime(detailKey.lastUsedAt) : '尚未使用' }}
              </span>
            </div>
            <div class="akd-meta__cell">
              <span class="akd-meta__label">有效期</span>
              <span class="akd-meta__val">
                {{ detailKey.expiresAt === null ? '永不过期' : formatTime(detailKey.expiresAt) }}
              </span>
            </div>
          </div>
        </div>

        <div class="akd-perms">
          <div class="akd-perms__head">
            <span class="akd-perms__title">密钥权限</span>
            <span class="akd-perms__count">
              {{
                parseApiKeyScopes(detailKey.scopes).length === 0
                  ? '全部权限'
                  : `${parseApiKeyScopes(detailKey.scopes).length} 项`
              }}
            </span>
          </div>
          <div v-if="parseApiKeyScopes(detailKey.scopes).length === 0" class="akd-perms__all">
            <AppIcon name="check" :size="14" />
            <span>继承当前账号全部权限</span>
          </div>
          <div v-else class="akd-perm-grid">
            <div
              v-for="sc in parseApiKeyScopes(detailKey.scopes)"
              :key="sc"
              class="akd-perm-item"
            >
              <span class="akd-perm-item__icon" aria-hidden="true">
                <AppIcon name="check" :size="12" />
              </span>
              <div class="akd-perm-item__body">
                <span class="akd-perm-item__title">{{ formatApiKeyScope(sc) }}</span>
                <span class="akd-perm-item__desc">{{ formatApiKeyScopeDesc(sc) }}</span>
              </div>
            </div>
          </div>
        </div>
      </div>

      <template #footer>
        <AppButton
          v-if="detailKey"
          icon="edit"
          @click="openEdit(detailKey)"
        >
          重命名与调整权限
        </AppButton>
        <AppButton
          v-if="detailKey"
          variant="danger"
          icon="trash"
          @click="openRevoke(detailKey)"
        >
          吊销密钥
        </AppButton>
      </template>
    </AppModal>

    <!-- 吊销确认 -->
    <ConfirmDialog
      :open="revokeOpen"
      title="吊销 API 密钥"
      :message="`确定吊销密钥「${revokeTarget?.name || ''}」吗？`"
      detail="吊销后无法恢复，所有使用该密钥的调用将立即失效。"
      confirm-text="吊销密钥"
      danger
      :busy="revokeBusy"
      @close="revokeOpen = false"
      @confirm="doRevokeKey"
    />
  </div>
</template>

<style scoped>
.apikeys {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.ak-topbar {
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

.ak-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.ak-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.ak-burger {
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

.ak-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .ak-burger {
    display: inline-flex;
  }
}

.ak-search {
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

.ak-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.ak-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.ak-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.ak-search__input {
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

.ak-search__input::placeholder {
  color: var(--c-text-faint);
}

.ak-search__clear {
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

.ak-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.ak-iconbtn {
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

.ak-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 状态筛选子栏 */

.ak-subbar {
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

.ak-tabs {
  min-width: 0;
  flex: 1;
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.ak-tabs::-webkit-scrollbar {
  display: none;
}

.ak-tab {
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

.ak-tab:hover {
  color: var(--c-text);
}

.ak-tab--active {
  color: var(--c-accent);
  border-bottom-color: var(--c-accent);
}

.ak-tab__count {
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

.ak-tab--active .ak-tab__count {
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.ak-subbar__total {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 全宽表格式列表 */

.ak-stage {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.ak-scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.ak-empty {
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

.ak-empty__emblem {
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

.ak-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.ak-table {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
}

.akgrid {
  display: grid;
  grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) 84px 120px 136px 92px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.akhead {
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

.akrow {
  min-height: 64px;
  padding-top: 10px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--c-border-line);
  cursor: pointer;
  transition: background-color 0.1s ease;
}

.akrow:hover {
  background: var(--c-surface-2);
}

.akrow--open,
.akrow--open:hover,
.akrow--menu,
.akrow--menu:hover {
  background: var(--c-accent-weak);
}

.akcell {
  min-width: 0;
  display: flex;
  align-items: center;
}

.akcell--ops {
  justify-content: flex-end;
}

.akrow__main {
  gap: var(--sp-3);
  overflow: hidden;
}

.akrow__emblem {
  width: 34px;
  height: 34px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--c-accent) 22%, transparent);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.akrow__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.akrow__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
}

.akrow__prefix {
  font-size: 11px;
  color: var(--c-text-faint);
}

.akrow__sub-mobile {
  display: none;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.akrow__scope-col {
  flex-direction: column;
  align-items: flex-start;
  gap: 5px;
  overflow: hidden;
}

.akrow__ws-row {
  display: flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  min-width: 0;
}

.akrow__ws-icon {
  flex: none;
  color: var(--c-text-faint);
}

.akrow__ws {
  max-width: 100%;
  font-size: var(--fs-xs);
  color: var(--c-text);
}

.akrow__pills {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
}

.ak-pill {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  color: var(--c-text-muted);
  font-size: 11px;
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.ak-pill--more {
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
}

.ak-pill--all {
  border-color: color-mix(in srgb, var(--c-accent) 28%, transparent);
  background: var(--c-accent-weak);
  color: var(--c-accent);
}

.ak-status-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--r-pill);
  font-size: 11px;
  font-weight: 550;
  white-space: nowrap;
  flex: none;
}

.ak-status-pill--active {
  background: var(--c-success-weak);
  color: var(--c-success);
}

.ak-status-pill--expired {
  background: var(--c-warn-weak);
  color: var(--c-warn);
}

.sdot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex: none;
}

.sdot--active {
  background: var(--c-success);
}

.sdot--expired {
  background: var(--c-warn);
}

.akrow__meta {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.akrow__actions {
  gap: 2px;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.akrow:hover .akrow__actions,
.akrow:focus-within .akrow__actions,
.akrow--open .akrow__actions,
.akrow--menu .akrow__actions {
  opacity: 1;
}

@media (hover: none) {
  .akrow__actions {
    opacity: 1;
  }
}

.akrow__act {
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

.akrow__act:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}

@media (max-width: 1120px) {
  .akgrid {
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) 84px 120px 92px;
  }

  .akcell--expiry {
    display: none;
  }
}

@media (max-width: 920px) {
  .akgrid {
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) 84px 92px;
  }

  .akcell--used {
    display: none;
  }
}

@media (max-width: 720px) {
  .akhead {
    display: none;
  }

  .akgrid {
    grid-template-columns: minmax(0, 1fr) 92px;
    gap: var(--sp-2);
  }

  .akcell--scope,
  .akcell--status,
  .akcell--used,
  .akcell--expiry {
    display: none;
  }

  .akrow__sub-mobile {
    display: flex;
    flex-wrap: wrap;
  }

  .akrow__actions {
    opacity: 1;
  }
}

@media (max-width: 680px) {
  .ak-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .ak-topbar__btn {
    width: var(--control-h-sm);
    padding: 0;
    gap: 0;
  }

  .ak-topbar__btn .ak-btn-label {
    display: none;
  }

  .ak-subbar {
    padding: 0 var(--sp-3);
  }

  .ak-tab {
    padding: 0 var(--sp-2);
  }

  .ak-subbar__total {
    display: none;
  }
}

/* ---------------------------------------------------------------- 底部状态栏 */

.ak-status {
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

.ak-status > span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------------------------------------------------------------- 右键/三点菜单 */

.akmenu {
  position: fixed;
  z-index: var(--z-popover);
  min-width: 160px;
  padding: 4px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-md);
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.akmenu__item {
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

.akmenu__item:hover {
  background: var(--c-hover);
}

.akmenu__item--danger {
  color: var(--c-danger);
}

.akmenu__item--danger:hover {
  background: var(--c-danger-weak);
}

.akmenu__sep {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: 4px 6px;
}

/* ---------------------------------------------------------------- 详情与接入示例弹层 */

.ak-detail {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.akd-hero {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 12px 14px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.akd-hero__emblem {
  width: 38px;
  height: 38px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--c-accent) 24%, transparent);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.akd-hero__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.akd-hero__name {
  font-size: var(--fs-md);
  font-weight: 620;
  color: var(--c-text);
}

.akd-hero__sub {
  display: flex;
  align-items: center;
  gap: 4px;
}

.akd-hero__prefix {
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

.akd-copy-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.akd-copy-btn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.akd-meta {
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.akd-meta__ws {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 10px 14px;
  border-bottom: 1px solid var(--c-border-line);
}

.akd-meta__ws-val {
  min-width: 0;
  font-size: var(--fs-xs);
  color: var(--c-text);
}

.akd-meta__grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

.akd-meta__cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 14px;
  min-width: 0;
}

.akd-meta__cell + .akd-meta__cell {
  border-left: 1px solid var(--c-border-line);
}

@media (max-width: 540px) {
  .akd-meta__ws {
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }

  .akd-meta__grid {
    grid-template-columns: 1fr;
  }

  .akd-meta__cell + .akd-meta__cell {
    border-left: 0;
    border-top: 1px solid var(--c-border-line);
  }
}

.akd-meta__label {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  font-size: 11px;
  color: var(--c-text-faint);
}

.akd-meta__val {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text);
}

.akd-perms {
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  padding: 12px 14px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.akd-perms__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.akd-perms__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.akd-perms__count {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: var(--r-pill);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface);
  color: var(--c-text-faint);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.akd-perms__all {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 8px 10px;
  border: 1px solid color-mix(in srgb, var(--c-accent) 28%, transparent);
  border-radius: var(--r-sm);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
}

.akd-perm-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 540px) {
  .akd-perm-grid {
    grid-template-columns: 1fr;
  }
}

.akd-perm-item {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.akd-perm-item__icon {
  width: 18px;
  height: 18px;
  margin-top: 1px;
  border-radius: var(--r-sm);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.akd-perm-item__body {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.akd-perm-item__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
}

.akd-perm-item__desc {
  font-size: 11px;
  color: var(--c-text-faint);
}
</style>
