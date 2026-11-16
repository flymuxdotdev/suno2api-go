import { useCallback } from 'react'
import { format } from 'date-fns'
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
