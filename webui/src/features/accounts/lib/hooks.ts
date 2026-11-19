import { useCallback, useEffect, useMemo, useState } from 'react'
import { formatDistanceToNowStrict } from 'date-fns'
import { dateLocale } from '@/i18n/languages'
import { useTranslation } from 'react-i18next'

/** The current time, ticking once a second (for cooldown countdowns). */
export function useNow(intervalMs = 1000) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(timer)
  }, [intervalMs])
  return now
}

/** "3 minutes ago" in the UI language; "just now" under 10 seconds. */
export function useRelativeTime() {
  const { t, i18n } = useTranslation()
  const locale = dateLocale(i18n.resolvedLanguage)
  return useCallback(
    (iso: string) => {
      const date = new Date(iso)
      if (Math.abs(Date.now() - date.getTime()) < 10_000) return t('just now')
      return formatDistanceToNowStrict(date, { addSuffix: true, locale })
    },
    [t, locale]
  )
}

/** Number formatters for the current UI language. */
export function useAccountNumbers() {
  const { i18n } = useTranslation()
  const lang = i18n.resolvedLanguage
  return useMemo(() => {
    const plain = new Intl.NumberFormat(lang)
    const compact = new Intl.NumberFormat(lang, {
      notation: 'compact',
      maximumFractionDigits: 1,
    })
    return {
      number: (n: number) => plain.format(n),
      compact: (n: number) => compact.format(n),
    }
  }, [lang])
}

/** "Dec 15" style dates in the UI language. */
export function useShortDate() {
  const { i18n } = useTranslation()
  const lang = i18n.resolvedLanguage
  return useCallback(
    (iso: string) =>
      new Date(iso).toLocaleDateString(lang, {
        month: 'short',
        day: 'numeric',
      }),
    [lang]
  )
}

/** "Dec 15, 2026" style dates in the UI language. */
export function useLongDate() {
  const { i18n } = useTranslation()
  const lang = i18n.resolvedLanguage
  return useCallback(
    (iso: string) =>
      new Date(iso).toLocaleDateString(lang, {
        year: 'numeric',
        month: 'short',
        day: 'numeric',
      }),
    [lang]
  )
}
