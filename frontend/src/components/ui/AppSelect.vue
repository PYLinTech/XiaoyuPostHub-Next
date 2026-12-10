<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useFloatingMenu } from '@/composables/useFloatingMenu'
import AppIcon from './AppIcon.vue'

export interface SelectOption {
  value: string
  label: string
}

const props = withDefaults(
  defineProps<{
    modelValue: string
    options: SelectOption[]
    placeholder?: string
    disabled?: boolean
    size?: 'md' | 'sm'
    inputClass?: string
  }>(),
  {
    placeholder: '请选择',
    disabled: false,
    size: 'md',
    inputClass: '',
  },
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const triggerRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)

const activeOption = computed(() => props.options.find((o) => o.value === props.modelValue))

const { open, highlightedIndex, menuStyle, closeMenu, toggleMenu, updatePosition, onTriggerKeydown } =
  useFloatingMenu({
    anchorEl: triggerRef,
    triggerEl: triggerRef,
    menuEl: menuRef,
    align: 'left',
    minWidth: 120,
    getItems: () => props.options,
    getSelectedValue: () => props.modelValue,
    isDisabled: () => props.disabled,
    onSelect: (opt) => emit('update:modelValue', opt.value),
  })

function selectOption(opt: SelectOption): void {
  emit('update:modelValue', opt.value)
  closeMenu(true)
}

watch(
  () => props.options,
  () => {
    if (open.value) void nextTick(updatePosition)
  },
)
</script>

<template>
  <button
    ref="triggerRef"
    type="button"
    class="custom-select"
    :class="[
      inputClass,
      {
        'custom-select--sm': size === 'sm',
        'custom-select--open': open,
        'custom-select--empty': !activeOption,
      },
    ]"
    :disabled="disabled"
    :aria-expanded="open"
    aria-haspopup="listbox"
    @click="toggleMenu"
    @keydown="onTriggerKeydown"
  >
    <span class="custom-select__label">{{ activeOption?.label ?? placeholder }}</span>
    <AppIcon name="chevronDown" :size="16" class="custom-select__caret" :class="{ 'custom-select__caret--open': open }" />
  </button>

  <Teleport to="body">
    <div
      v-if="open"
      ref="menuRef"
      class="select-menu"
      data-floating-menu
      role="listbox"
      :style="menuStyle"
    >
      <button
        v-for="(opt, idx) in options"
        :key="opt.value"
        type="button"
        role="option"
        class="select-menu__item"
        :class="{
          'select-menu__item--on': opt.value === modelValue,
          'select-menu__item--active': idx === highlightedIndex,
        }"
        :aria-selected="opt.value === modelValue"
        @mouseenter="highlightedIndex = idx"
        @click="selectOption(opt)"
      >
        <span>{{ opt.label }}</span>
        <AppIcon v-if="opt.value === modelValue" name="check" :size="14" class="select-menu__check" />
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.custom-select {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-2);
  width: 100%;
  height: 38px;
  min-height: 38px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-base);
  line-height: 1.4;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.custom-select--sm {
  height: var(--control-h-sm);
  min-height: var(--control-h-sm);
  padding: 0 var(--sp-2);
  font-size: var(--fs-xs);
}

@media (max-width: 640px) and (pointer: coarse) {
  .custom-select {
    height: var(--tap);
    min-height: var(--tap);
    font-size: 16px;
  }

  .custom-select--sm {
    height: var(--control-h-sm);
    min-height: var(--control-h-sm);
    font-size: var(--fs-xs);
  }
}

.custom-select:hover:not(:disabled):not(:focus-visible):not(.custom-select--open) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.custom-select:focus-visible,
.custom-select--open {
  outline: none;
  border-color: var(--c-accent);
  box-shadow: none;
}

.custom-select:disabled {
  background: var(--c-surface-sunken);
  color: var(--c-text-muted);
  cursor: not-allowed;
}

.custom-select--empty .custom-select__label {
  color: var(--c-text-faint);
}

.custom-select__label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.custom-select__caret {
  color: var(--c-text-muted);
  transition: transform 0.16s ease;
}

.custom-select__caret--open {
  transform: rotate(180deg);
}
</style>
