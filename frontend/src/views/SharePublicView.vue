<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, ApiError } from '@/api/client'
import type { DeliveryPlan, ShareNodeItem, ShareOpenResult, SharePublicMeta } from '@/api/types'
import logoUrl from '@/assets/logo.svg'
import FileBrowserList, {
  type FileBrowserSortKey,
  type FileBrowserViewMode,
} from '@/components/FileBrowserList.vue'
import FilePreviewModal from '@/components/FilePreviewModal.vue'
import AppBreadcrumb from '@/components/ui/AppBreadcrumb.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import { buildDeliveryParams, downloadDelivery } from '@/delivery/client'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime } from '@/lib/format'
import { renderSafeMarkdown } from '@/lib/markdown'
import { detectPreviewKind, isStreamPreviewKind } from '@/lib/previewKind'
import { applyDocumentTitle } from '@/router'
import { useSession } from '@/stores/session'
import { useTheme } from '@/stores/theme'
import { useToasts } from '@/stores/toast'

const route = useRoute()
const router = useRouter()
const session = useSession()
const theme = useTheme()
const toasts = useToasts()
const gate = createRequestGate()

const loading = ref(true)
const refreshing = ref(false)
const unlocking = ref(false)
const fatalError = ref('')
const meta = ref<SharePublicMeta | null>(null)
const nodes = ref<ShareNodeItem[]>([])
const passwordInput = ref('')
const showPassword = ref(false)
const verifiedPassword = ref('')
const subPath = ref('/')
const dirQuery = ref('')
const viewMode = ref<FileBrowserViewMode>('list')
const sortKey = ref<FileBrowserSortKey>('name')
const sortAsc = ref(true)
const deliveringKey = ref('')
const sortMenuOpen = ref(false)
const sortMenuRef = ref<HTMLElement | null>(null)
const selection = ref<string[]>([])
const lastAnchorPath = ref<string | null>(null)
const batchDownloading = ref(false)
const previewOpen = ref(false)
const previewTarget = ref<{ path: string; name: string; size: number } | null>(null)

const isAuthed = computed(() => session.state.authenticated)
const shareId = computed(() => String(route.params.id ?? '').trim())
const siteName = computed(() => session.state.siteName || 'XiaoyuPostHub')

const themeIcon = computed(() =>
  theme.state.mode === 'system' ? 'monitor' : theme.state.mode === 'dark' ? 'moon' : 'sun',
)

const themeTitle = computed(() => {
  if (theme.state.mode === 'system') return '主题：跟随系统（点击切换浅色）'
  if (theme.state.mode === 'light') return '主题：浅色（点击切换深色）'
  return '主题：深色（点击切换跟随系统）'
})

const canDownload = computed(
  () => session.state.authenticated || session.state.setup?.guestDownload !== false,
)
const canPreview = computed(
  () => session.state.authenticated || session.state.setup?.guestPreview !== false,
)

const deliveryLimitReached = computed(() => {
  const m = meta.value
  if (!m || m.maxDownloads == null || m.maxDownloads <= 0) return false
  return m.downloads >= m.maxDownloads
})

const remainingDeliveries = computed(() => {
  const m = meta.value
  if (!m || m.maxDownloads == null || m.maxDownloads <= 0) return '不限'
  return String(Math.max(0, m.maxDownloads - m.downloads))
})

const expiresLabel = computed(() => {
  const exp = meta.value?.expiresAt
  if (exp == null) return '永久有效'
  return formatTime(exp)
})

const renderedMarkdown = computed(() => {
  const src = meta.value?.markdownBody ?? ''
  return src.trim() ? renderSafeMarkdown(src) : ''
})

const primaryFileNode = computed<ShareNodeItem | null>(() => {
  if (meta.value?.kind !== 'file') return null
  return nodes.value[0] ?? null
})

// 后端文件夹分享的 ListTreeNodes 在 rootPath != '/' 时会把根目录自身放在最前面，
// rootPath == '/' 时只返回根目录下的子孙节点。据此推算映射的根前缀。
const folderRootPrefix = computed(() => {
  const m = meta.value
  const list = nodes.value
  if (!m || m.kind !== 'folder' || list.length === 0) return '/'
  const first = list[0]!
  if (
    first.nodeType === 1 &&
    first.name === m.name &&
    list.every((n) => n === first || n.path.startsWith(`${first.path}/`))
  ) {
    return first.path
  }
  return '/'
})

const currentAbsDir = computed(() => {
  const prefix = folderRootPrefix.value
  if (subPath.value === '/') return prefix
  return prefix === '/' ? subPath.value : `${prefix}${subPath.value}`
})

const visibleItems = computed<ShareNodeItem[]>(() => {
  if (meta.value?.kind !== 'folder') return []
  const dir = currentAbsDir.value
  return nodes.value.filter((n) => n.parentPath === dir)
})

const filteredItems = computed<ShareNodeItem[]>(() => {
  const q = dirQuery.value.trim().toLowerCase()
  const base = q ? visibleItems.value.filter((item) => item.name.toLowerCase().includes(q)) : [...visibleItems.value]
  const dir = sortAsc.value ? 1 : -1
  return base.sort((a, b) => {
    if (a.nodeType !== b.nodeType) return b.nodeType - a.nodeType
    if (sortKey.value === 'size') {
      return (a.size - b.size) * dir || a.name.localeCompare(b.name, 'zh-Hans-CN')
    }
    if (sortKey.value === 'mtime') {
      return (a.mtime - b.mtime) * dir || a.name.localeCompare(b.name, 'zh-Hans-CN')
    }
    return a.name.localeCompare(b.name, 'zh-Hans-CN') * dir
  })
})

const isSearching = computed(() => dirQuery.value.trim().length > 0)
const sortLabel = computed(() =>
  sortKey.value === 'size' ? '按大小' : sortKey.value === 'mtime' ? '按时间' : '按名称',
)

function selectSort(key: FileBrowserSortKey): void {
  if (sortKey.value === key) {
    sortAsc.value = !sortAsc.value
  } else {
    sortKey.value = key
    sortAsc.value = key === 'name'
  }
  sortMenuOpen.value = false
}

function openShareNode(item: ShareNodeItem): void {
  if (item.nodeType === 1) {
    enterFolder(item)
    return
  }
  if (canPreview.value) {
    openFilePreview({ path: item.path, name: item.name, size: item.size })
  } else if (canDownload.value) {
    void deliver(item.path, item.name, item.size)
  }
}

const selectedSet = computed(() => new Set(selection.value))
const allVisibleSelected = computed(
  () => filteredItems.value.length > 0 && filteredItems.value.every((n) => selectedSet.value.has(n.path)),
)
const someVisibleSelected = computed(
  () => filteredItems.value.some((n) => selectedSet.value.has(n.path)) && !allVisibleSelected.value,
)
const selectedItems = computed(() =>
  filteredItems.value.filter((item) => selectedSet.value.has(item.path)),
)
const downloadableSelectedFiles = computed(() =>
  selectedItems.value.filter((item) => item.nodeType === 0),
)

function clearSelection(): void {
  selection.value = []
  lastAnchorPath.value = null
}

function toggleCheck(path: string): void {
  const set = new Set(selection.value)
  if (set.has(path)) {
    set.delete(path)
  } else {
    set.add(path)
    lastAnchorPath.value = path
  }
  selection.value = [...set]
}

function toggleAll(): void {
  if (allVisibleSelected.value) {
    const visiblePaths = new Set(filteredItems.value.map((n) => n.path))
    selection.value = selection.value.filter((p) => !visiblePaths.has(p))
  } else {
    const set = new Set(selection.value)
    for (const n of filteredItems.value) set.add(n.path)
    selection.value = [...set]
  }
}

function onItemClick(item: ShareNodeItem, event: MouseEvent): void {
  if (event.shiftKey && lastAnchorPath.value) {
    const list = filteredItems.value
    const a = list.findIndex((n) => n.path === lastAnchorPath.value)
    const b = list.findIndex((n) => n.path === item.path)
    if (a >= 0 && b >= 0) {
      const [start, end] = a < b ? [a, b] : [b, a]
      selection.value = list.slice(start, end + 1).map((n) => n.path)
      return
    }
  }
  if (event.metaKey || event.ctrlKey) {
    toggleCheck(item.path)
    return
  }
  openShareNode(item)
}

const isFolderExplorer = computed(
  () => Boolean(meta.value && !meta.value.requiresAuth && meta.value.kind === 'folder'),
)

function relativeSubPath(absPath: string): string {
  const prefix = folderRootPrefix.value
  if (prefix === '/') return absPath || '/'
  const rel = absPath.slice(prefix.length)
  return rel.startsWith('/') ? rel : `/${rel}`
}

function enterFolder(item: ShareNodeItem): void {
  if (item.nodeType !== 1) return
  subPath.value = relativeSubPath(item.path)
}

watch(subPath, () => {
  dirQuery.value = ''
  clearSelection()
})

watch(dirQuery, () => {
  const visible = new Set(filteredItems.value.map((n) => n.path))
  const next = selection.value.filter((p) => visible.has(p))
  if (next.length !== selection.value.length) {
    selection.value = next
    if (lastAnchorPath.value && !visible.has(lastAnchorPath.value)) {
      lastAnchorPath.value = null
    }
  }
})

watch(
  () => meta.value?.name,
  (name) => {
    applyDocumentTitle(name || '文件分享')
  },
  { immediate: true },
)

async function copyShareLink(): Promise<void> {
  await copyWithToast(window.location.href, '分享链接已复制', toasts, '复制链接失败')
}

async function openShare(fromPasswordSubmit = false, preservePath = false): Promise<void> {
  const id = shareId.value
  if (!id) {
    loading.value = false
    refreshing.value = false
    fatalError.value = '无效的分享链接'
    return
  }
  if (fromPasswordSubmit) {
    if (!passwordInput.value.trim()) {
      toasts.error('请输入访问密码')
      return
    }
    unlocking.value = true
  } else if (preservePath) {
    refreshing.value = true
  } else {
    loading.value = true
  }
  const ticket = gate.next()
  try {
    const pwd = fromPasswordSubmit ? passwordInput.value : verifiedPassword.value
    const body = pwd ? { password: pwd } : {}
    const res = await api.post<ShareOpenResult>(
      `/api/s/${encodeURIComponent(id)}/resolve`,
      body,
      session.state.authenticated,
    )
    if (!gate.isLatest(ticket)) return
    fatalError.value = ''
    meta.value = res.meta
    nodes.value = res.nodes ?? []
    if (preservePath) {
      if (subPath.value !== '/') {
        const targetAbs = currentAbsDir.value
        const exists = nodes.value.some((n) => n.nodeType === 1 && n.path === targetAbs)
        if (!exists) {
          subPath.value = '/'
        }
      }
      const visible = new Set(filteredItems.value.map((n) => n.path))
      selection.value = selection.value.filter((p) => visible.has(p))
      if (lastAnchorPath.value && !visible.has(lastAnchorPath.value)) {
        lastAnchorPath.value = null
      }
    } else {
      subPath.value = '/'
      dirQuery.value = ''
      clearSelection()
      closeFilePreview()
    }
    if (fromPasswordSubmit) {
      if (res.meta.requiresAuth) {
        toasts.error('访问密码错误')
      } else {
        verifiedPassword.value = passwordInput.value
      }
    }
  } catch (err) {
    if (!gate.isLatest(ticket)) return
    logError('share-open', err)
    meta.value = null
    nodes.value = []
    if (err instanceof ApiError && err.status === 404) {
      fatalError.value = '分享不存在、已被停用或已过期'
    } else {
      fatalError.value = describeError(err)
    }
  } finally {
    if (gate.isLatest(ticket)) {
      loading.value = false
      refreshing.value = false
      unlocking.value = false
    }
  }
}

function refreshShare(): void {
  if (!refreshing.value) {
    void openShare(false, true)
  }
}

function openFilePreview(target: { path: string; name: string; size: number }): void {
  if (!canPreview.value || deliveryLimitReached.value) {
    if (deliveryLimitReached.value) toasts.error('分享下载次数已达上限')
    else toasts.error('当前未开放访客预览')
    return
  }
  previewTarget.value = target
  previewOpen.value = true
}

function closeFilePreview(): void {
  previewOpen.value = false
  previewTarget.value = null
}

async function loadSharePreviewPlan(opts?: { forceProxyDecrypt?: boolean }): Promise<DeliveryPlan> {
  const current = meta.value
  const target = previewTarget.value
  if (!current || !target) {
    throw new Error('分享信息已失效')
  }
  if (deliveryLimitReached.value) {
    throw new Error('分享下载次数已达上限')
  }
  const payload: Record<string, unknown> = {
    ...(await buildDeliveryParams({
      requireStream: isStreamPreviewKind(detectPreviewKind(target.name)),
      forceProxyDecrypt: opts?.forceProxyDecrypt,
    })),
  }
  if (verifiedPassword.value) {
    payload.password = verifiedPassword.value
  }
  if (current.kind === 'folder') {
    payload.targetPath = target.path
  }
  return api.post<DeliveryPlan>(
    `/api/s/${encodeURIComponent(shareId.value)}/preview`,
    payload,
    session.state.authenticated,
  )
}

function downloadPreviewTarget(): void {
  const target = previewTarget.value
  if (!target) return
  void deliver(target.path, target.name, target.size)
}

async function deliver(targetPath: string, fileName: string, plainSize?: number): Promise<boolean> {
  const current = meta.value
  if (!current || deliveringKey.value) return false
  if (deliveryLimitReached.value) {
    toasts.error('分享下载次数已达上限')
    return false
  }
  if (!canDownload.value) {
    toasts.error('当前未开放访客下载')
    return false
  }
  deliveringKey.value = `download:${targetPath}`
  try {
    const started = await downloadDelivery({
      fileName: fileName || 'download',
      plainSize,
      clearSessionOn401: session.state.authenticated,
      requestPlan: async (params) => {
        const payload: Record<string, unknown> = { ...params }
        if (verifiedPassword.value) {
          payload.password = verifiedPassword.value
        }
        if (current.kind === 'folder') {
          payload.targetPath = targetPath
        }
        const plan = await api.post<DeliveryPlan>(
          `/api/s/${encodeURIComponent(shareId.value)}/download`,
          payload,
          session.state.authenticated,
        )
        if (meta.value?.id === current.id) meta.value.downloads += 1
        return plan
      },
    })
    return started
  } catch (err) {
    logError('share-delivery', err)
    toasts.error(describeError(err))
    return false
  } finally {
    deliveringKey.value = ''
  }
}

async function downloadSelected(): Promise<void> {
  if (batchDownloading.value || deliveringKey.value) return
  if (!canDownload.value) {
    toasts.error('当前未开放访客下载')
    return
  }
  const files = downloadableSelectedFiles.value
  if (files.length === 0) return
  const activeId = shareId.value
  batchDownloading.value = true
  let started = 0
  try {
    for (const file of files) {
      if (shareId.value !== activeId || meta.value?.id !== activeId) break
      if (deliveryLimitReached.value) {
        toasts.error('分享下载次数已达上限')
        break
      }
      const ok = await deliver(file.path, file.name, file.size)
      if (!ok) break
      started += 1
    }
    if (started > 1 && shareId.value === activeId) {
      toasts.success(`已发起 ${started} 个文件下载`)
    }
  } finally {
    batchDownloading.value = false
  }
}

function goLogin(): void {
  void router.push({ path: '/login', query: { next: route.fullPath } })
}

watch(
  [shareId, () => session.state.authenticated],
  ([nextId], [prevId]) => {
    if (nextId !== prevId) {
      verifiedPassword.value = ''
      passwordInput.value = ''
      fatalError.value = ''
      meta.value = null
      nodes.value = []
      subPath.value = '/'
      dirQuery.value = ''
      clearSelection()
      closeFilePreview()
    }
    void openShare(false)
  },
  { immediate: true },
)

function onGlobalPointerDown(event: PointerEvent): void {
  const target = event.target as HTMLElement | null
  if (sortMenuOpen.value && sortMenuRef.value && target && !sortMenuRef.value.contains(target)) {
    sortMenuOpen.value = false
  }
}

function onGlobalKeyDown(event: KeyboardEvent): void {
  if (event.key === 'Escape' && sortMenuOpen.value) {
    sortMenuOpen.value = false
  }
}

onMounted(() => {
  window.addEventListener('pointerdown', onGlobalPointerDown)
  window.addEventListener('keydown', onGlobalKeyDown)
})

onBeforeUnmount(() => {
  gate.next()
  window.removeEventListener('pointerdown', onGlobalPointerDown)
  window.removeEventListener('keydown', onGlobalKeyDown)
})
</script>

<template>
  <div class="sp-shell" :class="{ 'sp-shell--folder': isFolderExplorer }">
    <!-- 独立公开分享页顶部栏 -->
    <header class="sp-nav">
      <div class="sp-nav__inner">
        <RouterLink to="/" class="sp-brand" :title="siteName">
          <img class="sp-brand__logo" :src="logoUrl" alt="" width="24" height="24" />
          <span class="sp-brand__name truncate">{{ siteName }}</span>
        </RouterLink>

        <div class="sp-nav__actions">
          <button
            type="button"
            class="sp-iconbtn"
            :title="themeTitle"
            :aria-label="themeTitle"
            @click="theme.toggleTheme()"
          >
            <AppIcon :name="themeIcon" :size="16" />
          </button>

          <AppButton variant="ghost" size="sm" @click="router.push('/pickup')">
            使用取件码
          </AppButton>

          <AppButton
            v-if="isAuthed"
            variant="ghost"
            size="sm"
            @click="router.push('/files')"
          >
            返回
          </AppButton>
          <AppButton v-else variant="ghost" size="sm" @click="goLogin()">
            登录
          </AppButton>
        </div>
      </div>
    </header>

    <!-- 主内容舞台 -->
    <main class="sp-main" :class="{ 'sp-main--top': isFolderExplorer }">
      <!-- 1. 加载中 -->
      <section v-if="loading" class="sp-card sp-card--compact">
        <div class="sp-state">
          <span class="spinner" aria-hidden="true" />
          <span class="muted">正在加载分享…</span>
        </div>
      </section>

      <!-- 2. 错误 / 失效状态 -->
      <section v-else-if="fatalError" class="sp-card sp-card--compact">
        <div class="sp-card__body">
          <AppEmpty icon="share" title="无法访问此分享" :description="fatalError">
            <AppButton size="sm" @click="router.push('/pickup')">使用取件码</AppButton>
            <AppButton v-if="isAuthed" size="sm" variant="primary" @click="router.push('/files')">
              返回网盘
            </AppButton>
            <AppButton v-else size="sm" variant="primary" @click="goLogin()">
              登录账号
            </AppButton>
          </AppEmpty>
        </div>
      </section>

      <!-- 3. 鉴权 / 解锁门禁 -->
      <section v-else-if="meta && meta.requiresAuth" class="sp-card sp-card--gate">
        <div class="sp-card__body sp-gate">
          <div class="sp-gate__hero">
            <div class="sp-tile sp-tile--md">
              <FileKindIcon
                :name="meta.name"
                :is-folder="meta.kind === 'folder'"
                :size="32"
              />
            </div>
            <h1 class="sp-gate__title">{{ meta.name }}</h1>
            <div class="sp-gate__sharer">
              <span>来自 {{ meta.sharerName }}</span>
              <span class="badge">{{ meta.kind === 'folder' ? '文件夹' : '文件' }}</span>
            </div>
          </div>

          <form
            v-if="meta.accessMode === 'password'"
            class="sp-gate__form"
            @submit.prevent="openShare(true)"
          >
            <div class="input-reveal">
              <input
                v-model="passwordInput"
                class="input mono sp-input"
                :type="showPassword ? 'text' : 'password'"
                placeholder="输入访问密码"
                autocomplete="off"
                autofocus
              />
              <button
                type="button"
                class="input-reveal__btn"
                :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                :aria-pressed="showPassword"
                :title="showPassword ? '隐藏密码' : '显示密码'"
                @click="showPassword = !showPassword"
              >
                <AppIcon :name="showPassword ? 'ri-eye-off-line' : 'eye'" :size="17" />
              </button>
            </div>
            <AppButton type="submit" variant="primary" block :loading="unlocking">
              解锁分享
            </AppButton>
          </form>

          <div v-else-if="meta.accessMode === 'login'" class="sp-gate__notice">
            <p class="muted">此分享仅限登录账号查看。</p>
            <AppButton variant="primary" block @click="goLogin()">登录账号</AppButton>
          </div>

          <div v-else-if="meta.accessMode === 'restricted'" class="sp-gate__notice">
            <template v-if="!isAuthed">
              <p class="muted">此分享仅限指定用户查看，请登录有权限的账号。</p>
              <AppButton variant="primary" block @click="goLogin()">登录账号</AppButton>
            </template>
            <template v-else>
              <AppEmpty
                icon="lock"
                title="无权访问此分享"
                description="当前账号未被授权访问。"
              >
                <AppButton size="sm" @click="router.push('/files')">返回网盘</AppButton>
              </AppEmpty>
            </template>
          </div>
        </div>
      </section>

      <!-- 4. 单文件分享页 -->
      <section v-else-if="meta && meta.kind === 'file'" class="sp-card sp-card--file">
        <div class="sp-card__body sp-file">
          <div class="sp-file__hero">
            <div class="sp-file__icon">
              <FileKindIcon
                :name="primaryFileNode?.name || meta.name"
                :is-folder="false"
                :size="24"
              />
            </div>

            <div class="sp-file__heading">
              <h1 class="sp-file__title">{{ primaryFileNode?.name || meta.name }}</h1>
            </div>
          </div>

          <div class="sp-file__facts">
            <div class="sp-fact">
              <span class="sp-fact__label">分享者</span>
              <span class="sp-fact__value">{{ meta.sharerName || '—' }}</span>
            </div>
            <div class="sp-fact">
              <span class="sp-fact__label">文件大小</span>
              <span class="sp-fact__value mono">
                {{ primaryFileNode ? formatBytes(primaryFileNode.size) : '—' }}
              </span>
            </div>
            <div class="sp-fact">
              <span class="sp-fact__label">有效期</span>
              <span class="sp-fact__value">{{ expiresLabel }}</span>
            </div>
            <div class="sp-fact">
              <span class="sp-fact__label">剩余下载</span>
              <span class="sp-fact__value">{{ remainingDeliveries }}</span>
            </div>
          </div>

          <p v-if="deliveryLimitReached" class="notice notice--warn">
            分享下载次数已用完，无法继续预览或下载。
          </p>
          <p v-else-if="!canDownload && !canPreview" class="notice notice--warn">
            未开放访客预览与下载，请登录后查看。
          </p>
          <p v-else-if="!canDownload" class="notice notice--warn">
            未开放访客下载，可在线预览或登录后下载。
          </p>

          <div v-if="primaryFileNode" class="sp-file__actions">
            <AppButton
              v-if="canDownload"
              variant="primary"
              icon="download"
              class="sp-file__primary"
              :loading="deliveringKey === `download:${primaryFileNode.path}`"
              :disabled="deliveryLimitReached"
              @click="deliver(primaryFileNode.path, primaryFileNode.name, primaryFileNode.size)"
            >
              下载文件
            </AppButton>
            <AppButton
              v-if="canPreview"
              :variant="canDownload ? 'default' : 'primary'"
              :class="{ 'sp-file__primary': !canDownload }"
              icon="eye"
              :disabled="deliveryLimitReached"
              @click="openFilePreview({ path: primaryFileNode.path, name: primaryFileNode.name, size: primaryFileNode.size })"
            >
              预览文件
            </AppButton>
            <AppButton
              icon="copy"
              :class="{ 'sp-file__primary': !canDownload && !canPreview }"
              @click="copyShareLink"
            >
              复制链接
            </AppButton>
          </div>

          <div v-if="renderedMarkdown" class="sp-md md-body" v-html="renderedMarkdown" />
        </div>
      </section>

      <!-- 5. 文件夹分享浏览器 -->
      <section v-else-if="meta && meta.kind === 'folder'" class="sp-folder-page">
        <div class="sp-folder__top">
          <div class="sp-folder__head">
            <div class="sp-folder__id">
              <div class="sp-folder__icon">
                <FileKindIcon :name="meta.name" :is-folder="true" :size="22" />
              </div>
              <div class="sp-folder__titles">
                <h1 class="sp-folder__title">{{ meta.name }}</h1>
                <div class="sp-folder__meta">
                  <span class="sp-meta-item">
                    <AppIcon name="user" :size="12" />
                    <span>{{ meta.sharerName }}</span>
                  </span>
                  <span class="sp-meta-dot" aria-hidden="true">·</span>
                  <span class="sp-meta-item">有效期 {{ expiresLabel }}</span>
                  <span class="sp-meta-dot" aria-hidden="true">·</span>
                  <span class="sp-meta-item">剩余下载 {{ remainingDeliveries }}</span>
                </div>
              </div>
            </div>

            <div class="sp-folder__actions">
              <div class="sp-search">
                <AppIcon name="search" :size="14" class="sp-search__icon" />
                <input
                  v-model="dirQuery"
                  type="text"
                  class="sp-search__input"
                  placeholder="搜索当前目录…"
                  aria-label="搜索当前目录"
                />
                <button
                  v-if="dirQuery"
                  type="button"
                  class="sp-search__clear"
                  aria-label="清空搜索"
                  @click="dirQuery = ''"
                >
                  <AppIcon name="close" :size="13" />
                </button>
              </div>

              <AppButton size="sm" icon="copy" @click="copyShareLink">
                复制链接
              </AppButton>
            </div>
          </div>

          <p v-if="deliveryLimitReached" class="notice notice--warn">
            分享下载次数已用完，无法继续预览或下载。
          </p>
          <p v-else-if="!canDownload && !canPreview" class="notice notice--warn">
            未开放访客预览与下载，请登录后查看。
          </p>
          <p v-else-if="!canDownload" class="notice notice--warn">
            未开放访客下载，可在线预览或登录后下载。
          </p>

          <div v-if="renderedMarkdown" class="sp-md md-body" v-html="renderedMarkdown" />
        </div>

        <div class="sp-explorer">
            <div v-if="selection.length === 0" class="sp-explorer__bar">
              <div class="sp-explorer__nav">
                <template v-if="isSearching">
                  <span class="badge badge--accent">搜索「{{ dirQuery.trim() }}」</span>
                  <span class="sp-subbar__meta">{{ filteredItems.length }} 项结果</span>
                  <button type="button" class="sp-linkbtn" @click="dirQuery = ''">返回目录</button>
                </template>
                <AppBreadcrumb
                  v-else
                  :path="subPath"
                  :root-label="meta.name"
                  @navigate="subPath = $event"
                />
              </div>

              <div class="sp-explorer__controls">
                <div ref="sortMenuRef" class="popover-anchor">
                  <button
                    type="button"
                    class="sp-sortbtn"
                    :title="`排序：${sortLabel}`"
                    :aria-label="`排序：${sortLabel}`"
                    aria-haspopup="menu"
                    :aria-expanded="sortMenuOpen"
                    @click="sortMenuOpen = !sortMenuOpen"
                  >
                    <AppIcon name="ri-arrow-up-down-line" :size="14" />
                    <span class="sp-sortbtn__text">{{ sortLabel }}</span>
                    <AppIcon name="chevronDown" :size="13" />
                  </button>
                  <div v-if="sortMenuOpen" class="dmenu popover-panel" role="menu">
                    <button type="button" class="dmenu__item" role="menuitem" @click="selectSort('name')">
                      <span>按名称</span>
                      <span class="spacer" />
                      <AppIcon
                        v-if="sortKey === 'name'"
                        :name="sortAsc ? 'ri-arrow-up-line' : 'ri-arrow-down-line'"
                        :size="14"
                      />
                    </button>
                    <button type="button" class="dmenu__item" role="menuitem" @click="selectSort('size')">
                      <span>按大小</span>
                      <span class="spacer" />
                      <AppIcon
                        v-if="sortKey === 'size'"
                        :name="sortAsc ? 'ri-arrow-up-line' : 'ri-arrow-down-line'"
                        :size="14"
                      />
                    </button>
                    <button type="button" class="dmenu__item" role="menuitem" @click="selectSort('mtime')">
                      <span>按修改时间</span>
                      <span class="spacer" />
                      <AppIcon
                        v-if="sortKey === 'mtime'"
                        :name="sortAsc ? 'ri-arrow-up-line' : 'ri-arrow-down-line'"
                        :size="14"
                      />
                    </button>
                  </div>
                </div>

                <div class="view-switch" role="group" aria-label="视图切换">
                  <button
                    type="button"
                    class="view-switch__btn"
                    :class="{ 'view-switch__btn--active': viewMode === 'list' }"
                    title="列表视图"
                    aria-label="列表视图"
                    :aria-pressed="viewMode === 'list'"
                    @click="viewMode = 'list'"
                  >
                    <AppIcon name="ri-list-check-2" :size="15" />
                  </button>
                  <button
                    type="button"
                    class="view-switch__btn"
                    :class="{ 'view-switch__btn--active': viewMode === 'grid' }"
                    title="网格视图"
                    aria-label="网格视图"
                    :aria-pressed="viewMode === 'grid'"
                    @click="viewMode = 'grid'"
                  >
                    <AppIcon name="ri-layout-grid-line" :size="15" />
                  </button>
                </div>

                <button
                  type="button"
                  class="sp-iconbtn"
                  title="刷新目录"
                  aria-label="刷新目录"
                  @click="refreshShare"
                >
                  <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': refreshing }" />
                </button>
              </div>
            </div>

            <div v-else class="sp-explorer__bar sp-explorer__bar--bulk">
              <label v-if="viewMode === 'grid'" class="sp-checkwrap">
                <input
                  type="checkbox"
                  :checked="allVisibleSelected"
                  :indeterminate.prop="someVisibleSelected"
                  aria-label="全选"
                  @change="toggleAll"
                />
                <span class="sp-bulk__count">已选 {{ selection.length }} 项</span>
              </label>
              <span v-else class="sp-bulk__count">已选 {{ selection.length }} 项</span>

              <div class="sp-bulk__actions">
                <AppButton
                  v-if="canDownload && downloadableSelectedFiles.length > 0"
                  size="sm"
                  variant="primary"
                  icon="download"
                  :loading="batchDownloading"
                  :disabled="deliveryLimitReached"
                  @click="downloadSelected"
                >
                  下载文件（{{ downloadableSelectedFiles.length }}）
                </AppButton>
                <AppButton
                  size="sm"
                  variant="ghost"
                  :disabled="batchDownloading"
                  @click="clearSelection"
                >
                  取消选择
                </AppButton>
              </div>
            </div>

            <div v-if="visibleItems.length === 0" class="sp-explorer__empty">
              <AppEmpty icon="folder" title="此目录为空" />
            </div>

            <div v-else-if="filteredItems.length === 0" class="sp-explorer__empty">
              <AppEmpty icon="search" title="没有匹配的项目" />
            </div>

            <FileBrowserList
              v-else
              :items="filteredItems"
              :view-mode="viewMode"
              :sort-key="sortKey"
              :sort-asc="sortAsc"
              selectable
              :selected-paths="selectedSet"
              :all-selected="allVisibleSelected"
              :some-selected="someVisibleSelected"
              @sort="selectSort"
              @toggle-all="toggleAll"
              @toggle-check="toggleCheck"
              @item-click="onItemClick"
            >
              <template #row-actions="{ item }">
                <button
                  v-if="item.nodeType === 0 && canPreview"
                  type="button"
                  class="row-action"
                  title="预览文件"
                  aria-label="预览文件"
                  :disabled="deliveryLimitReached"
                  @click="openFilePreview({ path: item.path, name: item.name, size: item.size })"
                >
                  <AppIcon name="eye" :size="16" />
                </button>
                <button
                  v-if="item.nodeType === 0 && canDownload"
                  type="button"
                  class="row-action"
                  title="下载文件"
                  aria-label="下载文件"
                  :disabled="deliveryLimitReached || deliveringKey === `download:${item.path}`"
                  @click="deliver(item.path, item.name, item.size)"
                >
                  <AppIcon name="download" :size="16" />
                </button>
                <button
                  v-if="item.nodeType === 1"
                  type="button"
                  class="row-action"
                  title="进入目录"
                  aria-label="进入目录"
                  @click="enterFolder(item)"
                >
                  <AppIcon name="chevronRight" :size="16" />
                </button>
              </template>

              <template #file-actions="{ item }">
                <button
                  v-if="canPreview"
                  type="button"
                  class="row-action"
                  title="预览文件"
                  aria-label="预览文件"
                  :disabled="deliveryLimitReached"
                  @click="openFilePreview({ path: item.path, name: item.name, size: item.size })"
                >
                  <AppIcon name="eye" :size="15" />
                </button>
                <button
                  v-if="canDownload"
                  type="button"
                  class="row-action"
                  title="下载文件"
                  aria-label="下载文件"
                  :disabled="deliveryLimitReached || deliveringKey === `download:${item.path}`"
                  @click="deliver(item.path, item.name, item.size)"
                >
                  <AppIcon name="download" :size="15" />
                </button>
              </template>
            </FileBrowserList>

          <footer class="sp-explorer__foot">
            <span>共 {{ filteredItems.length }} 项</span>
          </footer>
        </div>
      </section>
    </main>

    <FilePreviewModal
      :open="previewOpen"
      :file-name="previewTarget?.name ?? ''"
      :file-size="previewTarget?.size ?? null"
      :load-plan="previewTarget ? loadSharePreviewPlan : null"
      :downloadable="canDownload && !deliveryLimitReached"
      @close="closeFilePreview"
      @download-file="downloadPreviewTarget"
    />
  </div>
</template>

<style scoped>
.sp-shell {
  min-height: 100vh;
  min-height: 100dvh;
  display: flex;
  flex-direction: column;
  background: var(--c-bg);
  color: var(--c-text);
}

.sp-shell--folder {
  background: var(--c-surface);
}

/* ---------------------------------------------------------------- 独立顶栏 */

.sp-nav {
  position: sticky;
  top: 0;
  z-index: 30;
  height: 56px;
  flex: none;
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}

.sp-nav__inner {
  max-width: 960px;
  height: 100%;
  margin: 0 auto;
  padding: 0 var(--sp-4);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

.sp-brand {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  text-decoration: none;
  color: var(--c-text);
}

.sp-brand__logo {
  flex: none;
  border-radius: 6px;
  display: block;
}

.sp-brand__name {
  font-size: var(--fs-md);
  font-weight: 650;
  letter-spacing: -0.01em;
}

.sp-nav__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  flex: none;
}

.sp-iconbtn {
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
  transition: background-color 0.12s ease, color 0.12s ease;
}

.sp-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

/* ---------------------------------------------------------------- 主舞台 */

.sp-main {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6) var(--sp-4);
}

.sp-main--top {
  justify-content: flex-start;
  align-items: stretch;
  padding: 0;
}

.sp-card {
  width: 100%;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--r-lg);
  box-shadow: var(--shadow-sm);
  overflow: hidden;
}

.sp-card--compact {
  max-width: 420px;
}

.sp-card--gate {
  max-width: 420px;
}

.sp-card--file {
  max-width: 520px;
}

.sp-card__body {
  padding: var(--sp-5);
}

.sp-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-10) var(--sp-6);
  font-size: var(--fs-sm);
}

/* ---------------------------------------------------------------- 图标底框 */

.sp-tile {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  background: var(--c-surface-2);
  border: 1px solid var(--c-border);
}

.sp-tile--md {
  width: 56px;
  height: 56px;
  border-radius: var(--r-lg);
}

/* ---------------------------------------------------------------- 鉴权门禁 */

.sp-gate {
  display: flex;
  flex-direction: column;
  gap: var(--sp-5);
}

.sp-gate__hero {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  gap: var(--sp-2);
}

.sp-gate__title {
  margin: var(--sp-1) 0 0;
  font-size: var(--fs-lg);
  font-weight: 650;
  color: var(--c-text);
  word-break: break-word;
}

.sp-gate__sharer {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-2);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.sp-gate__form {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.sp-gate__notice {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  text-align: center;
  font-size: var(--fs-sm);
}

.sp-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

/* ---------------------------------------------------------------- 单文件展示 */

.sp-file {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.sp-file__hero {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.sp-file__icon {
  width: 44px;
  height: 44px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.sp-file__heading {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.sp-file__title {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  color: var(--c-text);
  line-height: 1.4;
  word-break: break-word;
}

.sp-file__facts {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 1px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-border-line);
  overflow: hidden;
}

.sp-fact {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: 10px 12px;
  background: var(--c-surface-2);
}

.sp-fact__label {
  font-size: 11px;
  line-height: 1.2;
  color: var(--c-text-faint);
}

.sp-fact__value {
  font-size: var(--fs-xs);
  font-weight: 600;
  line-height: 1.35;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

.sp-file__actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
}

.sp-file__primary {
  flex: 1;
}

/* ---------------------------------------------------------------- Markdown 说明 */

.sp-md {
  padding: var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--r-lg);
  background: var(--c-surface-2);
  font-size: var(--fs-sm);
  line-height: 1.65;
  color: var(--c-text);
  word-break: break-word;
}

.sp-md :deep(h1),
.sp-md :deep(h2),
.sp-md :deep(h3),
.sp-md :deep(h4) {
  margin: var(--sp-3) 0 var(--sp-2);
  font-weight: 600;
  color: var(--c-text);
}

.sp-md :deep(h1:first-child),
.sp-md :deep(h2:first-child),
.sp-md :deep(h3:first-child),
.sp-md :deep(p:first-child) {
  margin-top: 0;
}

.sp-md :deep(p:last-child) {
  margin-bottom: 0;
}

.sp-md :deep(p) {
  margin: var(--sp-2) 0;
}

.sp-md :deep(ul),
.sp-md :deep(ol) {
  margin: var(--sp-2) 0;
  padding-left: var(--sp-5);
}

.sp-md :deep(blockquote) {
  margin: var(--sp-2) 0;
  padding: var(--sp-1) var(--sp-3);
  border-left: 3px solid var(--c-accent);
  color: var(--c-text-muted);
}

.sp-md :deep(code) {
  font-family: var(--font-mono);
  font-size: 0.9em;
  padding: 1px 5px;
  border-radius: var(--r-sm);
  background: var(--c-surface-sunken);
}

.sp-md :deep(pre) {
  margin: var(--sp-2) 0;
  padding: var(--sp-3);
  border-radius: var(--r-md);
  background: var(--c-surface-sunken);
  overflow-x: auto;
}

.sp-md :deep(pre code) {
  padding: 0;
  background: transparent;
}

.sp-md :deep(a) {
  color: var(--c-accent);
  text-decoration: underline;
}

/* ---------------------------------------------------------------- 文件夹浏览器 */

.sp-folder-page {
  width: 100%;
  max-width: 960px;
  margin: 0 auto;
  flex: 1;
  display: flex;
  flex-direction: column;
}

.sp-folder__top {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: var(--sp-4);
}

.sp-folder__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3) var(--sp-4);
  flex-wrap: wrap;
}

.sp-folder__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1 1 280px;
}

.sp-folder__id {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  min-width: 0;
  flex: 999 1 280px;
}

.sp-folder__icon {
  width: 40px;
  height: 40px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.sp-folder__titles {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.sp-folder__title {
  margin: 0;
  font-size: 18px;
  font-weight: 650;
  line-height: 1.3;
  letter-spacing: -0.01em;
  color: var(--c-text);
  word-break: break-word;
}

.sp-folder__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.sp-meta-item {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
}

.sp-meta-dot {
  color: var(--c-text-faint);
  user-select: none;
}

.sp-explorer {
  flex: 1;
  display: flex;
  flex-direction: column;
  border-top: 1px solid var(--c-border-line);
}

.sp-explorer :deep(.dhead) {
  top: 100px;
  z-index: 5;
  background: var(--c-surface);
}

.sp-explorer__bar {
  position: sticky;
  top: 56px;
  z-index: 15;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: nowrap;
  padding: 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface);
}

.sp-explorer__bar--bulk {
  background: var(--c-accent-weak);
}

.sp-checkwrap {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-3);
  cursor: pointer;
}

.sp-bulk__count {
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-accent);
  white-space: nowrap;
  flex: none;
}

.sp-bulk__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: nowrap;
  flex: none;
}

.sp-explorer__nav {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  flex: 1;
  overflow: hidden;
}

.sp-explorer__nav .badge {
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sp-explorer__controls {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.sp-subbar__meta {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-muted);
  white-space: nowrap;
  flex: none;
}

.sp-linkbtn {
  border: 0;
  background: transparent;
  padding: 2px 6px;
  border-radius: var(--r-sm);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
  white-space: nowrap;
  flex: none;
  cursor: pointer;
}

.sp-linkbtn:hover {
  background: var(--c-accent-weak);
}

.sp-sortbtn {
  height: var(--control-h-sm);
  padding: 0 var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
}

.sp-sortbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.popover-anchor {
  position: relative;
}

.popover-panel {
  position: absolute;
  top: calc(100% + 4px);
  right: 0;
  z-index: var(--z-popover);
}

.dmenu {
  min-width: 176px;
  padding: var(--sp-1);
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  box-shadow: var(--shadow-md);
}

.dmenu__item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  border: 0;
  background: transparent;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--r-sm);
  font-size: var(--fs-sm);
  text-align: left;
  color: var(--c-text);
  cursor: pointer;
}

.dmenu__item:hover {
  background: var(--c-hover);
}

.is-spinning {
  animation: sp-spin 0.8s linear infinite;
}

@keyframes sp-spin {
  to {
    transform: rotate(360deg);
  }
}

.view-switch {
  display: inline-flex;
  align-items: center;
  height: var(--control-h-sm);
  padding: 2px;
  border-radius: var(--r-sm);
  border: 1px solid var(--c-border);
  background: var(--c-surface);
}

.view-switch__btn {
  width: 26px;
  height: 100%;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.view-switch__btn:hover {
  color: var(--c-text);
}

.view-switch__btn--active {
  background: var(--c-surface-2);
  color: var(--c-accent);
  box-shadow: var(--shadow-sm);
}

.sp-search {
  position: relative;
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  height: var(--control-h-sm);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.sp-search:hover:not(:focus-within) {
  border-color: var(--c-border-strong);
}

.sp-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.sp-search__icon {
  position: absolute;
  left: 9px;
  color: var(--c-text-faint);
  pointer-events: none;
}

.sp-search__input {
  width: 100%;
  height: 100%;
  border: 0;
  background: transparent;
  padding: 0 26px 0 28px;
  font-size: var(--fs-xs);
  color: var(--c-text);
  outline: none;
}

.sp-search__clear {
  position: absolute;
  right: 4px;
  width: 20px;
  height: 20px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.sp-search__clear:hover {
  color: var(--c-text);
  background: var(--c-hover);
}

.sp-explorer__empty {
  padding: var(--sp-8) var(--sp-4);
}

.sp-explorer__foot {
  padding: 10px var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: transparent;
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 响应式 */

@media (max-width: 680px) {
  .sp-sortbtn__text {
    display: none;
  }
}
</style>
