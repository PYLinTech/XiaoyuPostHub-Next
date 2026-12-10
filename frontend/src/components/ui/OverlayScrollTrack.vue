<script setup lang="ts">
import type { OverlayScrollHandlers } from '@/lib/overlayScroll'

defineProps<{
  scroll: OverlayScrollHandlers
}>()
</script>

<template>
  <div
    class="ovscroll__track"
    :class="[`ovscroll__track--${scroll.axis}`, { 'ovscroll__track--on': scroll.visible.value }]"
  >
    <div
      class="ovscroll__thumb"
      :style="scroll.style.value"
      @pointerdown="scroll.onThumbPointerDown"
      @pointermove="scroll.onThumbPointerMove"
      @pointerup="scroll.onThumbPointerUp"
      @pointercancel="scroll.onThumbPointerUp"
      @lostpointercapture="scroll.onThumbPointerUp"
      @pointerenter="scroll.onThumbPointerEnter"
      @pointerleave="scroll.onThumbPointerLeave"
    />
  </div>
</template>
