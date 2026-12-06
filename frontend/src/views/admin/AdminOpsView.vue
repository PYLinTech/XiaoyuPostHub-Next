<template>
  <AdminLayout>
    <div class="row--wrap" style="margin-bottom: var(--sp-3)">
      <button v-for="t in tabs" :key="t.key" class="btn btn--sm" :class="{ 'btn--primary': tab === t.key }" type="button" @click="tab = t.key">
        {{ t.label }}
      </button>
    </div>

    <div v-if="tab === 'invites'" class="card card--pad stack">
      <div class="row--between">
        <strong>邀请码管理</strong>
        <button class="btn btn--sm btn--primary" type="button" @click="createInvite">生成邀请码</button>
      </div>
      <table class="file-table">
        <thead><tr><th>邀请码</th><th>默认组</th><th>已用 / 上限</th><th>备注</th><th style="text-align: right">操作</th></tr></thead>
        <tbody>
          <tr v-for="i in invites" :key="i.id" class="file-row">
            <td class="mono"><strong>{{ i.code }}</strong></td>
            <td>{{ i.groupName }}</td>
            <td>{{ i.usedCount }} / {{ i.maxUses || '∞' }}</td>
            <td class="muted">{{ i.note || '-' }}</td>
            <td style="text-align: right"><button class="btn btn--sm btn--danger" type="button" @click="delInvite(i.id)">删除</button></td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-else-if="tab === 'announcements'" class="card card--pad stack">
      <form class="stack--sm" @submit.prevent="createAnn">
        <div class="grid-3">
          <select v-model="annForm.kind" class="select">
            <option value="announcement">全站公告</option>
            <option value="ticker">顶部通知</option>
          </select>
          <input v-model="annForm.title" class="input" placeholder="标题" required />
          <label class="check"><input v-model="annForm.pinned" type="checkbox" /><span>置顶</span></label>
        </div>
        <textarea v-model="annForm.body" class="textarea" required placeholder="公告内容"></textarea>
        <button class="btn btn--primary btn--sm" type="submit" style="align-self: flex-start">发布公告</button>
      </form>
      <div v-for="a in announcements" :key="a.id" class="row--between card" style="padding: 10px 14px">
        <div>
          <strong>{{ a.title }}</strong>
          <div class="muted" style="font-size: var(--fs-xs)">{{ a.body }}</div>
        </div>
        <button class="btn btn--sm btn--danger" type="button" @click="delAnn(a.id)">删除</button>
      </div>
    </div>

    <div v-else-if="tab === 'traffic'" class="grid-2">
      <div class="card card--pad stack--sm">
        <strong>每日流量汇总（近 30 天）</strong>
        <div v-for="d in trafficDaily" :key="d.day + d.actorType" class="row--between" style="font-size: var(--fs-xs)">
          <span>{{ d.day }} · {{ d.actorType }}</span>
          <span>{{ formatBytes(d.bytes) }} ({{ d.requests }} 次)</span>
        </div>
      </div>
      <div class="card card--pad stack--sm">
        <strong>审计日志（最新 50 条）</strong>
        <div v-for="a in auditLogs" :key="a.id" class="row--between" style="font-size: var(--fs-xs)">
          <span><strong>{{ a.action }}</strong> · {{ a.actorName }} → <code class="mono">{{ a.target }}</code></span>
          <span class="muted">{{ formatTime(a.createdAt) }}</span>
        </div>
      </div>
    </div>

    <div v-else-if="tab === 'settings'" class="card card--pad stack">
      <div class="row--between">
        <strong>系统运行期参数（热更新立即生效）</strong>
        <button class="btn btn--sm btn--primary" type="button" @click="saveSettings">保存修改</button>
      </div>
      <div class="grid-2">
        <div v-for="k in editableSettingKeys" :key="k" class="field">
          <label class="field__label mono">{{ k }}</label>
          <input v-model="settingsMap[k]" class="input input--sm mono" />
        </div>
      </div>
    </div>

    <div v-else class="card card--pad stack">
      <strong>SQLite 数据库运维</strong>
      <pre v-if="dbStats" class="mono" style="margin: 0; padding: 12px; background: var(--c-surface-sunken); border-radius: var(--r-md); font-size: var(--fs-xs)">{{ JSON.stringify(dbStats, null, 2) }}</pre>
      <div class="row--wrap">
        <button class="btn btn--sm" type="button" @click="runDB('checkpoint')">WAL Checkpoint</button>
        <button class="btn btn--sm" type="button" @click="runDB('integrity')">PRAGMA integrity_check</button>
        <button class="btn btn--sm" type="button" @click="runDB('optimize')">Analyze & Optimize</button>
      </div>
    </div>
  </AdminLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { Announcement } from '../../api/types'
import { refreshSession } from '../../stores/session'
import { toast } from '../../stores/toast'
import { formatBytes, formatTime } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

const tabs = [
  { key: 'invites', label: '邀请码' },
  { key: 'announcements', label: '公告通知' },
  { key: 'traffic', label: '流量与审计' },
  { key: 'settings', label: '系统参数' },
  { key: 'db', label: '数据库运维' },
] as const

const tab = ref<(typeof tabs)[number]['key']>('invites')
const invites = ref<Array<{ id: number; code: string; groupName: string; maxUses: number; usedCount: number; note: string }>>([])
const announcements = ref<Announcement[]>([])
const trafficDaily = ref<Array<{ day: string; actorType: string; bytes: number; requests: number }>>([])
const auditLogs = ref<Array<{ id: number; actorName: string; action: string; target: string; createdAt: number }>>([])
const settingsMap = reactive<Record<string, string>>({})
const dbStats = ref<Record<string, unknown> | null>(null)
const annForm = reactive({ kind: 'announcement', audience: 'all', title: '', body: '', pinned: false })

const editableSettingKeys = computed(() => Object.keys(settingsMap).sort())

async function loadAll() {
  const [invs, anns, td, aud, st, db] = await Promise.all([
    api.get<typeof invites.value>('/api/admin/invites').catch(() => []),
    api.get<Announcement[]>('/api/admin/announcements').catch(() => []),
    api.get<typeof trafficDaily.value>('/api/admin/traffic/daily?days=30').catch(() => []),
    api.get<{ items: typeof auditLogs.value }>('/api/admin/audit?limit=50').catch(() => ({ items: [] })),
    api.get<Record<string, string>>('/api/admin/settings').catch(() => ({})),
    api.get<Record<string, unknown>>('/api/admin/database/stats').catch(() => null),
  ])
  invites.value = invs || []
  announcements.value = anns || []
  trafficDaily.value = td || []
  auditLogs.value = aud?.items || []
  Object.assign(settingsMap, st || {})
  dbStats.value = db
}

async function createInvite() {
  await api.post('/api/admin/invites', { groupName: 'normal', maxUses: 5, note: '管理员生成' })
  toast.success('邀请码已生成')
  await loadAll()
}

async function delInvite(id: number) {
  await api.del(`/api/admin/invites/${id}`)
  await loadAll()
}

async function createAnn() {
  await api.post('/api/admin/announcements', annForm)
  annForm.title = ''
  annForm.body = ''
  toast.success('公告已发布')
  await loadAll()
}

async function delAnn(id: number) {
  await api.del(`/api/admin/announcements/${id}`)
  await loadAll()
}

async function saveSettings() {
  try {
    await api.put('/api/admin/settings', settingsMap)
    await refreshSession()
    toast.success('系统参数已生效')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '保存失败')
  }
}

async function runDB(op: 'checkpoint' | 'integrity' | 'optimize') {
  const res = await api.post<Record<string, unknown>>(`/api/admin/database/${op}`, { vacuum: false })
  toast.success(op === 'integrity' ? `完整性结果：${JSON.stringify(res.results)}` : '执行完成')
  await loadAll()
}

onMounted(loadAll)
</script>
