<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useFloatingMenu } from '@/composables/useFloatingMenu'
import AppIcon from './AppIcon.vue'

export interface UnitOption {
  value: string
  label: string
  unlimited?: boolean
}

const props = withDefaults(
  defineProps<{
    amount: string
    unit: string
    options: UnitOption[]
    placeholder?: string
    disabled?: boolean
    inputClass?: string
  }>(),
  {
    placeholder: '请输入数值',
    disabled: false,
    inputClass: '',
  },
)

const emit = defineEmits<{
  'update:amount': [value: string]
  'update:unit': [value: string]
}>()

const rootRef = ref<HTMLElement | null>(null)
const inputRef = ref<HTMLInputElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)

const activeOption = computed(() => props.options.find((o) => o.value === props.unit) ?? props.options[0])
const isUnlimited = computed(() => Boolean(activeOption.value?.unlimited))

function onInput(event: Event): void {
  const el = event.target as HTMLInputElement
  emit('update:amount', el.value)
}

async function applyUnitSelection(opt: UnitOption): Promise<void> {
  emit('update:unit', opt.value)
  if (opt.unlimited) {
    emit('update:amount', '')
    return
  }
  await nextTick()
  inputRef.value?.focus()
}

const { open, highlightedIndex, menuStyle, closeMenu, toggleMenu, updatePosition, onTriggerKeydown } =
  useFloatingMenu({
    anchorEl: rootRef,
    triggerEl: triggerRef,
    menuEl: menuRef,
    align: 'right',
    minWidth: 108,
    getItems: () => props.options,
    getSelectedValue: () => props.unit,
    isDisabled: () => props.disabled,
    onSelect: (item) => {
      const opt = props.options.find((o) => o.value === item.value)
      if (opt) void applyUnitSelection(opt)
    },
  })

function selectUnit(opt: UnitOption): void {
  closeMenu(false)
  void applyUnitSelection(opt)
}

watch(
  () => props.options,
  () => {
    if (open.value) void nextTick(updatePosition)
  },
)
</script>

<template>
  <div
    ref="rootRef"
    class="unit-input"
    :class="[inputClass, { 'unit-input--open': open, 'unit-input--disabled': disabled }]"
  >
    <input
      ref="inputRef"
      class="unit-input__field mono"
      type="text"
      inputmode="decimal"
      autocomplete="off"
      spellcheck="false"
      :value="isUnlimited ? '' : amount"
      :disabled="disabled || isUnlimited"
      :placeholder="isUnlimited ? activeOption?.label || '不限制' : placeholder"
      @input="onInput"
    />

    <button
      ref="triggerRef"
      type="button"
      class="unit-input__btn"
      :disabled="disabled"
      :aria-expanded="open"
      aria-haspopup="listbox"
      @click="toggleMenu"
      @keydown="onTriggerKeydown"
    >
      <span>{{ activeOption?.label ?? unit }}</span>
      <AppIcon name="chevronDown" :size="15" class="unit-input__caret" :class="{ 'unit-input__caret--open': open }" />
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
            'select-menu__item--on': opt.value === unit,
            'select-menu__item--active': idx === highlightedIndex,
          }"
          :aria-selected="opt.value === unit"
          @mouseenter="highlightedIndex = idx"
          @click="selectUnit(opt)"
        >
          <span>{{ opt.label }}</span>
          <AppIcon v-if="opt.value === unit" name="check" :size="14" class="select-menu__check" />
        </button>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.unit-input {
  display: flex;
  align-items: stretch;
  width: 100%;
  height: 38px;
  min-height: 38px;
  border: 1px solid var(--c-border-strong);
  border-radius: var(--r-sm);
  background: var(--c-surface);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.unit-input:hover:not(:focus-within):not(.unit-input--disabled) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.unit-input--disabled {
  background: var(--c-surface-sunken);
  cursor: not-allowed;
}

.unit-input:focus-within,
.unit-input--open {
  border-color: var(--c-accent);
  box-shadow: none;
}

.unit-input__field {
  flex: 1;
  min-width: 0;
  border: none;
  background: transparent;
  padding: 0 var(--sp-3);
  color: var(--c-text);
  font-size: var(--fs-base);
  font-variant-numeric: tabular-nums;
  line-height: 1.4;
  outline: none;
}

@media (max-width: 640px) and (pointer: coarse) {
  .unit-input {
    height: var(--tap);
    min-height: var(--tap);
  }

  .unit-input__field {
    font-size: 16px;
  }
}

.unit-input__field::placeholder {
  color: var(--c-text-faint);
  opacity: 1;
}

.unit-input__field:disabled {
  color: var(--c-text-muted);
  cursor: default;
}

.unit-input__btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  flex: none;
  margin: 4px 4px 4px 0;
  padding: 0 10px;
  border: 1px solid transparent;
  border-radius: calc(var(--r-sm) - 2px);
  background: var(--c-surface-sunken);
  color: var(--c-text);
  font-size: var(--fs-xs);
  font-weight: 550;
  line-height: 1;
  cursor: pointer;
  white-space: nowrap;
  transition: background-color 0.14s ease, border-color 0.14s ease, color 0.14s ease;
}

.unit-input__btn:hover:not(:disabled) {
  background: var(--c-hover);
}

.unit-input__btn:focus-visible {
  outline: none;
  background: var(--c-hover);
  color: var(--c-accent);
}

.unit-input__btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.unit-input__caret {
  color: var(--c-text-muted);
  transition: transform 0.16s ease;
}

.unit-input__caret--open {
  transform: rotate(180deg);
}
</style>
