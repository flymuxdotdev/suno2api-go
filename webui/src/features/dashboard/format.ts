import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

/** Number formatters for the current UI language. */
export function useNumberFormat() {
  const { i18n } = useTranslation()
  const lang = i18n.resolvedLanguage
  return useMemo(() => {
    const plain = new Intl.NumberFormat(lang)
    const compact = new Intl.NumberFormat(lang, {
      notation: 'compact',
      maximumFractionDigits: 1,
    })
    const percent = new Intl.NumberFormat(lang, {
      style: 'percent',
      maximumFractionDigits: 1,
    })
    return {
      number: (n: number) => plain.format(n),
      compact: (n: number) => compact.format(n),
      /** `ratio` in 0…1. */
      percent: (ratio: number) => percent.format(ratio),
    }
  }, [lang])
}

/** Success share of `tasks`, 1 when there were none. */
export function successRate(tasks: number, failed: number) {
  return tasks === 0 ? 1 : (tasks - failed) / tasks
}

/** Shared Recharts tooltip look, following the theme. */
export const tooltipStyle = {
  contentStyle: {
    background: 'var(--popover)',
    color: 'var(--popover-foreground)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius)',
    fontSize: 12,
  },
  labelStyle: { color: 'var(--muted-foreground)', marginBottom: 4 },
  cursor: { fill: 'var(--muted)', opacity: 0.5 },
} as const
