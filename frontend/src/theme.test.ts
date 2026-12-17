import { describe, expect, it, vi } from 'vitest'
import { getThemeTokens, resolveTheme, setTheme, getTheme, getResolvedTheme } from './theme'

describe('theme', () => {
  it('resolves explicit dark / light themes directly', () => {
    expect(resolveTheme('dark', false)).toBe('dark')
    expect(resolveTheme('light', true)).toBe('light')
  })

  it('resolves system theme according to prefersDark', () => {
    expect(resolveTheme('system', true)).toBe('dark')
    expect(resolveTheme('system', false)).toBe('light')
  })

  it('returns distinct theme tokens for dark / light', () => {
    const dark = getThemeTokens('dark')
    const light = getThemeTokens('light')

    expect(dark.isDark).toBe(true)
    expect(dark.accent).toBe('#00d4ff')
    expect(light.isLight).toBe(true)
    expect(light.accent).toBe('#2563eb')
  })

  it('loads the retired pro preference as light', async () => {
    vi.stubGlobal('localStorage', { getItem: () => 'pro' })
    try {
      vi.resetModules()
      const theme = await import('./theme')
      expect(theme.getTheme()).toBe('light')
      expect(theme.AVAILABLE_THEMES).toEqual(['dark', 'light', 'system'])
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('updates current and resolved theme via setTheme', () => {
    const prev = getTheme()
    setTheme('light')
    expect(getTheme()).toBe('light')
    expect(getResolvedTheme()).toBe('light')
    setTheme(prev)
  })
})
