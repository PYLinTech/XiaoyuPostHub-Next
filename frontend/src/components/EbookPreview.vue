<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import AppButton from '@/components/ui/AppButton.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { extensionOf } from '@/lib/filekind'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { getSanitizer } from '@/lib/sanitize'

const MAX_CACHED_CHAPTERS = 10

interface ChapterItem {
  id: string
  label: string
}

interface EbookInstance {
  loadChapter(id: string): { html: string } | Promise<{ html: string }> | undefined
  destroy(): void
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
const scrollX = useOverlayScroll(scrollEl, 'x')

const loading = ref(true)
const chapterLoading = ref(false)
const bookTitle = ref('')
const bookAuthor = ref('')
const chapters = ref<ChapterItem[]>([])
const activeChapterIndex = ref(0)
const chapterHtml = ref('')

let book: EbookInstance | null = null
let loadSeq = 0
let chapterSeq = 0
let disposed = false
const chapterCache = new Map<number, string>()

function cacheChapterHtml(index: number, html: string): void {
  if (chapterCache.has(index)) {
    chapterCache.delete(index)
  }
  chapterCache.set(index, html)
  while (chapterCache.size > MAX_CACHED_CHAPTERS) {
    const oldest = chapterCache.keys().next().value
    if (oldest === undefined) break
    chapterCache.delete(oldest)
  }
}

function addLazyImgAttributes(html: string): string {
  return html.replace(/<img\b([^>]*)>/gi, (_m, attrs: string) => {
    const hasLoading = /\bloading=/i.test(attrs)
    const hasDecoding = /\bdecoding=/i.test(attrs)
    return `<img${hasLoading ? '' : ' loading="lazy"'}${hasDecoding ? '' : ' decoding="async"'}${attrs}>`
  })
}

function cleanupBook(): void {
  chapterCache.clear()
  if (book) {
    try {
      book.destroy()
    } catch {
      // 忽略清理异常
    }
    book = null
  }
}

function flattenTocLabels(
  tocItems: Array<{ label: string; href: string; children?: any[] }>,
  resolveHref: (href: string) => { id: string } | undefined,
  out: Map<string, string>,
): void {
  for (const item of tocItems) {
    if (item.href) {
      const resolved = resolveHref(item.href)
      if (resolved?.id && item.label && !out.has(resolved.id)) {
        out.set(resolved.id, item.label.trim())
      }
    }
    if (Array.isArray(item.children) && item.children.length > 0) {
      flattenTocLabels(item.children, resolveHref, out)
    }
  }
}

async function openChapter(index: number, seq = loadSeq): Promise<void> {
  const item = chapters.value[index]
  if (!book || !item) return
  const cSeq = ++chapterSeq
  const cached = chapterCache.get(index)
  if (cached !== undefined) {
    cacheChapterHtml(index, cached)
    chapterHtml.value = cached
    activeChapterIndex.value = index
    chapterLoading.value = false
    if (scrollEl.value) {
      scrollEl.value.scrollTop = 0
    }
    return
  }

  chapterLoading.value = true
  try {
    const res = await book.loadChapter(item.id)
    if (disposed || seq !== loadSeq || cSeq !== chapterSeq) return
    const DOMPurify = await getSanitizer()
    if (disposed || seq !== loadSeq || cSeq !== chapterSeq) return
    const sanitized = addLazyImgAttributes(
      DOMPurify.sanitize(res?.html || '<p>本章节暂无文本内容</p>', {
        ALLOWED_URI_REGEXP:
          /^(?:(?:https?|mailto|tel|blob):|data:image\/(?:png|jpe?g|gif|webp|bmp);base64,|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i,
        ADD_ATTR: ['loading', 'decoding'],
      }),
    )
    cacheChapterHtml(index, sanitized)
    chapterHtml.value = sanitized
    activeChapterIndex.value = index
    if (scrollEl.value) {
      scrollEl.value.scrollTop = 0
    }
  } catch (err) {
    if (disposed || seq !== loadSeq || cSeq !== chapterSeq) return
    emit('error', err instanceof Error ? err.message : '章节内容加载失败')
  } finally {
    if (!disposed && seq === loadSeq && cSeq === chapterSeq) {
      chapterLoading.value = false
    }
  }
}

async function loadBook(): Promise<void> {
  const seq = ++loadSeq
  cleanupBook()
  loading.value = true
  chapters.value = []
  chapterHtml.value = ''
  bookTitle.value = props.fileName
  bookAuthor.value = ''
  activeChapterIndex.value = 0

  try {
    const ext = extensionOf(props.fileName)
    const data = new Uint8Array(props.buffer)

    if (ext === 'epub') {
      const { initEpubFile } = await import('@lingo-reader/epub-parser')
      if (disposed || seq !== loadSeq) return
      const epub = await initEpubFile(data)
      if (disposed || seq !== loadSeq) {
        epub.destroy()
        return
      }
      book = epub
      const meta = epub.getMetadata()
      bookTitle.value = meta.title || props.fileName
      bookAuthor.value = meta.creator?.map((c) => c.contributor).filter(Boolean).join('、') || ''

      const labelMap = new Map<string, string>()
      flattenTocLabels(epub.getToc() as any[], (href) => epub.resolveHref(href), labelMap)
      const spine = epub.getSpine()
      chapters.value = spine.map((sp, i) => ({
        id: sp.id,
        label: labelMap.get(sp.id) || `第 ${i + 1} 章`,
      }))
    } else {
      const { initKf8File, initMobiFile } = await import('@lingo-reader/mobi-parser')
      if (disposed || seq !== loadSeq) return
      const preferKf8 = ext === 'azw3' || ext === 'kf8'
      let parsed: any
      try {
        parsed = preferKf8 ? await initKf8File(data) : await initMobiFile(data)
      } catch {
        parsed = preferKf8 ? await initMobiFile(data) : await initKf8File(data)
      }
      if (disposed || seq !== loadSeq) {
        parsed.destroy()
        return
      }
      book = parsed
      const meta = parsed.getMetadata()
      bookTitle.value = meta.title || props.fileName
      bookAuthor.value = Array.isArray(meta.author) ? meta.author.filter(Boolean).join('、') : ''

      const labelMap = new Map<string, string>()
      flattenTocLabels(parsed.getToc() || [], (href) => parsed.resolveHref(href), labelMap)
      const spine: Array<{ id: string }> = parsed.getSpine() || []
      chapters.value = spine.map((sp, i) => ({
        id: sp.id,
        label: labelMap.get(sp.id) || `第 ${i + 1} 章`,
      }))
    }

    if (chapters.value.length === 0) {
      throw new Error('未在电子书中发现可读章节')
    }
    loading.value = false
    await openChapter(0, seq)
  } catch (err) {
    cleanupBook()
    if (disposed || seq !== loadSeq) return
    loading.value = false
    emit('error', err instanceof Error ? err.message : '电子书解析失败')
  }
}

watch(
  () => [props.buffer, props.fileName] as const,
  () => {
    void loadBook()
  },
  { immediate: true, flush: 'post' },
)

onBeforeUnmount(() => {
  disposed = true
  loadSeq++
  cleanupBook()
})
</script>

<template>
  <div class="ebook-sheet">
    <header class="ebook-sheet__head">
      <div class="ebook-sheet__meta">
        <span class="ebook-sheet__title" :title="bookTitle">{{ bookTitle }}</span>
        <span v-if="bookAuthor" class="faint ebook-sheet__author">{{ bookAuthor }}</span>
      </div>
      <select
        v-if="chapters.length > 0"
        class="ebook-sheet__select"
        aria-label="选择章节"
        :value="activeChapterIndex"
        @change="openChapter(Number(($event.target as HTMLSelectElement).value))"
      >
        <option v-for="(ch, idx) in chapters" :key="`${ch.id}-${idx}`" :value="idx">
          {{ ch.label }}
        </option>
      </select>
    </header>

    <div class="ebook-sheet__body ovscroll-layer">
      <div ref="scrollEl" class="ebook-sheet__scroll ovscroll">
        <div v-if="loading || chapterLoading" class="ebook-sheet__loading" role="status">
          <span class="spinner" />
          <p class="muted">{{ loading ? '正在解析电子书…' : '正在加载章节…' }}</p>
        </div>
        <div v-else class="ebook-sheet__doc" v-html="chapterHtml" />
      </div>
      <OverlayScrollTrack :scroll="scrollY" />
      <OverlayScrollTrack :scroll="scrollX" />
    </div>

    <footer v-if="chapters.length > 1" class="ebook-sheet__foot">
      <AppButton
        size="sm"
        icon="chevronLeft"
        :disabled="activeChapterIndex <= 0 || chapterLoading"
        @click="openChapter(activeChapterIndex - 1)"
      >
        上一章
      </AppButton>
      <span class="faint ebook-sheet__pos">{{ activeChapterIndex + 1 }} / {{ chapters.length }}</span>
      <AppButton
        size="sm"
        :disabled="activeChapterIndex >= chapters.length - 1 || chapterLoading"
        @click="openChapter(activeChapterIndex + 1)"
      >
        下一章
      </AppButton>
    </footer>
  </div>
</template>

<style scoped>
.ebook-sheet {
  position: relative;
  width: 100%;
  max-width: 860px;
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

.ebook-sheet__head {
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

.ebook-sheet__meta {
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
}

.ebook-sheet__title {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ebook-sheet__author {
  flex: none;
  font-size: var(--fs-xs);
}

.ebook-sheet__select {
  max-width: 240px;
  height: var(--control-h-sm);
  padding: 0 var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-xs);
}

.ebook-sheet__select:focus-visible {
  outline: none;
  box-shadow: none;
  border-color: var(--c-accent);
}

.ebook-sheet__body {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

.ebook-sheet__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
}

.ebook-sheet__loading {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
}

.ebook-sheet__doc {
  padding: clamp(22px, 3.6vw, 44px);
  color: var(--c-text);
  font-size: var(--fs-base);
  line-height: 1.85;
  overflow-wrap: anywhere;
}

.ebook-sheet__doc :deep(h1),
.ebook-sheet__doc :deep(h2),
.ebook-sheet__doc :deep(h3) {
  margin: 1.25em 0 0.55em;
  line-height: 1.4;
}

.ebook-sheet__doc :deep(p) {
  margin: 0.75em 0;
}

.ebook-sheet__doc :deep(img) {
  display: block;
  max-width: 100%;
  height: auto;
  margin: 1em auto;
  border-radius: var(--r-sm);
}

.ebook-sheet__doc :deep(pre) {
  max-width: 100%;
  overflow-x: auto;
}

.ebook-sheet__doc :deep(table) {
  max-width: 100%;
}

.ebook-sheet__foot {
  height: 46px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
}

.ebook-sheet__pos {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 640px) {
  .ebook-sheet__author {
    display: none;
  }

  .ebook-sheet__select {
    max-width: 150px;
  }
}
</style>
