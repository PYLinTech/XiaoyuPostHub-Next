<template>
  <AdminLayout>
    <FwbTabs v-model="tab" variant="underline">
      <FwbTab name="invites" title="邀请码">
        <div class="mt-3 space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="text-base font-semibold text-gray-900 dark:text-white">注册邀请码</h3>
            <FwbButton size="sm" color="blue" @click="createInviteOpen = true">生成邀请码</FwbButton>
          </div>
          <div class="overflow-x-auto">
            <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
              <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-800 dark:bg-gray-800/60">
                <tr>
                  <th class="px-3 py-2.5">邀请码</th>
                  <th class="px-3 py-2.5">默认用户组</th>
                  <th class="px-3 py-2.5">已用 / 上限</th>
                  <th class="px-3 py-2.5">备注</th>
                  <th class="px-3 py-2.5 text-right">操作</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
                <tr v-for="i in invites" :key="i.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
                  <td class="px-3 py-2.5 font-mono font-semibold text-gray-900 dark:text-white">{{ i.code }}</td>
                  <td class="px-3 py-2.5">{{ i.groupName }}</td>
                  <td class="px-3 py-2.5 text-xs">{{ i.usedCount }} / {{ i.maxUses || '∞' }}</td>
                  <td class="px-3 py-2.5 text-xs text-gray-500">{{ i.note || '-' }}</td>
                  <td class="px-3 py-2.5 text-right">
                    <FwbButton size="xs" color="red" @click="delInvite(i.id)">删除</FwbButton>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </FwbTab>

      <FwbTab name="announcements" title="公告与通知">
        <div class="mt-3 space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <form class="space-y-3 rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-gray-700 dark:bg-gray-800/50" @submit.prevent="createAnn">
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-3 sm:items-end">
              <FwbSelect v-model="annForm.kind" label="公告类型" :options="annKindOptions" />
              <FwbInput v-model="annForm.title" label="标题" placeholder="输入标题" required />
              <div class="pb-1.5"><FwbCheckbox v-model="annForm.pinned" label="置顶显示" /></div>
            </div>
            <FwbTextarea v-model="annForm.body" label="内容（支持 Markdown）" :rows="3" required />
            <FwbButton size="sm" color="blue" type="submit">发布公告</FwbButton>
          </form>

          <div class="space-y-2.5">
            <div
              v-for="a in announcements"
              :key="a.id"
              class="flex items-start justify-between gap-3 rounded-lg border border-gray-200 p-3.5 dark:border-gray-700"
            >
              <div>
                <div class="flex items-center gap-2">
                  <strong class="text-sm text-gray-900 dark:text-white">{{ a.title }}</strong>
                  <FwbBadge type="default" size="xs">{{ a.kind }}</FwbBadge>
                </div>
                <p class="mt-1 text-xs text-gray-600 dark:text-gray-400">{{ a.body }}</p>
              </div>
              <FwbButton size="xs" color="red" @click="delAnn(a.id)">删除</FwbButton>
            </div>
          </div>
        </div>
      </FwbTab>

      <FwbTab name="traffic" title="流量与审计">
        <div class="mt-3 grid grid-cols-1 gap-4 lg:grid-cols-2">
          <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
            <h3 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">每日流量汇总（近 30 天）</h3>
            <div class="space-y-2 text-xs">
              <div v-for="d in trafficDaily" :key="d.day + d.actorType" class="flex justify-between border-b border-gray-100 pb-1.5 dark:border-gray-800">
                <span>{{ d.day }} · <FwbBadge size="xs" type="default">{{ d.actorType }}</FwbBadge></span>
                <span class="font-medium">{{ formatBytes(d.bytes) }} ({{ d.requests }} 次)</span>
              </div>
            </div>
          </div>

          <div class="rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
            <h3 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">审计日志（最新 50 条）</h3>
            <div class="thin-scroll max-h-96 space-y-2 overflow-y-auto text-xs">
              <div v-for="a in auditLogs" :key="a.id" class="flex justify-between gap-2 border-b border-gray-100 pb-1.5 dark:border-gray-800">
                <span class="truncate">
                  <strong>{{ a.action }}</strong> · {{ a.actorName }} → <code class="font-mono">{{ a.target }}</code>
                </span>
                <span class="shrink-0 text-gray-400">{{ formatTime(a.createdAt) }}</span>
              </div>
            </div>
          </div>
        </div>
      </FwbTab>

      <FwbTab name="settings" title="系统参数">
        <div class="mt-3 space-y-5 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 class="text-base font-semibold text-gray-900 dark:text-white">运行期系统设置（热更新立即生效）</h3>
              <p class="text-xs text-gray-500">改动会实时同步到限流器、CORS、SMTP 收信服务及分享交付策略。</p>
            </div>
            <FwbButton color="blue" @click="saveSettings">保存修改</FwbButton>
          </div>

          <div v-for="grp in settingGroups" :key="grp.title" class="space-y-3 border-t border-gray-100 pt-4 dark:border-gray-800">
            <h4 class="text-sm font-semibold text-gray-800 dark:text-gray-200">{{ grp.title }}</h4>
            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div v-for="item in grp.items" :key="item.key">
                <div v-if="item.type === 'bool'" class="flex items-center justify-between rounded-lg border border-gray-200 p-3 dark:border-gray-700">
                  <div>
                    <div class="text-sm font-medium text-gray-900 dark:text-white">{{ item.label }}</div>
                    <div class="text-[11px] text-gray-500">{{ item.desc }}</div>
                  </div>
                  <FwbToggle
                    :model-value="settingsMap[item.key] === 'true'"
                    @update:model-value="settingsMap[item.key] = $event ? 'true' : 'false'"
                  />
                </div>
                <FwbSelect
                  v-else-if="item.options"
                  v-model="settingsMap[item.key]"
                  :label="item.label"
                  :options="item.options"
                />
                <FwbInput
                  v-else
                  v-model="settingsMap[item.key]"
                  :label="item.label"
                  :placeholder="item.desc"
                />
              </div>
            </div>
          </div>
        </div>
      </FwbTab>

      <FwbTab name="db" title="数据库运维">
        <div class="mt-3 space-y-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900">
          <h3 class="text-base font-semibold text-gray-900 dark:text-white">SQLite WAL 数据库状态与维护</h3>
          <pre v-if="dbStats" class="overflow-x-auto rounded-lg bg-gray-50 p-4 font-mono text-xs text-gray-800 dark:bg-gray-950 dark:text-gray-200">{{ JSON.stringify(dbStats, null, 2) }}</pre>
          <div class="flex flex-wrap gap-2">
            <FwbButton size="sm" color="alternative" @click="runDB('checkpoint')">WAL Checkpoint</FwbButton>
            <FwbButton size="sm" color="alternative" @click="runDB('integrity')">PRAGMA integrity_check</FwbButton>
            <FwbButton size="sm" color="blue" @click="runDB('optimize')">Analyze & Optimize</FwbButton>
          </div>
        </div>
      </FwbTab>
    </FwbTabs>

    <FwbModal v-if="createInviteOpen" size="md" @close="createInviteOpen = false">
      <template #header><div class="text-base font-semibold">生成邀请码</div></template>
      <template #body>
        <form id="create-inv-form" class="space-y-3" @submit.prevent="submitInvite">
          <FwbSelect v-model="invForm.groupName" label="注册后默认用户组" :options="groupOptions" />
          <FwbInput v-model.number="invForm.maxUses" label="最大可用次数 (0=不限)" type="number" min="0" />
          <FwbInput v-model="invForm.note" label="备注说明" placeholder="可选备注" />
        </form>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <FwbButton color="alternative" @click="createInviteOpen = false">取消</FwbButton>
          <FwbButton color="blue" type="submit" form="create-inv-form">生成</FwbButton>
        </div>
      </template>
    </FwbModal>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbCheckbox, FwbInput, FwbModal, FwbSelect, FwbTab, FwbTabs, FwbTextarea, FwbToggle } from 'flowbite-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { Announcement, GroupWithQuotas } from '../../api/types'
import { confirmDialog } from '../../stores/dialog'
import { refreshSession } from '../../stores/session'
import { toast } from '../../stores/toast'
import { formatBytes, formatTime } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

interface SettingDef {
  key: string
  label: string
  desc: string
  type?: 'bool'
  options?: Array<{ name: string; value: string }>
}

const settingGroups: Array<{ title: string; items: SettingDef[] }> = [
  {
    title: '站点与功能开关',
    items: [
      { key: 'site.name', label: '站点名称', desc: '展示在顶栏与分享页标题' },
      {
        key: 'site.system_mode',
        label: '功能模式',
        desc: '',
        options: [
          { name: 'both（网盘 + 域名收信）', value: 'both' },
          { name: 'files_only（仅加密网盘）', value: 'files_only' },
        ],
      },
      { key: 'site.guest_download', label: '允许访客下载公开分享', desc: '关闭后公开分享页仅可查看目录', type: 'bool' },
      { key: 'site.guest_preview', label: '允许访客在线预览分享', desc: '控制公开分享音视频/图片预览权限', type: 'bool' },
      { key: 'site.direct_link_enabled', label: '全站启用直链 (/d/)', desc: '关闭后所有外链直链暂停响应', type: 'bool' },
      { key: 'site.api_enabled', label: '全站启用 API Key 访问', desc: '关闭后拒绝 xphk_ / xph_ 接口调用', type: 'bool' },
    ],
  },
  {
    title: '注册与安全策略',
    items: [
      {
        key: 'auth.register_mode',
        label: '新用户注册策略',
        desc: '',
        options: [
          { name: 'invite（凭邀请码注册）', value: 'invite' },
          { name: 'open（开放自由注册）', value: 'open' },
          { name: 'closed（关闭注册）', value: 'closed' },
        ],
      },
      { key: 'auth.session_ttl', label: '会话有效期（Go 时长如 720h）', desc: '例: 720h' },
      { key: 'auth.max_fail_delay', label: '防爆破最大退避时间', desc: '例: 30s' },
      { key: 'auth.trusted_proxies', label: '可信反向代理网段 (CIDR 逗号分隔)', desc: '用于解析 X-Real-IP' },
    ],
  },
  {
    title: '上传、交付与邮箱',
    items: [
      {
        key: 'delivery.default_policy',
        label: '默认交付模式',
        desc: '',
        options: [
          { name: 'proxy_preferred（中转密文+前端解密）', value: 'proxy_preferred' },
          { name: 'direct_preferred（COS 直连+前端解密）', value: 'direct_preferred' },
          { name: 'proxy_decrypt_only（服务端流式解密）', value: 'proxy_decrypt_only' },
        ],
      },
      { key: 'upload.max_file_bytes', label: '全局单文件体积上限 (字节)', desc: '例如 10737418240' },
      { key: 'archive.retention_days', label: '回收站归档保留天数', desc: '到期后自动清理物理对象' },
      { key: 'mail.receive_enabled', label: '启用入站 SMTP 收信服务 (:25)', desc: '关闭后停止接收外部来信', type: 'bool' },
      { key: 'mail.max_message_bytes', label: '单封邮件大小上限 (字节)', desc: '默认 25 MiB' },
      { key: 'mail.archive_purge_days', label: '已归档邮件保留天数', desc: '释放邮箱配额周期' },
    ],
  },
  {
    title: 'CORS 跨域访问',
    items: [
      { key: 'cors.main_enabled', label: '启用主站 API CORS 跨域', desc: '一般与前端同源时保持关闭', type: 'bool' },
      { key: 'cors.main_origins', label: '主站允许 Origin 列表', desc: '逗号分隔' },
      { key: 'cors.sdk_enabled', label: '启用 SDK / API Key 跨域', desc: '允许第三方前端通过 API Key 调用', type: 'bool' },
      { key: 'cors.sdk_origins', label: 'SDK 允许 Origin 列表', desc: '逗号分隔或 *' },
    ],
  },
]

const tab = ref('invites')
const invites = ref<Array<{ id: number; code: string; groupName: string; maxUses: number; usedCount: number; note: string }>>([])
const groups = ref<GroupWithQuotas[]>([])
const announcements = ref<Announcement[]>([])
const trafficDaily = ref<Array<{ day: string; actorType: string; bytes: number; requests: number }>>([])
const auditLogs = ref<Array<{ id: number; actorName: string; action: string; target: string; createdAt: number }>>([])
const settingsMap = reactive<Record<string, string>>({})
const dbStats = ref<Record<string, unknown> | null>(null)

const createInviteOpen = ref(false)
const invForm = reactive({ groupName: 'normal', maxUses: 5, note: '管理员生成' })
const annForm = reactive({ kind: 'announcement', audience: 'all', title: '', body: '', pinned: false })

const groupOptions = computed(() => groups.value.map((g) => ({ name: g.DisplayName, value: g.Name })))
const annKindOptions = [
  { name: '全站公告', value: 'announcement' },
  { name: '顶部条幅通知 (Ticker)', value: 'ticker' },
]

async function loadAll() {
  const [invs, gs, anns, td, aud, st, db] = await Promise.all([
    api.get<typeof invites.value>('/api/admin/invites').catch(() => []),
    api.get<GroupWithQuotas[]>('/api/admin/groups').catch(() => []),
    api.get<Announcement[]>('/api/admin/announcements').catch(() => []),
    api.get<typeof trafficDaily.value>('/api/admin/traffic/daily?days=30').catch(() => []),
    api.get<{ items: typeof auditLogs.value }>('/api/admin/audit?limit=50').catch(() => ({ items: [] })),
    api.get<Record<string, string>>('/api/admin/settings').catch(() => ({})),
    api.get<Record<string, unknown>>('/api/admin/database/stats').catch(() => null),
  ])
  invites.value = invs || []
  groups.value = gs || []
  announcements.value = anns || []
  trafficDaily.value = td || []
  auditLogs.value = aud?.items || []
  Object.assign(settingsMap, st || {})
  dbStats.value = db
}

async function submitInvite() {
  await api.post('/api/admin/invites', invForm)
  createInviteOpen.value = false
  toast.success('邀请码已生成')
  await loadAll()
}

async function delInvite(id: number) {
  const ok = await confirmDialog({ title: '删除邀请码', message: '确认删除该邀请码？', danger: true })
  if (!ok) return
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
  const ok = await confirmDialog({ title: '删除公告', message: '确认删除该公告？', danger: true })
  if (!ok) return
  await api.del(`/api/admin/announcements/${id}`)
  await loadAll()
}

async function saveSettings() {
  try {
    await api.put('/api/admin/settings', settingsMap)
    await refreshSession()
    toast.success('系统参数已实时生效')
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
