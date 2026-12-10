<script setup lang="ts" generic="T extends FileBrowserNode">
import { computed } from 'vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import FileKindIcon from '@/components/ui/FileKindIcon.vue'
import { formatBytes, formatRelative, formatTime } from '@/lib/format'

export interface FileBrowserNode {
  path: string
  nodeType: 0 | 1
  name: string
  parentPath: string
  size: number
  mtime: number
}

export type FileBrowserSortKey = 'name' | 'size' | 'mtime'
export type FileBrowserViewMode = 'list' | 'grid'

const props = withDefaults(
  defineProps<{
    items: T[]
    viewMode?: FileBrowserViewMode
    sortKey?: FileBrowserSortKey
    sortAsc?: boolean
    selectable?: boolean
    selectedPaths?: ReadonlySet<string>
    allSelected?: boolean
    someSelected?: boolean
    menuActivePath?: string | null
    showParentPath?: boolean
    collapseActionsOnMobile?: boolean
  }>(),
  {
    viewMode: 'list',
    sortKey: 'name',
    sortAsc: true,
    selectable: false,
    selectedPaths: undefined,
    allSelected: false,
    someSelected: false,
    menuActivePath: null,
    showParentPath: false,
    collapseActionsOnMobile: false,
  },
)

const emit = defineEmits<{
  sort: [key: FileBrowserSortKey]
  toggleAll: []
  toggleCheck: [path: string]
  itemClick: [item: T, event: MouseEvent]
  navigateParent: [parentPath: string]
  itemContextmenu: [item: T, event: MouseEvent]
}>()

const gridFolders = computed(() => props.items.filter((item) => item.nodeType === 1))
const gridFiles = computed(() => props.items.filter((item) => item.nodeType === 0))

function isSelected(path: string): boolean {
  return Boolean(props.selectedPaths?.has(path))
}
</script>

<template>
  <!-- 列表视图 -->
  <div v-if="viewMode === 'list'" class="drive-list-body">
    <div
      class="dhead dgrid"
      :class="{
        'dgrid--no-check': !selectable,
        'dgrid--collapse-actions': collapseActionsOnMobile,
      }"
    >
      <label v-if="selectable" class="dcell dcell--check">
        <input
          type="checkbox"
          :checked="allSelected"
          :indeterminate.prop="someSelected"
          aria-label="全选"
          @change="emit('toggleAll')"
        />
      </label>

      <span class="dcell">
        <button
          type="button"
          class="dsort"
          :class="{ 'dsort--active': sortKey === 'name' }"
          @click="emit('sort', 'name')"
        >
          <span>名称</span>
          <AppIcon
            v-if="sortKey === 'name'"
            :name="sortAsc ? 'ri-arrow-up-s-line' : 'ri-arrow-down-s-line'"
            :size="14"
          />
        </button>
      </span>

      <span class="dcell dcell--size">
        <button
          type="button"
          class="dsort"
          :class="{ 'dsort--active': sortKey === 'size' }"
          @click="emit('sort', 'size')"
        >
          <span>大小</span>
          <AppIcon
            v-if="sortKey === 'size'"
            :name="sortAsc ? 'ri-arrow-up-s-line' : 'ri-arrow-down-s-line'"
            :size="14"
          />
        </button>
      </span>

      <span class="dcell dcell--time">
        <button
          type="button"
          class="dsort"
          :class="{ 'dsort--active': sortKey === 'mtime' }"
          @click="emit('sort', 'mtime')"
        >
          <span>修改时间</span>
          <AppIcon
            v-if="sortKey === 'mtime'"
            :name="sortAsc ? 'ri-arrow-up-s-line' : 'ri-arrow-down-s-line'"
            :size="14"
          />
        </button>
      </span>

      <span class="dcell" />
    </div>

    <div
      v-for="row in items"
      :key="row.path"
      class="drow dgrid"
      :class="{
        'dgrid--no-check': !selectable,
        'dgrid--collapse-actions': collapseActionsOnMobile,
        'drow--selected': isSelected(row.path),
        'drow--menu': menuActivePath === row.path,
      }"
      @click="emit('itemClick', row, $event)"
      @contextmenu="emit('itemContextmenu', row, $event)"
    >
      <label v-if="selectable" class="dcell dcell--check" @click.stop>
        <input
          type="checkbox"
          :checked="isSelected(row.path)"
          :aria-label="`选择 ${row.name}`"
          @change="emit('toggleCheck', row.path)"
        />
      </label>

      <div class="dcell drow__namecol">
        <button type="button" class="drow__name-btn" @click.stop="emit('itemClick', row, $event)">
          <FileKindIcon :name="row.name" :is-folder="row.nodeType === 1" :size="20" />
          <span class="truncate">{{ row.name }}</span>
        </button>
        <button
          v-if="showParentPath"
          type="button"
          class="drow__path"
          :title="`跳转到 ${row.parentPath || '/'}`"
          @click.stop="emit('navigateParent', row.parentPath || '/')"
        >
          {{ row.parentPath || '/' }}
        </button>
      </div>

      <div class="dcell dcell--size drow__meta mono">
        {{ row.nodeType === 1 ? '—' : formatBytes(row.size) }}
      </div>

      <div class="dcell dcell--time drow__meta nowrap" :title="formatTime(row.mtime)">
        {{ formatRelative(row.mtime) }}
      </div>

      <div class="dcell drow__actions" @click.stop>
        <slot name="row-actions" :item="row" />
      </div>
    </div>
  </div>

  <!-- 网格视图 -->
  <div v-else class="drive-grid-body">
    <section v-if="gridFolders.length > 0" class="dgrid-section">
      <h2 class="dgrid-section__title">文件夹</h2>
      <div class="dgrid-folders">
        <div
          v-for="folder in gridFolders"
          :key="folder.path"
          class="dfolder"
          :class="{ 'dfolder--selected': isSelected(folder.path) }"
          @click="emit('itemClick', folder, $event)"
          @contextmenu="emit('itemContextmenu', folder, $event)"
        >
          <label v-if="selectable" class="dfolder__check" @click.stop>
            <input
              type="checkbox"
              :checked="isSelected(folder.path)"
              :aria-label="`选择 ${folder.name}`"
              @change="emit('toggleCheck', folder.path)"
            />
          </label>
          <button type="button" class="dfolder__main" @click.stop="emit('itemClick', folder, $event)">
            <FileKindIcon :name="folder.name" :is-folder="true" :size="20" />
            <span class="dfolder__text">
              <span class="truncate dfolder__name">{{ folder.name }}</span>
              <span v-if="showParentPath" class="truncate dfolder__path">
                {{ folder.parentPath || '/' }}
              </span>
            </span>
          </button>
          <div class="dfolder__actions" @click.stop>
            <slot name="folder-actions" :item="folder" />
          </div>
        </div>
      </div>
    </section>

    <section v-if="gridFiles.length > 0" class="dgrid-section">
      <h2 class="dgrid-section__title">文件</h2>
      <div class="dgrid-files">
        <article
          v-for="file in gridFiles"
          :key="file.path"
          class="dcard"
          :class="{ 'dcard--selected': isSelected(file.path) }"
          @click="emit('itemClick', file, $event)"
          @contextmenu="emit('itemContextmenu', file, $event)"
        >
          <div class="dcard__preview">
            <label v-if="selectable" class="dcard__check" @click.stop>
              <input
                type="checkbox"
                :checked="isSelected(file.path)"
                :aria-label="`选择 ${file.name}`"
                @change="emit('toggleCheck', file.path)"
              />
            </label>
            <div class="dcard__actions" @click.stop>
              <slot name="file-actions" :item="file" />
            </div>
            <FileKindIcon :name="file.name" :is-folder="false" :size="36" />
          </div>

          <div class="dcard__info">
            <button
              type="button"
              class="dcard__name"
              :title="file.name"
              @click.stop="emit('itemClick', file, $event)"
            >
              {{ file.name }}
            </button>
            <p class="dcard__meta">
              <span>{{ formatBytes(file.size) }}</span>
              <span>·</span>
              <span :title="formatTime(file.mtime)">{{ formatRelative(file.mtime) }}</span>
            </p>
            <button
              v-if="showParentPath"
              type="button"
              class="drow__path"
              @click.stop="emit('navigateParent', file.parentPath || '/')"
            >
              {{ file.parentPath || '/' }}
            </button>
          </div>
        </article>
      </div>
    </section>
  </div>
</template>

<style scoped>
/* ---------------------------------------------------------------- 列表视图 */

.drive-list-body {
  flex: 1;
  display: flex;
  flex-direction: column;
}

.dgrid {
  display: grid;
  grid-template-columns: 44px minmax(0, 1fr) 108px 148px 144px;
  align-items: center;
}

.dgrid--no-check {
  grid-template-columns: minmax(0, 1fr) 108px 148px 104px;
}

.dgrid--no-check > .dcell:first-child {
  padding-left: var(--sp-4);
}

.dcell {
  min-width: 0;
  padding: 0 var(--sp-2);
}

.dcell--check {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
}

.dcell--size {
  text-align: right;
}

.dcell--time {
  text-align: left;
  padding-left: var(--sp-4);
}

.dhead {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  height: 36px;
  border-bottom: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  font-size: var(--fs-xs);
  color: var(--c-text-muted);
}

.dsort {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  border: 0;
  background: transparent;
  padding: 3px 6px;
  margin-left: -6px;
  border-radius: var(--r-sm);
  cursor: pointer;
  color: var(--c-text-muted);
  font-size: var(--fs-xs);
  font-weight: 600;
}

.dsort:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.dsort--active {
  color: var(--c-accent);
}

.dcell--size .dsort {
  margin-left: 0;
  margin-right: -6px;
}

.drow {
  min-height: 46px;
  border-bottom: 1px solid var(--c-border-line);
  cursor: pointer;
  user-select: none;
  transition: background-color 0.1s ease;
}

.drow:hover {
  background: var(--c-surface-2);
}

.drow--selected,
.drow--selected:hover {
  background: var(--c-accent-weak);
}

.drow__namecol {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  justify-content: center;
  gap: 1px;
}

.drow__name-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-3);
  border: 0;
  background: transparent;
  cursor: pointer;
  padding: 4px 6px;
  margin-left: -6px;
  border-radius: var(--r-sm);
  color: var(--c-text);
  font-size: var(--fs-sm);
  font-weight: 550;
  min-width: 0;
  max-width: 100%;
  text-align: left;
}

.drow__name-btn:hover {
  color: var(--c-accent);
}

.drow__path {
  border: 0;
  background: transparent;
  padding: 0;
  color: var(--c-text-faint);
  font-size: 11px;
  font-family: var(--font-mono);
  cursor: pointer;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.drow__path:hover {
  color: var(--c-accent);
  text-decoration: underline;
}

.drow__meta {
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  color: var(--c-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
}

.drow__actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 2px;
  padding-right: var(--sp-3);
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.12s ease;
}

.drow:hover .drow__actions,
.drow:focus-within .drow__actions,
.drow--menu .drow__actions {
  opacity: 1;
  pointer-events: auto;
}

@media (hover: none), (max-width: 680px) {
  .drow__actions {
    opacity: 1;
    pointer-events: auto;
  }
}

.drow__actions :deep(.row-action),
.dfolder__actions :deep(.row-action),
.dcard__actions :deep(.row-action) {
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

.drow__actions :deep(.row-action:hover:not(:disabled)),
.dfolder__actions :deep(.row-action:hover:not(:disabled)),
.dcard__actions :deep(.row-action:hover:not(:disabled)) {
  background: var(--c-hover);
  color: var(--c-text);
}

.drow__actions :deep(.row-action:disabled),
.dfolder__actions :deep(.row-action:disabled),
.dcard__actions :deep(.row-action:disabled) {
  opacity: 0.45;
  cursor: not-allowed;
}

/* ---------------------------------------------------------------- 网格视图 */

.drive-grid-body {
  padding: var(--sp-4);
  display: flex;
  flex-direction: column;
  gap: var(--sp-5);
}

.dgrid-section {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
}

.dgrid-section__title {
  font-size: var(--fs-xs);
  font-weight: 620;
  color: var(--c-text-faint);
  letter-spacing: 0.02em;
}

.dgrid-folders {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(210px, 1fr));
  gap: var(--sp-3);
}

.dfolder {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 10px 10px 10px 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  cursor: pointer;
  user-select: none;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.dfolder:hover {
  background: var(--c-surface-2);
  border-color: var(--c-border-strong);
}

.dfolder--selected,
.dfolder--selected:hover {
  border-color: var(--c-accent);
  background: var(--c-accent-weak);
}

.dfolder__check {
  display: inline-flex;
  align-items: center;
}

.dfolder__main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  border: 0;
  background: transparent;
  padding: 0;
  color: var(--c-text);
  font-size: var(--fs-sm);
  font-weight: 550;
  text-align: left;
  cursor: pointer;
}

.dfolder__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.dfolder__name {
  min-width: 0;
}

.dfolder__path {
  font-size: 11px;
  color: var(--c-text-faint);
  font-family: var(--font-mono);
}

.dfolder__actions {
  flex: none;
  display: flex;
  align-items: center;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.dfolder:hover .dfolder__actions,
.dfolder:focus-within .dfolder__actions,
.dfolder--selected .dfolder__actions {
  opacity: 1;
}

.dgrid-files {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(176px, 1fr));
  gap: var(--sp-3);
}

.dcard {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border);
  border-radius: var(--r-md);
  background: var(--c-surface);
  overflow: hidden;
  cursor: pointer;
  user-select: none;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.dcard:hover {
  border-color: var(--c-border-strong);
}

.dcard--selected,
.dcard--selected:hover {
  border-color: var(--c-accent);
  background: var(--c-accent-weak);
}

.dcard__preview {
  position: relative;
  height: 112px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--c-surface-2);
  border-bottom: 1px solid var(--c-border-line);
}

.dcard--selected .dcard__preview {
  background: color-mix(in srgb, var(--c-accent-weak) 70%, var(--c-surface-2));
}

.dcard__check {
  position: absolute;
  top: 8px;
  left: 8px;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.dcard__actions {
  position: absolute;
  top: 6px;
  right: 6px;
  display: flex;
  align-items: center;
  gap: 2px;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.dcard__actions :deep(.row-action) {
  background: var(--c-surface);
}

.dcard:hover .dcard__check,
.dcard:hover .dcard__actions,
.dcard:focus-within .dcard__check,
.dcard:focus-within .dcard__actions,
.dcard--selected .dcard__check,
.dcard--selected .dcard__actions {
  opacity: 1;
}

@media (hover: none), (max-width: 680px) {
  .dfolder__actions,
  .dcard__check,
  .dcard__actions {
    opacity: 1;
  }
}

.dcard__info {
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.dcard__name {
  border: 0;
  background: transparent;
  padding: 0;
  text-align: left;
  font-size: var(--fs-sm);
  font-weight: 550;
  color: var(--c-text);
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.dcard__name:hover {
  color: var(--c-accent);
}

.dcard__meta {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--c-text-faint);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 680px) {
  .dgrid {
    grid-template-columns: 40px minmax(0, 1fr) 88px 76px;
  }

  .dgrid.dgrid--collapse-actions {
    grid-template-columns: 40px minmax(0, 1fr) 88px 44px;
  }

  .dgrid--no-check {
    grid-template-columns: minmax(0, 1fr) 88px 76px;
  }

  .dgrid--no-check.dgrid--collapse-actions {
    grid-template-columns: minmax(0, 1fr) 88px 44px;
  }

  .dgrid--no-check > .dcell:first-child {
    padding-left: var(--sp-3);
  }

  .dgrid--collapse-actions .drow__actions :deep(.row-action:not(.dmenu-trigger)) {
    display: none;
  }

  .dcell--time {
    display: none;
  }
}

@media (max-width: 480px) {
  .dgrid {
    grid-template-columns: 40px minmax(0, 1fr) 76px;
  }

  .dgrid.dgrid--collapse-actions {
    grid-template-columns: 40px minmax(0, 1fr) 44px;
  }

  .dgrid--no-check {
    grid-template-columns: minmax(0, 1fr) 76px;
  }

  .dgrid--no-check.dgrid--collapse-actions {
    grid-template-columns: minmax(0, 1fr) 44px;
  }

  .dcell--size {
    display: none;
  }

  .dgrid-folders {
    grid-template-columns: minmax(0, 1fr);
  }

  .dgrid-files {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--sp-2);
  }
}
</style>
