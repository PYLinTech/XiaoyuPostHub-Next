const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export function getVisibleFocusables(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((el) => {
    const style = window.getComputedStyle(el)
    return style.display !== 'none' && style.visibility !== 'hidden' && el.getClientRects().length > 0
  })
}

export function trapTabInContainer(
  event: KeyboardEvent,
  container: HTMLElement,
  opts: { allowSelector?: string } = {},
): void {
  const active = document.activeElement
  if (opts.allowSelector && active instanceof HTMLElement && active.closest(opts.allowSelector)) {
    return
  }
  const items = getVisibleFocusables(container)
  if (items.length === 0) return
  const first = items[0]
  const last = items[items.length - 1]
  const outside = !active || !container.contains(active)
  if (event.shiftKey && (outside || active === first)) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && (outside || active === last)) {
    event.preventDefault()
    first.focus()
  }
}
