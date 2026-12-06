<template>
  <div class="flex min-h-screen items-center justify-center bg-gray-50 p-4 dark:bg-gray-950">
    <div class="w-full max-w-md rounded-2xl border border-gray-200 bg-white p-6 shadow-sm dark:border-gray-800 dark:bg-gray-900 sm:p-8">
      <div class="mb-5 flex items-center justify-between">
        <div class="flex items-center gap-3">
          <img :src="logoUrl" alt="Logo" class="h-9 w-9" />
          <div>
            <h1 class="text-lg font-bold text-gray-900 dark:text-white">{{ session.setup?.siteName || 'XiaoyuPostHub' }}</h1>
            <p class="text-xs text-gray-500 dark:text-gray-400">加密网盘与域名邮箱工作台</p>
          </div>
        </div>
        <FwbButton size="sm" color="alternative" @click="toggleTheme">
          <i :class="session.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'"></i>
        </FwbButton>
      </div>

      <FwbTabs v-model="tab" variant="pills" class="mb-4" @update:model-value="errorMsg = ''">
        <FwbTab name="login" title="登录">
          <FwbAlert v-if="errorMsg" type="danger" class="mb-3">{{ errorMsg }}</FwbAlert>
          <form class="space-y-4 pt-2" @submit.prevent="doLogin">
            <FwbInput v-model="loginForm.account" label="账号" autocomplete="username" required placeholder="输入账号" />
            <FwbInput v-model="loginForm.password" label="密码" type="password" autocomplete="current-password" required placeholder="输入密码" />
            <FwbButton color="blue" size="lg" class="w-full justify-center" type="submit" :loading="busy" :disabled="busy">
              登录
            </FwbButton>
          </form>
        </FwbTab>

        <FwbTab v-if="session.setup?.registerMode !== 'closed'" name="register" title="注册">
          <FwbAlert v-if="errorMsg" type="danger" class="mb-3">{{ errorMsg }}</FwbAlert>
          <form class="space-y-3.5 pt-2" @submit.prevent="doRegister">
            <FwbInput v-model="regForm.account" label="账号（3~40 位字母/数字/._-）" required />
            <FwbInput v-model="regForm.displayName" label="显示昵称" />
            <FwbInput v-model="regForm.password" label="密码（至少 8 位）" type="password" minlength="8" required />
            <FwbInput v-if="session.setup?.registerMode === 'invite'" v-model="regForm.inviteCode" label="邀请码" required placeholder="XPH-..." />
            <FwbButton color="blue" size="lg" class="w-full justify-center" type="submit" :loading="busy" :disabled="busy">
              创建账号并登录
            </FwbButton>
          </form>
        </FwbTab>

        <FwbTab name="pickup" title="取件码">
          <form class="space-y-4 pt-2" @submit.prevent="doPickup">
            <FwbInput
              v-model="pickupCode"
              label="6 位数字取件码"
              maxlength="6"
              input-class="text-center font-mono text-lg tracking-[0.4em]"
              placeholder="123456"
              required
            />
            <FwbButton color="blue" size="lg" class="w-full justify-center" type="submit">
              立即提取分享文件
            </FwbButton>
          </form>
        </FwbTab>
      </FwbTabs>
    </div>
  </div>
</template>

<script setup lang="ts">
import { FwbAlert, FwbButton, FwbInput, FwbTab, FwbTabs } from 'flowbite-vue'
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import logoUrl from '../assets/logo.svg'
import { refreshSession, session, toggleTheme } from '../stores/session'
import { toast } from '../stores/toast'

const route = useRoute()
const router = useRouter()
const tab = ref(route.path === '/register' ? 'register' : 'login')
const busy = ref(false)
const errorMsg = ref('')
const pickupCode = ref('')

const loginForm = reactive({ account: '', password: '' })
const regForm = reactive({ account: '', displayName: '', password: '', inviteCode: '' })

async function doLogin() {
  busy.value = true
  errorMsg.value = ''
  try {
    await api.post('/api/auth/login', loginForm)
    await refreshSession()
    const next = (route.query.redirect as string) || '/files'
    await router.push(next)
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : '登录失败'
  } finally {
    busy.value = false
  }
}

async function doRegister() {
  busy.value = true
  errorMsg.value = ''
  try {
    await api.post('/api/auth/register', regForm)
    await refreshSession()
    toast.success('注册成功')
    await router.push('/files')
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : '注册失败'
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
