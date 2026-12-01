import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { UsageLogs } from '.'
import { mockUsageFacets, mockUsageLogs } from './data/mock'
import type { UsageFilters } from './data/types'
import { formatUsageModel } from './lib/labels'

const useUsageLogsSpy = vi.hoisted(() => vi.fn())

// The header needs the app shell (sidebar); the page is what is tested.
vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))
vi.mock('./api', () => ({
  useUsageLogs: (
    filters: UsageFilters,
    page: { index: number; size: number }
  ) => {
    useUsageLogsSpy(filters, page)
    const all = mockUsageLogs(filters)
    return {
      data: {
        logs: all.slice(page.index * page.size, (page.index + 1) * page.size),
        total: all.length,
      },
      isPending: false,
      isFetching: false,
      isError: false,
      refetch: vi.fn(),
    }
  },
  useUsageFacets: () => ({
    data: mockUsageFacets(),
    isLoading: false,
  }),
  useUsageClipMedia: () => ({ data: undefined, isLoading: false }),
}))

describe('formatUsageModel', () => {
  it('shows original -> target when mapped and single model otherwise', () => {
    expect(formatUsageModel('v6-mini', 'chirp-v3-0')).toEqual({
      text: 'chirp-v3-0 → v6-mini',
      mapped: true,
      requested: 'chirp-v3-0',
      target: 'v6-mini',
    })
    expect(formatUsageModel('v6', 'v6')).toEqual({
      text: 'v6',
      mapped: false,
      requested: 'v6',
      target: 'v6',
    })
    expect(formatUsageModel('v6', '')).toEqual({
      text: 'v6',
      mapped: false,
      requested: '',
      target: 'v6',
    })
  })
})

describe('UsageLogs', () => {
  it('opens a call with its attempt trail', async () => {
    useUsageLogsSpy.mockClear()
    const screen = await render(withQueryClient(<UsageLogs />))
    expect(useUsageLogsSpy).toHaveBeenCalledWith(expect.any(Object), {
      index: 0,
      size: 20,
    })

    await userEvent.click(screen.getByRole('button', { name: 'Failover only' }))

    const row = screen.getByRole('row', { name: /Open call/ }).first()
    await expect.element(row).toBeInTheDocument()
    await userEvent.click(row)

    await expect
      .element(
        screen.getByRole('heading', { name: /moved to another account/ })
      )
      .toBeInTheDocument()
    await expect.element(screen.getByText('#2')).toBeInTheDocument()
  })
})
