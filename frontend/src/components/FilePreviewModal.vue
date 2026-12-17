<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { api } from '@/api/client'
import { Perm, type DeliveryPlan, type UserNode } from '@/api/types'
import ImagePreviewStage from '@/components/ImagePreviewStage.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useOverlayStack } from '@/composables/useOverlayStack'
import { buildDeliveryParams, resolvePreviewBuffer, resolvePreviewStream } from '@/delivery/client'
import { copyText as copyPlainText, createRequestGate, describeError, logError } from '@/lib/async'
import { currentLocalDecryptMaxBytes, resolvePlanLocalDecryptLimit } from '@/lib/deliveryLimits'
import { renderDocxProgressive } from '@/lib/docxPreview'
import { extensionOf } from '@/lib/filekind'
import { trapTabInContainer } from '@/lib/focusTrap'
import { formatBytes } from '@/lib/format'
import { extractLegacyDocHtml } from '@/lib/legacyOffice'
import { renderSafeMarkdown } from '@/lib/markdown'
import { mediaMimeType } from '@/lib/mediaFormats'
import { useOverlayScroll } from '@/lib/overlayScroll'
import {
  detectPreviewKind,
  isStreamPreviewKind,
  type PreviewKind,
} from '@/lib/previewKind'
import { getSanitizer } from '@/lib/sanitize'
import { decodeSpecialImage, openRasterTileProvider, type ImageTileProvider } from '@/lib/specialImage'
import { parseSpreadsheetInWorker, type ExcelSheetView } from '@/lib/xlsxPreview'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const RASTER_IMAGE_MIMES: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  webp: 'image/webp',
  gif: 'image/gif',
  bmp: 'image/bmp',
  avif: 'image/avif',
  svg: 'image/svg+xml',
  ico: 'image/x-icon',
}

function resolveRasterMime(name: string, declared = ''): string {
  const clean = declared.split(';')[0].trim().toLowerCase()
  if (clean.startsWith('image/')) return clean
  const ext = extensionOf(name)
  return (ext && RASTER_IMAGE_MIMES[ext]) || 'image/png'
}

const PdfPreviewCanvas = defineAsyncComponent(() => import('./PdfPreviewCanvas.vue'))
const PptxPreview = defineAsyncComponent(() => import('./PptxPreview.vue'))
const EbookPreview = defineAsyncComponent(() => import('./EbookPreview.vue'))
const ArchivePreview = defineAsyncComponent(() => import('./ArchivePreview.vue'))

const INITIAL_TEXT_CHARS = 200_000
const TEXT_CHAR_STEP = 400_000
const INITIAL_SHEET_ROWS = 500
const SHEET_ROW_STEP = 1000
const MEDIA_FALLBACK_TIMEOUT_MS = 6000
const LARGE_RASTER_TILE_THRESHOLD = 6 * 1024 * 1024
const RASTER_TILE_EXTS = new Set(['png', 'jpg', 'jpeg', 'webp', 'avif', 'bmp'])

const props = withDefaults(
  defineProps<{
    open: boolean
    node?: UserNode | null
    fileName?: string
    fileSize?: number | null
    loadPlan?: ((opts?: { forceProxyDecrypt?: boolean }) => Promise<DeliveryPlan>) | null
    downloadable?: boolean
  }>(),
  {
    node: null,
    fileName: '',
    fileSize: null,
    loadPlan: null,
    downloadable: true,
  },
)

const emit = defineEmits<{
  close: []
  download: [node: UserNode]
  downloadFile: []
}>()

const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()

const rootEl = ref<HTMLElement | null>(null)
const loading = ref(false)
const kind = ref<PreviewKind>('unsupported')
const streamUrl = ref('')
const mimeType = ref('')
const planMode = ref<DeliveryPlan['mode'] | null>(null)
const errorMessage = ref('')
const fallbackTried = ref(false)

// 图片（原生 + 分块高清底图 + special-image）
const imageStageRef = ref<InstanceType<typeof ImagePreviewStage> | null>(null)
const activeImageProvider = shallowRef<ImageTileProvider | null>(null)

// DOCX 内嵌图片点击放大灯箱
const docZoomOpen = ref(false)
const docZoomKey = ref('')
const docZoomSrc = ref('')
const docZoomAlt = ref('')
const docZoomProvider = shallowRef<ImageTileProvider | null>(null)
const docZoomStageRef = ref<InstanceType<typeof ImagePreviewStage> | null>(null)

// 文本 / Markdown / DOCX / DOC / 表格 / 二进制组件缓冲
const textContent = shallowRef('')
const textDisplayLimit = ref(INITIAL_TEXT_CHARS)
const wordWrap = ref(false)
const copied = ref(false)
const htmlContent = ref('')
const sheets = shallowRef<ExcelSheetView[]>([])
const activeSheetIndex = ref(0)
const sheetRowLimit = ref(INITIAL_SHEET_ROWS)
const previewBuffer = shallowRef<ArrayBuffer | null>(null)

const paperScrollEl = ref<HTMLElement | null>(null)
const docContentEl = ref<HTMLElement | null>(null)
const textScrollEl = ref<HTMLElement | null>(null)
const xlsxScrollEl = ref<HTMLElement | null>(null)
const paperScrollY = useOverlayScroll(paperScrollEl, 'y')
const paperScrollX = useOverlayScroll(paperScrollEl, 'x')
const textScrollY = useOverlayScroll(textScrollEl, 'y')
const textScrollX = useOverlayScroll(textScrollEl, 'x')
const xlsxScrollY = useOverlayScroll(xlsxScrollEl, 'y')
const xlsxScrollX = useOverlayScroll(xlsxScrollEl, 'x')

const WRAP_BY_DEFAULT_EXTS = new Set(['txt', 'log', 'csv', 'tsv'])

let controller: AbortController | null = null
let activeRelease: (() => void) | null = null
let revokeDocAssets: (() => void) | null = null
let activeDocxExtractOriginal: ((idx: number) => Promise<{ buffer: ArrayBuffer; contentType: string } | null>) | null = null
let docZoomAbort: AbortController | null = null
let docZoomSeq = 0
let opener: HTMLElement | null = null
let docZoomOpener: HTMLElement | null = null
let mediaFallbackTimer = 0
let copiedTimer = 0
const overlay = useOverlayStack()
const docZoomEl = ref<HTMLElement | null>(null)
const docZoomCloseEl = ref<HTMLButtonElement | null>(null)

function clearMediaFallbackTimer(): void {
  if (mediaFallbackTimer) {
    window.clearTimeout(mediaFallbackTimer)
    mediaFallbackTimer = 0
  }
}

function clearCopiedTimer(): void {
  if (copiedTimer) {
    window.clearTimeout(copiedTimer)
    copiedTimer = 0
  }
}

function restoreFocus(): void {
  const target = opener
  opener = null
  if (target && target.isConnected) {
    target.focus()
  }
}

function releaseActiveStream(): void {
  const fn = activeRelease
  activeRelease = null
  fn?.()
}

function releaseImageProvider(): void {
  const prev = activeImageProvider.value
  activeImageProvider.value = null
  prev?.dispose()
}

function closeDocZoom(restore = true): void {
  docZoomSeq++
  docZoomAbort?.abort()
  docZoomAbort = null
  docZoomOpen.value = false
  docZoomKey.value = ''
  docZoomSrc.value = ''
  docZoomAlt.value = ''
  const prev = docZoomProvider.value
  docZoomProvider.value = null
  prev?.dispose()
  const target = docZoomOpener
  docZoomOpener = null
  if (restore && target && target.isConnected) {
    target.focus()
  }
}

function releaseDocAssets(): void {
  activeDocxExtractOriginal = null
  const fn = revokeDocAssets
  revokeDocAssets = null
  fn?.()
}

const displayName = computed(() => props.fileName || props.node?.name || '')
const displaySize = computed(() => props.fileSize ?? props.node?.size ?? null)
const formatBadge = computed(() => {
  const ext = extensionOf(displayName.value)
  if (ext) return ext.toUpperCase()
  if (kind.value !== 'unsupported') return kind.value.toUpperCase()
  return 'FILE'
})
const canDownload = computed(() => {
  if (!props.downloadable) return false
  if (props.node && !props.loadPlan) return session.can(Perm.Download)
  return Boolean(props.node || props.loadPlan)
})
const activeImageSrc = computed(() =>
  activeImageProvider.value?.baseUrl || streamUrl.value,
)
const displayedText = computed(() =>
  textContent.value.length > textDisplayLimit.value
    ? textContent.value.slice(0, textDisplayLimit.value)
    : textContent.value,
)
const textHasMore = computed(() => textContent.value.length > textDisplayLimit.value)
const textLineCount = computed(() => {
  const val = displayedText.value
  if (!val) return 1
  let lines = 1
  for (let idx = val.indexOf('\n'); idx !== -1; idx = val.indexOf('\n', idx + 1)) {
    lines++
  }
  return lines
})
const textLineNumbersText = computed(() => {
  const count = textLineCount.value
  const lines = new Array<string>(count)
  for (let i = 0; i < count; i++) {
    lines[i] = String(i + 1)
  }
  return lines.join('\n')
})
const activeSheet = computed(() => sheets.value[activeSheetIndex.value] ?? null)
const visibleSheetRows = computed(() => {
  const sheet = activeSheet.value
  if (!sheet) return []
  return sheet.rows.slice(1, sheetRowLimit.value)
})
const sheetHasMoreRows = computed(() => {
  const sheet = activeSheet.value
  return Boolean(sheet && sheet.rows.length > sheetRowLimit.value)
})

function abortActiveWork(): void {
  gate.next()
  clearMediaFallbackTimer()
  clearCopiedTimer()
  controller?.abort()
  controller = null
  const mediaEls = rootEl.value?.querySelectorAll<HTMLMediaElement>('video, audio')
  if (mediaEls) {
    for (const el of mediaEls) {
      try {
        el.pause()
      } catch {
        // 忽略停止播放异常
      }
    }
  }
}

function resetState(): void {
  abortActiveWork()
  releaseActiveStream()
  releaseImageProvider()
  releaseDocAssets()
  closeDocZoom()
  loading.value = false
  kind.value = 'unsupported'
  streamUrl.value = ''
  mimeType.value = ''
  planMode.value = null
  errorMessage.value = ''
  fallbackTried.value = false
  textContent.value = ''
  textDisplayLimit.value = INITIAL_TEXT_CHARS
  wordWrap.value = false
  copied.value = false
  htmlContent.value = ''
  sheets.value = []
  activeSheetIndex.value = 0
  sheetRowLimit.value = INITIAL_SHEET_ROWS
  previewBuffer.value = null
}

function hydrateDocxImage(idx: number, blobUrl: string): void {
  const root = docContentEl.value
  if (!root) return
  const nodes = root.querySelectorAll<HTMLImageElement>(`img[data-xph-img="${idx}"]`)
  for (const img of nodes) {
    img.src = blobUrl
    img.classList.remove('xph-docx-img-pending')
  }
}

async function loadNonStreamContent(
  previewKind: PreviewKind,
  arrayBuffer: ArrayBuffer,
  name: string,
  signal: AbortSignal,
  token: number,
): Promise<void> {
  if (previewKind === 'text') {
    wordWrap.value = WRAP_BY_DEFAULT_EXTS.has(extensionOf(name))
    textContent.value = new TextDecoder('utf-8', { fatal: false }).decode(arrayBuffer)
    textDisplayLimit.value = INITIAL_TEXT_CHARS
    return
  }

  if (previewKind === 'markdown') {
    const text = new TextDecoder('utf-8', { fatal: false }).decode(arrayBuffer)
    const DOMPurify = await getSanitizer()
    if (!gate.isLatest(token)) return
    htmlContent.value = DOMPurify.sanitize(renderSafeMarkdown(text), {
      ADD_ATTR: ['target', 'rel'],
    })
    return
  }

  if (previewKind === 'docx') {
    let htmlMounted = false
    const pendingImages = new Map<number, string>()
    const rendered = await renderDocxProgressive(arrayBuffer, {
      signal,
      onImage: (idx, url) => {
        if (!gate.isLatest(token)) return
        if (!htmlMounted) {
          pendingImages.set(idx, url)
          return
        }
        hydrateDocxImage(idx, url)
      },
    })
    if (!gate.isLatest(token)) {
      rendered.revoke()
      return
    }
    revokeDocAssets = rendered.revoke
    activeDocxExtractOriginal = rendered.extractOriginalImage
    htmlContent.value = rendered.html
    loading.value = false
    void rendered.done.catch(() => {})

    await nextTick()
    if (!gate.isLatest(token)) return
    htmlMounted = true
    for (const [idx, url] of rendered.initialImages) {
      hydrateDocxImage(idx, url)
    }
    for (const [idx, url] of pendingImages) {
      hydrateDocxImage(idx, url)
    }
    pendingImages.clear()
    return
  }

  if (previewKind === 'doc') {
    const html = await extractLegacyDocHtml(arrayBuffer)
    if (!gate.isLatest(token)) return
    htmlContent.value = html
    return
  }

  if (previewKind === 'spreadsheet') {
    const parsedSheets = await parseSpreadsheetInWorker(arrayBuffer, signal)
    if (!gate.isLatest(token)) return
    sheets.value = parsedSheets
    activeSheetIndex.value = 0
    sheetRowLimit.value = INITIAL_SHEET_ROWS
    return
  }

  if (previewKind === 'image') {
    const resolvedMime = resolveRasterMime(name, mimeType.value)
    const provider = await openRasterTileProvider(arrayBuffer, resolvedMime, signal)
    if (!gate.isLatest(token)) {
      provider.dispose()
      return
    }
    activeImageProvider.value = provider
    return
  }

  if (previewKind === 'special-image') {
    const provider = await decodeSpecialImage(arrayBuffer, name, signal)
    if (!gate.isLatest(token)) {
      provider.dispose()
      return
    }
    activeImageProvider.value = provider
    return
  }

  if (
    previewKind === 'pptx' ||
    previewKind === 'ppt' ||
    previewKind === 'ebook' ||
    previewKind === 'archive'
  ) {
    previewBuffer.value = arrayBuffer
  }
}

async function load(forceProxyDecrypt = false): Promise<void> {
  const preserveFallback = forceProxyDecrypt
  resetState()
  if (preserveFallback) {
    fallbackTried.value = true
  }

  const name = displayName.value
  if (!props.open || !name || (!props.node && !props.loadPlan)) return

  const detected = detectPreviewKind(name)
  kind.value = detected
  if (detected === 'unsupported') {
    return
  }

  const initialLimit = currentLocalDecryptMaxBytes()
  if (!isStreamPreviewKind(detected) && displaySize.value !== null && displaySize.value > initialLimit) {
    errorMessage.value = `非流式文件超过在线预览上限（${formatBytes(initialLimit)}），请下载后查看`
    return
  }

  const token = gate.next()
  const abort = new AbortController()
  controller = abort
  loading.value = true
  const wantStream =
    isStreamPreviewKind(detected) &&
    !(
      detected === 'image' &&
      displaySize.value !== null &&
      displaySize.value > LARGE_RASTER_TILE_THRESHOLD &&
      displaySize.value <= initialLimit &&
      RASTER_TILE_EXTS.has(extensionOf(name))
    )

  try {
    const plan = props.loadPlan
      ? await props.loadPlan({ forceProxyDecrypt })
      : await api.post<DeliveryPlan>('/api/fs/preview', {
          path: props.node!.path,
          ...(await buildDeliveryParams({ requireStream: wantStream, forceProxyDecrypt })),
        })
    if (!gate.isLatest(token)) return

    const refinedBeforeResolve = detectPreviewKind(name, plan.mimeType || '')
    const effectiveKind = refinedBeforeResolve !== 'unsupported' ? refinedBeforeResolve : detected
    kind.value = effectiveKind
    const planLimit = resolvePlanLocalDecryptLimit(plan)
    if (
      !isStreamPreviewKind(effectiveKind) &&
      plan.plainSize > planLimit
    ) {
      throw new Error(`非流式文件超过在线预览上限（${formatBytes(planLimit)}），请下载后查看`)
    }

    const shouldTileRaster =
      effectiveKind === 'image' &&
      plan.plainSize > LARGE_RASTER_TILE_THRESHOLD &&
      plan.plainSize <= planLimit &&
      RASTER_TILE_EXTS.has(extensionOf(name))

    if (isStreamPreviewKind(effectiveKind) && !shouldTileRaster) {
      const resolved = await resolvePreviewStream(plan, name, {
        signal: abort.signal,
        clearSessionOn401: !props.loadPlan,
      })
      if (!gate.isLatest(token)) {
        resolved.release()
        return
      }
      activeRelease = resolved.release
      streamUrl.value = resolved.url
      mimeType.value = mediaMimeType(name, resolved.mimeType) || 'application/octet-stream'
      planMode.value = resolved.mode

      if (
        (effectiveKind === 'video' || effectiveKind === 'audio') &&
        planMode.value !== 'proxy_decrypt' &&
        !fallbackTried.value
      ) {
        clearMediaFallbackTimer()
        mediaFallbackTimer = window.setTimeout(() => {
          mediaFallbackTimer = 0
          if (!props.open || loading.value || planMode.value === 'proxy_decrypt' || fallbackTried.value) {
            return
          }
          void load(true)
        }, MEDIA_FALLBACK_TIMEOUT_MS)
      }
    } else {
      mimeType.value = mediaMimeType(name, plan.mimeType || '') || 'application/octet-stream'
      planMode.value = plan.mode
      const arrayBuffer = await resolvePreviewBuffer(plan, {
        maxBytes: planLimit,
        signal: abort.signal,
      })
      if (!gate.isLatest(token)) return
      await loadNonStreamContent(effectiveKind, arrayBuffer, name, abort.signal, token)
    }
  } catch (err) {
    if (!gate.isLatest(token)) return
    if (err instanceof DOMException && err.name === 'AbortError') return
    logError('preview', err)
    const msg = describeError(err)
    errorMessage.value = msg
    toasts.error('预览加载失败', msg)
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

function handleMediaError(): void {
  clearMediaFallbackTimer()
  if (loading.value) return
  if (planMode.value !== 'proxy_decrypt' && !fallbackTried.value) {
    void load(true)
    return
  }
  errorMessage.value = '浏览器无法解码或拉取该媒体流，请尝试下载后使用本地播放器打开'
}

function handleSubViewerError(message: string): void {
  if (loading.value) return
  errorMessage.value = message || '该文件暂无法在线渲染，请尝试下载后使用本地软件打开'
}

function selectSheet(idx: number): void {
  activeSheetIndex.value = idx
  sheetRowLimit.value = INITIAL_SHEET_ROWS
  if (xlsxScrollEl.value) {
    xlsxScrollEl.value.scrollTop = 0
    xlsxScrollEl.value.scrollLeft = 0
  }
}

function showMoreText(all = false): void {
  textDisplayLimit.value = all
    ? textContent.value.length
    : Math.min(textContent.value.length, textDisplayLimit.value + TEXT_CHAR_STEP)
}

function showMoreSheetRows(): void {
  if (!activeSheet.value) return
  sheetRowLimit.value = Math.min(activeSheet.value.rows.length, sheetRowLimit.value + SHEET_ROW_STEP)
}

async function onDocContentClick(event: MouseEvent): Promise<void> {
  const target = event.target as HTMLElement | null
  const img = target?.closest('img[data-xph-img]') as HTMLImageElement | null
  if (!img || img.classList.contains('xph-docx-img-pending')) return
  const idx = Number(img.dataset.xphImg)
  if (!Number.isInteger(idx) || idx < 0) return

  closeDocZoom(false)
  const active = document.activeElement
  docZoomOpener = active instanceof HTMLElement && active !== document.body ? active : img
  const seq = docZoomSeq
  const zoomAbort = new AbortController()
  docZoomAbort = zoomAbort
  docZoomOpen.value = true
  docZoomKey.value = `${displayName.value}-${idx}-${seq}`
  docZoomAlt.value = img.alt || displayName.value
  docZoomSrc.value = img.currentSrc || img.src
  void nextTick(() => {
    if (docZoomOpen.value) docZoomCloseEl.value?.focus()
  })

  try {
    const orig = activeDocxExtractOriginal ? await activeDocxExtractOriginal(idx) : null
    if (seq !== docZoomSeq || !docZoomOpen.value || zoomAbort.signal.aborted) return
    if (orig) {
      const provider = await openRasterTileProvider(
        orig.buffer,
        orig.contentType || 'image/png',
        zoomAbort.signal,
      )
      if (seq !== docZoomSeq || !docZoomOpen.value || zoomAbort.signal.aborted) {
        provider.dispose()
        return
      }
      if (img.naturalWidth > 0 && provider.baseWidth > img.naturalWidth) {
        provider.baseWidth = img.naturalWidth
      }
      docZoomProvider.value = provider
    }
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') return
  }
}

async function copyText(): Promise<void> {
  if (!textContent.value) return
  const ok = await copyPlainText(textContent.value)
  if (ok) {
    clearCopiedTimer()
    copied.value = true
    copiedTimer = window.setTimeout(() => {
      copiedTimer = 0
      copied.value = false
    }, 1800)
  } else {
    toasts.error('复制失败', '浏览器未授予剪贴板权限')
  }
}

function trapTab(event: KeyboardEvent): void {
  const targetRoot = docZoomOpen.value ? docZoomEl.value : rootEl.value
  if (!targetRoot) return
  trapTabInContainer(event, targetRoot)
}

function onKeydown(event: KeyboardEvent): void {
  if (!props.open || !overlay.isTopmost()) return
  if (event.key === 'Tab') {
    trapTab(event)
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    if (docZoomOpen.value) {
      closeDocZoom()
    } else {
      close()
    }
    return
  }
  if (docZoomOpen.value) {
    if (docZoomSrc.value) {
      docZoomStageRef.value?.handleKeydown(event)
    }
    return
  }
  if (
    (kind.value === 'image' || kind.value === 'special-image') &&
    activeImageSrc.value &&
    !loading.value &&
    !errorMessage.value
  ) {
    imageStageRef.value?.handleKeydown(event)
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      const active = document.activeElement
      opener = active instanceof HTMLElement && active !== document.body ? active : null
      document.addEventListener('keydown', onKeydown)
      overlay.push()
      void nextTick(() => {
        if (props.open) rootEl.value?.focus()
      })
    } else {
      document.removeEventListener('keydown', onKeydown)
      overlay.pop()
      restoreFocus()
    }
  },
  { immediate: true },
)

watch(
  () => [props.open, props.node?.path ?? '', props.fileName, props.loadPlan] as const,
  ([open]) => {
    if (open) void load(false)
    else abortActiveWork()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  overlay.pop()
  restoreFocus()
  resetState()
})

function close(): void {
  abortActiveWork()
  emit('close')
}

function triggerDownload(): void {
  if (!canDownload.value) return
  if (props.node) {
    emit('download', props.node)
  } else {
    emit('downloadFile')
  }
}
</script>

<template>
  <Teleport to="body">
    <Transition name="lightbox" @after-leave="resetState">
      <div
        v-if="open"
        ref="rootEl"
        class="lightbox"
        role="dialog"
        aria-modal="true"
        :aria-label="displayName || '文件预览'"
        :style="{ zIndex: overlay.zIndex.value }"
        tabindex="-1"
      >
        <!-- 顶部浮动工具栏 -->
        <header class="lightbox__topbar">
          <div class="lightbox__titlewrap">
            <span class="lightbox__title" :title="displayName">{{ displayName || '文件预览' }}</span>
            <span class="lightbox__meta">
              <span>{{ formatBadge }}</span>
              <span v-if="displaySize !== null"> · {{ formatBytes(displaySize) }}</span>
            </span>
          </div>
          <div class="lightbox__actions">
            <button
              v-if="canDownload"
              type="button"
              class="lightbox__iconbtn"
              title="下载文件"
              aria-label="下载文件"
              @click="triggerDownload"
            >
              <AppIcon name="download" :size="18" />
            </button>
            <button
              type="button"
              class="lightbox__iconbtn lightbox__close"
              title="关闭 (Esc)"
              aria-label="关闭"
              @click="close"
            >
              <AppIcon name="close" :size="20" />
            </button>
          </div>
        </header>

        <!-- 主体舞台：点击空白遮罩关闭 -->
        <div class="lightbox__stage" @click.self="close">
          <div v-if="loading" class="lightbox__loading" role="status">
            <span class="spinner lightbox__spinner" />
            <p>正在准备预览…</p>
          </div>

          <div v-else-if="errorMessage" class="lightbox__card">
            <AppEmpty icon="warning" title="无法预览该文件" :description="errorMessage">
              <AppButton size="sm" icon="refresh" @click="load(false)">重试加载</AppButton>
              <AppButton
                v-if="canDownload"
                size="sm"
                variant="primary"
                icon="download"
                @click="triggerDownload"
              >
                下载文件
              </AppButton>
            </AppEmpty>
          </div>

          <div v-else-if="kind === 'unsupported'" class="lightbox__card">
            <AppEmpty
              icon="info"
              title="该格式暂不支持在线预览"
              :description="displaySize !== null ? formatBytes(displaySize) : undefined"
            >
              <AppButton
                v-if="canDownload"
                size="sm"
                variant="primary"
                icon="download"
                @click="triggerDownload"
              >
                下载文件
              </AppButton>
            </AppEmpty>
          </div>

          <!-- 图片查看器（原生图片、超大图局部高清与 HEIC/TIFF/PSD） -->
          <ImagePreviewStage
            v-else-if="(kind === 'image' || kind === 'special-image') && activeImageSrc"
            ref="imageStageRef"
            :src="activeImageSrc"
            :alt="displayName"
            :provider="activeImageProvider"
            @backdrop-click="close"
          />

          <!-- 视频（流式不限大小） -->
          <video
            v-else-if="kind === 'video' && streamUrl"
            :key="streamUrl"
            class="preview-video"
            controls
            playsinline
            preload="metadata"
            :src="streamUrl"
            @loadedmetadata="clearMediaFallbackTimer"
            @canplay="clearMediaFallbackTimer"
            @error="handleMediaError"
          />

          <!-- 音频（流式不限大小） -->
          <div v-else-if="kind === 'audio' && streamUrl" class="preview-audio__card">
            <div class="preview-audio__icon">
              <AppIcon name="audio" :size="28" />
            </div>
            <div class="preview-audio__meta">
              <p class="preview-audio__name" :title="displayName">{{ displayName }}</p>
              <p class="preview-audio__sub">
                <span>{{ formatBadge }}</span>
                <span v-if="displaySize !== null"> · {{ formatBytes(displaySize) }}</span>
              </p>
            </div>
            <audio
              :key="streamUrl"
              class="preview-audio__player"
              controls
              preload="metadata"
              :src="streamUrl"
              @loadedmetadata="clearMediaFallbackTimer"
              @canplay="clearMediaFallbackTimer"
              @error="handleMediaError"
            />
          </div>

          <!-- PDF（按需 pdfjs-dist 流式分页渲染，不限大小） -->
          <PdfPreviewCanvas
            v-else-if="kind === 'pdf' && streamUrl"
            :key="streamUrl"
            :src="streamUrl"
            :title="displayName"
            @backdrop-click="close"
            @error="handleSubViewerError"
          />

          <!-- 文本 / 代码（受服务端配置的本地处理上限限制，分批展开保持流畅） -->
          <div v-else-if="kind === 'text'" class="preview-sheet preview-text">
            <div class="preview-text__head">
              <div class="preview-text__info">
                <span class="preview-badge">{{ formatBadge }}</span>
                <span class="faint preview-text__count">{{ textLineCount }} 行</span>
                <span v-if="textHasMore" class="preview-text__warn">
                  已渲染 {{ textDisplayLimit.toLocaleString() }} / {{ textContent.length.toLocaleString() }} 字符
                </span>
              </div>
              <div class="preview-text__actions">
                <button
                  v-if="textHasMore"
                  type="button"
                  class="preview-chip-btn"
                  @click="showMoreText(false)"
                >
                  显示更多
                </button>
                <button
                  v-if="textHasMore"
                  type="button"
                  class="preview-chip-btn"
                  @click="showMoreText(true)"
                >
                  显示全部
                </button>
                <button
                  type="button"
                  class="preview-chip-btn"
                  :class="{ 'is-active': wordWrap }"
                  @click="wordWrap = !wordWrap"
                >
                  自动换行
                </button>
                <AppButton size="sm" :icon="copied ? 'check' : 'copy'" @click="copyText">
                  {{ copied ? '已复制' : '复制内容' }}
                </AppButton>
              </div>
            </div>
            <div class="preview-scrollhost ovscroll-layer">
              <div ref="textScrollEl" class="preview-text__scroll ovscroll">
                <div v-if="!wordWrap" class="preview-text__codegrid">
                  <pre class="preview-text__gutter" aria-hidden="true">{{ textLineNumbersText }}</pre>
                  <pre class="preview-text__pre"><code>{{ displayedText }}</code></pre>
                </div>
                <pre v-else class="preview-text__pre preview-text__pre--wrap"><code>{{ displayedText }}</code></pre>
              </div>
              <OverlayScrollTrack :scroll="textScrollY" />
              <OverlayScrollTrack :scroll="textScrollX" />
            </div>
          </div>

          <!-- Markdown / DOCX / 旧版 DOC & RTF（受服务端配置的本地处理上限限制） -->
          <div
            v-else-if="kind === 'markdown' || kind === 'docx' || kind === 'doc'"
            class="preview-paper ovscroll-layer"
          >
            <div ref="paperScrollEl" class="preview-paper__scroll ovscroll">
              <div ref="docContentEl" class="preview-doc" v-html="htmlContent" @click="onDocContentClick" />
            </div>
            <OverlayScrollTrack :scroll="paperScrollY" />
            <OverlayScrollTrack :scroll="paperScrollX" />
          </div>

          <!-- 电子表格：XLSX / XLS / XLSM / XLSB / ODS（受服务端配置的本地处理上限限制） -->
          <div v-else-if="kind === 'spreadsheet'" class="preview-sheet preview-xlsx">
            <div v-if="sheets.length > 0" class="preview-xlsx__bar">
              <div v-if="sheets.length > 1" class="preview-xlsx__tabs ovscroll" role="tablist">
                <button
                  v-for="(sheet, idx) in sheets"
                  :key="`${sheet.name}-${idx}`"
                  type="button"
                  role="tab"
                  :aria-selected="idx === activeSheetIndex"
                  class="preview-xlsx__tab"
                  :class="{ 'is-active': idx === activeSheetIndex }"
                  @click="selectSheet(idx)"
                >
                  {{ sheet.name }}
                </button>
              </div>
              <span v-else class="preview-xlsx__title">{{ activeSheet?.name }}</span>
              <div class="preview-xlsx__right">
                <button
                  v-if="sheetHasMoreRows"
                  type="button"
                  class="preview-chip-btn"
                  @click="showMoreSheetRows"
                >
                  加载更多行
                </button>
                <span v-if="activeSheet" class="faint preview-xlsx__stats">
                  {{ Math.min(sheetRowLimit, activeSheet.rows.length) }} / {{ activeSheet.rows.length }} 行 × {{ activeSheet.colCount }} 列
                </span>
              </div>
            </div>
            <div v-if="activeSheet && activeSheet.rows.length" class="preview-scrollhost ovscroll-layer">
              <div ref="xlsxScrollEl" class="preview-xlsx__scroll ovscroll">
                <table class="preview-xlsx__table">
                  <thead>
                    <tr>
                      <th class="preview-xlsx__rownum">#</th>
                      <th
                        v-for="cIdx in activeSheet.colCount"
                        :key="`h-${cIdx}`"
                        :title="activeSheet.rows[0]?.[cIdx - 1] ?? ''"
                      >
                        {{ activeSheet.rows[0]?.[cIdx - 1] ?? '' }}
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="(row, rIdx) in visibleSheetRows" :key="`r-${rIdx}`">
                      <td class="preview-xlsx__rownum">{{ rIdx + 2 }}</td>
                      <td
                        v-for="cIdx in activeSheet.colCount"
                        :key="`c-${rIdx}-${cIdx}`"
                        :title="row[cIdx - 1] ?? ''"
                      >
                        {{ row[cIdx - 1] ?? '' }}
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <OverlayScrollTrack :scroll="xlsxScrollY" />
              <OverlayScrollTrack :scroll="xlsxScrollX" />
            </div>
            <div v-else class="preview-xlsx__empty">
              <AppEmpty icon="info" title="工作表为空" />
            </div>
          </div>

          <!-- 演示文稿：PPTX / PPT（受服务端配置的本地处理上限限制） -->
          <PptxPreview
            v-else-if="(kind === 'pptx' || kind === 'ppt') && previewBuffer"
            :kind="kind"
            :buffer="previewBuffer"
            @error="handleSubViewerError"
          />

          <!-- 电子书：EPUB / MOBI / AZW3 / KF8（受服务端配置的本地处理上限限制） -->
          <EbookPreview
            v-else-if="kind === 'ebook' && previewBuffer"
            :buffer="previewBuffer"
            :file-name="displayName"
            @error="handleSubViewerError"
          />

          <!-- 压缩包：ZIP / TAR / GZ / RAR / 7Z / BZ2 / XZ（受服务端配置的本地处理上限限制） -->
          <ArchivePreview
            v-else-if="kind === 'archive' && previewBuffer"
            :buffer="previewBuffer"
            :file-name="displayName"
            @error="handleSubViewerError"
          />
        </div>

        <Transition name="lightbox">
          <div
            v-if="docZoomOpen"
            ref="docZoomEl"
            class="doc-zoom-overlay"
            role="dialog"
            aria-modal="true"
            :aria-label="docZoomAlt || '图片高清查看'"
          >
            <button
              ref="docZoomCloseEl"
              type="button"
              class="lightbox__iconbtn lightbox__close doc-zoom-overlay__close"
              title="关闭图片 (Esc)"
              aria-label="关闭图片"
              @click="closeDocZoom()"
            >
              <AppIcon name="close" :size="20" />
            </button>
            <ImagePreviewStage
              v-if="docZoomSrc"
              ref="docZoomStageRef"
              :src="docZoomSrc"
              :alt="docZoomAlt"
              :provider="docZoomProvider"
              :reset-key="docZoomKey"
              @backdrop-click="closeDocZoom()"
            />
          </div>
        </Transition>
      </div>
    </Transition>
  </Teleport>
</template>

<style>
.lightbox-enter-active,
.lightbox-leave-active {
  transition: opacity 0.16s ease;
}

.lightbox-enter-from,
.lightbox-leave-to {
  opacity: 0;
}

@media (prefers-reduced-motion: reduce) {
  .lightbox-enter-active,
  .lightbox-leave-active {
    transition: none;
  }
}
</style>

<style scoped>
.lightbox {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: rgba(10, 12, 16, 0.86);
  backdrop-filter: blur(6px);
  outline: none;
}

/* 顶部透明渐变控制条 */
.lightbox__topbar {
  height: 56px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-4);
  padding: 0 var(--sp-4);
  background: linear-gradient(to bottom, rgba(8, 10, 14, 0.72), transparent);
  color: #f3f5f8;
}

.lightbox__titlewrap {
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
}

.lightbox__title {
  min-width: 0;
  font-size: var(--fs-base);
  font-weight: 560;
  color: #f3f5f8;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lightbox__meta {
  flex: none;
  font-size: var(--fs-xs);
  color: rgba(243, 245, 248, 0.62);
  font-variant-numeric: tabular-nums;
}

.lightbox__actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.lightbox__iconbtn {
  width: 36px;
  height: 36px;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.14);
  border-radius: var(--r-pill);
  background: rgba(255, 255, 255, 0.1);
  color: #f3f5f8;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, border-color 0.12s ease;
}

.lightbox__iconbtn:hover {
  background: rgba(255, 255, 255, 0.2);
}

.lightbox__close {
  background: rgba(255, 255, 255, 0.14);
}

.lightbox__iconbtn:focus-visible,
.preview-chip-btn:focus-visible,
.preview-xlsx__tab:focus-visible {
  outline: none;
  box-shadow: none;
  border-color: var(--c-accent);
}

/* 居中舞台 */
.lightbox__stage {
  position: relative;
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-2) var(--sp-5) var(--sp-5);
}

.lightbox__loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-3);
  color: rgba(243, 245, 248, 0.78);
  font-size: var(--fs-sm);
}

.lightbox__spinner {
  border-color: rgba(255, 255, 255, 0.22);
  border-top-color: #ffffff;
}

.lightbox__card {
  width: 100%;
  max-width: 420px;
  max-height: 100%;
  overflow-y: auto;
  padding: var(--sp-6);
  border: 1px solid var(--c-border-card);
  border-radius: var(--r-lg);
  background: var(--c-surface);
  box-shadow: var(--shadow-lg);
}

/* DOCX 内嵌图片点击放大浮层 */
.doc-zoom-overlay {
  position: fixed;
  inset: 0;
  z-index: 12;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  background: rgba(8, 10, 14, 0.92);
  backdrop-filter: blur(8px);
}

.doc-zoom-overlay__close {
  position: fixed;
  top: 14px;
  right: 16px;
  z-index: 14;
}

/* 视频与音频 */
.preview-video {
  max-width: min(100%, 1360px);
  max-height: 100%;
  width: auto;
  height: auto;
  border-radius: var(--r-md);
  background: #000000;
  box-shadow: var(--shadow-lg);
  outline: none;
}

.preview-audio__card {
  width: 100%;
  max-width: 440px;
  max-height: 100%;
  overflow-y: auto;
  padding: var(--sp-6);
  border: 1px solid var(--c-border-card);
  border-radius: var(--r-lg);
  background: var(--c-surface);
  box-shadow: var(--shadow-lg);
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-4);
}

.preview-audio__icon {
  width: 64px;
  height: 64px;
  border-radius: var(--r-lg);
  border: 1px solid color-mix(in srgb, var(--c-audio) 26%, transparent);
  background: color-mix(in srgb, var(--c-audio) 13%, transparent);
  color: var(--c-audio);
  display: flex;
  align-items: center;
  justify-content: center;
}

.preview-audio__meta {
  width: 100%;
  text-align: center;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.preview-audio__name {
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 600;
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.preview-audio__sub {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.preview-audio__player {
  width: 100%;
}

/* 通用阅读画布：文本 & 表格 */
.preview-sheet {
  width: 100%;
  max-width: 1180px;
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

.preview-badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 7px;
  border: 1px solid var(--c-border-card);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-family: var(--font-mono);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.03em;
  line-height: 1.4;
}

.preview-text__head {
  min-height: 44px;
  flex: none;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2) var(--sp-3);
  padding: var(--sp-2) var(--sp-3);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
}

.preview-text__info,
.preview-text__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
}

.preview-text__count {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.preview-text__warn {
  padding: 2px 8px;
  border-radius: var(--r-sm);
  background: var(--c-warn-weak);
  color: var(--c-warn);
  font-size: var(--fs-xs);
  white-space: nowrap;
}

.preview-chip-btn {
  height: var(--control-h-sm);
  padding: 0 var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease, border-color 0.12s ease;
}

.preview-chip-btn:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.preview-chip-btn.is-active {
  border-color: var(--c-accent);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-weight: 600;
}

.preview-scrollhost {
  flex: 1;
  min-height: 0;
  display: flex;
  overflow: hidden;
}

.preview-text__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
}

.preview-text__codegrid {
  display: grid;
  grid-template-columns: auto 1fr;
  min-height: 100%;
}

.preview-text__gutter {
  margin: 0;
  padding: var(--sp-3) var(--sp-3);
  border-right: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  color: var(--c-text-faint);
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  line-height: 20px;
  text-align: right;
  font-variant-numeric: tabular-nums;
  user-select: none;
}

.preview-text__pre {
  margin: 0;
  padding: var(--sp-3) var(--sp-4);
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  line-height: 20px;
  color: var(--c-text);
  white-space: pre;
  tab-size: 4;
}

.preview-text__pre--wrap {
  white-space: pre-wrap;
  word-break: break-word;
}

/* Markdown & DOCX & DOC 居中纸张 */
.preview-paper {
  width: 100%;
  max-width: 860px;
  max-height: 100%;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-lg);
}

.preview-paper__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
}

.preview-doc {
  padding: clamp(22px, 3.6vw, 44px);
  color: var(--c-text);
  font-size: var(--fs-base);
  line-height: 1.78;
  overflow-wrap: anywhere;
}

.preview-doc :deep(h1),
.preview-doc :deep(h2),
.preview-doc :deep(h3),
.preview-doc :deep(h4) {
  margin: 1.35em 0 0.55em;
  line-height: 1.35;
  font-weight: 650;
}

.preview-doc :deep(h1) {
  font-size: 1.5em;
  padding-bottom: 0.35em;
  border-bottom: 1px solid var(--c-border-line);
}

.preview-doc :deep(h2) {
  font-size: 1.25em;
}

.preview-doc :deep(h3) {
  font-size: 1.08em;
}

.preview-doc :deep(h1:first-child),
.preview-doc :deep(h2:first-child),
.preview-doc :deep(h3:first-child),
.preview-doc :deep(p:first-child) {
  margin-top: 0;
}

.preview-doc :deep(p) {
  margin: 0.7em 0;
}

.preview-doc :deep(a) {
  color: var(--c-accent);
  text-decoration: none;
}

.preview-doc :deep(a:hover) {
  text-decoration: underline;
}

.preview-doc :deep(ul),
.preview-doc :deep(ol) {
  margin: 0.7em 0;
  padding-left: 1.55em;
}

.preview-doc :deep(li + li) {
  margin-top: 0.25em;
}

.preview-doc :deep(hr) {
  border: 0;
  border-top: 1px solid var(--c-border-line);
  margin: 1.5em 0;
}

.preview-doc :deep(img) {
  display: block;
  max-width: 100%;
  height: auto;
  margin: 1em auto;
  border-radius: var(--r-sm);
}

.preview-doc :deep(img:not(.xph-docx-img-pending)) {
  cursor: zoom-in;
}

.preview-doc :deep(img.xph-docx-img-pending) {
  width: min(100%, 480px);
  height: 200px;
  object-fit: cover;
  background: linear-gradient(
    90deg,
    var(--c-surface-2) 25%,
    var(--c-hover) 50%,
    var(--c-surface-2) 75%
  );
  background-size: 200% 100%;
  animation: docx-img-shimmer 1.4s ease-in-out infinite;
}

@keyframes docx-img-shimmer {
  0% {
    background-position: 200% 0;
  }
  100% {
    background-position: -200% 0;
  }
}

.preview-doc :deep(table) {
  width: 100%;
  border-collapse: collapse;
  margin: 1em 0;
  font-size: var(--fs-sm);
}

.preview-doc :deep(th),
.preview-doc :deep(td) {
  padding: 7px 11px;
  border: 1px solid var(--c-border);
  text-align: left;
  vertical-align: top;
}

.preview-doc :deep(th) {
  background: var(--c-surface-2);
  font-weight: 600;
}

.preview-doc :deep(pre) {
  margin: 0.9em 0;
  padding: var(--sp-3) var(--sp-4);
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-sunken);
  overflow: auto;
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  line-height: 1.6;
}

.preview-doc :deep(:not(pre) > code) {
  padding: 0.12em 0.42em;
  border: 1px solid var(--c-border-line);
  border-radius: 4px;
  background: var(--c-surface-sunken);
  font-family: var(--font-mono);
  font-size: 0.88em;
}

.preview-doc :deep(blockquote) {
  margin: 0.9em 0;
  padding: 0.3em 0 0.3em var(--sp-3);
  border-left: 3px solid var(--c-accent);
  color: var(--c-text-muted);
}

/* 电子表格 */
.preview-xlsx {
  max-width: 1280px;
}

.preview-xlsx__bar {
  min-height: 44px;
  flex: none;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2) var(--sp-3);
  padding: var(--sp-2) var(--sp-3);
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
}

.preview-xlsx__tabs {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  overflow-x: auto;
  min-width: 0;
}

.preview-xlsx__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
}

.preview-xlsx__right {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.preview-xlsx__stats {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.preview-xlsx__tab {
  padding: 4px 11px;
  border: 1px solid transparent;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease, border-color 0.12s ease;
}

.preview-xlsx__tab:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.preview-xlsx__tab.is-active {
  border-color: var(--c-border);
  background: var(--c-surface);
  color: var(--c-accent);
  font-weight: 600;
}

.preview-xlsx__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow: auto;
}

.preview-xlsx__empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6);
}

.preview-xlsx__table {
  width: max-content;
  min-width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.preview-xlsx__table th,
.preview-xlsx__table td {
  padding: 6px 12px;
  border-right: 1px solid var(--c-border-line);
  border-bottom: 1px solid var(--c-border-line);
  text-align: left;
  white-space: nowrap;
  max-width: 300px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.preview-xlsx__table thead th {
  position: sticky;
  top: 0;
  z-index: 2;
  background: var(--c-surface-2);
  border-bottom-color: var(--c-border);
  font-weight: 600;
  color: var(--c-text);
}

.preview-xlsx__table tbody tr:nth-child(even) td {
  background: color-mix(in srgb, var(--c-surface-2) 55%, transparent);
}

.preview-xlsx__table tbody tr:hover td {
  background: var(--c-hover);
}

.preview-xlsx__rownum {
  position: sticky;
  left: 0;
  z-index: 1;
  width: 44px;
  min-width: 44px;
  text-align: right !important;
  color: var(--c-text-faint) !important;
  background: var(--c-surface-2) !important;
  border-right-color: var(--c-border) !important;
  user-select: none;
}

.preview-xlsx__table thead th.preview-xlsx__rownum {
  z-index: 3;
}

@media (max-width: 640px) {
  .lightbox__topbar {
    padding: 0 var(--sp-3);
    gap: var(--sp-2);
  }

  .lightbox__meta {
    display: none;
  }

  .lightbox__stage {
    padding: var(--sp-2);
  }
}
</style>
