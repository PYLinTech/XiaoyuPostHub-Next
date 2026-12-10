import { reactive } from 'vue'

export type ThemeMode = 'system' | 'light' | 'dark'
export type ResolvedTheme = 'light' | 'dark'

const THEME_KEY = 'xph.theme'
const ORDER: ThemeMode[] = ['system', 'light', 'dark']

function systemPrefersDark(): boolean {
  return typeof window !== 'undefined' && window.matchMedia('(prefers-color-scheme: dark)').matches
}

function initialMode(): ThemeMode {
  try {
    const saved = localStorage.getItem(THEME_KEY)
    if (saved === 'system' || saved === 'light' || saved === 'dark') {
      return saved
    }
  } catch {
    // 忽略存储读取失败
  }
  return 'system'
}

function resolveTheme(mode: ThemeMode): ResolvedTheme {
  if (mode === 'dark' || mode === 'light') {
    return mode
  }
  return systemPrefersDark() ? 'dark' : 'light'
}

const startMode = initialMode()

const state = reactive<{ mode: ThemeMode; theme: ResolvedTheme }>({
  mode: startMode,
  theme: resolveTheme(startMode),
})

function applyTheme(): void {
  state.theme = resolveTheme(state.mode)
  document.documentElement.dataset.theme = state.theme
}

let listening = false

export function initTheme(): void {
  applyTheme()
  if (listening || typeof window === 'undefined') return
  listening = true
  window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
    if (state.mode === 'system') {
      applyTheme()
    }
  })
}

function setTheme(mode: ThemeMode): void {
  state.mode = mode
  applyTheme()
  try {
    localStorage.setItem(THEME_KEY, mode)
  } catch {
    // 忽略存储写入失败
  }
}

export function toggleTheme(): void {
  const next = ORDER[(ORDER.indexOf(state.mode) + 1) % ORDER.length]
  setTheme(next)
}

export function useTheme() {
  return {
    state,
    toggleTheme,
  }
}
