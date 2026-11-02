import { createContext } from 'react'

export type Theme = 'light' | 'dark'

const KEY = 'nocone-theme'

// Stored choice first, then the system setting. Storage can be blocked, so it's optional.
export function initialTheme(): Theme {
  try {
    const saved = localStorage.getItem(KEY)
    if (saved === 'light' || saved === 'dark') return saved
  } catch {
    // Fall through to the system setting.
  }
  return matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

export function applyTheme(theme: Theme, persist = false) {
  document.documentElement.dataset.theme = theme
  if (!persist) return
  try {
    localStorage.setItem(KEY, theme)
  } catch {
    // The choice just won't be remembered.
  }
}

export function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}

export const ThemeContext = createContext<Theme>('light')
