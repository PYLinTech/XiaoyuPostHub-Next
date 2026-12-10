<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FormField from '@/components/ui/FormField.vue'
import logoUrl from '@/assets/logo.svg'
import { ApiError } from '@/api/client'
import { describeError, logError } from '@/lib/async'
import { ACCOUNT_PLACEHOLDER, validateLoginAccount } from '@/lib/credentials'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const route = useRoute()
const router = useRouter()
const session = useSession()
const toasts = useToasts()

const form = reactive({ account: '', password: '' })
const showPassword = ref(false)
const submitting = ref(false)

const registerMode = computed(() => session.state.setup?.registerMode)
const registerClosed = computed(() => registerMode.value === 'closed')
const canRegister = computed(() => registerMode.value !== undefined && !registerClosed.value)

/** 登录成功后回到原本要去的页面；没有就进文件页。 */
const nextPath = computed(() => {
  const raw = route.query.next
  if (typeof raw !== 'string' || !raw.startsWith('/') || raw.startsWith('//')) {
    return '/files'
  }
  return raw
})

async function submit(): Promise<void> {
  if (submitting.value) return
  const accountError = validateLoginAccount(form.account)
  if (accountError) {
    toasts.error(accountError)
    return
  }
  if (!form.password) {
    toasts.error('请输入密码')
    return
  }
  submitting.value = true
  try {
    await session.login(form.account.trim(), form.password)
    toasts.success('已登录')
    await router.replace(nextPath.value)
  } catch (err) {
    logError('login', err)
    if (err instanceof ApiError && err.status === 429) {
      const retrySec = err.retryAfter ?? 0
      toasts.error(
        retrySec
          ? `尝试过于频繁，请在 ${retrySec} 秒后重试`
          : '尝试过于频繁，请稍后再试',
      )
    } else {
      toasts.error(describeError(err))
    }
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
        <div>
          <h1 class="page-head__title">{{ session.state.siteName }}</h1>
        </div>
      </header>

      <div class="card__body stack">
        <form class="stack" @submit.prevent="submit">
          <FormField label="账号">
            <input
              v-model="form.account"
              class="input"
              type="text"
              autocomplete="username"
              autofocus
              :placeholder="ACCOUNT_PLACEHOLDER"
            />
          </FormField>

          <FormField label="密码">
            <span class="input-reveal">
              <input
                v-model="form.password"
                class="input"
                :type="showPassword ? 'text' : 'password'"
                autocomplete="current-password"
                placeholder="输入登录密码"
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

          <AppButton type="submit" variant="primary" block :loading="submitting">登录账号</AppButton>
        </form>

        <div class="row row--between">
          <AppButton v-if="canRegister" variant="ghost" size="sm" @click="router.push('/register')">
            注册新账号
          </AppButton>
          <span v-else-if="registerClosed" class="faint">本站已关闭注册</span>
          <!-- 状态未知时留一个空占位，只为把右边的「使用取件码」顶在原处。 -->
          <span v-else aria-hidden="true" />
          <AppButton variant="ghost" size="sm" @click="router.push('/pickup')">使用取件码</AppButton>
        </div>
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
  width: min(420px, 100%);
  /* 入场：卡片浮入 → 标识放大跟上 → 字段与底部按钮依次落位 */
  animation: enter-page 0.44s cubic-bezier(0.2, 0.9, 0.25, 1) both;
}

.auth__head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: var(--sp-5) var(--sp-5) 0;
}

.auth__mark {
  width: 36px;
  height: 36px;
  flex: none;
  display: block;
  animation: enter-mark 0.5s cubic-bezier(0.34, 1.32, 0.64, 1) both;
  animation-delay: 0.1s;
}

.auth__panel form > *,
.auth__panel .card__body > .row {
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

.auth__panel .card__body > .row {
  animation-delay: 0.42s;
}

@media (prefers-reduced-motion: reduce) {
  .auth__panel,
  .auth__mark,
  .auth__panel form > *,
  .auth__panel .card__body > .row {
    animation: none;
  }
}
</style>
