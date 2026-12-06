<template>
  <div v-if="transferState.items.length > 0" class="transfer-dock">
    <div class="row--between" style="padding: 10px 14px; border-bottom: 1px solid var(--c-border-line); background: var(--c-surface-2)">
      <div class="row">
        <i class="ri-arrow-up-down-line" style="color: var(--c-accent)"></i>
        <strong style="font-size: var(--fs-sm)">传输队列 ({{ transferState.items.length }})</strong>
      </div>
      <div class="row">
        <button class="btn btn--ghost btn--sm" type="button" @click="clearCompletedTransfers">清理</button>
        <button class="btn btn--ghost btn--icon" type="button" @click="transferState.collapsed = !transferState.collapsed">
          <i :class="transferState.collapsed ? 'ri-arrow-up-s-line' : 'ri-arrow-down-s-line'"></i>
        </button>
      </div>
    </div>

    <div v-if="!transferState.collapsed" style="max-height: 260px; overflow-y: auto">
      <div
        v-for="item in transferState.items"
        :key="item.id"
        style="padding: 10px 14px; border-bottom: 1px solid var(--c-border-line)"
      >
        <div class="row--between">
          <div class="row truncate" style="min-width: 0">
            <i :class="item.direction === 'upload' ? 'ri-upload-cloud-2-line' : 'ri-download-cloud-2-line'" style="color: var(--c-accent)"></i>
            <span class="truncate" style="font-size: var(--fs-sm); font-weight: 500">{{ item.name }}</span>
          </div>
          <button
            v-if="item.state === 'running'"
            class="btn btn--ghost btn--sm"
            type="button"
            @click="cancelTransfer(item.id)"
          >
            取消
          </button>
        </div>
        <div class="progress" style="margin: 6px 0 4px">
          <div
            class="progress__bar"
            :class="{ 'progress__bar--danger': item.state === 'error' }"
            :style="{ width: pct(item) + '%' }"
          ></div>
        </div>
        <div class="row--between muted" style="font-size: 11px">
          <span>{{ item.detail || item.state }}</span>
          <span>{{ formatBytes(item.loaded) }} / {{ formatBytes(item.size) }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { cancelTransfer, clearCompletedTransfers, transferState, type TransferItem } from '../stores/transfers'
import { formatBytes } from '../utils/format'

function pct(item: TransferItem): number {
  if (item.size <= 0) return item.state === 'done' ? 100 : 0
  return Math.min(100, Math.round((item.loaded / item.size) * 100))
}
</script>
