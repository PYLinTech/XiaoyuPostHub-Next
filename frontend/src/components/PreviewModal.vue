<template>
  <Modal :open="open" :title="fileName || '文件预览'" wide @close="handleClose">
    <div v-if="loading" class="muted" style="padding: 48px; text-align: center">
      <i class="ri-loader-4-line"></i> 正在准备安全预览...
    </div>
    <div v-else-if="errorMsg" class="stack" style="padding: 24px; text-align: center">
      <p style="color: var(--c-danger); margin: 0">{{ errorMsg }}</p>
      <div class="row" style="justify-content: center">
        <button v-if="allowFallback" class="btn btn--primary" type="button" @click="$emit('fallbackProxyDecrypt')">
          切换服务端流式兼容预览
        </button>
        <button class="btn" type="button" @click="$emit('download')">直接下载</button>
      </div>
    </div>
    <div v-else class="stack">
      <div class="row--between">
        <span class="badge badge--accent">{{ modeLabel(currentMode) }}</span>
        <div class="row">
          <button
            v-if="(kind === 'video' || kind === 'audio') && currentMode !== 'proxy_decrypt'"
            class="btn btn--sm"
            type="button"
            @click="$emit('fallbackProxyDecrypt')"
          >
            切换兼容流 (proxy_decrypt)
          </button>
          <button class="btn btn--sm btn--primary" type="button" @click="$emit('download')">
            <i class="ri-download-2-line"></i> 下载原文
          </button>
        </div>
      </div>

      <div v-if="kind === 'image'" style="text-align: center; background: var(--c-surface-sunken); padding: 12px; border-radius: var(--r-md)">
        <img :src="srcUrl" :alt="fileName" style="max-width: 100%; max-height: 70vh; object-fit: contain; border-radius: var(--r-sm)" />
      </div>

      <div v-else-if="kind === 'video'">
        <video :src="srcUrl" controls autoplay playsinline style="width: 100%; max-height: 70vh; background: #000; border-radius: var(--r-md)" />
      </div>

      <div v-else-if="kind === 'audio'" style="padding: 24px; background: var(--c-surface-2); border-radius: var(--r-md)">
        <audio :src="srcUrl" controls autoplay style="width: 100%" />
      </div>

      <div v-else-if="kind === 'pdf'">
        <iframe :src="srcUrl" style="width: 100%; height: 72vh; border: 1px solid var(--c-border); border-radius: var(--r-md)" />
      </div>

      <div v-else-if="kind === 'markdown' || kind === 'text'">
        <div
          v-if="kind === 'markdown'"
          style="padding: 16px; background: var(--c-surface-2); border-radius: var(--r-md); max-height: 70vh; overflow-y: auto"
          v-html="sanitizedHtml"
        ></div>
        <pre
          v-else
          class="mono"
          style="margin: 0; padding: 16px; background: var(--c-surface-sunken); border-radius: var(--r-md); max-height: 70vh; overflow: auto; font-size: var(--fs-xs); white-space: pre-wrap; word-break: break-word"
        >{{ textContent }}</pre>
      </div>

      <div v-else class="muted" style="padding: 36px; text-align: center">
        该文件类型暂不支持在线预览，请点击右上角下载原文。
      </div>
    </div>
  </Modal>
</template>

<script setup lang="ts">
import DOMPurify from 'dompurify'
import { computed, onUnmounted, ref, watch } from 'vue'
import type { DeliveryMode, DeliveryPlan } from '../api/types'
import { preparePreviewSource } from '../delivery/transfer'
import { classifyFile } from '../utils/format'
import Modal from './Modal.vue'

const props = defineProps<{
  open: boolean
  plan: DeliveryPlan | null
  loading?: boolean
  errorMsg?: string
  allowFallback?: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'fallbackProxyDecrypt'): void
  (e: 'download'): void
}>()

const srcUrl = ref('')
const textContent = ref('')
const currentMode = ref<DeliveryMode>('proxy_decrypt')
let activeCleanup: (() => void) | null = null

const fileName = computed(() => props.plan?.fileName || '')
const kind = computed(() => classifyFile(fileName.value))

const sanitizedHtml = computed(() => {
  const esc = textContent.value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replace(/\n/g, '<br/>')
  return DOMPurify.sanitize(esc)
})

function modeLabel(m: DeliveryMode): string {
  if (m === 'direct') return 'COS 直连前端解密'
  if (m === 'proxy') return '中转密文前端解密'
  return '服务端流式解密'
}

function releaseActive() {
  activeCleanup?.()
  activeCleanup = null
  srcUrl.value = ''
  textContent.value = ''
}

watch(
  () => [props.open, props.plan] as const,
  async ([isOpen, plan]) => {
    releaseActive()
    if (!isOpen || !plan) return
    currentMode.value = plan.mode
    try {
      const prepared = await preparePreviewSource(plan)
      if (prepared.needFallbackProxyDecrypt) {
        emit('fallbackProxyDecrypt')
        return
      }
      activeCleanup = prepared.cleanup
      srcUrl.value = prepared.url
      if (kind.value === 'text' || kind.value === 'markdown') {
        const res = await fetch(prepared.url, { credentials: prepared.url.startsWith('/') ? 'include' : 'omit' })
        textContent.value = await res.text()
      }
    } catch {
      emit('fallbackProxyDecrypt')
    }
  },
)

function handleClose() {
  releaseActive()
  emit('close')
}

onUnmounted(releaseActive)
</script>
