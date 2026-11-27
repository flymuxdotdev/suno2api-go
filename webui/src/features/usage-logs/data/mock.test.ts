import { describe, expect, it } from 'vitest'
import { mockUsageLogs } from './mock'
import type { UsageFilters } from './types'

const ALL: UsageFilters = {
  range: '30d',
  q: '',
  status: 'all',
  operation: 'all',
  model: 'all',
  keyId: 'all',
  accountId: 'all',
  failoverOnly: false,
}

describe('mockUsageLogs', () => {
  it('narrows by range', () => {
    const month = mockUsageLogs(ALL)
    const day = mockUsageLogs({ ...ALL, range: '24h' })
    expect(day.length).toBeLessThan(month.length)
  })

  it('finds calls that moved to another account', () => {
    const rows = mockUsageLogs({ ...ALL, failoverOnly: true })
    expect(rows.length).toBeGreaterThan(0)
    expect(rows.every((l) => l.attempts.length > 1)).toBe(true)
    // Every attempt but the last failed on an account fault.
    for (const l of rows)
      expect(
        l.attempts.slice(0, -1).every((a) => a.outcome !== 'success')
      ).toBe(true)
  })

  it('filters by an account any attempt used and by search', () => {
    const first = mockUsageLogs({ ...ALL, failoverOnly: true })[0]
    const tried = first.attempts[0].accountId
    const byAccount = mockUsageLogs({ ...ALL, accountId: tried })
    expect(byAccount.some((l) => l.id === first.id)).toBe(true)
    expect(mockUsageLogs({ ...ALL, q: first.id }).map((l) => l.id)).toEqual([
      first.id,
    ])
  })

  it('records no upstream credits for failed calls and no attempt without an account', () => {
    const failed = mockUsageLogs({ ...ALL, status: 'failed' })
    expect(failed.every((l) => l.credits === 0)).toBe(true)
    for (const l of failed.filter((l) => l.errorType === 'no_account'))
      expect(l.attempts).toHaveLength(0)
  })
})
