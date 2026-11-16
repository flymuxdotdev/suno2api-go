import { msg } from '@/i18n/msg'

/**
 * Color presets shown in the theme drawer. Each value is written to
 * <body data-theme-preset> and styled in styles/graphite.css.
 * `swatches` preview the sidebar → accent pair as a gradient.
 */
export const themePresets = [
  {
    value: 'graphite',
    label: msg('Graphite'),
    swatches: ['rgb(24 27 31)', '#f2721a'],
  },
  {
    value: 'graphite-light',
    label: msg('Graphite Light'),
    swatches: ['#f7f7f8', '#f2721a'],
  },
] as const

export type ThemePreset = (typeof themePresets)[number]['value']

export const DEFAULT_THEME_PRESET: ThemePreset = 'graphite'

export function isThemePreset(value: unknown): value is ThemePreset {
  return themePresets.some((p) => p.value === value)
}
