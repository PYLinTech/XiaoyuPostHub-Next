<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import type { Announcement } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useAnnouncements } from '@/stores/announcements'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type KindFilter = 'all' | 'ticker' | 'announcement' | 'message'

const annStore = useAnnouncements()
const toasts = useToasts()
const gate = createRequestGate()

const announcements = ref<Announcement[]>([])
const loading = ref(false)
const keyword = ref('')
const kindTab = ref<KindFilter>('all')

const modalOpen = ref(false)
const editingAnn = ref<Announcement | null>(null)
const saveBusy = ref(false)

const deleteOpen = ref(false)
const deleteTarget = ref<Announcement | null>(null)
const deleteBusy = ref(false)

const form = reactive({
  kind: 'announcement' as 'ticker' | 'announcement' | 'message',
  audience: 'all' as 'all' | 'users',
  title: '',
  body: '',
  pinned: false,
  status: '1',
})

const annKindOptions: SelectOption[] = [
  { value: 'announcement', label: '系统公告' },
  { value: 'ticker', label: '顶部滚动条幅' },
  { value: 'message', label: '站内通知' },
]

const annAudienceOptions: SelectOption[] = [
  { value: 'all', label: '所有人（含访客）' },
  { value: 'users', label: '仅登录用户' },
]

const annStatusOptions: SelectOption[] = [
  { value: '1', label: '发布生效' },
  { value: '0', label: '下线隐藏' },
]

const tabCounts = computed(() => {
  let ticker = 0
  let announcement = 0
  let message = 0
  for (const a of announcements.value) {
    if (a.kind === 'ticker') ticker += 1
    else if (a.kind === 'message') message += 1
    else announcement += 1
  }
  return {
    all: announcements.value.length,
    ticker,
    announcement,
    message,
  }
})

const filteredAnnouncements = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return announcements.value.filter((a) => {
    if (kindTab.value !== 'all' && a.kind !== kindTab.value) return false
    if (!q) return true
    return a.title.toLowerCase().includes(q) || a.body.toLowerCase().includes(q)
  })
})

async function loadAnnouncements(): Promise<void> {
  const token = gate.next()
  loading.value = true
  try {
    const res = await api.get<Announcement[] | null>('/api/admin/announcements')
    if (!gate.isLatest(token)) return
    announcements.value = Array.isArray(res) ? res : []
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.ann.list', err)
    toasts.error('读取公告失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

function openCreate(): void {
  if (saveBusy.value) return
  editingAnn.value = null
  form.kind = 'announcement'
  form.audience = 'all'
  form.title = ''
  form.body = ''
  form.pinned = false
  form.status = '1'
  modalOpen.value = true
}

function openEdit(a: Announcement): void {
  if (saveBusy.value) return
  editingAnn.value = a
  form.kind = a.kind
  form.audience = a.audience
  form.title = a.title
  form.body = a.body
  form.pinned = a.pinned
  form.status = String(a.status)
  modalOpen.value = true
}

async function submitAnn(): Promise<void> {
  if (saveBusy.value) return
  if (!form.body.trim()) {
    toasts.error('请填写公告正文')
    return
  }
  const currentEdit = editingAnn.value
  const payload = {
    kind: form.kind,
    audience: form.audience,
    title: form.title.trim(),
    body: form.body.trim(),
    pinned: form.pinned,
    status: Number.parseInt(form.status, 10),
    ...(currentEdit
      ? {
          expiresAt: currentEdit.expiresAt,
          targetUserIds: currentEdit.targetUserIds,
        }
      : {}),
  }
  saveBusy.value = true
  try {
    if (currentEdit) {
      await api.patch(`/api/admin/announcements/${currentEdit.id}`, payload)
      toasts.success('公告已更新')
    } else {
      await api.post('/api/admin/announcements', payload)
      toasts.success('公告已发布')
    }
    modalOpen.value = false
    await loadAnnouncements()
    void annStore.loadAnnouncements()
  } catch (err) {
    logError('admin.ann.save', err)
    toasts.error('保存公告失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

function openDelete(a: Announcement): void {
  if (deleteBusy.value) return
  deleteTarget.value = a
  deleteOpen.value = true
}

async function doDelete(): Promise<void> {
  if (!deleteTarget.value || deleteBusy.value) return
  deleteBusy.value = true
  try {
    await api.del(`/api/admin/announcements/${deleteTarget.value.id}`)
    toasts.success('公告已删除')
    deleteOpen.value = false
    deleteTarget.value = null
    await loadAnnouncements()
    void annStore.loadAnnouncements()
  } catch (err) {
    logError('admin.ann.del', err)
    toasts.error('删除失败', describeError(err))
  } finally {
    deleteBusy.value = false
  }
}

onMounted(() => {
  void loadAnnouncements()
})

onBeforeUnmount(() => {
  gate.next()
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

        <h1 class="ac-topbar__title">公告与通知</h1>

        <div class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="ac-search__input"
            placeholder="搜索公告标题或正文…"
            aria-label="搜索系统公告"
          />
          <button
            v-if="keyword"
            type="button"
            class="ac-search__clear"
            aria-label="清空"
            @click="keyword = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ac-topbar__right">
        <AppButton
          size="sm"
          variant="primary"
          icon="plus"
          class="ac-topbar-cta"
          title="发布公告"
          aria-label="发布公告"
          @click="openCreate"
        >
          <span class="ac-btn-label">发布公告</span>
        </AppButton>

        <button
          type="button"
          class="ac-iconbtn"
          title="刷新"
          aria-label="刷新"
          @click="loadAnnouncements"
        >
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist" aria-label="公告类型筛选">
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': kindTab === 'all' }"
          :aria-selected="kindTab === 'all'"
          @click="kindTab = 'all'"
        >
          <span>全部</span>
          <span class="ac-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': kindTab === 'ticker' }"
          :aria-selected="kindTab === 'ticker'"
          @click="kindTab = 'ticker'"
        >
          <span>顶部横幅</span>
          <span class="ac-tab__count">{{ tabCounts.ticker }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': kindTab === 'announcement' }"
          :aria-selected="kindTab === 'announcement'"
          @click="kindTab = 'announcement'"
        >
          <span>系统公告</span>
          <span class="ac-tab__count">{{ tabCounts.announcement }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': kindTab === 'message' }"
          :aria-selected="kindTab === 'message'"
          @click="kindTab = 'message'"
        >
          <span>站内通知</span>
          <span class="ac-tab__count">{{ tabCounts.message }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <div v-if="loading && announcements.length === 0" class="ac-empty">
          <span class="spinner" />
          <p class="faint">正在加载公告…</p>
        </div>
        <div v-else-if="filteredAnnouncements.length === 0" class="ac-empty">
          <div class="ac-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'bell'" :size="26" />
          </div>
          <p class="ac-empty__title">
            {{ keyword || kindTab !== 'all' ? '没有匹配的公告记录' : '暂无全站公告' }}
          </p>
          <AppButton
            v-if="!keyword && kindTab === 'all'"
            size="sm"
            variant="primary"
            icon="plus"
            @click="openCreate"
          >
            发布公告
          </AppButton>
        </div>
        <div v-else class="ac-table">
          <div class="ac-thead ann-grid">
            <span>标题与正文摘要</span>
            <span class="ann-col-kind">类型与受众</span>
            <span>状态</span>
            <span class="ac-cell ac-cell--right" aria-hidden="true" />
          </div>
          <div
            v-for="a in filteredAnnouncements"
            :key="a.id"
            class="ac-trow ac-trow--click ann-grid"
            @click="openEdit(a)"
          >
            <div class="ac-cell ann-main">
              <div class="ann-title-row">
                <strong class="truncate">{{ a.title || '未命名公告' }}</strong>
                <span v-if="a.pinned" class="badge badge--accent">置顶</span>
              </div>
              <span class="faint truncate ann-body">{{ a.body }}</span>
            </div>
            <div class="ac-cell ann-col-kind">
              <span class="badge">
                {{ a.kind === 'ticker' ? '顶部横幅' : a.kind === 'message' ? '站内通知' : '系统公告' }}
              </span>
              <span class="faint ann-aud">
                {{ a.audience === 'users' ? '登录用户' : '所有人' }}
              </span>
            </div>
            <div class="ac-cell">
              <span class="ac-dot-wrap">
                <span class="ac-dot" :class="a.status === 1 ? 'ac-dot--success' : ''" />
                <span>{{ a.status === 1 ? '已发布' : '已隐藏' }}</span>
              </span>
            </div>
            <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
              <button
                type="button"
                class="ac-row-btn"
                title="编辑公告"
                aria-label="编辑公告"
                @click="openEdit(a)"
              >
                <AppIcon name="edit" :size="15" />
              </button>
              <button
                type="button"
                class="ac-row-btn ac-row-btn--danger"
                title="删除公告"
                aria-label="删除公告"
                @click="openDelete(a)"
              >
                <AppIcon name="trash" :size="15" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <span>共 {{ filteredAnnouncements.length }} 条公告</span>
    </footer>

    <!-- 发布 / 编辑公告弹层 -->
    <AppModal
      :open="modalOpen"
      :title="editingAnn ? '编辑公告' : '发布全站公告'"
      width="md"
      :busy="saveBusy"
      @close="modalOpen = false"
    >
      <form id="admin-ann-form" class="stack" @submit.prevent="submitAnn">
        <div class="ac-form-grid">
          <FormField label="公告类型">
            <AppSelect v-model="form.kind" :options="annKindOptions" :disabled="saveBusy" />
          </FormField>
          <FormField label="可见受众">
            <AppSelect
              v-model="form.audience"
              :options="annAudienceOptions"
              :disabled="saveBusy"
            />
          </FormField>
        </div>
        <div class="ac-form-grid">
          <FormField label="公告标题">
            <input
              v-model="form.title"
              type="text"
              class="input ac-input"
              placeholder="输入公告标题"
              :disabled="saveBusy"
            />
          </FormField>
          <FormField label="发布状态">
            <AppSelect v-model="form.status" :options="annStatusOptions" :disabled="saveBusy" />
          </FormField>
        </div>
        <FormField label="公告正文（支持 Markdown）" required>
          <textarea
            v-model="form.body"
            class="textarea ac-input"
            rows="4"
            placeholder="输入公告正文…"
            :disabled="saveBusy"
          />
        </FormField>
        <label class="ann-check">
          <input v-model="form.pinned" type="checkbox" :disabled="saveBusy" />
          <span>置顶显示</span>
        </label>
      </form>
      <template #footer>
        <AppButton :disabled="saveBusy" @click="modalOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-ann-form" variant="primary" :loading="saveBusy">
          {{ editingAnn ? '保存公告' : '发布公告' }}
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="deleteOpen"
      title="删除系统公告"
      :message="`确定删除公告「${deleteTarget?.title || '未命名公告'}」吗？`"
      confirm-text="删除公告"
      danger
      :busy="deleteBusy"
      @close="deleteOpen = false"
      @confirm="doDelete"
    />
  </div>
</template>

<style scoped>
.ann-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.7fr) 168px 84px 72px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.ann-main {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.ann-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  font-size: var(--fs-sm);
}

.ann-body {
  font-size: var(--fs-xs);
  max-width: 100%;
}

.ann-col-kind {
  gap: 6px;
}

.ann-aud {
  font-size: var(--fs-xs);
}

.ann-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-sm);
  cursor: pointer;
}

@media (max-width: 820px) {
  .ann-grid {
    grid-template-columns: minmax(0, 1fr) 80px 72px;
  }

  .ann-col-kind {
    display: none;
  }
}
</style>
