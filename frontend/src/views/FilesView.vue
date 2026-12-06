<template>
  <AppShell page-title="我的网盘">
    <!-- 顶部工具栏：面包屑 + 搜索/排序/视图 + 上传/新建 -->
    <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
      <FwbBreadcrumb>
        <FwbBreadcrumbItem home href="#" @click.prevent="goDir('/')">
          全部文件
        </FwbBreadcrumbItem>
        <FwbBreadcrumbItem
          v-for="seg in segments"
          :key="seg.path"
          href="#"
          @click.prevent="goDir(seg.path)"
        >
          {{ seg.name }}
        </FwbBreadcrumbItem>
      </FwbBreadcrumb>

      <div class="flex flex-wrap items-center gap-2">
        <div class="w-48 sm:w-56">
          <FwbInput
            v-model="searchQuery"
            size="sm"
            placeholder="搜索全部文件 (回车)..."
            @keydown.enter="runSearch"
          >
            <template #prefix>
              <i class="ri-search-line text-gray-400"></i>
            </template>
          </FwbInput>
        </div>

        <div class="w-28">
          <FwbSelect v-model="sortKey" size="sm" :options="sortOptions" />
        </div>

        <FwbButton size="sm" color="alternative" :title="sortAsc ? '升序' : '降序'" @click="sortAsc = !sortAsc">
          <i :class="sortAsc ? 'ri-sort-asc' : 'ri-sort-desc'"></i>
        </FwbButton>

        <div class="inline-flex rounded-lg border border-gray-200 bg-white p-0.5 dark:border-gray-700 dark:bg-gray-800">
          <button
            type="button"
            class="rounded-md px-2 py-1 text-xs"
            :class="viewMode === 'list' ? 'bg-blue-50 text-blue-600 dark:bg-blue-900/50 dark:text-blue-300' : 'text-gray-500'"
            @click="setViewMode('list')"
          >
            <i class="ri-list-check"></i>
          </button>
          <button
            type="button"
            class="rounded-md px-2 py-1 text-xs"
            :class="viewMode === 'grid' ? 'bg-blue-50 text-blue-600 dark:bg-blue-900/50 dark:text-blue-300' : 'text-gray-500'"
            @click="setViewMode('grid')"
          >
            <i class="ri-grid-fill"></i>
          </button>
        </div>

        <FwbButton
          size="sm"
          :color="drawerOpen ? 'blue' : 'alternative'"
          :outline="drawerOpen"
          title="详情抽屉"
          @click="drawerOpen = !drawerOpen"
        >
          <i class="ri-layout-right-line"></i>
        </FwbButton>

        <FwbButton v-if="hasPerm(Perm.ManageOwnNodes)" size="sm" color="alternative" @click="createFolderPrompt">
          <i class="ri-folder-add-line mr-1"></i> 新建文件夹
        </FwbButton>

        <FwbDropdown v-if="hasPerm(Perm.Upload)" text="上传" color="blue" size="sm" align-to-end>
          <div class="w-40 divide-y divide-gray-100 rounded-lg bg-white py-1 text-sm text-gray-700 shadow dark:divide-gray-700 dark:bg-gray-800 dark:text-gray-200">
            <button
              type="button"
              class="flex w-full items-center gap-2 px-3.5 py-2 hover:bg-gray-100 dark:hover:bg-gray-700"
              @click="fileInput?.click()"
            >
              <i class="ri-file-upload-line text-blue-600"></i> 上传文件
            </button>
            <button
              type="button"
              class="flex w-full items-center gap-2 px-3.5 py-2 hover:bg-gray-100 dark:hover:bg-gray-700"
              @click="dirInput?.click()"
            >
              <i class="ri-folder-upload-line text-blue-600"></i> 上传文件夹
            </button>
          </div>
        </FwbDropdown>

        <input ref="fileInput" type="file" multiple hidden @change="onFilePicked" />
        <input ref="dirInput" type="file" webkitdirectory directory multiple hidden @change="onDirPicked" />
      </div>
    </div>

    <!-- 多选批量操作栏 -->
    <div
      v-if="selectedPaths.size > 0"
      class="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-blue-200 bg-blue-50 px-4 py-2.5 dark:border-blue-800 dark:bg-blue-950/50"
    >
      <div class="flex items-center gap-2 text-sm font-medium text-blue-900 dark:text-blue-200">
        <span>已选择 {{ selectedPaths.size }} 项</span>
        <span class="hidden text-xs font-normal text-blue-700/80 dark:text-blue-300/70 sm:inline">
          （快捷键：F2 重命名 · Delete 回收站 · Esc 取消）
        </span>
      </div>
      <div class="flex items-center gap-2">
        <FwbButton v-if="hasPerm(Perm.ManageOwnNodes)" size="xs" color="alternative" @click="openBatchMove">移动</FwbButton>
        <FwbButton v-if="hasPerm(Perm.ManageOwnNodes)" size="xs" color="red" @click="batchDelete">移入回收站</FwbButton>
        <FwbButton size="xs" color="alternative" @click="selectedPaths.clear()">取消选择</FwbButton>
      </div>
    </div>

    <!-- 主内容 + 可选右侧详情抽屉 -->
    <div class="flex items-start gap-4">
      <div
        class="min-w-0 flex-1 overflow-hidden rounded-xl border border-gray-200 bg-white shadow-xs dark:border-gray-800 dark:bg-gray-900"
        :class="{ 'drag-drop-active': dragOver }"
        @dragover.prevent="dragOver = true"
        @dragleave.prevent="dragOver = false"
        @drop.prevent="onDropFiles"
      >
        <div
          v-if="searchActive"
          class="flex items-center justify-between border-b border-gray-200 bg-gray-50 px-4 py-2.5 text-sm dark:border-gray-800 dark:bg-gray-800/60"
        >
          <span>
            全盘搜索：<strong>{{ searchQuery }}</strong>（共 {{ sortedNodes.length }} 项）
          </span>
          <FwbButton size="xs" color="alternative" @click="clearSearch">返回当前目录</FwbButton>
        </div>

        <div v-if="loading" class="flex items-center justify-center gap-2 py-16 text-sm text-gray-500">
          <FwbSpinner size="5" color="blue" /> 正在加载目录...
        </div>

        <div v-else-if="sortedNodes.length === 0" class="flex flex-col items-center justify-center gap-3 py-16 text-center">
          <i class="ri-folder-open-line text-4xl text-gray-300 dark:text-gray-600"></i>
          <div class="text-sm text-gray-500 dark:text-gray-400">当前目录为空，支持将本地文件拖拽到此处加密上传</div>
        </div>

        <!-- 列表视图 -->
        <div v-else-if="viewMode === 'list'" class="overflow-x-auto">
          <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
            <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-800/60 dark:text-gray-400">
              <tr>
                <th class="w-10 px-4 py-3">
                  <input
                    type="checkbox"
                    class="h-4 w-4 rounded border-gray-300 text-blue-600 focus:ring-blue-500 dark:border-gray-600 dark:bg-gray-700"
                    :checked="allSelected"
                    @change="toggleSelectAll"
                  />
                </th>
                <th class="px-3 py-3">名称</th>
                <th class="w-28 px-3 py-3">大小</th>
                <th class="hidden w-40 px-3 py-3 sm:table-cell">修改时间</th>
                <th class="w-36 px-4 py-3 text-right">操作</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
              <tr
                v-for="n in sortedNodes"
                :key="n.path"
                class="group cursor-pointer transition-colors"
                :class="
                  selectedPaths.has(n.path)
                    ? 'bg-blue-50/70 dark:bg-blue-950/40'
                    : 'hover:bg-gray-50 dark:hover:bg-gray-800/50'
                "
                @click="onSelectClick($event, n)"
                @dblclick="onDoubleClick(n)"
                @contextmenu.prevent="openContext($event, n)"
              >
                <td class="px-4 py-2.5" @click.stop>
                  <input
                    type="checkbox"
                    class="h-4 w-4 rounded border-gray-300 text-blue-600 focus:ring-blue-500 dark:border-gray-600 dark:bg-gray-700"
                    :checked="selectedPaths.has(n.path)"
                    @change="toggleSelect(n.path)"
                  />
                </td>
                <td class="px-3 py-2.5">
                  <div class="flex min-w-0 items-center gap-2.5">
                    <FileKindIcon :name="n.name" :is-folder="n.nodeType === 1" :size="20" />
                    <button
                      v-if="n.nodeType === 1"
                      type="button"
                      class="truncate font-medium text-gray-900 hover:text-blue-600 dark:text-white dark:hover:text-blue-400"
                      @click.stop="goDir(n.path)"
                    >
                      {{ n.name }}
                    </button>
                    <span v-else class="truncate font-medium text-gray-900 dark:text-white">{{ n.name }}</span>
                  </div>
                </td>
                <td class="px-3 py-2.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ n.nodeType === 1 ? '-' : formatBytes(n.size) }}
                </td>
                <td class="hidden px-3 py-2.5 text-xs text-gray-500 dark:text-gray-400 sm:table-cell">
                  {{ formatTime(n.mtime) }}
                </td>
                <td class="px-4 py-2.5 text-right" @click.stop>
                  <div class="inline-flex items-center gap-1 opacity-100 transition-opacity sm:opacity-0 sm:group-hover:opacity-100">
                    <button
                      v-if="n.nodeType === 0"
                      type="button"
                      title="在线预览"
                      class="rounded-md p-1.5 text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-700 dark:hover:text-white"
                      @click="previewNode(n)"
                    >
                      <i class="ri-eye-line"></i>
                    </button>
                    <button
                      v-if="n.nodeType === 0"
                      type="button"
                      title="下载原文"
                      class="rounded-md p-1.5 text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-700 dark:hover:text-white"
                      @click="downloadNode(n)"
                    >
                      <i class="ri-download-2-line"></i>
                    </button>
                    <button
                      type="button"
                      title="更多操作"
                      class="rounded-md p-1.5 text-gray-500 hover:bg-gray-200/70 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-700 dark:hover:text-white"
                      @click="openContext($event, n)"
                    >
                      <i class="ri-more-2-fill"></i>
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 网格视图 -->
        <div v-else class="grid grid-cols-2 gap-3 p-4 sm:grid-cols-3 md:grid-cols-4 xl:grid-cols-5">
          <div
            v-for="n in sortedNodes"
            :key="n.path"
            class="flex cursor-pointer flex-col gap-2 rounded-xl border p-3.5 transition-all"
            :class="
              selectedPaths.has(n.path)
                ? 'border-blue-500 bg-blue-50/70 dark:bg-blue-950/40'
                : 'border-gray-200 bg-white hover:border-gray-300 dark:border-gray-700 dark:bg-gray-800/70 dark:hover:border-gray-600'
            "
            @click="onSelectClick($event, n)"
            @dblclick="onDoubleClick(n)"
            @contextmenu.prevent="openContext($event, n)"
          >
            <div class="flex items-start justify-between">
              <FileKindIcon :name="n.name" :is-folder="n.nodeType === 1" :size="32" />
              <button
                type="button"
                class="rounded p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-gray-700 dark:hover:text-gray-200"
                @click.stop="openContext($event, n)"
              >
                <i class="ri-more-2-fill"></i>
              </button>
            </div>
            <div class="truncate text-sm font-medium text-gray-900 dark:text-white">{{ n.name }}</div>
            <div class="text-[11px] text-gray-500 dark:text-gray-400">
              {{ n.nodeType === 1 ? '文件夹' : formatBytes(n.size) }} · {{ formatTime(n.mtime) }}
            </div>
          </div>
        </div>
      </div>

      <!-- 右侧可收起详情抽屉 -->
      <aside
        v-if="drawerOpen && detailNode"
        class="hidden w-76 shrink-0 space-y-4 rounded-xl border border-gray-200 bg-white p-4 shadow-xs dark:border-gray-800 dark:bg-gray-900 lg:block"
      >
        <div class="flex items-center justify-between">
          <strong class="text-sm text-gray-900 dark:text-white">节点详情</strong>
          <button type="button" class="text-gray-400 hover:text-gray-700 dark:hover:text-gray-200" @click="drawerOpen = false">
            <i class="ri-close-line"></i>
          </button>
        </div>

        <div class="flex items-center gap-2.5 rounded-lg bg-gray-50 p-3 dark:bg-gray-800/70">
          <FileKindIcon :name="detailNode.name" :is-folder="detailNode.nodeType === 1" :size="28" />
          <div class="min-w-0">
            <div class="truncate text-sm font-semibold text-gray-900 dark:text-white">{{ detailNode.name }}</div>
            <div class="text-xs text-gray-500">{{ detailNode.nodeType === 1 ? '文件夹' : formatBytes(detailNode.size) }}</div>
          </div>
        </div>

        <dl class="space-y-2 text-xs">
          <div>
            <dt class="text-gray-500">虚拟路径</dt>
            <dd class="mt-0.5 break-all font-mono text-gray-900 dark:text-gray-200">{{ detailNode.path }}</dd>
          </div>
          <div v-if="detailFile">
            <dt class="text-gray-500">所在存储池</dt>
            <dd class="mt-0.5"><FwbBadge type="default">{{ detailFile.storageId }}</FwbBadge></dd>
          </div>
          <div v-if="detailFile">
            <dt class="text-gray-500">XPH 密文占用</dt>
            <dd class="mt-0.5 text-gray-900 dark:text-gray-200">{{ formatBytes(detailFile.sizeWire) }}</dd>
          </div>
          <div v-if="detailFile">
            <dt class="text-gray-500">SHA-256</dt>
            <dd class="mt-0.5 break-all font-mono text-[11px] text-gray-700 dark:text-gray-300">{{ detailFile.checksum }}</dd>
          </div>
        </dl>

        <div v-if="detailNode.nodeType === 0" class="flex flex-col gap-2 pt-2">
          <FwbButton color="blue" size="sm" @click="previewNode(detailNode)">在线预览</FwbButton>
          <FwbButton color="alternative" size="sm" @click="downloadNode(detailNode)">下载原文</FwbButton>
          <FwbButton v-if="hasPerm(Perm.Share)" color="alternative" size="sm" @click="openShareModal(detailNode)">
            创建分享 / 取件码
          </FwbButton>
          <FwbButton v-if="hasPerm(Perm.DirectLink)" color="alternative" size="sm" @click="createDirectLink(detailNode)">
            生成直链
          </FwbButton>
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

    <!-- 创建分享弹窗 -->
    <FwbModal v-if="shareModal.open" size="md" @close="shareModal.open = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">创建分享</div>
      </template>
      <template #body>
        <form id="share-create-form" class="space-y-4" @submit.prevent="submitShare">
          <FwbSelect v-model="shareModal.accessMode" label="访问权限" :options="shareModeOptions" />
          <FwbInput
            v-if="shareModal.accessMode === 'password'"
            v-model="shareModal.password"
            label="访问密码（至少 4 位）"
            minlength="4"
            required
          />
          <div class="grid grid-cols-2 gap-3">
            <FwbInput v-model.number="shareModal.expiresHours" label="有效期（小时，0=永久）" type="number" min="0" />
            <FwbInput v-model.number="shareModal.maxDownloads" label="下载次数上限（0=不限）" type="number" min="0" />
          </div>
          <FwbTextarea v-model="shareModal.markdownBody" label="分享附言（支持 Markdown）" :rows="3" />
          <FwbCheckbox v-if="hasPerm(Perm.Pickup)" v-model="shareModal.withPickup" label="同时生成 6 位数字取件码" />
        </form>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <FwbButton color="alternative" @click="shareModal.open = false">取消</FwbButton>
          <FwbButton color="blue" type="submit" form="share-create-form">确认创建</FwbButton>
        </div>
      </template>
    </FwbModal>

    <!-- 分享/直链结果弹窗（防止只用 Toast 闪退错过重要链接与取件码） -->
    <FwbModal v-if="linkResult.open" size="md" @close="linkResult.open = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">{{ linkResult.title }}</div>
      </template>
      <template #body>
        <div class="space-y-4">
          <div>
            <label class="mb-1 block text-xs font-medium text-gray-500">访问链接</label>
            <div class="flex items-center gap-2">
              <FwbInput :model-value="linkResult.url" readonly class="flex-1" input-class="font-mono text-xs" />
              <FwbButton size="sm" color="blue" @click="copyWithToast(linkResult.url, '链接')">复制</FwbButton>
            </div>
          </div>
          <div v-if="linkResult.pickupCode">
            <label class="mb-1 block text-xs font-medium text-gray-500">6 位数字取件码</label>
            <div class="flex items-center gap-2">
              <FwbInput :model-value="linkResult.pickupCode" readonly class="flex-1" input-class="font-mono text-lg tracking-widest font-bold" />
              <FwbButton size="sm" color="alternative" @click="copyWithToast(linkResult.pickupCode, '取件码')">复制</FwbButton>
            </div>
          </div>
        </div>
      </template>
      <template #footer>
        <div class="flex w-full justify-end">
          <FwbButton color="blue" @click="linkResult.open = false">完成</FwbButton>
        </div>
      </template>
    </FwbModal>
  </AppShell>
</template>

<script setup lang="ts">
import {
  FwbBadge,
  FwbBreadcrumb,
  FwbBreadcrumbItem,
  FwbButton,
  FwbCheckbox,
  FwbDropdown,
  FwbInput,
  FwbModal,
  FwbSelect,
  FwbSpinner,
  FwbTextarea,
} from 'flowbite-vue'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { Perm, type DeliveryPlan, type DirectLink, type PickupCode, type Share, type UserNode } from '../api/types'
import AppShell from '../components/AppShell.vue'
import ContextMenu, { type ContextMenuItem } from '../components/ContextMenu.vue'
import FileKindIcon from '../components/FileKindIcon.vue'
import FolderPickerModal from '../components/FolderPickerModal.vue'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan, uploadFilesToDir } from '../delivery/transfer'
import { confirmDialog, promptDialog } from '../stores/dialog'
import { hasPerm, refreshSession } from '../stores/session'
import { toast } from '../stores/toast'
import { copyText, formatBytes, formatTime } from '../utils/format'

const route = useRoute()
const router = useRouter()
const fileInput = ref<HTMLInputElement | null>(null)
const dirInput = ref<HTMLInputElement | null>(null)

const curPath = ref((route.query.path as string) || '/')
const nodes = ref<UserNode[]>([])
const loading = ref(false)
const searchQuery = ref('')
const searchActive = ref(false)
const viewMode = ref<'list' | 'grid'>((localStorage.getItem('xph_view_mode') as 'list' | 'grid') || 'list')
const sortKey = ref<'name' | 'size' | 'mtime'>((localStorage.getItem('xph_sort_key') as 'name' | 'size' | 'mtime') || 'name')
const sortAsc = ref(true)
const drawerOpen = ref(false)
const dragOver = ref(false)

const selectedPaths = reactive(new Set<string>())
const moveModalOpen = ref(false)
const moveTargets = ref<string[]>([])
const detailNode = ref<UserNode | null>(null)
const detailFile = ref<{ checksum: string; storageId: string; sizeWire: number } | null>(null)

const sortOptions = [
  { name: '按名称', value: 'name' },
  { name: '按大小', value: 'size' },
  { name: '按时间', value: 'mtime' },
]

const shareModeOptions = [
  { name: '公开免密', value: 'public' },
  { name: '密码保护', value: 'password' },
  { name: '仅限已登录用户', value: 'login' },
  { name: '仅限自己与管理员', value: 'restricted' },
]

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

const linkResult = reactive({ open: false, title: '', url: '', pickupCode: '' })

const segments = computed(() => {
  if (curPath.value === '/') return []
  const parts = curPath.value.slice(1).split('/')
  return parts.map((name, idx) => ({ name, path: '/' + parts.slice(0, idx + 1).join('/') }))
})

const sortedNodes = computed(() => {
  const list = [...nodes.value]
  const dir = sortAsc.value ? 1 : -1
  list.sort((a, b) => {
    if (a.nodeType !== b.nodeType) return b.nodeType - a.nodeType
    if (sortKey.value === 'size') return (a.size - b.size) * dir
    if (sortKey.value === 'mtime') return (a.mtime - b.mtime) * dir
    return a.name.localeCompare(b.name, 'zh-CN') * dir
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
    { key: 'rename', label: '重命名 (F2)', icon: 'ri-edit-line', hidden: !hasPerm(Perm.ManageOwnNodes) },
    { key: 'move', label: '移动到...', icon: 'ri-folder-transfer-line', hidden: !hasPerm(Perm.ManageOwnNodes) },
    { key: 'detail', label: '查看详情', icon: 'ri-information-line' },
    { key: 'delete', label: '移入回收站', icon: 'ri-delete-bin-line', danger: true, hidden: !hasPerm(Perm.ManageOwnNodes) },
  ]
})

function setViewMode(m: 'list' | 'grid') {
  viewMode.value = m
  localStorage.setItem('xph_view_mode', m)
}

watch(sortKey, (v) => localStorage.setItem('xph_sort_key', v))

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

function onSelectClick(e: MouseEvent, n: UserNode) {
  if (e.metaKey || e.ctrlKey) {
    toggleSelect(n.path)
  } else {
    selectedPaths.clear()
    selectedPaths.add(n.path)
  }
  void inspectNode(n, false)
}

function onDoubleClick(n: UserNode) {
  if (n.nodeType === 1) goDir(n.path)
  else void previewNode(n)
}

async function inspectNode(n: UserNode, forceOpenDrawer = true) {
  if (forceOpenDrawer) drawerOpen.value = true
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
  const name = await promptDialog({
    title: '新建文件夹',
    label: '文件夹名称',
    placeholder: '输入文件夹名称',
  })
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

async function onDirPicked(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (files.length === 0) return

  const groups = new Map<string, File[]>()
  for (const f of files) {
    const rel = f.webkitRelativePath || f.name
    const dirPart = rel.includes('/') ? rel.slice(0, rel.lastIndexOf('/')) : ''
    const targetParent = dirPart
      ? curPath.value === '/'
        ? `/${dirPart}`
        : `${curPath.value}/${dirPart}`
      : curPath.value
    const bucket = groups.get(targetParent) || []
    bucket.push(f)
    groups.set(targetParent, bucket)
  }
  for (const [parent, batch] of groups.entries()) {
    void uploadFilesToDir(batch, parent, 'rename', () => {
      void loadDir()
      void refreshSession()
    })
  }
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

async function renameNode(n: UserNode) {
  const next = await promptDialog({
    title: '重命名',
    label: '新名称',
    defaultValue: n.name,
    selectStem: n.nodeType === 0,
  })
  if (!next?.trim() || next.trim() === n.name) return
  const dst = n.parentPath === '/' ? `/${next.trim()}` : `${n.parentPath}/${next.trim()}`
  try {
    await api.post('/api/fs/move', { src: n.path, dst })
    await loadDir()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '重命名失败')
  }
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
      await inspectNode(n, true)
      break
    case 'rename':
      await renameNode(n)
      break
    case 'move':
      moveTargets.value = [n.path]
      moveModalOpen.value = true
      break
    case 'delete': {
      const ok = await confirmDialog({
        title: '移入回收站',
        message: `确定要将「${n.name}」移入回收站吗？保留期内可随时恢复。`,
        confirmText: '移入回收站',
        danger: true,
      })
      if (!ok) return
      await api.del(`/api/fs/node?path=${encodeURIComponent(n.path)}`)
      toast.success('已移入回收站')
      if (detailNode.value?.path === n.path) detailNode.value = null
      await loadDir()
      void refreshSession()
      break
    }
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
  const ok = await confirmDialog({
    title: '批量移入回收站',
    message: `确定将选中的 ${selectedPaths.size} 项移入回收站吗？`,
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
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
    let pickupCode = ''
    if (shareModal.withPickup) {
      const pc = await api.post<PickupCode>(`/api/shares/${sh.id}/pickup`, { maxUses: 10 })
      pickupCode = pc.code
    }
    shareModal.open = false
    linkResult.title = '分享已创建'
    linkResult.url = `${location.origin}/s/${sh.id}`
    linkResult.pickupCode = pickupCode
    linkResult.open = true
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建分享失败')
  }
}

async function createDirectLink(n: UserNode) {
  try {
    const dl = await api.post<DirectLink>('/api/direct-links', { path: n.path })
    linkResult.title = '直链已创建（支持外链与 Range 断点续传）'
    linkResult.url = `${location.origin}/d/${dl.token}`
    linkResult.pickupCode = ''
    linkResult.open = true
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建直链失败')
  }
}

async function copyWithToast(val: string, label: string) {
  await copyText(val)
  toast.success(`${label}已复制`)
}

function onKeyDown(e: KeyboardEvent) {
  const tag = (e.target as HTMLElement)?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return
  if (e.key === 'Escape') {
    selectedPaths.clear()
    ctx.open = false
  } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'a') {
    e.preventDefault()
    sortedNodes.value.forEach((n) => selectedPaths.add(n.path))
  } else if (e.key === 'F2' && selectedPaths.size === 1 && hasPerm(Perm.ManageOwnNodes)) {
    const target = sortedNodes.value.find((n) => selectedPaths.has(n.path))
    if (target) void renameNode(target)
  } else if ((e.key === 'Delete' || e.key === 'Backspace') && selectedPaths.size > 0 && hasPerm(Perm.ManageOwnNodes)) {
    e.preventDefault()
    void batchDelete()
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

onMounted(() => {
  void loadDir(curPath.value)
  window.addEventListener('keydown', onKeyDown)
})
onUnmounted(() => window.removeEventListener('keydown', onKeyDown))
</script>
