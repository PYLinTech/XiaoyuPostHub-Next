<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { formatBytes } from '@/lib/format'
import { useUploads, type UploadItem } from '@/stores/uploads'

const uploads = useUploads()
const collapsed = ref(false)

const visible = computed(() => uploads.items.value.length > 0)
const activeCount = computed(() => uploads.activeCount.value)
const finishedCount = computed(() => uploads.items.value.length - activeCount.value)

const collapsedLabel = computed(() => {
  if (activeCount.value > 0) return `正在上传 (${activeCount.value})`
  const list = uploads.items.value
  if (list.length === 0) return '上传已完成'
  const doneCount = list.filter((it) => it.status === 'done').length
  const errorCount = list.filter((it) => it.status === 'error').length
  const canceledCount = list.filter((it) => it.status === 'canceled').length
  if (doneCount === list.length) return '上传已完成'
  if (doneCount > 0) return `上传部分完成 (${doneCount}/${list.length})`
  if (errorCount > 0 && canceledCount === 0) return '上传失败'
  if (canceledCount === list.length) return '上传已取消'
  return '上传已结束'
})

const totalProgress = computed<number | null>(() => {
  const active = uploads.items.value.filter(
    (item) => item.status === 'running' || item.status === 'queued',
  )
  if (active.length === 0) return null
  const totalBytes = active.reduce((sum, item) => sum + item.file.size, 0)
  if (totalBytes === 0) return null
  const sentBytes = active.reduce((sum, item) => sum + item.sent, 0)
  return Math.max(0, Math.min(1, sentBytes / totalBytes))
})

watch(
  () => uploads.items.value.length,
  (next, prev) => {
    if (prev === 0 && next > 0) {
      collapsed.value = false
    }
  },
)

const statusLabels: Record<UploadItem['status'], string> = {
  queued: '排队中',
  running: '进行中',
  done: '已完成',
  error: '失败',
  canceled: '已取消',
}

const phaseMessages: Record<UploadItem['phase'], string> = {
  hashing: '计算校验和',
  uploading: '上传中',
  finishing: '正在保存',
  done: '已完成',
}

function isActive(item: UploadItem): boolean {
  return item.status === 'queued' || item.status === 'running'
}
</script>

<template>
  <section
    v-if="visible"
    class="dock"
    :class="{ 'dock--collapsed': collapsed }"
    aria-label="上传传输列表"
  >
    <button
      v-if="collapsed"
      type="button"
      class="dock__toggle"
      aria-expanded="false"
      @click="collapsed = false"
    >
      <AppIcon name="upload" :size="16" />
      <span>{{ collapsedLabel }}</span>
      <span v-if="totalProgress !== null" class="dock__percent">
        {{ Math.round(totalProgress * 100) }}%
      </span>
    </button>

    <template v-else>
      <header class="dock__head">
        <div class="dock__title">
          <AppIcon name="upload" :size="15" />
          <span>上传队列</span>
          <span v-if="activeCount > 0" class="badge badge--accent">{{ activeCount }}</span>
        </div>
        <div class="dock__head-actions">
          <AppButton
            v-if="finishedCount > 0"
            size="sm"
            variant="ghost"
            @click="uploads.clearFinishedUploads()"
          >
            清空已完成
          </AppButton>
          <button
            type="button"
            class="dock__collapse"
            aria-label="折叠上传队列"
            title="折叠"
            @click="collapsed = true"
          >
            <AppIcon name="chevronDown" :size="16" />
          </button>
        </div>
      </header>

      <div class="dock__body">
        <article v-for="item in uploads.items.value" :key="item.id" class="dock__item">
          <div class="dock__row">
            <span class="truncate dock__name" :title="item.fileName">{{ item.fileName }}</span>
            <span
              class="badge"
              :class="{
                'badge--success': item.status === 'done',
                'badge--danger': item.status === 'error',
                'badge--accent': isActive(item),
              }"
            >
              {{
                item.status === 'running'
                  ? phaseMessages[item.phase]
                  : statusLabels[item.status]
              }}
            </span>
          </div>

          <div
            v-if="isActive(item)"
            class="progress"
            role="progressbar"
            aria-valuemin="0"
            aria-valuemax="100"
            :aria-valuenow="item.ratio === null ? undefined : Math.round(item.ratio * 100)"
          >
            <div
              class="progress__bar"
              :class="{ 'progress__bar--indeterminate': item.ratio === null }"
              :style="
                item.ratio === null
                  ? undefined
                  : { width: `${Math.max(0, Math.min(100, item.ratio * 100))}%` }
              "
            />
          </div>

          <div class="dock__footer">
            <p v-if="isActive(item)" class="dock__detail">
              <template v-if="item.status === 'queued'">等待上传</template>
              <template v-else-if="item.phase === 'hashing'">正在准备…</template>
              <template v-else>
                {{ formatBytes(item.sent) }} / {{ formatBytes(item.file.size) }}
              </template>
            </p>
            <p v-else-if="item.status === 'error'" class="dock__error">
              {{ item.errorMessage }}
            </p>
            <p v-else class="dock__detail">
              {{ item.dedup ? '秒传完成' : formatBytes(item.file.size) }}
            </p>

            <div class="dock__actions">
              <AppButton
                v-if="isActive(item) && item.canCancel"
                size="sm"
                variant="ghost"
                aria-label="取消上传"
                @click="uploads.cancelUpload(item.id)"
              >
                取消
              </AppButton>
              <AppButton
                v-if="item.status === 'error'"
                size="sm"
                variant="ghost"
                aria-label="重试上传"
                @click="uploads.retryUpload(item.id)"
              >
                重试
              </AppButton>
              <AppButton
                v-if="!isActive(item)"
                size="sm"
                variant="ghost"
                aria-label="移除记录"
                @click="uploads.removeUpload(item.id)"
              >
                移除
              </AppButton>
            </div>
          </div>
        </article>
      </div>
    </template>
  </section>
</template>

<style scoped>
.dock {
  position: fixed;
  right: var(--sp-4);
  bottom: calc(var(--sp-4) + env(safe-area-inset-bottom, 0px));
  width: min(390px, calc(100vw - 32px));
  max-height: min(56dvh, 460px);
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-md);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
  z-index: var(--z-dock);
}

.dock--collapsed {
  width: auto;
}

.dock__toggle {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  min-width: 170px;
  padding: 10px 16px;
  border: 0;
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-sm);
  font-weight: 600;
  cursor: pointer;
}

.dock__toggle:hover {
  background: var(--c-hover);
}

.dock__percent {
  font-size: var(--fs-xs);
  color: var(--c-accent);
  font-variant-numeric: tabular-nums;
}

.dock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-3);
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface-2);
}

.dock__title {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  font-size: var(--fs-sm);
  font-weight: 600;
}

.dock__head-actions {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
}

.dock__collapse {
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.dock__collapse:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.dock__body {
  overflow-y: auto;
  padding: var(--sp-2) var(--sp-3);
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.dock__item {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.dock__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.dock__name {
  font-size: var(--fs-sm);
  font-weight: 550;
  min-width: 0;
}

.dock__footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.dock__detail {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.dock__error {
  font-size: var(--fs-xs);
  color: var(--c-danger);
  word-break: break-word;
}

.dock__actions {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  flex: none;
}
</style>
