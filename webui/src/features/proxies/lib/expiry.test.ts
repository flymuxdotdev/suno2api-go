import { describe, expect, it } from 'vitest'
import { expiryFromDateInput, expiryToDateInput } from './expiry'

describe('proxy expiry date', () => {
  it('round-trips a date through the form without moving it', () => {
    for (const day of ['2026-01-01', '2026-06-15', '2026-12-31']) {
      const stored = expiryFromDateInput(day)
      expect(expiryToDateInput(stored)).toBe(day)
      expect(
        expiryToDateInput(expiryFromDateInput(expiryToDateInput(stored)))
      ).toBe(day)
    }
  })

  it('shows the local calendar date of the stored instant', () => {
    const local = new Date(2026, 2, 5, 0, 0, 0)
    expect(expiryToDateInput(local.toISOString())).toBe('2026-03-05')
  })

  it('treats an empty or invalid value as no expiry', () => {
    expect(expiryToDateInput(null)).toBe('')
    expect(expiryToDateInput('not a date')).toBe('')
    expect(expiryFromDateInput('')).toBeNull()
  })
})
