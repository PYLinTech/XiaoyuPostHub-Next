<template>
  <div class="flex min-h-screen items-center justify-center bg-gray-50 p-4 dark:bg-gray-950">
    <div class="w-full max-w-lg rounded-2xl border border-gray-200 bg-white p-6 shadow-sm dark:border-gray-800 dark:bg-gray-900 sm:p-8">
      <div class="mb-6 flex items-center gap-3.5">
        <img :src="logoUrl" alt="Logo" class="h-10 w-10" />
        <div>
          <h1 class="text-xl font-bold text-gray-900 dark:text-white">初始化 XiaoyuPostHub v2</h1>
          <p class="text-xs text-gray-500 dark:text-gray-400">创建首个系统管理员账号并配置站点运行模式</p>
        </div>
      </div>

      <FwbAlert v-if="errorMsg" type="danger" class="mb-4">{{ errorMsg }}</FwbAlert>

      <form class="space-y-4" @submit.prevent="submit">
        <FwbInput v-model="form.siteName" label="站点名称" placeholder="XiaoyuPostHub" required />
        <FwbSelect v-model="form.systemMode" label="功能模式" :options="modeOptions" />

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <FwbInput v-model="form.account" label="管理员账号" placeholder="admin" required />
          <FwbInput v-model="form.displayName" label="显示昵称" placeholder="系统管理员" />
        </div>

        <FwbInput v-model="form.password" label="管理员密码（至少 8 位）" type="password" minlength="8" required placeholder="请输入强密码" />

        <FwbButton color="blue" size="lg" class="w-full justify-center" type="submit" :loading="submitting" :disabled="submitting">
          完成初始化并配置存储池
        </FwbButton>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { FwbAlert, FwbButton, FwbInput, FwbSelect } from 'flowbite-vue'
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import logoUrl from '../assets/logo.svg'
import { refreshSession } from '../stores/session'
import { toast } from '../stores/toast'

const router = useRouter()
const submitting = ref(false)
const errorMsg = ref('')

const modeOptions = [
  { name: '网盘 + 域名收信邮箱（完整模式）', value: 'both' },
  { name: '仅加密网盘与文件分发', value: 'files_only' },
]

const form = reactive({
  siteName: 'XiaoyuPostHub',
  systemMode: 'both',
  account: 'admin',
  displayName: '系统管理员',
  password: '',
})

async function submit() {
  submitting.value = true
  errorMsg.value = ''
  try {
    await api.post('/api/setup', form)
    await refreshSession()
    toast.success('系统已初始化，请先创建至少一个可用存储池')
    await router.push('/admin/storages')
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : '初始化失败'
  } finally {
    submitting.value = false
  }
}
</script>
