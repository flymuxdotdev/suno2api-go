import { useCallback, useEffect, useState } from 'react'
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
