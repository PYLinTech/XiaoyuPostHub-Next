<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '@/api/client'
import type { DBStats } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { formatBytes } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { toggleDrawer } from '@/stores/shell'
import { useToasts } from '@/stores/toast'

type DbAction = 'checkpoint' | 'integrity' | 'analyze' | 'vacuum'

const toasts = useToasts()
const gate = createRequestGate()

const dbStats = ref<DBStats | null>(null)
const loading = ref(false)
const busyAction = ref<DbAction | null>(null)
const dbBusy = computed(() => busyAction.value !== null)
const integrityResults = ref<string[]>([])
const vacuumConfirmOpen = ref(false)

async function loadDbStats(): Promise<void> {
  const token = gate.next()
  loading.value = true
  try {
    const res = await api.get<DBStats>('/api/admin/database/stats')
    if (!gate.isLatest(token)) return
    dbStats.value = res
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('admin.db.stats', err)
    toasts.error('读取数据库状态失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

async function copyDbPath(): Promise<void> {
  if (!dbStats.value?.path) return
  await copyWithToast(dbStats.value.path, '数据库路径已复制', toasts)
}

async function runDbAction(action: DbAction): Promise<void> {
  if (dbBusy.value) return
  busyAction.value = action
  try {
    if (action === 'checkpoint') {
      await api.post('/api/admin/database/checkpoint')
      toasts.success('WAL 检查点已完成')
    } else if (action === 'integrity') {
      const res = await api.post<{ results: string[] }>('/api/admin/database/integrity')
      const lines = Array.isArray(res.results) ? res.results : []
      integrityResults.value = lines
      const passed = lines.length === 1 && lines[0].trim().toLowerCase() === 'ok'
      if (passed) {
        toasts.success('完整性检查通过')
      } else if (lines.length === 0) {
        toasts.error('完整性检查未返回有效结果')
      } else {
        toasts.error('完整性检查发现异常', '请查看下方完整性检查输出')
      }
    } else if (action === 'analyze') {
      await api.post('/api/admin/database/optimize', { vacuum: false })
      toasts.success('统计优化 (ANALYZE) 已完成')
    } else {
      await api.post('/api/admin/database/optimize', { vacuum: true })
      vacuumConfirmOpen.value = false
      toasts.success('压缩清理 (VACUUM) 已完成')
    }
    void loadDbStats()
  } catch (err) {
    logError('admin.db.action', err)
    toasts.error('数据库维护操作失败', describeError(err))
  } finally {
    busyAction.value = null
  }
}

onMounted(() => {
  void loadDbStats()
})

onBeforeUnmount(() => {
  gate.next()
})

const scrollEl = ref<HTMLElement | null>(null)
const scrollHandlers = useOverlayScroll(scrollEl, 'y')
</script>

<template>
  <div class="ac-page ac-page--canvas">
    <header class="ac-topbar">
      <div class="ac-topbar__left">
        <button type="button" class="ac-burger" aria-label="打开导航" @click="toggleDrawer">
          <AppIcon name="menu" :size="18" />
        </button>

        <h1 class="ac-topbar__title">数据库维护</h1>
      </div>

      <div class="ac-topbar__right">
        <button type="button" class="ac-iconbtn" title="刷新" aria-label="刷新" @click="loadDbStats">
          <AppIcon name="refresh" :size="16" :class="{ 'ac-spin': loading }" />
        </button>
      </div>
    </header>

    <section class="ac-stage ovscroll-layer ovscroll-layer--y">
      <div ref="scrollEl" class="ac-scroll ovscroll">
        <div class="ac-container">
          <div class="ac-kpis ac-kpis--4">
            <div class="ac-kpi">
              <span class="ac-kpi__icon">
                <AppIcon name="database" :size="18" />
              </span>
              <div class="ac-kpi__body">
                <span class="ac-kpi__label">主库体积</span>
                <span class="ac-kpi__val">{{ dbStats ? formatBytes(dbStats.sizeBytes) : '—' }}</span>
              </div>
            </div>
            <div class="ac-kpi">
              <span class="ac-kpi__icon ac-kpi__icon--success">
                <AppIcon name="activity" :size="18" />
              </span>
              <div class="ac-kpi__body">
                <span class="ac-kpi__label">WAL 日志</span>
                <span class="ac-kpi__val">{{ dbStats ? formatBytes(dbStats.walBytes) : '—' }}</span>
              </div>
            </div>
            <div class="ac-kpi">
              <span class="ac-kpi__icon">
                <AppIcon name="hardDrive" :size="18" />
              </span>
              <div class="ac-kpi__body">
                <span class="ac-kpi__label">SHM 共享索引</span>
                <span class="ac-kpi__val">{{ dbStats ? formatBytes(dbStats.shmBytes) : '—' }}</span>
              </div>
            </div>
            <div class="ac-kpi">
              <span class="ac-kpi__icon ac-kpi__icon--warn">
                <AppIcon name="list" :size="18" />
              </span>
              <div class="ac-kpi__body">
                <span class="ac-kpi__label">页大小 / 总页数</span>
                <span class="ac-kpi__val">
                  {{ dbStats ? `${dbStats.pageSize} B` : '—' }}
                </span>
                <span v-if="dbStats" class="ac-kpi__sub">{{ dbStats.pageCount }} 页</span>
              </div>
            </div>
          </div>

          <section v-if="dbStats" class="ac-section">
            <div class="ac-panel db-path-bar">
              <span class="faint db-path-bar__label">SQLite 文件路径</span>
              <code class="mono truncate db-path-bar__val">{{ dbStats.path }}</code>
              <AppButton size="sm" variant="ghost" icon="copy" @click="copyDbPath">复制路径</AppButton>
            </div>
          </section>

          <section class="ac-section">
            <div class="ac-section__head">
              <h2 class="ac-section__title">例行维护操作</h2>
            </div>

            <div class="ac-panel">
              <div class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <span class="ac-setting-row__label">合并写入日志（WAL 检查点）</span>
                  <span class="ac-setting-row__desc">将 WAL 增量日志刷盘写入主库并截断事务日志</span>
                </div>
                <div class="ac-setting-row__ctrl">
                  <AppButton
                    size="sm"
                    :loading="busyAction === 'checkpoint'"
                    :disabled="dbBusy"
                    @click="runDbAction('checkpoint')"
                  >
                    执行检查点
                  </AppButton>
                </div>
              </div>

              <div class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <span class="ac-setting-row__label">数据库完整性检查</span>
                  <span class="ac-setting-row__desc">校验所有数据表、外键及索引页的物理完整性</span>
                </div>
                <div class="ac-setting-row__ctrl">
                  <AppButton
                    size="sm"
                    :loading="busyAction === 'integrity'"
                    :disabled="dbBusy"
                    @click="runDbAction('integrity')"
                  >
                    校验完整性
                  </AppButton>
                </div>
              </div>

              <div class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <span class="ac-setting-row__label">索引与查询优化（ANALYZE）</span>
                  <span class="ac-setting-row__desc">刷新查询规划器所需的索引基数统计</span>
                </div>
                <div class="ac-setting-row__ctrl">
                  <AppButton
                    size="sm"
                    :loading="busyAction === 'analyze'"
                    :disabled="dbBusy"
                    @click="runDbAction('analyze')"
                  >
                    重建统计
                  </AppButton>
                </div>
              </div>

              <div class="ac-setting-row">
                <div class="ac-setting-row__info">
                  <span class="ac-setting-row__label">全库空间回收（VACUUM）</span>
                  <span class="ac-setting-row__desc">整理碎片并回收空闲页，执行期间将短暂阻塞写入</span>
                </div>
                <div class="ac-setting-row__ctrl">
                  <AppButton
                    size="sm"
                    variant="danger"
                    :loading="busyAction === 'vacuum'"
                    :disabled="dbBusy"
                    @click="vacuumConfirmOpen = true"
                  >
                    回收压缩
                  </AppButton>
                </div>
              </div>
            </div>
          </section>

          <section v-if="integrityResults.length > 0" class="ac-section">
            <div class="ac-panel db-results">
              <div class="ac-panel__head">
                <h3 class="ac-panel__title">完整性检查输出</h3>
                <span
                  class="ac-status-pill"
                  :class="
                    integrityResults.length === 1 && integrityResults[0].trim().toLowerCase() === 'ok'
                      ? 'ac-status-pill--success'
                      : 'ac-status-pill--danger'
                  "
                >
                  {{
                    integrityResults.length === 1 && integrityResults[0].trim().toLowerCase() === 'ok'
                      ? '检查通过'
                      : '发现异常'
                  }}
                </span>
              </div>
              <div class="db-results__body mono">
                <div v-for="(line, i) in integrityResults" :key="i">{{ line }}</div>
              </div>
            </div>
          </section>
        </div>
      </div>

      <OverlayScrollTrack :scroll="scrollHandlers" />
    </section>

    <ConfirmDialog
      :open="vacuumConfirmOpen"
      title="压缩数据库 (VACUUM)"
      message="确定压缩数据库吗？"
      detail="将重建数据库文件以回收空闲页，期间短暂阻塞写入。"
      confirm-text="压缩数据库"
      danger
      :busy="busyAction === 'vacuum'"
      @close="vacuumConfirmOpen = false"
      @confirm="runDbAction('vacuum')"
    />
  </div>
</template>

<style scoped>
.db-path-bar {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 10px var(--sp-4);
  font-size: var(--fs-xs);
}

.db-path-bar__label {
  flex: none;
  white-space: nowrap;
}

.db-path-bar__val {
  flex: 1;
  min-width: 0;
  color: var(--c-text);
}

@media (max-width: 520px) {
  .db-path-bar {
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
}

.db-results__body {
  padding: var(--sp-3) var(--sp-4);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
</style>
