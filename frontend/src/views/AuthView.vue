<template>
  <div style="min-height: 100vh; display: grid; place-items: center; padding: var(--sp-5)">
    <div class="card card--pad" style="width: 100%; max-width: 420px">
      <div class="row--between" style="margin-bottom: var(--sp-4)">
        <div class="row">
          <div class="brand__logo"><i class="ri-cloud-line"></i></div>
          <div>
            <h2 style="margin: 0; font-size: var(--fs-lg)">{{ session.setup?.siteName || 'XiaoyuPostHub' }}</h2>
            <p class="muted" style="margin: 0; font-size: var(--fs-xs)">加密网盘与邮箱工作台</p>
          </div>
        </div>
        <button class="btn btn--ghost btn--icon" type="button" @click="toggleTheme">
          <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
        </button>
      </div>

      <div class="row" style="margin-bottom: var(--sp-4); background: var(--c-surface-sunken); padding: 4px; border-radius: var(--r-md)">
        <button
          type="button"
          class="btn btn--sm"
          :class="{ 'btn--primary': tab === 'login', 'btn--ghost': tab !== 'login' }"
          style="flex: 1"
          @click="tab = 'login'"
        >
          登录
        </button>
        <button
          v-if="session.setup?.registerMode !== 'closed'"
          type="button"
          class="btn btn--sm"
          :class="{ 'btn--primary': tab === 'register', 'btn--ghost': tab !== 'register' }"
          style="flex: 1"
          @click="tab = 'register'"
        >
          注册
        </button>
        <button
          type="button"
          class="btn btn--sm"
          :class="{ 'btn--primary': tab === 'pickup', 'btn--ghost': tab !== 'pickup' }"
          style="flex: 1"
          @click="tab = 'pickup'"
        >
          取件码
        </button>
      </div>

      <form v-if="tab === 'login'" class="stack" @submit.prevent="doLogin">
        <div class="field">
          <label class="field__label">账号</label>
          <input v-model="loginForm.account" class="input" autocomplete="username" required placeholder="输入账号" />
        </div>
        <div class="field">
          <label class="field__label">密码</label>
          <input v-model="loginForm.password" class="input" type="password" autocomplete="current-password" required placeholder="输入密码" />
        </div>
        <button class="btn btn--primary" type="submit" :disabled="busy" style="height: 40px">
          {{ busy ? '登录中...' : '登录' }}
        </button>
      </form>

      <form v-else-if="tab === 'register'" class="stack" @submit.prevent="doRegister">
        <div class="field">
          <label class="field__label">账号（3~40 位字母/数字/._-）</label>
          <input v-model="regForm.account" class="input" required />
        </div>
        <div class="field">
          <label class="field__label">显示昵称</label>
          <input v-model="regForm.displayName" class="input" />
        </div>
        <div class="field">
          <label class="field__label">密码（至少 8 位）</label>
          <input v-model="regForm.password" class="input" type="password" minlength="8" required />
        </div>
        <div v-if="session.setup?.registerMode === 'invite'" class="field">
          <label class="field__label">邀请码</label>
          <input v-model="regForm.inviteCode" class="input mono" required placeholder="XPH-..." />
        </div>
        <button class="btn btn--primary" type="submit" :disabled="busy" style="height: 40px">
          {{ busy ? '注册中...' : '创建账号并登录' }}
        </button>
      </form>

      <form v-else class="stack" @submit.prevent="doPickup">
        <div class="field">
          <label class="field__label">6 位数字取件码</label>
          <input v-model="pickupCode" class="input mono" maxlength="6" required placeholder="例如 123456" style="text-align: center; font-size: var(--fs-lg); letter-spacing: 4px" />
        </div>
        <button class="btn btn--primary" type="submit" style="height: 40px">立即提取分享文件</button>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { refreshSession, session, toggleTheme } from '../stores/session'
import { toast } from '../stores/toast'

const route = useRoute()
const router = useRouter()
const tab = ref<'login' | 'register' | 'pickup'>(route.path === '/register' ? 'register' : 'login')
const busy = ref(false)
const pickupCode = ref('')

const loginForm = reactive({ account: '', password: '' })
const regForm = reactive({ account: '', displayName: '', password: '', inviteCode: '' })

async function doLogin() {
  busy.value = true
  try {
    await api.post('/api/auth/login', loginForm)
    await refreshSession()
    const next = (route.query.redirect as string) || '/files'
    await router.push(next)
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '登录失败')
  } finally {
    busy.value = false
  }
}

async function doRegister() {
  busy.value = true
  try {
    await api.post('/api/auth/register', regForm)
    await refreshSession()
    toast.success('注册成功')
    await router.push('/files')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '注册失败')
  } finally {
    busy.value = false
  }
}

async function doPickup() {
  const code = pickupCode.value.trim()
  if (!code) return
  await router.push(`/p/${encodeURIComponent(code)}`)
}
</script>
