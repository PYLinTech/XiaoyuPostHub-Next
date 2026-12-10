<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import type { HighResTile, ImageTileProvider } from '@/lib/specialImage'

const MIN_SCALE = 0.25
const MAX_SCALE = 8
const BUTTON_STEP = 0.35
const TILE_DEBOUNCE_MS = 120
const REFINE_THRESHOLD_RATIO = 1.15

const props = withDefaults(
  defineProps<{
    src: string
    alt?: string
    provider?: ImageTileProvider | null
    resetKey?: string | number
  }>(),
  {
    alt: '',
    provider: null,
    resetKey: undefined,
  },
)

const emit = defineEmits<{
  backdropClick: []
}>()

const stageEl = ref<HTMLElement | null>(null)
const baseImgEl = ref<HTMLImageElement | null>(null)

const scale = ref(1)
const rotate = ref(0)
const panX = ref(0)
const panY = ref(0)
const isDragging = ref(false)
const activeTile = shallowRef<HighResTile | null>(null)
const stageSize = ref({ w: 0, h: 0 })
const baseSize = ref({ w: 0, h: 0 })

let dragPointerId = -1
let dragStartX = 0
let dragStartY = 0
let dragOriginPanX = 0
let dragOriginPanY = 0
let dragMoved = false
let dragStartedOnBackdrop = false
let capturedPointer = false
let lastClickZoomAt = 0

let tileTimer = 0
let tileSeq = 0
let tileAbort: AbortController | null = null
let resizeObserver: ResizeObserver | null = null
let resizeSyncRaf = 0

const baseImgStyle = computed(() => {
  const { w, h } = stageSize.value
  if (w <= 0 || h <= 0) return undefined
  const availW = Math.max(80, w - 24)
  const availH = Math.max(80, h - 76)
  const rot = ((rotate.value % 360) + 360) % 360
  const swapped = rot === 90 || rot === 270
  return {
    maxWidth: `${swapped ? availH : availW}px`,
    maxHeight: `${swapped ? availW : availH}px`,
  }
})

const canPan = computed(() => {
  const { w: stageW, h: stageH } = stageSize.value
  const { w: imgW, h: imgH } = baseSize.value
  if (!stageW || !stageH || !imgW || !imgH) return scale.value > 1.01
  const rot = ((rotate.value % 360) + 360) % 360
  const swapped = rot === 90 || rot === 270
  const effW = (swapped ? imgH : imgW) * scale.value
  const effH = (swapped ? imgW : imgH) * scale.value
  return effW > stageW + 1 || effH > stageH + 1
})

const canZoomOut = computed(() => scale.value > 1.01 && !canPan.value)

const contentStyle = computed(() => ({
  transform: `translate3d(${panX.value}px, ${panY.value}px, 0) scale(${scale.value}) rotate(${rotate.value}deg)`,
}))

const tileStyle = computed(() => {
  const tile = activeTile.value
  const prov = props.provider
  if (!tile || !prov || prov.origWidth <= 0 || prov.origHeight <= 0) return undefined
  return {
    left: `${(tile.sx / prov.origWidth) * 100}%`,
    top: `${(tile.sy / prov.origHeight) * 100}%`,
    width: `${(tile.sw / prov.origWidth) * 100}%`,
    height: `${(tile.sh / prov.origHeight) * 100}%`,
  }
})

function clearActiveTile(): void {
  const prev = activeTile.value
  if (prev) {
    activeTile.value = null
    prev.revoke()
  }
}

function cancelPendingTile(): void {
  if (tileTimer) {
    window.clearTimeout(tileTimer)
    tileTimer = 0
  }
  tileSeq++
  tileAbort?.abort()
  tileAbort = null
}

function clampPan(nextX: number, nextY: number, nextScale = scale.value): { x: number; y: number } {
  const stage = stageEl.value
  const img = baseImgEl.value
  if (!stage || !img || img.offsetWidth === 0 || img.offsetHeight === 0) {
    return { x: nextX, y: nextY }
  }
  const stageW = stage.clientWidth
  const stageH = stage.clientHeight
  const rot = ((rotate.value % 360) + 360) % 360
  const swapped = rot === 90 || rot === 270
  const effW = (swapped ? img.offsetHeight : img.offsetWidth) * nextScale
  const effH = (swapped ? img.offsetWidth : img.offsetHeight) * nextScale
  const limitX = effW <= stageW ? 0 : (effW - stageW) / 2 + 48
  const limitY = effH <= stageH ? 0 : (effH - stageH) / 2 + 48
  return {
    x: limitX === 0 ? 0 : Math.min(limitX, Math.max(-limitX, nextX)),
    y: limitY === 0 ? 0 : Math.min(limitY, Math.max(-limitY, nextY)),
  }
}

function computeVisibleSourceRegion(): {
  sx: number
  sy: number
  sw: number
  sh: number
  outW: number
  outH: number
} | null {
  const prov = props.provider
  const stage = stageEl.value
  const img = baseImgEl.value
  if (!prov || !prov.canRefine || !stage || !img) return null

  const displayW = img.offsetWidth
  const displayH = img.offsetHeight
  if (displayW <= 0 || displayH <= 0 || prov.origWidth <= 0 || prov.origHeight <= 0) return null

  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  const renderedPxWidth = displayW * scale.value * dpr
  if (renderedPxWidth <= prov.baseWidth * REFINE_THRESHOLD_RATIO) {
    return null
  }

  const stageW = stage.clientWidth
  const stageH = stage.clientHeight
  const padX = stageW * 0.12
  const padY = stageH * 0.12
  const halfW = stageW / 2 + padX
  const halfH = stageH / 2 + padY

  const corners: Array<[number, number]> = [
    [-halfW, -halfH],
    [halfW, -halfH],
    [-halfW, halfH],
    [halfW, halfH],
  ]

  const rot = ((rotate.value % 360) + 360) % 360
  let minU = Infinity
  let minV = Infinity
  let maxU = -Infinity
  let maxV = -Infinity

  for (const [dx, dy] of corners) {
    const rX = (dx - panX.value) / scale.value
    const rY = (dy - panY.value) / scale.value
    let u = rX
    let v = rY
    if (rot === 90) {
      u = rY
      v = -rX
    } else if (rot === 180) {
      u = -rX
      v = -rY
    } else if (rot === 270) {
      u = -rY
      v = rX
    }
    if (u < minU) minU = u
    if (v < minV) minV = v
    if (u > maxU) maxU = u
    if (v > maxV) maxV = v
  }

  const minImgX = Math.max(0, minU + displayW / 2)
  const minImgY = Math.max(0, minV + displayH / 2)
  const maxImgX = Math.min(displayW, maxU + displayW / 2)
  const maxImgY = Math.min(displayH, maxV + displayH / 2)
  if (maxImgX <= minImgX || maxImgY <= minImgY) return null

  const sx = Math.max(0, Math.floor((minImgX / displayW) * prov.origWidth))
  const sy = Math.max(0, Math.floor((minImgY / displayH) * prov.origHeight))
  const ex = Math.min(prov.origWidth, Math.ceil((maxImgX / displayW) * prov.origWidth))
  const ey = Math.min(prov.origHeight, Math.ceil((maxImgY / displayH) * prov.origHeight))
  const sw = Math.max(1, ex - sx)
  const sh = Math.max(1, ey - sy)

  const outW = Math.max(1, Math.min(sw, Math.ceil((sw / prov.origWidth) * displayW * scale.value * dpr)))
  const outH = Math.max(1, Math.min(sh, Math.ceil((sh / prov.origHeight) * displayH * scale.value * dpr)))
  return { sx, sy, sw, sh, outW, outH }
}

function tileCoversRegion(
  tile: HighResTile,
  req: { sx: number; sy: number; sw: number; sh: number; outW: number; outH: number },
): boolean {
  const coversBounds =
    tile.sx <= req.sx &&
    tile.sy <= req.sy &&
    tile.sx + tile.sw >= req.sx + req.sw &&
    tile.sy + tile.sh >= req.sy + req.sh
  if (!coversBounds) return false

  const tileDensityX = tile.outW / tile.sw
  const reqDensityX = req.outW / req.sw
  const tileDensityY = tile.outH / tile.sh
  const reqDensityY = req.outH / req.sh
  return tileDensityX >= reqDensityX * 0.9 && tileDensityY >= reqDensityY * 0.9
}

function scheduleTileRefine(): void {
  if (tileTimer) {
    window.clearTimeout(tileTimer)
    tileTimer = 0
  }
  const prov = props.provider
  if (!prov || !prov.canRefine) {
    clearActiveTile()
    return
  }

  tileTimer = window.setTimeout(() => {
    tileTimer = 0
    const req = computeVisibleSourceRegion()
    if (!req) {
      tileSeq++
      tileAbort?.abort()
      tileAbort = null
      clearActiveTile()
      return
    }
    if (activeTile.value && tileCoversRegion(activeTile.value, req)) {
      return
    }

    tileAbort?.abort()
    const abort = new AbortController()
    tileAbort = abort
    const seq = ++tileSeq

    void prov
      .renderRegion(req, abort.signal)
      .then(async (tile) => {
        if (!tile) return
        if (seq !== tileSeq || abort.signal.aborted) {
          tile.revoke()
          return
        }
        const preImg = new Image()
        preImg.src = tile.blobUrl
        await preImg.decode().catch(() => {})
        if (seq !== tileSeq || abort.signal.aborted) {
          tile.revoke()
          return
        }
        const prev = activeTile.value
        activeTile.value = tile
        prev?.revoke()
      })
      .catch((err) => {
        if (err instanceof DOMException && err.name === 'AbortError') return
      })
  }, TILE_DEBOUNCE_MS)
}

function zoomTo(nextScaleRaw: number, clientX?: number, clientY?: number): void {
  const nextScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, Number(nextScaleRaw.toFixed(3))))
  const prevScale = scale.value
  if (nextScale === prevScale) return

  const stage = stageEl.value
  if (stage && clientX !== undefined && clientY !== undefined) {
    const rect = stage.getBoundingClientRect()
    const mx = clientX - (rect.left + rect.width / 2)
    const my = clientY - (rect.top + rect.height / 2)
    const ratio = nextScale / prevScale
    const clamped = clampPan(mx - (mx - panX.value) * ratio, my - (my - panY.value) * ratio, nextScale)
    panX.value = clamped.x
    panY.value = clamped.y
  } else {
    const clamped = clampPan(panX.value, panY.value, nextScale)
    panX.value = clamped.x
    panY.value = clamped.y
  }

  scale.value = nextScale
  scheduleTileRefine()
}

function adjustZoom(delta: number): void {
  const step = delta > 0 ? Math.max(BUTTON_STEP, scale.value * 0.25) : -Math.max(BUTTON_STEP, scale.value * 0.2)
  zoomTo(scale.value + step)
}

function resetTransform(): void {
  scale.value = 1
  rotate.value = 0
  panX.value = 0
  panY.value = 0
  lastClickZoomAt = 0
  cancelPendingTile()
  clearActiveTile()
}

function syncMetricsAndClamp(): void {
  const stage = stageEl.value
  const img = baseImgEl.value
  if (stage) {
    stageSize.value = { w: stage.clientWidth, h: stage.clientHeight }
  }
  baseSize.value = {
    w: img?.offsetWidth || 0,
    h: img?.offsetHeight || 0,
  }
  const clamped = clampPan(panX.value, panY.value)
  panX.value = clamped.x
  panY.value = clamped.y
  scheduleTileRefine()
}

function schedulePostReflowSync(): void {
  if (resizeSyncRaf) {
    cancelAnimationFrame(resizeSyncRaf)
  }
  resizeSyncRaf = requestAnimationFrame(() => {
    resizeSyncRaf = 0
    syncMetricsAndClamp()
  })
}

function rotateBy(delta: number): void {
  rotate.value = (rotate.value + delta + 360) % 360
  const clamped = clampPan(panX.value, panY.value)
  panX.value = clamped.x
  panY.value = clamped.y
  scheduleTileRefine()
  void nextTick(() => {
    schedulePostReflowSync()
  })
}

function onWheel(event: WheelEvent): void {
  const factor = event.deltaY < 0 ? 1.15 : 1 / 1.15
  zoomTo(scale.value * factor, event.clientX, event.clientY)
}

function onDoubleClick(event: MouseEvent): void {
  if ((event.target as HTMLElement | null)?.closest('.img-stage__bar')) return
  if (event.target === stageEl.value) return
  if (performance.now() - lastClickZoomAt < 450) return
  if (scale.value !== 1 || rotate.value !== 0 || Math.abs(panX.value) > 2 || Math.abs(panY.value) > 2) {
    resetTransform()
    return
  }
  zoomTo(2.5, event.clientX, event.clientY)
}

function onPointerDown(event: PointerEvent): void {
  if (event.button !== 0 || dragPointerId !== -1) return
  const target = event.target as HTMLElement | null
  if (target?.closest('.img-stage__bar')) return

  dragPointerId = event.pointerId
  dragStartX = event.clientX
  dragStartY = event.clientY
  dragOriginPanX = panX.value
  dragOriginPanY = panY.value
  dragMoved = false
  dragStartedOnBackdrop = event.target === stageEl.value
  capturedPointer = false
  isDragging.value = canPan.value
}

function onPointerMove(event: PointerEvent): void {
  if (event.pointerId !== dragPointerId) return
  const dx = event.clientX - dragStartX
  const dy = event.clientY - dragStartY
  if (Math.hypot(dx, dy) > 4) {
    dragMoved = true
    if (canPan.value && !capturedPointer) {
      isDragging.value = true
      try {
        stageEl.value?.setPointerCapture(event.pointerId)
        capturedPointer = true
      } catch {
        // 忽略无效指针捕获异常
      }
    }
  }
  if (!isDragging.value) return
  const clamped = clampPan(dragOriginPanX + dx, dragOriginPanY + dy)
  panX.value = clamped.x
  panY.value = clamped.y
}

function releaseStagePointer(pointerId: number): void {
  isDragging.value = false
  dragPointerId = -1
  capturedPointer = false
  if (stageEl.value?.hasPointerCapture(pointerId)) {
    try {
      stageEl.value.releasePointerCapture(pointerId)
    } catch {
      // 忽略已释放指针异常
    }
  }
}

function onPointerUp(event: PointerEvent): void {
  if (event.pointerId !== dragPointerId) return
  const wasBackdrop = dragStartedOnBackdrop
  const moved = dragMoved
  releaseStagePointer(event.pointerId)
  if (!moved && wasBackdrop) {
    emit('backdropClick')
  } else if (!moved && !wasBackdrop) {
    if (scale.value <= 1.01) {
      zoomTo(2.5, event.clientX, event.clientY)
      lastClickZoomAt = performance.now()
    } else if (canZoomOut.value && performance.now() - lastClickZoomAt > 450) {
      resetTransform()
    }
  } else if (moved) {
    scheduleTileRefine()
  }
}

function onPointerCancel(event: PointerEvent): void {
  if (event.pointerId !== dragPointerId) return
  releaseStagePointer(event.pointerId)
}

function onBaseLoad(): void {
  baseSize.value = {
    w: baseImgEl.value?.offsetWidth || 0,
    h: baseImgEl.value?.offsetHeight || 0,
  }
  scheduleTileRefine()
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === '+' || event.key === '=') {
    event.preventDefault()
    adjustZoom(0.25)
  } else if (event.key === '-') {
    event.preventDefault()
    adjustZoom(-0.25)
  } else if (event.key === '0') {
    event.preventDefault()
    resetTransform()
  } else if (event.key === 'r' || event.key === 'R') {
    event.preventDefault()
    rotateBy(90)
  }
}

watch(
  () => props.resetKey ?? props.src,
  () => {
    resetTransform()
  },
)

watch(
  () => props.provider,
  () => {
    scheduleTileRefine()
  },
)

watch(
  [stageEl, baseImgEl],
  ([stage, img], _prev, onCleanup) => {
    if (!stage || typeof ResizeObserver === 'undefined') return
    resizeObserver?.disconnect()
    resizeObserver = new ResizeObserver(() => {
      syncMetricsAndClamp()
      schedulePostReflowSync()
    })
    resizeObserver.observe(stage)
    if (img) {
      resizeObserver.observe(img)
    }
    syncMetricsAndClamp()
    onCleanup(() => {
      if (resizeSyncRaf) {
        cancelAnimationFrame(resizeSyncRaf)
        resizeSyncRaf = 0
      }
      resizeObserver?.disconnect()
      resizeObserver = null
    })
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  cancelPendingTile()
  clearActiveTile()
  if (resizeSyncRaf) {
    cancelAnimationFrame(resizeSyncRaf)
    resizeSyncRaf = 0
  }
  resizeObserver?.disconnect()
  resizeObserver = null
})

defineExpose({ handleKeydown: onKeydown })
</script>

<template>
  <div
    ref="stageEl"
    class="img-stage"
    :class="{ 'is-dragging': isDragging && canPan, 'can-pan': canPan, 'can-zoom-out': canZoomOut }"
    @wheel.prevent="onWheel"
    @dblclick="onDoubleClick"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="onPointerUp"
    @pointercancel="onPointerCancel"
    @lostpointercapture="onPointerCancel"
  >
    <div class="img-stage__content" :style="contentStyle">
      <img
        ref="baseImgEl"
        :src="src"
        :alt="alt"
        class="img-stage__base"
        :style="baseImgStyle"
        draggable="false"
        @load="onBaseLoad"
      />
      <img
        v-if="activeTile"
        :src="activeTile.blobUrl"
        alt=""
        aria-hidden="true"
        class="img-stage__tile"
        draggable="false"
        :style="tileStyle"
      />
    </div>

    <div class="img-stage__bar" role="toolbar" aria-label="图片缩放与旋转" @dblclick.stop>
      <button
        type="button"
        class="img-pill-btn"
        title="缩小 (-)"
        aria-label="缩小"
        :disabled="scale <= MIN_SCALE"
        @click="adjustZoom(-0.25)"
      >
        <AppIcon name="minus" :size="15" />
      </button>
      <button
        type="button"
        class="img-pill-btn img-pill-btn--label"
        title="还原比例与角度 (0)"
        @click="resetTransform"
      >
        {{ Math.round(scale * 100) }}%
      </button>
      <button
        type="button"
        class="img-pill-btn"
        title="放大 (+)"
        aria-label="放大"
        :disabled="scale >= MAX_SCALE"
        @click="adjustZoom(0.25)"
      >
        <AppIcon name="plus" :size="15" />
      </button>
      <span class="img-stage__sep" aria-hidden="true" />
      <button
        type="button"
        class="img-pill-btn"
        title="逆时针旋转 90°"
        aria-label="逆时针旋转 90°"
        @click="rotateBy(-90)"
      >
        <AppIcon name="ri-anticlockwise-line" :size="15" />
      </button>
      <button
        type="button"
        class="img-pill-btn"
        title="顺时针旋转 90° (R)"
        aria-label="顺时针旋转 90°"
        @click="rotateBy(90)"
      >
        <AppIcon name="ri-clockwise-line" :size="15" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.img-stage {
  position: relative;
  width: 100%;
  height: 100%;
  padding: var(--sp-2) var(--sp-3) 64px;
  container-type: size;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  user-select: none;
  touch-action: none;
  cursor: default;
}

.img-stage__content {
  position: relative;
  display: inline-block;
  transform-origin: center center;
  will-change: transform;
  cursor: zoom-in;
}

.img-stage.can-zoom-out .img-stage__content {
  cursor: zoom-out;
}

.img-stage.can-pan,
.img-stage.can-pan .img-stage__content {
  cursor: grab;
}

.img-stage.is-dragging,
.img-stage.is-dragging .img-stage__content {
  cursor: grabbing;
}

.img-stage:not(.is-dragging) .img-stage__content {
  transition: transform 0.08s ease-out;
}

.img-stage__base {
  display: block;
  max-width: max(80px, calc(100cqw - 24px));
  max-height: max(80px, calc(100cqh - 76px));
  width: auto;
  height: auto;
  border-radius: var(--r-sm);
  box-shadow: 0 20px 56px rgba(0, 0, 0, 0.55);
  pointer-events: none;
}

.img-stage__tile {
  position: absolute;
  display: block;
  max-width: none;
  max-height: none;
  pointer-events: none;
}

.img-stage__bar {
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
  cursor: default;
}

.img-pill-btn {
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

.img-pill-btn:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.14);
}

.img-pill-btn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.img-pill-btn:focus-visible {
  outline: none;
  box-shadow: none;
  border-color: var(--c-accent);
}

.img-pill-btn--label {
  min-width: 50px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.img-stage__sep {
  width: 1px;
  height: 14px;
  margin: 0 2px;
  background: rgba(255, 255, 255, 0.18);
}
</style>
