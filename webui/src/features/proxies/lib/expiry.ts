import { format } from 'date-fns'

/**
 * The local calendar date (yyyy-MM-dd) of a stored expiry instant, for a
 * date input. The form submits that date as local midnight
 * (`expiryFromDateInput`), so both directions use the same calendar.
 */
export function expiryToDateInput(expiresAt: string | null | undefined) {
  if (!expiresAt) return ''
  const date = new Date(expiresAt)
  return Number.isNaN(date.getTime()) ? '' : format(date, 'yyyy-MM-dd')
}

/** Local midnight of a date input's yyyy-MM-dd, as an ISO instant. */
export function expiryFromDateInput(value: string): string | null {
  return value ? new Date(`${value}T00:00:00`).toISOString() : null
}
