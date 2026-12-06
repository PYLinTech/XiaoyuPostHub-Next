<template>
  <AdminLayout>
    <div class="row--between" style="margin-bottom: var(--sp-4)">
      <div>
        <h3 style="margin: 0; font-size: var(--fs-lg)">多存储池管理（Local / COS）</h3>
        <p class="muted" style="margin: 2px 0 0; font-size: var(--fs-xs)">
          支持多存储池配额上限、优先级溢出、独立分片与并发、以及直连/中转交付策略热更新。
        </p>
      </div>
      <button class="btn btn--primary" type="button" @click="openCreate">
        <i class="ri-add-line"></i> 新建存储池
      </button>
    </div>

    <div v-if="pools.length === 0" class="card card--pad" style="text-align: center; padding: 48px">
      <p class="muted">当前尚未配置任何存储池。系统至少需要一个状态为「启用」的存储池才能接收上传或邮件。</p>
      <button class="btn btn--primary" type="button" @click="openCreate">创建第一个存储池</button>
    </div>

    <div v-else class="grid-2">
      <div v-for="p in pools" :key="p.id" class="card card--pad stack">
        <div class="row--between">
          <div class="row">
            <strong style="font-size: var(--fs-md)">{{ p.name }}</strong>
            <span class="badge badge--accent">{{ p.driver.toUpperCase() }}</span>
            <span v-if="p.isDefault" class="badge badge--success">默认写入池</span>
            <span class="badge" :class="p.status === 'active' ? 'badge--success' : p.status === 'readonly' ? 'badge--warn' : 'badge--danger'">
              {{ p.status === 'active' ? '启用' : p.status === 'readonly' ? '只读' : '停用' }}
            </span>
          </div>
          <span class="muted mono" style="font-size: 11px">优先级 {{ p.priority }}</span>
        </div>

        <div class="stack--sm">
          <div class="row--between" style="font-size: var(--fs-xs)">
            <span class="muted">容量使用（{{ p.objectCount }} 对象）</span>
            <span>{{ formatBytes(p.usedBytes) }} / {{ p.quotaBytes > 0 ? formatBytes(p.quotaBytes) : '不限' }}</span>
          </div>
          <div class="progress">
            <div class="progress__bar" :style="{ width: pct(p) + '%' }"></div>
          </div>
        </div>

        <div class="grid-3 muted" style="font-size: var(--fs-xs)">
          <div>分片：{{ formatBytes(p.uploadChunkBytes) }}</div>
          <div>上传/下载并发：{{ p.uploadConcurrency }} / {{ p.downloadConcurrency }}</div>
          <div>交付：{{ p.deliveryPolicy }}</div>
        </div>

        <div class="muted mono" style="font-size: 11px">
          <template v-if="p.driver === 'local'">目录：{{ p.local?.rootDir }}</template>
          <template v-else>桶：{{ p.cos?.bucket }} ({{ p.cos?.region }}) · 取回：{{ p.cos?.serverFetchMode }}</template>
        </div>

        <div class="row--wrap" style="justify-content: flex-end">
          <button class="btn btn--sm" type="button" @click="probeExisting(p.id)">连通性探针</button>
          <button v-if="!p.isDefault && p.status === 'active'" class="btn btn--sm" type="button" @click="setDefault(p.id)">设为默认</button>
          <button class="btn btn--sm" type="button" @click="openEdit(p)">编辑配置</button>
          <button class="btn btn--sm btn--danger" :disabled="p.objectCount > 0" :title="p.objectCount > 0 ? '池内仍有对象，禁止删除' : ''" type="button" @click="removePool(p.id)">
            删除
          </button>
        </div>
      </div>
    </div>

    <Modal :open="modalOpen" :title="editingId ? '编辑存储池' : '新建存储池'" wide @close="modalOpen = false">
      <form class="stack" @submit.prevent="submitPool">
        <div class="grid-3">
          <div class="field">
            <label class="field__label">存储池名称</label>
            <input v-model="form.name" class="input" required placeholder="例如 上海COS主桶" />
          </div>
          <div class="field">
            <label class="field__label">驱动类型</label>
            <select v-model="form.driver" class="select" :disabled="Boolean(editingId && editingObjectCount > 0)">
              <option value="cos">腾讯云 COS</option>
              <option value="local">本地目录 / 挂载盘</option>
            </select>
          </div>
          <div class="field">
            <label class="field__label">状态</label>
            <select v-model="form.status" class="select">
              <option value="active">active（读写启用）</option>
              <option value="readonly">readonly（仅读/溢出转他池）</option>
              <option value="disabled">disabled（停用）</option>
            </select>
          </div>
        </div>

        <div class="grid-3">
          <div class="field">
            <label class="field__label">容量额度上限 (MiB，0=不限)</label>
            <input v-model.number="quotaMiB" class="input" type="number" min="0" />
          </div>
          <div class="field">
            <label class="field__label">单文件上限 (MiB，0=不限)</label>
            <input v-model.number="maxFileMiB" class="input" type="number" min="0" />
          </div>
          <div class="field">
            <label class="field__label">分片大小 (MiB，建议 8)</label>
            <input v-model.number="chunkMiB" class="input" type="number" min="1" />
          </div>
        </div>

        <div class="grid-3">
          <div class="field">
            <label class="field__label">上传并发数</label>
            <input v-model.number="form.uploadConcurrency" class="input" type="number" min="1" />
          </div>
          <div class="field">
            <label class="field__label">下载并发数</label>
            <input v-model.number="form.downloadConcurrency" class="input" type="number" min="1" />
          </div>
          <div class="field">
            <label class="field__label">调度优先级（越小越优先）</label>
            <input v-model.number="form.priority" class="input" type="number" />
          </div>
        </div>

        <div class="grid-2">
          <div class="field">
            <label class="field__label">交付策略</label>
            <select v-model="form.deliveryPolicy" class="select">
              <option value="proxy_preferred">proxy_preferred（服务器中转密文+前端解密）</option>
              <option value="direct_preferred">direct_preferred（优先 COS 公网直链+前端解密）</option>
              <option value="proxy_decrypt_only">proxy_decrypt_only（强制服务端流式解密）</option>
            </select>
          </div>
          <div class="field" style="justify-content: flex-end">
            <label class="check">
              <input v-model="form.isDefault" type="checkbox" />
              <span>设为站点默认主存储池</span>
            </label>
          </div>
        </div>

        <template v-if="form.driver === 'local' && form.local">
          <div class="grid-2">
            <div class="field">
              <label class="field__label">本地根目录路径</label>
              <input v-model="form.local.rootDir" class="input mono" required placeholder="/data/objects" :disabled="Boolean(editingId && editingObjectCount > 0)" />
            </div>
            <div class="field">
              <label class="field__label">预留磁盘余量 (MiB)</label>
              <input v-model.number="reserveMiB" class="input" type="number" min="0" />
            </div>
          </div>
          <label class="check">
            <input v-model="form.local.atomicWrite" type="checkbox" />
            <span>启用原子写（写入临时文件后再 Rename）</span>
          </label>
        </template>

        <template v-else-if="form.driver === 'cos' && form.cos">
          <div class="grid-2">
            <div class="field">
              <label class="field__label">SecretId（留空或 *** 保持原值）</label>
              <input v-model="form.cos.secretId" class="input mono" :required="!editingId" />
            </div>
            <div class="field">
              <label class="field__label">SecretKey（留空或 *** 保持原值）</label>
              <input v-model="form.cos.secretKey" class="input mono" type="password" :required="!editingId" />
            </div>
          </div>
          <div class="grid-3">
            <div class="field">
              <label class="field__label">Bucket</label>
              <input v-model="form.cos.bucket" class="input mono" required :disabled="Boolean(editingId && editingObjectCount > 0)" placeholder="bucket-1250000" />
            </div>
            <div class="field">
              <label class="field__label">Region</label>
              <input v-model="form.cos.region" class="input mono" required :disabled="Boolean(editingId && editingObjectCount > 0)" placeholder="ap-shanghai" />
            </div>
            <div class="field">
              <label class="field__label">对象键前缀（可选）</label>
              <input v-model="form.cos.prefix" class="input mono" :disabled="Boolean(editingId && editingObjectCount > 0)" />
            </div>
          </div>
          <div class="grid-2">
            <div class="field">
              <label class="field__label">服务端内网端点（推荐免费内网）</label>
              <input v-model="form.cos.endpointInternal" class="input mono" placeholder="http://cos.ap-shanghai.myqcloud.com" />
            </div>
            <div class="field">
              <label class="field__label">公网直发端点（供浏览器预签名直连）</label>
              <input v-model="form.cos.endpointPublic" class="input mono" placeholder="https://bucket.cos.ap-shanghai.myqcloud.com" />
            </div>
          </div>
          <div class="grid-3">
            <div class="field">
              <label class="field__label">服务端取回通道</label>
              <select v-model="form.cos.serverFetchMode" class="select">
                <option value="internal">internal（内网优先）</option>
                <option value="public">public（公网端点）</option>
              </select>
            </div>
            <div class="field">
              <label class="field__label">预签名有效期 (秒)</label>
              <input v-model.number="form.cos.presignTtlSeconds" class="input" type="number" min="30" />
            </div>
            <div class="field" style="justify-content: flex-end">
              <label class="check">
                <input v-model="form.cos.directDownloadEnabled" type="checkbox" />
                <span>允许浏览器公网直连 COS</span>
              </label>
            </div>
          </div>
        </template>

        <div class="row--between" style="margin-top: var(--sp-2)">
          <button class="btn" type="button" @click="probeDraft">测试连通性</button>
          <div class="row">
            <button class="btn" type="button" @click="modalOpen = false">取消</button>
            <button class="btn btn--primary" type="submit">保存配置</button>
          </div>
        </div>
      </form>
    </Modal>
  </AdminLayout>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '../../api/client'
import type { StorageBackendConfig, StoragePoolView, StorageProbeResult } from '../../api/types'
import Modal from '../../components/Modal.vue'
import { refreshSession } from '../../stores/session'
import { toast } from '../../stores/toast'
import { formatBytes } from '../../utils/format'
import AdminLayout from './AdminLayout.vue'

const pools = ref<StoragePoolView[]>([])
const modalOpen = ref(false)
const editingId = ref('')
const editingObjectCount = ref(0)

const quotaMiB = ref(0)
const maxFileMiB = ref(0)
const chunkMiB = ref(8)
const reserveMiB = ref(512)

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

function pct(p: StoragePoolView): number {
  if (p.quotaBytes <= 0) return p.usedBytes > 0 ? 12 : 0
  return Math.min(100, Math.round((p.usedBytes / p.quotaBytes) * 100))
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
  quotaMiB.value = 0
  maxFileMiB.value = 0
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
  quotaMiB.value = Math.round(p.quotaBytes / (1024 * 1024))
  maxFileMiB.value = Math.round(p.maxFileBytes / (1024 * 1024))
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
    quotaBytes: Math.max(0, Math.round(quotaMiB.value)) * 1024 * 1024,
    maxFileBytes: Math.max(0, Math.round(maxFileMiB.value)) * 1024 * 1024,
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

async function removePool(id: string) {
  if (!window.confirm('确认删除该空存储池？')) return
  try {
    await api.del(`/api/admin/storages/${id}`)
    toast.success('存储池已删除')
    await load()
    void refreshSession()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '删除失败')
  }
}

onMounted(load)
</script>
