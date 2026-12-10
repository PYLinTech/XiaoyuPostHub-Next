import { nextTick, onBeforeUnmount, ref, type Ref } from 'vue'

export interface FloatingMenuItem {
  value: string
  label: string
}

export interface FloatingMenuOptions {
  anchorEl: Ref<HTMLElement | null>
  triggerEl: Ref<HTMLButtonElement | null>
  menuEl: Ref<HTMLElement | null>
  align?: 'left' | 'right'
  minWidth?: number
  maxHeight?: number
  getItems: () => readonly FloatingMenuItem[]
  getSelectedValue: () => string
  isDisabled?: () => boolean
  onSelect: (item: FloatingMenuItem) => void
}

/**
 * 浮动下拉列表共享逻辑：仅在展开时挂全局监听，支持真实高度测量翻面及完整键盘方向键导航。
 */
export function useFloatingMenu(options: FloatingMenuOptions) {
  const open = ref(false)
  const highlightedIndex = ref(-1)
  const menuStyle = ref<Record<string, string>>({})
  let listenersAttached = false

  function attachListeners(): void {
    if (listenersAttached) return
    listenersAttached = true
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('resize', onViewportChange)
    window.addEventListener('scroll', onViewportChange, true)
  }

  function detachListeners(): void {
    if (!listenersAttached) return
    listenersAttached = false
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onKeyDown, true)
    window.removeEventListener('resize', onViewportChange)
    window.removeEventListener('scroll', onViewportChange, true)
  }

  function updatePosition(): void {
    const anchor = options.anchorEl.value ?? options.triggerEl.value
    const trigger = options.triggerEl.value
    if (!anchor || !trigger) return

    const anchorRect = anchor.getBoundingClientRect()
    const trigRect = trigger.getBoundingClientRect()
    const align = options.align ?? 'left'
    const baseMinW = options.minWidth ?? 120
    const menuW =
      align === 'right'
        ? Math.max(baseMinW, Math.ceil(trigRect.width) + 16)
        : Math.max(baseMinW, Math.round(anchorRect.width))

    const maxCap = Math.min(options.maxHeight ?? 260, Math.floor(window.innerHeight * 0.45))
    const measuredH = options.menuEl.value?.offsetHeight
    const estH = measuredH && measuredH > 0
      ? Math.min(measuredH, maxCap)
      : Math.min(maxCap, options.getItems().length * 36 + 12)

    const spaceBelow = Math.max(80, window.innerHeight - anchorRect.bottom - 8)
    const spaceAbove = Math.max(80, anchorRect.top - 8)
    const openUpward = spaceBelow < estH && spaceAbove > spaceBelow
    const availableH = Math.min(maxCap, openUpward ? spaceAbove : spaceBelow)
    const measuredW = align === 'right' ? Math.max(menuW, options.menuEl.value?.offsetWidth ?? 0) : menuW
    const rawLeft = align === 'right' ? anchorRect.right - measuredW : anchorRect.left
    const left = Math.max(8, Math.min(window.innerWidth - measuredW - 8, rawLeft))

    const baseStyle: Record<string, string> = {
      left: `${left}px`,
      maxHeight: `${Math.max(96, Math.floor(availableH))}px`,
      ...(align === 'right' ? { minWidth: `${menuW}px` } : { width: `${menuW}px` }),
    }

    if (openUpward) {
      baseStyle.bottom = `${window.innerHeight - anchorRect.top + 6}px`
    } else {
      baseStyle.top = `${anchorRect.bottom + 6}px`
    }
    menuStyle.value = baseStyle
  }

  function syncInitialHighlight(): void {
    const items = options.getItems()
    const selected = options.getSelectedValue()
    const idx = items.findIndex((it) => it.value === selected)
    highlightedIndex.value = idx >= 0 ? idx : items.length > 0 ? 0 : -1
  }

  function focusHighlighted(): void {
    const menu = options.menuEl.value
    if (!menu || highlightedIndex.value < 0) return
    const btns = menu.querySelectorAll<HTMLButtonElement>('[role="option"]')
    btns[highlightedIndex.value]?.scrollIntoView({ block: 'nearest' })
  }

  async function openMenu(): Promise<void> {
    if (options.isDisabled?.()) return
    syncInitialHighlight()
    updatePosition()
    open.value = true
    attachListeners()
    await nextTick()
    if (!open.value) return
    updatePosition()
    focusHighlighted()
  }

  function closeMenu(restoreFocus = false): void {
    if (!open.value) return
    open.value = false
    highlightedIndex.value = -1
    detachListeners()
    if (restoreFocus) {
      options.triggerEl.value?.focus()
    }
  }

  async function toggleMenu(): Promise<void> {
    if (options.isDisabled?.()) return
    if (open.value) {
      closeMenu(false)
    } else {
      await openMenu()
    }
  }

  function onDocPointerDown(event: PointerEvent): void {
    if (!open.value) return
    const target = event.target as Node | null
    if (!target) return
    if (options.triggerEl.value?.contains(target) || options.menuEl.value?.contains(target)) {
      return
    }
    closeMenu(false)
  }

  function onViewportChange(event?: Event): void {
    if (!open.value) return
    if (event?.target instanceof Node && options.menuEl.value?.contains(event.target)) {
      return
    }
    closeMenu(false)
  }

  function onKeyDown(event: KeyboardEvent): void {
    if (!open.value) return
    const items = options.getItems()
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopImmediatePropagation()
      closeMenu(true)
      return
    }
    if (items.length === 0) return

    if (event.key === 'ArrowDown') {
      event.preventDefault()
      highlightedIndex.value = (highlightedIndex.value + 1 + items.length) % items.length
      focusHighlighted()
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      highlightedIndex.value = (highlightedIndex.value - 1 + items.length) % items.length
      focusHighlighted()
    } else if (event.key === 'Home') {
      event.preventDefault()
      highlightedIndex.value = 0
      focusHighlighted()
    } else if (event.key === 'End') {
      event.preventDefault()
      highlightedIndex.value = items.length - 1
      focusHighlighted()
    } else if (event.key === 'Enter' || event.key === ' ') {
      const item = items[highlightedIndex.value]
      if (item) {
        event.preventDefault()
        closeMenu(true)
        options.onSelect(item)
      }
    } else if (event.key === 'Tab') {
      closeMenu(false)
    }
  }

  function onTriggerKeydown(event: KeyboardEvent): void {
    if (options.isDisabled?.()) return
    if (!open.value && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      event.preventDefault()
      void openMenu()
    }
  }

  onBeforeUnmount(detachListeners)

  return {
    open,
    highlightedIndex,
    menuStyle,
    closeMenu,
    toggleMenu,
    updatePosition,
    onTriggerKeydown,
  }
}
