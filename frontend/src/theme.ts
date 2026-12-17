// 主题系统：支持 dark（暗黑）/ light（明亮）/ system（跟随系统）
// 写入 <html data-theme="..."> 与 .theme-* class，同时提供集中式 JS token 给组件消费。

export type Theme = 'dark' | 'light' | 'system'
export type ResolvedTheme = 'dark' | 'light'

export interface ThemeTokens {
  isDark: boolean
  isLight: boolean
  accent: string
  accentSoft: string
  accentBorder: string
  accentGlow: string
  bgBase: string
  sidebarBg: string
  headerBg: string
  cardBg: string
  cardBorder: string
  divider: string
  toolbarBg: string
  textPrimary: string
  textSecondary: string
  textMuted: string
  pillBg: string
  trackBg: string
  buttonPrimaryBg: string
  buttonPrimaryText: string
  modalBg: string
  overlayBg: string
}

const STORAGE_KEY = 'data-recovery.theme'
type ThemeListener = (theme: Theme, resolved: ResolvedTheme) => void
const listeners = new Set<ThemeListener>()

function readSystemDark(): boolean {
  try {
    return Boolean(globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches)
  } catch {
    return true
  }
}

export function resolveTheme(theme: Theme, prefersDark = readSystemDark()): ResolvedTheme {
  if (theme === 'system') return prefersDark ? 'dark' : 'light'
  return theme
}

function loadInitial(): Theme {
  try {
    const saved = globalThis.localStorage?.getItem(STORAGE_KEY)
    if (saved === 'pro') return 'light'
    if (saved === 'dark' || saved === 'light' || saved === 'system') {
      return saved
    }
  } catch {
    /* no-op */
  }
  return 'dark'
}

let current: Theme = loadInitial()
let currentResolved: ResolvedTheme = resolveTheme(current)

function applyToHTML(resolved: ResolvedTheme) {
  const html = globalThis.document?.documentElement
  if (!html) return
  html.setAttribute('data-theme', resolved)
  html.classList.remove('theme-dark', 'theme-light', 'theme-pro')
  html.classList.add(`theme-${resolved}`)
}

function notifyListeners() {
  listeners.forEach((fn) => {
    try {
      fn(current, currentResolved)
    } catch {
      /* no-op */
    }
  })
}

applyToHTML(currentResolved)

try {
  const mq = globalThis.matchMedia?.('(prefers-color-scheme: dark)')
  mq?.addEventListener?.('change', () => {
    if (current !== 'system') return
    const next = resolveTheme('system')
    if (next !== currentResolved) {
      currentResolved = next
      applyToHTML(currentResolved)
      notifyListeners()
    }
  })
} catch {
  /* no-op */
}

export function getTheme(): Theme {
  return current
}

export function getResolvedTheme(): ResolvedTheme {
  return currentResolved
}

export function setTheme(next: Theme) {
  if (next !== 'dark' && next !== 'light' && next !== 'system') return
  current = next
  currentResolved = resolveTheme(next)
  applyToHTML(currentResolved)
  try {
    globalThis.localStorage?.setItem(STORAGE_KEY, next)
  } catch {
    /* no-op */
  }
  notifyListeners()
}

export function onThemeChange(fn: ThemeListener): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export const AVAILABLE_THEMES: Theme[] = ['dark', 'light', 'system']

export function getThemeTokens(resolved: ResolvedTheme): ThemeTokens {
  const isDark = resolved === 'dark'
  const isLight = resolved === 'light'
  const accent = isDark ? '#00d4ff' : '#2563eb'

  return {
    isDark,
    isLight,
    accent,
    accentSoft: isDark ? 'rgba(0, 212, 255, 0.12)' : 'rgba(37, 99, 235, 0.10)',
    accentBorder: isDark ? 'rgba(0, 212, 255, 0.28)' : 'rgba(37, 99, 235, 0.24)',
    accentGlow: isDark ? '0 0 16px rgba(0, 212, 255, 0.22)' : '0 2px 10px rgba(37, 99, 235, 0.12)',
    bgBase: isDark ? '#0f1117' : '#f0f4f8',
    sidebarBg: isDark ? '#0d1020' : '#e2eaf4',
    headerBg: isDark ? '#12172a' : '#ffffff',
    cardBg: isDark ? '#1a1d2e' : '#ffffff',
    cardBorder: isDark ? 'rgba(0, 212, 255, 0.13)' : 'rgba(0, 0, 0, 0.08)',
    divider: isDark ? 'rgba(0, 212, 255, 0.10)' : 'rgba(0, 0, 0, 0.07)',
    toolbarBg: isDark ? 'rgba(0, 212, 255, 0.04)' : 'rgba(0, 0, 0, 0.02)',
    textPrimary: isDark ? '#e2e8f0' : '#111827',
    textSecondary: isDark ? '#9aaac0' : '#4b6280',
    textMuted: isDark ? 'rgba(148, 163, 184, 0.55)' : 'rgba(0, 0, 0, 0.42)',
    pillBg: isDark ? 'rgba(255, 255, 255, 0.06)' : 'rgba(0, 0, 0, 0.06)',
    trackBg: isDark ? 'rgba(0, 212, 255, 0.10)' : '#e5e7eb',
    buttonPrimaryBg: isDark ? 'linear-gradient(90deg, #00d4ff, #0099cc)' : accent,
    buttonPrimaryText: isDark ? '#0f1117' : '#ffffff',
    modalBg: isDark ? '#0f1320' : '#ffffff',
    overlayBg: isDark ? 'rgba(5, 7, 15, 0.78)' : 'rgba(15, 23, 42, 0.52)',
  }
}
