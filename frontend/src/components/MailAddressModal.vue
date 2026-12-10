<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import type { MailAddress, MailUnbindRequest } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppEmpty from '@/components/ui/AppEmpty.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import AppSelect, { type SelectOption } from '@/components/ui/AppSelect.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatTime } from '@/lib/format'
import { useToasts } from '@/stores/toast'

const LOCAL_PART_RE = /^[a-zA-Z0-9._+-]{1,64}$/

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
  updated: [addresses: MailAddress[]]
}>()

const toasts = useToasts()
const gate = createRequestGate()

const loading = ref(false)
const addresses = ref<MailAddress[]>([])
const domains = ref<string[]>([])
const unbindRequests = ref<MailUnbindRequest[]>([])

const localPart = ref('')
const selectedDomain = ref('')
const bindBusy = ref(false)

const unbindFor = ref<string | null>(null)
const unbindReason = ref('')
const unbindBusy = ref(false)

const domainOptions = computed<SelectOption[]>(() =>
  domains.value.map((domain) => ({ value: domain, label: domain })),
)

const pendingAddresses = computed(
  () =>
    new Set(
      unbindRequests.value
        .filter((req) => req.status === 'pending')
        .map((req) => req.address.toLowerCase()),
    ),
)

async function loadAll(): Promise<void> {
  const token = gate.next()
  loading.value = true
  try {
    const [addrRes, domRes, reqRes] = await Promise.all([
      api.get<MailAddress[] | null>('/api/mail/addresses'),
      api.get<string[] | null>('/api/mail/domains'),
      api.get<MailUnbindRequest[] | null>('/api/mail/unbind-requests'),
    ])
    if (!gate.isLatest(token)) return
    addresses.value = Array.isArray(addrRes) ? addrRes : []
    domains.value = Array.isArray(domRes) ? domRes : []
    unbindRequests.value = Array.isArray(reqRes) ? reqRes : []
    if (!selectedDomain.value || !domains.value.includes(selectedDomain.value)) {
      selectedDomain.value = domains.value[0] ?? ''
    }
    emit('updated', addresses.value)
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('mail.addresses.load', err)
    toasts.error('读取邮箱地址失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      localPart.value = ''
      unbindFor.value = null
      unbindReason.value = ''
      void loadAll()
    } else {
      gate.next()
    }
  },
  { immediate: true },
)

async function bindAddress(): Promise<void> {
  if (bindBusy.value) return
  const prefix = localPart.value.trim().toLowerCase()
  const domain = selectedDomain.value
  if (!prefix) {
    toasts.error('请输入邮箱前缀')
    return
  }
  if (!LOCAL_PART_RE.test(prefix)) {
    toasts.error('邮箱前缀仅支持字母、数字及 ._+- 符号')
    return
  }
  if (!domain) {
    toasts.error('请选择收信域名')
    return
  }
  bindBusy.value = true
  try {
    await api.post<MailAddress>('/api/mail/addresses', {
      localPart: prefix,
      domain,
    })
    toasts.success('邮箱地址已绑定')
    localPart.value = ''
    await loadAll()
  } catch (err) {
    logError('mail.address.bind', err)
    toasts.error('绑定失败', describeError(err))
  } finally {
    bindBusy.value = false
  }
}

async function copyAddress(address: string): Promise<void> {
  await copyWithToast(address, '邮箱地址已复制', toasts)
}

function startUnbind(address: string): void {
  unbindFor.value = unbindFor.value === address ? null : address
  unbindReason.value = ''
}

async function submitUnbind(address: string): Promise<void> {
  if (unbindBusy.value) return
  unbindBusy.value = true
  try {
    await api.post<MailUnbindRequest>('/api/mail/unbind-requests', {
      address,
      reason: unbindReason.value.trim(),
    })
    toasts.success('解绑申请已提交')
    unbindFor.value = null
    unbindReason.value = ''
    await loadAll()
  } catch (err) {
    logError('mail.unbind.request', err)
    toasts.error('提交失败', describeError(err))
  } finally {
    unbindBusy.value = false
  }
}

function unbindStatusBadge(status: string): { label: string; cls: string } {
  if (status === 'approved') return { label: '已通过', cls: 'badge--success' }
  if (status === 'rejected') return { label: '已拒绝', cls: 'badge--danger' }
  return { label: '待审核', cls: 'badge--accent' }
}

onBeforeUnmount(() => {
  gate.next()
})
</script>

<template>
  <AppModal :open="open" title="邮箱地址管理" :busy="bindBusy || unbindBusy" @close="emit('close')">
    <div class="addr-modal">
      <section class="addr-section">
        <h3 class="addr-section__title">绑定新地址</h3>
        <div v-if="domains.length > 0" class="bind-card">
          <form class="bind-row" @submit.prevent="bindAddress">
            <input
              v-model="localPart"
              type="text"
              class="input bind-row__local"
              placeholder="输入邮箱前缀"
              :disabled="bindBusy"
            />
            <span class="bind-row__at">@</span>
            <div class="bind-row__domain">
              <AppSelect
                v-model="selectedDomain"
                :options="domainOptions"
                placeholder="选择域名"
                :disabled="bindBusy"
              />
            </div>
            <AppButton type="submit" variant="primary" class="bind-row__submit" :loading="bindBusy">
              绑定地址
            </AppButton>
          </form>
        </div>
        <p v-else-if="!loading" class="faint addr-empty-domain">
          当前用户组暂无可用的收信域名，请联系管理员配置。
        </p>
      </section>

      <section class="addr-section">
        <div class="addr-section__head">
          <div class="addr-section__title-row">
            <h3 class="addr-section__title">我的收信地址</h3>
            <span v-if="addresses.length > 0" class="addr-section__count">{{ addresses.length }}</span>
          </div>
          <AppButton size="sm" variant="ghost" icon="refresh" :loading="loading" @click="loadAll">
            刷新
          </AppButton>
        </div>

        <div v-if="loading && addresses.length === 0" class="addr-loading">
          <span class="spinner" />
          <span class="faint">正在加载…</span>
        </div>

        <AppEmpty
          v-else-if="addresses.length === 0"
          icon="mail"
          title="尚未绑定收信地址"
        />

        <div v-else class="addr-list">
          <div v-for="item in addresses" :key="item.address" class="addr-item">
            <div class="addr-item__main">
              <div class="addr-item__info">
                <span class="addr-item__icon" aria-hidden="true">
                  <AppIcon name="mail" :size="14" />
                </span>
                <code class="mono addr-item__text">{{ item.address }}</code>
                <span
                  class="badge"
                  :class="item.status === 'active' ? 'badge--success' : 'badge--danger'"
                >
                  {{ item.status === 'active' ? '正常' : '已停用' }}
                </span>
              </div>
              <div class="addr-item__actions">
                <button
                  type="button"
                  class="addr-act-btn"
                  title="复制邮箱地址"
                  @click="copyAddress(item.address)"
                >
                  <AppIcon name="copy" :size="14" />
                  <span>复制</span>
                </button>
                <button
                  type="button"
                  class="addr-act-btn addr-act-btn--danger"
                  :disabled="pendingAddresses.has(item.address.toLowerCase())"
                  @click="startUnbind(item.address)"
                >
                  {{ pendingAddresses.has(item.address.toLowerCase()) ? '审核中' : '申请解绑' }}
                </button>
              </div>
            </div>

            <form
              v-if="unbindFor === item.address"
              class="unbind-form"
              @submit.prevent="submitUnbind(item.address)"
            >
              <input
                v-model="unbindReason"
                type="text"
                class="input unbind-form__input"
                placeholder="输入解绑原因（选填）"
                :disabled="unbindBusy"
              />
              <AppButton size="sm" :disabled="unbindBusy" @click="unbindFor = null">
                取消
              </AppButton>
              <AppButton size="sm" type="submit" variant="primary" :loading="unbindBusy">
                提交申请
              </AppButton>
            </form>
          </div>
        </div>
      </section>

      <section v-if="unbindRequests.length > 0" class="addr-section">
        <div class="addr-section__title-row">
          <h3 class="addr-section__title">解绑申请记录</h3>
          <span class="addr-section__count">{{ unbindRequests.length }}</span>
        </div>
        <div class="req-list">
          <div v-for="req in unbindRequests" :key="req.id" class="req-item">
            <div class="req-item__info">
              <code class="mono req-item__addr">{{ req.address }}</code>
              <p v-if="req.reason" class="req-item__meta">原因：{{ req.reason }}</p>
              <p v-if="req.note" class="req-item__meta">审核备注：{{ req.note }}</p>
              <p class="req-item__time">{{ formatTime(req.createdAt) }}</p>
            </div>
            <span class="badge req-item__badge" :class="unbindStatusBadge(req.status).cls">
              {{ unbindStatusBadge(req.status).label }}
            </span>
          </div>
        </div>
      </section>
    </div>
  </AppModal>
</template>

<style scoped>
.addr-modal {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.addr-section {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.addr-section__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.addr-section__title-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.addr-section__title {
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.addr-section__count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--r-pill);
  background: var(--c-surface-2);
  border: 1px solid var(--c-border-line);
  color: var(--c-text-faint);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.bind-card {
  padding: 12px 14px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.bind-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.bind-row__local {
  flex: 1;
  min-width: 120px;
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.bind-row__local:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.bind-row__at {
  color: var(--c-text-faint);
  font-weight: 600;
  user-select: none;
}

.bind-row__domain {
  flex: 1;
  min-width: 148px;
}

.bind-row__domain :deep(.custom-select) {
  height: 36px;
  min-height: 36px;
  background: var(--c-surface);
}

.bind-row__submit {
  flex: none;
  height: 36px;
}

.addr-empty-domain {
  margin: 0;
  font-size: var(--fs-sm);
}

.addr-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-5);
  font-size: var(--fs-sm);
}

.addr-list,
.req-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.addr-item {
  padding: 10px 14px;
  border-bottom: 1px solid var(--c-border-line);
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  transition: background-color 0.12s ease;
}

.addr-item:hover {
  background: color-mix(in srgb, var(--c-hover) 65%, transparent);
}

.addr-item:last-child,
.req-item:last-child {
  border-bottom: 0;
}

.addr-item__main {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.addr-item__info {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
}

.addr-item__icon {
  width: 28px;
  height: 28px;
  border-radius: var(--r-sm);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
}

.addr-item__text {
  font-size: var(--fs-sm);
  font-weight: 560;
  color: var(--c-text);
  word-break: break-all;
}

.addr-item__actions {
  display: flex;
  align-items: center;
  gap: 2px;
}

.addr-act-btn {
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

.addr-act-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.addr-act-btn--danger:hover:not(:disabled) {
  background: var(--c-danger-weak);
  color: var(--c-danger);
}

.addr-act-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.unbind-form {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  margin-top: 2px;
  padding: 8px 10px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
}

.unbind-form__input {
  flex: 1;
  min-width: 180px;
  height: var(--control-h-sm);
  min-height: var(--control-h-sm);
  font-size: var(--fs-xs);
}

.unbind-form__input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.req-item {
  padding: 10px 14px;
  border-bottom: 1px solid var(--c-border-line);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

.req-item__info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.req-item__addr {
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
  word-break: break-all;
}

.req-item__meta {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.req-item__time {
  margin: 0;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  color: var(--c-text-faint);
}

.req-item__badge {
  flex: none;
}
</style>
