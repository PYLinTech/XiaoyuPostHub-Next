<script setup lang="ts">
import AppIcon from '@/components/ui/AppIcon.vue'
import { API_KEY_SCOPE_GROUPS, API_KEY_SCOPES } from '@/lib/apiScopes'

const props = withDefaults(
  defineProps<{
    modelValue: string[]
    disabled?: boolean
  }>(),
  { disabled: false },
)

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
}>()

function toggleScope(code: string): void {
  if (props.disabled) return
  if (props.modelValue.includes(code)) {
    emit(
      'update:modelValue',
      props.modelValue.filter((s) => s !== code),
    )
  } else {
    emit('update:modelValue', [...props.modelValue, code])
  }
}

function clearScopes(): void {
  if (props.disabled || props.modelValue.length === 0) return
  emit('update:modelValue', [])
}

function selectAllScopes(): void {
  if (props.disabled || props.modelValue.length >= API_KEY_SCOPES.length) return
  emit(
    'update:modelValue',
    API_KEY_SCOPES.map((s) => s.code),
  )
}
</script>

<template>
  <div class="aksp">
    <div class="aksp-head">
      <div class="aksp-head__left">
        <span class="aksp-label">密钥权限</span>
        <span class="aksp-status" :class="{ 'aksp-status--active': modelValue.length > 0 }">
          {{ modelValue.length > 0 ? `已选 ${modelValue.length} 项` : '留空继承全部权限' }}
        </span>
      </div>
      <div class="aksp-ops">
        <button
          type="button"
          class="aksp-linkbtn"
          :disabled="disabled || modelValue.length === 0"
          @click="clearScopes"
        >
          清空权限
        </button>
        <button
          type="button"
          class="aksp-linkbtn"
          :disabled="disabled || modelValue.length >= API_KEY_SCOPES.length"
          @click="selectAllScopes"
        >
          全选权限
        </button>
      </div>
    </div>

    <div class="aksp-panel">
      <div v-for="group in API_KEY_SCOPE_GROUPS" :key="group.id" class="aksp-group">
        <div class="aksp-group__title">{{ group.title }}</div>
        <div class="aksp-grid" :class="`aksp-grid--${group.cols}`">
          <button
            v-for="item in group.items"
            :key="item.code"
            type="button"
            class="aksp-item"
            :class="{ 'aksp-item--on': modelValue.includes(item.code) }"
            :aria-pressed="modelValue.includes(item.code)"
            :disabled="disabled"
            @click="toggleScope(item.code)"
          >
            <span class="aksp-item__check" aria-hidden="true">
              <AppIcon v-if="modelValue.includes(item.code)" name="check" :size="11" />
            </span>
            <span class="aksp-item__body">
              <span class="aksp-item__title">{{ item.shortLabel }}</span>
              <span class="aksp-item__desc">{{ item.label }}</span>
            </span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.aksp {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}

.aksp-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  flex-wrap: wrap;
}

.aksp-head__left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.aksp-label {
  font-size: var(--fs-sm);
  font-weight: 560;
  color: var(--c-text);
}

.aksp-status {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: var(--r-pill);
  border: 1px solid var(--c-border-line);
  background: var(--c-surface-2);
  color: var(--c-text-faint);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.aksp-status--active {
  border-color: color-mix(in srgb, var(--c-accent) 30%, transparent);
  background: var(--c-accent-weak);
  color: var(--c-accent);
  font-weight: 550;
}

.aksp-ops {
  display: flex;
  align-items: center;
  gap: 4px;
}

.aksp-linkbtn {
  border: 0;
  background: transparent;
  padding: 3px 7px;
  border-radius: var(--r-sm);
  color: var(--c-accent);
  font-size: var(--fs-xs);
  font-weight: 550;
  cursor: pointer;
  transition: background-color 0.12s ease, opacity 0.12s ease;
}

.aksp-linkbtn:hover:not(:disabled) {
  background: var(--c-accent-weak);
}

.aksp-linkbtn:disabled {
  color: var(--c-text-faint);
  opacity: 0.55;
  cursor: not-allowed;
}

.aksp-panel {
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-md);
  background: var(--c-surface-2);
  overflow: hidden;
}

.aksp-group {
  padding: 10px 12px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.aksp-group + .aksp-group {
  border-top: 1px solid var(--c-border-line);
}

.aksp-group__title {
  font-size: 11px;
  font-weight: 600;
  color: var(--c-text-faint);
  letter-spacing: 0.02em;
}

.aksp-grid {
  display: grid;
  gap: 8px;
}

.aksp-grid--2 {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}

.aksp-grid--3 {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

@media (max-width: 540px) {
  .aksp-grid--2,
  .aksp-grid--3 {
    grid-template-columns: 1fr;
  }
}

.aksp-item {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--c-border-line);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  text-align: left;
  cursor: pointer;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.aksp-item:hover:not(:disabled) {
  border-color: var(--c-border-strong);
  background: color-mix(in srgb, var(--c-hover) 60%, var(--c-surface));
}

.aksp-item--on,
.aksp-item--on:hover:not(:disabled) {
  background: color-mix(in srgb, var(--c-accent) 11%, var(--c-surface));
  border-color: color-mix(in srgb, var(--c-accent) 52%, var(--c-border));
}

.aksp-item__check {
  width: 15px;
  height: 15px;
  margin-top: 2px;
  border-radius: 4px;
  border: 1px solid var(--c-border-strong);
  background: var(--c-surface-2);
  color: var(--c-text-inverse);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.aksp-item--on .aksp-item__check {
  border-color: var(--c-accent);
  background: var(--c-accent);
}

.aksp-item__body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.aksp-item__title {
  font-size: var(--fs-xs);
  font-weight: 600;
  line-height: 1.35;
  color: var(--c-text);
}

.aksp-item__desc {
  font-size: 11px;
  line-height: 1.35;
  color: var(--c-text-faint);
}
</style>
