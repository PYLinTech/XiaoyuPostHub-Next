<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { AdminFileRecord, ArchiveBatch } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type Tab = 'files' | 'archive'

const toasts = useToasts()
const tab = ref<Tab>('files')

// ---------------------------------------------------------------- 物理文件池

const filesGate = createRequestGate()
const files = ref<AdminFileRecord[]>([])
const filesTotal = ref(0)
const filesLoading = ref(false)
const fileQuery = ref('')
const fileStatusFilter = ref('')
const fileOffset = ref(0)
const fileLimit = 50

const fileStatusFilterOptions: SelectOption[] = [
  { value: '', label: '全部状态' },
  { value: '1', label: '正常' },
  { value: '2', label: '已封禁' },
  { value: '3', label: '归档保留' },
  { value: '0', label: '上传中' },
  { value: '4', label: '已清理' },
]

const fileStatusEditOptions: SelectOption[] = [
  { value: '1', label: '正常可用' },
  { value: '2', label: '封禁（阻止下载与预览）' },
]

function fileStatusInfo(status: number): { label: string; dotCls: string } {
  if (status === 1) return { label: '正常', dotCls: 'ac-dot--success' }
  if (status === 2) return { label: '已封禁', dotCls: 'ac-dot--danger' }
  if (status === 3) return { label: '归档', dotCls: 'ac-dot--warn' }
  if (status === 4) return { label: '已清理', dotCls: '' }
  return { label: '上传中', dotCls: '' }
}

function shortHash(hash: string): string {
  if (hash.length <= 20) return hash
  return `${hash.slice(0, 12)}…${hash.slice(-6)}`
}

async function copyHash(hash: string): Promise<void> {
  await copyWithToast(hash, 'Checksum 已复制', toasts)
}

async function loadFiles(): Promise<void> {
  const token = filesGate.next()
  filesLoading.value = true
  try {
    const params = new URLSearchParams({
      q: fileQuery.value.trim(),
      status: fileStatusFilter.value,
      limit: String(fileLimit),
      offset: String(fileOffset.value),
    })
    const res = await api.get<{ items: AdminFileRecord[] | null; total: number }>(
      `/api/admin/files?${params.toString()}`,
    )
    if (!filesGate.isLatest(token)) return
    const items = Array.isArray(res.items) ? res.items : []
    const total = res.total || 0
    if (fileOffset.value > 0 && items.length === 0 && total > 0) {
      fileOffset.value = Math.max(0, Math.floor((total - 1) / fileLimit) * fileLimit)
      await loadFiles()
      return
    }
    files.value = items
    filesTotal.value = total
  } catch (err) {
    if (!filesGate.isLatest(token)) return
    logError('admin.files.list', err)
    toasts.error('读取物理文件池失败', describeError(err))
  } finally {
    if (filesGate.isLatest(token)) filesLoading.value = false
  }
}

let timer: number | null = null
function clearSearchTimer(): void {
  if (timer) {
    window.clearTimeout(timer)
    timer = null
  }
}

watch(fileQuery, () => {
  fileOffset.value = 0
  clearSearchTimer()
  timer = window.setTimeout(() => void loadFiles(), 220)
})

watch(fileStatusFilter, () => {
  fileOffset.value = 0
  clearSearchTimer()
  void loadFiles()
})

const statusOpen = ref(false)
const statusTarget = ref<AdminFileRecord | null>(null)
const statusBusy = ref(false)
const statusForm = reactive({ status: '2', reason: '' })

function openStatusModal(f: AdminFileRecord): void {
  if (statusBusy.value) return
  statusTarget.value = f
  statusForm.status = String(f.Status === 1 ? 2 : 1)
  statusForm.reason = f.DisableReason || ''
  statusOpen.value = true
}

async function submitFileStatus(): Promise<void> {
  const f = statusTarget.value
  if (!f || statusBusy.value) return
  statusBusy.value = true
  try {
    await api.patch(`/api/admin/files/${encodeURIComponent(f.Checksum)}/status`, {
      status: Number.parseInt(statusForm.status, 10),
      reason: statusForm.reason.trim(),
    })
    statusOpen.value = false
    toasts.success('物理文件状态已更新')
    void loadFiles()
  } catch (err) {
    logError('admin.files.status', err)
    toasts.error('更新文件状态失败', describeError(err))
  } finally {
    statusBusy.value = false
  }
}

const purgeOpen = ref(false)
const purgeTarget = ref<AdminFileRecord | null>(null)
const purgeBusy = ref(false)

function openPurge(f: AdminFileRecord): void {
  if (purgeBusy.value) return
  purgeTarget.value = f
  purgeOpen.value = true
}

async function doPurge(): Promise<void> {
  const target = purgeTarget.value
  if (!target || purgeBusy.value) return
  purgeBusy.value = true
  try {
    await api.del(`/api/admin/files/${encodeURIComponent(target.Checksum)}`)
    purgeOpen.value = false
    purgeTarget.value = null
    toasts.success('物理文件已彻底清理')
    void loadFiles()
  } catch (err) {
    logError('admin.files.purge', err)
    toasts.error('物理清理失败', describeError(err))
  } finally {
    purgeBusy.value = false
  }
}

// ---------------------------------------------------------------- 全局归档

const archiveGate = createRequestGate()
const archives = ref<ArchiveBatch[]>([])
const archiveLoading = ref(false)
const restoringId = ref<string | null>(null)

async function loadArchive(): Promise<void> {
  const token = archiveGate.next()
  archiveLoading.value = true
  try {
    const res = await api.get<ArchiveBatch[] | null>('/api/admin/archive')
    if (!archiveGate.isLatest(token)) return
    archives.value = Array.isArray(res) ? res : []
  } catch (err) {
    if (!archiveGate.isLatest(token)) return
    logError('admin.archive.list', err)
    toasts.error('读取全局归档失败', describeError(err))
  } finally {
    if (archiveGate.isLatest(token)) archiveLoading.value = false
  }
}

async function restoreBatch(b: ArchiveBatch): Promise<void> {
  if (restoringId.value) return
  restoringId.value = b.id
  try {
    await api.post(`/api/admin/archive/${encodeURIComponent(b.id)}/restore`)
    toasts.success(`已恢复「${b.rootName}」到用户原目录`)
    void loadArchive()
  } catch (err) {
    logError('admin.archive.restore', err)
    toasts.error('管理员恢复失败', describeError(err))
  } finally {
    restoringId.value = null
  }
}

function reloadCurrent(): void {
  if (tab.value === 'files') void loadFiles()
  else void loadArchive()
}

watch(tab, (next) => {
  if (next === 'archive' && archives.value.length === 0) {
    void loadArchive()
  }
})

onMounted(() => {
  void loadFiles()
})

onBeforeUnmount(() => {
  clearSearchTimer()
  filesGate.next()
  archiveGate.next()
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">文件池与归档</h1>

        <div v-if="tab === 'files'" class="af-filters">
          <div class="ac-search">
            <AppIcon name="search" :size="15" class="ac-search__icon" />
            <input
              v-model="fileQuery"
              type="text"
              class="ac-search__input"
              placeholder="搜索校验值或对象键…"
              aria-label="搜索物理文件"
            />
            <button
              v-if="fileQuery"
              type="button"
              class="ac-search__clear"
              aria-label="清空"
              @click="fileQuery = ''"
            >
              <AppIcon name="close" :size="14" />
            </button>
          </div>
          <div class="af-select-wrap">
            <AppSelect v-model="fileStatusFilter" size="sm" :options="fileStatusFilterOptions" />
          </div>
        </div>
      </div>

      <div class="ac-topbar__right">
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="reloadCurrent">
          <AppIcon
            name="refresh"
            :size="16"
            :class="{ 'ac-spin': tab === 'files' ? filesLoading : archiveLoading }"
          />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'files' }"
          :aria-selected="tab === 'files'"
          @click="tab = 'files'"
        >
          <span>物理文件池</span>
          <span class="ac-tab__count">{{ filesTotal }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === 'archive' }"
          :aria-selected="tab === 'archive'"
          @click="tab = 'archive'"
        >
          <span>全局归档回收站</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <!-- Tab 1: 物理文件 -->
        <template v-if="tab === 'files'">
          <div v-if="filesLoading && files.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载物理文件池…</p>
          </div>
          <div v-else-if="files.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="database" :size="26" />
            </div>
            <p class="ac-empty__title">暂无匹配的物理文件记录</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead f-grid">
              <span>文件校验与对象键</span>
              <span class="f-col-stg">存储池</span>
              <span class="f-col-size">体积（原文 / 密文）</span>
              <span class="f-col-ref">引用</span>
              <span>状态</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>

            <div v-for="f in files" :key="f.Checksum" class="ac-trow f-grid">
              <div class="ac-cell f-main">
                <div class="f-hash-row">
                  <code class="mono f-hash" :title="f.Checksum">{{ shortHash(f.Checksum) }}</code>
                  <button
                    type="button"
                    class="ac-row-btn"
                    title="复制完整 Checksum"
                    @click="copyHash(f.Checksum)"
                  >
                    <AppIcon name="copy" :size="13" />
                  </button>
                </div>
                <code class="mono truncate f-sub">{{ f.ObjectKey }}</code>
              </div>
              <div class="ac-cell f-col-stg">
                <span class="badge mono">{{ f.StorageID }}</span>
              </div>
              <div class="ac-cell f-col-size mono f-num">
                {{ formatBytes(f.SizePlain) }} / {{ formatBytes(f.SizeWire) }}
              </div>
              <div class="ac-cell f-col-ref mono f-num">{{ f.RefCount }}</div>
              <div class="ac-cell">
                <span class="ac-dot-wrap" :title="f.DisableReason">
                  <span class="ac-dot" :class="fileStatusInfo(f.Status).dotCls" />
                  <span>{{ fileStatusInfo(f.Status).label }}</span>
                </span>
              </div>
              <div class="ac-cell ac-cell--right ac-row-actions">
                <button
                  type="button"
                  class="ac-row-btn"
                  title="修改状态 / 封禁"
                  @click="openStatusModal(f)"
                >
                  <AppIcon name="shield" :size="15" />
                </button>
                <button
                  type="button"
                  class="ac-row-btn ac-row-btn--danger"
                  :disabled="f.RefCount > 0 || f.Status === 4 || f.Status === 0"
                  :title="f.Status === 4 ? '物理对象已清理' : f.Status === 0 ? '文件上传中，不可物理删除' : f.RefCount > 0 ? '仍有用户或邮件引用，不可物理删除' : '彻底物理清理'"
                  @click="openPurge(f)"
                >
                  <AppIcon name="trash" :size="15" />
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 2: 全局归档 -->
        <template v-else>
          <div v-if="archiveLoading && archives.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载全局归档…</p>
          </div>
          <div v-else-if="archives.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="trash" :size="26" />
            </div>
            <p class="ac-empty__title">暂无归档批次</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead a-grid">
              <span>归档条目</span>
              <span class="a-col-user">所属用户</span>
              <span class="a-col-size">体积</span>
              <span class="a-col-time">删除 / 自动清理时间</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>

            <div v-for="b in archives" :key="b.id" class="ac-trow a-grid">
              <div class="ac-cell a-main">
                <FileKindIcon :name="b.rootName" :is-folder="b.nodeType === 1" :size="20" />
                <div class="a-text">
                  <strong class="truncate">{{ b.rootName }}</strong>
                  <code class="mono truncate f-sub">{{ b.rootPath }}</code>
                </div>
              </div>
              <div class="ac-cell a-col-user">
                <span class="badge">{{ b.userAccount }} (#{{ b.userId }})</span>
              </div>
              <div class="ac-cell a-col-size mono f-num">{{ formatBytes(b.sizeTotal) }}</div>
              <div class="ac-cell a-col-time f-sub f-num">
                {{ formatTime(b.deletedAt) }} · {{ formatTime(b.purgeAt) }}
              </div>
              <div class="ac-cell ac-cell--right">
                <AppButton
                  v-if="b.state === 1"
                  size="sm"
                  variant="ghost"
                  icon="ri-arrow-go-back-line"
                  :loading="restoringId === b.id"
                  :disabled="restoringId !== null"
                  @click="restoreBatch(b)"
                >
                  恢复
                </AppButton>
                <span v-else class="badge">已清理</span>
              </div>
            </div>
          </div>
        </template>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <template v-if="tab === 'files'">
        <span>共 {{ filesTotal }} 个物理对象</span>
        <div v-if="filesTotal > fileLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="fileOffset === 0 || filesLoading"
            @click="fileOffset = Math.max(0, fileOffset - fileLimit); loadFiles()"
          >
            上一页
          </AppButton>
          <span>
            {{ fileOffset + 1 }}–{{ Math.min(filesTotal, fileOffset + files.length) }}
          </span>
          <AppButton
            size="sm"
            :disabled="fileOffset + fileLimit >= filesTotal || filesLoading"
            @click="fileOffset += fileLimit; loadFiles()"
          >
            下一页
          </AppButton>
        </div>
      </template>
      <span v-else>共 {{ archives.length }} 项全站归档批次</span>
    </footer>

    <!-- 状态修改弹层 -->
    <AppModal
      :open="statusOpen"
      title="修改物理文件状态"
      width="sm"
      :busy="statusBusy"
      @close="statusOpen = false"
    >
      <form id="admin-file-status-form" class="stack" @submit.prevent="submitFileStatus">
        <FormField label="目标状态">
          <AppSelect
            v-model="statusForm.status"
            :options="fileStatusEditOptions"
            :disabled="statusBusy"
          />
        </FormField>
        <FormField label="原因说明">
          <input
            v-model="statusForm.reason"
            type="text"
            class="input ac-input"
            placeholder="输入原因说明"
            :disabled="statusBusy"
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="statusBusy" @click="statusOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-file-status-form" variant="primary" :loading="statusBusy">
          保存状态
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="purgeOpen"
      title="彻底清理物理文件"
      :message="`确定从存储池彻底删除物理对象「${purgeTarget?.Checksum?.slice(0, 12) || ''}…」吗？`"
      detail="此操作不可逆，将删除底层密文对象并移除所有关联引用。"
      confirm-text="彻底删除文件"
      danger
      :busy="purgeBusy"
      @close="purgeOpen = false"
      @confirm="doPurge"
    />
  </div>
</template>

<style scoped>
.af-filters {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 1;
  min-width: 0;
}

.af-select-wrap {
  width: 132px;
  flex: none;
}

@media (max-width: 520px) {
  .af-select-wrap {
    width: 108px;
  }
}

.f-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) 118px 140px 56px 80px 72px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.a-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) 140px 90px 228px 88px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.f-main {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  overflow: hidden;
}

.f-hash-row {
  display: flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
}

.f-hash {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
}

.f-sub {
  font-size: 11px;
  color: var(--c-text-faint);
  max-width: 100%;
}

.f-num {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.a-main {
  gap: var(--sp-2);
  overflow: hidden;
}

.a-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.a-text strong {
  font-size: var(--fs-sm);
  font-weight: 550;
}

@media (max-width: 880px) {
  .f-grid {
    grid-template-columns: minmax(0, 1fr) 80px 72px;
  }

  .f-col-stg,
  .f-col-size,
  .f-col-ref {
    display: none;
  }

  .a-grid {
    grid-template-columns: minmax(0, 1fr) 90px 88px;
  }

  .a-col-user,
  .a-col-time {
    display: none;
  }
}
</style>
