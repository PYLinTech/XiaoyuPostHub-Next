<template>
  <FwbModal v-if="open" size="5xl" @close="handleClose">
    <template #header>
      <div class="flex min-w-0 items-center gap-2.5">
        <FileKindIcon v-if="fileName" :name="fileName" :size="20" />
        <span class="truncate text-base font-semibold text-gray-900 dark:text-white">{{ fileName || '文件预览' }}</span>
        <FwbBadge v-if="plan" type="indigo" class="shrink-0">{{ modeLabel(currentMode) }}</FwbBadge>
      </div>
    </template>

    <template #body>
      <div v-if="loading" class="flex flex-col items-center justify-center gap-3 py-16 text-sm text-gray-500 dark:text-gray-400">
        <FwbSpinner size="8" color="blue" />
        <span>正在安全解密并准备预览...</span>
      </div>

      <div v-else-if="errorMsg" class="space-y-4 py-8 text-center">
        <p class="text-sm text-red-600 dark:text-red-400">{{ errorMsg }}</p>
        <div class="flex justify-center gap-2">
          <FwbButton v-if="allowFallback" color="blue" @click="$emit('fallbackProxyDecrypt')">
            切换服务端流式兼容预览
          </FwbButton>
          <FwbButton color="alternative" @click="$emit('download')">直接下载原文</FwbButton>
        </div>
      </div>

      <div v-else>
        <div v-if="kind === 'image'" class="flex justify-center rounded-lg bg-gray-100 p-3 dark:bg-gray-900">
          <img :src="srcUrl" :alt="fileName" class="max-h-[68vh] max-w-full rounded object-contain" />
        </div>

        <div v-else-if="kind === 'video'">
          <video :src="srcUrl" controls autoplay playsinline class="max-h-[68vh] w-full rounded-lg bg-black" />
        </div>

        <div v-else-if="kind === 'audio'" class="rounded-lg bg-gray-50 p-6 dark:bg-gray-900">
          <audio :src="srcUrl" controls autoplay class="w-full" />
        </div>

        <div v-else-if="kind === 'pdf'">
          <iframe :src="srcUrl" class="h-[70vh] w-full rounded-lg border border-gray-200 dark:border-gray-700" />
        </div>

        <div
          v-else-if="kind === 'markdown'"
          class="thin-scroll max-h-[68vh] overflow-y-auto rounded-lg border border-gray-200 bg-white p-5 dark:border-gray-700 dark:bg-gray-900"
        >
          <MarkdownView :source="textContent" />
        </div>

        <pre
          v-else-if="kind === 'text'"
          class="thin-scroll max-h-[68vh] overflow-auto rounded-lg border border-gray-200 bg-gray-50 p-4 font-mono text-xs leading-relaxed text-gray-800 whitespace-pre-wrap break-words dark:border-gray-700 dark:bg-gray-900 dark:text-gray-200"
        >{{ textContent }}</pre>

        <div v-else class="py-12 text-center text-sm text-gray-500 dark:text-gray-400">
          该文件类型暂不支持在线预览，请直接下载到本地打开。
        </div>
      </div>
    </template>

    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <FwbButton
            v-if="(kind === 'video' || kind === 'audio') && currentMode !== 'proxy_decrypt' && allowFallback"
            size="sm"
            color="alternative"
            @click="$emit('fallbackProxyDecrypt')"
          >
            切换服务端兼容流 (proxy_decrypt)
          </FwbButton>
        </div>
        <div class="flex items-center gap-2">
          <FwbButton color="alternative" @click="handleClose">关闭</FwbButton>
          <FwbButton color="blue" @click="$emit('download')">
            <i class="ri-download-2-line mr-1"></i> 下载原文
          </FwbButton>
        </div>
      </div>
    </template>
  </FwbModal>
</template>

<script setup lang="ts">
import { FwbBadge, FwbButton, FwbModal, FwbSpinner } from 'flowbite-vue'
import { computed, onUnmounted, ref, watch } from 'vue'
import type { DeliveryMode, DeliveryPlan } from '../api/types'
import { preparePreviewSource } from '../delivery/transfer'
import { classifyFile } from '../utils/format'
import FileKindIcon from './FileKindIcon.vue'
import MarkdownView from './MarkdownView.vue'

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

function modeLabel(m: DeliveryMode): string {
  if (m === 'direct') return 'COS 直连解密'
  if (m === 'proxy') return '中转密文解密'
  return '服务端兼容流'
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
