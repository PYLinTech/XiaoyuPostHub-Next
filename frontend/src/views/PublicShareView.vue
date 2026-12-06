<template>
  <div class="min-h-screen bg-gray-50 p-4 dark:bg-gray-950 sm:p-8">
    <div class="mx-auto max-w-4xl rounded-2xl border border-gray-200 bg-white p-6 shadow-xs dark:border-gray-800 dark:bg-gray-900">
      <div class="mb-5 flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 pb-4 dark:border-gray-800">
        <div class="flex items-center gap-3">
          <img :src="logoUrl" alt="Logo" class="h-9 w-9" />
          <div>
            <h1 class="text-lg font-bold text-gray-900 dark:text-white">{{ meta?.name || '文件分享' }}</h1>
            <p v-if="meta" class="text-xs text-gray-500 dark:text-gray-400">
              分享人：{{ meta.sharerName }} · 查看 {{ meta.views }} · 下载 {{ meta.downloads }}
            </p>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <FwbButton size="sm" color="alternative" @click="toggleTheme">
            <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
          </FwbButton>
          <router-link to="/files">
            <FwbButton size="sm" color="alternative">进入我的网盘</FwbButton>
          </router-link>
        </div>
      </div>

      <FwbAlert v-if="errorMsg" type="danger">{{ errorMsg }}</FwbAlert>

      <form v-else-if="meta?.requiresAuth" class="max-w-sm space-y-4 py-4" @submit.prevent="openShare">
        <FwbInput v-model="password" type="password" label="该分享受密码保护" placeholder="输入提取密码" required />
        <FwbButton color="blue" type="submit">验证并打开分享</FwbButton>
      </form>

      <div v-else class="space-y-4">
        <div
          v-if="meta?.markdownBody"
          class="rounded-xl border border-gray-200 bg-gray-50 p-4 dark:border-gray-700 dark:bg-gray-800/60"
        >
          <MarkdownView :source="meta.markdownBody" />
        </div>

        <FwbBreadcrumb v-if="meta?.kind === 'folder'">
          <FwbBreadcrumbItem home href="#" @click.prevent="shareSubPath = shareRootPath">{{ meta.name }}</FwbBreadcrumbItem>
          <FwbBreadcrumbItem
            v-for="seg in subSegments"
            :key="seg.path"
            href="#"
            @click.prevent="shareSubPath = seg.path"
          >
            {{ seg.name }}
          </FwbBreadcrumbItem>
        </FwbBreadcrumb>

        <div class="overflow-hidden rounded-xl border border-gray-200 dark:border-gray-700">
          <table class="w-full text-left text-sm text-gray-700 dark:text-gray-300">
            <thead class="border-b border-gray-200 bg-gray-50 text-xs font-semibold text-gray-500 uppercase dark:border-gray-700 dark:bg-gray-800/60">
              <tr>
                <th class="px-4 py-2.5">名称</th>
                <th class="w-28 px-4 py-2.5">大小</th>
                <th class="w-40 px-4 py-2.5 text-right">操作</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-gray-100 dark:divide-gray-800">
              <tr v-for="n in currentEntries" :key="n.path" class="hover:bg-gray-50 dark:hover:bg-gray-800/50">
                <td class="px-4 py-2.5">
                  <div class="flex items-center gap-2.5">
                    <FileKindIcon :name="n.name" :is-folder="n.nodeType === 1" :size="18" />
                    <button
                      v-if="n.nodeType === 1"
                      type="button"
                      class="font-medium text-blue-600 hover:underline dark:text-blue-400"
                      @click="shareSubPath = n.path"
                    >
                      {{ n.name }}
                    </button>
                    <span v-else class="font-medium text-gray-900 dark:text-white">{{ n.name }}</span>
                  </div>
                </td>
                <td class="px-4 py-2.5 text-xs text-gray-500">{{ n.nodeType === 1 ? '-' : formatBytes(n.size) }}</td>
                <td class="px-4 py-2.5 text-right">
                  <div v-if="n.nodeType === 0" class="inline-flex gap-1.5">
                    <FwbButton size="xs" color="alternative" @click="doPreview(n)">预览</FwbButton>
                    <FwbButton size="xs" color="blue" @click="doDownload(n)">下载</FwbButton>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <PreviewModal
      :open="preview.open"
      :plan="preview.plan"
      allow-fallback
      @close="preview.open = false"
      @fallback-proxy-decrypt="preview.node && doPreview(preview.node, true)"
      @download="preview.node && doDownload(preview.node)"
    />
  </div>
</template>

<script setup lang="ts">
import { FwbAlert, FwbBreadcrumb, FwbBreadcrumbItem, FwbButton, FwbInput } from 'flowbite-vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import type { DeliveryPlan, SharePublicMeta, UserNode } from '../api/types'
import logoUrl from '../assets/logo.svg'
import FileKindIcon from '../components/FileKindIcon.vue'
import MarkdownView from '../components/MarkdownView.vue'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan } from '../delivery/transfer'
import { session, toggleTheme } from '../stores/session'
import { toast } from '../stores/toast'
import { formatBytes } from '../utils/format'

const route = useRoute()
const meta = ref<SharePublicMeta | null>(null)
const nodes = ref<UserNode[]>([])
const password = ref('')
const errorMsg = ref('')
const shareRootPath = ref('/')
const shareSubPath = ref('/')

const preview = reactive<{ open: boolean; node: UserNode | null; plan: DeliveryPlan | null }>({
  open: false,
  node: null,
  plan: null,
})

const subSegments = computed(() => {
  if (shareSubPath.value === shareRootPath.value) return []
  const rel = shareSubPath.value.slice(shareRootPath.value.length).replace(/^\/+/, '')
  if (!rel) return []
  const parts = rel.split('/')
  return parts.map((name, i) => ({
    name,
    path: `${shareRootPath.value}/${parts.slice(0, i + 1).join('/')}`,
  }))
})

const currentEntries = computed(() => {
  if (meta.value?.kind === 'file') return nodes.value.filter((n) => n.nodeType === 0)
  return nodes.value
    .filter((n) => n.parentPath === shareSubPath.value)
    .sort((a, b) => b.nodeType - a.nodeType || a.name.localeCompare(b.name, 'zh-CN'))
})

async function openShare() {
  errorMsg.value = ''
  try {
    const res = route.params.code
      ? await api.post<{ meta: SharePublicMeta; nodes: UserNode[] }>(`/api/p/${route.params.code}/resolve`, {})
      : await api.post<{ meta: SharePublicMeta; nodes: UserNode[] }>(`/api/s/${route.params.id}/open`, { password: password.value })
    meta.value = res.meta
    nodes.value = res.nodes || []
    if (res.meta.kind === 'folder' && nodes.value.length > 0) {
      const root = nodes.value.reduce((shortest, cur) => (cur.path.length < shortest.path.length ? cur : shortest), nodes.value[0])
      shareRootPath.value = root.path
      shareSubPath.value = root.path
    }
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : '无法打开分享'
  }
}

async function doPreview(n: UserNode, forceProxyDecrypt = false) {
  if (!meta.value) return
  try {
    const clientJwk = forceProxyDecrypt ? undefined : await getClientJWK()
    const plan = await api.post<DeliveryPlan>(`/api/s/${meta.value.id}/delivery`, {
      password: password.value,
      targetPath: n.path,
      purpose: 'preview',
      preferMode: forceProxyDecrypt ? 'proxy_decrypt' : undefined,
      clientJwk,
    })
    preview.node = n
    preview.plan = plan
    preview.open = true
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '预览失败')
  }
}

async function doDownload(n: UserNode) {
  if (!meta.value) return
  try {
    const clientJwk = await getClientJWK()
    const plan = await api.post<DeliveryPlan>(`/api/s/${meta.value.id}/delivery`, {
      password: password.value,
      targetPath: n.path,
      purpose: 'download',
      clientJwk,
    })
    await downloadByPlan(plan)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '下载失败')
  }
}

onMounted(openShare)
</script>
