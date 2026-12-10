<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import logoUrl from '@/assets/logo.svg'
import { describeError, logError } from '@/lib/async'
import {
  ACCOUNT_HINT,
  ACCOUNT_PLACEHOLDER,
  PASSWORD_HINT,
  PASSWORD_PLACEHOLDER,
  validateAccount,
  validatePassword,
} from '@/lib/credentials'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const router = useRouter()
const session = useSession()
const toasts = useToasts()

const form = reactive({ account: '', password: '', confirm: '', inviteCode: '' })
const submitting = ref(false)
const showPassword = ref(false)

const mode = computed(() => session.state.setup?.registerMode)
const modeKnown = computed(() => mode.value !== undefined)
const needInvite = computed(() => mode.value === 'invite')
const closed = computed(() => mode.value === 'closed')
/** 只有确认开放注册（mode 已知且非邀请码模式）才允许把邀请码输入框置灰。 */
const inviteDisabled = computed(() => modeKnown.value && !needInvite.value)

onMounted(() => {
  if (!session.state.setup) {
    void session.reloadSiteInfo().catch(() => undefined)
  }
})

async function submit(): Promise<void> {
  if (submitting.value) return
  const accountError = validateAccount(form.account)
  if (accountError) {
    toasts.error(accountError)
    return
  }
  const passwordError = validatePassword(form.password)
  if (passwordError) {
    toasts.error(passwordError)
    return
  }
  if (form.password !== form.confirm) {
    toasts.error('两次输入的密码不一致')
    return
  }
  if (needInvite.value && !form.inviteCode.trim()) {
    toasts.error('本站需要邀请码才能注册')
    return
  }

  submitting.value = true
  try {
    await session.register(form.account.trim(), form.password, needInvite.value ? form.inviteCode.trim() : '')
    toasts.success('账号已创建，请登录')
    await router.replace('/login')
  } catch (err) {
    logError('register', err)
    toasts.error(describeError(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="auth">
    <div class="auth__panel card">
      <header class="auth__head">
        <img class="auth__mark" :src="logoUrl" alt="" width="36" height="36" />
        <h1 class="page-head__title">注册账号</h1>
        <AppButton variant="ghost" size="sm" @click="router.push('/login')">返回登录</AppButton>
      </header>

      <div class="card__body stack">
        <p v-if="closed" class="notice notice--warn">
          本站已关闭公开注册，请联系管理员开通账号。
        </p>
        <p v-else-if="!modeKnown" class="notice notice--info">
          正在读取站点注册设置，请稍候。
        </p>

        <form class="stack" @submit.prevent="submit">
          <FormField label="账号" required :hint="ACCOUNT_HINT">
            <input
              v-model="form.account"
              class="input"
              type="text"
              autocomplete="username"
              autofocus
              :placeholder="ACCOUNT_PLACEHOLDER"
            />
          </FormField>

          <FormField label="密码" required :hint="PASSWORD_HINT">
            <span class="input-reveal">
              <input
                v-model="form.password"
                class="input"
                :type="showPassword ? 'text' : 'password'"
                autocomplete="new-password"
                :placeholder="PASSWORD_PLACEHOLDER"
              />
              <button
                type="button"
                class="input-reveal__btn"
                :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                :aria-pressed="showPassword"
                :title="showPassword ? '隐藏密码' : '显示密码'"
                @click="showPassword = !showPassword"
              >
                <AppIcon :name="showPassword ? 'ri-eye-off-line' : 'eye'" :size="17" />
              </button>
            </span>
          </FormField>

          <FormField label="确认密码" required>
            <input
              v-model="form.confirm"
              class="input"
              :type="showPassword ? 'text' : 'password'"
              autocomplete="new-password"
              :placeholder="PASSWORD_PLACEHOLDER"
            />
          </FormField>

          <FormField label="邀请码" :required="needInvite">
            <input
              v-model="form.inviteCode"
              class="input mono"
              type="text"
              :disabled="inviteDisabled"
              :placeholder="modeKnown ? (needInvite ? '输入邀请码' : '开放注册，无需填写') : ''"
            />
          </FormField>

          <AppButton
            type="submit"
            variant="primary"
            block
            :loading="submitting"
            :disabled="closed || !modeKnown"
          >
            注册账号
          </AppButton>
        </form>
      </div>
    </div>
  </div>
</template>

<style scoped>
.auth {
  min-height: 100dvh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--sp-6) var(--sp-4);
}

.auth__panel {
  width: min(440px, 100%);
  /* 入场：卡片浮入 → 标识与返回入口跟上 → 字段依次落位 */
  animation: enter-page 0.44s cubic-bezier(0.2, 0.9, 0.25, 1) both;
}

.auth__panel form > * {
  animation: enter-item 0.42s cubic-bezier(0.2, 0.9, 0.25, 1) both;
}

.auth__panel form > *:nth-child(1) {
  animation-delay: 0.18s;
}

.auth__panel form > *:nth-child(2) {
  animation-delay: 0.24s;
}

.auth__panel form > *:nth-child(3) {
  animation-delay: 0.3s;
}

.auth__panel form > *:nth-child(4) {
  animation-delay: 0.36s;
}

.auth__panel form > *:nth-child(5) {
  animation-delay: 0.42s;
}

@media (prefers-reduced-motion: reduce) {
  .auth__panel,
  .auth__mark,
  .auth__panel form > * {
    animation: none;
  }
}

.auth__head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-5) var(--sp-5) 0;
}

/* 标题吃掉中间空间，把「返回登录」推到右上角。 */
.auth__head .page-head__title {
  flex: 1;
  min-width: 0;
}

.auth__mark {
  width: 36px;
  height: 36px;
  flex: none;
  display: block;
  animation: enter-mark 0.5s cubic-bezier(0.34, 1.32, 0.64, 1) both;
  animation-delay: 0.1s;
}
</style>
