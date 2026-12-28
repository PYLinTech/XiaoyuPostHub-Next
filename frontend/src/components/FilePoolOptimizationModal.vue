<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import AppButton from '@/components/ui/AppButton.vue'
import AppModal from '@/components/ui/AppModal.vue'
import { createRequestGate, describeError } from '@/lib/async'
import { formatBytes } from '@/lib/format'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: []; changed: [] }>()

interface MigrationStatus {
  running: boolean
  finished: boolean
  moved: number
  failed: number
  pendingCleanup: number
  error?: string
}

interface PendingMigration {
  checksum: string
  objectKey: string
  storageName: string
  sizeWire: number
}

interface PendingFolder {
  storageId: string
  storageName: string
  path: string
}

interface EmptyFolderPlan {
  items: PendingFolder[]
  more: boolean
  errors: string[] | null
}

interface FolderCleanupResult {
  removed: number
  skipped: number
  errors: string[] | null
}

const migrationEndpoint = '/api/admin/files/object-migration'
const foldersEndpoint = '/api/admin/files/empty-folders'
const tab = ref<'migration' | 'cleanup'>('migration')
const migration = ref<MigrationStatus | null>(null)
const pendingMigrations = ref<PendingMigration[]>([])
const migrationPages = ref([''])
const nextPage = ref('')
const plan = ref<EmptyFolderPlan | null>(null)
const cleanupResult = ref<FolderCleanupResult | null>(null)
const migrationLoading = ref(false)
const foldersLoading = ref(false)
const busy = ref(false)
const migrationError = ref('')
const foldersError = ref('')
const migrationGate = createRequestGate()
const foldersGate = createRequestGate()
let pollTimer: number | undefined

function scheduleMigrationPoll(): void {
  window.clearTimeout(pollTimer)
  if (props.open && tab.value === 'migration' && (migration.value?.running || migration.value?.pendingCleanup)) {
    pollTimer = window.setTimeout(() => void refreshMigration(), migration.value.running ? 1800 : 12000)
  }
}

async function refreshMigration(pages = migrationPages.value, showLoading = false): Promise<void> {
  const token = migrationGate.next()
  if (showLoading) migrationLoading.value = true
  window.clearTimeout(pollTimer)
  try {
    const query = new URLSearchParams({ after: pages.at(-1) ?? '' })
    const [status, pending] = await Promise.all([
      api.get<MigrationStatus>(migrationEndpoint),
      api.get<{ items: PendingMigration[]; next: string }>(migrationEndpoint + '/pending?' + query),
    ])
    if (!migrationGate.isLatest(token)) return
    if (migration.value?.running && !status.running) {
      plan.value = null
      emit('changed')
    }
    migration.value = status
    pendingMigrations.value = pending.items
    migrationPages.value = pages
    nextPage.value = pending.next
    migrationError.value = ''
  } catch (err) {
    if (migrationGate.isLatest(token)) migrationError.value = describeError(err)
  } finally {
    if (migrationGate.isLatest(token)) {
      migrationLoading.value = false
      scheduleMigrationPoll()
    }
  }
}

async function refreshFolders(): Promise<void> {
  const token = foldersGate.next()
  foldersLoading.value = true
  foldersError.value = ''
  try {
    const found = await api.get<EmptyFolderPlan>(foldersEndpoint)
    if (foldersGate.isLatest(token)) plan.value = found
  } catch (err) {
    if (foldersGate.isLatest(token)) foldersError.value = describeError(err)
  } finally {
    if (foldersGate.isLatest(token)) foldersLoading.value = false
  }
}

async function startMigration(): Promise<void> {
  if (busy.value || migrationLoading.value || migration.value?.running) return
  busy.value = true
  migrationGate.next()
  window.clearTimeout(pollTimer)
  try {
    migration.value = await api.post<MigrationStatus>(migrationEndpoint)
    plan.value = null
    await refreshMigration([''])
  } catch (err) {
    migrationError.value = describeError(err)
    scheduleMigrationPoll()
  } finally {
    busy.value = false
  }
}

async function cleanFolders(): Promise<void> {
  const items = plan.value?.items
  if (!items?.length || busy.value || foldersLoading.value || foldersError.value) return
  busy.value = true
  try {
    cleanupResult.value = await api.post<FolderCleanupResult>(foldersEndpoint, {
      items: items.map(({ storageId, path }) => ({ storageId, path })),
    })
    await refreshFolders()
  } catch (err) {
    foldersError.value = describeError(err)
  } finally {
    busy.value = false
  }
}

function selectTab(next: typeof tab.value): void {
  tab.value = next
  window.clearTimeout(pollTimer)
  if (next === 'migration') {
    void refreshMigration(migrationPages.value, true)
  } else if (!plan.value) {
    void refreshFolders()
  }
}

watch(() => props.open, (open) => {
  if (open) {
    plan.value = null
    cleanupResult.value = null
    tab.value = 'migration'
    void refreshMigration([''], true)
    return
  }
  clearRequests()
})

function clearRequests(): void {
  window.clearTimeout(pollTimer)
  migrationGate.next()
  foldersGate.next()
  migrationLoading.value = false
  foldersLoading.value = false
}

onBeforeUnmount(clearRequests)
</script>

<template>
  <AppModal :open="open" title="优化文件池" width="lg" :busy="busy" @close="emit('close')">
    <div class="fpo">
      <div class="fpo-nav">
        <AppButton size="sm" :variant="tab === 'migration' ? 'primary' : 'default'"
          :aria-pressed="tab === 'migration'" :disabled="busy" @click="selectTab('migration')">
          迁移旧目录
        </AppButton>
        <AppButton size="sm" :variant="tab === 'cleanup' ? 'primary' : 'default'"
          :aria-pressed="tab === 'cleanup'" :disabled="busy" @click="selectTab('cleanup')">
          清理空文件夹
        </AppButton>
      </div>

      <section v-if="tab === 'migration'" class="fpo-panel" aria-label="待迁移对象">
        <p class="fpo-description">将按年月日存放的物理对象迁移到 <code>objects/</code>。系统会校验新副本并切换数据库记录，之后再清理旧对象。</p>
        <div class="fpo-heading">
          <strong>待迁移对象</strong>
          <AppButton size="sm" icon="refresh" :disabled="busy || migrationLoading"
            @click="refreshMigration([''], true)">刷新列表</AppButton>
        </div>
        <p v-if="migrationError" class="notice notice--warn" role="status">{{ migrationError }}</p>
        <p v-else-if="migrationLoading" class="fpo-empty">正在读取待迁移对象…</p>
        <ul v-else-if="pendingMigrations.length" class="fpo-list">
          <li v-for="item in pendingMigrations" :key="item.checksum" class="fpo-item">
            <div class="fpo-path">
              <code class="mono truncate" :title="item.objectKey">{{ item.objectKey }}</code>
              <span class="fpo-pool">{{ item.storageName }}</span>
            </div>
            <span class="fpo-pool">{{ formatBytes(item.sizeWire) }}</span>
          </li>
        </ul>
        <p v-else class="fpo-empty">暂无待迁移对象</p>

        <div v-if="migrationPages.length > 1 || nextPage" class="fpo-pages">
          <AppButton size="sm" :disabled="busy || migrationLoading || migrationPages.length < 2"
            @click="refreshMigration(migrationPages.slice(0, -1), true)">上一页</AppButton>
          <AppButton size="sm" :disabled="busy || migrationLoading || !nextPage"
            @click="refreshMigration([...migrationPages, nextPage], true)">下一页</AppButton>
        </div>

        <div v-if="migration && (migration.running || migration.finished || migration.pendingCleanup)" class="fpo-result" role="status">
          {{ migration.running ? '正在迁移' : '已结束' }} · 已迁移 {{ migration.moved }} 个 · 失败 {{ migration.failed }} 个
          <div v-if="migration.pendingCleanup">待清理旧对象 {{ migration.pendingCleanup }} 个</div>
          <div v-if="migration.error" class="fpo-error">{{ migration.error }}</div>
        </div>
      </section>

      <section v-else class="fpo-panel" aria-label="待清理空文件夹">
        <p class="fpo-description">清理物理存储池里的空文件夹。系统会在删除前重新检查，已存入文件的目录会跳过。</p>
        <div class="fpo-heading">
          <strong>待清理空文件夹</strong>
          <AppButton size="sm" icon="refresh" :disabled="busy || foldersLoading" @click="refreshFolders">重新扫描</AppButton>
        </div>
        <p v-if="foldersError" class="notice notice--warn" role="status">{{ foldersError }}</p>
        <p v-else-if="foldersLoading" class="fpo-empty">正在扫描存储池…</p>
        <ul v-else-if="plan?.items.length" class="fpo-list">
          <li v-for="item in plan.items" :key="item.storageId + '/' + item.path" class="fpo-item">
            <div class="fpo-path">
              <code class="mono truncate" :title="item.path">{{ item.path }}/</code>
              <span class="fpo-pool">{{ item.storageName }}</span>
            </div>
          </li>
        </ul>
        <p v-else class="fpo-empty">暂无待清理空文件夹</p>
        <p v-if="plan?.more && !foldersLoading" class="fpo-description">还有目录待处理，清理本批后将显示下一批。</p>
        <ul v-if="plan?.errors?.length && !foldersLoading" class="fpo-errors">
          <li v-for="error in plan.errors" :key="error">{{ error }}</li>
        </ul>
        <div v-if="cleanupResult" class="fpo-result" role="status">
          已清理 {{ cleanupResult.removed }} 个 · 跳过 {{ cleanupResult.skipped }} 个
          <ul v-if="cleanupResult.errors?.length" class="fpo-errors">
            <li v-for="error in cleanupResult.errors" :key="error">{{ error }}</li>
          </ul>
        </div>
      </section>
    </div>

    <template #footer>
      <AppButton :disabled="busy" @click="emit('close')">关闭</AppButton>
      <AppButton v-if="tab === 'migration'" variant="primary" :loading="busy"
        :disabled="migrationLoading || Boolean(migrationError) || !migration || migration.running || !pendingMigrations.length"
        @click="startMigration">
        {{ migration?.running ? '正在迁移' : '迁移全部待处理对象' }}
      </AppButton>
      <AppButton v-else variant="primary" :loading="busy"
        :disabled="foldersLoading || Boolean(foldersError) || !plan?.items.length"
        @click="cleanFolders">清理本批空文件夹</AppButton>
    </template>
  </AppModal>
</template>

<style scoped>
.fpo,
.fpo-panel {
  display: grid;
  gap: var(--sp-3);
  min-width: 0;
}

.fpo-nav,
.fpo-pages,
.fpo-heading {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
}

.fpo-heading {
  justify-content: space-between;
}

.fpo-pages {
  justify-content: flex-end;
}

.fpo-description,
.fpo-empty,
.fpo-pool {
  color: var(--c-text-muted);
  font-size: var(--fs-sm);
}

.fpo-list {
  max-height: min(310px, 42vh);
  overflow: auto;
  margin: 0;
  padding: 0;
  list-style: none;
}

.fpo-list,
.fpo-empty,
.fpo-result {
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
}

.fpo-empty,
.fpo-result,
.fpo-item {
  padding: var(--sp-3);
}

.fpo-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

.fpo-item + .fpo-item {
  border-top: 1px solid var(--c-border-line);
}

.fpo-path {
  display: grid;
  min-width: 0;
  gap: var(--sp-1);
}

.fpo-item > .fpo-pool {
  flex: none;
}

.fpo-result {
  font-size: var(--fs-sm);
}

.fpo-errors,
.fpo-error {
  margin: 0;
  color: var(--c-danger);
  font-size: var(--fs-sm);
  overflow-wrap: anywhere;
}
</style>
