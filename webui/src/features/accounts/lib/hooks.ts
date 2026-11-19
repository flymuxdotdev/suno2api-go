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

/** "3 minutes ago" in the UI language. */
export function useRelativeTime() {
  const { i18n } = useTranslation()
  const locale = dateLocale(i18n.resolvedLanguage)
  return useCallback(
    (iso: string) =>
      formatDistanceToNowStrict(new Date(iso), { addSuffix: true, locale }),
    [locale]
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
