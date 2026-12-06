<template>
  <AppShell page-title="我的网盘">
    <div class="drive-toolbar">
      <div class="breadcrumbs">
        <button class="breadcrumb-btn" :class="{ current: curPath === '/' }" type="button" @click="goDir('/')">
          <i class="ri-home-4-line"></i> 全部文件
        </button>
        <template v-for="seg in segments" :key="seg.path">
          <span class="faint">/</span>
          <button
            class="breadcrumb-btn"
            :class="{ current: seg.path === curPath }"
            type="button"
            @click="goDir(seg.path)"
          >
            {{ seg.name }}
          </button>
        </template>
      </div>

      <div class="row--wrap">
        <input
          v-model="searchQuery"
          class="input input--sm"
          style="width: 200px"
          placeholder="搜索全部文件..."
          @keydown.enter="runSearch"
        />
        <select v-model="sortKey" class="select select--sm" style="width: 112px">
          <option value="name">按名称</option>
          <option value="size">按大小</option>
          <option value="mtime">按修改时间</option>
        </select>
        <div class="row" style="gap: 2px">
          <button class="btn btn--sm" :class="{ 'btn--primary': viewMode === 'list' }" type="button" @click="viewMode = 'list'">
            <i class="ri-list-check"></i>
          </button>
          <button class="btn btn--sm" :class="{ 'btn--primary': viewMode === 'grid' }" type="button" @click="viewMode = 'grid'">
            <i class="ri-grid-fill"></i>
          </button>
        </div>
        <button v-if="hasPerm(Perm.ManageOwnNodes)" class="btn btn--sm" type="button" @click="createFolderPrompt">
          <i class="ri-folder-add-line"></i> 新建文件夹
        </button>
        <button v-if="hasPerm(Perm.Upload)" class="btn btn--sm btn--primary" type="button" @click="fileInput?.click()">
          <i class="ri-upload-cloud-2-line"></i> 上传文件
        </button>
        <input ref="fileInput" type="file" multiple hidden @change="onFilePicked" />
      </div>
    </div>

    <div v-if="selectedPaths.size > 0" class="batch-bar">
      <span style="font-size: var(--fs-sm); font-weight: 600">已选中 {{ selectedPaths.size }} 项</span>
      <div class="row">
        <button class="btn btn--sm" type="button" @click="openBatchMove">移动</button>
        <button class="btn btn--sm btn--danger" type="button" @click="batchDelete">移入回收站</button>
        <button class="btn btn--sm btn--ghost" type="button" @click="selectedPaths.clear()">取消</button>
      </div>
    </div>

    <div class="drive-split">
      <div
        class="drive-content card"
        :class="{ 'drag-over': dragOver }"
        @dragover.prevent="dragOver = true"
        @dragleave.prevent="dragOver = false"
        @drop.prevent="onDropFiles"
      >
        <div v-if="searchActive" class="row--between" style="padding: 10px 14px; border-bottom: 1px solid var(--c-border-line); background: var(--c-surface-2)">
          <span style="font-size: var(--fs-sm)">搜索结果：<strong>{{ searchQuery }}</strong>（{{ sortedNodes.length }} 项）</span>
          <button class="btn btn--sm btn--ghost" type="button" @click="clearSearch">返回目录</button>
        </div>

        <div v-if="loading" class="muted" style="padding: 48px; text-align: center">加载中...</div>
        <div v-else-if="sortedNodes.length === 0" class="muted" style="padding: 56px 20px; text-align: center">
          <i class="ri-folder-open-line" style="font-size: 36px; display: block; margin-bottom: 8px"></i>
          <div>暂无内容，可将文件拖拽到此处上传</div>
        </div>

        <table v-else-if="viewMode === 'list'" class="file-table">
          <thead>
            <tr>
              <th style="width: 36px">
                <input type="checkbox" :checked="allSelected" @change="toggleSelectAll" />
              </th>
              <th>名称</th>
              <th style="width: 110px">大小</th>
              <th style="width: 140px">修改时间</th>
              <th style="width: 150px; text-align: right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="n in sortedNodes"
              :key="n.path"
              class="file-row"
              :class="{ selected: selectedPaths.has(n.path) }"
              @dblclick="onDoubleClick(n)"
              @contextmenu.prevent="openContext($event, n)"
            >
              <td>
                <input type="checkbox" :checked="selectedPaths.has(n.path)" @change="toggleSelect(n.path)" />
              </td>
              <td>
                <div class="row" style="cursor: pointer" @click="onRowClick(n)">
                  <i :class="fileIconClass(n.name, n.nodeType === 1).icon" :style="{ color: fileIconClass(n.name, n.nodeType === 1).color, fontSize: '19px' }"></i>
                  <span style="font-weight: 500">{{ n.name }}</span>
                </div>
              </td>
              <td class="muted">{{ n.nodeType === 1 ? '-' : formatBytes(n.size) }}</td>
              <td class="muted" style="font-size: var(--fs-xs)">{{ formatTime(n.mtime) }}</td>
              <td>
                <div class="file-row__actions">
                  <button v-if="n.nodeType === 0" class="btn btn--ghost btn--icon" title="预览" type="button" @click="previewNode(n)">
                    <i class="ri-eye-line"></i>
                  </button>
                  <button v-if="n.nodeType === 0" class="btn btn--ghost btn--icon" title="下载" type="button" @click="downloadNode(n)">
                    <i class="ri-download-2-line"></i>
                  </button>
                  <button class="btn btn--ghost btn--icon" title="更多" type="button" @click.stop="openContext($event, n)">
                    <i class="ri-more-2-fill"></i>
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>

        <div v-else class="file-grid" style="padding: var(--sp-3)">
          <div
            v-for="n in sortedNodes"
            :key="n.path"
            class="file-card"
            :class="{ selected: selectedPaths.has(n.path) }"
            @click="onRowClick(n)"
            @dblclick="onDoubleClick(n)"
            @contextmenu.prevent="openContext($event, n)"
          >
            <div class="row--between">
              <i
                class="file-card__icon"
                :class="fileIconClass(n.name, n.nodeType === 1).icon"
                :style="{ color: fileIconClass(n.name, n.nodeType === 1).color }"
              ></i>
              <button class="btn btn--ghost btn--icon" type="button" @click.stop="openContext($event, n)">
                <i class="ri-more-2-fill"></i>
              </button>
            </div>
            <div class="truncate" style="font-weight: 500; font-size: var(--fs-sm)">{{ n.name }}</div>
            <div class="muted" style="font-size: 11px">
              {{ n.nodeType === 1 ? '文件夹' : formatBytes(n.size) }} · {{ formatTime(n.mtime) }}
            </div>
          </div>
        </div>
      </div>

      <aside v-if="detailNode" class="detail-drawer card stack">
        <div class="row--between">
          <strong>节点详情</strong>
          <button class="btn btn--ghost btn--icon" type="button" @click="detailNode = null"><i class="ri-close-line"></i></button>
        </div>
        <div class="stack--sm" style="font-size: var(--fs-sm)">
          <div><span class="muted">名称：</span>{{ detailNode.name }}</div>
          <div><span class="muted">路径：</span><code class="mono">{{ detailNode.path }}</code></div>
          <div><span class="muted">大小：</span>{{ detailNode.nodeType === 1 ? '-' : formatBytes(detailNode.size) }}</div>
          <div v-if="detailFile"><span class="muted">所在存储池：</span><code class="mono">{{ detailFile.storageId }}</code></div>
          <div v-if="detailFile"><span class="muted">密文占用：</span>{{ formatBytes(detailFile.sizeWire) }}</div>
          <div v-if="detailFile">
            <div class="muted">SHA-256：</div>
            <code class="mono" style="font-size: 11px; word-break: break-all">{{ detailFile.checksum }}</code>
          </div>
        </div>
        <div v-if="detailNode.nodeType === 0" class="stack--sm">
          <button class="btn btn--primary" type="button" @click="previewNode(detailNode)">在线预览</button>
          <button class="btn" type="button" @click="downloadNode(detailNode)">下载原文</button>
          <button v-if="hasPerm(Perm.Share)" class="btn" type="button" @click="openShareModal(detailNode)">创建分享 / 取件码</button>
          <button v-if="hasPerm(Perm.DirectLink)" class="btn" type="button" @click="createDirectLink(detailNode)">生成直链</button>
        </div>
      </aside>
    </div>

    <ContextMenu :open="ctx.open" :x="ctx.x" :y="ctx.y" :items="ctxItems" @select="onCtxSelect" @close="ctx.open = false" />

    <PreviewModal
      :open="preview.open"
      :plan="preview.plan"
      :loading="preview.loading"
      :error-msg="preview.error"
      allow-fallback
      @close="preview.open = false"
      @fallback-proxy-decrypt="retryPreviewProxyDecrypt"
      @download="preview.node && downloadNode(preview.node)"
    />

    <FolderPickerModal :open="moveModalOpen" title="选择移动目标目录" @close="moveModalOpen = false" @confirm="confirmMove" />

    <Modal :open="shareModal.open" title="创建分享" @close="shareModal.open = false">
      <form class="stack" @submit.prevent="submitShare">
        <div class="field">
          <label class="field__label">访问权限</label>
          <select v-model="shareModal.accessMode" class="select">
            <option value="public">公开免密</option>
            <option value="password">密码保护</option>
            <option value="login">仅限已登录用户</option>
            <option value="restricted">仅限自己与管理员</option>
          </select>
        </div>
        <div v-if="shareModal.accessMode === 'password'" class="field">
          <label class="field__label">访问密码（至少 4 位）</label>
          <input v-model="shareModal.password" class="input" required minlength="4" />
        </div>
        <div class="grid-2">
          <div class="field">
            <label class="field__label">有效期（小时，0 为永久）</label>
            <input v-model.number="shareModal.expiresHours" class="input" type="number" min="0" />
          </div>
          <div class="field">
            <label class="field__label">最大下载次数（0 不限）</label>
            <input v-model.number="shareModal.maxDownloads" class="input" type="number" min="0" />
          </div>
        </div>
        <div class="field">
          <label class="field__label">分享附言</label>
          <textarea v-model="shareModal.markdownBody" class="textarea" placeholder="可选 Markdown 说明" />
        </div>
        <label class="check">
          <input v-model="shareModal.withPickup" type="checkbox" />
          <span>同时生成 6 位数字取件码</span>
        </label>
        <div class="row" style="justify-content: flex-end">
          <button class="btn" type="button" @click="shareModal.open = false">取消</button>
          <button class="btn btn--primary" type="submit">确认创建</button>
        </div>
      </form>
    </Modal>
  </AppShell>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { Perm, type DeliveryPlan, type DirectLink, type PickupCode, type Share, type UserNode } from '../api/types'
import AppShell from '../components/AppShell.vue'
import ContextMenu, { type ContextMenuItem } from '../components/ContextMenu.vue'
import FolderPickerModal from '../components/FolderPickerModal.vue'
import Modal from '../components/Modal.vue'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan, uploadFilesToDir } from '../delivery/transfer'
import { hasPerm, refreshSession } from '../stores/session'
import { toast } from '../stores/toast'
import { copyText, fileIconClass, formatBytes, formatTime } from '../utils/format'

const route = useRoute()
const router = useRouter()
const fileInput = ref<HTMLInputElement | null>(null)
const curPath = ref((route.query.path as string) || '/')
const nodes = ref<UserNode[]>([])
const loading = ref(false)
const searchQuery = ref('')
const searchActive = ref(false)
const viewMode = ref<'list' | 'grid'>('list')
const sortKey = ref<'name' | 'size' | 'mtime'>('name')
const dragOver = ref(false)
const selectedPaths = reactive(new Set<string>())
const moveModalOpen = ref(false)
const moveTargets = ref<string[]>([])

const detailNode = ref<UserNode | null>(null)
const detailFile = ref<{ checksum: string; storageId: string; sizeWire: number } | null>(null)

const ctx = reactive<{ open: boolean; x: number; y: number; node: UserNode | null }>({
  open: false,
  x: 0,
  y: 0,
  node: null,
})

const preview = reactive<{ open: boolean; node: UserNode | null; plan: DeliveryPlan | null; loading: boolean; error: string }>({
  open: false,
  node: null,
  plan: null,
  loading: false,
  error: '',
})

const shareModal = reactive({
  open: false,
  targetPath: '',
  accessMode: 'public',
  password: '',
  expiresHours: 168,
  maxDownloads: 0,
  markdownBody: '',
  withPickup: true,
})

const segments = computed(() => {
  if (curPath.value === '/') return []
  const parts = curPath.value.slice(1).split('/')
  return parts.map((name, idx) => ({ name, path: '/' + parts.slice(0, idx + 1).join('/') }))
})

const sortedNodes = computed(() => {
  const list = [...nodes.value]
  list.sort((a, b) => {
    if (a.nodeType !== b.nodeType) return b.nodeType - a.nodeType
    if (sortKey.value === 'size') return b.size - a.size
    if (sortKey.value === 'mtime') return b.mtime - a.mtime
    return a.name.localeCompare(b.name, 'zh-CN')
  })
  return list
})

const allSelected = computed(() => sortedNodes.value.length > 0 && sortedNodes.value.every((n) => selectedPaths.has(n.path)))

const ctxItems = computed<ContextMenuItem[]>(() => {
  const n = ctx.node
  if (!n) return []
  const isFile = n.nodeType === 0
  return [
    { key: 'preview', label: '在线预览', icon: 'ri-eye-line', hidden: !isFile },
    { key: 'download', label: '下载原文', icon: 'ri-download-2-line', hidden: !isFile },
    { key: 'share', label: '创建分享 / 取件码', icon: 'ri-share-line', hidden: !hasPerm(Perm.Share) },
    { key: 'direct', label: '创建直链', icon: 'ri-links-line', hidden: !isFile || !hasPerm(Perm.DirectLink) },
    { key: 'rename', label: '重命名', icon: 'ri-edit-line', hidden: !hasPerm(Perm.ManageOwnNodes) },
    { key: 'move', label: '移动到...', icon: 'ri-folder-transfer-line', hidden: !hasPerm(Perm.ManageOwnNodes) },
    { key: 'detail', label: '查看详情', icon: 'ri-information-line' },
    { key: 'delete', label: '移入回收站', icon: 'ri-delete-bin-line', danger: true, hidden: !hasPerm(Perm.ManageOwnNodes) },
  ]
})

async function loadDir(p = curPath.value) {
  loading.value = true
  selectedPaths.clear()
  try {
    nodes.value = (await api.get<UserNode[]>(`/api/fs/list?path=${encodeURIComponent(p)}`)) || []
    searchActive.value = false
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '加载目录失败')
  } finally {
    loading.value = false
  }
}

function goDir(p: string) {
  curPath.value = p
  void router.replace({ query: p === '/' ? {} : { path: p } })
  void loadDir(p)
}

async function runSearch() {
  const q = searchQuery.value.trim()
  if (!q) return loadDir()
  loading.value = true
  try {
    nodes.value = (await api.get<UserNode[]>(`/api/fs/search?q=${encodeURIComponent(q)}`)) || []
    searchActive.value = true
  } finally {
    loading.value = false
  }
}

function clearSearch() {
  searchQuery.value = ''
  void loadDir(curPath.value)
}

function toggleSelect(path: string) {
  if (selectedPaths.has(path)) selectedPaths.delete(path)
  else selectedPaths.add(path)
}

function toggleSelectAll() {
  if (allSelected.value) selectedPaths.clear()
  else sortedNodes.value.forEach((n) => selectedPaths.add(n.path))
}

function onRowClick(n: UserNode) {
  if (n.nodeType === 1) {
    goDir(n.path)
  } else {
    void inspectNode(n)
  }
}

function onDoubleClick(n: UserNode) {
  if (n.nodeType === 1) goDir(n.path)
  else void previewNode(n)
}

async function inspectNode(n: UserNode) {
  detailNode.value = n
  detailFile.value = null
  try {
    const stat = await api.get<{ node: UserNode; file?: { checksum: string; storageId: string; sizeWire: number } }>(
      `/api/fs/stat?path=${encodeURIComponent(n.path)}`,
    )
    detailFile.value = stat.file || null
  } catch {
    // ignore
  }
}

async function previewNode(n: UserNode, forceProxyDecrypt = false) {
  preview.open = true
  preview.node = n
  preview.loading = true
  preview.error = ''
  preview.plan = null
  try {
    const clientJwk = forceProxyDecrypt ? undefined : await getClientJWK()
    preview.plan = await api.post<DeliveryPlan>('/api/fs/preview-plan', {
      path: n.path,
      preferMode: forceProxyDecrypt ? 'proxy_decrypt' : undefined,
      clientJwk,
    })
  } catch (e) {
    preview.error = e instanceof Error ? e.message : '预览加载失败'
  } finally {
    preview.loading = false
  }
}

function retryPreviewProxyDecrypt() {
  if (preview.node) void previewNode(preview.node, true)
}

async function downloadNode(n: UserNode) {
  try {
    const clientJwk = await getClientJWK()
    const plan = await api.post<DeliveryPlan>('/api/fs/download-plan', { path: n.path, clientJwk })
    await downloadByPlan(plan)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '下载失败')
  }
}

async function createFolderPrompt() {
  const name = window.prompt('请输入文件夹名称')
  if (!name?.trim()) return
  const target = curPath.value === '/' ? `/${name.trim()}` : `${curPath.value}/${name.trim()}`
  try {
    await api.post('/api/fs/mkdir', { path: target })
    await loadDir()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建失败')
  }
}

function onFilePicked(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (files.length === 0) return
  void uploadFilesToDir(files, curPath.value, 'rename', () => {
    void loadDir()
    void refreshSession()
  })
}

function onDropFiles(e: DragEvent) {
  dragOver.value = false
  const files = Array.from(e.dataTransfer?.files || [])
  if (files.length === 0) return
  void uploadFilesToDir(files, curPath.value, 'rename', () => {
    void loadDir()
    void refreshSession()
  })
}

function openContext(e: MouseEvent, n: UserNode) {
  ctx.node = n
  ctx.x = e.clientX
  ctx.y = e.clientY
  ctx.open = true
}

async function onCtxSelect(key: string) {
  const n = ctx.node
  ctx.open = false
  if (!n) return
  switch (key) {
    case 'preview':
      await previewNode(n)
      break
    case 'download':
      await downloadNode(n)
      break
    case 'share':
      openShareModal(n)
      break
    case 'direct':
      await createDirectLink(n)
      break
    case 'detail':
      await inspectNode(n)
      break
    case 'rename': {
      const next = window.prompt('输入新名称', n.name)
      if (!next?.trim() || next.trim() === n.name) return
      const dst = n.parentPath === '/' ? `/${next.trim()}` : `${n.parentPath}/${next.trim()}`
      await api.post('/api/fs/move', { src: n.path, dst })
      await loadDir()
      break
    }
    case 'move':
      moveTargets.value = [n.path]
      moveModalOpen.value = true
      break
    case 'delete':
      await api.del(`/api/fs/node?path=${encodeURIComponent(n.path)}`)
      toast.success('已移入回收站')
      if (detailNode.value?.path === n.path) detailNode.value = null
      await loadDir()
      void refreshSession()
      break
  }
}

function openBatchMove() {
  moveTargets.value = Array.from(selectedPaths)
  moveModalOpen.value = true
}

async function confirmMove(destDir: string) {
  moveModalOpen.value = false
  try {
    for (const src of moveTargets.value) {
      const name = src.split('/').pop() || ''
      const dst = destDir === '/' ? `/${name}` : `${destDir}/${name}`
      if (dst !== src) await api.post('/api/fs/move', { src, dst })
    }
    toast.success('移动完成')
    await loadDir()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '移动失败')
  }
}

async function batchDelete() {
  if (!window.confirm(`确定将选中的 ${selectedPaths.size} 项移入回收站吗？`)) return
  for (const p of Array.from(selectedPaths)) {
    await api.del(`/api/fs/node?path=${encodeURIComponent(p)}`)
  }
  toast.success('已移入回收站')
  await loadDir()
  void refreshSession()
}

function openShareModal(n: UserNode) {
  shareModal.targetPath = n.path
  shareModal.password = ''
  shareModal.markdownBody = ''
  shareModal.open = true
}

async function submitShare() {
  try {
    const sh = await api.post<Share>('/api/shares', {
      rootPath: shareModal.targetPath,
      accessMode: shareModal.accessMode,
      password: shareModal.password,
      markdownBody: shareModal.markdownBody,
      maxDownloads: shareModal.maxDownloads,
      expiresInSec: shareModal.expiresHours * 3600,
    })
    let msg = `分享已创建：${location.origin}/s/${sh.id}`
    if (shareModal.withPickup) {
      const pc = await api.post<PickupCode>(`/api/shares/${sh.id}/pickup`, { maxUses: 10 })
      msg += `（取件码 ${pc.code}）`
      await copyText(`${location.origin}/s/${sh.id} 取件码：${pc.code}`)
    } else {
      await copyText(`${location.origin}/s/${sh.id}`)
    }
    shareModal.open = false
    toast.success(msg + '，已复制到剪贴板')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建分享失败')
  }
}

async function createDirectLink(n: UserNode) {
  try {
    const dl = await api.post<DirectLink>('/api/direct-links', { path: n.path })
    const url = `${location.origin}/d/${dl.token}`
    await copyText(url)
    toast.success('直链已生成并复制：' + url)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建直链失败')
  }
}

watch(
  () => route.query.path,
  (v) => {
    const next = (v as string) || '/'
    if (next !== curPath.value) {
      curPath.value = next
      void loadDir(next)
    }
  },
)

onMounted(() => loadDir(curPath.value))
</script>
