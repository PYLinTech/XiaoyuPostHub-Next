<template>
  <AdminLayout>
    <div class="space-y-5">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-bold text-gray-900 dark:text-white">多存储池管理（Local / COS）</h2>
          <p class="text-xs text-gray-500 dark:text-gray-400">
            支持多存储池额度上限、优先级溢出调度、独立分片/并发、以及直连或中转交付策略热更新。
          </p>
        </div>
        <FwbButton color="blue" @click="openCreate">
          <i class="ri-add-line mr-1"></i> 新建存储池
        </FwbButton>
      </div>

      <!-- 顶部汇总条 -->
      <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div class="rounded-xl border border-gray-200 bg-white p-4 dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs text-gray-500">存储池总数</div>
          <div class="mt-1 text-xl font-bold text-gray-900 dark:text-white">{{ pools.length }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-4 dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs text-gray-500">活跃可写池</div>
          <div class="mt-1 text-xl font-bold text-emerald-600 dark:text-emerald-400">{{ activeCount }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-4 dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs text-gray-500">总物理对象数</div>
          <div class="mt-1 text-xl font-bold text-gray-900 dark:text-white">{{ totalObjects }}</div>
        </div>
        <div class="rounded-xl border border-gray-200 bg-white p-4 dark:border-gray-800 dark:bg-gray-900">
          <div class="text-xs text-gray-500">总密文占用</div>
          <div class="mt-1 text-xl font-bold text-gray-900 dark:text-white">{{ formatBytes(totalUsed) }}</div>
        </div>
      </div>

      <div
        v-if="pools.length === 0"
        class="rounded-xl border border-dashed border-gray-300 bg-white p-12 text-center dark:border-gray-700 dark:bg-gray-900"
      >
        <p class="mb-4 text-sm text-gray-500 dark:text-gray-400">当前尚未配置任何存储池。系统至少需要一个处于「启用」状态的存储池。</p>
        <FwbButton color="blue" @click="openCreate">创建第一个存储池</FwbButton>
      </div>

      <div v-else class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <div
          v-for="p in pools"
          :key="p.id"
          class="flex flex-col justify-between gap-4 rounded-xl border border-gray-200 bg-white p-5 shadow-xs dark:border-gray-800 dark:bg-gray-900"
        >
          <div class="space-y-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2">
                <strong class="text-base text-gray-900 dark:text-white">{{ p.name }}</strong>
                <FwbBadge type="indigo" size="xs">{{ p.driver.toUpperCase() }}</FwbBadge>
                <FwbBadge v-if="p.isDefault" type="green" size="xs">默认写入池</FwbBadge>
                <FwbBadge :type="p.status === 'active' ? 'green' : p.status === 'readonly' ? 'yellow' : 'red'" size="xs">
                  {{ p.status === 'active' ? '启用' : p.status === 'readonly' ? '只读' : '停用' }}
                </FwbBadge>
              </div>
              <span class="font-mono text-xs text-gray-400">优先级 {{ p.priority }}</span>
            </div>

            <div class="space-y-1">
              <div class="flex justify-between text-xs text-gray-500 dark:text-gray-400">
                <span>已用容量（{{ p.objectCount }} 对象）</span>
                <span class="font-medium text-gray-800 dark:text-gray-200">
                  {{ formatBytes(p.usedBytes) }} / {{ p.quotaBytes > 0 ? formatBytes(p.quotaBytes) : '不限' }}
                </span>
              </div>
              <FwbProgress size="sm" :progress="pct(p)" :color="pct(p) > 90 ? 'red' : 'blue'" />
            </div>

            <div class="grid grid-cols-3 gap-2 rounded-lg bg-gray-50 p-2.5 text-xs text-gray-600 dark:bg-gray-800/70 dark:text-gray-300">
              <div>分片：<strong>{{ formatBytes(p.uploadChunkBytes) }}</strong></div>
              <div>并发：<strong>↑{{ p.uploadConcurrency }} / ↓{{ p.downloadConcurrency }}</strong></div>
              <div class="truncate" :title="p.deliveryPolicy">策略：<strong>{{ policyLabel(p.deliveryPolicy) }}</strong></div>
            </div>

            <div class="truncate font-mono text-[11px] text-gray-500 dark:text-gray-400">
              <template v-if="p.driver === 'local'">路径：{{ p.local?.rootDir }}</template>
              <template v-else>桶：{{ p.cos?.bucket }} ({{ p.cos?.region }}) · 通道：{{ p.cos?.serverFetchMode }}</template>
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-end gap-2 border-t border-gray-100 pt-3 dark:border-gray-800">
            <FwbButton size="xs" color="alternative" @click="probeExisting(p.id)">连通性探针</FwbButton>
            <FwbButton v-if="!p.isDefault && p.status === 'active'" size="xs" color="alternative" @click="setDefault(p.id)">设为默认</FwbButton>
            <FwbButton size="xs" color="blue" outline @click="openEdit(p)">编辑配置</FwbButton>
            <FwbButton
              size="xs"
              color="red"
              :disabled="p.objectCount > 0"
              :title="p.objectCount > 0 ? '池内仍有对象，禁止删除' : ''"
              @click="removePool(p)"
            >
              删除
            </FwbButton>
          </div>
        </div>
      </div>
    </div>

    <!-- 新建/编辑存储池弹窗（支持容量单位选择器） -->
    <FwbModal v-if="modalOpen" size="3xl" @close="modalOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">{{ editingId ? '编辑存储池' : '新建存储池' }}</div>
      </template>

      <template #body>
        <form id="storage-pool-form" class="space-y-4" @submit.prevent="submitPool">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <FwbInput v-model="form.name" label="存储池名称" placeholder="如 上海COS主桶" required />
            <FwbSelect
              v-model="form.driver"
              label="驱动类型"
              :options="driverOptions"
              :disabled="Boolean(editingId && editingObjectCount > 0)"
            />
            <FwbSelect v-model="form.status" label="状态" :options="statusOptions" />
          </div>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-900 dark:text-white">容量额度上限 (0=不限)</label>
              <div class="flex items-center gap-1.5">
                <FwbInput v-model.number="quotaAmount" type="number" min="0" step="0.1" class="flex-1" />
                <FwbSelect v-model="quotaUnit" :options="unitOptions" class="w-24" />
              </div>
            </div>
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-900 dark:text-white">单文件上限 (0=不限)</label>
              <div class="flex items-center gap-1.5">
                <FwbInput v-model.number="maxFileAmount" type="number" min="0" step="0.1" class="flex-1" />
                <FwbSelect v-model="maxFileUnit" :options="unitOptions" class="w-24" />
              </div>
            </div>
            <FwbInput v-model.number="chunkMiB" label="分片大小 (MiB，建议 8)" type="number" min="1" />
          </div>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <FwbInput v-model.number="form.uploadConcurrency" label="上传并发数" type="number" min="1" />
            <FwbInput v-model.number="form.downloadConcurrency" label="下载并发数" type="number" min="1" />
            <FwbInput v-model.number="form.priority" label="调度优先级 (越小越优先)" type="number" />
          </div>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 sm:items-end">
            <FwbSelect v-model="form.deliveryPolicy" label="交付策略" :options="policyOptions" />
            <div class="pb-1.5">
              <FwbToggle v-model="form.isDefault" label="设为站点默认主存储池" />
            </div>
          </div>

          <template v-if="form.driver === 'local' && form.local">
            <div class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-gray-700 dark:bg-gray-800/50 space-y-3">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <FwbInput
                  v-model="form.local.rootDir"
                  label="本地根目录路径"
                  placeholder="/data/objects"
                  :disabled="Boolean(editingId && editingObjectCount > 0)"
                  required
                />
                <FwbInput v-model.number="reserveMiB" label="预留磁盘余量 (MiB)" type="number" min="0" />
              </div>
              <FwbToggle v-model="form.local.atomicWrite" label="启用原子写（先写临时文件再 Rename）" />
            </div>
          </template>

          <template v-else-if="form.driver === 'cos' && form.cos">
            <div class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-gray-700 dark:bg-gray-800/50 space-y-3">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <FwbInput v-model="form.cos.secretId" label="SecretId（留空或 *** 保持原值）" :required="!editingId" />
                <FwbInput v-model="form.cos.secretKey" label="SecretKey（留空或 *** 保持原值）" type="password" :required="!editingId" />
              </div>
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <FwbInput v-model="form.cos.bucket" label="Bucket" placeholder="bucket-1250000" :disabled="Boolean(editingId && editingObjectCount > 0)" required />
                <FwbInput v-model="form.cos.region" label="Region" placeholder="ap-shanghai" :disabled="Boolean(editingId && editingObjectCount > 0)" required />
                <FwbInput v-model="form.cos.prefix" label="对象键前缀（可选）" :disabled="Boolean(editingId && editingObjectCount > 0)" />
              </div>
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <FwbInput v-model="form.cos.endpointInternal" label="服务端内网端点（免费内网优先）" placeholder="http://cos.ap-shanghai.myqcloud.com" />
                <FwbInput v-model="form.cos.endpointPublic" label="公网直发端点（浏览器直连/预签名）" placeholder="https://bucket.cos.ap-shanghai.myqcloud.com" />
              </div>
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3 sm:items-end">
                <FwbSelect v-model="form.cos.serverFetchMode" label="服务端取回通道" :options="fetchModeOptions" />
                <FwbInput v-model.number="form.cos.presignTtlSeconds" label="预签名有效期 (秒)" type="number" min="30" />
                <div class="pb-1.5">
                  <FwbToggle v-model="form.cos.directDownloadEnabled" label="允许浏览器公网直连 COS" />
                </div>
              </div>
            </div>
          </template>
        </form>
      </template>

      <template #footer>
        <div class="flex w-full flex-wrap items-center justify-between gap-2">
          <FwbButton color="alternative" type="button" @click="probeDraft">测试连通性探针</FwbButton>
          <div class="flex items-center gap-2">
            <FwbButton color="alternative" @click="modalOpen = false">取消</FwbButton>
            <FwbButton color="blue" type="submit" form="storage-pool-form">保存配置</FwbButton>
          </div>
        </div>
      </template>
    </FwbModal>
  </AdminLayout>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbInput, FwbModal, FwbProgress, FwbSelect, FwbToggle } from 'flowbite-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { DeliveryPolicy, StorageBackendConfig, StoragePoolView, StorageProbeResult } from '../../api/types'
import { confirmDialog } from '../../stores/dialog'
import { refreshSession } from '../../stores/session'
import { toast } from '../../stores/toast'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

type Unit = 'MiB' | 'GiB' | 'TiB'

const UNIT_BYTES: Record<Unit, number> = {
  MiB: 1024 * 1024,
  GiB: 1024 * 1024 * 1024,
  TiB: 1024 * 1024 * 1024 * 1024,
}

const pools = ref<StoragePoolView[]>([])
const modalOpen = ref(false)
const editingId = ref('')
const editingObjectCount = ref(0)

const quotaAmount = ref(0)
const quotaUnit = ref<Unit>('GiB')
const maxFileAmount = ref(0)
const maxFileUnit = ref<Unit>('GiB')
const chunkMiB = ref(8)
const reserveMiB = ref(512)

const driverOptions = [
  { name: '腾讯云 COS', value: 'cos' },
  { name: '本地目录 / 挂载盘', value: 'local' },
]
const statusOptions = [
  { name: '启用（读写可用）', value: 'active' },
  { name: '只读（拒绝新写入，溢出至他池）', value: 'readonly' },
  { name: '停用（禁止读写）', value: 'disabled' },
]
const policyOptions = [
  { name: 'proxy_preferred（服务器中转密文+前端解密）', value: 'proxy_preferred' },
  { name: 'direct_preferred（优先 COS 公网直链+前端解密）', value: 'direct_preferred' },
  { name: 'proxy_decrypt_only（强制服务端流式解密）', value: 'proxy_decrypt_only' },
]
const fetchModeOptions = [
  { name: 'internal（内网优先）', value: 'internal' },
  { name: 'public（公网端点）', value: 'public' },
]
const unitOptions = [
  { name: 'MiB', value: 'MiB' },
  { name: 'GiB', value: 'GiB' },
  { name: 'TiB', value: 'TiB' },
]

const form = reactive<StorageBackendConfig>({
  name: '',
  driver: 'cos',
  status: 'active',
  isDefault: false,
  priority: 100,
  quotaBytes: 0,
  maxFileBytes: 0,
  uploadChunkBytes: 8 * 1024 * 1024,
  uploadConcurrency: 4,
  downloadConcurrency: 16,
  deliveryPolicy: 'proxy_preferred',
  local: { rootDir: '/data/objects', atomicWrite: true, reserveFreeBytes: 512 * 1024 * 1024 },
  cos: {
    secretId: '',
    secretKey: '',
    bucket: '',
    region: 'ap-shanghai',
    prefix: '',
    endpointInternal: '',
    endpointPublic: '',
    serverFetchMode: 'internal',
    directDownloadEnabled: false,
    presignTtlSeconds: 600,
  },
})

const activeCount = computed(() => pools.value.filter((p) => p.status === 'active').length)
const totalObjects = computed(() => pools.value.reduce((acc, p) => acc + p.objectCount, 0))
const totalUsed = computed(() => pools.value.reduce((acc, p) => acc + p.usedBytes, 0))

function pct(p: StoragePoolView): number {
  if (p.quotaBytes <= 0) return p.usedBytes > 0 ? 12 : 0
  return Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100))
}

function policyLabel(pol: DeliveryPolicy): string {
  if (pol === 'direct_preferred') return 'COS直连优先'
  if (pol === 'proxy_decrypt_only') return '强制中转解密'
  return '中转密文优先'
}

function splitBytes(bytes: number): { amount: number; unit: Unit } {
  if (bytes <= 0) return { amount: 0, unit: 'GiB' }
  if (bytes >= UNIT_BYTES.TiB && bytes % UNIT_BYTES.TiB === 0) return { amount: bytes / UNIT_BYTES.TiB, unit: 'TiB' }
  if (bytes >= UNIT_BYTES.GiB) return { amount: Number((bytes / UNIT_BYTES.GiB).toFixed(2)), unit: 'GiB' }
  return { amount: Number((bytes / UNIT_BYTES.MiB).toFixed(2)), unit: 'MiB' }
}

async function load() {
  pools.value = (await api.get<StoragePoolView[]>('/api/admin/storages')) || []
}

function openCreate() {
  editingId.value = ''
  editingObjectCount.value = 0
  Object.assign(form, {
    name: '',
    driver: 'cos',
    status: 'active',
    isDefault: pools.value.length === 0,
    priority: 100,
    uploadConcurrency: 4,
    downloadConcurrency: 16,
    deliveryPolicy: 'proxy_preferred',
    local: { rootDir: '/data/objects', atomicWrite: true, reserveFreeBytes: 512 * 1024 * 1024 },
    cos: {
      secretId: '',
      secretKey: '',
      bucket: '',
      region: 'ap-shanghai',
      prefix: '',
      endpointInternal: '',
      endpointPublic: '',
      serverFetchMode: 'internal',
      directDownloadEnabled: false,
      presignTtlSeconds: 600,
    },
  })
  quotaAmount.value = 0
  quotaUnit.value = 'GiB'
  maxFileAmount.value = 0
  maxFileUnit.value = 'GiB'
  chunkMiB.value = 8
  reserveMiB.value = 512
  modalOpen.value = true
}

function openEdit(p: StoragePoolView) {
  editingId.value = p.id
  editingObjectCount.value = p.objectCount
  form.name = p.name
  form.driver = p.driver
  form.status = p.status
  form.isDefault = p.isDefault
  form.priority = p.priority
  form.uploadConcurrency = p.uploadConcurrency
  form.downloadConcurrency = p.downloadConcurrency
  form.deliveryPolicy = p.deliveryPolicy

  const q = splitBytes(p.quotaBytes)
  quotaAmount.value = q.amount
  quotaUnit.value = q.unit
  const mf = splitBytes(p.maxFileBytes)
  maxFileAmount.value = mf.amount
  maxFileUnit.value = mf.unit

  chunkMiB.value = Math.max(1, Math.round(p.uploadChunkBytes / (1024 * 1024)))
  if (p.local) {
    form.local = { ...p.local }
    reserveMiB.value = Math.round((p.local.reserveFreeBytes || 0) / (1024 * 1024))
  }
  if (p.cos) {
    form.cos = { ...p.cos }
  }
  modalOpen.value = true
}

function buildPayload(): StorageBackendConfig {
  const payload: StorageBackendConfig = {
    name: form.name,
    driver: form.driver,
    status: form.status,
    isDefault: form.isDefault,
    priority: form.priority,
    quotaBytes: Math.max(0, Math.round(quotaAmount.value * UNIT_BYTES[quotaUnit.value])),
    maxFileBytes: Math.max(0, Math.round(maxFileAmount.value * UNIT_BYTES[maxFileUnit.value])),
    uploadChunkBytes: Math.max(1, Math.round(chunkMiB.value)) * 1024 * 1024,
    uploadConcurrency: form.uploadConcurrency,
    downloadConcurrency: form.downloadConcurrency,
    deliveryPolicy: form.deliveryPolicy,
  }
  if (form.driver === 'local' && form.local) {
    payload.local = { ...form.local, reserveFreeBytes: Math.max(0, Math.round(reserveMiB.value)) * 1024 * 1024 }
  } else if (form.driver === 'cos' && form.cos) {
    payload.cos = { ...form.cos }
  }
  return payload
}

async function submitPool() {
  try {
    const payload = buildPayload()
    if (editingId.value) {
      await api.patch(`/api/admin/storages/${editingId.value}`, payload)
      toast.success('存储池已热更新')
    } else {
      await api.post('/api/admin/storages', { ...payload, verify: false })
      toast.success('存储池已创建')
    }
    modalOpen.value = false
    await load()
    void refreshSession()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '保存失败')
  }
}

async function probeDraft() {
  try {
    const path = editingId.value ? `/api/admin/storages/${editingId.value}/probe` : '/api/admin/storages/probe'
    const res = await api.post<StorageProbeResult>(path, buildPayload())
    toast.success(`探针通过：延迟 ${res.latencyMs}ms${res.presignOk ? ' · 预签名可用' : ''}`)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '探针失败')
  }
}

async function probeExisting(id: string) {
  try {
    const res = await api.post<StorageProbeResult>(`/api/admin/storages/${id}/probe`)
    toast.success(`探针通过：延迟 ${res.latencyMs}ms${res.presignOk ? ' · 预签名可用' : ''}`)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '探针失败')
  }
}

async function setDefault(id: string) {
  await api.post(`/api/admin/storages/${id}/default`)
  toast.success('默认存储池已切换')
  await load()
}

async function removePool(p: StoragePoolView) {
  const ok = await confirmDialog({
    title: '删除空存储池',
    message: `确定要删除存储池「${p.name}」吗？该操作不可撤销。`,
    confirmText: '确认删除',
    danger: true,
  })
  if (!ok) return
  try {
    await api.del(`/api/admin/storages/${p.id}`)
    toast.success('存储池已删除')
    await load()
    void refreshSession()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '删除失败')
  }
}

onMounted(load)
</script>
