import { createContext, useContext, useEffect, useState } from 'react'
import {
  DEFAULT_THEME_PRESET,
  isThemePreset,
  type ThemePreset,
} from '@/config/theme-presets'
import { getCookie, removeCookie, setCookie } from '@/lib/cookies'

// index.html reads the same cookie to set the preset before the app renders.
const PRESET_COOKIE_NAME = 'theme_preset'
const PRESET_COOKIE_MAX_AGE = 60 * 60 * 24 * 365 // 1 year

type ThemePresetContextType = {
  defaultPreset: ThemePreset
  preset: ThemePreset
  setPreset: (preset: ThemePreset) => void
  resetPreset: () => void
}

const ThemePresetContext = createContext<ThemePresetContextType | null>(null)

export function ThemePresetProvider({
  children,
}: {
  children: React.ReactNode
}) {
  const [preset, _setPreset] = useState<ThemePreset>(() => {
    const saved = getCookie(PRESET_COOKIE_NAME)
    return isThemePreset(saved) ? saved : DEFAULT_THEME_PRESET
  })

  useEffect(() => {
    document.body.setAttribute('data-theme-preset', preset)
  }, [preset])

  const setPreset = (value: ThemePreset) => {
    setCookie(PRESET_COOKIE_NAME, value, PRESET_COOKIE_MAX_AGE)
    _setPreset(value)
  }

  const resetPreset = () => {
    removeCookie(PRESET_COOKIE_NAME)
    _setPreset(DEFAULT_THEME_PRESET)
  }

  return (
    <ThemePresetContext
      value={{
        defaultPreset: DEFAULT_THEME_PRESET,
        preset,
        setPreset,
        resetPreset,
      }}
    >
      {children}
    </ThemePresetContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useThemePreset() {
  const context = useContext(ThemePresetContext)
  if (!context) {
    throw new Error('useThemePreset must be used within a ThemePresetProvider')
  }
  return context
}
