import { nextTick, onBeforeUnmount, ref } from 'vue'

/**
 * 统一悬浮右键 / 更多操作菜单：仅在菜单展开时绑定全局关闭监听，自动测量并钳制在视口范围内。
 */
export function useContextMenu<T>(margin = 8) {
  const menu = ref<T | null>(null)
  const menuEl = ref<HTMLElement | null>(null)
  let openSeq = 0
  let listenersAttached = false
  let triggerEl: HTMLElement | null = null

  function onDocPointerDown(event: PointerEvent): void {
    const target = event.target as Node | null
    if (target && (menuEl.value?.contains(target) || triggerEl?.contains(target))) {
      return
    }
    close()
  }

  function onDocKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      close()
    }
  }

  function onViewportChange(): void {
    close()
  }

  function attachListeners(): void {
    if (listenersAttached) return
    listenersAttached = true
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onDocKeydown, true)
    window.addEventListener('resize', onViewportChange)
    window.addEventListener('scroll', onViewportChange, true)
  }

  function detachListeners(): void {
    if (!listenersAttached) return
    listenersAttached = false
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeydown, true)
    window.removeEventListener('resize', onViewportChange)
    window.removeEventListener('scroll', onViewportChange, true)
  }

  function close(): void {
    openSeq += 1
    triggerEl = null
    menu.value = null
    detachListeners()
  }

  function open(payload: T, coords?: { x: number; y: number }): void {
    const seq = ++openSeq
    menu.value = payload
    attachListeners()
    if (!coords) return
    void nextTick(() => {
      if (seq !== openSeq || !menuEl.value || !menu.value) return
      const rect = menuEl.value.getBoundingClientRect()
      const left = Math.max(margin, Math.min(window.innerWidth - rect.width - margin, coords.x))
      const top = Math.max(margin, Math.min(window.innerHeight - rect.height - margin, coords.y))
      const current = menu.value as Record<string, unknown>
      if ('x' in current && 'y' in current) {
        current.x = left
        current.y = top
      }
    })
  }

  function openAtEvent(event: MouseEvent, build: (coords: { x: number; y: number }) => T): void {
    event.preventDefault()
    event.stopPropagation()
    triggerEl = null
    const coords = { x: event.clientX, y: event.clientY }
    open(build(coords), coords)
  }

  function openForButton(
    event: MouseEvent,
    build: (coords: { x: number; y: number }) => T,
    preferredWidth = 176,
  ): void {
    event.stopPropagation()
    const btn = event.currentTarget as HTMLElement
    triggerEl = btn
    const rect = btn.getBoundingClientRect()
    const coords = {
      x: Math.max(margin, rect.right - (menuEl.value?.offsetWidth || preferredWidth)),
      y: rect.bottom + 4,
    }
    open(build(coords), coords)
  }

  onBeforeUnmount(close)

  return {
    menu,
    menuEl,
    open,
    openAtEvent,
    openForButton,
    close,
  }
}
