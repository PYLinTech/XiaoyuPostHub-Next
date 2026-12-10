<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { downloadBlob } from '@/delivery/client'
import { toArrayBufferBytes } from '@/lib/binary'
import { extensionOf } from '@/lib/filekind'
import { formatBytes } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { readTarEntries } from '@/lib/tarReader'
import { readZipDirectory } from '@/lib/zipDirectory'

const INITIAL_VISIBLE_ITEMS = 300
const VISIBLE_ITEM_STEP = 500

interface ArchiveItem {
  path: string
  name: string
  size: number
  isDir: boolean
  extract: () => Promise<Blob>
}

interface ArchiveCloser {
  close(): Promise<void>
}

const props = defineProps<{
  buffer: ArrayBuffer
  fileName: string
}>()

const emit = defineEmits<{
  error: [message: string]
}>()

const scrollEl = ref<HTMLElement | null>(null)
const scrollY = useOverlayScroll(scrollEl, 'y')

const loading = ref(true)
const query = ref('')
const items = shallowRef<ArchiveItem[]>([])
const visibleLimit = ref(INITIAL_VISIBLE_ITEMS)
const extractingPath = ref('')

let activeArchive: ArchiveCloser | null = null
let loadSeq = 0
let disposed = false

function cleanupArchive(): void {
  if (activeArchive) {
    const target = activeArchive
    activeArchive = null
    void target.close().catch(() => {})
  }
}

const filteredItems = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter((item) => item.path.toLowerCase().includes(q))
})

const displayedItems = computed(() => filteredItems.value.slice(0, visibleLimit.value))
const hasMoreItems = computed(() => filteredItems.value.length > visibleLimit.value)

const archiveStats = computed(() => {
  let fileCount = 0
  let totalBytes = 0
  for (const item of items.value) {
    if (!item.isDir) {
      fileCount++
      totalBytes += item.size
    }
  }
  return { fileCount, totalBytes }
})

const fileCount = computed(() => archiveStats.value.fileCount)
const totalBytes = computed(() => archiveStats.value.totalBytes)

watch(query, () => {
  visibleLimit.value = INITIAL_VISIBLE_ITEMS
})

function loadMoreItems(): void {
  visibleLimit.value = Math.min(filteredItems.value.length, visibleLimit.value + VISIBLE_ITEM_STEP)
}

function onArchiveScroll(): void {
  const el = scrollEl.value
  if (!el || !hasMoreItems.value) return
  if (el.scrollHeight - el.scrollTop - el.clientHeight < 240) {
    loadMoreItems()
  }
}

async function gunzipOffMainThread(raw: Uint8Array): Promise<Uint8Array> {
  if (typeof DecompressionStream !== 'undefined') {
    try {
      const ds = new DecompressionStream('gzip')
      const stream = new Blob([toArrayBufferBytes(raw)]).stream().pipeThrough(ds)
      const ab = await new Response(stream).arrayBuffer()
      return new Uint8Array(ab)
    } catch {
      // 浏览器不支持或流式解压失败时回退到 fflate
    }
  }
  const { gunzipSync } = await import('fflate')
  return gunzipSync(raw)
}

function itemDisplayName(path: string): string {
  const parts = path.split('/').filter(Boolean)
  return parts.at(-1) || path
}

async function parseArchive(): Promise<void> {
  const seq = ++loadSeq
  cleanupArchive()
    loading.value = true
    query.value = ''
    visibleLimit.value = INITIAL_VISIBLE_ITEMS
    items.value = []

  try {
    const lower = props.fileName.toLowerCase()
    const ext = extensionOf(props.fileName)
    const raw = new Uint8Array(props.buffer)

    if (ext === 'zip') {
      const { unzipSync } = await import('fflate')
      if (disposed || seq !== loadSeq) return
      const dirEntries = readZipDirectory(raw)
      if (dirEntries) {
        items.value = dirEntries
          .map((entry) => ({
            path: entry.path,
            name: itemDisplayName(entry.path),
            size: entry.size,
            isDir: entry.isDir,
            extract: async () => {
              const extracted = unzipSync(raw, {
                filter: (file) => file.name === entry.rawPath,
              })
              const data = extracted[entry.rawPath]
              if (!data) {
                throw new Error('未能从压缩包中提取该条目')
              }
              return new Blob([toArrayBufferBytes(data)], { type: 'application/octet-stream' })
            },
          }))
          .sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.path.localeCompare(b.path, 'zh-CN'))
        loading.value = false
        return
      }

      const map = unzipSync(raw)
      items.value = Object.entries(map)
        .map(([path, data]) => {
          const clean = path.replace(/^\/+/, '').replace(/\/+$/, '')
          const isDir = path.endsWith('/')
          return {
            path: clean || path,
            name: itemDisplayName(clean || path),
            size: isDir ? 0 : data.byteLength,
            isDir,
            extract: async () => new Blob([toArrayBufferBytes(data)], { type: 'application/octet-stream' }),
          }
        })
        .sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.path.localeCompare(b.path, 'zh-CN'))
      loading.value = false
      return
    }

    if (lower.endsWith('.tar.gz') || ext === 'tgz' || ext === 'tar') {
      let tarBytes: Uint8Array = raw
      if (lower.endsWith('.tar.gz') || ext === 'tgz') {
        tarBytes = await gunzipOffMainThread(raw)
        if (disposed || seq !== loadSeq) return
      }
      const parsed = readTarEntries(tarBytes)
      items.value = parsed
        .map((entry) => ({
          path: entry.path,
          name: itemDisplayName(entry.path),
          size: entry.size,
          isDir: entry.isDir,
          extract: async () => new Blob([toArrayBufferBytes(entry.data)], { type: 'application/octet-stream' }),
        }))
        .sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.path.localeCompare(b.path, 'zh-CN'))
      loading.value = false
      return
    }

    if (ext === 'gz') {
      const plain = await gunzipOffMainThread(raw)
      if (disposed || seq !== loadSeq) return
      const innerName = props.fileName.replace(/\.gz$/i, '') || 'extracted'
      items.value = [
        {
          path: innerName,
          name: innerName,
          size: plain.byteLength,
          isDir: false,
          extract: async () => new Blob([toArrayBufferBytes(plain)], { type: 'application/octet-stream' }),
        },
      ]
      loading.value = false
      return
    }

    // .rar / .7z / .bz2 / .xz / .tar.bz2 / .tar.xz 统一走 libarchive.js WASM
    const { Archive } = await import('libarchive.js')
    if (disposed || seq !== loadSeq) return
    Archive.init({ workerUrl: '/libarchive/worker-bundle.js' })
    const reader = await Archive.open(new File([props.buffer], props.fileName))
    if (disposed || seq !== loadSeq) {
      void reader.close().catch(() => {})
      return
    }
    activeArchive = reader
    if (await reader.hasEncryptedData()) {
      throw new Error('该压缩包包含加密条目，暂不支持在线预览，请下载后解压')
    }
    const entries = await reader.getFilesArray()
    if (disposed || seq !== loadSeq) return
    items.value = entries
      .map((entry) => {
        const fileRef = entry.file
        const fullPath = `${entry.path || ''}${fileRef?.name || ''}`.replace(/^\/+/, '')
        const isDir = !fileRef || typeof (fileRef as unknown as { extract?: unknown }).extract !== 'function'
        return {
          path: fullPath,
          name: fileRef?.name || itemDisplayName(fullPath),
          size: typeof fileRef?.size === 'number' ? fileRef.size : 0,
          isDir,
          extract: async () => {
            const extracted = await (fileRef as unknown as { extract(): Promise<File> }).extract()
            return extracted
          },
        }
      })
      .sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.path.localeCompare(b.path, 'zh-CN'))
    loading.value = false
  } catch (err) {
    cleanupArchive()
    if (disposed || seq !== loadSeq) return
    loading.value = false
    emit('error', err instanceof Error ? err.message : '压缩包解析失败')
  }
}

async function downloadEntry(item: ArchiveItem): Promise<void> {
  if (item.isDir || extractingPath.value) return
  extractingPath.value = item.path
  try {
    const blob = await item.extract()
    downloadBlob(blob, item.name || 'file')
  } catch (err) {
    emit('error', err instanceof Error ? err.message : '提取压缩包条目失败')
  } finally {
    extractingPath.value = ''
  }
}

watch(
  () => [props.buffer, props.fileName] as const,
  () => {
    void parseArchive()
  },
  { immediate: true, flush: 'post' },
)

onBeforeUnmount(() => {
  disposed = true
  loadSeq++
  cleanupArchive()
})
</script>

<template>
  <div class="archive-sheet">
    <div class="archive-sheet__head">
      <div class="archive-sheet__stats">
        <span>共 {{ fileCount }} 个文件</span>
        <span class="faint"> · 解压后 {{ formatBytes(totalBytes) }}</span>
      </div>
      <div class="archive-sheet__search">
        <AppIcon name="search" :size="14" class="archive-sheet__search-icon" />
        <input
          v-model="query"
          type="search"
          class="archive-sheet__input"
          placeholder="搜索包内路径…"
          aria-label="搜索包内文件"
        />
      </div>
    </div>

    <div class="archive-sheet__body ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="archive-sheet__scroll ovscroll" @scroll="onArchiveScroll">
        <div v-if="loading" class="archive-sheet__state" role="status">
          <span class="spinner" />
          <p class="muted">正在读取压缩包目录…</p>
        </div>
        <div v-else-if="filteredItems.length === 0" class="archive-sheet__state">
          <AppEmpty icon="info" :title="items.length === 0 ? '压缩包为空' : '没有匹配的条目'" />
        </div>
        <div v-else class="archive-list">
          <div v-for="item in displayedItems" :key="item.path" class="archive-row">
            <FileKindIcon :name="item.name" :is-folder="item.isDir" :size="18" />
            <span class="archive-row__path" :title="item.path">{{ item.path }}</span>
            <span class="faint archive-row__size">
              {{ item.isDir ? '目录' : formatBytes(item.size) }}
            </span>
            <button
              v-if="!item.isDir"
              type="button"
              class="archive-row__btn"
              :disabled="extractingPath === item.path"
              title="提取并下载该文件"
              @click="downloadEntry(item)"
            >
              <AppIcon name="download" :size="14" />
              <span>{{ extractingPath === item.path ? '提取中' : '提取' }}</span>
            </button>
          </div>
          <div v-if="hasMoreItems" class="archive-more">
            <button type="button" class="archive-row__btn" @click="loadMoreItems">
              加载更多条目（已显示 {{ displayedItems.length }} / {{ filteredItems.length }}）
            </button>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollY" />
    </div>
  </div>
</template>

<style scoped>
.archive-sheet {
  position: relative;
  width: 100%;
  max-width: 960px;
  height: 100%;
  max-height: 100%;
  min-width: 0;
  min-height: 0;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.archive-sheet__head {
  min-height: 46px;
  flex: none;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2) var(--sp-3);
  padding: var(--sp-2) var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
}

.archive-sheet__stats {
  font-size: var(--fs-xs);
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.archive-sheet__search {
  position: relative;
  flex: 0 1 240px;
  min-width: 140px;
  width: min(240px, 100%);
  display: flex;
  align-items: center;
}

.archive-sheet__search-icon {
  position: absolute;
  left: 9px;
  color: var(--c-text-faint);
  pointer-events: none;
}

.archive-sheet__input {
  width: 100%;
  height: var(--control-h-sm);
  padding: 0 var(--sp-2) 0 28px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-xs);
}

.archive-sheet__input:focus {
  outline: none;
  box-shadow: none;
  border-color: var(--c-accent);
}

.archive-sheet__body {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

.archive-sheet__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
}

.archive-sheet__state {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
  padding: var(--sp-6);
}

.archive-list {
  display: flex;
  flex-direction: column;
}

.archive-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 9px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
}

.archive-row:hover {
  background: var(--c-hover);
}

.archive-row__path {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-sm);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.archive-row__size {
  flex: none;
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.archive-row__btn {
  flex: none;
  height: 26px;
  padding: 0 var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-xs);
  display: inline-flex;
  align-items: center;
  gap: 4px;
  cursor: pointer;
}

.archive-row__btn:hover:not(:disabled) {
  background: var(--c-hover);
  border-color: var(--c-border-strong);
}

.archive-row__btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.archive-more {
  display: flex;
  justify-content: center;
  padding: var(--sp-3) var(--sp-4);
}
</style>
