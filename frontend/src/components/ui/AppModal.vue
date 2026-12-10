<script lang="ts">
let modalSeq = 0
</script>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useOverlayStack } from '@/composables/useOverlayStack'
import { trapTabInContainer } from '@/lib/focusTrap'
import { useOverlayScroll } from '@/lib/overlayScroll'
import AppIcon from './AppIcon.vue'
import OverlayScrollTrack from './OverlayScrollTrack.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    width?: 'sm' | 'md' | 'lg'
    busy?: boolean
  }>(),
  { width: 'md', busy: false },
)

const emit = defineEmits<{ close: [] }>()

const titleId = `modal-title-${++modalSeq}`
const panelEl = ref<HTMLElement | null>(null)
const overlay = useOverlayStack()
let opener: HTMLElement | null = null

function trapTab(event: KeyboardEvent): void {
  const panel = panelEl.value
  if (!panel || !overlay.isTopmost()) return
  trapTabInContainer(event, panel, { allowSelector: '[data-floating-menu]' })
}

function restoreFocus(): void {
  const target = opener
  opener = null
  if (target && target.isConnected) {
    target.focus()
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (!overlay.isTopmost()) return
  if (event.key === 'Tab') {
    trapTab(event)
    return
  }
  if (event.key === 'Escape' && !props.busy) {
    emit('close')
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      const active = document.activeElement
      opener = active instanceof HTMLElement && active !== document.body ? active : null
      document.addEventListener('keydown', onKeydown)
      overlay.push()
      void nextTick(() => {
        if (!props.open || !panelEl.value) return
        panelEl.value.focus()
      })
    } else {
      document.removeEventListener('keydown', onKeydown)
      overlay.pop()
      restoreFocus()
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  overlay.pop()
  restoreFocus()
})

const bodyEl = ref<HTMLElement | null>(null)
const bodyScroll = useOverlayScroll(bodyEl, 'y')
</script>

<template>
  <Teleport to="body">
    <Transition name="modal">
      <div
        v-if="open"
        class="modal"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        :style="{ zIndex: overlay.zIndex.value }"
      >
        <div class="modal__backdrop" @click="!busy && emit('close')" />
        <div
          ref="panelEl"
          class="modal__panel"
          :class="{
            'modal__panel--compact': width === 'sm',
            'modal__panel--wide': width === 'lg',
          }"
          tabindex="-1"
        >
          <header class="modal__head">
            <h2 :id="titleId" class="modal__title">{{ title }}</h2>
            <div class="modal__head-actions">
              <slot name="actions" />
              <button
                class="modal__close"
                type="button"
                aria-label="关闭"
                :disabled="busy"
                @click="emit('close')"
              >
                <AppIcon name="close" :size="16" />
              </button>
            </div>
          </header>
          <div class="modal__bodywrap ovscroll-layer ovscroll-layer--y">
            <div ref="bodyEl" class="modal__body ovscroll">
              <slot />
            </div>
            <OverlayScrollTrack :scroll="bodyScroll" />
          </div>
          <footer v-if="$slots.footer" class="modal__foot">
            <slot name="footer" />
          </footer>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
