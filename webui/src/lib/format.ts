import { useCallback, useMemo } from 'react'
import { format, formatDistanceToNowStrict } from 'date-fns'
import { dateLocale } from '@/i18n/languages'
import { useTranslation } from 'react-i18next'

/** Formats an ISO timestamp from the API for the current UI language. */
export function useFormatDateTime() {
  const { i18n } = useTranslation()
  const locale = dateLocale(i18n.resolvedLanguage)
  return useCallback(
    (value: string) => format(new Date(value), 'PP p', { locale }),
    [locale]
  )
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
export function useNumbers() {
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
