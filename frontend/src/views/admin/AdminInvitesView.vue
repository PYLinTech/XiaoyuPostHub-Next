<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api } from '@/api/client'
import { Perm, type GroupWithQuotas, type InviteCode } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { useContextMenu } from '@/composables/useContextMenu'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatTime } from '@/lib/format'
import {
  canManageGroup,
  GroupLevel,
  pickDefaultGroupName,
  type GroupActorContext,
} from '@/lib/groups'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type InviteStatusTab = 'all' | 'enabled' | 'disabled'
type InviteAction = 'delete' | 'disable' | 'enable'

const INV_CONFIRM_META: Record<
  InviteAction,
  { title: string; verb: string; detail: string }
> = {
  delete: {
    title: '删除邀请码',
    verb: '删除',
    detail: '删除后该邀请码将立即失效，不可恢复。',
  },
  disable: {
    title: '停用邀请码',
    verb: '停用',
    detail: '停用后新用户将无法使用该邀请码注册。',
  },
  enable: {
    title: '启用邀请码',
    verb: '启用',
    detail: '',
  },
}

const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()

const invites = ref<InviteCode[]>([])
const groups = ref<GroupWithQuotas[]>([])
const loading = ref(false)
const keyword = ref('')
const statusTab = ref<InviteStatusTab>('all')

const modalOpen = ref(false)
const createBusy = ref(false)

const form = reactive({
  code: '',
  groupName: 'normal',
  usesMode: 'limited' as 'unlimited' | 'limited',
  maxUses: 1,
  expiry: '604800',
  note: '',
})

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制次数' },
]

const expiryOptions: SelectOption[] = [
  { value: 'never', label: '永不过期' },
  { value: '86400', label: '24 小时' },
  { value: '604800', label: '7 天' },
  { value: '2592000', label: '30 天' },
]

const actorCtx = computed<GroupActorContext>(() => ({
  id: session.state.user?.id,
  groupName: session.state.user?.groupName,
  groupPriority:
    session.state.user?.groupPriority ??
    (session.state.user?.groupName === 'admin' ? GroupLevel.Admin : 0),
  permissions: session.state.permissions,
}))

const assignableGroups = computed(() =>
  groups.value.filter((g) => g.Name !== 'guest' && canManageGroup(actorCtx.value, g)),
)

const groupOptions = computed<SelectOption[]>(() =>
  assignableGroups.value.map((g) => ({
    value: g.Name,
    label: `${g.DisplayName || g.Name} (${g.Name} · Lv.${g.Priority})`,
  })),
)

const tabCounts = computed(() => {
  let enabled = 0
  let disabled = 0
  for (const inv of invites.value) {
    if (inv.status === 1) enabled += 1
    else disabled += 1
  }
  return { all: invites.value.length, enabled, disabled }
})

const filteredInvites = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return invites.value.filter((inv) => {
    if (statusTab.value === 'enabled' && inv.status !== 1) return false
    if (statusTab.value === 'disabled' && inv.status === 1) return false
    if (!q) return true
    return (
      inv.code.toLowerCase().includes(q) ||
      inv.groupName.toLowerCase().includes(q) ||
      inv.note.toLowerCase().includes(q)
    )
  })
})

async function loadInvites(): Promise<void> {
  const token = gate.next()
  loading.value = true
  try {
    const [invRes, grpRes] = await Promise.all([
      api.get<InviteCode[] | null>('/api/admin/invites'),
      session.can(Perm.AdminGroups)
        ? api.get<GroupWithQuotas[] | null>('/api/admin/groups')
        : Promise.resolve<GroupWithQuotas[] | null>(null),
    ])
    if (!gate.isLatest(token)) return
    invites.value = Array.isArray(invRes) ? invRes : []
    if (Array.isArray(grpRes)) {
      groups.value = grpRes
      if (!assignableGroups.value.some((g) => g.Name === form.groupName)) {
        form.groupName = pickDefaultGroupName(assignableGroups.value)
      }
    }
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.invites.list', err)
    toasts.error('读取邀请码失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

function openCreateModal(): void {
  if (createBusy.value) return
  form.code = ''
  form.groupName = pickDefaultGroupName(assignableGroups.value)
  form.usesMode = 'limited'
  form.maxUses = 1
  form.expiry = '604800'
  form.note = ''
  modalOpen.value = true
}

async function submitInvite(): Promise<void> {
  if (createBusy.value) return
  let expiresInSec: number | null = null
  if (form.expiry !== 'never') {
    const n = Number.parseInt(form.expiry, 10)
    expiresInSec = Number.isFinite(n) && n > 0 ? n : null
  }
  createBusy.value = true
  try {
    await api.post('/api/admin/invites', {
      code: form.code.trim(),
      groupName: form.groupName.trim() || 'normal',
      maxUses: form.usesMode === 'limited' ? Math.max(1, Math.floor(form.maxUses || 1)) : null,
      expiresInSec,
      note: form.note.trim(),
    })
    modalOpen.value = false
    toasts.success('邀请码已生成')
    void loadInvites()
  } catch (err) {
    logError('admin.invites.create', err)
    toasts.error('生成邀请码失败', describeError(err))
  } finally {
    createBusy.value = false
  }
}

const invConfirmOpen = ref(false)
const invConfirmTarget = ref<InviteCode | null>(null)
const invConfirmAction = ref<InviteAction>('delete')
const invConfirmBusy = ref(false)

function openToggleInvite(inv: InviteCode): void {
  if (invConfirmBusy.value) return
  closeInvMenu()
  invConfirmTarget.value = inv
  invConfirmAction.value = inv.status === 1 ? 'disable' : 'enable'
  invConfirmOpen.value = true
}

function openDeleteInvite(inv: InviteCode): void {
  if (invConfirmBusy.value) return
  closeInvMenu()
  invConfirmTarget.value = inv
  invConfirmAction.value = 'delete'
  invConfirmOpen.value = true
}

const invConfirmMeta = computed(() => INV_CONFIRM_META[invConfirmAction.value])
const invConfirmTitle = computed(() => invConfirmMeta.value.title)
const invConfirmMessage = computed(
  () => `确定${invConfirmMeta.value.verb}邀请码「${invConfirmTarget.value?.code || ''}」吗？`,
)
const invConfirmDetail = computed(() => invConfirmMeta.value.detail)
const invConfirmText = computed(() => invConfirmMeta.value.title)

async function doInviteConfirm(): Promise<void> {
  const inv = invConfirmTarget.value
  if (!inv || invConfirmBusy.value) return
  invConfirmBusy.value = true
  try {
    if (invConfirmAction.value === 'delete') {
      await api.del(`/api/admin/invites/${inv.id}`)
      invConfirmOpen.value = false
      invConfirmTarget.value = null
      toasts.success('邀请码已删除')
    } else {
      const nextStatus = invConfirmAction.value === 'enable' ? 1 : 0
      await api.patch(`/api/admin/invites/${inv.id}`, { status: nextStatus })
      invConfirmOpen.value = false
      invConfirmTarget.value = null
      toasts.success(nextStatus === 1 ? '邀请码已启用' : '邀请码已停用')
    }
    void loadInvites()
  } catch (err) {
    logError(
      invConfirmAction.value === 'delete' ? 'admin.invites.del' : 'admin.invites.toggle',
      err,
    )
    toasts.error(invConfirmAction.value === 'delete' ? '删除失败' : '更新状态失败', describeError(err))
  } finally {
    invConfirmBusy.value = false
  }
}

async function copyInvite(code: string): Promise<void> {
  closeInvMenu()
  await copyWithToast(code, '邀请码已复制', toasts)
}

const {
  menu: invMenu,
  menuEl: invMenuEl,
  close: closeInvMenu,
  openForButton: openMenuForButton,
  openAtEvent: openMenuAtEvent,
} = useContextMenu<{ item: InviteCode; x: number; y: number }>()

function openInvBtnMenu(item: InviteCode, event: MouseEvent): void {
  if (invMenu.value?.item.id === item.id) {
    closeInvMenu()
    return
  }
  openMenuForButton(event, ({ x, y }) => ({ item, x, y }), 164)
}

function onInvContextMenu(item: InviteCode, event: MouseEvent): void {
  openMenuAtEvent(event, ({ x, y }) => ({ item, x, y }))
}

onMounted(() => {
  void loadInvites()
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

        <h1 class="ac-topbar__title">注册邀请码</h1>

        <div class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="keyword"
            type="text"
            class="ac-search__input"
            placeholder="搜索邀请码、备注或用户组…"
            aria-label="搜索邀请码"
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
          title="生成邀请码"
          aria-label="生成邀请码"
          @click="openCreateModal"
        >
          <span class="ac-btn-label">生成邀请码</span>
        </AppButton>

        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="loadInvites">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist" aria-label="邀请码状态筛选">
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': statusTab === 'all' }"
          :aria-selected="statusTab === 'all'"
          @click="statusTab = 'all'"
        >
          <span>全部</span>
          <span class="ac-tab__count">{{ tabCounts.all }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': statusTab === 'enabled' }"
          :aria-selected="statusTab === 'enabled'"
          @click="statusTab = 'enabled'"
        >
          <span>启用</span>
          <span class="ac-tab__count">{{ tabCounts.enabled }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': statusTab === 'disabled' }"
          :aria-selected="statusTab === 'disabled'"
          @click="statusTab = 'disabled'"
        >
          <span>停用</span>
          <span class="ac-tab__count">{{ tabCounts.disabled }}</span>
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <div v-if="loading && invites.length === 0" class="ac-empty">
          <span class="spinner" />
          <p class="faint">正在加载邀请码…</p>
        </div>
        <div v-else-if="filteredInvites.length === 0" class="ac-empty">
          <div class="ac-empty__emblem">
            <AppIcon :name="keyword ? 'search' : 'key'" :size="26" />
          </div>
          <p class="ac-empty__title">
            {{ keyword || statusTab !== 'all' ? '没有匹配的邀请码' : '暂无注册邀请码' }}
          </p>
          <p v-if="!keyword && statusTab === 'all'" class="ac-empty__hint">
            仅在「仅邀请码注册」模式下生效
          </p>
          <AppButton
            v-if="!keyword && statusTab === 'all'"
            size="sm"
            variant="primary"
            icon="plus"
            @click="openCreateModal"
          >
            生成邀请码
          </AppButton>
        </div>
        <div v-else class="ac-table">
          <div class="ac-thead inv-grid">
            <span>邀请码 / 备注</span>
            <span class="inv-col-group">分配用户组</span>
            <span>状态</span>
            <span class="inv-col-used">使用进度</span>
            <span class="inv-col-exp">有效期</span>
            <span class="ac-cell ac-cell--right" aria-hidden="true" />
          </div>
          <div
            v-for="inv in filteredInvites"
            :key="inv.id"
            class="ac-trow ac-trow--click inv-grid"
            :class="{ 'ac-trow--menu': invMenu?.item.id === inv.id }"
            @click="copyInvite(inv.code)"
            @contextmenu="onInvContextMenu(inv, $event)"
          >
            <div class="ac-cell inv-main">
              <code class="mono truncate inv-code">{{ inv.code }}</code>
              <span v-if="inv.note" class="faint truncate inv-note">{{ inv.note }}</span>
            </div>
            <div class="ac-cell inv-col-group">
              <span class="badge">{{ inv.groupName }}</span>
            </div>
            <div class="ac-cell">
              <span class="ac-dot-wrap">
                <span class="ac-dot" :class="inv.status === 1 ? 'ac-dot--success' : 'ac-dot--danger'" />
                <span>{{ inv.status === 1 ? '启用' : '停用' }}</span>
              </span>
            </div>
            <div class="ac-cell inv-col-used mono inv-num">
              {{ inv.usedCount }} / {{ inv.maxUses === null ? '不限' : inv.maxUses }}
            </div>
            <div class="ac-cell inv-col-exp inv-num">
              {{ inv.expiresAt === null ? '永久有效' : formatTime(inv.expiresAt) }}
            </div>
            <div class="ac-cell ac-cell--right ac-row-actions" @click.stop>
              <button
                type="button"
                class="ac-row-btn"
                title="复制邀请码"
                aria-label="复制邀请码"
                @click="copyInvite(inv.code)"
              >
                <AppIcon name="copy" :size="15" />
              </button>
              <button
                type="button"
                class="ac-row-btn inv-trigger"
                title="更多"
                aria-label="更多操作"
                @click="openInvBtnMenu(inv, $event)"
              >
                <AppIcon name="ri-more-fill" :size="17" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <span>共 {{ filteredInvites.length }} 个邀请码</span>
    </footer>

    <!-- 右键 / 三点菜单 -->
    <Teleport to="body">
      <div
        v-if="invMenu"
        ref="invMenuEl"
        class="ac-menu"
        role="menu"
        :style="{ top: `${invMenu.y}px`, left: `${invMenu.x}px` }"
      >
        <button type="button" class="ac-menu__item" role="menuitem" @click="copyInvite(invMenu.item.code)">
          <AppIcon name="copy" :size="15" />
          <span>复制邀请码</span>
        </button>
        <button type="button" class="ac-menu__item" role="menuitem" @click="openToggleInvite(invMenu.item)">
          <AppIcon :name="invMenu.item.status === 1 ? 'pause' : 'play'" :size="15" />
          <span>{{ invMenu.item.status === 1 ? '停用邀请码' : '启用邀请码' }}</span>
        </button>
        <hr class="ac-menu__sep" />
        <button
          type="button"
          class="ac-menu__item ac-menu__item--danger"
          role="menuitem"
          @click="openDeleteInvite(invMenu.item)"
        >
          <AppIcon name="trash" :size="15" />
          <span>删除邀请码</span>
        </button>
      </div>
    </Teleport>

    <!-- 生成邀请码弹层 -->
    <AppModal
      :open="modalOpen"
      title="生成邀请码"
      width="sm"
      :busy="createBusy"
      @close="modalOpen = false"
    >
      <form id="admin-invite-form" class="stack" @submit.prevent="submitInvite">
        <FormField label="自定义邀请码（留空自动生成）">
          <input
            v-model="form.code"
            type="text"
            class="input mono ac-input"
            placeholder="输入自定义邀请码"
            :disabled="createBusy"
          />
        </FormField>
        <FormField label="注册后分配用户组">
          <AppSelect
            v-if="groupOptions.length > 0"
            v-model="form.groupName"
            :options="groupOptions"
            :disabled="createBusy"
          />
          <input
            v-else
            v-model="form.groupName"
            type="text"
            class="input mono ac-input"
            placeholder="输入用户组标识"
            :disabled="createBusy"
          />
        </FormField>
        <FormField label="可使用次数">
          <div class="ac-limit-pair">
            <AppSelect v-model="form.usesMode" :options="limitOptions" :disabled="createBusy" />
            <NumberStepperInput
              v-if="form.usesMode === 'limited'"
              v-model="form.maxUses"
              :min="1"
              :disabled="createBusy"
            />
          </div>
        </FormField>
        <FormField label="有效期">
          <AppSelect v-model="form.expiry" :options="expiryOptions" :disabled="createBusy" />
        </FormField>
        <FormField label="备注">
          <input
            v-model="form.note"
            type="text"
            class="input ac-input"
            placeholder="输入备注"
            :disabled="createBusy"
          />
        </FormField>
      </form>
      <template #footer>
        <AppButton :disabled="createBusy" @click="modalOpen = false">取消</AppButton>
        <AppButton type="submit" form="admin-invite-form" variant="primary" :loading="createBusy">
          生成邀请码
        </AppButton>
      </template>
    </AppModal>

    <ConfirmDialog
      :open="invConfirmOpen"
      :title="invConfirmTitle"
      :message="invConfirmMessage"
      :detail="invConfirmDetail"
      :confirm-text="invConfirmText"
      :danger="invConfirmAction !== 'enable'"
      :busy="invConfirmBusy"
      @close="invConfirmOpen = false"
      @confirm="doInviteConfirm"
    />
  </div>
</template>

<style scoped>
.inv-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) 110px 84px 104px 148px 68px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.inv-main {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.inv-code {
  max-width: 100%;
  font-size: var(--fs-sm);
  font-weight: 650;
  color: var(--c-accent);
}

.inv-note {
  font-size: var(--fs-xs);
  max-width: 100%;
}

.inv-num {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 820px) {
  .inv-grid {
    grid-template-columns: minmax(0, 1fr) 92px 84px 68px;
  }

  .inv-col-used,
  .inv-col-exp {
    display: none;
  }
}

@media (max-width: 560px) {
  .inv-grid {
    grid-template-columns: minmax(0, 1fr) 76px 68px;
  }

  .inv-col-group {
    display: none;
  }
}
</style>
