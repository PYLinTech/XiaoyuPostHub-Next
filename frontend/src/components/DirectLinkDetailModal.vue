<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { DirectLinkItem, UserNode } from '@/api/types'
import NodeBrowserPanel from '@/components/NodeBrowserPanel.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import NumberStepperInput from '@/components/ui/NumberStepperInput.vue'
import SizeUnitInput from '@/components/ui/SizeUnitInput.vue'
import { copyWithToast, describeError, logError } from '@/lib/async'
import {
  buildDirectLinkSnippet,
  decodeDirectIpLimitBytes,
  DIRECT_IP_LIMIT_UNITS,
  directUrlFor,
  encodeDirectIpLimitBytes,
  type DirectIpLimitUnit,
  type DirectLinkSnippetKind,
} from '@/lib/directLink'
import { formatBytes, formatTime, parentPath } from '@/lib/format'
import { useToasts } from '@/stores/toast'

const props = defineProps<{
  open: boolean
  link: DirectLinkItem | null
}>()

const emit = defineEmits<{
  close: []
  updated: [link: DirectLinkItem]
  requestDelete: [link: DirectLinkItem]
}>()

const toasts = useToasts()

const pickingTarget = ref(false)
const pickedNode = ref<UserNode | null>(null)
const retargetBusy = ref(false)
const browserRef = ref<InstanceType<typeof NodeBrowserPanel> | null>(null)

const editEnabled = ref<'enabled' | 'disabled'>('enabled')
const editExpiry = ref('keep')
const editDownloadsMode = ref<'unlimited' | 'limited'>('unlimited')
const editMaxDownloads = ref(20)
const editIpDailyUnit = ref<DirectIpLimitUnit>('unlimited')
const editIpDailyAmount = ref('')
const saveBusy = ref(false)
const toggleBusy = ref(false)

const enabledOptions: SelectOption[] = [
  { value: 'enabled', label: '启用中' },
  { value: 'disabled', label: '已停用' },
]

const expiryUpdateOptions: SelectOption[] = [
  { value: 'keep', label: '保持当前有效期' },
  { value: 'never', label: '改为永不过期' },
  { value: '3600', label: '从现在起 1 小时' },
  { value: '86400', label: '从现在起 24 小时' },
  { value: '604800', label: '从现在起 7 天' },
  { value: '2592000', label: '从现在起 30 天' },
]

const limitOptions: SelectOption[] = [
  { value: 'unlimited', label: '不限制' },
  { value: 'limited', label: '限制次数' },
]

function isExpired(dl: DirectLinkItem): boolean {
  return dl.expiresAt > 0 && dl.expiresAt <= Math.floor(Date.now() / 1000)
}

const statusBadge = computed<{ label: string; cls: string }>(() => {
  const dl = props.link
  if (!dl) return { label: '', cls: '' }
  if (dl.disabled) return { label: '已停用', cls: 'badge--danger' }
  if (isExpired(dl)) return { label: '已过期', cls: 'badge--warn' }
  if (!dl.targetAvailable) return { label: '目标失效', cls: 'badge--warn' }
  return { label: '生效中', cls: 'badge--success' }
})

function isSameBoundTarget(node: UserNode | null, dl: DirectLinkItem | null): boolean {
  if (!node || !dl) return false
  if (node.nodeType !== 0 || node.path !== dl.sourcePath) return false
  if (!dl.targetAvailable) return false
  return Boolean(node.checksum) && node.checksum === dl.checksum
}

const directUrl = computed(() =>
  props.link ? directUrlFor(props.link.id) : '',
)

function syncForm(dl: DirectLinkItem): void {
  editEnabled.value = dl.disabled ? 'disabled' : 'enabled'
  editExpiry.value = 'keep'
  editDownloadsMode.value = dl.maxHits > 0 ? 'limited' : 'unlimited'
  editMaxDownloads.value = dl.maxHits > 0 ? dl.maxHits : 20
  const decodedIp = decodeDirectIpLimitBytes(dl.maxBytesPerIpDaily)
  editIpDailyUnit.value = decodedIp.unit
  editIpDailyAmount.value = decodedIp.amount
}

watch(
  () => [props.open, props.link?.id] as const,
  ([open, id]) => {
    pickingTarget.value = false
    pickedNode.value = null
    if (open && props.link && id) {
      syncForm(props.link)
    }
  },
  { immediate: true },
)

function startRetarget(): void {
  const dl = props.link
  if (!dl || modalBusy.value) return
  pickingTarget.value = true
  pickedNode.value = null
  void nextTick(() => {
    browserRef.value?.reset(parentPath(dl.sourcePath))
  })
}

function cancelRetarget(): void {
  if (retargetBusy.value) return
  pickingTarget.value = false
  pickedNode.value = null
}

async function confirmRetarget(nodeOverride?: UserNode): Promise<void> {
  const dl = props.link
  const target = nodeOverride ?? pickedNode.value
  if (!dl || !target || target.nodeType !== 0 || retargetBusy.value) return
  if (isSameBoundTarget(target, dl)) {
    cancelRetarget()
    return
  }
  retargetBusy.value = true
  try {
    const res = await api.patch<{ link: DirectLinkItem }>(
      `/api/direct-link/${encodeURIComponent(dl.id)}`,
      { path: target.path },
    )
    pickingTarget.value = false
    pickedNode.value = null
    emit('updated', res.link)
    toasts.success('直链文件已更新，原链接保持不变')
  } catch (err) {
    logError('direct-link.retarget', err)
    toasts.error('更换文件失败', describeError(err))
  } finally {
    retargetBusy.value = false
  }
}

async function copyDirectUrl(): Promise<void> {
  if (!directUrl.value) return
  await copyWithToast(directUrl.value, '直链地址已复制', toasts)
}

async function copySnippet(kind: DirectLinkSnippetKind): Promise<void> {
  const dl = props.link
  const url = directUrl.value
  if (!dl || !url) return
  const text = buildDirectLinkSnippet(kind, url, dl.sourceName, dl.mimeType)
  await copyWithToast(text, `已复制 ${kind.toUpperCase()} 代码`, toasts)
}

function openPublicUrl(): void {
  if (!directUrl.value) return
  window.open(directUrl.value, '_blank', 'noopener')
}

async function saveSettings(): Promise<void> {
  const dl = props.link
  if (!dl || modalBusy.value) return

  const ipLimit = encodeDirectIpLimitBytes(editIpDailyUnit.value, editIpDailyAmount.value)
  if (!ipLimit.ok) {
    toasts.error(ipLimit.error)
    return
  }

  const nextDisabled = editEnabled.value !== 'enabled'
  const payload: {
    disabled: boolean
    maxHits: number
    maxBytesPerIpDaily: number
    expiresAt?: number
  } = {
    disabled: nextDisabled,
    maxHits:
      editDownloadsMode.value === 'limited'
        ? Math.max(1, Math.floor(editMaxDownloads.value || 1))
        : 0,
    maxBytesPerIpDaily: ipLimit.bytes,
  }

  if (editExpiry.value === 'keep') {
    if (!nextDisabled && isExpired(dl)) {
      toasts.error('该直链已过期，请选择新的有效期或设为永不过期')
      return
    }
  } else if (editExpiry.value === 'never') {
    payload.expiresAt = 0
  } else {
    const sec = Number.parseInt(editExpiry.value, 10)
    if (Number.isFinite(sec) && sec > 0) {
      payload.expiresAt = Math.floor(Date.now() / 1000) + sec
    }
  }

  saveBusy.value = true
  try {
    const res = await api.patch<{ link: DirectLinkItem }>(
      `/api/direct-link/${encodeURIComponent(dl.id)}`,
      payload,
    )
    syncForm(res.link)
    emit('updated', res.link)
    toasts.success('直链设置已保存')
  } catch (err) {
    logError('direct-link.update', err)
    toasts.error('保存设置失败', describeError(err))
  } finally {
    saveBusy.value = false
  }
}

async function toggleEnabled(): Promise<void> {
  const dl = props.link
  if (!dl || modalBusy.value) return

  const nextDisabled = !dl.disabled
  if (!nextDisabled && isExpired(dl)) {
    toasts.error('该直链已过期，请在下方重新选择有效期后再启用')
    return
  }

  toggleBusy.value = true
  try {
    const res = await api.patch<{ link: DirectLinkItem }>(
      `/api/direct-link/${encodeURIComponent(dl.id)}`,
      {
        disabled: nextDisabled,
      },
    )
    editEnabled.value = res.link.disabled ? 'disabled' : 'enabled'
    emit('updated', res.link)
    toasts.success(nextDisabled ? '直链已停用' : '直链已启用')
  } catch (err) {
    logError('direct-link.status', err)
    toasts.error('更新状态失败', describeError(err))
  } finally {
    toggleBusy.value = false
  }
}

function requestDeleteCurrent(): void {
  if (modalBusy.value || !props.link) return
  emit('requestDelete', props.link)
}

const modalBusy = computed(() => saveBusy.value || toggleBusy.value || retargetBusy.value)
</script>

<template>
  <AppModal
    :open="open"
    :title="pickingTarget ? '更换直链文件' : link?.sourceName || '管理直链'"
    width="md"
    :busy="modalBusy"
    @close="emit('close')"
  >
    <template #actions>
      <span v-if="link && !pickingTarget" class="badge" :class="statusBadge.cls">
        {{ statusBadge.label }}
      </span>
    </template>

    <div v-if="link && pickingTarget" class="stack">
      <div class="dlm-retarget-banner">
        <AppIcon name="info" :size="14" class="dlm-retarget-banner__icon" />
        <div class="dlm-retarget-banner__text">
          <span>当前绑定：</span>
          <code class="mono truncate">{{ link.sourcePath }}</code>
          <span class="faint">
            {{
              link.targetAvailable
                ? '（更换后原直链地址保持不变）'
                : '（原文件已删除或内容已变更，可重新选择同名或其他文件恢复直链）'
            }}
          </span>
        </div>
      </div>

      <NodeBrowserPanel
        ref="browserRef"
        v-model:selected-node="pickedNode"
        :active="open && pickingTarget"
        files-only
        @confirm="confirmRetarget"
      />
    </div>

    <div v-else-if="link" class="dlm">
      <section class="dlm-hero">
        <div class="dlm-hero__top">
          <div class="dlm-hero__id">
            <span class="dlm-hero__icon" aria-hidden="true">
              <FileKindIcon :name="link.sourceName" :is-folder="false" :size="20" />
            </span>
            <code class="mono truncate dlm-hero__path" :title="link.sourcePath">
              {{ link.sourcePath }}
            </code>
          </div>
          <div class="dlm-hero__quick">
            <button
              type="button"
              class="dlm-act-btn"
              title="更换绑定文件（不改变直链地址）"
              :disabled="modalBusy"
              @click="startRetarget"
            >
              <AppIcon name="folder" :size="14" />
              <span>更换文件</span>
            </button>
            <button type="button" class="dlm-act-btn" @click="openPublicUrl">
              <AppIcon name="external" :size="14" />
              <span>打开</span>
            </button>
            <button
              type="button"
              class="dlm-act-btn"
              :disabled="modalBusy"
              @click="toggleEnabled"
            >
              <AppIcon :name="link.disabled ? 'play' : 'pause'" :size="14" />
              <span>{{ link.disabled ? '启用' : '停用' }}</span>
            </button>
            <button
              type="button"
              class="dlm-act-btn dlm-act-btn--danger"
              :disabled="modalBusy"
              @click="requestDeleteCurrent"
            >
              <AppIcon name="trash" :size="14" />
              <span>删除</span>
            </button>
          </div>
        </div>

        <div v-if="!link.targetAvailable" class="dlm-target-warn">
          <AppIcon name="info" :size="14" class="dlm-target-warn__icon" />
          <span>原绑定文件已删除或内容已变更，直链当前不可访问，点击「更换文件」可重新绑定同名或新文件。</span>
        </div>

        <div class="dlm-hero__body">
          <div class="dlm-url">
            <input :value="directUrl" type="text" class="input mono dlm-input" readonly />
            <AppButton variant="primary" size="sm" class="dlm-copy-btn" icon="copy" @click="copyDirectUrl">
              复制直链
            </AppButton>
          </div>

          <div class="dlm-snippets">
            <span class="dlm-snippets__label">快捷引用</span>
            <div class="dlm-snippets__btns">
              <button type="button" class="dlm-snip-btn" @click="copySnippet('markdown')">
                <AppIcon name="copy" :size="12" />
                <span>Markdown</span>
              </button>
              <button type="button" class="dlm-snip-btn" @click="copySnippet('html')">
                <AppIcon name="copy" :size="12" />
                <span>HTML</span>
              </button>
              <button type="button" class="dlm-snip-btn" @click="copySnippet('curl')">
                <AppIcon name="copy" :size="12" />
                <span>curl</span>
              </button>
            </div>
          </div>
        </div>

        <div class="dlm-stats">
          <div class="dlm-stat">
            <span class="dlm-stat__label">下载次数</span>
            <span class="dlm-stat__val">
              {{ link.hits }} / {{ link.maxHits <= 0 ? '不限' : link.maxHits }}
            </span>
          </div>
          <div class="dlm-stat">
            <span class="dlm-stat__label">本月流量</span>
            <span class="dlm-stat__val">{{ formatBytes(link.bytesServedMonth || 0) }}</span>
          </div>
          <div class="dlm-stat">
            <span class="dlm-stat__label">累计流量</span>
            <span class="dlm-stat__val">{{ formatBytes(link.bytesServed) }}</span>
          </div>
          <div class="dlm-stat">
            <span class="dlm-stat__label">单 IP 日限</span>
            <span class="dlm-stat__val">
              {{ link.maxBytesPerIpDaily <= 0 ? '不限' : `${formatBytes(link.maxBytesPerIpDaily)}/日` }}
            </span>
          </div>
          <div class="dlm-stat">
            <span class="dlm-stat__label">有效期</span>
            <span class="dlm-stat__val">
              {{ link.expiresAt <= 0 ? '永久' : formatTime(link.expiresAt) }}
            </span>
          </div>
          <div class="dlm-stat">
            <span class="dlm-stat__label">创建于</span>
            <span class="dlm-stat__val">{{ formatTime(link.createdAt) }}</span>
          </div>
        </div>
      </section>

      <form id="direct-link-detail-form" class="dlm-card" @submit.prevent="saveSettings">
        <div class="dlm-card__head">
          <span class="dlm-card__title">直链设置</span>
        </div>

        <div class="dlm-grid">
          <FormField label="启用状态" class="dlm-field">
            <AppSelect v-model="editEnabled" :options="enabledOptions" :disabled="saveBusy" />
          </FormField>

          <FormField label="更新有效期" class="dlm-field">
            <AppSelect
              v-model="editExpiry"
              :options="expiryUpdateOptions"
              :disabled="saveBusy"
            />
          </FormField>
        </div>

        <div class="dlm-grid">
          <FormField label="下载次数上限" class="dlm-field">
            <div class="dlm-limit">
              <AppSelect
                v-model="editDownloadsMode"
                :options="limitOptions"
                :disabled="saveBusy"
              />
              <NumberStepperInput
                v-if="editDownloadsMode === 'limited'"
                v-model="editMaxDownloads"
                :min="1"
                :disabled="saveBusy"
              />
            </div>
          </FormField>

          <FormField
            label="单 IP 每日流量上限"
            hint="按访问者 IP 每日单独限额，与次数上限并存"
            class="dlm-field"
          >
            <SizeUnitInput
              v-model:amount="editIpDailyAmount"
              v-model:unit="editIpDailyUnit"
              :options="DIRECT_IP_LIMIT_UNITS"
              placeholder="输入每日流量上限"
              :disabled="saveBusy"
            />
          </FormField>
        </div>
      </form>
    </div>

    <template #footer>
      <template v-if="pickingTarget">
        <span class="faint dlm-picker-hint">
          {{ pickedNode ? `已选：${pickedNode.name}` : '点击文件夹进入，点击文件选中' }}
        </span>
        <AppButton :disabled="retargetBusy" @click="cancelRetarget">取消</AppButton>
        <AppButton
          variant="primary"
          :loading="retargetBusy"
          :disabled="!pickedNode || pickedNode.nodeType !== 0 || isSameBoundTarget(pickedNode, link)"
          @click="confirmRetarget()"
        >
          确认更换
        </AppButton>
      </template>

      <div v-else class="dlm-foot">
        <AppButton :disabled="modalBusy" @click="emit('close')">取消</AppButton>
        <AppButton
          type="submit"
          form="direct-link-detail-form"
          variant="primary"
          :loading="saveBusy"
          :disabled="modalBusy"
        >
          保存设置
        </AppButton>
      </div>
    </template>
  </AppModal>
</template>

<style scoped>
.dlm {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.dlm-hero {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.dlm-hero__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: 12px 14px;
}

.dlm-hero__id {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
  flex: 1 1 200px;
}

.dlm-hero__icon {
  width: 32px;
  height: 32px;
  border-radius: var(--r-sm);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.dlm-hero__path {
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.dlm-hero__quick {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.dlm-act-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.dlm-act-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.dlm-act-btn--danger:hover:not(:disabled) {
  color: var(--c-danger);
  background: var(--c-danger-weak);
}

.dlm-act-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.dlm-hero__body {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 0 14px 12px;
}

.dlm-url {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.dlm-url .dlm-input {
  flex: 1;
  min-width: 0;
  height: 34px;
  min-height: 34px;
  font-size: var(--fs-xs);
  background: var(--c-surface);
}

.dlm-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.dlm-copy-btn {
  flex: none;
  height: 34px;
}

.dlm-snippets {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.dlm-snippets__label {
  font-size: 11px;
  color: var(--c-text-faint);
}

.dlm-snippets__btns {
  display: flex;
  align-items: center;
  gap: 4px;
}

.dlm-snip-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text-muted);
  font-size: 11px;
  font-weight: 500;
  cursor: pointer;
  transition: background-color 0.12s ease, border-color 0.12s ease, color 0.12s ease;
}

.dlm-snip-btn:hover {
  background: var(--c-hover);
  border-color: var(--c-border-strong);
  color: var(--c-text);
}

.dlm-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  border-top: 1px solid var(--c-border-line);
}

.dlm-stat {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: 10px 12px;
}

.dlm-stat:not(:nth-child(3n + 1)) {
  border-left: 1px solid var(--c-border-line);
}

.dlm-stat:nth-child(n + 4) {
  border-top: 1px solid var(--c-border-line);
}

@media (max-width: 540px) {
  .dlm-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .dlm-stat:not(:nth-child(3n + 1)) {
    border-left: 0;
  }

  .dlm-stat:nth-child(even) {
    border-left: 1px solid var(--c-border-line);
  }

  .dlm-stat:nth-child(n + 3) {
    border-top: 1px solid var(--c-border-line);
  }
}

.dlm-stat__label {
  font-size: 11px;
  color: var(--c-text-faint);
}

.dlm-stat__val {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.dlm-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.dlm-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.dlm-card__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--c-text-muted);
}

.dlm-field :deep(.custom-select),
.dlm-field :deep(.stepper-input),
.dlm-field :deep(.unit-input) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.dlm-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

@media (max-width: 540px) {
  .dlm-grid {
    grid-template-columns: 1fr;
  }
}

.dlm-limit {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.dlm-picker-hint {
  margin-right: auto;
  font-size: var(--fs-xs);
}

.dlm-retarget-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.dlm-retarget-banner__icon {
  flex: none;
  color: var(--c-accent);
}

.dlm-retarget-banner__text {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}

.dlm-retarget-banner__text code {
  color: var(--c-text);
}

.dlm-target-warn {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 14px 10px;
  padding: 8px 10px;
  border: 1px solid color-mix(in srgb, var(--c-warn) 35%, var(--c-border-line));
  border-radius: var(--r-sm);
  background: color-mix(in srgb, var(--c-warn) 10%, var(--c-surface));
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.dlm-target-warn__icon {
  flex: none;
  color: var(--c-warn);
}

.dlm-foot {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--sp-2);
}
</style>
