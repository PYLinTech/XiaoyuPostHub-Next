<script setup lang="ts">
// 表单字段外壳：标签 + 说明 + 错误三件套。
defineProps<{
  label?: string
  forId?: string
  hint?: string
  error?: string
  required?: boolean
}>()
</script>

<template>
  <div class="field">
    <div v-if="label || $slots.action" class="field__head">
      <label v-if="label" :for="forId" class="field__label">
        <span>{{ label }}</span>
        <span v-if="required" class="field__required">*</span>
      </label>
      <slot name="action" />
    </div>
    <slot />
    <p v-if="error" class="field__error">{{ error }}</p>
    <p v-else-if="hint" class="field__hint">{{ hint }}</p>
  </div>
</template>

<style scoped>
.field__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
}

.field__required {
  color: var(--c-danger);
}
</style>
