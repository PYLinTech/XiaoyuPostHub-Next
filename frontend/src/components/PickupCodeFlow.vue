<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '@/components/ui/AppButton.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FilePreviewModal from '@/components/FilePreviewModal.vue'
import { api, ApiError } from '@/api/client'
import type { DeliveryPlan, PickupCodeInfo, PickupResolveResult, ShareNodeItem, SharePublicMeta } from '@/api/types'
import { buildDeliveryParams, downloadWithPlan } from '@/delivery/client'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { baseName, formatBytes, formatTime } from '@/lib/format'
import { detectPreviewKind, isStreamPreviewKind } from '@/lib/previewKind'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const emit = defineEmits<{ resolved: [active: boolean] }>()

const route = useRoute()
const router = useRouter()
const session = useSession()
const toasts = useToasts()
const resolveGate = createRequestGate()

const CODE_LEN = 6

const cells = ref<string[]>(Array.from({ length: CODE_LEN }, () => ''))
const cellIndices = Array.from({ length: CODE_LEN }, (_, index) => index)
const code = computed(() => cells.value.join(''))
const resolving = ref(false)
const downloading = ref(false)
const previewOpen = ref(false)
const meta = ref<SharePublicMeta | null>(null)
const nodes = ref<ShareNodeItem[]>([])
const pickup = ref<PickupCodeInfo | null>(null)

const primaryNode = computed(() => nodes.value[0] ?? null)
const hasResult = computed(() => Boolean(meta.value && (!isFileShare.value || primaryNode.value)))
const fileName = computed(() => {
  if (primaryNode.value) return primaryNode.value.name || baseName(primaryNode.value.path)
  return meta.value?.name || ''
})
const isFileShare = computed(() => meta.value?.kind === 'file')

watch(
  hasResult,
  (active) => {
    emit('resolved', active)
  },
  { immediate: true },
)

const remainingDeliveries = computed(() => {
  const current = meta.value
  const p = pickup.value
  const shareRem =
    current && current.maxDownloads !== null
      ? Math.max(0, current.maxDownloads - current.downloads)
      : null
  const pickupRem =
    p && p.maxUses > 0
      ? Math.max(0, p.maxUses - p.usedCount)
      : null
  if (shareRem === null && pickupRem === null) {
    return '不限'
  }
  const eff =
    shareRem !== null && pickupRem !== null
      ? Math.min(shareRem, pickupRem)
      : (shareRem ?? pickupRem ?? 0)
  return `${eff} 次`
})

const expiresLabel = computed(() => {
  const expiresAt = meta.value?.expiresAt
  return expiresAt !== null && expiresAt !== undefined ? formatTime(expiresAt) : '永久有效'
})

const canPreview = computed(() => {
  const current = meta.value
  if (!current || current.kind !== 'file') {
    return false
  }
  return session.state.authenticated || session.state.setup?.guestPreview !== false
})

const canDownload = computed(() => {
  if (!meta.value) return false
  return session.state.authenticated || session.state.setup?.guestDownload !== false
})

const deliveryLimitReached = computed(() => {
  const current = meta.value
  if (current && current.maxDownloads !== null && current.downloads >= current.maxDownloads) {
    return true
  }
  if (pickup.value && pickup.value.maxUses > 0 && pickup.value.usedCount >= pickup.value.maxUses) {
    return true
  }
  return false
})

function normalizeCode(raw: string): string {
  return raw.replace(/\s+/g, '').toUpperCase()
}

function clearResolvedOnDiverge(): void {
  if (resolving.value) {
    resolveGate.next()
    resolving.value = false
  }
  if (pickup.value && code.value !== pickup.value.code) {
    meta.value = null
    nodes.value = []
    pickup.value = null
    previewOpen.value = false
  }
}

function fill(raw: string): void {
  const value = normalizeCode(raw).slice(0, CODE_LEN)
  cells.value = Array.from({ length: CODE_LEN }, (_, index) => value[index] ?? '')
  clearResolvedOnDiverge()
}

const cellEls = ref<Array<HTMLInputElement | null>>([])

function setCellEl(element: unknown, index: number): void {
  cellEls.value[index] = (element as HTMLInputElement | null) ?? null
}

function focusCell(index: number): void {
  const el = cellEls.value[index]
  el?.focus()
  el?.select()
}

function onCellFocus(event: FocusEvent): void {
  const el = event.target as HTMLInputElement | null
  el?.select()
}

function jump(to: number, event: KeyboardEvent): void {
  if (to < 0 || to >= CODE_LEN) {
    return
  }
  event.preventDefault()
  focusCell(to)
}

function submitIfComplete(): void {
  if (resolving.value || cells.value.some((char) => char === '')) {
    return
  }
  void resolve()
}

function onCellInput(index: number, event: Event): void {
  const element = event.target as HTMLInputElement
  const char = normalizeCode(element.value).slice(-1)
  element.value = char
  cells.value[index] = char
  clearResolvedOnDiverge()
  if (char && index < CODE_LEN - 1) {
    focusCell(index + 1)
  }
  submitIfComplete()
}

function onCellKeydown(index: number, event: KeyboardEvent): void {
  if (event.key === 'Backspace') {
    event.preventDefault()
    const target = lastFilledAtOrBefore(index)
    if (target >= 0) {
      cells.value[target] = ''
      clearResolvedOnDiverge()
      focusCell(target)
    }
    return
  }
  if (event.key === 'ArrowLeft') {
    jump(index - 1, event)
    return
  }
  if (event.key === 'ArrowRight') {
    jump(index + 1, event)
  }
}

function lastFilledAtOrBefore(index: number): number {
  for (let cursor = index; cursor >= 0; cursor -= 1) {
    if (cells.value[cursor]) {
      return cursor
    }
  }
  return -1
}

function onPaste(event: ClipboardEvent): void {
  const text = normalizeCode(event.clipboardData?.getData('text') ?? '')
  if (!text) {
    return
  }
  event.preventDefault()
  fill(text)
  focusCell(Math.min(text.length, CODE_LEN - 1))
  submitIfComplete()
}

async function resolve(input?: string): Promise<void> {
  if (input !== undefined) {
    fill(input)
  }
  const value = code.value
  if (value === '') {
    toasts.error('请输入取件码')
    return
  }
  if (value.length < CODE_LEN) {
    toasts.error('请输入完整的 6 位取件码')
    return
  }
  const token = resolveGate.next()
  resolving.value = true
  try {
    const res = await api.post<PickupResolveResult>(
      `/api/p/${encodeURIComponent(value)}/resolve`,
      undefined,
      false,
    )
    if (!resolveGate.isLatest(token)) return
    meta.value = res.meta
    nodes.value = res.nodes ?? []
    pickup.value = res.pickup ?? null
    if (route.query.code !== value) {
      void router.replace({ query: { code: value } })
    }
  } catch (err) {
    if (!resolveGate.isLatest(token)) return
    logError('pickup-resolve', err)
    meta.value = null
    nodes.value = []
    pickup.value = null
    const msg =
      err instanceof ApiError && (err.status === 403 || err.status === 404)
        ? '取件码无效或已失效'
        : describeError(err)
    toasts.error(msg)
  } finally {
    if (resolveGate.isLatest(token)) {
      resolving.value = false
    }
  }
}

async function requestDownloadDelivery(): Promise<{
  plan: DeliveryPlan
  shareId: string
  pickupCode: string
} | null> {
  const current = meta.value
  const activePickup = pickup.value
  if (!current || !activePickup) return null
  try {
    const params = await buildDeliveryParams({ requireStream: true })
    const plan = await api.post<DeliveryPlan>(
      `/api/p/${encodeURIComponent(activePickup.code)}/download`,
      {
        targetPath: primaryNode.value?.path ?? '',
        ...params,
      },
      false,
    )
    return { plan, shareId: current.id, pickupCode: activePickup.code }
  } catch (err) {
    logError('pickup-delivery', err)
    toasts.error(describeError(err))
    return null
  }
}

async function loadPickupPreviewPlan(opts?: { forceProxyDecrypt?: boolean }): Promise<DeliveryPlan> {
  const current = meta.value
  const activePickup = pickup.value
  if (!current || !activePickup) {
    throw new Error('分享信息已失效')
  }
  const streamPreview = isStreamPreviewKind(detectPreviewKind(fileName.value))
  const params = await buildDeliveryParams({
    requireStream: streamPreview,
    forceProxyDecrypt: opts?.forceProxyDecrypt,
  })
  return api.post<DeliveryPlan>(
    `/api/p/${encodeURIComponent(activePickup.code)}/preview`,
    {
      targetPath: primaryNode.value?.path ?? '',
      ...params,
    },
    false,
  )
}

function openPreview(): void {
  if (!canPreview.value || deliveryLimitReached.value) return
  previewOpen.value = true
}

async function download(): Promise<void> {
  if (downloading.value || !canDownload.value || deliveryLimitReached.value) return
  downloading.value = true
  try {
    const delivered = await requestDownloadDelivery()
    if (!delivered) return
    await downloadWithPlan(delivered.plan, fileName.value || 'download', false)
    if (meta.value?.id === delivered.shareId) {
      meta.value.downloads += 1
    }
    if (pickup.value?.code === delivered.pickupCode) {
      pickup.value.usedCount += 1
    }
  } catch (err) {
    logError('pickup-download', err)
    toasts.error(describeError(err))
  } finally {
    downloading.value = false
  }
}

function openSharePage(): void {
  if (!meta.value) return
  const href = router.resolve(`/s/${meta.value.id}`).href
  window.open(href, '_blank', 'noopener')
}

watch(
  () => route.query.code,
  (preset) => {
    if (typeof preset === 'string' && preset !== '' && normalizeCode(preset) !== pickup.value?.code) {
      void resolve(preset)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  resolveGate.next()
})
</script>

<template>
  <div class="pickup-flow">
    <div class="pickup-flow__panel card">
      <slot name="header" />

      <div class="card__body stack">
        <form class="stack" @submit.prevent="resolve()">
          <div class="code" @paste="onPaste">
            <input
              v-for="index in cellIndices"
              :key="index"
              :ref="(el) => setCellEl(el, index)"
              class="code__cell"
              type="text"
              inputmode="text"
              autocomplete="off"
              autocapitalize="characters"
              spellcheck="false"
              :value="cells[index] ?? ''"
              :aria-label="`取件码第 ${index + 1} 位`"
              @focus="onCellFocus"
              @input="onCellInput(index, $event)"
              @keydown="onCellKeydown(index, $event)"
            />
          </div>
          <AppButton type="submit" variant="primary" block :loading="resolving">提取文件</AppButton>
        </form>
      </div>
    </div>

    <div v-if="hasResult && meta" class="card pickup-result">
      <div class="card__body pickup-result__body">
        <div class="pickup-result__hero">
          <div class="pickup-result__icon">
            <FileKindIcon
              :name="fileName"
              :is-folder="meta.kind === 'folder'"
              :size="22"
            />
          </div>
          <button
            v-if="isFileShare && canPreview"
            type="button"
            class="pickup-file-name"
            @click="openPreview()"
          >
            {{ fileName }}
          </button>
          <h2 v-else class="pickup-result__title">{{ fileName }}</h2>
        </div>

        <div class="pickup-result__facts">
          <div class="pickup-fact">
            <span class="pickup-fact__label">分享者</span>
            <span class="pickup-fact__value">{{ meta.sharerName || '—' }}</span>
          </div>
          <div class="pickup-fact">
            <span class="pickup-fact__label">{{ isFileShare ? '文件大小' : '类型' }}</span>
            <span class="pickup-fact__value" :class="{ mono: isFileShare }">
              {{ isFileShare ? (primaryNode ? formatBytes(primaryNode.size) : '—') : '文件夹' }}
            </span>
          </div>
          <div class="pickup-fact">
            <span class="pickup-fact__label">有效期</span>
            <span class="pickup-fact__value">{{ expiresLabel }}</span>
          </div>
          <div class="pickup-fact">
            <span class="pickup-fact__label">剩余次数</span>
            <span class="pickup-fact__value">{{ remainingDeliveries }}</span>
          </div>
        </div>

        <template v-if="!isFileShare">
          <div class="pickup-result__actions">
            <AppButton
              variant="primary"
              icon="external"
              class="pickup-result__primary"
              @click="openSharePage()"
            >
              前往分享页下载
            </AppButton>
          </div>
        </template>

        <template v-else>
          <p v-if="deliveryLimitReached" class="notice notice--warn">
            分享交付次数已用完，无法继续预览或下载。
          </p>
          <p v-else-if="!canDownload && !canPreview" class="notice notice--warn">
            当前文件不支持在线预览，且分享者未开放下载。
          </p>
          <p v-else-if="!canDownload" class="notice notice--warn">
            分享者未开放下载，可在线预览。
          </p>
          <div class="pickup-result__actions">
            <AppButton
              v-if="canDownload"
              variant="primary"
              icon="download"
              class="pickup-result__primary"
              :loading="downloading"
              :disabled="deliveryLimitReached"
              @click="download()"
            >
              下载文件
            </AppButton>
            <AppButton
              v-if="canPreview"
              :variant="canDownload ? 'default' : 'primary'"
              icon="eye"
              :class="{ 'pickup-result__primary': !canDownload }"
              :disabled="deliveryLimitReached"
              @click="openPreview()"
            >
              预览文件
            </AppButton>
          </div>
        </template>
      </div>
    </div>

    <FilePreviewModal
      :open="previewOpen"
      :file-name="fileName"
      :file-size="primaryNode?.size ?? null"
      :load-plan="loadPickupPreviewPlan"
      :downloadable="canDownload && !deliveryLimitReached"
      @close="previewOpen = false"
      @download-file="download"
    />
  </div>
</template>

<style scoped>
.pickup-flow {
  width: min(440px, 100%);
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.pickup-flow__panel,
.pickup-result {
  width: 100%;
  animation: enter-page 0.44s cubic-bezier(0.2, 0.9, 0.25, 1) both;
}

.pickup-flow__panel form > * {
  animation: enter-item 0.42s cubic-bezier(0.2, 0.9, 0.25, 1) both;
}

.pickup-flow__panel form > *:nth-child(1) {
  animation-delay: 0.18s;
}

.pickup-flow__panel form > *:nth-child(2) {
  animation-delay: 0.26s;
}

@media (prefers-reduced-motion: reduce) {
  .pickup-flow__panel,
  .pickup-result,
  .pickup-flow__panel form > * {
    animation: none;
  }
}

.code {
  display: flex;
  gap: var(--sp-2);
}

.code__cell {
  flex: 1;
  min-width: 0;
  height: 54px;
  padding: 0;
  text-align: center;
  font-family: var(--font-mono);
  font-size: var(--fs-xl);
  text-transform: uppercase;
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-sm);
  outline: none;
  transition: border-color 0.12s ease;
}

.code__cell:hover:not(:focus) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.code__cell:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.pickup-result__body {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.pickup-result__hero {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
}

.pickup-result__icon {
  width: 42px;
  height: 42px;
  border-radius: var(--r-md);
  background: var(--c-accent-weak);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.pickup-result__title,
.pickup-file-name {
  flex: 1;
  min-width: 0;
  margin: 0;
  font-size: var(--fs-md);
  font-weight: 650;
  line-height: 1.35;
  color: var(--c-text);
  word-break: break-word;
  text-align: left;
}

.pickup-file-name {
  font-family: inherit;
  background: none;
  border: 0;
  padding: 0;
  cursor: pointer;
}

.pickup-file-name:hover {
  color: var(--c-accent);
}

.pickup-result__facts {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 1px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-border-line);
  overflow: hidden;
}

.pickup-fact {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: 10px 12px;
  background: var(--c-surface-2);
}

.pickup-fact__label {
  font-size: 11px;
  line-height: 1.2;
  color: var(--c-text-faint);
}

.pickup-fact__value {
  font-size: var(--fs-xs);
  font-weight: 600;
  line-height: 1.35;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

.pickup-result__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.pickup-result__primary {
  flex: 1;
}
</style>
