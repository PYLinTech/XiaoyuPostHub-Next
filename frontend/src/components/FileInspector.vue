<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '@/api/client'
import { Perm, type FileObjectMeta, type NodeStatResult, type UserNode } from '@/api/types'
import AppButton from '@/components/ui/AppButton.vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import OverlayScrollTrack from '@/components/ui/OverlayScrollTrack.vue'
import { copyWithToast, createRequestGate, describeError, logError } from '@/lib/async'
import { baseName, formatBytes, formatTime } from '@/lib/format'
import { useOverlayScroll } from '@/lib/overlayScroll'
import { useSession } from '@/stores/session'
import { useToasts } from '@/stores/toast'

const props = defineProps<{
  open: boolean
  node: UserNode | null
  currentPath: string
  folderStats: { files: number; folders: number; bytes: number }
}>()

const emit = defineEmits<{
  close: []
  preview: [node: UserNode]
  download: [node: UserNode]
  share: [node: UserNode]
  directLink: [node: UserNode]
  rename: [node: UserNode]
  move: [node: UserNode]
  delete: [node: UserNode]
  blacklisted: []
}>()

const session = useSession()
const toasts = useToasts()
const gate = createRequestGate()

const canPreview = computed(() => session.can(Perm.Preview))
const canDownload = computed(() => session.can(Perm.Download))
const canShare = computed(() => session.can(Perm.Share))
const canDirectLink = computed(() => session.directLinksEnabled.value && session.can(Perm.DirectLink))
const canManage = computed(() => session.can(Perm.ManageOwnNodes))
const canAdminFiles = computed(() => session.can(Perm.AdminFiles))

const loading = ref(false)
const statNode = ref<UserNode | null>(null)
const statFile = ref<FileObjectMeta | null>(null)
const blacklistConfirmOpen = ref(false)
const blacklistBusy = ref(false)

const displayNode = computed(() => statNode.value ?? props.node)
const currentFolderTitle = computed(() =>
  props.currentPath === '/' ? '全部文件' : baseName(props.currentPath) || '全部文件',
)

const fileStatusInfo = computed(() => {
  const status = statFile.value?.status
  if (status === 1) return { label: '正常', cls: 'badge--success' }
  if (status === 2) return { label: '已停用', cls: 'badge--danger' }
  if (status === 3) return { label: '系统回收站', cls: 'badge--warn' }
  if (status === 4) return { label: '已删除', cls: 'badge--danger' }
  if (status === 0) return { label: '上传中', cls: 'badge--warn' }
  return null
})

async function loadStat(target: UserNode): Promise<void> {
  const token = gate.next()
  loading.value = true
  statNode.value = target
  statFile.value = null
  try {
    const res = await api.get<NodeStatResult>(
      `/api/fs/stat?path=${encodeURIComponent(target.path)}`,
    )
    if (!gate.isLatest(token)) return
    statNode.value = res.node
    statFile.value = res.file ?? null
  } catch (err) {
    if (!gate.isLatest(token)) return
    logError('inspector.stat', err)
    toasts.error('读取详情失败', describeError(err))
  } finally {
    if (gate.isLatest(token)) {
      loading.value = false
    }
  }
}

watch(
  () => [props.open, props.node?.path] as const,
  ([open, path]) => {
    blacklistConfirmOpen.value = false
    if (open && props.node && path) {
      void loadStat(props.node)
    } else {
      gate.next()
      statNode.value = null
      statFile.value = null
      loading.value = false
    }
  },
  { immediate: true },
)

async function copyChecksum(checksum: string): Promise<void> {
  await copyWithToast(checksum, '校验和已复制', toasts)
}

async function doBlacklist(): Promise<void> {
  const checksum = statFile.value?.checksum
  if (!checksum || blacklistBusy.value) return
  blacklistBusy.value = true
  try {
    await api.patch(`/api/admin/files/${encodeURIComponent(checksum)}/status`, {
      status: 2,
      reason: '管理员在文件详情中停用',
    })
    toasts.success('已停用该内容对象')
    if (statFile.value) {
      statFile.value = { ...statFile.value, status: 2 }
    }
    blacklistConfirmOpen.value = false
    emit('blacklisted')
  } catch (err) {
    logError('admin.file.status', err)
    toasts.error('停用失败', describeError(err))
  } finally {
    blacklistBusy.value = false
  }
}

const bodyEl = ref<HTMLElement | null>(null)
const bodyScroll = useOverlayScroll(bodyEl, 'y')

onBeforeUnmount(() => {
  gate.next()
})
</script>

<template>
  <Transition name="inspector-scrim">
    <button
      v-if="open"
      type="button"
      class="inspector__scrim"
      aria-label="关闭详情栏"
      @click="emit('close')"
    />
  </Transition>

  <Transition name="inspector-drawer">
    <aside v-if="open" class="inspector" aria-label="详细信息">
      <header class="inspector__head">
        <span class="inspector__head-title">{{ node ? '项目详情' : '目录概览' }}</span>
        <button
          type="button"
          class="inspector__close"
          aria-label="关闭"
          @click="emit('close')"
        >
          <AppIcon name="close" :size="16" />
        </button>
      </header>

      <div class="inspector__bodywrap ovscroll-layer ovscroll-layer--y">
        <div ref="bodyEl" class="inspector__body ovscroll">
          <template v-if="displayNode">
            <div class="inspector__hero">
              <div class="inspector__icon-box">
                <FileKindIcon
                  :name="displayNode.name"
                  :is-folder="displayNode.nodeType === 1"
                  :size="36"
                />
              </div>
              <p class="inspector__name">{{ displayNode.name }}</p>
              <p class="inspector__subtitle">
                {{
                  displayNode.nodeType === 1
                    ? '文件夹'
                    : formatBytes(displayNode.size)
                }}
              </p>
            </div>

            <div class="inspector__actions">
              <AppButton
                v-if="displayNode.nodeType === 0 && canPreview"
                size="sm"
                icon="eye"
                @click="emit('preview', displayNode)"
              >
                预览
              </AppButton>
              <AppButton
                v-if="displayNode.nodeType === 0 && canDownload"
                size="sm"
                icon="download"
                @click="emit('download', displayNode)"
              >
                下载
              </AppButton>
              <AppButton
                v-if="canShare"
                size="sm"
                icon="share"
                @click="emit('share', displayNode)"
              >
                分享
              </AppButton>
              <AppButton
                v-if="displayNode.nodeType === 0 && canDirectLink"
                size="sm"
                icon="link"
                @click="emit('directLink', displayNode)"
              >
                生成直链
              </AppButton>
              <AppButton
                v-if="canManage"
                size="sm"
                icon="edit"
                @click="emit('rename', displayNode)"
              >
                重命名
              </AppButton>
              <AppButton
                v-if="canManage"
                size="sm"
                icon="move"
                @click="emit('move', displayNode)"
              >
                移动
              </AppButton>
              <AppButton
                v-if="canManage"
                size="sm"
                variant="danger"
                icon="trash"
                @click="emit('delete', displayNode)"
              >
                删除
              </AppButton>
            </div>

            <div class="inspector__divider" />

            <div v-if="loading" class="inspector__loading">
              <span class="spinner" />
              <span class="faint">正在读取详情…</span>
            </div>

            <dl v-else class="kv inspector__kv">
              <dt>所在路径</dt>
              <dd><code class="mono">{{ displayNode.path }}</code></dd>

              <dt>类型</dt>
              <dd>{{ displayNode.nodeType === 1 ? '文件夹' : '文件' }}</dd>

              <dt v-if="displayNode.nodeType === 0">大小</dt>
              <dd v-if="displayNode.nodeType === 0">{{ formatBytes(displayNode.size) }}</dd>

              <dt>修改时间</dt>
              <dd>{{ formatTime(displayNode.mtime) }}</dd>

              <dt>创建时间</dt>
              <dd>{{ formatTime(displayNode.createdAt) }}</dd>

              <template v-if="statFile">
                <dt>SHA-256</dt>
                <dd class="inspector__hash">
                  <code class="mono">{{ statFile.checksum }}</code>
                  <button
                    type="button"
                    class="inspector__copy"
                    title="复制校验和"
                    aria-label="复制校验和"
                    @click="copyChecksum(statFile.checksum)"
                  >
                    <AppIcon name="copy" :size="14" />
                  </button>
                </dd>

                <dt>存储池</dt>
                <dd><code class="mono">{{ statFile.storageId }}</code></dd>

                <dt>对象状态</dt>
                <dd>
                  <span v-if="fileStatusInfo" class="badge" :class="fileStatusInfo.cls">
                    {{ fileStatusInfo.label }}
                  </span>
                </dd>
              </template>
            </dl>

            <div
              v-if="canAdminFiles && statFile && statFile.status === 1"
              class="inspector__admin"
            >
              <AppButton
                size="sm"
                variant="danger"
                icon="shield"
                block
                @click="blacklistConfirmOpen = true"
              >
                停用该内容对象
              </AppButton>
            </div>
          </template>

          <template v-else>
            <div class="inspector__hero">
              <div class="inspector__icon-box">
                <FileKindIcon name="" :is-folder="true" :size="36" />
              </div>
              <p class="inspector__name">{{ currentFolderTitle }}</p>
              <p class="inspector__subtitle">当前目录</p>
            </div>

            <div class="inspector__divider" />

            <dl class="kv inspector__kv">
              <dt>目录路径</dt>
              <dd><code class="mono">{{ currentPath }}</code></dd>

              <dt>文件夹数</dt>
              <dd>{{ folderStats.folders }} 个</dd>

              <dt>文件数</dt>
              <dd>{{ folderStats.files }} 个</dd>

              <dt>合计大小</dt>
              <dd>{{ formatBytes(folderStats.bytes) }}</dd>
            </dl>
          </template>
        </div>

        <OverlayScrollTrack :scroll="bodyScroll" />
      </div>

      <ConfirmDialog
        :open="blacklistConfirmOpen"
        title="停用内容对象"
        message="停用后，全站所有引用该哈希的文件将无法下载、预览或分享。"
        confirm-text="停用对象"
        danger
        :busy="blacklistBusy"
        @close="blacklistConfirmOpen = false"
        @confirm="doBlacklist"
      />
    </aside>
  </Transition>
</template>

<style scoped>
.inspector__scrim {
  display: none;
}

.inspector {
  width: 300px;
  flex: none;
  display: flex;
  flex-direction: column;
  min-height: 0;
  background: var(--c-surface);
  border-left: 1px solid var(--c-border);
}

.inspector__head {
  height: 44px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 var(--sp-3) 0 var(--sp-4);
  border-bottom: 1px solid var(--c-border-line);
}

.inspector__head-title {
  font-size: var(--fs-sm);
  font-weight: 620;
  color: var(--c-text);
}

.inspector__close {
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.inspector__close:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.inspector__bodywrap {
  flex: 1;
  min-height: 0;
  display: flex;
}

.inspector__body {
  flex: 1;
  min-width: 0;
  overflow-y: auto;
  padding: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
}

.inspector__hero {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  gap: var(--sp-2);
  padding: var(--sp-2) 0;
}

.inspector__icon-box {
  width: 64px;
  height: 64px;
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  border: 1px solid var(--c-border-line);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.inspector__name {
  font-size: var(--fs-md);
  font-weight: 620;
  color: var(--c-text);
  word-break: break-word;
  line-height: 1.4;
}

.inspector__subtitle {
  font-size: var(--fs-xs);
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
}

.inspector__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-2);
}

.inspector__divider {
  height: 1px;
  background: var(--c-border-line);
}

.inspector__loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) 0;
  font-size: var(--fs-xs);
}

.inspector__kv {
  grid-template-columns: 76px minmax(0, 1fr);
  gap: var(--sp-2) var(--sp-3);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.inspector__hash {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-1);
}

.inspector__hash code {
  flex: 1;
  min-width: 0;
  word-break: break-all;
}

.inspector__copy {
  width: 24px;
  height: 24px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}

.inspector__copy:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.inspector__admin {
  padding-top: var(--sp-2);
}

.inspector-scrim-enter-active,
.inspector-scrim-leave-active {
  transition: opacity 0.18s ease;
}

.inspector-scrim-enter-from,
.inspector-scrim-leave-to {
  opacity: 0;
}

@media (max-width: 960px) {
  .inspector__scrim {
    display: block;
    position: fixed;
    inset: 0;
    z-index: var(--z-scrim);
    background: rgba(16, 24, 40, 0.35);
    border: 0;
    padding: 0;
    cursor: pointer;
  }

  .inspector {
    position: fixed;
    top: 0;
    right: 0;
    bottom: 0;
    z-index: var(--z-drawer);
    width: min(88vw, 320px);
    box-shadow: var(--shadow-lg);
  }

  .inspector-drawer-enter-active,
  .inspector-drawer-leave-active {
    transition: transform 0.2s ease, opacity 0.2s ease;
  }

  .inspector-drawer-enter-from,
  .inspector-drawer-leave-to {
    transform: translateX(100%);
    opacity: 0;
  }
}
</style>
