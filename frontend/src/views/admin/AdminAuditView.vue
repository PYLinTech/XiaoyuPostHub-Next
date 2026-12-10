<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '@/api/client'
import { Perm, type AuditLog, type TrafficLog } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import {
  formatAuditAction,
  formatDeliveryMode,
  formatDeliveryPurpose,
  formatTrafficActor,
} from '@/lib/auditLabels'
import { formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type AuditTab = 'audit' | 'traffic'

const session = useSession()
const toasts = useToasts()
const auditGate = createRequestGate()
const trafficGate = createRequestGate()

const canAudit = computed(() => session.can(Perm.AdminAudit))
const canSystem = computed(() => session.can(Perm.AdminSystem))

const visibleTabs = computed(() => {
  const list: Array<{ id: AuditTab; label: string }> = []
  if (canAudit.value) list.push({ id: 'audit', label: '审计日志' })
  if (canSystem.value) list.push({ id: 'traffic', label: '流量明细' })
  return list
})

const tab = ref<AuditTab>(visibleTabs.value[0]?.id ?? 'audit')
const auditLoading = ref(false)
const trafficLoading = ref(false)
const currentLoading = computed(() => (tab.value === 'audit' ? auditLoading.value : trafficLoading.value))
const pageLimit = 50

// 审计日志
const auditLogs = ref<AuditLog[]>([])
const auditTotal = ref(0)
const auditOffset = ref(0)
const auditAction = ref('')

const AUDIT_QUICK_FILTERS = [
  { value: '', label: '全部动作' },
  { value: 'admin.user', label: '用户管理' },
  { value: 'admin.group', label: '用户组' },
  { value: 'storage.', label: '存储池' },
  { value: 'admin.crypto.', label: '文件密钥' },
  { value: 'admin.file', label: '文件清理' },
] as const

async function loadAuditLogs(): Promise<void> {
  if (!canAudit.value) return
  const token = auditGate.next()
  auditLoading.value = true
  try {
    const params = new URLSearchParams({
      action: auditAction.value.trim(),
      limit: String(pageLimit),
      offset: String(auditOffset.value),
    })
    const res = await api.get<{ items: AuditLog[] | null; total: number }>(
      `/api/admin/audit?${params.toString()}`,
    )
    if (!auditGate.isLatest(token)) return
    const items = Array.isArray(res.items) ? res.items : []
    const total = res.total || 0
    if (auditOffset.value > 0 && items.length === 0 && total > 0) {
      auditOffset.value = Math.max(0, Math.floor((total - 1) / pageLimit) * pageLimit)
      await loadAuditLogs()
      return
    }
    auditLogs.value = items
    auditTotal.value = total
  } catch (err) {
    if (!auditGate.isLatest(token)) return
    logError('admin.audit.logs', err)
    toasts.error('读取审计日志失败', describeError(err))
  } finally {
    if (auditGate.isLatest(token)) {
      auditLoading.value = false
    }
  }
}

let auditTimer: number | null = null
watch(auditAction, () => {
  auditOffset.value = 0
  if (auditTimer) window.clearTimeout(auditTimer)
  auditTimer = window.setTimeout(() => void loadAuditLogs(), 240)
})

// 流量明细
const trafficLogs = ref<TrafficLog[]>([])
const trafficTotal = ref(0)
const trafficOffset = ref(0)

async function loadTrafficLogs(): Promise<void> {
  if (!canSystem.value) return
  const token = trafficGate.next()
  trafficLoading.value = true
  try {
    const res = await api.get<{ items: TrafficLog[] | null; total: number }>(
      `/api/admin/traffic/logs?limit=${pageLimit}&offset=${trafficOffset.value}`,
    )
    if (!trafficGate.isLatest(token)) return
    const items = Array.isArray(res.items) ? res.items : []
    const total = res.total || 0
    if (trafficOffset.value > 0 && items.length === 0 && total > 0) {
      trafficOffset.value = Math.max(0, Math.floor((total - 1) / pageLimit) * pageLimit)
      await loadTrafficLogs()
      return
    }
    trafficLogs.value = items
    trafficTotal.value = total
  } catch (err) {
    if (!trafficGate.isLatest(token)) return
    logError('admin.traffic.logs', err)
    toasts.error('读取流量日志失败', describeError(err))
  } finally {
    if (trafficGate.isLatest(token)) {
      trafficLoading.value = false
    }
  }
}

function reloadTab(): void {
  if (tab.value === 'audit') void loadAuditLogs()
  else void loadTrafficLogs()
}

watch(tab, () => {
  reloadTab()
})

onMounted(() => {
  reloadTab()
})

onBeforeUnmount(() => {
  auditGate.next()
  trafficGate.next()
  if (auditTimer) {
    window.clearTimeout(auditTimer)
    auditTimer = null
  }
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

        <h1 class="ac-topbar__title">审计与流量</h1>

        <div v-if="tab === 'audit'" class="ac-search">
          <AppIcon name="search" :size="15" class="ac-search__icon" />
          <input
            v-model="auditAction"
            type="text"
            class="ac-search__input"
            placeholder="按动作标识或关键词筛选…"
            aria-label="筛选审计日志"
          />
          <button
            v-if="auditAction"
            type="button"
            class="ac-search__clear"
            aria-label="清空"
            @click="auditAction = ''"
          >
            <AppIcon name="close" :size="14" />
          </button>
        </div>
      </div>

      <div class="ac-topbar__right">
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="reloadTab">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': currentLoading }" />
        </button>
      </div>
    </header>

    <div class="ac-subbar">
      <div class="ac-tabs" role="tablist" aria-label="日志视图">
        <button
          v-for="t in visibleTabs"
          :key="t.id"
          type="button"
          role="tab"
          class="ac-tab"
          :class="{ 'ac-tab--active': tab === t.id }"
          :aria-selected="tab === t.id"
          @click="tab = t.id"
        >
          <span>{{ t.label }}</span>
        </button>
      </div>

      <div v-if="tab === 'audit'" class="ac-seg" role="group" aria-label="快捷动作筛选">
        <button
          v-for="qf in AUDIT_QUICK_FILTERS"
          :key="qf.label"
          type="button"
          class="ac-seg__btn"
          :class="{ 'ac-seg__btn--active': auditAction === qf.value }"
          @click="auditAction = qf.value"
        >
          {{ qf.label }}
        </button>
      </div>
    </div>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <!-- 审计日志 -->
        <template v-if="tab === 'audit'">
          <div v-if="auditLoading && auditLogs.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载审计日志…</p>
          </div>
          <div v-else-if="auditLogs.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon :name="auditAction ? 'search' : 'list'" :size="26" />
            </div>
            <p class="ac-empty__title">{{ auditAction ? '没有匹配的审计记录' : '暂无审计日志' }}</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead au-grid">
              <span>时间 / IP</span>
              <span class="au-col-actor">操作人</span>
              <span>动作与目标</span>
              <span class="au-col-detail">详情摘要</span>
            </div>
            <div v-for="a in auditLogs" :key="a.id" class="ac-trow au-grid">
              <div class="ac-cell au-main">
                <span class="log-num">{{ formatTime(a.createdAt) }}</span>
                <code class="mono log-sub">{{ a.ip }}</code>
              </div>
              <span class="au-col-actor truncate log-num">{{ a.actorName || `#${a.actorId}` }}</span>
              <div class="ac-cell au-main">
                <span class="ac-tag" :title="a.action">{{ formatAuditAction(a.action) }}</span>
                <span class="faint truncate log-sub">{{ a.target || '—' }}</span>
              </div>
              <span class="au-col-detail faint truncate log-num" :title="a.detail">
                {{ a.detail || '—' }}
              </span>
            </div>
          </div>
        </template>

        <!-- 流量明细 -->
        <template v-else>
          <div v-if="trafficLoading && trafficLogs.length === 0" class="ac-empty">
            <span class="spinner" />
            <p class="faint">正在加载流量明细…</p>
          </div>
          <div v-else-if="trafficLogs.length === 0" class="ac-empty">
            <div class="ac-empty__emblem">
              <AppIcon name="activity" :size="26" />
            </div>
            <p class="ac-empty__title">暂无流量明细记录</p>
          </div>
          <div v-else class="ac-table">
            <div class="ac-thead tr-grid">
              <span>记录时间</span>
              <span>渠道与来源</span>
              <span class="tr-col-mode">交付方式 / 用途</span>
              <span class="ac-cell ac-cell--right">传输大小</span>
            </div>
            <div v-for="l in trafficLogs" :key="l.id" class="ac-trow tr-grid">
              <span class="log-num">{{ formatTime(l.createdAt) }}</span>
              <div class="ac-cell tr-actor">
                <span class="ac-tag">{{ formatTrafficActor(l.actorType) }}</span>
                <span class="truncate log-num">{{ l.actorId ? `${l.actorId} · ${l.ip}` : l.ip }}</span>
              </div>
              <span class="tr-col-mode log-num">
                {{ formatDeliveryMode(l.mode) }} · {{ formatDeliveryPurpose(l.purpose) }}
              </span>
              <span class="ac-cell ac-cell--right mono log-num">{{ formatBytes(l.bytes) }}</span>
            </div>
          </div>
        </template>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <footer class="ac-footer">
      <template v-if="tab === 'audit'">
        <span>共 {{ auditTotal }} 条审计日志</span>
        <div v-if="auditTotal > pageLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="auditLoading || auditOffset === 0"
            @click="auditOffset = Math.max(0, auditOffset - pageLimit); loadAuditLogs()"
          >
            上一页
          </AppButton>
          <span>
            {{ auditOffset + 1 }}–{{ Math.min(auditTotal, auditOffset + auditLogs.length) }}
          </span>
          <AppButton
            size="sm"
            :disabled="auditLoading || auditOffset + pageLimit >= auditTotal"
            @click="auditOffset += pageLimit; loadAuditLogs()"
          >
            下一页
          </AppButton>
        </div>
      </template>
      <template v-else>
        <span>共 {{ trafficTotal }} 条流量明细</span>
        <div v-if="trafficTotal > pageLimit" class="ac-pager">
          <AppButton
            size="sm"
            :disabled="trafficLoading || trafficOffset === 0"
            @click="trafficOffset = Math.max(0, trafficOffset - pageLimit); loadTrafficLogs()"
          >
            上一页
          </AppButton>
          <span>
            {{ trafficOffset + 1 }}–{{ Math.min(trafficTotal, trafficOffset + trafficLogs.length) }}
          </span>
          <AppButton
            size="sm"
            :disabled="trafficLoading || trafficOffset + pageLimit >= trafficTotal"
            @click="trafficOffset += pageLimit; loadTrafficLogs()"
          >
            下一页
          </AppButton>
        </div>
      </template>
    </footer>
  </div>
</template>

<style scoped>
.tr-grid {
  display: grid;
  grid-template-columns: 152px minmax(0, 1.3fr) 156px 96px;
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.au-grid {
  display: grid;
  grid-template-columns: 152px 110px minmax(0, 1fr) minmax(0, 1.4fr);
  align-items: center;
  gap: var(--sp-3);
  width: 100%;
  min-width: 0;
  padding-left: var(--sp-4);
  padding-right: var(--sp-4);
}

.au-main {
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}

.log-sub {
  font-size: var(--fs-xs);
  max-width: 100%;
}

.tr-actor {
  gap: 6px;
}

.log-num {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 820px) {
  .tr-grid {
    grid-template-columns: 120px minmax(0, 1fr) 84px;
  }

  .tr-col-mode {
    display: none;
  }

  .au-grid {
    grid-template-columns: 128px 84px minmax(0, 1fr);
  }

  .au-col-detail {
    display: none;
  }
}

@media (max-width: 560px) {
  .au-grid {
    grid-template-columns: 116px minmax(0, 1fr);
  }

  .au-col-actor {
    display: none;
  }
}
</style>
