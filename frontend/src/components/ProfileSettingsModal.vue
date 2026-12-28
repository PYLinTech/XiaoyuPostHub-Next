<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import AppModal from '@/components/ui/AppModal.vue'
import FormField from '@/components/ui/FormField.vue'
import { describeError, logError } from '@/lib/async'
import { validatePassword } from '@/lib/credentials'
import { clearSession, useSession } from '@/stores/session'
import { closeProfileModal, profileModalOpen } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

const router = useRouter()
const session = useSession()
const toasts = useToasts()

const open = profileModalOpen
const user = computed(() => session.state.user)

const displayName = ref('')
const profileBusy = ref(false)

const oldPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const showOldPwd = ref(false)
const showNewPwd = ref(false)
const pwdBusy = ref(false)

const avatarInitial = computed(() =>
  Array.from(user.value?.displayName || user.value?.account || '?')[0].toUpperCase(),
)

watch(
  open,
  (isOpen) => {
    if (isOpen) {
      displayName.value = user.value?.displayName || ''
      oldPassword.value = ''
      newPassword.value = ''
      confirmPassword.value = ''
      showOldPwd.value = false
      showNewPwd.value = false
    }
  },
  { immediate: true },
)

async function saveProfile(): Promise<void> {
  if (modalBusy.value) return
  const cleanName = displayName.value.trim()
  if (!cleanName) {
    toasts.error('请输入显示名称')
    return
  }
  profileBusy.value = true
  try {
    await api.patch('/api/auth/profile', { displayName: cleanName })
    await session.refreshProfile()
    toasts.success('个人资料已更新')
  } catch (err) {
    logError('profile.update', err)
    toasts.error('保存个人资料失败', describeError(err))
  } finally {
    profileBusy.value = false
  }
}

async function savePassword(): Promise<void> {
  if (modalBusy.value) return
  if (!oldPassword.value) {
    toasts.error('请输入当前密码')
    return
  }
  const pwdErr = validatePassword(newPassword.value)
  if (pwdErr) {
    toasts.error(pwdErr)
    return
  }
  if (newPassword.value !== confirmPassword.value) {
    toasts.error('两次输入的新密码不一致')
    return
  }
  pwdBusy.value = true
  try {
    await api.post('/api/auth/password', {
      oldPassword: oldPassword.value,
      newPassword: newPassword.value,
    })
    closeProfileModal()
    clearSession()
    toasts.success('密码已更新，请重新登录')
    await router.push('/login')
  } catch (err) {
    logError('profile.password', err)
    toasts.error('修改密码失败', describeError(err))
  } finally {
    pwdBusy.value = false
  }
}

const modalBusy = computed(() => profileBusy.value || pwdBusy.value)
</script>

<template>
  <AppModal
    :open="open"
    title="个人资料与安全设置"
    width="md"
    :busy="modalBusy"
    @close="closeProfileModal()"
  >
    <div v-if="user" class="ps-wrap">
      <div class="ps-user">
        <span class="ps-avatar">{{ avatarInitial }}</span>
        <div class="ps-user__meta">
          <strong class="truncate">{{ user.displayName || user.account }}</strong>
          <code class="mono truncate ps-user__account">@{{ user.account }}</code>
        </div>
        <span
          v-if="user.groupDisplayName"
          class="badge ps-user__group truncate"
          :title="user.groupDisplayName"
        >
          {{ user.groupDisplayName }}
        </span>
      </div>

      <section class="ps-card">
        <div class="ps-card__head">
          <h3 class="ps-sec__title">基本资料</h3>
          <span class="ps-card__desc">用于界面展示与协作标识</span>
        </div>
        <form class="ps-inline-form" @submit.prevent="saveProfile">
          <FormField label="显示昵称" class="ps-inline-form__field">
            <div class="ps-inline-row">
              <input
                v-model="displayName"
                type="text"
                class="input ps-input"
                placeholder="输入显示昵称"
                :disabled="profileBusy"
              />
              <AppButton type="submit" variant="primary" class="ps-inline-btn" :loading="profileBusy">
                保存昵称
              </AppButton>
            </div>
          </FormField>
        </form>
      </section>

      <section class="ps-card">
        <div class="ps-card__head">
          <h3 class="ps-sec__title">修改登录密码</h3>
          <span class="ps-card__desc">密码至少 8 位字符</span>
        </div>
        <form class="stack" @submit.prevent="savePassword">
          <FormField label="当前密码" required>
            <div class="input-reveal">
              <input
                v-model="oldPassword"
                :type="showOldPwd ? 'text' : 'password'"
                class="input ps-input"
                placeholder="输入当前密码"
                autocomplete="current-password"
                :disabled="pwdBusy"
              />
              <button
                type="button"
                class="input-reveal__btn"
                :aria-label="showOldPwd ? '隐藏密码' : '显示密码'"
                @click="showOldPwd = !showOldPwd"
              >
                <AppIcon :name="showOldPwd ? 'ri-eye-off-line' : 'eye'" :size="16" />
              </button>
            </div>
          </FormField>

          <div class="ps-grid">
            <FormField label="新密码" required>
              <div class="input-reveal">
                <input
                  v-model="newPassword"
                  :type="showNewPwd ? 'text' : 'password'"
                  class="input ps-input"
                  placeholder="至少 8 位字符"
                  autocomplete="new-password"
                  :disabled="pwdBusy"
                />
                <button
                  type="button"
                  class="input-reveal__btn"
                  :aria-label="showNewPwd ? '隐藏密码' : '显示密码'"
                  @click="showNewPwd = !showNewPwd"
                >
                  <AppIcon :name="showNewPwd ? 'ri-eye-off-line' : 'eye'" :size="16" />
                </button>
              </div>
            </FormField>

            <FormField label="确认新密码" required>
              <input
                v-model="confirmPassword"
                :type="showNewPwd ? 'text' : 'password'"
                class="input ps-input"
                placeholder="再次输入新密码"
                autocomplete="new-password"
                :disabled="pwdBusy"
              />
            </FormField>
          </div>

          <div class="ps-pwd-foot">
            <p class="faint ps-hint">修改后将退出登录，需用新密码重新登录。</p>
            <AppButton type="submit" variant="primary" :loading="pwdBusy">
              更新密码并重新登录
            </AppButton>
          </div>
        </form>
      </section>
    </div>
  </AppModal>
</template>

<style scoped>
.ps-wrap {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.ps-user {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.ps-avatar {
  width: 42px;
  height: 42px;
  border-radius: 50%;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--c-accent-weak);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--c-accent) 24%, transparent);
  color: var(--c-accent);
  font-size: var(--fs-md);
  font-weight: 650;
}

.ps-user__meta {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ps-user__meta strong {
  font-size: var(--fs-md);
  font-weight: 620;
  color: var(--c-text);
}

.ps-user__account {
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
}

.ps-user__group {
  display: block;
  max-width: 50%;
}

.ps-card {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: 14px 16px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.ps-card__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.ps-sec__title {
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.ps-card__desc {
  font-size: 11px;
  color: var(--c-text-faint);
}

.ps-inline-form {
  width: 100%;
}

.ps-inline-form__field {
  width: 100%;
}

.ps-inline-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
}

.ps-inline-row .ps-input {
  flex: 1;
  min-width: 0;
  height: 36px;
  min-height: 36px;
}

.ps-inline-btn {
  flex: none;
  height: 36px;
}

@media (max-width: 480px) {
  .ps-inline-row {
    flex-direction: column;
    align-items: stretch;
  }
}

.ps-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--sp-3);
}

@media (max-width: 540px) {
  .ps-grid {
    grid-template-columns: 1fr;
  }
}

.ps-input {
  background: var(--c-surface);
}

.ps-input:focus {
  border-color: var(--c-accent);
  box-shadow: none;
}

.ps-pwd-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  flex-wrap: wrap;
  padding-top: var(--sp-1);
}

.ps-hint {
  margin: 0;
  font-size: var(--fs-xs);
}
</style>
