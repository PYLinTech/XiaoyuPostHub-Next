<template>
  <AppShell page-title="API 密钥与集成">
    <div class="stack">
      <div class="card card--pad">
        <div class="row--between" style="margin-bottom: var(--sp-3)">
          <div>
            <h3 style="margin: 0; font-size: var(--fs-md)">我的 API Keys</h3>
            <p class="muted" style="margin: 2px 0 0; font-size: var(--fs-xs)">支持按作用域与根目录工作区隔离（适用于备份脚本、CLI 与外部应用）</p>
          </div>
          <button class="btn btn--primary btn--sm" type="button" @click="createOpen = true">新建 API Key</button>
        </div>

        <table v-if="keys.length > 0" class="file-table">
          <thead>
            <tr>
              <th>名称</th>
              <th>前缀</th>
              <th>工作区</th>
              <th>作用域</th>
              <th>最近使用</th>
              <th style="text-align: right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="k in keys" :key="k.id" class="file-row">
              <td><strong>{{ k.name }}</strong></td>
              <td class="mono muted">{{ k.keyPrefix }}...</td>
              <td class="mono muted">{{ k.workspace }}</td>
              <td><span class="badge">{{ k.scopes || '全部' }}</span></td>
              <td class="muted" style="font-size: var(--fs-xs)">{{ formatTime(k.lastUsedAt) }}</td>
              <td style="text-align: right">
                <button class="btn btn--sm btn--danger" type="button" @click="revoke(k.id)">吊销</button>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-else class="muted" style="padding: 24px; text-align: center">暂无 API Key</div>
      </div>

      <div class="card card--pad">
        <h3 style="margin: 0 0 8px; font-size: var(--fs-md)">快速接入示例</h3>
        <pre class="mono" style="margin: 0; padding: 12px; background: var(--c-surface-sunken); border-radius: var(--r-md); overflow-x: auto; font-size: var(--fs-xs)">curl -H "Authorization: Bearer xphk_..." "{{ origin }}/api/fs/list?path=/"
curl -X POST -H "Authorization: Bearer xphk_..." "{{ origin }}/api/fs/upload?parentPath=/&fileName=demo.txt" --data-binary @demo.txt</pre>
      </div>
    </div>

    <Modal :open="createOpen" title="新建 API Key" @close="createOpen = false">
      <form class="stack" @submit.prevent="submitCreate">
        <div class="field">
          <label class="field__label">密钥名称</label>
          <input v-model="form.name" class="input" required placeholder="例如 backup-cli" />
        </div>
        <div class="field">
          <label class="field__label">限定目录工作区</label>
          <input v-model="form.workspace" class="input mono" required placeholder="/ 或 /backups" />
        </div>
        <div class="field">
          <label class="field__label">作用域（不勾选表示不限制用户组内权限）</label>
          <div class="row--wrap">
            <label v-for="sc in allScopes" :key="sc" class="check">
              <input v-model="form.scopes" type="checkbox" :value="sc" />
              <span class="mono" style="font-size: var(--fs-xs)">{{ sc }}</span>
            </label>
          </div>
        </div>
        <div class="row" style="justify-content: flex-end">
          <button class="btn" type="button" @click="createOpen = false">取消</button>
          <button class="btn btn--primary" type="submit">生成</button>
        </div>
      </form>
    </Modal>

    <Modal :open="!!createdSecret" title="请妥善保存密钥" @close="createdSecret = ''">
      <div class="stack">
        <p class="muted" style="margin: 0; font-size: var(--fs-sm)">完整密钥仅显示这一次，关闭窗口后将无法再次查看：</p>
        <div class="row">
          <input :value="createdSecret" class="input mono" readonly />
          <button class="btn btn--primary" type="button" @click="copyText(createdSecret).then(() => toast.success('已复制'))">复制</button>
        </div>
      </div>
    </Modal>
  </AppShell>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { APIKeyRecord } from '../api/types'
import AppShell from '../components/AppShell.vue'
import Modal from '../components/Modal.vue'
import { toast } from '../stores/toast'
import { copyText, formatTime } from '../utils/format'

const allScopes = ['fs:read', 'fs:write', 'delivery:plan', 'share:write', 'direct_link:write', 'mail:read', 'mail:write']
const keys = ref<APIKeyRecord[]>([])
const createOpen = ref(false)
const createdSecret = ref('')
const origin = location.origin
const form = reactive({ name: '', workspace: '/', scopes: [] as string[] })

async function load() {
  keys.value = (await api.get<APIKeyRecord[]>('/api/apikeys')) || []
}

async function submitCreate() {
  try {
    const res = await api.post<{ key: string; record: APIKeyRecord }>('/api/apikeys', form)
    createOpen.value = false
    createdSecret.value = res.key
    form.name = ''
    form.scopes = []
    await load()
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '创建失败')
  }
}

async function revoke(id: string) {
  if (!window.confirm('确认吊销该 API Key？')) return
  await api.del(`/api/apikeys/${id}`)
  await load()
}

onMounted(load)
</script>
