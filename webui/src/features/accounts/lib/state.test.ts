import { describe, expect, it } from 'vitest'
import { mockAccounts } from '../data/mock'
import type { SunoAccount } from '../data/types'
import { SUGGESTED_ACTION, accountState, maskName } from './state'

const NOW = Date.parse('2026-11-19T12:00:00Z')
const base: SunoAccount = {
  ...mockAccounts()[0],
  status: 'active',
  statusMessage: null,
  cooldownUntil: null,
  billing: {
    credits: 100,
    monthlyUsage: 0,
    monthlyLimit: 2500,
    visualCredits: 0,
    downloadsRemaining: 0,
    billingPeriod: 'month',
    nextBillingAt: null,
    isPastDue: false,
    replenish: null,
    fetchedAt: '2026-11-19T11:59:00Z',
  },
}

describe('accountState', () => {
  it('is available when active, rested and in credit', () => {
    expect(accountState(base, NOW)).toBe('available')
  })

  it('puts the operator and the system ahead of the rest', () => {
    const cooling = { ...base, cooldownUntil: '2026-11-19T12:05:00Z' }
    expect(accountState({ ...cooling, status: 'disabled' }, NOW)).toBe(
      'disabled'
    )
    expect(accountState({ ...cooling, status: 'error' }, NOW)).toBe('error')
  })

  it('cools down only until the cooldown ends', () => {
    const cooling = { ...base, cooldownUntil: '2026-11-19T12:05:00Z' }
    expect(accountState(cooling, NOW)).toBe('cooldown')
    expect(accountState(cooling, Date.parse('2026-11-19T12:05:01Z'))).toBe(
      'available'
    )
  })

  it('is out of credits when spent or past due, not when billing is unknown', () => {
    const billing = base.billing!
    expect(
      accountState({ ...base, billing: { ...billing, credits: 0 } }, NOW)
    ).toBe('depleted')
    expect(
      accountState({ ...base, billing: { ...billing, isPastDue: true } }, NOW)
    ).toBe('depleted')
    expect(accountState({ ...base, billing: null }, NOW)).toBe('available')
  })

  it('suggests nothing for a healthy account', () => {
    expect(SUGGESTED_ACTION.available).toBeNull()
    expect(SUGGESTED_ACTION.disabled).toBe('enable')
  })
})

describe('maskName', () => {
  it('keeps two characters at each end', () => {
    expect(maskName('studio-12')).toBe('st•••12')
    expect(maskName('abc')).toBe('•••')
  })
})
