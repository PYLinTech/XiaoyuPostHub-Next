<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/ui/AppIcon.vue'
import { useAnnouncements } from '@/stores/announcements'

const SPEED = 60 // px/s 恒定滚动速度

const annStore = useAnnouncements()
const tickers = annStore.activeTickers
const hasTicker = computed(() => tickers.value.length > 0)

const text = computed(() =>
  tickers.value
    .map((item) => {
      const body = item.body.replace(/\s+/g, ' ').trim()
      return item.title ? `${item.title}：${body}` : body
    })
    .filter(Boolean)
    .join('　·　'),
)

const copies = ref(2)
const step = ref(0)
const duration = ref(22)
const viewportEl = ref<HTMLElement | null>(null)
const trackEl = ref<HTMLElement | null>(null)
let resizeObserver: ResizeObserver | null = null

function measure(): void {
  const track = trackEl.value
  const viewport = viewportEl.value
  const first = track?.firstElementChild as HTMLElement | null
  if (!track || !viewport || !first) return

  const width = first.offsetWidth
  if (width <= 0) return

  step.value = width
  duration.value = Math.max(6, Number((width / SPEED).toFixed(2)))
  copies.value = Math.max(2, Math.ceil(viewport.clientWidth / width) + 1)
}

function setupObserver(): void {
  resizeObserver?.disconnect()
  resizeObserver = null
  if (typeof ResizeObserver === 'undefined' || !viewportEl.value) return
  resizeObserver = new ResizeObserver(() => measure())
  resizeObserver.observe(viewportEl.value)
}

onMounted(() => {
  void nextTick(() => {
    measure()
    setupObserver()
  })
  void document.fonts?.ready.then(measure)
})

onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  resizeObserver = null
})

watch(text, () =>
  void nextTick(() => {
    measure()
    setupObserver()
  }),
)
</script>

<template>
  <div v-if="hasTicker" class="ticker">
    <button
      type="button"
      class="ticker__trigger"
      title="查看全部公告"
      @click="annStore.openAnnouncements()"
    >
      <span class="ticker__label">
        <AppIcon name="info" :size="14" />
        <span>公告</span>
      </span>

      <span ref="viewportEl" class="ticker__viewport">
        <span
          ref="trackEl"
          class="ticker__track"
          :style="{ '--ticker-step': `${step}px`, animationDuration: `${duration}s` }"
        >
          <span
            v-for="index in copies"
            :key="index"
            class="ticker__item"
            :aria-hidden="index > 1 ? 'true' : undefined"
          >{{ text }}</span>
        </span>
      </span>
    </button>

    <button
      type="button"
      class="ticker__close"
      title="收起公告条"
      aria-label="收起公告条"
      @click="annStore.dismissActiveTickers()"
    >
      <AppIcon name="close" :size="14" />
    </button>
  </div>
</template>

<style scoped>
.ticker {
  flex: none;
  gap: var(--sp-2);
}

.ticker__trigger {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  border: 0;
  padding: 0;
  background: transparent;
  color: inherit;
  font-size: inherit;
  text-align: left;
  cursor: pointer;
}

.ticker__label {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.ticker__viewport {
  -webkit-mask-image: linear-gradient(
    90deg,
    transparent 0,
    #000 12px,
    #000 calc(100% - 12px),
    transparent 100%
  );
  mask-image: linear-gradient(
    90deg,
    transparent 0,
    #000 12px,
    #000 calc(100% - 12px),
    transparent 100%
  );
}

.ticker__close {
  width: 22px;
  height: 22px;
  flex: none;
  border: 0;
  border-radius: var(--r-sm);
  background: transparent;
  color: var(--c-accent);
  opacity: 0.72;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.12s ease, opacity 0.12s ease;
}

.ticker__close:hover {
  opacity: 1;
  background: color-mix(in srgb, var(--c-accent) 14%, transparent);
}
</style>
