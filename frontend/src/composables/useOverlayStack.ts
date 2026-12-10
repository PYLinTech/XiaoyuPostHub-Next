import { computed, ref } from 'vue'

const overlayStack = ref<symbol[]>([])

export function hasOpenOverlay(): boolean {
  return overlayStack.value.length > 0
}

/**
 * 协调多层弹窗/预览模态的 Escape 栈序、动态层级 zIndex 与 body 滚动锁计数，避免关闭与解锁相互覆盖。
 */
export function useOverlayStack() {
  const token = Symbol('overlay')

  const zIndex = computed(() => {
    const idx = overlayStack.value.lastIndexOf(token)
    return idx >= 0 ? 80 + idx * 2 : 80
  })

  function syncBodyLock(): void {
    document.body.classList.toggle('modal-open', overlayStack.value.length > 0)
  }

  function push(): void {
    if (!overlayStack.value.includes(token)) {
      overlayStack.value = [...overlayStack.value, token]
    }
    syncBodyLock()
  }

  function pop(): void {
    if (overlayStack.value.includes(token)) {
      overlayStack.value = overlayStack.value.filter((t) => t !== token)
    }
    syncBodyLock()
  }

  function isTopmost(): boolean {
    const stack = overlayStack.value
    return stack[stack.length - 1] === token
  }

  return { push, pop, isTopmost, zIndex }
}
