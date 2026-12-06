<template>
  <AppShell page-title="API 密钥与集成">
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden bg-white dark:bg-gray-900">
      <header class="flex h-13 shrink-0 items-center justify-between gap-3 border-b border-gray-200 px-4 dark:border-gray-800">
        <div class="flex min-w-0 items-center gap-2.5">
          <h1 class="text-sm font-semibold text-gray-900 dark:text-white">API 密钥与集成</h1>
          <span class="hidden truncate text-xs text-gray-500 sm:inline">按作用域与工作区目录隔离，适用于脚本与 CLI 集成</span>
        </div>
        <div class="flex items-center gap-2">
          <FwbButton size="xs" color="alternative" @click="showGuide = !showGuide">
            {{ showGuide ? '收起示例' : '接入示例' }}
          </FwbButton>
          <FwbButton size="xs" color="blue" @click="createOpen = true">新建 API Key</FwbButton>
        </div>
      </header>

      <div class="thin-scroll flex-1 overflow-auto">
        <div v-if="keys.length === 0" class="flex h-full flex-col items-center justify-center gap-2 p-8 text-center text-sm text-gray-500">
          <i class="ri-key-2-line text-4xl text-gray-300 dark:text-gray-600"></i>
          <span>暂无 API Key，点击右上角创建</span>
        </div>

        <table v-else class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
          <thead class="sticky top-0 z-10 border-b border-gray-200 bg-gray-50/95 text-xs font-semibold text-gray-500 uppercase backdrop-blur dark:border-gray-800 dark:bg-gray-900/95 dark:text-gray-400">
            <tr>
              <th class="px-4 py-2.5">名称</th>
              <th class="px-4 py-2.5">前缀</th>
              <th class="px-4 py-2.5">工作区</th>
              <th class="px-4 py-2.5">作用域</th>
              <th class="px-4 py-2.5">最近使用</th>
              <th class="px-4 py-2.5 text-right">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
            <tr v-for="k in keys" :key="k.id" class="hover:bg-gray-50 dark:hover:bg-gray-800/40">
              <td class="px-4 py-2.5 font-medium text-gray-900 dark:text-white">{{ k.name }}</td>
              <td class="px-4 py-2.5 font-mono text-xs text-gray-500">{{ k.keyPrefix }}...</td>
              <td class="px-4 py-2.5 font-mono text-xs text-gray-500">{{ k.workspace }}</td>
              <td class="px-4 py-2.5"><FwbBadge type="default">{{ k.scopes || '全部能力' }}</FwbBadge></td>
              <td class="px-4 py-2.5 text-xs text-gray-500">{{ formatTime(k.lastUsedAt) }}</td>
              <td class="px-4 py-2.5 text-right">
                <FwbButton size="xs" color="red" @click="revoke(k)">吊销</FwbButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 底部折叠式快速接入命令行条带 -->
      <div v-if="showGuide" class="shrink-0 border-t border-gray-200 bg-gray-50/80 px-4 py-3 dark:border-gray-800 dark:bg-gray-950/60">
        <div class="mb-1.5 text-xs font-semibold text-gray-700 dark:text-gray-300">CLI / cURL 快速调用示例</div>
        <pre class="overflow-x-auto font-mono text-xs leading-relaxed text-gray-700 dark:text-gray-300">curl -H "Authorization: Bearer xphk_..." "{{ origin }}/api/fs/list?path=/"
curl -X POST -H "Authorization: Bearer xphk_..." "{{ origin }}/api/fs/upload?parentPath=/&fileName=demo.txt" --data-binary @demo.txt</pre>
      </div>
    </div>

    <FwbModal v-if="createOpen" size="md" @close="createOpen = false">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">新建 API Key</div>
      </template>
      <template #body>
        <form id="create-ak-form" class="space-y-4" @submit.prevent="submitCreate">
          <FwbInput v-model="form.name" label="密钥名称" placeholder="例如 backup-cli" required />
          <FwbInput v-model="form.workspace" label="限定目录工作区" placeholder="/ 或 /backups" required />
          <div>
            <div class="mb-2 text-xs font-semibold text-gray-600 dark:text-gray-400">作用域（留空表示随用户组）</div>
            <div class="grid grid-cols-2 gap-2">
              <FwbCheckbox v-for="sc in allScopes" :key="sc" v-model="form.scopes" :value="sc" :label="sc" />
            </div>
          </div>
        </form>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <FwbButton color="alternative" @click="createOpen = false">取消</FwbButton>
          <FwbButton color="blue" type="submit" form="create-ak-form">生成</FwbButton>
        </div>
      </template>
    </FwbModal>

    <FwbModal v-if="!!createdSecret" size="md" @close="createdSecret = ''">
      <template #header>
        <div class="text-base font-semibold text-gray-900 dark:text-white">请立即保存 API Key</div>
      </template>
      <template #body>
        <div class="space-y-3">
          <p class="text-sm text-gray-600 dark:text-gray-300">完整密钥仅显示这一次，关闭窗口后将无法再次查看：</p>
          <div class="flex items-center gap-2">
            <FwbInput :model-value="createdSecret" readonly class="flex-1" input-class="font-mono text-xs" />
            <FwbButton color="blue" @click="copyCreated">复制</FwbButton>
          </div>
        </div>
      </template>
    </FwbModal>
  </AppShell>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbCheckbox, FwbInput, FwbModal } from 'flowbite-vue'
import { onMounted, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { APIKeyRecord } from '../api/types'
import AppShell from '../components/AppShell.vue'
import { confirmDialog } from '../stores/dialog'
import { toast } from '../stores/toast'
import { copyText, formatTime } from '../utils/format'

const allScopes = ['fs:read', 'fs:write', 'delivery:plan', 'share:write', 'direct_link:write', 'mail:read', 'mail:write']
const keys = ref<APIKeyRecord[]>([])
const createOpen = ref(false)
const showGuide = ref(true)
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

async function copyCreated() {
  await copyText(createdSecret.value)
  toast.success('已复制密钥')
}

async function revoke(k: APIKeyRecord) {
  const ok = await confirmDialog({
    title: '吊销 API Key',
    message: `确定吊销密钥「${k.name}」吗？使用该密钥的自动化脚本将立即失效。`,
    confirmText: '确认吊销',
    danger: true,
  })
  if (!ok) return
  await api.del(`/api/apikeys/${k.id}`)
  await load()
}

onMounted(load)
</script>
