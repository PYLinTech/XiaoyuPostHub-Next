<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '@/api/client'
import type { AdminFileRecord } from '@/api/types'
import FilePoolOptimizationModal from '@/components/FilePoolOptimizationModal.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type Tab = 'files' | 'archive'

interface SystemArchiveListResp {
  items: AdminFileRecord[] | null
  total: number
  totalPlainBytes: number
  totalWireBytes: number
}

interface PurgeAllResp {
  purged: number
  failed: number
  freedPlainBytes: number
  freedWireBytes: number
}

const route = useRoute()
const toasts = useToasts()
const tab = ref<Tab>(route.query.tab === 'archive' ? 'archive' : 'files')

// ---------------------------------------------------------------- 物理文件池

const filesGate = createRequestGate()
const files = ref<AdminFileRecord[]>([])
const filesTotal = ref(0)
const filesLoading = ref(false)
const fileQuery = ref('')
const fileStatusFilter = ref('')
const fileOffset = ref(0)
const fileLimit = 50
const optimizationOpen = ref(false)
const storedDeletionLabel = '已存储删除'

function refreshOptimizedFiles(): void {
  void loadFiles()
  void loadArchive()
}

const fileStatusFilterOptions: SelectOption[] = [
  { value: '', label: '全部状态' },
  { value: '1', label: '正常' },
  { value: '2', label: '已封禁' },
  { value: '3', label: '系统回收站' },
  { value: '0', label: '上传中' },
  { value: '4', label: storedDeletionLabel },
]

const fileStatusEditOptions: SelectOption[] = [
  { value: '1', label: '正常可用' },
  { value: '2', label: '封禁（阻止下载与预览）' },
]

function fileStatusInfo(status: number): { label: string; dotCls: string } {
  if (status === 1) return { label: '正常', dotCls: 'ac-dot--success' }
  if (status === 2) return { label: '已封禁', dotCls: 'ac-dot--danger' }
  if (status === 3) return { label: '系统回收站', dotCls: 'ac-dot--warn' }
  if (status === 4) return { label: storedDeletionLabel, dotCls: '' }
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

function canEditFileStatus(f: AdminFileRecord): boolean {
  return f.Status === 1 || f.Status === 2
}

function statusBtnTitle(f: AdminFileRecord): string {
  if (f.Status === 3) return '系统回收站中的文件仅支持彻底删除'
  if (f.Status === 4) return storedDeletionLabel
  if (f.Status === 0) return '文件上传中，暂不可操作'
  return '修改状态 / 封禁'
}

function openStatusModal(f: AdminFileRecord): void {
  if (statusBusy.value || !canEditFileStatus(f)) return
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
    void loadArchive()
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
  if (purgeBusy.value || purgeAllBusy.value) return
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
    toasts.success('已彻底删除文件')
    void loadFiles()
    void loadArchive()
  } catch (err) {
    logError('admin.files.purge', err)
    toasts.error('彻底删除失败', describeError(err))
  } finally {
    purgeBusy.value = false
  }
}

// ---------------------------------------------------------------- 系统回收站

const archiveGate = createRequestGate()
const archives = ref<AdminFileRecord[]>([])
const archiveTotal = ref(0)
const archivePlainBytes = ref(0)
const archiveWireBytes = ref(0)
const archiveLoading = ref(false)
const archiveQuery = ref('')
const archiveOffset = ref(0)
const archiveLimit = 50
const nowSec = ref(Math.floor(Date.now() / 1000))

let archiveSearchTimer: number | null = null
function clearArchiveSearchTimer(): void {
  if (archiveSearchTimer) {
    window.clearTimeout(archiveSearchTimer)
    archiveSearchTimer = null
  }
}

function isUrgentPurge(purgeAt: number): boolean {
  if (!purgeAt) return false
  return purgeAt - nowSec.value < 86400
}

function formatAutoPurgeRemaining(purgeAt: number): string {
  if (!purgeAt) return '等待定时删除'
  const diff = purgeAt - nowSec.value
  if (diff <= 0) return '即将自动删除'
  if (diff <= 3600) return '1 小时内删除'
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时后删除`
  return `${Math.floor(diff / 86400)} 天后删除`
}

async function loadArchive(): Promise<void> {
  const token = archiveGate.next()
  archiveLoading.value = true
  try {
    const params = new URLSearchParams({
      q: archiveQuery.value.trim(),
      limit: String(archiveLimit),
      offset: String(archiveOffset.value),
    })
    const res = await api.get<SystemArchiveListResp>(`/api/admin/archive?${params.toString()}`)
    if (!archiveGate.isLatest(token)) return
    nowSec.value = Math.floor(Date.now() / 1000)
    const items = Array.isArray(res?.items) ? res.items : []
    const total = res?.total || 0
    if (archiveOffset.value > 0 && items.length === 0 && total > 0) {
      archiveOffset.value = Math.max(0, Math.floor((total - 1) / archiveLimit) * archiveLimit)
      await loadArchive()
      return
    }
    archives.value = items
    archiveTotal.value = total
    archivePlainBytes.value = res?.totalPlainBytes || 0
    archiveWireBytes.value = res?.totalWireBytes || 0
  } catch (err) {
    if (!archiveGate.isLatest(token)) return
    logError('admin.archive.list', err)
    toasts.error('读取系统回收站失败', describeError(err))
  } finally {
    if (archiveGate.isLatest(token)) archiveLoading.value = false
  }
}

watch(archiveQuery, () => {
  archiveOffset.value = 0
  clearArchiveSearchTimer()
  archiveSearchTimer = window.setTimeout(() => void loadArchive(), 220)
})

const purgeAllOpen = ref(false)
const purgeAllBusy = ref(false)

function openPurgeAll(): void {
  if (purgeAllBusy.value || purgeBusy.value || archiveTotal.value === 0) return
  purgeAllOpen.value = true
}

async function doPurgeAll(): Promise<void> {
  if (purgeAllBusy.value) return
  purgeAllBusy.value = true
  try {
    const res = await api.post<PurgeAllResp>('/api/admin/archive/purge-all')
    purgeAllOpen.value = false
    if (res.failed > 0) {
      toasts.error(
        `已彻底删除 ${res.purged} 个文件，${res.failed} 个失败`,
        '请检查对应存储池状态后重试',
      )
    } else {
      toasts.success(
        `已清空系统回收站（共 ${res.purged} 个文件）`,
        `已释放存储空间 ${formatBytes(res.freedWireBytes)}`,
      )
    }
    archiveOffset.value = 0
    void loadArchive()
    void loadFiles()
  } catch (err) {
    logError('admin.archive.purgeAll', err)
    toasts.error('清空系统回收站失败', describeError(err))
  } finally {
    purgeAllBusy.value = false
  }
}

function reloadCurrent(): void {
  if (tab.value === 'files') void loadFiles()
  else void loadArchive()
}

watch(
  () => route.query.tab,
  (next) => {
    if (next === 'archive') tab.value = 'archive'
    else if (next === 'files') tab.value = 'files'
  },
)

watch(tab, (next) => {
  if (next === 'archive') void loadArchive()
  else void loadFiles()
})

onMounted(() => {
  void loadFiles()
  void loadArchive()
})

onBeforeUnmount(() => {
  clearSearchTimer()
  clearArchiveSearchTimer()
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

        <h1 class="ac-topbar__title">文件池与回收站</h1>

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

        <div v-else class="af-filters">
          <div class="ac-search">
            <AppIcon name="search" :size="15" class="ac-search__icon" />
            <input
              v-model="archiveQuery"
              type="text"
              class="ac-search__input"
              placeholder="搜索校验值或对象键…"
              aria-label="搜索系统回收站"
            />
            <button
              v-if="archiveQuery"
              type="button"
              class="ac-search__clear"
              aria-label="清空"
              @click="archiveQuery = ''"
            >
              <AppIcon name="close" :size="14" />
            </button>
          </div>
        </div>
      </div>

      <div class="ac-topbar__right">
        <AppButton
          v-if="tab === 'files'"
          size="sm"
          icon="folder"
          @click="optimizationOpen = true"
        >
          优化文件池
        </AppButton>
        <AppButton
          v-if="tab === 'archive'"
          size="sm"
          variant="danger"
          icon="trash"
          :disabled="archiveTotal === 0 || purgeAllBusy || purgeBusy"
          :loading="purgeAllBusy"
          @click="openPurgeAll"
        >
          清空系统回收站
        </AppButton>
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="reloadCurrent">
          <AppIcon
            name="refresh"
            :size="16"
            :class="{ 'ac-spin': tab === 'files' ? filesLoading : archiveLoading }"
          />
        </button>
      </div>
    </header>

    <FilePoolOptimizationModal
      :open="optimizationOpen"
      @close="optimizationOpen = false"
      @changed="refreshOptimizedFiles"
    />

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
          <span>系统回收站</span>
          <span class="ac-tab__count">{{ archiveTotal }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <!-- Tab 1: 物理文件池 -->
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
                  :disabled="!canEditFileStatus(f)"
                  :title="statusBtnTitle(f)"
                  @click="openStatusModal(f)"
                >
                  <AppIcon name="shield" :size="15" />
                </button>
                <button
                  type="button"
                  class="ac-row-btn ac-row-btn--danger"
                  :disabled="f.RefCount > 0 || f.Status === 4 || f.Status === 0"
                  :title="f.Status === 4 ? storedDeletionLabel : f.Status === 0 ? '文件上传中，暂不可删除' : f.RefCount > 0 ? '文件仍被用户或邮件引用，暂不可删除' : '彻底删除'"
                  @click="openPurge(f)"
                >
                  <AppIcon name="trash" :size="15" />
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Tab 2: 系统回收站（仅支持彻底删除，或等待系统定时彻底删除） -->
        <template v-else>
          <div v-if="archiveLoading && archives.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载系统回收站…</p>
          </div>
          <div v-else-if="archives.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="trash" :size="26" />
            </div>
            <p class="ac-empty__title">{{ archiveQuery ? '未找到匹配文件' : '系统回收站为空' }}</p>
            <p class="faint">用户从回收站删除或清空文件，且全站无其他引用后，将进入此处等待彻底删除。</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead a-grid">
              <span>文件校验与对象键</span>
              <span class="a-col-stg">存储池</span>
              <span class="a-col-size">体积（原文 / 密文）</span>
              <span class="a-col-time">预计自动删除</span>
              <span class="ac-cell ac-cell--right" aria-hidden="true" />
            </div>

            <div v-for="f in archives" :key="f.Checksum" class="ac-trow a-grid">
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
              <div class="ac-cell a-col-stg">
                <span class="badge mono">{{ f.StorageID }}</span>
              </div>
              <div class="ac-cell a-col-size mono f-num">
                {{ formatBytes(f.SizePlain) }} / {{ formatBytes(f.SizeWire) }}
              </div>
              <div class="ac-cell a-col-time a-purge-cell">
                <span class="f-num">{{ f.ArchivePurgeAt ? formatTime(f.ArchivePurgeAt) : '—' }}</span>
                <span
                  class="badge"
                  :class="isUrgentPurge(f.ArchivePurgeAt) ? 'badge--warn' : ''"
                >
                  {{ formatAutoPurgeRemaining(f.ArchivePurgeAt) }}
                </span>
              </div>
              <div class="ac-cell ac-cell--right">
                <AppButton
                  size="sm"
                  variant="danger"
                  icon="trash"
                  :disabled="purgeBusy || purgeAllBusy"
                  @click="openPurge(f)"
                >
                  彻底删除
                </AppButton>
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
      <template v-else>
        <span>
          共 {{ archiveTotal }} 个待删除文件 · 原文 {{ formatBytes(archivePlainBytes) }} / 密文 {{ formatBytes(archiveWireBytes) }}
        </span>
        <div v-if="archiveTotal > archiveLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="archiveOffset === 0 || archiveLoading"
            @click="archiveOffset = Math.max(0, archiveOffset - archiveLimit); loadArchive()"
          >
            上一页
          </AppButton>
          <span>
            {{ archiveOffset + 1 }}–{{ Math.min(archiveTotal, archiveOffset + archives.length) }}
          </span>
          <AppButton
            size="sm"
            :disabled="archiveOffset + archiveLimit >= archiveTotal || archiveLoading"
            @click="archiveOffset += archiveLimit; loadArchive()"
          >
            下一页
          </AppButton>
        </div>
      </template>
    </footer>

    <!-- 状态修改弹层（仅正常 / 已封禁文件） -->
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
      title="彻底删除文件"
      :message="`确定彻底删除文件「${purgeTarget?.Checksum?.slice(0, 12) || ''}…」吗？`"
      detail="删除后无法恢复，将立即清除存储池中的文件数据并释放空间。"
      confirm-text="彻底删除"
      danger
      :busy="purgeBusy"
      @close="purgeOpen = false"
      @confirm="doPurge"
    />

    <ConfirmDialog
      :open="purgeAllOpen"
      title="清空系统回收站"
      :message="`确定彻底删除系统回收站中的全部 ${archiveTotal} 个文件吗？`"
      :detail="`删除后无法恢复，将立即清除全部无引用文件并释放约 ${formatBytes(archiveWireBytes)} 存储空间。`"
      confirm-text="清空系统回收站"
      danger
      :busy="purgeAllBusy"
      @close="purgeAllOpen = false"
      @confirm="doPurgeAll"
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
  grid-template-columns: minmax(0, 1.4fr) 118px 140px 56px 96px 72px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.a-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) 118px 140px 236px 96px;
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

.a-purge-cell {
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
}

@media (max-width: 880px) {
  .f-grid {
    grid-template-columns: minmax(0, 1fr) 92px 72px;
  }

  .f-col-stg,
  .f-col-size,
  .f-col-ref {
    display: none;
  }

  .a-grid {
    grid-template-columns: minmax(0, 1fr) 120px 96px;
  }

  .a-col-stg,
  .a-col-time {
    display: none;
  }
}
</style>
