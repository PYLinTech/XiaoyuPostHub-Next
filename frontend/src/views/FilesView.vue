<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '@/api/client'
import { Perm, type DeliveryPlan, type UserNode } from '@/api/types'
import CloudDownloadModal from '@/components/CloudDownloadModal.vue'
import DirectLinkCreateModal from '@/components/DirectLinkCreateModal.vue'
import FileBrowserList from '@/components/FileBrowserList.vue'
import FileInspector from '@/components/FileInspector.vue'
import FilePreviewModal from '@/components/FilePreviewModal.vue'
import FolderPicker from '@/components/FolderPicker.vue'
import ShareCreateModal from '@/components/ShareCreateModal.vue'
import AppBreadcrumb from '@/components/ui/AppBreadcrumb.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { hasOpenOverlay } from '@/composables/useOverlayStack'
import { downloadDelivery } from '@/delivery/client'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { collectDroppedFiles } from '@/lib/droppedFiles'
import { baseName, formatBytes, joinPath } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useCloudDownloads } from '@/stores/cloudDownloads'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'
import { useUploads } from '@/stores/uploads'

type SortKey = 'name' | 'size' | 'mtime'
type ViewMode = 'list' | 'grid'

const VIEW_STORAGE_KEY = 'xph.files.view'

const route = useRoute()
const router = useRouter()
const session = useSession()
const toasts = useToasts()
const uploads = useUploads()
const cloud = useCloudDownloads()

const canUpload = computed(() => session.can(Perm.Upload))
const canDownload = computed(() => session.can(Perm.Download))
const canPreview = computed(() => session.can(Perm.Preview))
const canShare = computed(() => session.can(Perm.Share))
const canDirectLink = computed(() => session.directLinksEnabled.value && session.can(Perm.DirectLink))
const canManage = computed(() => session.can(Perm.ManageOwnNodes))

function initialViewMode(): ViewMode {
  try {
    return localStorage.getItem(VIEW_STORAGE_KEY) === 'grid' ? 'grid' : 'list'
  } catch {
    return 'list'
  }
}

const viewMode = ref<ViewMode>(initialViewMode())
function setViewMode(mode: ViewMode): void {
  viewMode.value = mode
  try {
    localStorage.setItem(VIEW_STORAGE_KEY, mode)
  } catch {
    // 忽略存储写入失败
  }
}

const currentPath = computed(() => {
  const raw = route.params.path
  const rawParts = Array.isArray(raw) ? raw : raw ? raw.split('/') : []
  const clean: string[] = []
  for (const seg of rawParts) {
    if (!seg || seg === '.' || seg === '..') continue
    clean.push(seg)
  }
  return clean.length === 0 ? '/' : `/${clean.join('/')}`
})

function routeTargetFor(path: string): string {
  const clean = path.split('/').filter(Boolean)
  if (clean.length === 0) return '/files'
  return `/files/${clean.map((seg) => encodeURIComponent(seg)).join('/')}`
}

function navigateTo(path: string): void {
  searchInput.value = ''
  activeSearch.value = ''
  searchResults.value = []
  const target = routeTargetFor(path)
  if (route.path !== target) {
    void router.push(target)
  }
}

// ---------------------------------------------------------------- 数据加载与全局搜索

const listGate = createRequestGate()
const searchGate = createRequestGate()

const rawNodes = ref<UserNode[]>([])
const loading = ref(false)
const searchInput = ref('')
const activeSearch = ref('')
const searchLoading = ref(false)
const searchResults = ref<UserNode[]>([])
let searchTimer: number | undefined

const isSearching = computed(() => activeSearch.value.length > 0)
const isBusyLoading = computed(() => (isSearching.value ? searchLoading.value : loading.value))

const sortKey = ref<SortKey>('name')
const sortAsc = ref(true)
const sortMenuOpen = ref(false)
const sortMenuRef = ref<HTMLElement | null>(null)

function selectSort(key: SortKey): void {
  if (sortKey.value === key) {
    sortAsc.value = !sortAsc.value
  } else {
    sortKey.value = key
    sortAsc.value = key === 'name'
  }
  sortMenuOpen.value = false
}

const sortLabel = computed(() => {
  const names: Record<SortKey, string> = {
    name: '名称',
    size: '大小',
    mtime: '修改时间',
  }
  return `${names[sortKey.value]} · ${sortAsc.value ? '升序' : '降序'}`
})

async function reloadDirectory(): Promise<void> {
  const target = currentPath.value
  const token = listGate.next()
  loading.value = true
  try {
    const res = await api.get<{ path: string; items: UserNode[] }>(`/api/fs/list?path=${encodeURIComponent(target)}`)
    if (!listGate.isLatest(token)) return
    rawNodes.value = Array.isArray(res?.items) ? res.items : []
    const valid = new Set(rawNodes.value.map((n) => n.path))
    selection.value = selection.value.filter((p) => valid.has(p))
  } catch (err) {
    if (!listGate.isLatest(token)) return
    logError('fs.list', err)
    toasts.error('读取文件列表失败', describeError(err))
  } finally {
    if (listGate.isLatest(token)) {
      loading.value = false
    }
  }
}

async function runGlobalSearch(query: string): Promise<void> {
  const q = query.trim()
  if (!q) {
    searchGate.next()
    activeSearch.value = ''
    searchResults.value = []
    searchLoading.value = false
    return
  }
  const token = searchGate.next()
  activeSearch.value = q
  searchLoading.value = true
  try {
    const res = await api.get<UserNode[] | null>(`/api/fs/search?q=${encodeURIComponent(q)}`)
    if (!searchGate.isLatest(token)) return
    searchResults.value = Array.isArray(res) ? res : []
    const valid = new Set(searchResults.value.map((n) => n.path))
    selection.value = selection.value.filter((p) => valid.has(p))
  } catch (err) {
    if (!searchGate.isLatest(token)) return
    logError('fs.search', err)
    toasts.error('搜索失败', describeError(err))
  } finally {
    if (searchGate.isLatest(token)) {
      searchLoading.value = false
    }
  }
}

function clearSearch(): void {
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
    searchTimer = undefined
  }
  searchInput.value = ''
  activeSearch.value = ''
  searchResults.value = []
  searchLoading.value = false
  searchGate.next()
  selection.value = []
}

function reloadCurrent(): void {
  if (isSearching.value) {
    void runGlobalSearch(activeSearch.value)
  } else {
    void reloadDirectory()
  }
}

watch(searchInput, (val) => {
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
    searchTimer = undefined
  }
  const trimmed = val.trim()
  if (!trimmed) {
    clearSearch()
    return
  }
  searchTimer = window.setTimeout(() => {
    void runGlobalSearch(trimmed)
  }, 260)
})

const items = computed(() => {
  const source = isSearching.value ? searchResults.value : rawNodes.value
  const dir = sortAsc.value ? 1 : -1
  return [...source].sort((a, b) => {
    if (a.nodeType !== b.nodeType) {
      return a.nodeType === 1 ? -1 : 1
    }
    if (sortKey.value === 'size') {
      return (a.size - b.size) * dir || a.name.localeCompare(b.name, 'zh-Hans-CN')
    }
    if (sortKey.value === 'mtime') {
      return (a.mtime - b.mtime) * dir || a.name.localeCompare(b.name, 'zh-Hans-CN')
    }
    return a.name.localeCompare(b.name, 'zh-Hans-CN') * dir
  })
})

const stats = computed(() => {
  const source = isSearching.value ? searchResults.value : rawNodes.value
  let files = 0
  let folders = 0
  let bytes = 0
  for (const node of source) {
    if (node.nodeType === 1) folders += 1
    else {
      files += 1
      bytes += node.size
    }
  }
  return { files, folders, bytes }
})

const stopUploadWatcher = uploads.onUploadComplete((affectedParent) => {
  if (isSearching.value) {
    void runGlobalSearch(activeSearch.value)
  } else if (affectedParent === currentPath.value) {
    void reloadDirectory()
  }
})

// ---------------------------------------------------------------- 选择与详情面板联动

const selection = ref<string[]>([])
const lastAnchorPath = ref<string | null>(null)
const inspectorOpen = ref(false)

const selectedSet = computed(() => new Set(selection.value))
const selectedItems = computed(() => {
  const map = new Map(items.value.map((n) => [n.path, n]))
  return selection.value.map((p) => map.get(p)).filter((n): n is UserNode => Boolean(n))
})
const selectedHasFiles = computed(() => selectedItems.value.some((n) => n.nodeType === 0))
const singleSelected = computed(() =>
  selectedItems.value.length === 1 ? selectedItems.value[0] : null,
)
const inspectorNode = computed(() => {
  if (selectedItems.value.length === 0) return null
  return selectedItems.value[selectedItems.value.length - 1]
})

const allVisibleSelected = computed(
  () => items.value.length > 0 && items.value.every((item) => selectedSet.value.has(item.path)),
)
const someVisibleSelected = computed(
  () => items.value.some((item) => selectedSet.value.has(item.path)) && !allVisibleSelected.value,
)

function toggleAll(): void {
  if (allVisibleSelected.value) {
    selection.value = []
  } else {
    selection.value = items.value.map((item) => item.path)
  }
}

function toggleCheck(path: string): void {
  lastAnchorPath.value = path
  if (selectedSet.value.has(path)) {
    selection.value = selection.value.filter((p) => p !== path)
  } else {
    selection.value = [...selection.value, path]
  }
}

function onItemClick(item: UserNode, event: MouseEvent): void {
  closeContextMenu()
  if (event.shiftKey && lastAnchorPath.value) {
    const startIdx = items.value.findIndex((it) => it.path === lastAnchorPath.value)
    const endIdx = items.value.findIndex((it) => it.path === item.path)
    if (startIdx >= 0 && endIdx >= 0) {
      const [lo, hi] = startIdx <= endIdx ? [startIdx, endIdx] : [endIdx, startIdx]
      const range = items.value.slice(lo, hi + 1).map((it) => it.path)
      if (event.metaKey || event.ctrlKey) {
        const merged = new Set([...selection.value, ...range])
        selection.value = [...merged]
      } else {
        selection.value = range
      }
      return
    }
  }
  if (event.metaKey || event.ctrlKey) {
    toggleCheck(item.path)
    return
  }
  openNode(item)
}

function clearSelection(): void {
  selection.value = []
  lastAnchorPath.value = null
}

function onCanvasClick(event: MouseEvent): void {
  const target = event.target as HTMLElement | null
  if (!target) return
  if (target.closest('.drow, .dcard, .dfolder, .dhead, button, input, a')) {
    return
  }
  clearSelection()
}

function openInspectorFor(item?: UserNode): void {
  if (item) {
    lastAnchorPath.value = item.path
    if (!selectedSet.value.has(item.path)) {
      selection.value = [item.path]
    }
  }
  inspectorOpen.value = true
}

// ---------------------------------------------------------------- 上传（菜单与拖放）

const uploadMenuOpen = ref(false)
const uploadMenuRef = ref<HTMLElement | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const folderInput = ref<HTMLInputElement | null>(null)
const dragDepth = ref(0)
const dragActive = computed(() => dragDepth.value > 0)

function pickFiles(): void {
  uploadMenuOpen.value = false
  closeContextMenu()
  if (fileInput.value) fileInput.value.value = ''
  fileInput.value?.click()
}

interface PickerFileHandle {
  kind: 'file'
  name: string
  getFile(): Promise<File>
}

interface PickerDirectoryHandle {
  kind: 'directory'
  name: string
  values(): AsyncIterableIterator<PickerFileHandle | PickerDirectoryHandle>
}

interface DirectoryPickerWindow extends Window {
  showDirectoryPicker?: () => Promise<PickerDirectoryHandle>
}

async function collectDirectoryHandle(
  directory: PickerDirectoryHandle,
  prefix: string,
  batch: { files: File[]; relativePaths: string[]; directories: string[] },
): Promise<void> {
  const path = prefix ? `${prefix}/${directory.name}` : directory.name
  batch.directories.push(path)
  for await (const child of directory.values()) {
    if (child.kind === 'directory') {
      await collectDirectoryHandle(child, path, batch)
    } else {
      batch.files.push(await child.getFile())
      batch.relativePaths.push(`${path}/${child.name}`)
    }
  }
}

async function pickFolderWithHandle(
  showDirectoryPicker: () => Promise<PickerDirectoryHandle>,
): Promise<void> {
  const targetPath = currentPath.value
  try {
    const root = await showDirectoryPicker.call(window)
    const batch = { files: [] as File[], relativePaths: [] as string[], directories: [] as string[] }
    await collectDirectoryHandle(root, '', batch)
    if (batch.files.length === 0 && batch.directories.length === 0) {
      toasts.info('所选文件夹为空')
      return
    }
    await uploads.enqueueFiles(batch.files, targetPath, {
      relativePaths: batch.relativePaths,
      directories: batch.directories,
    })
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') return
    toasts.error('无法读取所选文件夹', describeError(err))
  }
}

function pickFolder(): void {
  uploadMenuOpen.value = false
  closeContextMenu()
  const showDirectoryPicker = (window as DirectoryPickerWindow).showDirectoryPicker
  if (showDirectoryPicker) {
    void pickFolderWithHandle(showDirectoryPicker)
    return
  }
  if (folderInput.value) folderInput.value.value = ''
  folderInput.value?.click()
}

function onFilesPicked(event: Event): void {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  if (files.length === 0) return
  void uploads.enqueueFiles(files, currentPath.value)
}

function onFolderPicked(event: Event): void {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  if (files.length === 0) {
    toasts.info('所选文件夹为空，或浏览器未返回目录内容')
    return
  }
  const relativePaths = files.map(
    (f) => (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name,
  )
  void uploads.enqueueFiles(files, currentPath.value, { relativePaths })
}

function hasFileTransfer(transfer: DataTransfer | null): transfer is DataTransfer {
  return Boolean(
    transfer &&
      (Array.from(transfer.items ?? []).some((item) => item.kind === 'file') ||
        transfer.files.length > 0),
  )
}

function onDragEnter(event: DragEvent): void {
  if (anyModalOpen.value || hasOpenOverlay()) return
  if (!hasFileTransfer(event.dataTransfer)) return
  event.preventDefault()
  if (canUpload.value) {
    dragDepth.value += 1
  }
}

function onDragOver(event: DragEvent): void {
  if (anyModalOpen.value || hasOpenOverlay()) return
  if (!hasFileTransfer(event.dataTransfer)) return
  event.preventDefault()
  if (event.dataTransfer) {
    event.dataTransfer.dropEffect = canUpload.value ? 'copy' : 'none'
  }
}

function onDragLeave(event: DragEvent): void {
  if (!hasFileTransfer(event.dataTransfer)) return
  dragDepth.value = Math.max(0, dragDepth.value - 1)
}

function resetDragState(): void {
  dragDepth.value = 0
}

async function onDrop(event: DragEvent): Promise<void> {
  dragDepth.value = 0
  if (anyModalOpen.value || hasOpenOverlay()) return
  const transfer = event.dataTransfer
  if (!hasFileTransfer(transfer)) return
  event.preventDefault()
  if (!canUpload.value) {
    toasts.error('当前账号没有上传权限')
    return
  }
  const targetPath = currentPath.value
  try {
    const batch = await collectDroppedFiles(Array.from(transfer.items ?? []), transfer.files)
    await uploads.enqueueFiles(batch.files, targetPath, {
      relativePaths: batch.relativePaths,
      directories: batch.directories,
    })
  } catch (err) {
    toasts.error('读取拖入文件失败', describeError(err))
  }
}

// ---------------------------------------------------------------- 右键 / 浮层上下文菜单

type ContextMenuState =
  | { kind: 'item'; item: UserNode; x: number; y: number }
  | { kind: 'canvas'; x: number; y: number }

const {
  menu: contextMenu,
  menuEl: contextMenuEl,
  openAtEvent: openMenuAtEvent,
  openForButton: openMenuForButton,
  close: closeContextMenu,
} = useContextMenu<ContextMenuState>()

function openItemButtonMenu(item: UserNode, event: MouseEvent): void {
  if (contextMenu.value?.kind === 'item' && contextMenu.value.item.path === item.path) {
    closeContextMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ kind: 'item', item, x, y }))
}

function onItemContextMenu(item: UserNode, event: MouseEvent): void {
  if (!selectedSet.value.has(item.path)) {
    lastAnchorPath.value = item.path
    selection.value = [item.path]
  }
  openMenuAtEvent(event, ({ x, y }) => ({ kind: 'item', item, x, y }))
}

function onCanvasContextMenu(event: MouseEvent): void {
  const target = event.target as HTMLElement | null
  if (target?.closest('.drow, .dcard, .dfolder, .dhead')) {
    return
  }
  openMenuAtEvent(event, ({ x, y }) => ({ kind: 'canvas', x, y }))
}

function runMenuItemAction(fn: (item: UserNode) => void): void {
  const menu = contextMenu.value
  closeContextMenu()
  if (menu?.kind === 'item') fn(menu.item)
}

function targetsForItem(item: UserNode): UserNode[] {
  return selectedSet.value.has(item.path) && selectedItems.value.length > 1
    ? selectedItems.value
    : [item]
}

// ---------------------------------------------------------------- 全局交互与快捷键

const anyModalOpen = computed(
  () =>
    mkdirOpen.value ||
    renameOpen.value ||
    moveOpen.value ||
    deleteOpen.value ||
    previewOpen.value ||
    shareModalOpen.value ||
    directLinkModalOpen.value ||
    cloudModalOpen.value ||
    hasOpenOverlay(),
)

function onDocumentClick(event: MouseEvent): void {
  const target = event.target as HTMLElement | null
  if (uploadMenuOpen.value && uploadMenuRef.value && !uploadMenuRef.value.contains(target)) {
    uploadMenuOpen.value = false
  }
  if (sortMenuOpen.value && sortMenuRef.value && !sortMenuRef.value.contains(target)) {
    sortMenuOpen.value = false
  }
}

function onDocumentKeydown(event: KeyboardEvent): void {
  const target = event.target as HTMLElement | null
  const inInput =
    target?.tagName === 'INPUT' ||
    target?.tagName === 'TEXTAREA' ||
    target?.tagName === 'SELECT' ||
    Boolean(target?.isContentEditable)

  if (event.key === 'Escape') {
    resetDragState()
    if (uploadMenuOpen.value || sortMenuOpen.value) {
      uploadMenuOpen.value = false
      sortMenuOpen.value = false
      return
    }
    if (contextMenu.value) {
      closeContextMenu()
      return
    }
    if (!inInput && !anyModalOpen.value) {
      if (selection.value.length > 0) {
        clearSelection()
        return
      }
      if (inspectorOpen.value) {
        inspectorOpen.value = false
      }
    }
    return
  }

  if (inInput || anyModalOpen.value) return

  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'a') {
    if (items.value.length > 0) {
      event.preventDefault()
      selection.value = items.value.map((it) => it.path)
    }
    return
  }

  if (event.key === 'F2' && singleSelected.value && canManage.value) {
    event.preventDefault()
    openRename(singleSelected.value)
    return
  }

  if (
    (event.key === 'Delete' || event.key === 'Backspace') &&
    selectedItems.value.length > 0 &&
    canManage.value
  ) {
    event.preventDefault()
    openDelete(selectedItems.value)
  }
}

watch(
  currentPath,
  () => {
    clearSearch()
    lastAnchorPath.value = null
    closeContextMenu()
    void reloadDirectory()
  },
  { immediate: true },
)

let unmounted = false
let stopCloudWatcher: (() => void) | null = null

onBeforeUnmount(() => {
  unmounted = true
  listGate.next()
  searchGate.next()
  stopUploadWatcher()
  stopCloudWatcher?.()
  stopCloudWatcher = null
  if (searchTimer !== undefined) {
    window.clearTimeout(searchTimer)
  }
  document.removeEventListener('click', onDocumentClick)
  document.removeEventListener('keydown', onDocumentKeydown)
  document.removeEventListener('dragenter', onDragEnter, true)
  document.removeEventListener('dragover', onDragOver, true)
  document.removeEventListener('dragleave', onDragLeave, true)
  document.removeEventListener('drop', onDrop, true)
  window.removeEventListener('blur', resetDragState)
  document.removeEventListener('dragend', resetDragState, true)
})

// ---------------------------------------------------------------- 打开 / 预览 / 下载

const previewOpen = ref(false)
const previewNode = ref<UserNode | null>(null)
const shareModalOpen = ref(false)
const shareTarget = ref<UserNode | null>(null)
const directLinkModalOpen = ref(false)
const directLinkTarget = ref<UserNode | null>(null)
const cloudModalOpen = ref(false)
const cloudDefaultParent = ref('/')

function openCloudDownload(): void {
  uploadMenuOpen.value = false
  closeContextMenu()
  cloudDefaultParent.value = currentPath.value
  cloudModalOpen.value = true
}

function onCloudNavigate(dirPath: string): void {
  cloudModalOpen.value = false
  const target = dirPath || '/'
  if (target === currentPath.value) {
    clearSearch()
    void reloadDirectory()
  } else {
    navigateTo(target)
  }
}

function openShare(item: UserNode): void {
  closeContextMenu()
  shareTarget.value = item
  shareModalOpen.value = true
}

function openDirectLink(item: UserNode): void {
  if (item.nodeType !== 0) return
  closeContextMenu()
  directLinkTarget.value = item
  directLinkModalOpen.value = true
}

function openPreview(item: UserNode): void {
  previewNode.value = item
  previewOpen.value = true
}

function openNode(item: UserNode): void {
  closeContextMenu()
  if (item.nodeType === 1) {
    navigateTo(item.path)
    return
  }
  if (canPreview.value) {
    openPreview(item)
  } else if (canDownload.value) {
    void downloadOne(item)
  } else {
    openInspectorFor(item)
  }
}

onMounted(() => {
  document.addEventListener('click', onDocumentClick)
  document.addEventListener('keydown', onDocumentKeydown)
  document.addEventListener('dragenter', onDragEnter, true)
  document.addEventListener('dragover', onDragOver, true)
  document.addEventListener('dragleave', onDragLeave, true)
  document.addEventListener('drop', onDrop, true)
  window.addEventListener('blur', resetDragState)
  document.addEventListener('dragend', resetDragState, true)
  if (session.state.authenticated) {
    void cloud.load()
  }
  stopCloudWatcher = cloud.onTaskComplete((task) => {
    if (isSearching.value && activeSearch.value) {
      void runGlobalSearch(activeSearch.value)
    }
    const parent = task.parentPath
    if (parent && parent === currentPath.value) {
      void reloadDirectory()
    }
    void session.refreshProfile().catch(() => undefined)
  })
})

async function downloadOne(item: UserNode): Promise<void> {
  closeContextMenu()
  if (item.nodeType === 1) {
    toasts.info('目录不能整体下载，请进入目录后下载文件')
    return
  }
  try {
    await downloadDelivery({
      fileName: item.name,
      plainSize: item.size,
      clearSessionOn401: true,
      requestPlan: (params) =>
        api.post<DeliveryPlan>('/api/fs/download', {
          path: item.path,
          ...params,
        }),
    })
  } catch (err) {
    if (unmounted) return
    logError('download', err)
    toasts.error(`下载失败：${item.name}`, describeError(err))
  }
}

const batchDownloading = ref(false)

async function downloadSelected(): Promise<void> {
  if (batchDownloading.value) return
  const files = selectedItems.value.filter((item) => item.nodeType === 0)
  if (files.length === 0) {
    toasts.info('选中的项里没有可下载的文件')
    return
  }
  batchDownloading.value = true
  let okCount = 0
  try {
    for (const file of files) {
      if (unmounted) break
      try {
        await downloadDelivery({
          fileName: file.name,
          plainSize: file.size,
          clearSessionOn401: true,
          requestPlan: (params) =>
            api.post<DeliveryPlan>('/api/fs/download', {
              path: file.path,
              ...params,
            }),
        })
        okCount += 1
      } catch (err) {
        logError('downloadSelected', err)
        toasts.error(`下载失败：${file.name}`, describeError(err))
      }
    }
    if (!unmounted && okCount > 0) {
      toasts.success(`已开始下载 ${okCount} 个文件`)
    }
  } finally {
    batchDownloading.value = false
  }
}

// ---------------------------------------------------------------- 新建 / 重命名 / 移动 / 删除

const mkdirOpen = ref(false)
const mkdirName = ref('')
const mkdirBusy = ref(false)

function openMkdir(): void {
  closeContextMenu()
  mkdirName.value = ''
  mkdirOpen.value = true
}

async function doMkdir(): Promise<void> {
  if (mkdirBusy.value) return
  const name = mkdirName.value.trim()
  if (!name) {
    toasts.error('请输入文件夹名称')
    return
  }
  mkdirBusy.value = true
  try {
    await api.post<{ node: UserNode }>('/api/fs/mkdir', {
      parentPath: currentPath.value,
      name,
    })
    toasts.success('文件夹已创建')
    mkdirOpen.value = false
    mkdirName.value = ''
    reloadCurrent()
  } catch (err) {
    logError('mkdir', err)
    toasts.error('创建文件夹失败', describeError(err))
  } finally {
    mkdirBusy.value = false
  }
}

const renameOpen = ref(false)
const renameTarget = ref<UserNode | null>(null)
const renameName = ref('')
const renameBusy = ref(false)

function openRename(item: UserNode): void {
  closeContextMenu()
  renameTarget.value = item
  renameName.value = item.name
  renameOpen.value = true
}

async function doRename(): Promise<void> {
  if (renameBusy.value) return
  const target = renameTarget.value
  const name = renameName.value.trim()
  if (!target) return
  if (!name) {
    toasts.error('请输入新的名称')
    return
  }
  if (name === target.name) {
    renameOpen.value = false
    return
  }
  renameBusy.value = true
  try {
    await api.post('/api/fs/rename', {
      path: target.path,
      newName: name,
    })
    toasts.success('已重命名')
    renameOpen.value = false
    reloadCurrent()
  } catch (err) {
    logError('rename', err)
    toasts.error('重命名失败', describeError(err))
  } finally {
    renameBusy.value = false
  }
}

const moveOpen = ref(false)
const moveTargets = ref<UserNode[]>([])
const moveDest = ref('/')
const moveBusy = ref(false)

const moveBlockedPaths = computed(() =>
  moveTargets.value.filter((item) => item.nodeType === 1).map((item) => item.path),
)

function openMove(targets: UserNode[]): void {
  closeContextMenu()
  moveTargets.value = targets
  moveDest.value = currentPath.value
  moveOpen.value = true
}

async function doMove(): Promise<void> {
  if (moveBusy.value || moveTargets.value.length === 0) return
  const dest = moveDest.value || '/'
  moveBusy.value = true
  let moved = 0
  try {
    for (const item of moveTargets.value) {
      const dstPath = joinPath(dest, baseName(item.path))
      if (dstPath === item.path) continue
      try {
        await api.post('/api/fs/move', {
          path: item.path,
          destParent: dest,
        })
        moved += 1
      } catch (err) {
        logError('move', err)
        toasts.error(`移动失败：${item.name}`, describeError(err))
      }
    }
    moveOpen.value = false
    clearSelection()
    if (moved > 0) {
      toasts.success(`已移动 ${moved} 项`)
      reloadCurrent()
    }
  } finally {
    moveBusy.value = false
  }
}

const deleteOpen = ref(false)
const deleteTargets = ref<UserNode[]>([])
const deleteBusy = ref(false)

const deleteMessage = computed(() =>
  deleteTargets.value.length === 1
    ? `确定删除「${deleteTargets.value[0].name}」吗？`
    : `确定删除选中的 ${deleteTargets.value.length} 个项目吗？`,
)

function openDelete(targets: UserNode[]): void {
  closeContextMenu()
  deleteTargets.value = targets
  deleteOpen.value = true
}

async function doDelete(): Promise<void> {
  if (deleteBusy.value || deleteTargets.value.length === 0) return
  deleteBusy.value = true
  let deleted = 0
  try {
    for (const item of deleteTargets.value) {
      try {
        await api.post('/api/fs/delete', { path: item.path })
        deleted += 1
      } catch (err) {
        logError('delete', err)
        toasts.error(`删除失败：${item.name}`, describeError(err))
      }
    }
    deleteOpen.value = false
    clearSelection()
    if (deleted > 0) {
      toasts.success(`已移入回收站（${deleted} 项）`)
      reloadCurrent()
      void session.refreshProfile().catch(() => undefined)
    }
  } finally {
    deleteBusy.value = false
  }
}

// ---------------------------------------------------------------- 画布自绘滚动条

const canvasEl = ref<HTMLElement | null>(null)
const canvasScroll = useOverlayScroll(canvasEl, 'y')
</script>

<template>
  <div class="drive">
    <Teleport to="body">
      <div v-if="dragActive" class="drive__drop-overlay" aria-hidden="true">
        <span>松开即可上传到当前目录</span>
      </div>
    </Teleport>

    <input ref="fileInput" type="file" multiple class="sr-only" @change="onFilesPicked" />
    <input
      ref="folderInput"
      type="file"
      multiple
      webkitdirectory
      directory
      class="sr-only"
      @change="onFolderPicked"
    />

    <!-- 统一顶部命令栏 -->
    <header class="drive-topbar">
      <div class="drive-topbar__left">
        <button
          type="button"
          class="drive-burger"
          aria-label="打开导航"
          @click="toggleDrawer"
        >
          <AppIcon name="menu" :size="18" />
        </button>

        <div class="drive-search">
          <AppIcon name="search" :size="15" class="drive-search__icon" />
          <input
            v-model="searchInput"
            type="text"
            class="drive-search__input"
            placeholder="搜索全部文件…"
            aria-label="搜索全部文件"
          />
          <button
            v-if="searchInput"
            type="button"
            class="drive-search__clear"
            aria-label="清空搜索"
            @click="clearSearch"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="drive-topbar__right">
        <div v-if="canUpload" ref="uploadMenuRef" class="popover-anchor">
          <AppButton
            size="sm"
            variant="primary"
            icon="upload"
            class="drive-topbar__btn"
            title="上传文件"
            aria-label="上传文件"
            aria-haspopup="menu"
            :aria-expanded="uploadMenuOpen"
            @click="uploadMenuOpen = !uploadMenuOpen"
          >
            <span class="drive-btn-label">上传</span>
            <AppIcon name="chevronDown" :size="14" class="drive-btn-label" />
          </AppButton>
          <div v-if="uploadMenuOpen" class="dmenu popover-panel" role="menu">
            <button type="button" class="dmenu__item" role="menuitem" @click="pickFiles">
              <AppIcon name="file" :size="15" />
              <span>上传文件</span>
            </button>
            <button type="button" class="dmenu__item" role="menuitem" @click="pickFolder">
              <AppIcon name="folder" :size="15" />
              <span>上传文件夹</span>
            </button>
            <button type="button" class="dmenu__item" role="menuitem" @click="openCloudDownload">
              <AppIcon name="cloudDownload" :size="15" />
              <span>云下载</span>
            </button>
          </div>
        </div>

        <AppButton
          v-if="canUpload"
          size="sm"
          icon="cloudDownload"
          class="drive-topbar__btn drive-cloud-btn"
          title="云下载"
          aria-label="云下载"
          @click="openCloudDownload"
        >
          <span class="drive-btn-label">云下载</span>
          <span
            v-if="cloud.activeCount.value > 0"
            class="drive-cloud-badge"
            :aria-label="`${cloud.activeCount.value} 个云下载进行中`"
          >
            {{ cloud.activeCount.value }}
          </span>
        </AppButton>

        <AppButton
          v-if="canManage"
          size="sm"
          icon="ri-folder-add-line"
          class="drive-topbar__btn"
          title="新建文件夹"
          aria-label="新建文件夹"
          @click="openMkdir"
        >
          <span class="drive-btn-label">新建文件夹</span>
        </AppButton>

        <button
          type="button"
          class="drive-iconbtn"
          :class="{ 'drive-iconbtn--active': inspectorOpen }"
          title="切换详情面板"
          aria-label="切换详情面板"
          :aria-pressed="inspectorOpen"
          @click="inspectorOpen = !inspectorOpen"
        >
          <AppIcon name="info" :size="17" />
        </button>
      </div>
    </header>

    <!-- 二级子栏：面包屑/排序/视图切换 ⇄ 选中操作栏 -->
    <div v-if="selection.length === 0" class="drive-subbar">
      <div class="drive-subbar__left">
        <template v-if="isSearching">
          <button type="button" class="drive-linkbtn" @click="clearSearch">取消搜索筛选</button>
          <span class="drive-subbar__meta">{{ items.length }} 项结果</span>
        </template>
        <AppBreadcrumb v-else :path="currentPath" root-label="全部文件" @navigate="navigateTo" />
      </div>

      <div class="drive-subbar__right">
        <div ref="sortMenuRef" class="popover-anchor">
          <button
            type="button"
            class="drive-sortbtn"
            :title="`排序：${sortLabel}`"
            :aria-label="`排序：${sortLabel}`"
            aria-haspopup="menu"
            :aria-expanded="sortMenuOpen"
            @click="sortMenuOpen = !sortMenuOpen"
          >
            <AppIcon name="ri-arrow-up-down-line" :size="14" />
            <span class="drive-sortbtn__text">{{ sortLabel }}</span>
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
            @click="setViewMode('list')"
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
            @click="setViewMode('grid')"
          >
            <AppIcon name="ri-layout-grid-line" :size="15" />
          </button>
        </div>

        <button
          type="button"
          class="drive-iconbtn"
          title="刷新目录"
          aria-label="刷新目录"
          @click="reloadCurrent"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'is-spinning': isBusyLoading }" />
        </button>
      </div>
    </div>

    <div v-else class="drive-subbar drive-subbar--bulk">
      <div class="drive-subbar__left">
        <label v-if="viewMode === 'grid'" class="drive-checkwrap">
          <input
            type="checkbox"
            :checked="allVisibleSelected"
            :indeterminate.prop="someVisibleSelected"
            aria-label="全选"
            @change="toggleAll"
          />
          <span class="drive-bulk__count">已选 {{ selection.length }} 项</span>
        </label>
        <span v-else class="drive-bulk__count">已选 {{ selection.length }} 项</span>
      </div>

      <div class="drive-subbar__right">
        <AppButton
          v-if="canDownload && selectedHasFiles"
          size="sm"
          variant="ghost"
          icon="download"
          :loading="batchDownloading"
          :disabled="batchDownloading"
          @click="downloadSelected"
        >
          下载文件
        </AppButton>
        <AppButton
          v-if="canManage && singleSelected"
          size="sm"
          variant="ghost"
          icon="edit"
          @click="openRename(singleSelected)"
        >
          重命名项目
        </AppButton>
        <AppButton
          v-if="canManage"
          size="sm"
          variant="ghost"
          icon="move"
          @click="openMove(selectedItems)"
        >
          移动项目
        </AppButton>
        <AppButton
          v-if="singleSelected"
          size="sm"
          variant="ghost"
          icon="info"
          @click="openInspectorFor(singleSelected)"
        >
          查看属性
        </AppButton>
        <AppButton
          v-if="canManage"
          size="sm"
          variant="ghost"
          icon="trash"
          class="drive-bulk__danger"
          @click="openDelete(selectedItems)"
        >
          删除选中
        </AppButton>
        <span class="drive-bulk__sep" />
        <AppButton size="sm" variant="ghost" @click="clearSelection">取消选择</AppButton>
      </div>
    </div>

    <!-- 主工作区：全高画布 + 右侧滑入详情栏 -->
    <div class="drive-body">
      <div class="drive-canvas-wrap ovscroll-layer ovscroll-layer--y">
        <div
          ref="canvasEl"
          class="drive-canvas ovscroll"
          @click="onCanvasClick"
          @contextmenu="onCanvasContextMenu"
        >
          <!-- 初次加载 -->
          <div v-if="isBusyLoading && items.length === 0" class="drive-empty-wrap">
            <span class="spinner" />
            <p class="faint">{{ isSearching ? '正在搜索…' : '正在加载目录…' }}</p>
          </div>

          <!-- 空目录 / 空搜索 -->
          <div v-else-if="items.length === 0" class="drive-empty-wrap">
            <div class="drive-empty__emblem">
              <AppIcon :name="isSearching ? 'search' : 'folder'" :size="28" />
            </div>
            <p class="drive-empty__title">
              {{ isSearching ? '没有找到匹配的文件或文件夹' : '当前目录为空' }}
            </p>
            <p v-if="!isSearching && canUpload" class="drive-empty__hint">
              拖拽文件或文件夹至此上传
            </p>
            <AppButton v-if="isSearching" size="sm" @click="clearSearch">取消搜索筛选</AppButton>
          </div>

          <!-- 列表 / 网格视图 -->
          <FileBrowserList
            v-else
            :items="items"
            :view-mode="viewMode"
            :sort-key="sortKey"
            :sort-asc="sortAsc"
            selectable
            :selected-paths="selectedSet"
            :all-selected="allVisibleSelected"
            :some-selected="someVisibleSelected"
            :menu-active-path="contextMenu?.kind === 'item' ? contextMenu.item.path : null"
            :show-parent-path="isSearching"
            collapse-actions-on-mobile
            @sort="selectSort"
            @toggle-all="toggleAll"
            @toggle-check="toggleCheck"
            @item-click="onItemClick"
            @navigate-parent="navigateTo"
            @item-contextmenu="onItemContextMenu"
          >
            <template #row-actions="{ item }">
              <button
                v-if="item.nodeType === 0 && canPreview"
                type="button"
                class="row-action"
                title="预览文件"
                aria-label="预览文件"
                @click="openPreview(item)"
              >
                <AppIcon name="eye" :size="16" />
              </button>
              <button
                v-if="item.nodeType === 0 && canDownload"
                type="button"
                class="row-action"
                title="下载文件"
                aria-label="下载文件"
                @click="downloadOne(item)"
              >
                <AppIcon name="download" :size="16" />
              </button>
              <button
                v-if="canShare"
                type="button"
                class="row-action"
                title="创建分享"
                aria-label="创建分享"
                @click="openShare(item)"
              >
                <AppIcon name="share" :size="16" />
              </button>
              <button
                type="button"
                class="row-action dmenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openItemButtonMenu(item, $event)"
              >
                <AppIcon name="ri-more-fill" :size="17" />
              </button>
            </template>

            <template #folder-actions="{ item }">
              <button
                type="button"
                class="row-action dfolder__more dmenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openItemButtonMenu(item, $event)"
              >
                <AppIcon name="ri-more-fill" :size="16" />
              </button>
            </template>

            <template #file-actions="{ item }">
              <button
                type="button"
                class="row-action dcard__more dmenu-trigger"
                title="更多操作"
                aria-label="更多操作"
                @click="openItemButtonMenu(item, $event)"
              >
                <AppIcon name="ri-more-fill" :size="16" />
              </button>
            </template>
          </FileBrowserList>
        </div>

        <OverlayScrollTrack :scroll="canvasScroll" />
      </div>

      <FileInspector
        :open="inspectorOpen"
        :node="inspectorNode"
        :current-path="currentPath"
        :folder-stats="stats"
        @close="inspectorOpen = false"
        @preview="openPreview"
        @download="downloadOne"
        @share="openShare"
        @direct-link="openDirectLink"
        @rename="openRename"
        @move="(n) => openMove([n])"
        @delete="(n) => openDelete([n])"
        @blacklisted="reloadCurrent"
      />
    </div>

    <!-- 底部紧凑状态栏 -->
    <footer class="drive-status">
      <span v-if="isSearching">
        共找到 {{ items.length }} 项 · {{ formatBytes(stats.bytes) }}
      </span>
      <span v-else>
        {{ stats.folders }} 个文件夹 · {{ stats.files }} 个文件 · 共 {{ formatBytes(stats.bytes) }}
      </span>
      <span v-if="uploads.activeCount.value > 0" class="badge badge--accent">
        {{ uploads.activeCount.value }} 个上传进行中
      </span>
    </footer>

    <!-- 自绘悬浮右键/操作菜单 -->
    <Teleport to="body">
      <div
        v-if="contextMenu"
        ref="contextMenuEl"
        class="dmenu dmenu--floating"
        role="menu"
        :style="{ top: `${contextMenu.y}px`, left: `${contextMenu.x}px` }"
      >
        <template v-if="contextMenu.kind === 'item'">
          <button
            v-if="contextMenu.item.nodeType === 1"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(openNode)"
          >
            <AppIcon name="folder" :size="15" />
            <span>进入目录</span>
          </button>
          <button
            v-else-if="canPreview"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(openPreview)"
          >
            <AppIcon name="eye" :size="15" />
            <span>预览文件</span>
          </button>
          <button
            v-if="contextMenu.item.nodeType === 0 && canDownload"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(downloadOne)"
          >
            <AppIcon name="download" :size="15" />
            <span>下载文件</span>
          </button>
          <button
            v-if="canShare"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(openShare)"
          >
            <AppIcon name="share" :size="15" />
            <span>创建分享</span>
          </button>
          <button
            v-if="contextMenu.item.nodeType === 0 && canDirectLink"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(openDirectLink)"
          >
            <AppIcon name="link" :size="15" />
            <span>创建直链</span>
          </button>
          <button
            v-if="canManage"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction(openRename)"
          >
            <AppIcon name="edit" :size="15" />
            <span>重命名</span>
          </button>
          <button
            v-if="canManage"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="runMenuItemAction((item) => openMove(targetsForItem(item)))"
          >
            <AppIcon name="move" :size="15" />
            <span>移动到…</span>
          </button>
          <button type="button" class="dmenu__item" role="menuitem" @click="runMenuItemAction(openInspectorFor)">
            <AppIcon name="info" :size="15" />
            <span>查看属性</span>
          </button>
          <template v-if="canManage">
            <hr v-if="canManage || canUpload" class="dmenu__sep" />
            <button
              type="button"
              class="dmenu__item dmenu__item--danger"
              role="menuitem"
              @click="runMenuItemAction((item) => openDelete(targetsForItem(item)))"
            >
              <AppIcon name="trash" :size="15" />
              <span>删除项目</span>
            </button>
          </template>
        </template>

        <template v-else>
          <button
            v-if="canManage"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="openMkdir"
          >
            <AppIcon name="plus" :size="15" />
            <span>新建文件夹</span>
          </button>
          <button
            v-if="canUpload"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="pickFiles"
          >
            <AppIcon name="upload" :size="15" />
            <span>上传文件</span>
          </button>
          <button
            v-if="canUpload"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="pickFolder"
          >
            <AppIcon name="folder" :size="15" />
            <span>上传文件夹</span>
          </button>
          <button
            v-if="canUpload"
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="openCloudDownload"
          >
            <AppIcon name="cloudDownload" :size="15" />
            <span>云下载</span>
          </button>
          <hr v-if="canManage || canUpload" class="dmenu__sep" />
          <button
            type="button"
            class="dmenu__item"
            role="menuitem"
            @click="
              closeContextMenu();
              reloadCurrent();
            "
          >
            <AppIcon name="refresh" :size="15" />
            <span>刷新目录</span>
          </button>
        </template>
      </div>
    </Teleport>

    <!-- 轻量弹窗 -->
    <AppModal
      :open="mkdirOpen"
      title="新建文件夹"
      width="sm"
      :busy="mkdirBusy"
      @close="mkdirOpen = false"
    >
      <form id="mkdir-form" @submit.prevent="doMkdir">
        <FormField label="文件夹名称" required>
          <input
            v-model="mkdirName"
            type="text"
            class="input"
            placeholder="输入文件夹名称"
            autofocus
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="mkdirBusy" @click="mkdirOpen = false">取消</AppButton>
        <AppButton type="submit" form="mkdir-form" variant="primary" :loading="mkdirBusy">
          创建文件夹
        </AppButton>
      </template>
    </AppModal>

    <AppModal
      :open="renameOpen"
      title="重命名"
      width="sm"
      :busy="renameBusy"
      @close="renameOpen = false"
    >
      <form id="rename-form" @submit.prevent="doRename">
        <FormField label="新名称" required>
          <input
            v-model="renameName"
            type="text"
            class="input"
            placeholder="输入新名称"
            autofocus
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="renameBusy" @click="renameOpen = false">取消</AppButton>
        <AppButton type="submit" form="rename-form" variant="primary" :loading="renameBusy">
          保存名称
        </AppButton>
      </template>
    </AppModal>

    <AppModal
      :open="moveOpen"
      :title="`移动 ${moveTargets.length} 项到`"
      :busy="moveBusy"
      @close="moveOpen = false"
    >
      <FolderPicker v-model="moveDest" :blocked-paths="moveBlockedPaths" />
      <template #footer>
        <span class="faint drive__move-dest">
          当前目标：<code class="mono">{{ moveDest }}</code>
        </span>
        <AppButton :disabled="moveBusy" @click="moveOpen = false">取消</AppButton>
        <AppButton variant="primary" :loading="moveBusy" @click="doMove">移动到此处</AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="deleteOpen"
      title="删除项目"
      :message="deleteMessage"
      detail="删除后将移入回收站，仍计入已用空间；保留期内可随时还原，或前往回收站删除以释放空间。"
      confirm-text="删除项目"
      danger
      :busy="deleteBusy"
      @close="deleteOpen = false"
      @confirm="doDelete"
    />

    <FilePreviewModal
      :open="previewOpen"
      :node="previewNode"
      @close="previewOpen = false"
      @download="downloadOne"
    />

    <ShareCreateModal
      :open="shareModalOpen"
      :initial-node="shareTarget"
      @close="shareModalOpen = false"
    />

    <DirectLinkCreateModal
      :open="directLinkModalOpen"
      :initial-node="directLinkTarget"
      @close="directLinkModalOpen = false"
    />

    <CloudDownloadModal
      :open="cloudModalOpen"
      :default-parent-path="cloudDefaultParent"
      @close="cloudModalOpen = false"
      @navigate="onCloudNavigate"
    />
  </div>
</template>

<style scoped>
.drive {
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

.drive__drop-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal);
  background: color-mix(in srgb, var(--c-accent) 14%, rgba(16, 24, 40, 0.35));
  border: 2px dashed var(--c-accent);
  display: flex;
  align-items: center;
  justify-content: center;
  pointer-events: none;
}

.drive__drop-overlay span {
  padding: var(--sp-3) var(--sp-5);
  border-radius: var(--r-pill);
  background: var(--c-surface);
  color: var(--c-accent);
  font-weight: 620;
  box-shadow: var(--shadow-lg);
}

/* ---------------------------------------------------------------- 顶部命令栏 */

.drive-topbar {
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

.drive-topbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.drive-topbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: none;
}

.drive-burger {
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

.drive-burger:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

@media (max-width: 760px) {
  .drive-burger {
    display: inline-flex;
  }
}

.drive-search {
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

.drive-search:hover:not(:focus-within) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.drive-search:focus-within {
  border-color: var(--c-accent);
  background: var(--c-surface);
  box-shadow: none;
}

.drive-search__icon {
  margin-left: var(--sp-2);
  flex: none;
  color: var(--c-text-faint);
  pointer-events: none;
}

.drive-search__input {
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

.drive-search__input::placeholder {
  color: var(--c-text-faint);
}

.drive-search__clear {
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

.drive-search__clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.drive-iconbtn {
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  border: 1px solid transparent;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease, border-color 0.12s ease;
}

.drive-iconbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.drive-iconbtn--active {
  background: var(--c-accent-weak);
  color: var(--c-accent);
  border-color: color-mix(in srgb, var(--c-accent) 35%, transparent);
}

.is-spinning {
  animation: spin 0.8s linear infinite;
}

/* ---------------------------------------------------------------- 二级子栏 */

.drive-subbar {
  min-height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 6px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface);
  flex-wrap: wrap;
}

.drive-subbar--bulk {
  background: var(--c-accent-weak);
}

.drive-subbar__left {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  flex: 1;
}

.drive-subbar__right {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.drive-subbar__meta {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-muted);
}

.drive-linkbtn {
  border: 0;
  background: transparent;
  padding: 2px 6px;
  border-radius: var(--r-sm);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
  cursor: pointer;
}

.drive-linkbtn:hover {
  background: var(--c-accent-weak);
}

.drive-sortbtn {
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

.drive-sortbtn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.view-switch {
  height: var(--control-h-sm);
  display: inline-flex;
  align-items: stretch;
  padding: 2px;
  border-radius: var(--r-sm);
  border: 1px solid var(--c-border);
  background: var(--c-surface-2);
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
  background: var(--c-surface);
  color: var(--c-accent);
  box-shadow: var(--shadow-sm);
}

.drive-checkwrap {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-3);
  cursor: pointer;
}

.drive-bulk__count {
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-accent);
}

.drive-bulk__danger {
  color: var(--c-danger);
}

.drive-bulk__sep {
  width: 1px;
  height: 16px;
  background: var(--c-border-strong);
}

/* ---------------------------------------------------------------- 主工作区画布 */

.drive-body {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
  position: relative;
}

.drive-canvas-wrap {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
}

.drive-canvas {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.drive-empty-wrap {
  flex: 1;
  min-height: 260px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-8) var(--sp-4);
  text-align: center;
}

.drive-empty__emblem {
  width: 58px;
  height: 58px;
  border-radius: 16px;
  border: 1.5px dashed var(--c-border-strong);
  background: var(--c-surface-2);
  color: var(--c-text-faint);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: var(--sp-1);
}

.drive-empty__title {
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
}

.drive-empty__hint {
  font-size: var(--fs-sm);
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 状态栏与菜单 */

.drive-status {
  height: 32px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: 0 var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

.drive-status > span:first-child {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.drive-status > .badge {
  flex: none;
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

.dmenu--floating {
  position: fixed;
  z-index: var(--z-popover);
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

.dmenu__item--danger {
  color: var(--c-danger);
}

.dmenu__item--danger:hover {
  background: var(--c-danger-weak);
}

.dmenu__sep {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: var(--sp-1) 0;
}

.drive__move-dest {
  margin-right: auto;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-xs);
}

.drive-cloud-btn {
  position: relative;
}

.drive-cloud-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 16px;
  height: 16px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-accent);
  color: #fff;
  font-size: 11px;
  font-weight: 620;
  line-height: 1;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 680px) {
  .drive-topbar {
    gap: var(--sp-2);
    padding: 0 var(--sp-3);
  }

  .drive-topbar__btn {
    width: var(--control-h-sm);
    padding: 0;
    gap: 0;
  }

  .drive-topbar__btn .drive-btn-label {
    display: none;
  }

  .drive-cloud-badge {
    position: absolute;
    top: -5px;
    right: -5px;
    min-width: 15px;
    height: 15px;
    padding: 0 4px;
    font-size: 10px;
  }

  .drive-sortbtn__text {
    display: none;
  }
}
</style>
