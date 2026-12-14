<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import {
  Perm,
  type AuditLog,
  type OverviewStats,
  type StoragePoolView,
  type TrafficDaily,
} from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { createRequestGate, describeError, logError } from '@/lib/async'
import {
  formatAuditAction,
  formatTrafficActor,
  TRAFFIC_CHANNEL_COLORS,
} from '@/lib/auditLabels'
import { formatBytes, formatRelative } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type TimeWindowDays = 7 | 14 | 30

interface DaySeries {
  day: string
  shortDay: string
  totalBytes: number
  requests: number
  segments: Array<{
    actorType: string
    label: string
    bytes: number
    requests: number
    color: string
  }>
}

interface ChartBarRect {
  actorType: string
  color: string
  y: number
  h: number
}

const CHANNEL_ORDER = ['user', 'share', 'direct', 'pickup', 'guest'] as const

const router = useRouter()
const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()
const trafficGate = createRequestGate()

const canStorage = computed(() => session.can(Perm.AdminStorage))
const canAudit = computed(() => session.can(Perm.AdminAudit))
const canUsers = computed(() => session.canAny(Perm.AdminUsers, Perm.AdminGroups))
const canFiles = computed(() => session.can(Perm.AdminFiles))
const canMail = computed(() => session.canAny(Perm.AdminMail, Perm.AdminUnbind))

const days = ref<TimeWindowDays>(14)
const overview = ref<OverviewStats | null>(null)
const pools = ref<StoragePoolView[]>([])
const trafficDaily = ref<TrafficDaily[]>([])
const recentAudits = ref<AuditLog[]>([])
const loading = ref(false)
const trafficLoading = ref(false)
const hoveredDayIdx = ref<number | null>(null)

async function loadAll(): Promise<void> {
  const token = gate.next()
  trafficGate.next()
  loading.value = true
  try {
    const [ov, daily, stg, auditRes] = await Promise.all([
      api.get<OverviewStats>('/api/admin/overview'),
      api.get<TrafficDaily[] | null>(`/api/admin/traffic/daily?days=${days.value}`),
      canStorage.value
        ? api.get<StoragePoolView[] | null>('/api/admin/storages')
        : Promise.resolve<StoragePoolView[] | null>(null),
      canAudit.value
        ? api.get<{ items: AuditLog[] | null; total: number }>('/api/admin/audit?limit=6&offset=0')
        : Promise.resolve<{ items: AuditLog[] | null; total: number }>({ items: [], total: 0 }),
    ])
    if (!gate.isLatest(token)) return
    overview.value = ov
    trafficDaily.value = Array.isArray(daily) ? daily : []
    pools.value = Array.isArray(stg) ? stg : []
    recentAudits.value = Array.isArray(auditRes?.items) ? auditRes.items : []
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.overview', err)
    toasts.error('加载运行概览失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

async function selectDays(nextDays: TimeWindowDays): Promise<void> {
  if (days.value === nextDays && !trafficLoading.value) return
  days.value = nextDays
  hoveredDayIdx.value = null
  const token = trafficGate.next()
  trafficLoading.value = true
  try {
    const daily = await api.get<TrafficDaily[] | null>(`/api/admin/traffic/daily?days=${nextDays}`)
    if (!trafficGate.isLatest(token)) return
    trafficDaily.value = Array.isArray(daily) ? daily : []
  } catch (err) {
    if (!trafficGate.isLatest(token)) return
    logError('admin.overview.traffic', err)
    toasts.error('刷新流量趋势失败', describeError(err))
  } finally {
    if (trafficGate.isLatest(token)) {
      trafficLoading.value = false
    }
  }
}

function formatUptime(startedAt?: number): string {
  if (!startedAt || startedAt <= 0) return '运行中'
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - startedAt)
  const d = Math.floor(diff / 86400)
  const h = Math.floor((diff % 86400) / 3600)
  const m = Math.floor((diff % 3600) / 60)
  if (d > 0) return `已运行 ${d} 天 ${h} 时`
  if (h > 0) return `已运行 ${h} 时 ${m} 分`
  return `已运行 ${Math.max(1, m)} 分钟`
}

const activePoolCount = computed(() => {
  if (!canStorage.value) return null
  return pools.value.filter((p) => p.status === 'active').length
})

const systemHealth = computed(() => {
  const o = overview.value
  if (activePoolCount.value !== null && activePoolCount.value === 0 && !loading.value) {
    return {
      tone: 'danger' as const,
      label: '无可用存储池',
    }
  }
  const pendingUnbinds = o?.pendingUnbindRequests ?? 0
  const disabledFiles = o?.disabledFiles ?? 0
  if (pendingUnbinds > 0 || disabledFiles > 0) {
    const parts: string[] = []
    if (pendingUnbinds > 0) parts.push(`${pendingUnbinds} 条解绑待审`)
    if (disabledFiles > 0) parts.push(`${disabledFiles} 个文件封禁`)
    return {
      tone: 'warn' as const,
      label: parts.join(' · '),
    }
  }
  return {
    tone: 'success' as const,
    label: o?.runtime ? `运行正常 · ${formatUptime(o.runtime.startedAt)}` : '运行正常',
  }
})

// ---------------------------------------------------------------- Row 1: 4 项紧凑 KPI

const rangeSummary = computed(() => {
  let bytes = 0
  let requests = 0
  for (const r of trafficDaily.value) {
    bytes += r.bytes
    requests += r.requests
  }
  return { bytes, requests }
})

const kpiCards = computed(() => {
  const o = overview.value
  const activeShares = o?.activeShares ?? 0
  const activeDirect = o?.activeDirectLinks ?? 0
  return [
    {
      label: '用户规模',
      value: o ? String(o.users) : '—',
      sub: o ? `7 日活跃 ${o.activeUsers7d} · 新增 +${o.newUsers7d}` : '读取中…',
      icon: 'users',
      tone: 'accent',
      to: canUsers.value ? '/admin/users' : '',
    },
    {
      label: '存储总占用',
      value: o ? formatBytes(o.plainBytes) : '—',
      sub: o
        ? `${o.files} 个文件 · 系统回收站 ${formatBytes(o.archiveBytes)}`
        : '读取中…',
      icon: 'hardDrive',
      tone: 'success',
      to: canFiles.value ? '/admin/files' : canStorage.value ? '/admin/storages' : '',
    },
    {
      label: '生效外链',
      value: o ? String(activeShares + activeDirect) : '—',
      sub: o ? `公开分享 ${activeShares} · 直链 ${activeDirect}` : '读取中…',
      icon: 'share',
      tone: 'warn',
      to: canFiles.value ? '/admin/files' : '',
    },
    {
      label: `近 ${days.value} 日交付流量`,
      value: o ? formatBytes(rangeSummary.value.bytes) : '—',
      sub: o
        ? `${rangeSummary.value.requests} 次请求 · 7 日收信 ${o.mail7d} 封`
        : '读取中…',
      icon: 'activity',
      tone: 'accent',
      to: canAudit.value ? '/admin/audit' : '',
    },
  ]
})

// ---------------------------------------------------------------- Row 2 Left: N 日堆叠柱状图

const SVG_W = 640
const SVG_H = 216
const PAD_L = 56
const PAD_R = 14
const PAD_T = 14
const PAD_B = 28
const PLOT_W = SVG_W - PAD_L - PAD_R
const PLOT_H = SVG_H - PAD_T - PAD_B

function dayDateKey(date: Date): string {
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}`
}

const daySeries = computed<DaySeries[]>(() => {
  const count = days.value
  const map = new Map<string, Map<string, { bytes: number; requests: number }>>()
  const now = new Date()
  for (let i = count - 1; i >= 0; i--) {
    const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - i)
    map.set(dayDateKey(d), new Map())
  }
  for (const row of trafficDaily.value) {
    const bucket = map.get(row.day)
    if (!bucket) continue
    const prev = bucket.get(row.actorType) ?? { bytes: 0, requests: 0 }
    prev.bytes += row.bytes
    prev.requests += row.requests
    bucket.set(row.actorType, prev)
  }

  const out: DaySeries[] = []
  for (const [day, bucket] of map.entries()) {
    let totalBytes = 0
    let requests = 0
    const segments: DaySeries['segments'] = []
    const extraTypes: string[] = []
    for (const key of bucket.keys()) {
      if (!(CHANNEL_ORDER as readonly string[]).includes(key)) {
        extraTypes.push(key)
      }
    }
    for (const actorType of [...CHANNEL_ORDER, ...extraTypes]) {
      const val = bucket.get(actorType)
      if (!val || val.bytes <= 0) {
        if (val) requests += val.requests
        continue
      }
      totalBytes += val.bytes
      requests += val.requests
      segments.push({
        actorType,
        label: formatTrafficActor(actorType),
        bytes: val.bytes,
        requests: val.requests,
        color: TRAFFIC_CHANNEL_COLORS[actorType] ?? '#7e8a9a',
      })
    }
    out.push({
      day,
      shortDay: day.slice(5),
      totalBytes,
      requests,
      segments,
    })
  }
  return out
})

const yScaleMax = computed(() => {
  let max = 0
  for (const d of daySeries.value) {
    if (d.totalBytes > max) max = d.totalBytes
  }
  if (max <= 0) return 1024 * 1024
  return max * 1.15
})

const yTicks = computed(() => {
  const max = yScaleMax.value
  return [1, 0.66, 0.33, 0].map((ratio) => ({
    y: PAD_T + PLOT_H * (1 - ratio),
    label: ratio === 0 ? '0' : formatBytes(Math.round(max * ratio)),
  }))
})

const chartCols = computed(() => {
  const list = daySeries.value
  const n = list.length || 1
  const slotW = PLOT_W / n
  const barW = Math.max(6, Math.min(24, slotW * 0.62))
  const labelEvery = n <= 7 ? 1 : n <= 14 ? 2 : 5
  const max = yScaleMax.value

  return list.map((d, idx) => {
    const cx = PAD_L + slotW * idx + slotW / 2
    const x = cx - barW / 2
    let cursorY = PAD_T + PLOT_H
    const rects: ChartBarRect[] = []
    for (const seg of d.segments) {
      const rawH = (seg.bytes / max) * PLOT_H
      const h = seg.bytes > 0 ? Math.max(2, rawH) : 0
      cursorY -= h
      rects.push({
        actorType: seg.actorType,
        color: seg.color,
        y: Math.max(PAD_T, cursorY),
        h,
      })
    }
    const showLabel = idx === 0 || idx === n - 1 || idx % labelEvery === 0
    return {
      idx,
      day: d.day,
      shortDay: d.shortDay,
      slotX: PAD_L + slotW * idx,
      slotW,
      barX: x,
      barW,
      cx,
      rects,
      showLabel,
      series: d,
    }
  })
})

const hoveredCol = computed(() =>
  hoveredDayIdx.value !== null ? (chartCols.value[hoveredDayIdx.value] ?? null) : null,
)

const tooltipStyle = computed(() => {
  const col = hoveredCol.value
  if (!col) return {}
  const pct = (col.cx / SVG_W) * 100
  if (pct > 70) {
    return { right: `${Math.max(2, 100 - pct + 2)}%` }
  }
  return { left: `${Math.min(72, Math.max(2, pct))}%` }
})

const channelTotals = computed(() => {
  const sums = new Map<string, { bytes: number; requests: number }>()
  let grandTotal = 0
  for (const r of trafficDaily.value) {
    const prev = sums.get(r.actorType) ?? { bytes: 0, requests: 0 }
    prev.bytes += r.bytes
    prev.requests += r.requests
    sums.set(r.actorType, prev)
    grandTotal += r.bytes
  }
  const extraKeys = [...sums.keys()].filter(
    (k) => !(CHANNEL_ORDER as readonly string[]).includes(k),
  )
  const ordered = [...CHANNEL_ORDER, ...extraKeys]
    .map((actorType) => {
      const item = sums.get(actorType)
      if (!item || (item.bytes === 0 && item.requests === 0)) return null
      const pct = grandTotal > 0 ? Math.round((item.bytes / grandTotal) * 100) : 0
      return {
        actorType,
        label: formatTrafficActor(actorType),
        bytes: item.bytes,
        requests: item.requests,
        pct,
        color: TRAFFIC_CHANNEL_COLORS[actorType] ?? '#7e8a9a',
      }
    })
    .filter((it): it is NonNullable<typeof it> => it !== null)
  return ordered
})

// ---------------------------------------------------------------- Row 2 Right: 存储池与数据库

const poolRows = computed(() =>
  pools.value.map((p) => {
    const pct =
      p.quotaBytes !== null && p.quotaBytes > 0
        ? Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100))
        : null
    return {
      pool: p,
      driverLabel:
        p.driver === 'local'
          ? '本地目录'
          : p.object?.provider?.toUpperCase() || '对象存储',
      statusCls:
        p.status === 'active'
          ? 'ac-status-pill--success'
          : p.status === 'readonly'
            ? 'ac-status-pill--warn'
            : 'ac-status-pill--danger',
      dotCls:
        p.status === 'active'
          ? 'ac-dot--success'
          : p.status === 'readonly'
            ? 'ac-dot--warn'
            : 'ac-dot--danger',
      statusLabel: p.status === 'active' ? '启用' : p.status === 'readonly' ? '只读' : '停用',
      pct,
      meterTone:
        pct !== null && pct >= 90
          ? 'meter__fill--danger'
          : pct !== null && pct >= 75
            ? 'meter__fill--warn'
            : '',
    }
  }),
)

// ---------------------------------------------------------------- Row 3 Left: 待办事项与核心服务

interface TodoItem {
  id: string
  tone: 'danger' | 'warn' | 'muted'
  label: string
  hint: string
  to: string
  cta: string
}

const todoItems = computed<TodoItem[]>(() => {
  const o = overview.value
  const list: TodoItem[] = []
  if (activePoolCount.value === 0 && !loading.value) {
    list.push({
      id: 'no-pool',
      tone: 'danger',
      label: '当前没有启用中的存储池',
      hint: '用户上传与入站邮件将无法写入',
      to: '/admin/storages',
      cta: '去配置',
    })
  }
  if (o && (o.pendingUnbindRequests ?? 0) > 0 && canMail.value) {
    list.push({
      id: 'unbind',
      tone: 'warn',
      label: `${o.pendingUnbindRequests} 条邮箱解绑申请待审核`,
      hint: '等待管理员审批处理',
      to: '/admin/mail',
      cta: '去审核',
    })
  }
  if (o && (o.disabledFiles ?? 0) > 0 && canFiles.value) {
    list.push({
      id: 'disabled-files',
      tone: 'warn',
      label: `${o.disabledFiles} 个物理文件处于封禁状态`,
      hint: '引用节点无法下载与预览',
      to: '/admin/files',
      cta: '查看文件池',
    })
  }
  if (o && (o.archiveBatches ?? 0) > 0 && canFiles.value) {
    list.push({
      id: 'archive',
      tone: 'muted',
      label: `系统回收站有 ${o.archiveBatches} 个待删除文件`,
      hint: `累计占用 ${formatBytes(o.archiveBytes ?? 0)}，可前往彻底删除或等待自动清理`,
      to: '/admin/files?tab=archive',
      cta: '查看回收站',
    })
  }
  if (o && (o.disabledUsers ?? 0) > 0 && canUsers.value) {
    list.push({
      id: 'disabled-users',
      tone: 'muted',
      label: `${o.disabledUsers} 个账号已停用`,
      hint: '可前往账号列表恢复或管理',
      to: '/admin/users',
      cta: '查看账号',
    })
  }
  return list
})

const serviceTiles = computed(() => {
  const rt = overview.value?.runtime
  if (!rt) return []
  return [
    {
      label: '运行模式',
      value: rt.siteMode === 'files_only' ? '仅网盘' : '网盘 + 邮箱',
      on: true,
    },
    {
      label: '注册策略',
      value:
        rt.registerMode === 'open'
          ? '自由注册'
          : rt.registerMode === 'closed'
            ? '已关闭'
            : `仅邀请 (${overview.value?.activeInvites ?? 0})`,
      on: rt.registerMode !== 'closed',
    },
    {
      label: '入站收信',
      value: rt.mailReceiveEnabled ? '已开启' : '已关闭',
      on: rt.mailReceiveEnabled,
    },
    {
      label: '直链外链',
      value: rt.directLinkEnabled ? '已启用' : '已禁用',
      on: rt.directLinkEnabled,
    },
    {
      label: '开放 API',
      value: rt.apiEnabled ? '已启用' : '已禁用',
      on: rt.apiEnabled,
    },
    {
      label: '访客下载',
      value: rt.guestDownload ? '允许' : '禁止',
      on: rt.guestDownload,
    },
  ]
})

onMounted(() => {
  void loadAll()
})

onBeforeUnmount(() => {
  gate.next()
  trafficGate.next()
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page ac-page--canvas">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>
        <h1 class="ac-topbar__title">运行概览</h1>
        <span
          class="ac-status-pill ov-health-pill"
          :class="`ac-status-pill--${systemHealth.tone}`"
        >
          <span class="ac-dot" :class="`ac-dot--${systemHealth.tone}`" />
          <span>{{ systemHealth.label }}</span>
        </span>
      </div>

      <div class="ac-topbar__right">
        <div class="ac-seg" role="group" aria-label="统计周期">
          <button
            v-for="d in ([7, 14, 30] as const)"
            :key="d"
            type="button"
            class="ac-seg__btn"
            :class="{ 'ac-seg__btn--active': days === d }"
            @click="selectDays(d)"
          >
            {{ d }} 天
          </button>
        </div>

        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="loadAll">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading || trafficLoading }" />
        </button>
      </div>
    </header>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <div class="ac-container">
          <!-- Row 1：4 个紧凑可跳转 KPI 卡片 -->
          <div class="ac-kpis ac-kpis--4">
            <component
              :is="k.to ? 'button' : 'div'"
              v-for="k in kpiCards"
              :key="k.label"
              :type="k.to ? 'button' : undefined"
              class="ac-kpi"
              :class="{ 'ac-kpi--link': Boolean(k.to) }"
              @click="k.to && router.push(k.to)"
            >
              <span
                class="ac-kpi__icon"
                :class="{
                  'ac-kpi__icon--success': k.tone === 'success',
                  'ac-kpi__icon--warn': k.tone === 'warn',
                }"
              >
                <AppIcon :name="k.icon" :size="18" />
              </span>
              <div class="ac-kpi__body">
                <span class="ac-kpi__label">{{ k.label }}</span>
                <span class="ac-kpi__val">{{ k.value }}</span>
                <span class="ac-kpi__sub truncate">{{ k.sub }}</span>
              </div>
            </component>
          </div>

          <!-- Row 2：流量趋势图表 + 存储池与数据库 -->
          <div class="ov-grid-main">
            <!-- 左侧：分渠道每日流量趋势 SVG 柱状图 -->
            <section class="ac-panel ov-card">
              <div class="ac-panel__head">
                <div>
                  <h2 class="ac-panel__title">流量与交付趋势</h2>
                </div>
                <span class="ov-head-meta mono">
                  共 {{ formatBytes(rangeSummary.bytes) }} · {{ rangeSummary.requests }} 次
                </span>
              </div>

              <div class="ov-chart-wrap" @mouseleave="hoveredDayIdx = null">
                <div v-if="trafficLoading && trafficDaily.length === 0" class="ov-empty">
                  <span class="spinner" />
                  <span class="faint">正在加载趋势…</span>
                </div>

                <template v-else>
                  <div class="ov-chart-box">
                    <svg
                      class="ov-svg"
                      :viewBox="`0 0 ${SVG_W} ${SVG_H}`"
                      preserveAspectRatio="none"
                      role="img"
                      :aria-label="`近 ${days} 日每日流量趋势`"
                    >
                      <!-- 水平虚线网格与 Y 轴刻度 -->
                      <g v-for="t in yTicks" :key="t.y">
                        <line
                          :x1="PAD_L"
                          :x2="SVG_W - PAD_R"
                          :y1="t.y"
                          :y2="t.y"
                          class="ov-svg__grid"
                        />
                        <text :x="PAD_L - 8" :y="t.y + 4" text-anchor="end" class="ov-svg__axis">
                          {{ t.label }}
                        </text>
                      </g>

                      <!-- 每日堆叠柱与交互热区 -->
                      <g
                        v-for="col in chartCols"
                        :key="col.day"
                        class="ov-svg__col"
                        @mouseenter="hoveredDayIdx = col.idx"
                      >
                        <rect
                          :x="col.slotX"
                          :y="PAD_T"
                          :width="col.slotW"
                          :height="PLOT_H"
                          class="ov-svg__hit"
                          :class="{ 'ov-svg__hit--on': hoveredDayIdx === col.idx }"
                        />
                        <rect
                          v-for="(seg, sIdx) in col.rects"
                          :key="`${col.day}-${seg.actorType}`"
                          :x="col.barX"
                          :y="seg.y"
                          :width="col.barW"
                          :height="seg.h"
                          :rx="sIdx === col.rects.length - 1 ? 2 : 0"
                          :fill="seg.color"
                          :opacity="hoveredDayIdx === null || hoveredDayIdx === col.idx ? 0.92 : 0.45"
                        />
                        <text
                          v-if="col.showLabel"
                          :x="col.cx"
                          :y="SVG_H - 8"
                          text-anchor="middle"
                          class="ov-svg__axis"
                        >
                          {{ col.shortDay }}
                        </text>
                      </g>
                    </svg>

                    <!-- 悬停浮层明细 -->
                    <div v-if="hoveredCol" class="ov-tooltip" :style="tooltipStyle">
                      <div class="ov-tooltip__head">
                        <span class="mono">{{ hoveredCol.day }}</span>
                        <span>{{ hoveredCol.series.requests }} 次</span>
                      </div>
                      <div class="ov-tooltip__total">
                        {{ formatBytes(hoveredCol.series.totalBytes) }}
                      </div>
                      <div v-if="hoveredCol.series.segments.length > 0" class="ov-tooltip__list">
                        <div
                          v-for="seg in hoveredCol.series.segments"
                          :key="seg.actorType"
                          class="ov-tooltip__row"
                        >
                          <span class="ov-dot" :style="{ background: seg.color }" />
                          <span class="ov-tooltip__name">{{ seg.label }}</span>
                          <span class="mono">{{ formatBytes(seg.bytes) }}</span>
                        </div>
                      </div>
                      <div v-else class="ov-tooltip__none">当日暂无流量</div>
                    </div>
                  </div>

                  <!-- 渠道占比条 + 图例 -->
                  <div v-if="channelTotals.length > 0" class="ov-mix">
                    <div class="ov-mix__bar">
                      <div
                        v-for="ch in channelTotals"
                        :key="ch.actorType"
                        class="ov-mix__seg"
                        :style="{
                          width: `${Math.max(ch.pct, 2)}%`,
                          background: ch.color,
                        }"
                        :title="`${ch.label}: ${formatBytes(ch.bytes)} (${ch.pct}%)`"
                      />
                    </div>
                    <div class="ov-mix__legend">
                      <span v-for="ch in channelTotals" :key="ch.actorType" class="ov-mix__item">
                        <span class="ov-dot" :style="{ background: ch.color }" />
                        <span>{{ ch.label }}</span>
                        <span class="mono ov-mix__val">{{ formatBytes(ch.bytes) }}</span>
                      </span>
                    </div>
                  </div>
                  <p v-else class="ov-mix-empty">近 {{ days }} 日暂无交付记录</p>
                </template>
              </div>
            </section>

            <!-- 右侧：存储池与数据库 -->
            <section class="ac-panel ov-card">
              <div class="ac-panel__head">
                <h2 class="ac-panel__title">存储池与数据库</h2>
                <AppButton
                  v-if="canStorage"
                  size="sm"
                  variant="ghost"
                  @click="router.push('/admin/storages')"
                >
                  管理 →
                </AppButton>
              </div>

              <div class="ov-pools">
                <div v-if="loading && pools.length === 0 && !overview" class="ov-empty">
                  <span class="spinner" />
                  <span class="faint">正在加载…</span>
                </div>

                <div v-else-if="canStorage && pools.length === 0" class="ov-empty">
                  <p class="faint">尚未配置存储池</p>
                  <AppButton size="sm" variant="primary" @click="router.push('/admin/storages')">
                    配置存储池
                  </AppButton>
                </div>

                <div v-else-if="canStorage" class="ov-pool-list">
                  <div v-for="item in poolRows" :key="item.pool.id" class="ov-pool-item">
                    <div class="ov-pool-item__top">
                      <div class="ov-pool-item__title">
                        <strong class="truncate">{{ item.pool.name }}</strong>
                        <span v-if="item.pool.isDefault" class="ac-tag ac-tag--accent">默认</span>
                        <span class="ac-tag">{{ item.driverLabel }}</span>
                      </div>
                      <span class="ac-status-pill" :class="item.statusCls">
                        <span class="ac-dot" :class="item.dotCls" />
                        <span>{{ item.statusLabel }}</span>
                      </span>
                    </div>
                    <div class="ov-pool-item__meta">
                      <span class="mono">{{ item.pool.objectCount }} 对象</span>
                      <span class="mono">
                        {{ formatBytes(item.pool.usedBytes) }} /
                        {{ item.pool.quotaBytes !== null ? formatBytes(item.pool.quotaBytes) : '不限' }}
                      </span>
                    </div>
                    <div v-if="item.pct !== null" class="meter meter--slim">
                      <div
                        class="meter__fill"
                        :class="item.meterTone"
                        :style="{ width: `${item.pct}%` }"
                      />
                    </div>
                  </div>
                </div>

                <div v-else-if="overview" class="ov-pool-list">
                  <div
                    v-for="(stat, sid) in overview.storageUsed"
                    :key="sid"
                    class="ov-pool-item"
                  >
                    <div class="ov-pool-item__top">
                      <code class="mono">{{ sid }}</code>
                      <span class="mono ov-muted">{{ formatBytes(stat.usedBytes) }}</span>
                    </div>
                    <div class="ov-pool-item__meta">
                      <span>物理对象 {{ stat.objectCount }}</span>
                    </div>
                  </div>
                </div>

                <!-- 底部 SQLite 摘要 -->
                <div v-if="overview?.runtime" class="ov-db-strip">
                  <div class="ov-db-strip__info">
                    <AppIcon name="database" :size="14" class="ov-db-strip__icon" />
                    <span class="ov-db-strip__label">SQLite 主库</span>
                    <code class="mono">{{ formatBytes(overview.runtime.dbBytes) }}</code>
                    <span class="ov-db-strip__sep">·</span>
                    <span class="ov-db-strip__label">WAL</span>
                    <code class="mono">{{ formatBytes(overview.runtime.walBytes) }}</code>
                  </div>
                  <button
                    type="button"
                    class="ov-link-btn"
                    @click="router.push('/admin/database')"
                  >
                    维护 →
                  </button>
                </div>
              </div>
            </section>
          </div>

          <!-- Row 3：待办状态 + 最近管理动态 -->
          <div class="ov-grid-sub">
            <!-- 左侧：系统状态与待办 -->
            <section class="ac-panel ov-card">
              <div class="ac-panel__head">
                <h2 class="ac-panel__title">运行状态与待办</h2>
                <AppButton size="sm" variant="ghost" @click="router.push('/admin/settings')">
                  系统设置 →
                </AppButton>
              </div>

              <div class="ov-ops">
                <div v-if="todoItems.length === 0" class="ov-todo-ok">
                  <AppIcon name="check" :size="15" />
                  <span>当前无异常与待处理事项</span>
                </div>
                <div v-else class="ov-todo-list">
                  <button
                    v-for="item in todoItems"
                    :key="item.id"
                    type="button"
                    class="ov-todo-row"
                    @click="router.push(item.to)"
                  >
                    <span class="ac-dot" :class="`ac-dot--${item.tone}`" />
                    <div class="ov-todo-row__text">
                      <span class="ov-todo-row__title">{{ item.label }}</span>
                      <span class="ov-todo-row__hint">{{ item.hint }}</span>
                    </div>
                    <span class="ov-todo-row__cta">{{ item.cta }} →</span>
                  </button>
                </div>

                <div v-if="serviceTiles.length > 0" class="ov-svc-grid">
                  <div v-for="sv in serviceTiles" :key="sv.label" class="ov-svc-item">
                    <span class="ov-svc-item__label">{{ sv.label }}</span>
                    <span class="ov-svc-item__val">
                      <span class="ac-dot" :class="sv.on ? 'ac-dot--success' : ''" />
                      <span>{{ sv.value }}</span>
                    </span>
                  </div>
                </div>
              </div>
            </section>

            <!-- 右侧：最近管理动态 -->
            <section class="ac-panel ov-card">
              <div class="ac-panel__head">
                <h2 class="ac-panel__title">最近管理动态</h2>
                <AppButton
                  v-if="canAudit"
                  size="sm"
                  variant="ghost"
                  @click="router.push('/admin/audit')"
                >
                  全部审计 →
                </AppButton>
              </div>

              <div v-if="!canAudit" class="ov-empty">
                <span class="faint">当前账号无审计日志查看权限</span>
              </div>
              <div v-else-if="recentAudits.length === 0" class="ov-empty">
                <span class="faint">暂无管理操作记录</span>
              </div>
              <div v-else class="ov-audit-list">
                <div v-for="log in recentAudits" :key="log.id" class="ov-audit-row">
                  <span class="ac-tag" :title="log.action">{{ formatAuditAction(log.action) }}</span>
                  <div class="ov-audit-row__body">
                    <span class="ov-audit-row__actor">{{ log.actorName || `#${log.actorId}` }}</span>
                    <code v-if="log.target" class="mono truncate ov-audit-row__target">
                      {{ log.target }}
                    </code>
                  </div>
                  <span class="ov-audit-row__time" :title="log.ip">
                    {{ formatRelative(log.createdAt) }}
                  </span>
                </div>
              </div>
            </section>
          </div>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>
  </div>
</template>

<style scoped>
.ov-health-pill {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
}

@media (max-width: 560px) {
  .ov-health-pill {
    display: none;
  }
}

.ov-card {
  display: flex;
  flex-direction: column;
}

.ov-head-meta {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.ov-empty {
  flex: 1;
  min-height: 150px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-5) var(--sp-4);
  font-size: var(--fs-sm);
}

.ov-grid-main {
  display: grid;
  grid-template-columns: minmax(0, 1.65fr) minmax(0, 1fr);
  gap: var(--sp-4);
  align-items: stretch;
}

.ov-grid-sub {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.35fr);
  gap: var(--sp-4);
  align-items: stretch;
}

@media (max-width: 960px) {
  .ov-grid-main,
  .ov-grid-sub {
    grid-template-columns: 1fr;
  }
}

/* ---------------------------------------------------------------- 流量图表 */

.ov-chart-wrap {
  padding: var(--sp-3) var(--sp-4) var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  flex: 1;
}

.ov-chart-box {
  position: relative;
  width: 100%;
  height: 216px;
}

.ov-svg {
  width: 100%;
  height: 100%;
  display: block;
  overflow: visible;
}

.ov-svg__grid {
  stroke: var(--c-border-line);
  stroke-width: 1;
  stroke-dasharray: 3 3;
}

.ov-svg__axis {
  fill: var(--c-text-faint);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.ov-svg__hit {
  fill: transparent;
  transition: fill 0.1s ease;
}

.ov-svg__hit--on {
  fill: color-mix(in srgb, var(--c-accent) 7%, transparent);
}

.ov-tooltip {
  position: absolute;
  top: 6px;
  z-index: 4;
  min-width: 158px;
  padding: 8px 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  box-shadow: var(--shadow-md);
  pointer-events: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.ov-tooltip__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 11px;
  color: var(--c-text-faint);
}

.ov-tooltip__total {
  font-size: var(--fs-sm);
  font-weight: 650;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}

.ov-tooltip__list {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding-top: 4px;
  border-top: 1px solid var(--c-border-line);
}

.ov-tooltip__row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--c-text-muted);
}

.ov-tooltip__name {
  flex: 1;
}

.ov-tooltip__none {
  font-size: 11px;
  color: var(--c-text-faint);
}

.ov-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex: none;
}

.ov-mix {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: var(--sp-2);
  border-top: 1px solid var(--c-border-line);
}

.ov-mix__bar {
  display: flex;
  gap: 2px;
  height: 7px;
  border-radius: var(--r-pill);
  overflow: hidden;
  background: var(--c-surface-2);
}

.ov-mix__seg {
  height: 100%;
  min-width: 4px;
}

.ov-mix__legend {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 14px;
}

.ov-mix__item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.ov-mix__val {
  color: var(--c-text);
  font-weight: 550;
}

.ov-mix-empty {
  margin: 0;
  padding-top: var(--sp-2);
  border-top: 1px solid var(--c-border-line);
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

/* ---------------------------------------------------------------- 存储池与数据库 */

.ov-pools {
  flex: 1;
  display: flex;
  flex-direction: column;
}

.ov-pool-list {
  flex: 1;
  display: flex;
  flex-direction: column;
}

.ov-pool-item {
  padding: 12px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.ov-pool-item:last-child {
  border-bottom: 0;
}

.ov-pool-item__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.ov-pool-item__title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ov-pool-item__title strong {
  font-size: var(--fs-sm);
  font-weight: 600;
  color: var(--c-text);
}

.ov-pool-item__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  font-variant-numeric: tabular-nums;
}

.ov-muted {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.ov-db-strip {
  margin-top: auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  padding: 10px var(--sp-4);
  border-top: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
}

.ov-db-strip__info {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.ov-db-strip__icon {
  color: var(--c-text-faint);
  flex: none;
}

.ov-db-strip__label {
  color: var(--c-text-faint);
}

.ov-db-strip__sep {
  color: var(--c-text-faint);
}

.ov-link-btn {
  border: 0;
  background: transparent;
  padding: 2px 6px;
  border-radius: var(--r-sm);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
  white-space: nowrap;
  cursor: pointer;
}

.ov-link-btn:hover {
  background: var(--c-accent-weak);
}

/* ---------------------------------------------------------------- 运行状态与待办 + 动态 */

.ov-ops {
  padding: var(--sp-3) var(--sp-4) var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  flex: 1;
}

.ov-todo-ok {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--r-sm);
  border: 1px solid color-mix(in srgb, var(--c-success) 26%, transparent);
  background: var(--c-success-weak);
  color: var(--c-success);
  font-size: var(--fs-xs);
  font-weight: 550;
}

.ov-todo-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ov-todo-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  text-align: left;
  cursor: pointer;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.ov-todo-row:hover {
  border-color: var(--c-border-strong);
  background: var(--c-hover);
}

.ov-todo-row__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.ov-todo-row__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
}

.ov-todo-row__hint {
  font-size: 11px;
  color: var(--c-text-faint);
}

.ov-todo-row__cta {
  font-size: 11px;
  font-weight: 550;
  color: var(--c-accent);
  white-space: nowrap;
}

.ov-svc-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 560px) {
  .ov-svc-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.ov-svc-item {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 8px 10px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
}

.ov-svc-item__label {
  font-size: 11px;
  color: var(--c-text-faint);
}

.ov-svc-item__val {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--fs-xs);
  font-weight: 550;
  color: var(--c-text);
}

.ov-audit-list {
  display: flex;
  flex-direction: column;
}

.ov-audit-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 11px var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
}

.ov-audit-row:last-child {
  border-bottom: 0;
}

.ov-audit-row__body {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
}

.ov-audit-row__actor {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
  white-space: nowrap;
}

.ov-audit-row__target {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.ov-audit-row__time {
  flex: none;
  font-size: 11px;
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
</style>
