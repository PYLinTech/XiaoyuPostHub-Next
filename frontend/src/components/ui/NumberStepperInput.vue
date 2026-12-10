<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import AppIcon from './AppIcon.vue'

const props = withDefaults(
  defineProps<{
    modelValue: number
    min?: number
    max?: number
    step?: number
    placeholder?: string
    disabled?: boolean
    inputClass?: string
  }>(),
  {
    min: 1,
    step: 1,
    placeholder: '',
    disabled: false,
    inputClass: '',
  },
)

const emit = defineEmits<{
  'update:modelValue': [value: number]
}>()

const precision = computed(() => {
  const dec = (n: number) => {
    const s = String(n)
    const dot = s.indexOf('.')
    return dot >= 0 ? s.length - dot - 1 : 0
  }
  return Math.max(dec(props.step), dec(props.min))
})

const inputEl = ref<HTMLInputElement | null>(null)
const text = ref(Number.isFinite(props.modelValue) ? String(props.modelValue) : '')

watch(
  () => props.modelValue,
  (val) => {
    const next = Number.isFinite(val) ? String(val) : ''
    if (document.activeElement === inputEl.value) {
      const trimmed = text.value.trim()
      if (Number.isFinite(val) && trimmed !== '' && Number(trimmed) === val) return
      if (!Number.isFinite(val) && (trimmed === '' || trimmed === '-' || trimmed === '.' || trimmed === '-.')) {
        return
      }
    }
    if (text.value !== next && !(text.value === '' && !Number.isFinite(val))) {
      text.value = next
    }
  },
)

const canDec = computed(() => {
  if (props.disabled) return false
  if (!Number.isFinite(props.modelValue)) return true
  return props.modelValue > props.min
})

const canInc = computed(() => {
  if (props.disabled) return false
  if (props.max === undefined || !Number.isFinite(props.modelValue)) return true
  return props.modelValue < props.max
})

function clampValue(val: number): number {
  const scale = 10 ** precision.value
  let out = Math.round(val * scale) / scale
  if (out < props.min) out = props.min
  if (props.max !== undefined && out > props.max) out = props.max
  return out
}

function onInput(event: Event): void {
  const el = event.target as HTMLInputElement
  text.value = el.value
  const trimmed = el.value.trim()
  if (trimmed === '') {
    emit('update:modelValue', Number.NaN)
    return
  }
  const parsed = Number(trimmed)
  emit('update:modelValue', Number.isFinite(parsed) ? parsed : Number.NaN)
}

function onBlur(): void {
  const trimmed = text.value.trim()
  const parsed = trimmed === '' ? Number.NaN : Number(trimmed)
  if (!Number.isFinite(parsed)) {
    const fallback = clampValue(Number.isFinite(props.modelValue) ? props.modelValue : props.min)
    text.value = String(fallback)
    if (fallback !== props.modelValue) {
      emit('update:modelValue', fallback)
    }
    return
  }
  const clamped = clampValue(parsed)
  text.value = String(clamped)
  if (clamped !== props.modelValue) {
    emit('update:modelValue', clamped)
  }
}

function adjust(delta: number): void {
  if (props.disabled) return
  const base = Number.isFinite(props.modelValue) ? props.modelValue : props.min
  const next = clampValue(base + delta * props.step)
  text.value = String(next)
  emit('update:modelValue', next)
}
</script>

<template>
  <div
    class="stepper-input"
    :class="[inputClass, { 'stepper-input--disabled': disabled }]"
  >
    <input
      ref="inputEl"
      class="stepper-input__field mono"
      type="text"
      :inputmode="precision > 0 ? 'decimal' : 'numeric'"
      autocomplete="off"
      spellcheck="false"
      :value="text"
      :disabled="disabled"
      :placeholder="placeholder"
      @input="onInput"
      @blur="onBlur"
      @keydown.enter="onBlur"
      @keydown.up.prevent="adjust(1)"
      @keydown.down.prevent="adjust(-1)"
    />

    <div class="stepper-input__controls">
      <button
        type="button"
        class="stepper-input__btn"
        :disabled="!canDec"
        aria-label="减少"
        title="减少"
        @click="adjust(-1)"
      >
        <AppIcon name="minus" :size="14" />
      </button>
      <button
        type="button"
        class="stepper-input__btn"
        :disabled="!canInc"
        aria-label="增加"
        title="增加"
        @click="adjust(1)"
      >
        <AppIcon name="plus" :size="14" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.stepper-input {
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

.stepper-input:hover:not(:focus-within):not(.stepper-input--disabled) {
  border-color: color-mix(in srgb, var(--c-text) 24%, var(--c-border-strong));
}

.stepper-input--disabled {
  background: var(--c-surface-sunken);
  cursor: not-allowed;
}

.stepper-input:focus-within {
  border-color: var(--c-accent);
  box-shadow: none;
}

.stepper-input__field {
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
  .stepper-input {
    height: var(--tap);
    min-height: var(--tap);
  }

  .stepper-input__field {
    font-size: 16px;
  }
}

.stepper-input__field::placeholder {
  color: var(--c-text-faint);
  opacity: 1;
}

.stepper-input__field:disabled {
  color: var(--c-text-muted);
  cursor: not-allowed;
}

.stepper-input__controls {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  margin: 4px 4px 4px 0;
}

.stepper-input__btn {
  width: 28px;
  height: 100%;
  border: none;
  border-radius: calc(var(--r-sm) - 2px);
  background: var(--c-surface-sunken);
  color: var(--c-text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.14s ease, color 0.14s ease;
}

.stepper-input__btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.stepper-input__btn:focus-visible {
  outline: none;
  background: var(--c-hover);
  color: var(--c-accent);
}

.stepper-input__btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
</style>
