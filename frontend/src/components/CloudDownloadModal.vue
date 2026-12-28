<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ApiError } from '@/api/client'
import type {
  CloudDownloadConflictAction,
  CloudDownloadState,
  CloudDownloadTask,
} from '@/api/types'
import FolderPicker from '@/components/FolderPicker.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import FormField from '@/components/ui/FormField.vue'
import { describeError, logError } from '@/lib/async'
import { formatBytes, parentPath } from '@/lib/format'
import {
  isCloudDownloadActiveState,
  useCloudDownloads,
  type CloudDownloadFilter,
} from '@/stores/cloudDownloads'
import { useToasts } from '@/stores/toast'

const props = withDefaults(
  defineProps<{
    open: boolean
    defaultParentPath?: string
  }>(),
  {
    defaultParentPath: '/',
  },
)

const emit = defineEmits<{
  close: []
  navigate: [dirPath: string]
}>()

const cloud = useCloudDownloads()
const toasts = useToasts()

// ---------------------------------------------------------------- 表单状态

const urlInputRef = ref<HTMLInputElement | null>(null)
const url = ref('')
const targetDir = ref('/')
const fileName = ref('')
const conflictAction = ref<CloudDownloadConflictAction>('rename')
const pickerOpen = ref(false)
const submitting = ref(false)
const formError = ref('')

const conflictOptions: SelectOption[] = [
  { value: 'rename', label: '自动重命名' },
  { value: 'overwrite', label: '覆盖' },
  { value: 'skip', label: '跳过' },
]

const filterTabs: Array<{ value: CloudDownloadFilter; label: string }> = [
  { value: 'all', label: '全部' },
  { value: 'active', label: '进行中' },
  { value: 'finished', label: '已完成' },
  { value: 'failed', label: '失败' },
]

const stateLabels: Record<CloudDownloadState, string> = {
  queued: '排队中',
  downloading: '下载中',
  saving: '保存中',
  done: '已完成',
  failed: '失败',
  canceled: '已取消',
}

function focusUrlInput(): void {
  void nextTick(() => {
    void nextTick(() => {
      if (props.open) {
        urlInputRef.value?.focus()
      }
    })
  })
}

watch(
  () => props.open,
  (isOpen) => {
    if (!isOpen) return
    targetDir.value = props.defaultParentPath || '/'
    pickerOpen.value = false
    formError.value = ''
    if (!cloud.loaded.value) {
      void cloud.load()
    } else {
      void cloud.refresh()
    }
    focusUrlInput()
  },
  { immediate: true },
)

watch(url, () => {
  if (formError.value) formError.value = ''
})

function onConflictChange(val: string): void {
  if (val === 'rename' || val === 'overwrite' || val === 'skip') {
    conflictAction.value = val
  }
}

function validateUrl(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) {
    return '请输入下载链接'
  }
  if (!/^https?:\/\/\S+$/i.test(trimmed)) {
    return '下载链接须以 http:// 或 https:// 开头'
  }
  return ''
}

function extractErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message
  }
  return describeError(err)
}

async function submitDownload(): Promise<void> {
  if (submitting.value) return
  const trimmedUrl = url.value.trim()
  const localErr = validateUrl(trimmedUrl)
  if (localErr) {
    formError.value = localErr
    urlInputRef.value?.focus()
    return
  }

  formError.value = ''
  submitting.value = true
  try {
    const trimmedName = fileName.value.trim()
    await cloud.create({
      url: trimmedUrl,
      parentPath: targetDir.value || '/',
      ...(trimmedName ? { fileName: trimmedName } : {}),
      conflictAction: conflictAction.value,
    })
    url.value = ''
    fileName.value = ''
    pickerOpen.value = false
    if (cloud.filter.value === 'finished' || cloud.filter.value === 'failed') {
      void cloud.load('all')
    }
    focusUrlInput()
  } catch (err) {
    logError('cloud-download.create', err)
    formError.value = extractErrorMessage(err)
  } finally {
    submitting.value = false
  }
}

// ---------------------------------------------------------------- 任务列表交互

type TaskActionKind = 'cancel' | 'retry' | 'remove'

const busyActions = ref<Record<string, TaskActionKind | undefined>>({})

function setTaskBusy(id: string, action?: TaskActionKind): void {
  const next = { ...busyActions.value }
  if (action) {
    next[id] = action
  } else {
    delete next[id]
  }
  busyActions.value = next
}

function isTaskBusy(id: string): boolean {
  return Boolean(busyActions.value[id])
}

function isTaskActionLoading(id: string, action: TaskActionKind): boolean {
  return busyActions.value[id] === action
}

async function handleFilterChange(nextFilter: CloudDownloadFilter): Promise<void> {
  if (cloud.filter.value === nextFilter && cloud.loaded.value) {
    await cloud.refresh()
    return
  }
  await cloud.load(nextFilter)
}

async function handleCancel(task: CloudDownloadTask): Promise<void> {
  if (isTaskBusy(task.id)) return
  setTaskBusy(task.id, 'cancel')
  try {
    await cloud.cancel(task.id)
    toasts.info('已取消云下载任务')
  } catch (err) {
    logError('cloud-download.cancel', err)
    toasts.error('取消任务失败', extractErrorMessage(err))
  } finally {
    setTaskBusy(task.id)
  }
}

async function handleRetry(task: CloudDownloadTask): Promise<void> {
  if (isTaskBusy(task.id)) return
  setTaskBusy(task.id, 'retry')
  try {
    await cloud.retry(task.id)
    if (cloud.filter.value === 'failed' || cloud.filter.value === 'finished') {
      void cloud.load('all')
    }
    toasts.info('已重新加入云下载队列')
  } catch (err) {
    logError('cloud-download.retry', err)
    toasts.error('重试任务失败', extractErrorMessage(err))
  } finally {
    setTaskBusy(task.id)
  }
}

async function handleRemove(task: CloudDownloadTask): Promise<void> {
  if (isTaskBusy(task.id)) return
  setTaskBusy(task.id, 'remove')
  try {
    await cloud.remove(task.id)
    toasts.success('已移除任务记录')
  } catch (err) {
    logError('cloud-download.remove', err)
    toasts.error('移除记录失败', extractErrorMessage(err))
  } finally {
    setTaskBusy(task.id)
  }
}

function handleNavigate(task: CloudDownloadTask): void {
  if (!task.resultPath) return
  const dir = parentPath(task.resultPath)
  emit('navigate', dir)
  emit('close')
}

function displayNameOf(task: CloudDownloadTask): string {
  return task.fileName || task.requestedFileName || '解析文件名中…'
}

function badgeClassOf(state: CloudDownloadState): string {
  if (state === 'done') return 'badge--success'
  if (state === 'failed') return 'badge--danger'
  if (isCloudDownloadActiveState(state)) return 'badge--accent'
  return ''
}

function showProgressOf(task: CloudDownloadTask): boolean {
  return task.state === 'downloading' || task.state === 'saving'
}

function progressPercentOf(task: CloudDownloadTask): number | null {
  if (task.totalBytes <= 0) return null
  return Math.max(0, Math.min(100, Math.round((task.downloadedBytes / task.totalBytes) * 100)))
}

function progressTextOf(task: CloudDownloadTask): string {
  const downloaded = formatBytes(Math.max(0, task.downloadedBytes))
  if (task.totalBytes > 0) {
    const pct = progressPercentOf(task) ?? 0
    return `${pct}% · 已下载 ${downloaded} / ${formatBytes(task.totalBytes)}`
  }
  return `已下载 ${downloaded}`
}

const isInitialLoading = computed(() => !cloud.loaded.value && cloud.loading.value)
</script>

<template>
  <AppModal
    :open="open"
    title="云下载"
    width="lg"
    :busy="submitting"
    @close="emit('close')"
  >
    <div class="cdm">
      <form class="cdm-form" novalidate @submit.prevent="submitDownload">
        <FormField label="下载链接" for-id="cdm-url-input" required :error="formError || undefined">
          <div class="cdm-url">
            <AppIcon name="link" :size="17" class="cdm-url__icon" aria-hidden="true" />
            <input
              id="cdm-url-input"
              ref="urlInputRef"
              v-model="url"
              type="url"
              class="input"
              placeholder="https://example.com/file.zip"
              autocomplete="off"
              spellcheck="false"
              required
              :disabled="submitting"
            />
          </div>
        </FormField>

        <FormField label="保存目录">
          <div class="cdm-dir-row">
            <div class="cdm-dir-box">
              <AppIcon name="folder" :size="16" class="cdm-dir-box__icon" aria-hidden="true" />
              <code class="mono truncate cdm-dir-box__path" :title="targetDir">
                {{ targetDir || '/' }}
              </code>
            </div>
            <AppButton
              icon="chevronDown"
              class="cdm-dir-toggle"
              :disabled="submitting"
              :aria-expanded="pickerOpen"
              :aria-controls="pickerOpen ? 'cdm-dir-picker' : undefined"
              @click="pickerOpen = !pickerOpen"
            >
              {{ pickerOpen ? '收起目录' : '选择目录' }}
            </AppButton>
          </div>

          <div v-if="pickerOpen" id="cdm-dir-picker" class="cdm-picker-wrap">
            <FolderPicker v-model="targetDir" />
          </div>
        </FormField>

        <div class="cdm-grid">
          <FormField label="文件名（可选）" for-id="cdm-filename-input">
            <input
              id="cdm-filename-input"
              v-model="fileName"
              type="text"
              class="input"
              placeholder="留空则自动命名"
              autocomplete="off"
              :disabled="submitting"
            />
          </FormField>

          <FormField label="重名处理">
            <AppSelect
              :model-value="conflictAction"
              :options="conflictOptions"
              :disabled="submitting"
              @update:model-value="onConflictChange"
            />
          </FormField>
        </div>

        <div class="cdm-submit-row">
          <span class="cdm-submit-hint">关闭窗口后，任务会继续下载。</span>
          <AppButton
            type="submit"
            variant="primary"
            icon="cloudDownload"
            :loading="submitting"
            :disabled="submitting"
          >
            {{ submitting ? '创建中…' : '开始下载' }}
          </AppButton>
        </div>
      </form>

      <!-- 任务记录区 -->
      <section class="cdm-tasks" role="region" aria-label="云下载任务记录">
        <header class="cdm-tasks__head">
          <div class="cdm-tasks__title-wrap">
            <h3 class="cdm-tasks__title">任务记录</h3>
            <span v-if="cloud.activeCount.value > 0" class="badge badge--accent">
              {{ cloud.activeCount.value }} 进行中
            </span>
          </div>

          <div class="cdm-tasks__controls">
            <div class="cdm-filters" role="tablist" aria-label="任务状态筛选">
              <button
                v-for="tab in filterTabs"
                :key="tab.value"
                type="button"
                role="tab"
                class="cdm-filter-btn"
                :class="{ 'cdm-filter-btn--active': cloud.filter.value === tab.value }"
                :aria-selected="cloud.filter.value === tab.value"
                @click="handleFilterChange(tab.value)"
              >
                {{ tab.label }}
              </button>
            </div>
            <button
              type="button"
              class="cdm-refresh-btn"
              title="刷新任务列表"
              aria-label="刷新任务列表"
              :disabled="cloud.loading.value"
              @click="cloud.load()"
            >
              <AppIcon name="refresh" :size="15" :class="{ 'cdm-spin': cloud.loading.value }" />
            </button>
          </div>
        </header>

        <div class="cdm-tasks__scroll">
          <div v-if="isInitialLoading" class="cdm-loading">
            <span class="spinner" />
            <span class="faint">正在加载任务…</span>
          </div>

          <AppEmpty
            v-else-if="cloud.items.value.length === 0"
            icon="cloudDownload"
            title="暂无云下载任务"
          />

          <ul v-else class="cdm-list">
            <li v-for="task in cloud.items.value" :key="task.id" class="cdm-item">
              <div class="cdm-item__top">
                <div class="cdm-item__title-wrap">
                  <span class="truncate cdm-item__name" :title="displayNameOf(task)">
                    {{ displayNameOf(task) }}
                  </span>
                  <span class="badge" :class="badgeClassOf(task.state)">
                    {{ stateLabels[task.state] }}
                  </span>
                </div>

                <div class="cdm-item__actions">
                  <template v-if="isCloudDownloadActiveState(task.state)">
                    <AppButton
                      size="sm"
                      variant="ghost"
                      :loading="isTaskActionLoading(task.id, 'cancel')"
                      :disabled="isTaskBusy(task.id)"
                      aria-label="取消云下载任务"
                      @click="handleCancel(task)"
                    >
                      取消
                    </AppButton>
                  </template>

                  <template v-else-if="task.state === 'failed' || task.state === 'canceled'">
                    <AppButton
                      size="sm"
                      variant="ghost"
                      :loading="isTaskActionLoading(task.id, 'retry')"
                      :disabled="isTaskBusy(task.id)"
                      aria-label="重试云下载任务"
                      @click="handleRetry(task)"
                    >
                      重试
                    </AppButton>
                    <AppButton
                      size="sm"
                      variant="ghost"
                      :loading="isTaskActionLoading(task.id, 'remove')"
                      :disabled="isTaskBusy(task.id)"
                      aria-label="移除云下载记录"
                      @click="handleRemove(task)"
                    >
                      移除
                    </AppButton>
                  </template>

                  <template v-else-if="task.state === 'done'">
                    <AppButton
                      size="sm"
                      variant="ghost"
                      :disabled="!task.resultPath || isTaskBusy(task.id)"
                      aria-label="前往文件所在目录"
                      @click="handleNavigate(task)"
                    >
                      前往目录
                    </AppButton>
                    <AppButton
                      size="sm"
                      variant="ghost"
                      title="仅移除任务记录，不影响已保存的文件"
                      :loading="isTaskActionLoading(task.id, 'remove')"
                      :disabled="isTaskBusy(task.id)"
                      aria-label="移除云下载记录"
                      @click="handleRemove(task)"
                    >
                      移除
                    </AppButton>
                  </template>
                </div>
              </div>

              <!-- 进行中进度条 -->
              <template v-if="showProgressOf(task)">
                <div
                  class="progress"
                  role="progressbar"
                  aria-valuemin="0"
                  aria-valuemax="100"
                  :aria-valuenow="progressPercentOf(task) ?? undefined"
                >
                  <div
                    class="progress__bar"
                    :class="{ 'progress__bar--indeterminate': task.totalBytes <= 0 }"
                    :style="
                      task.totalBytes > 0
                        ? { width: `${progressPercentOf(task) ?? 0}%` }
                        : undefined
                    "
                  />
                </div>
                <p class="cdm-item__progress-text">{{ progressTextOf(task) }}</p>
              </template>

              <!-- 副信息 -->
              <div class="cdm-item__meta">
                <span class="truncate" :title="task.parentPath || '/'">
                  目标目录：<code class="mono">{{ task.parentPath || '/' }}</code>
                </span>
                <span
                  v-if="task.state === 'done' && task.resultPath"
                  class="truncate"
                  :title="task.resultPath"
                >
                  保存路径：<code class="mono">{{ task.resultPath }}</code>
                </span>
                <span
                  v-if="task.state === 'done' && (task.totalBytes > 0 || task.downloadedBytes > 0)"
                  class="cdm-item__size"
                >
                  {{ formatBytes(task.totalBytes > 0 ? task.totalBytes : task.downloadedBytes) }}
                </span>
              </div>

              <!-- 失败原因 -->
              <p
                v-if="task.state === 'failed'"
                class="cdm-item__error"
                :title="task.errorCode || undefined"
              >
                {{ task.error || '下载失败' }}
              </p>
            </li>
          </ul>
        </div>
      </section>
    </div>

    <template #footer>
      <AppButton :disabled="submitting" @click="emit('close')">关闭</AppButton>
    </template>
  </AppModal>
</template>

<style scoped>
.cdm {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.cdm-form {
  display: grid;
  gap: var(--sp-4);
  padding: var(--sp-4);
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-lg);
  background: var(--c-surface-2);
}

.cdm-url {
  position: relative;
}

.cdm-url__icon {
  position: absolute;
  inset-inline-start: var(--sp-3);
  top: 50%;
  transform: translateY(-50%);
  color: var(--c-text-muted);
  pointer-events: none;
}

.cdm-url:focus-within .cdm-url__icon {
  color: var(--c-accent);
}

.cdm-url .input {
  padding-inline-start: calc(var(--sp-3) + 17px + var(--sp-2));
}

.cdm-grid {
  display: grid;
  grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
  gap: var(--sp-3);
}

.cdm-dir-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
}

.cdm-dir-box {
  padding: 0 var(--sp-3);
  border: 1px solid var(--c-border-strong);
  border-inline-end: 0;
  border-start-start-radius: var(--r-sm);
  border-end-start-radius: var(--r-sm);
  background: var(--c-surface);
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.cdm-dir-box__icon {
  flex: none;
  color: var(--c-accent);
}

.cdm-dir-box__path {
  min-width: 0;
  font-size: var(--fs-sm);
  color: var(--c-text);
}

.cdm-dir-toggle {
  border-start-start-radius: 0;
  border-end-start-radius: 0;
}

.cdm-dir-toggle[aria-expanded='true'] :deep(.icon) {
  transform: rotate(180deg);
}

.cdm-picker-wrap {
  margin-top: var(--sp-1);
  padding: var(--sp-3);
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.cdm-submit-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  flex-wrap: wrap;
  padding-top: var(--sp-3);
  border-top: 1px solid var(--c-border-line);
}

.cdm-submit-hint {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

/* ---------------------------------------------------------------- 任务列表 */

.cdm-tasks {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.cdm-tasks__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.cdm-tasks__title-wrap {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.cdm-tasks__title {
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.cdm-tasks__controls {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.cdm-filters {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
}

.cdm-filter-btn {
  border: 0;
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 500;
  padding: 3px 10px;
  border-radius: 4px;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.cdm-filter-btn:hover {
  color: var(--c-text);
}

.cdm-filter-btn--active {
  background: var(--c-surface);
  color: var(--c-accent);
  font-weight: 600;
  box-shadow: var(--shadow-sm);
}

.cdm-refresh-btn {
  width: var(--control-h-sm);
  height: var(--control-h-sm);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.cdm-refresh-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.cdm-refresh-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.cdm-spin {
  animation: spin 0.8s linear infinite;
}

.cdm-tasks__scroll {
  max-height: 320px;
  overflow-y: auto;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  padding: var(--sp-2);
}

.cdm-loading {
  min-height: 120px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  font-size: var(--fs-sm);
}

.cdm-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.cdm-item {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.cdm-item__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.cdm-item__title-wrap {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  flex: 1;
}

.cdm-item__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
  min-width: 0;
}

.cdm-item__actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.cdm-item__progress-text {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.cdm-item__meta {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.cdm-item__size {
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

.cdm-item__error {
  font-size: var(--fs-xs);
  color: var(--c-danger);
  word-break: break-word;
  line-height: 1.5;
}

@media (max-width: 600px) {
  .cdm-form {
    padding: var(--sp-3);
  }

  .cdm-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .cdm-submit-row .btn {
    width: 100%;
  }

  .cdm-item__top {
    flex-direction: column;
    align-items: flex-start;
  }

  .cdm-item__actions {
    align-self: flex-end;
  }
}
</style>
