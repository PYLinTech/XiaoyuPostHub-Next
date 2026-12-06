<template>
  <div style="min-height: 100vh; display: grid; place-items: center; padding: var(--sp-5)">
    <div class="card card--pad" style="width: 100%; max-width: 480px">
      <div class="row" style="margin-bottom: var(--sp-4)">
        <div class="brand__logo"><i class="ri-cloud-line"></i></div>
        <div>
          <h2 style="margin: 0; font-size: var(--fs-xl)">初始化 XiaoyuPostHub v2</h2>
          <p class="muted" style="margin: 2px 0 0; font-size: var(--fs-sm)">创建首个系统管理员账号并设置运行模式</p>
        </div>
      </div>

      <form class="stack" @submit.prevent="submit">
        <div class="field">
          <label class="field__label">站点名称</label>
          <input v-model="form.siteName" class="input" required placeholder="XiaoyuPostHub" />
        </div>

        <div class="field">
          <label class="field__label">功能模式</label>
          <select v-model="form.systemMode" class="select">
            <option value="both">网盘 + 域名收信邮箱（完整模式）</option>
            <option value="files_only">仅加密网盘与文件分发</option>
          </select>
        </div>

        <div class="grid-2">
          <div class="field">
            <label class="field__label">管理员账号</label>
            <input v-model="form.account" class="input" required placeholder="admin" />
          </div>
          <div class="field">
            <label class="field__label">显示昵称</label>
            <input v-model="form.displayName" class="input" placeholder="管理员" />
          </div>
        </div>

        <div class="field">
          <label class="field__label">管理员密码（至少 8 位）</label>
          <input v-model="form.password" class="input" type="password" required minlength="8" placeholder="请输入强密码" />
        </div>

        <button class="btn btn--primary" type="submit" :disabled="submitting" style="height: 40px; margin-top: 4px">
          {{ submitting ? '正在初始化...' : '完成初始化并进入存储池配置' }}
        </button>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import { refreshSession } from '../stores/session'
import { toast } from '../stores/toast'

const router = useRouter()
const submitting = ref(false)
const form = reactive({
  siteName: 'XiaoyuPostHub',
  systemMode: 'both',
  account: 'admin',
  displayName: '系统管理员',
  password: '',
})

async function submit() {
  submitting.value = true
  try {
    await api.post('/api/setup', form)
    await refreshSession()
    toast.success('系统已初始化，请先创建至少一个可用存储池')
    await router.push('/admin/storages')
  } catch (e) {
    toast.error(e instanceof Error ? e.message : '初始化失败')
  } finally {
    submitting.value = false
  }
}
</script>
