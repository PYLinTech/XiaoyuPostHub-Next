<script setup lang="ts">
import AppIcon from './AppIcon.vue'

withDefaults(
  defineProps<{
    icon?: string
    title: string
    description?: string
  }>(),
  { icon: 'folder' },
)
</script>

<template>
  <div class="empty">
    <AppIcon :name="icon" :size="36" class="empty__icon" />
    <p class="empty__title">{{ title }}</p>
    <p v-if="description" class="empty__desc">{{ description }}</p>
    <div v-if="$slots.default" class="empty__actions">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.empty__icon {
  color: var(--c-text-faint);
  opacity: 0.7;
}

.empty__desc {
  font-size: var(--fs-sm);
  color: var(--c-text-faint);
  max-width: 38ch;
}

.empty__actions {
  margin-top: var(--sp-2);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
}
</style>
