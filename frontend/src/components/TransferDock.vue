<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import { formatBytes } from '@/lib/format'
import { summarizeTransferProgress, type TransferProgressItem } from '@/lib/transferProgress'
import { useDownloads } from '@/stores/downloads'
import { useUploads, type UploadItem } from '@/stores/uploads'

const uploads = useUploads()
const downloads = useDownloads()
const directions = [
  { id: 'upload', label: '上传', icon: 'upload-2-line', store: uploads },
  { id: 'download', label: '下载', icon: 'download-2-line', store: downloads },
] as const
type Direction = typeof directions[number]['id']
type Tone = 'active' | 'success' | 'danger' | 'browser' | 'neutral'

interface TransferRow {
  id: string
  fileName: string
  stem: string
  extension: string
  label: string
  detail: string
  tone: Tone
  progress?: number | null
  cancel?: () => void
  retry?: () => void
  remove?: () => void
}

const selected = ref<Direction>('upload')
const collapsed = ref(false)
const launcher = ref<HTMLButtonElement | null>(null)
const tabList = ref<HTMLElement | null>(null)
const body = ref<HTMLElement | null>(null)
const activeCount = computed(() => uploads.activeCount.value + downloads.activeCount.value)
const recordCount = computed(() => uploads.items.value.length + downloads.items.value.length)
const finishedCount = computed(() => recordCount.value - activeCount.value)

const transferProgress = shallowRef(summarizeTransferProgress([]))
const receivingDownload = computed(() => downloads.items.value.some((item) => item.status === 'running' && item.received > 0))
const waitingForData = computed(() => transferProgress.value.percent === 0 &&
  uploads.activeCount.value === 0 && !receivingDownload.value)
const transferPercent = computed(() => waitingForData.value ? null : transferProgress.value.percent)
const launcherStatus = computed(() => {
  if (!activeCount.value) return '传输'
  if (waitingForData.value) return '等待数据'
  return transferPercent.value === 100 ? '处理中' : '传输中'
})
const launcherPercent = computed(() => {
  if (transferPercent.value === null) return null
  return transferPercent.value === 0 && receivingDownload.value ? '<1%' : `${transferPercent.value}%`
})

watch(
  () => [
    ...uploads.items.value.map<TransferProgressItem>((item) => {
      const active = item.status === 'queued' || item.status === 'running'
      return {
        id: item.id,
        state: active ? 'active' : item.dedup ? 'skipped' : item.status === 'done' ? 'done' : 'stopped',
        totalBytes: item.file.size,
        transferredBytes: item.sent,
      }
    }),
    ...downloads.items.value.map<TransferProgressItem>((item) => {
      const active = item.status === 'preparing' || item.status === 'running'
      return {
        id: item.id,
        state: active ? 'active' : item.status === 'done' ? 'done' : 'stopped',
        totalBytes: item.status === 'running' ? item.size : undefined,
        transferredBytes: item.received,
      }
    }),
  ],
  (items) => { transferProgress.value = summarizeTransferProgress(items, transferProgress.value) },
  { immediate: true },
)

const launcherLabel = computed(() => {
  if (!activeCount.value) return `展开传输任务，${recordCount.value} 条记录`
  const label = `展开传输任务，${activeCount.value} 项进行中`
  return launcherPercent.value === null ? label : `${label}，页面传输进度 ${launcherPercent.value}`
})

watch(
  () => [uploads.items.value.length, downloads.items.value.length] as const,
  ([uploadCount, downloadCount], [previousUploads, previousDownloads]) => {
    const firstTransfer = previousUploads + previousDownloads === 0
    if (firstTransfer) collapsed.value = false
    const current = selected.value === 'upload' ? uploads : downloads
    if (!firstTransfer && current.activeCount.value > 0 && !collapsed.value) return
    if (downloadCount > previousDownloads) selected.value = 'download'
    else if (uploadCount > previousUploads) selected.value = 'upload'
  },
)

watch(selected, () => { body.value?.scrollTo(0, 0) }, { flush: 'post' })

function onTabKeydown(event: KeyboardEvent): void {
  switch (event.key) {
    case 'Home':
      selected.value = 'upload'
      break
    case 'End':
      selected.value = 'download'
      break
    case 'ArrowRight':
    case 'ArrowLeft':
      selected.value = selected.value === 'upload' ? 'download' : 'upload'
      break
    default:
      return
  }
  event.preventDefault()
  focusSelectedTab()
}

function focusSelectedTab(): void {
  tabList.value?.querySelector<HTMLElement>(`#transfer-tab-${selected.value}`)?.focus()
}

async function setCollapsed(value: boolean): Promise<void> {
  if (collapsed.value === value) return
  collapsed.value = value
  await nextTick()
  if (value) launcher.value?.focus()
  else focusSelectedTab()
}

const uploadLabels: Record<UploadItem['status'], string> = {
  queued: '等待上传',
  running: '上传中',
  done: '上传完成',
  error: '上传失败',
  canceled: '已取消',
}
const uploadPhases: Record<UploadItem['phase'], string> = {
  hashing: '校验中',
  uploading: '上传中',
  finishing: '保存中',
  done: '上传完成',
}
const downloadLabels = {
  preparing: '准备下载',
  running: '下载中',
  done: '下载完成',
  browser: '请查看浏览器下载列表',
  error: '下载失败',
  canceled: '已取消',
}

const downloadTones: Record<keyof typeof downloadLabels, Tone> = {
  preparing: 'active',
  running: 'active',
  done: 'success',
  browser: 'browser',
  error: 'danger',
  canceled: 'neutral',
}

function fileNameParts(fileName: string) {
  const dot = fileName.lastIndexOf('.')
  const extension = dot > 0 && /^\.[^\s.]{1,12}$/u.test(fileName.slice(dot))
    ? fileName.slice(dot)
    : ''
  return { fileName, stem: extension ? fileName.slice(0, dot) : fileName, extension }
}

const rows = computed<TransferRow[]>(() => {
  if (selected.value === 'upload') {
    return uploads.items.value.map((item) => {
      const running = item.status === 'running'
      const active = running || item.status === 'queued'
      const transferring = running && item.phase === 'uploading'
      return {
        id: item.id,
        ...fileNameParts(item.fileName),
        label: running ? uploadPhases[item.phase] : item.dedup ? '秒传完成' : uploadLabels[item.status],
        detail: item.errorMessage || (transferring
          ? `${formatBytes(item.sent)} / ${formatBytes(item.file.size)}`
          : formatBytes(item.file.size)),
        tone: active ? 'active' : item.status === 'done' ? 'success' : item.status === 'error' ? 'danger' : 'neutral',
        progress: running ? (transferring ? item.ratio : null) : undefined,
        cancel: active && item.canCancel ? () => uploads.cancelUpload(item.id) : undefined,
        retry: item.status === 'error' ? () => uploads.retryUpload(item.id) : undefined,
        remove: !active ? () => uploads.removeUpload(item.id) : undefined,
      }
    })
  }
  return downloads.items.value.map((item) => {
    const running = item.status === 'running'
    const active = running || item.status === 'preparing'
    const waiting = running && item.received === 0
    const saving = running && item.size !== undefined && item.received === item.size && !waiting
    const size = item.size === undefined ? '' : formatBytes(item.size)
    return {
      id: item.id,
      ...fileNameParts(item.fileName),
      label: waiting ? '等待数据' : saving ? '保存中' : downloadLabels[item.status],
      detail: item.errorMessage || (running && !waiting && size ? `${formatBytes(item.received)} / ${size}` : size),
      tone: downloadTones[item.status],
      progress: active ? (running && !waiting && item.size ? item.received / item.size : null) : undefined,
      cancel: running ? () => downloads.cancel(item.id) : undefined,
      remove: !active ? () => downloads.remove(item.id) : undefined,
    }
  })
})

function clearFinished(): void {
  focusSelectedTab()
  uploads.clearFinishedUploads()
  downloads.clearFinished()
}

function percent(ratio: number): number {
  return Math.floor(Math.max(0, Math.min(1, ratio)) * 100)
}
</script>

<template>
  <section
    v-if="recordCount"
    class="dock"
    :class="{ 'dock--collapsed': collapsed }"
    aria-label="传输任务"
    @keydown.esc.stop="setCollapsed(true)"
  >
    <button
      v-if="collapsed"
      ref="launcher"
      type="button"
      class="dock__launcher"
      :aria-label="launcherLabel"
      aria-controls="transfer-dock-content"
      aria-expanded="false"
      @click="setCollapsed(false)"
    >
      <span
        v-if="transferPercent !== null"
        class="dock__fill"
        :class="{ 'dock__fill--flowing': transferPercent > 0 && transferPercent < 100 }"
        :style="{ transform: `translateX(${transferPercent - 100}%)` }"
        aria-hidden="true"
      >
        <template v-if="transferPercent > 0 && transferPercent < 100">
          <span v-for="layer in ['rear', 'front']" :key="layer" class="dock__water" :class="`dock__water--${layer}`">
            <svg class="dock__wave" viewBox="0 0 24 128" preserveAspectRatio="none">
              <path d="M12 0 C16 11 16 21 12 32 S8 53 12 64 C16 75 16 85 12 96 S8 117 12 128 H0 V0 Z" />
            </svg>
          </span>
        </template>
      </span>
      <span class="dock__launcher-content">
        <AppIcon name="arrow-up-down-line" :size="16" />
        <span>{{ launcherStatus }}</span>
        <span class="dock__count dock__launcher-value" :class="{ 'dock__launcher-percent': launcherPercent !== null }">
          {{ launcherPercent ?? (activeCount || recordCount) }}
        </span>
      </span>
    </button>

    <div v-show="!collapsed" id="transfer-dock-content" class="dock__content">
      <div class="dock__toolbar">
        <div ref="tabList" class="dock__tabs" role="tablist" aria-label="传输类型" @keydown="onTabKeydown">
          <button
            v-for="direction in directions"
            :id="`transfer-tab-${direction.id}`"
            :key="direction.id"
            type="button"
            role="tab"
            aria-controls="transfer-dock-list"
            :aria-selected="selected === direction.id"
            :tabindex="selected === direction.id ? 0 : -1"
            @click="selected = direction.id"
          >
            <AppIcon :name="direction.icon" :size="16" />
            {{ direction.label }}
            <span v-if="direction.store.items.value.length" class="dock__count">
              {{ direction.store.items.value.length }}
            </span>
          </button>
        </div>

        <div class="dock__actions">
          <button
            v-if="finishedCount"
            type="button"
            class="dock__action"
            aria-label="清理记录"
            title="清理上传和下载的已结束记录"
            @click="clearFinished"
          >
            <AppIcon name="eraser-line" :size="16" />
          </button>
          <button
            type="button"
            class="dock__action"
            aria-label="收起传输任务"
            aria-controls="transfer-dock-content"
            aria-expanded="true"
            title="收起"
            @click="setCollapsed(true)"
          >
            <AppIcon name="chevronDown" :size="16" />
          </button>
        </div>
      </div>

      <div
        id="transfer-dock-list"
        ref="body"
        class="dock__body"
        role="tabpanel"
        :aria-labelledby="`transfer-tab-${selected}`"
        tabindex="0"
      >
        <p v-if="!rows.length" class="dock__empty">
          <AppIcon :name="selected === 'upload' ? 'upload-2-line' : 'download-2-line'" :size="16" />
          暂无{{ selected === 'upload' ? '上传' : '下载' }}任务
        </p>

        <ul v-else class="dock__list">
          <li v-for="row in rows" :key="row.id" class="dock__item">
            <span class="dock__file">
              <FileKindIcon :name="row.fileName" :size="20" />
            </span>
            <div class="dock__info">
              <span :id="`transfer-name-${row.id}`" class="dock__name" :title="row.fileName">
                <span class="truncate" v-text="row.stem" />
                <span v-if="row.extension" class="dock__extension" v-text="row.extension" />
              </span>
              <div class="dock__meta">
                <span
                  class="dock__status"
                  :class="`dock__status--${row.tone}`"
                >
                  {{ row.label }}
                </span>
                <span v-if="row.detail && row.tone !== 'danger'" class="dock__detail">{{ row.detail }}</span>
              </div>
              <p v-if="row.detail && row.tone === 'danger'" class="dock__error">
                {{ row.detail }}
              </p>
              <div v-if="row.progress !== undefined" class="dock__meter">
                <div
                  class="progress dock__progress"
                  role="progressbar"
                  :aria-label="`${row.fileName}的传输进度`"
                  :aria-valuenow="row.progress === null ? undefined : percent(row.progress)"
                  :aria-valuetext="row.progress === null ? row.label : undefined"
                >
                  <div
                    class="progress__bar"
                    :class="{ 'progress__bar--indeterminate': row.progress === null }"
                    :style="row.progress === null ? undefined : { width: `${percent(row.progress)}%` }"
                  />
                </div>
                <span v-if="row.progress !== null" class="dock__percent" aria-hidden="true">
                {{ row.progress > 0 && percent(row.progress) === 0 ? '<1%' : `${percent(row.progress)}%` }}
                </span>
              </div>
            </div>
            <div v-if="row.cancel || row.retry || row.remove" class="dock__actions">
              <button
                v-if="row.cancel"
                type="button"
                class="dock__action"
                aria-label="取消"
                :aria-describedby="`transfer-name-${row.id}`"
                title="取消传输"
                @click="row.cancel()"
              >
                <AppIcon name="stop-circle-line" :size="16" />
              </button>
              <button
                v-if="row.retry"
                type="button"
                class="dock__action"
                aria-label="重试"
                :aria-describedby="`transfer-name-${row.id}`"
                title="重试上传"
                @click="row.retry()"
              >
                <AppIcon name="refresh" :size="16" />
              </button>
              <button
                v-if="row.remove"
                type="button"
                class="dock__action"
                aria-label="移除"
                :aria-describedby="`transfer-name-${row.id}`"
                title="移除记录"
                @click="row.remove()"
              >
                <AppIcon name="close" :size="16" />
              </button>
            </div>
          </li>
        </ul>
      </div>
    </div>
  </section>
</template>

<style scoped>
.dock {
  --dock-control-size: 32px;
  position: fixed;
  inset-inline-end: max(var(--sp-4), env(safe-area-inset-right, 0px));
  bottom: calc(var(--sp-4) + env(safe-area-inset-bottom, 0px));
  z-index: var(--z-dock);
  width: min(384px, calc(100vw - 2 * var(--sp-4)));
  overflow: hidden;
  border: 1px solid var(--c-border);
  border-radius: var(--r-lg);
  background: var(--c-surface);
  box-shadow: var(--shadow-md);
}

.dock--collapsed { width: auto; border-radius: var(--r-pill); }

.dock button {
  border: 0;
  background: transparent;
  font: inherit;
  cursor: pointer;
  transition: background-color .12s ease, color .12s ease;
}

.dock button:focus-visible,
.dock__body:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: -2px;
}

.dock .dock__launcher {
  position: relative;
  display: flex;
  align-items: center;
  min-height: var(--dock-control-size);
  overflow: hidden;
  padding: 0 var(--sp-3);
  border-radius: inherit;
  color: var(--c-text);
  font-size: var(--fs-sm);
  font-weight: 550;
}

.dock__launcher-content {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.dock__launcher .icon { color: var(--c-accent); }

.dock__launcher-value {
  min-width: 4ch;
  text-align: end;
}

.dock__launcher-percent { color: var(--c-text); font-weight: 620; }

.dock__fill {
  position: absolute;
  inset: 0;
  color: color-mix(in srgb, var(--c-accent) 38%, var(--c-surface));
  pointer-events: none;
  transition: transform .45s ease-out;
}

.dock__fill:not(.dock__fill--flowing) {
  background: currentColor;
}

.dock__water {
  position: absolute;
  inset: 0;
  --dock-wave-width: 24px;
}

.dock__water::before {
  position: absolute;
  inset: 0;
  right: calc(var(--dock-wave-width) / 2 - 1px);
  background: currentColor;
  content: '';
}

.dock__water--rear {
  --dock-wave-width: 20px;
  color: color-mix(in srgb, var(--c-accent) 20%, var(--c-surface));
  transform: translateX(1.5px);
}

.dock__wave {
  position: absolute;
  top: 0;
  right: calc(var(--dock-wave-width) / -2);
  width: var(--dock-wave-width);
  height: 400%;
  fill: currentColor;
  animation: dock-ripple 3.2s linear -0.45s infinite;
}

.dock__water--rear .dock__wave {
  animation-duration: 4s;
  animation-delay: -1s;
  animation-direction: reverse;
}

@keyframes dock-ripple {
  to { transform: translateY(-50%); }
}

.dock__toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: 7px var(--sp-3);
  border-bottom: 1px solid var(--c-border-line);
}

.dock__actions {
  display: flex;
  align-items: center;
  gap: 2px;
}

.dock__tabs {
  display: flex;
  gap: var(--sp-2);
}

.dock__tabs button {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: var(--dock-control-size);
  padding: 0 6px;
  white-space: nowrap;
  border-radius: var(--r-sm);
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 500;
}

.dock__tabs button[aria-selected='true'] {
  color: var(--c-accent);
  font-weight: 600;
}

.dock__tabs button[aria-selected='true']::after {
  position: absolute;
  inset-inline: 6px;
  bottom: 0;
  height: 2px;
  border-radius: 2px;
  background: currentColor;
  content: '';
}

.dock__count {
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.dock .dock__action {
  display: grid;
  place-items: center;
  width: var(--dock-control-size);
  height: var(--dock-control-size);
  padding: 0;
  border-radius: var(--r-sm);
  color: var(--c-text-muted);
}

.dock .dock__action:hover,
.dock .dock__launcher:hover {
  color: var(--c-text);
  background: var(--c-hover);
}

.dock__tabs button:not([aria-selected='true']):hover { color: var(--c-text); }

.dock__body {
  max-height: min(272px, 48dvh);
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
}

.dock__list {
  margin: 0;
  padding: 4px var(--sp-3);
  list-style: none;
}

.dock__item {
  display: grid;
  grid-template-columns: 38px minmax(0, 1fr) auto;
  align-items: start;
  gap: var(--sp-3);
  padding: 9px 0;
}

.dock__item + .dock__item { border-top: 1px solid var(--c-border-line); }

.dock__file {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  border-radius: var(--r-md);
  background: var(--c-surface-sunken);
}

.dock__info { min-width: 0; }

.dock__name {
  display: flex;
  color: var(--c-text);
  font-size: var(--fs-sm);
  font-weight: 550;
  line-height: 21px;
}

.dock__name .truncate { min-width: 0; }
.dock__extension { flex: none; }

.dock__meta {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 2px 7px;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  line-height: 19px;
}

.dock__status { flex: none; }
.dock__status--active, .dock__status--browser { color: var(--c-accent); }
.dock__status--success { color: var(--c-success); }
.dock__status--danger, .dock__error { color: var(--c-danger); }

.dock__detail {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.dock__detail::before {
  content: '';
  flex: none;
  align-self: center;
  width: 3px;
  height: 3px;
  border-radius: 50%;
  background: var(--c-border-strong);
}

.dock__error {
  margin: 2px 0 0;
  font-size: var(--fs-xs);
  line-height: 19px;
  overflow-wrap: anywhere;
}

.dock__meter {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-height: 16px;
  margin-top: 3px;
}

.dock__progress {
  flex: 1;
  height: 4px;
}

.dock__percent {
  min-width: 4ch;
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  text-align: end;
}

.dock__progress .progress__bar { border-radius: inherit; }

.dock__empty {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  margin: 0;
  padding: 20px var(--sp-3);
  color: var(--c-text-muted);
  font-size: var(--fs-sm);
}

@media (max-width: 480px) {
  .dock {
    inset-inline-end: max(var(--sp-2), env(safe-area-inset-right, 0px));
    bottom: calc(var(--sp-2) + env(safe-area-inset-bottom, 0px));
    width: min(384px, calc(100vw - 2 * var(--sp-2)));
  }
  .dock--collapsed { width: auto; }
}

@media (pointer: coarse) {
  .dock { --dock-control-size: 36px; }
}

@media (prefers-reduced-motion: reduce) {
  .dock button, .dock__progress .progress__bar, .dock__fill, .dock__wave {
    animation: none;
    transition: none;
  }
}
</style>
