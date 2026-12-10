<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { extractLegacyPptSlides, type LegacyPptSlide } from '@/lib/legacyOffice'
import { useOverlayScroll } from '@/lib/overlayScroll'

const CANONICAL_WIDTH = 1024
const CANONICAL_HEIGHT = 576

const props = defineProps<{
  kind: 'pptx' | 'ppt'
  buffer: ArrayBuffer
}>()

const emit = defineEmits<{
  error: [message: string]
}>()

const scrollEl = ref<HTMLElement | null>(null)
const hostEl = ref<HTMLElement | null>(null)
const scrollY = useOverlayScroll(scrollEl, 'y')
const scrollX = useOverlayScroll(scrollEl, 'x')

const loading = ref(true)
const slides = ref<LegacyPptSlide[]>([])
const containerWidth = ref(0)
const naturalWidth = ref(CANONICAL_WIDTH)
const naturalHeight = ref(CANONICAL_HEIGHT)

let activePreviewer: { destroy(): void } | null = null
let loadSeq = 0
let disposed = false
let scrollResizeObserver: ResizeObserver | null = null
let hostResizeObserver: ResizeObserver | null = null

function measureHost(): void {
  const host = hostEl.value
  if (!host) return
  const wrapper = host.querySelector<HTMLElement>('.pptx-preview-wrapper')
  naturalWidth.value = Math.max(CANONICAL_WIDTH, wrapper?.offsetWidth || host.scrollWidth || CANONICAL_WIDTH)
  naturalHeight.value = Math.max(CANONICAL_HEIGHT, host.scrollHeight || CANONICAL_HEIGHT)
}

const slideScale = computed(() => {
  const cw = containerWidth.value
  const nw = naturalWidth.value || CANONICAL_WIDTH
  if (cw <= 0 || nw <= 0) return 1
  const hPad = cw <= 640 ? 16 : 32
  const avail = Math.max(220, cw - hPad)
  return Math.min(1, avail / nw)
})

const scalerStyle = computed(() => ({
  width: `${Math.round(naturalWidth.value * slideScale.value)}px`,
  height: `${Math.round(naturalHeight.value * slideScale.value)}px`,
}))

const hostStyle = computed(() => ({
  width: `${naturalWidth.value}px`,
  transform: slideScale.value === 1 ? 'none' : `scale(${slideScale.value})`,
  transformOrigin: 'top left',
}))

function cleanupPreviewer(): void {
  if (activePreviewer) {
    try {
      activePreviewer.destroy()
    } catch {
      // 忽略销毁异常
    }
    activePreviewer = null
  }
  if (hostEl.value) {
    hostEl.value.innerHTML = ''
  }
}

async function renderPresentation(): Promise<void> {
  const seq = ++loadSeq
  cleanupPreviewer()
  slides.value = []
  loading.value = true

  try {
    if (props.kind === 'ppt') {
      const parsed = await extractLegacyPptSlides(props.buffer)
      if (disposed || seq !== loadSeq) return
      slides.value = parsed
      loading.value = false
      return
    }

    await nextTick()
    if (disposed || seq !== loadSeq || !hostEl.value) return

    const { init } = await import('pptx-preview')
    if (disposed || seq !== loadSeq || !hostEl.value) return

    const previewer = init(hostEl.value, {
      width: CANONICAL_WIDTH,
      height: CANONICAL_HEIGHT,
      mode: 'list',
    })
    activePreviewer = previewer
    await previewer.preview(props.buffer)
    if (disposed || seq !== loadSeq) return

    for (const img of hostEl.value.querySelectorAll('img')) {
      img.loading = 'lazy'
      img.decoding = 'async'
    }
    loading.value = false
    await nextTick()
    if (disposed || seq !== loadSeq) return
    containerWidth.value = scrollEl.value?.clientWidth || 0
    measureHost()
  } catch (err) {
    cleanupPreviewer()
    if (disposed || seq !== loadSeq) return
    loading.value = false
    emit('error', err instanceof Error ? err.message : '演示文稿解析失败')
  }
}

watch(
  () => [props.kind, props.buffer] as const,
  () => {
    void renderPresentation()
  },
  { immediate: true, flush: 'post' },
)

watch(
  scrollEl,
  (el, _prev, onCleanup) => {
    if (!el || typeof ResizeObserver === 'undefined') return
    scrollResizeObserver?.disconnect()
    scrollResizeObserver = new ResizeObserver(() => {
      containerWidth.value = el.clientWidth
    })
    scrollResizeObserver.observe(el)
    containerWidth.value = el.clientWidth
    onCleanup(() => {
      scrollResizeObserver?.disconnect()
      scrollResizeObserver = null
    })
  },
  { immediate: true },
)

watch(
  hostEl,
  (el, _prev, onCleanup) => {
    if (!el || typeof ResizeObserver === 'undefined') return
    hostResizeObserver?.disconnect()
    hostResizeObserver = new ResizeObserver(() => {
      measureHost()
    })
    hostResizeObserver.observe(el)
    onCleanup(() => {
      hostResizeObserver?.disconnect()
      hostResizeObserver = null
    })
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
  loadSeq++
  scrollResizeObserver?.disconnect()
  scrollResizeObserver = null
  hostResizeObserver?.disconnect()
  hostResizeObserver = null
  cleanupPreviewer()
})
</script>

<template>
  <div class="pptx-sheet ovscroll-layer">
    <div v-if="kind === 'ppt' && !loading" class="pptx-sheet__notice">
      旧版二进制 .ppt 仅提取幻灯片文本大纲展示，完整动画与排版请下载查看
    </div>
    <div ref="scrollEl" class="pptx-sheet__scroll ovscroll">
      <div v-if="loading" class="pptx-sheet__loading" role="status">
        <span class="spinner" />
        <p class="muted">正在解析幻灯片…</p>
      </div>
      <div v-show="kind === 'pptx' && !loading" class="pptx-sheet__stage">
        <div class="pptx-sheet__scaler" :style="scalerStyle">
          <div ref="hostEl" class="pptx-sheet__host" :style="hostStyle" />
        </div>
      </div>
      <div v-if="!loading && kind === 'ppt'" class="pptx-legacy">
        <article v-for="slide in slides" :key="slide.index" class="pptx-slide">
          <div class="pptx-slide__badge">第 {{ slide.index }} 页</div>
          <h3 class="pptx-slide__title">{{ slide.title }}</h3>
          <ul v-if="slide.paragraphs.length" class="pptx-slide__list">
            <li v-for="(line, i) in slide.paragraphs" :key="i">{{ line }}</li>
          </ul>
        </article>
      </div>
    </div>

    <OverlayScrollTrack :scroll="scrollY" />
    <OverlayScrollTrack :scroll="scrollX" />
  </div>
</template>

<style scoped>
.pptx-sheet {
  position: relative;
  width: 100%;
  max-width: 1080px;
  height: 100%;
  max-height: 100%;
  min-width: 0;
  min-height: 0;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface-sunken);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.pptx-sheet__notice {
  flex: none;
  padding: var(--sp-2) var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-warn-weak);
  color: var(--c-warn);
  font-size: var(--fs-xs);
}

.pptx-sheet__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
}

.pptx-sheet__loading {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
}

.pptx-sheet__stage {
  width: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: var(--sp-4);
}

.pptx-sheet__scaler {
  position: relative;
  flex: none;
}

.pptx-sheet__host {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-4);
}

.pptx-sheet__stage :deep(.pptx-preview-wrapper) {
  background: transparent !important;
  padding: 0 !important;
  height: auto !important;
  overflow: visible !important;
}

.pptx-sheet__stage :deep(.pptx-preview-list-item),
.pptx-sheet__stage :deep([class*='slide']) {
  box-shadow: var(--shadow-md);
  border-radius: var(--r-sm);
}

.pptx-legacy {
  width: 100%;
  max-width: 820px;
  margin: 0 auto;
  padding: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
  overflow-wrap: anywhere;
}

.pptx-slide {
  padding: var(--sp-5) var(--sp-6);
  border: 1px solid var(--c-border-card);
  border-radius: var(--r-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-sm);
}

.pptx-slide__badge {
  display: inline-block;
  margin-bottom: var(--sp-2);
  padding: 2px 8px;
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  border: 1px solid var(--c-border-line);
  color: var(--c-text-muted);
  font-size: 11px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.pptx-slide__title {
  margin: 0 0 var(--sp-3);
  font-size: var(--fs-md);
  font-weight: 620;
  color: var(--c-text);
}

.pptx-slide__list {
  margin: 0;
  padding-left: 1.35em;
  color: var(--c-text-muted);
  font-size: var(--fs-base);
  line-height: 1.75;
}

.pptx-slide__list li + li {
  margin-top: 4px;
}

@media (max-width: 640px) {
  .pptx-sheet__stage {
    padding: var(--sp-2);
  }
}
</style>
