import { Search, Home, Layers } from 'lucide-react'
import { Button, SegmentedControl } from '../../ui'
import { AVAILABLE_THEMES, type Theme, type ResolvedTheme } from '../../theme'
import type { Locale } from '../../catalog'

const labels: Record<Theme, Record<Locale, string>> = {
  dark: { zh: '暗黑', en: 'Dark' },
  light: { zh: '明亮', en: 'Light' },
  system: { zh: '跟随系统', en: 'System' },
}

export interface TopBarProps {
  platform?: string
  theme: Theme
  resolvedTheme: ResolvedTheme
  onThemeChange: (next: Theme) => void
  locale: Locale
  statusTitle: string
  onOpenCommandPalette: () => void
  onGoHome: () => void
  inWorkbenchOrRecovery: boolean
}

export function TopBar({
  platform,
  theme,
  onThemeChange,
  locale,
  statusTitle,
  onOpenCommandPalette,
  onGoHome,
  inWorkbenchOrRecovery,
}: TopBarProps) {
  const en = locale === 'en'
  const shortcut = platform === 'darwin' ? '⌘K' : 'Ctrl K'
  return (
    <header className="desktop-toolbar" data-platform={platform}>
      <div className="toolbar-actions">
        <Button
          variant="ghost"
          size="small"
          onClick={onGoHome}
          title={en ? 'Back to Home' : '返回主页'}
        >
          {inWorkbenchOrRecovery ? <Layers size={14} /> : <Home size={14} />}
          {en ? 'Home' : '主页'}
        </Button>
        <Button variant="outline" size="small" onClick={onOpenCommandPalette}>
          <Search size={13} />
          {en ? 'Search tools' : '快速找工具'}
          <kbd>{shortcut}</kbd>
        </Button>
      </div>
      <span className="toolbar-status">{statusTitle}</span>
      <SegmentedControl<Theme>
        className="theme-switch"
        aria-label={locale === 'en' ? 'Theme' : '主题'}
        size="small"
        value={theme}
        onChange={onThemeChange}
        options={AVAILABLE_THEMES.map((value) => ({ value, label: labels[value][locale] }))}
      />
    </header>
  )
}
