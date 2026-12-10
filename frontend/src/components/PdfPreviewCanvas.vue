<script lang="ts">
let workerReady = false
</script>

<script setup lang="ts">
import type { PDFDocumentLoadingTask, PDFDocumentProxy, PDFPageProxy, RenderTask } from 'pdfjs-dist'
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useOverlayScroll } from '@/lib/overlayScroll'

const MIN_ZOOM = 0.5
const MAX_ZOOM = 3
const ZOOM_STEP = 0.2
const MAX_RENDERED_CANVASES = 18
const ZOOM_DEBOUNCE_MS = 80

interface PageMeta {
  pageNumber: number
  ratioWidth: number
  ratioHeight: number
}

const props = defineProps<{
  src: string
  title?: string
}>()

const emit = defineEmits<{
  error: [message: string]
  backdropClick: []
}>()

const scrollEl = ref<HTMLElement | null>(null)
const scrollY = useOverlayScroll(scrollEl, 'y')
const scrollX = useOverlayScroll(scrollEl, 'x')

const loading = ref(true)
const pageCount = ref(0)
const currentPage = ref(1)
const zoom = ref(1)
const baseScale = ref(1)
const pages = ref<PageMeta[]>([])

const pageEls = new Map<number, HTMLElement>()
const canvasEls = new Map<number, HTMLCanvasElement>()
const renderTasks = new Map<number, RenderTask>()
const pageEpochs = new Map<number, number>()
const activeCanvasRenders = new Map<number, Promise<void>>()
const renderedScale = new Map<number, number>()
const visiblePages = new Set<number>()

let loadingTask: PDFDocumentLoadingTask | null = null
let pdfDoc: PDFDocumentProxy | null = null
let observer: IntersectionObserver | null = null
let resizeObserver: ResizeObserver | null = null
let disposed = false
let loadSeq = 0
let scrollRafId = 0
let zoomTimer = 0
let firstPageWidth = 0
let lastHostWidth = 0

function computeFitBaseScale(hostWidth: number, pageWidth: number): number {
  const hPad = hostWidth <= 640 ? 16 : 32
  const fitWidth = Math.min(Math.max(200, hostWidth - hPad), 1080)
  return Math.min(1.65, Math.max(0.2, fitWidth / pageWidth))
}

function setPageEl(pageNumber: number, el: unknown): void {
  if (el instanceof HTMLElement) {
    pageEls.set(pageNumber, el)
    observer?.observe(el)
  } else {
    const prev = pageEls.get(pageNumber)
    if (prev) observer?.unobserve(prev)
    pageEls.delete(pageNumber)
  }
}

function setCanvasEl(pageNumber: number, el: unknown): void {
  if (el instanceof HTMLCanvasElement) {
    canvasEls.set(pageNumber, el)
  } else {
    canvasEls.delete(pageNumber)
  }
}

function pageDisplaySize(meta: PageMeta): { width: number; height: number } {
  const scale = baseScale.value * zoom.value
  return {
    width: Math.max(120, Math.round(meta.ratioWidth * scale)),
    height: Math.max(120, Math.round(meta.ratioHeight * scale)),
  }
}

function evictDistantCanvases(): void {
  if (renderedScale.size <= MAX_RENDERED_CANVASES) return
  const anchor = currentPage.value
  const candidates: number[] = []
  for (const num of renderedScale.keys()) {
    if (visiblePages.has(num) || renderTasks.has(num)) continue
    candidates.push(num)
  }
  candidates.sort((a, b) => Math.abs(b - anchor) - Math.abs(a - anchor))
  let excess = renderedScale.size - MAX_RENDERED_CANVASES
  for (const num of candidates) {
    if (excess <= 0) break
    const canvas = canvasEls.get(num)
    if (canvas) {
      canvas.width = 0
      canvas.height = 0
    }
    renderedScale.delete(num)
    excess--
  }
}
function cancelAllRenders(): void {
  for (const task of renderTasks.values()) {
    try {
      task.cancel()
    } catch {
      // 忽略已取消任务
    }
  }
  renderTasks.clear()
}

function cleanupPdf(): void {
  loadSeq++
  if (scrollRafId) {
    cancelAnimationFrame(scrollRafId)
    scrollRafId = 0
  }
  if (zoomTimer) {
    window.clearTimeout(zoomTimer)
    zoomTimer = 0
  }
  cancelAllRenders()
  observer?.disconnect()
  observer = null
  visiblePages.clear()
  renderedScale.clear()
  pageEpochs.clear()
  activeCanvasRenders.clear()
  pageEls.clear()
  canvasEls.clear()
  firstPageWidth = 0
  if (loadingTask) {
    const task = loadingTask
    loadingTask = null
    void task.destroy().catch(() => {})
  }
  if (pdfDoc) {
    const doc = pdfDoc
    pdfDoc = null
    void doc.cleanup().catch(() => {})
  }
}

async function renderPage(pageNumber: number, seq: number): Promise<void> {
  const doc = pdfDoc
  const canvas = canvasEls.get(pageNumber)
  if (!doc || !canvas || disposed || seq !== loadSeq) return

  const scale = baseScale.value * zoom.value
  if (renderedScale.get(pageNumber) === scale && !renderTasks.has(pageNumber) && !activeCanvasRenders.has(pageNumber)) {
    return
  }

  const epoch = (pageEpochs.get(pageNumber) ?? 0) + 1
  pageEpochs.set(pageNumber, epoch)

  const prevTask = renderTasks.get(pageNumber)
  if (prevTask) {
    try {
      prevTask.cancel()
    } catch {
      // 忽略取消异常
    }
    renderTasks.delete(pageNumber)
  }

  const prevActive = activeCanvasRenders.get(pageNumber)
  if (prevActive) {
    await prevActive.catch(() => {})
    if (disposed || seq !== loadSeq || pageEpochs.get(pageNumber) !== epoch) return
  }

  let page: PDFPageProxy
  try {
    page = await doc.getPage(pageNumber)
  } catch {
    return
  }
  if (disposed || seq !== loadSeq || pageEpochs.get(pageNumber) !== epoch) return

  const activeCanvas = canvasEls.get(pageNumber)
  if (!activeCanvas) return

  const baseViewport = page.getViewport({ scale: 1 })
  const meta = pages.value[pageNumber - 1]
  if (
    meta &&
    (Math.abs(meta.ratioWidth - baseViewport.width) > 0.5 ||
      Math.abs(meta.ratioHeight - baseViewport.height) > 0.5)
  ) {
    meta.ratioWidth = baseViewport.width
    meta.ratioHeight = baseViewport.height
  }

  const viewport = page.getViewport({ scale })
  const outputScale = Math.min(window.devicePixelRatio || 1, 2)
  activeCanvas.width = Math.max(1, Math.floor(viewport.width * outputScale))
  activeCanvas.height = Math.max(1, Math.floor(viewport.height * outputScale))
  activeCanvas.style.width = `${Math.floor(viewport.width)}px`
  activeCanvas.style.height = `${Math.floor(viewport.height)}px`

  const transform = outputScale !== 1 ? [outputScale, 0, 0, outputScale, 0, 0] : undefined
  const task = page.render({
    canvas: activeCanvas,
    viewport,
    transform,
  })
  renderTasks.set(pageNumber, task)

  const runPromise = (async () => {
    try {
      await task.promise
      if (!disposed && seq === loadSeq && pageEpochs.get(pageNumber) === epoch) {
        renderedScale.set(pageNumber, scale)
        evictDistantCanvases()
      }
    } catch (err) {
      const name = err && typeof err === 'object' && 'name' in err ? String((err as { name: unknown }).name) : ''
      if (name !== 'RenderingCancelledException') {
        if (!disposed && seq === loadSeq && pageEpochs.get(pageNumber) === epoch) {
          emit('error', err instanceof Error ? err.message : 'PDF 页面渲染失败')
        }
      }
    } finally {
      if (renderTasks.get(pageNumber) === task) {
        renderTasks.delete(pageNumber)
      }
    }
  })()

  activeCanvasRenders.set(pageNumber, runPromise)
  try {
    await runPromise
  } finally {
    if (activeCanvasRenders.get(pageNumber) === runPromise) {
      activeCanvasRenders.delete(pageNumber)
    }
  }
}

function setupObserver(seq: number): void {
  observer?.disconnect()
  const root = scrollEl.value
  if (!root) return
  observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        const rawNum = (entry.target as HTMLElement).dataset.page
        const num = Number(rawNum)
        if (!num) continue
        if (entry.isIntersecting) {
          visiblePages.add(num)
          void renderPage(num, seq)
        } else {
          visiblePages.delete(num)
          const pending = renderTasks.get(num)
          if (pending) {
            try {
              pending.cancel()
            } catch {
              // 忽略取消异常
            }
            renderTasks.delete(num)
          }
        }
      }
    },
    { root, rootMargin: '420px 0px' },
  )
  for (const el of pageEls.values()) {
    observer.observe(el)
  }
}

function updateCurrentPageOnScroll(): void {
  if (scrollRafId) return
  scrollRafId = requestAnimationFrame(() => {
    scrollRafId = 0
    const root = scrollEl.value
    if (!root || pages.value.length === 0) return
    const rootRect = root.getBoundingClientRect()
    const probeY = rootRect.top + Math.min(rootRect.height * 0.35, 220)
    const candidates = visiblePages.size > 0 ? visiblePages : pageEls.keys()
    let best = currentPage.value
    let bestDist = Infinity
    for (const num of candidates) {
      const el = pageEls.get(num)
      if (!el) continue
      const rect = el.getBoundingClientRect()
      if (rect.top <= probeY && rect.bottom >= probeY) {
        currentPage.value = num
        return
      }
      const dist = Math.min(Math.abs(rect.top - probeY), Math.abs(rect.bottom - probeY))
      if (dist < bestDist) {
        bestDist = dist
        best = num
      }
    }
    currentPage.value = best
  })
}

async function loadPdf(): Promise<void> {
  cleanupPdf()
  const seq = loadSeq
  loading.value = true
  pageCount.value = 0
  currentPage.value = 1
  zoom.value = 1
  pages.value = []

  if (!props.src) return

  try {
    const [pdfjs, workerMod] = await Promise.all([
      import('pdfjs-dist'),
      workerReady ? Promise.resolve(null) : import('pdfjs-dist/build/pdf.worker.min.mjs?url'),
    ])
    if (disposed || seq !== loadSeq) return

    if (!workerReady && workerMod?.default) {
      pdfjs.GlobalWorkerOptions.workerSrc = workerMod.default
      workerReady = true
    }

    const task = pdfjs.getDocument({
      url: props.src,
      cMapUrl: '/pdfjs/cmaps/',
      cMapPacked: true,
      standardFontDataUrl: '/pdfjs/standard_fonts/',
      withCredentials: true,
      rangeChunkSize: 1024 * 1024,
      disableAutoFetch: true,
    })
    loadingTask = task
    const doc = await task.promise
    if (disposed || seq !== loadSeq) {
      void doc.cleanup().catch(() => {})
      return
    }
    pdfDoc = doc
    pageCount.value = doc.numPages

    const firstPage = await doc.getPage(1)
    if (disposed || seq !== loadSeq) return
    const vp1 = firstPage.getViewport({ scale: 1 })
    firstPageWidth = vp1.width
    const hostWidth = scrollEl.value?.clientWidth || Math.min(window.innerWidth * 0.88, 960)
    lastHostWidth = hostWidth
    baseScale.value = computeFitBaseScale(hostWidth, vp1.width)

    pages.value = Array.from({ length: doc.numPages }, (_, i) => ({
      pageNumber: i + 1,
      ratioWidth: vp1.width,
      ratioHeight: vp1.height,
    }))

    loading.value = false
    await nextTick()
    if (disposed || seq !== loadSeq) return
    setupObserver(seq)
    for (let i = 1; i <= Math.min(2, doc.numPages); i++) {
      if (!visiblePages.has(i)) {
        visiblePages.add(i)
        void renderPage(i, seq)
      }
    }
  } catch (err) {
    if (disposed || seq !== loadSeq) return
    const name = err && typeof err === 'object' && 'name' in err ? String((err as { name: unknown }).name) : ''
    if (name === 'AbortException' || name === 'RenderingCancelledException') return
    loading.value = false
    emit('error', err instanceof Error ? err.message : 'PDF 加载失败')
  }
}

function rerenderVisible(): void {
  const seq = loadSeq
  cancelAllRenders()
  for (const [num, canvas] of canvasEls) {
    if (!visiblePages.has(num)) {
      canvas.width = 0
      canvas.height = 0
    }
  }
  renderedScale.clear()
  const targets = visiblePages.size > 0 ? [...visiblePages] : [currentPage.value]
  for (const num of targets) {
    void renderPage(num, seq)
  }
}

function scheduleRerenderVisible(): void {
  if (zoomTimer) {
    window.clearTimeout(zoomTimer)
  }
  zoomTimer = window.setTimeout(() => {
    zoomTimer = 0
    rerenderVisible()
  }, ZOOM_DEBOUNCE_MS)
}

function adjustZoom(delta: number): void {
  const next = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, Number((zoom.value + delta).toFixed(2))))
  if (next === zoom.value) return
  zoom.value = next
  scheduleRerenderVisible()
}

function resetZoom(): void {
  if (zoom.value === 1) return
  zoom.value = 1
  scheduleRerenderVisible()
}

function jumpToPage(pageNumber: number): void {
  const clamped = Math.min(pageCount.value, Math.max(1, pageNumber))
  const el = pageEls.get(clamped)
  if (!el) return
  currentPage.value = clamped
  el.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

function prevPage(): void {
  jumpToPage(currentPage.value - 1)
}

function nextPage(): void {
  jumpToPage(currentPage.value + 1)
}

watch(
  () => props.src,
  () => {
    void loadPdf()
  },
  { immediate: true, flush: 'post' },
)

watch(
  scrollEl,
  (el, _prev, onCleanup) => {
    if (!el || typeof ResizeObserver === 'undefined') return
    resizeObserver?.disconnect()
    resizeObserver = new ResizeObserver(() => {
      if (el.clientWidth <= 0 || Math.abs(el.clientWidth - lastHostWidth) <= 4) return
      lastHostWidth = el.clientWidth
      if (!pdfDoc || firstPageWidth <= 0) return
      const nextBase = computeFitBaseScale(el.clientWidth, firstPageWidth)
      if (Math.abs(nextBase - baseScale.value) <= 0.005) return
      const maxScrollY = Math.max(0, el.scrollHeight - el.clientHeight)
      const ratioY = maxScrollY > 0 ? el.scrollTop / maxScrollY : 0
      baseScale.value = nextBase
      void nextTick(() => {
        el.scrollTop = Math.round(ratioY * Math.max(0, el.scrollHeight - el.clientHeight))
        if (zoom.value <= 1) {
          el.scrollLeft = 0
        }
      })
      scheduleRerenderVisible()
    })
    resizeObserver.observe(el)
    onCleanup(() => {
      resizeObserver?.disconnect()
      resizeObserver = null
    })
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
  resizeObserver?.disconnect()
  resizeObserver = null
  cleanupPdf()
})
</script>

<template>
  <div class="pdf-viewer ovscroll-layer">
    <div
      ref="scrollEl"
      class="pdf-viewer__scroll ovscroll"
      @scroll="updateCurrentPageOnScroll"
      @click.self="emit('backdropClick')"
    >
      <div v-if="loading" class="pdf-viewer__loading" role="status">
        <span class="spinner pdf-viewer__spinner" />
        <p>正在加载 PDF…</p>
      </div>
      <div
        v-else
        class="pdf-viewer__list"
        @click.self="emit('backdropClick')"
      >
        <div
          v-for="p in pages"
          :key="p.pageNumber"
          :ref="(el) => setPageEl(p.pageNumber, el)"
          :data-page="p.pageNumber"
          class="pdf-page"
          :style="{
            width: `${pageDisplaySize(p).width}px`,
            height: `${pageDisplaySize(p).height}px`,
          }"
        >
          <canvas
            :ref="(el) => setCanvasEl(p.pageNumber, el)"
            class="pdf-page__canvas"
            :aria-label="`${title || 'PDF'} 第 ${p.pageNumber} 页`"
          />
        </div>
      </div>
    </div>

    <OverlayScrollTrack :scroll="scrollY" class="pdf-ovtrack" />
    <OverlayScrollTrack :scroll="scrollX" class="pdf-ovtrack" />

    <div v-if="!loading && pageCount > 0" class="pdf-viewer__bar" role="toolbar" aria-label="PDF 翻页与缩放">
      <button
        type="button"
        class="pdf-pill-btn"
        title="上一页"
        aria-label="上一页"
        :disabled="currentPage <= 1"
        @click="prevPage"
      >
        <AppIcon name="chevronLeft" :size="16" />
      </button>
      <span class="pdf-viewer__page">{{ currentPage }} / {{ pageCount }}</span>
      <button
        type="button"
        class="pdf-pill-btn"
        title="下一页"
        aria-label="下一页"
        :disabled="currentPage >= pageCount"
        @click="nextPage"
      >
        <AppIcon name="chevronRight" :size="16" />
      </button>
      <span class="pdf-viewer__sep" aria-hidden="true" />
      <button
        type="button"
        class="pdf-pill-btn"
        title="缩小"
        aria-label="缩小"
        :disabled="zoom <= MIN_ZOOM"
        @click="adjustZoom(-ZOOM_STEP)"
      >
        <AppIcon name="minus" :size="15" />
      </button>
      <button
        type="button"
        class="pdf-pill-btn pdf-pill-btn--label"
        title="还原默认缩放"
        @click="resetZoom"
      >
        {{ Math.round(zoom * 100) }}%
      </button>
      <button
        type="button"
        class="pdf-pill-btn"
        title="放大"
        aria-label="放大"
        :disabled="zoom >= MAX_ZOOM"
        @click="adjustZoom(ZOOM_STEP)"
      >
        <AppIcon name="plus" :size="15" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.pdf-viewer {
  position: relative;
  width: 100%;
  height: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.pdf-viewer__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
  display: flex;
  flex-direction: column;
}

.pdf-viewer__loading {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
  color: rgba(243, 245, 248, 0.78);
  font-size: var(--fs-sm);
}

.pdf-viewer__spinner {
  border-color: rgba(255, 255, 255, 0.22);
  border-top-color: #ffffff;
}

.pdf-viewer__list {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-4);
  padding: var(--sp-2) var(--sp-4) 76px;
  min-width: max-content;
  margin: 0 auto;
}

.pdf-page {
  position: relative;
  flex: none;
  border-radius: 4px;
  background: #ffffff;
  box-shadow: 0 12px 36px rgba(0, 0, 0, 0.42);
  overflow: hidden;
}

.pdf-page__canvas {
  display: block;
  width: 100% !important;
  height: 100% !important;
}

.pdf-ovtrack :deep(.ovscroll__thumb) {
  background: rgba(255, 255, 255, 0.48);
}

.pdf-ovtrack :deep(.ovscroll__thumb:hover) {
  background: rgba(255, 255, 255, 0.75);
}

.pdf-viewer__bar {
  position: absolute;
  left: 50%;
  bottom: calc(var(--sp-3) + env(safe-area-inset-bottom, 0px));
  transform: translateX(-50%);
  z-index: 5;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 4px 6px;
  border: 1px solid rgba(255, 255, 255, 0.16);
  border-radius: var(--r-pill);
  background: rgba(20, 24, 31, 0.86);
  backdrop-filter: blur(12px);
  box-shadow: 0 8px 28px rgba(0, 0, 0, 0.42);
  color: #f3f5f8;
}

.pdf-pill-btn {
  height: 30px;
  min-width: 30px;
  padding: 0 var(--sp-2);
  border: 1px solid transparent;
  border-radius: var(--r-pill);
  background: transparent;
  color: #f3f5f8;
  font-size: var(--fs-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, border-color 0.12s ease, opacity 0.12s ease;
}

.pdf-pill-btn:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.14);
}

.pdf-pill-btn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.pdf-pill-btn:focus-visible {
  outline: none;
  box-shadow: none;
  border-color: var(--c-accent);
}

.pdf-pill-btn--label {
  min-width: 50px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.pdf-viewer__page {
  min-width: 56px;
  padding: 0 var(--sp-2);
  text-align: center;
  font-size: var(--fs-xs);
  font-weight: 560;
  font-variant-numeric: tabular-nums;
  color: #f3f5f8;
  user-select: none;
}

.pdf-viewer__sep {
  width: 1px;
  height: 14px;
  margin: 0 2px;
  background: rgba(255, 255, 255, 0.18);
}

@media (max-width: 640px) {
  .pdf-viewer__list {
    padding: var(--sp-1) var(--sp-2) 72px;
    gap: var(--sp-3);
  }
}
</style>
