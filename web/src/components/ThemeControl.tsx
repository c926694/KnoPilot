import { useEffect, useState } from 'react'
import { Monitor, Moon, Sun } from 'lucide-react'
import { Icon } from './ui'

const themeKey = 'knopilot.theme'
const systemTheme = window.matchMedia('(prefers-color-scheme: dark)')
const themeOptions = { light: ['浅色', Sun], dark: ['深色', Moon], system: ['跟随系统', Monitor] } as const
type Theme = keyof typeof themeOptions

function readTheme(): Theme {
  const value = localStorage.getItem(themeKey)
  return value === 'light' || value === 'dark' ? value : 'system'
}

function applyTheme(theme: Theme) {
  document.documentElement.dataset.theme = theme === 'system' ? (systemTheme.matches ? 'dark' : 'light') : theme
}

applyTheme(readTheme())

export function ThemeControl() {
  const [theme, setTheme] = useState(readTheme)
  const [label, glyph] = themeOptions[theme]

  useEffect(() => {
    const update = () => applyTheme(theme)
    update()
    systemTheme.addEventListener('change', update)
    return () => systemTheme.removeEventListener('change', update)
  }, [theme])

  return <label className="theme-control" title={`显示主题 · ${label}`}>
    <Icon icon={glyph} size={17} /><span className="sidebar-copy">{label}</span>
    <select aria-label="显示主题" value={theme} onChange={event => {
      const value = event.target.value as Theme
      localStorage.setItem(themeKey, value)
      setTheme(value)
    }}>
      {Object.entries(themeOptions).map(([value, [name]]) => <option key={value} value={value}>{name}</option>)}
    </select>
  </label>
}
