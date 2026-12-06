<template>
  <div style="min-height: 100vh; padding: var(--sp-6) var(--sp-4)">
    <div class="card card--pad" style="max-width: 820px; margin: 0 auto">
      <div class="row--between" style="margin-bottom: var(--sp-4)">
        <div>
          <h2 style="margin: 0">{{ meta?.name || '文件分享' }}</h2>
          <p v-if="meta" class="muted" style="margin: 4px 0 0; font-size: var(--fs-xs)">
            分享人：{{ meta.sharerName }} · 查看 {{ meta.views }} · 下载 {{ meta.downloads }}
          </p>
        </div>
        <router-link class="btn btn--sm" to="/files">返回首页</router-link>
      </div>

      <div v-if="errorMsg" style="color: var(--c-danger); padding: 20px 0">{{ errorMsg }}</div>

      <form v-else-if="meta?.requiresAuth" class="stack" style="max-width: 340px" @submit.prevent="openShare">
        <div class="field">
          <label class="field__label">该分享受密码保护</label>
          <input v-model="password" class="input" type="password" required placeholder="输入提取密码" />
        </div>
        <button class="btn btn--primary" type="submit">验证并查看</button>
      </form>

      <div v-else class="stack">
        <div
          v-if="meta?.markdownBody"
          style="padding: 14px; background: var(--c-surface-2); border-radius: var(--r-md); font-size: var(--fs-sm)"
          v-html="sanitizedNote"
        ></div>

        <table class="file-table">
          <thead>
            <tr>
              <th>文件名 / 路径</th>
              <th>大小</th>
              <th style="text-align: right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="n in fileNodes" :key="n.path" class="file-row">
              <td>
                <div class="row">
                  <i :class="fileIconClass(n.name, false).icon" :style="{ color: fileIconClass(n.name, false).color }"></i>
                  <span>{{ n.name }}</span>
                </div>
              </td>
              <td class="muted">{{ formatBytes(n.size) }}</td>
              <td>
                <div class="row" style="justify-content: flex-end">
                  <button class="btn btn--sm" type="button" @click="doPreview(n)">预览</button>
                  <button class="btn btn--sm btn--primary" type="button" @click="doDownload(n)">下载</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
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
import DOMPurify from 'dompurify'
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import type { DeliveryPlan, SharePublicMeta, UserNode } from '../api/types'
import PreviewModal from '../components/PreviewModal.vue'
import { getClientJWK } from '../crypto/clientkey'
import { downloadByPlan } from '../delivery/transfer'
import { toast } from '../stores/toast'
import { fileIconClass, formatBytes } from '../utils/format'

const route = useRoute()
const meta = ref<SharePublicMeta | null>(null)
const nodes = ref<UserNode[]>([])
const password = ref('')
const errorMsg = ref('')

const preview = reactive<{ open: boolean; node: UserNode | null; plan: DeliveryPlan | null }>({
  open: false,
  node: null,
  plan: null,
})

const fileNodes = computed(() => nodes.value.filter((n) => n.nodeType === 0))
const sanitizedNote = computed(() => {
  const raw = (meta.value?.markdownBody || '').replaceAll('&', '&amp;').replaceAll('<', '&lt;').replace(/\n/g, '<br/>')
  return DOMPurify.sanitize(raw)
})

async function openShare() {
  errorMsg.value = ''
  try {
    if (route.params.code) {
      const res = await api.post<{ meta: SharePublicMeta; nodes: UserNode[] }>(`/api/p/${route.params.code}/resolve`, {})
      meta.value = res.meta
      nodes.value = res.nodes || []
    } else {
      const res = await api.post<{ meta: SharePublicMeta; nodes: UserNode[] }>(`/api/s/${route.params.id}/open`, {
        password: password.value,
      })
      meta.value = res.meta
      nodes.value = res.nodes || []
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
