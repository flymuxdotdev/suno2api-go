import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { UsageLogs } from '.'
import { mockUsageFacets, mockUsageLogs } from './data/mock'
import type { UsageFilters } from './data/types'

// The header needs the app shell (sidebar); the page is what is tested.
vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))
vi.mock('./api', () => ({
  useUsageLogs: (filters: UsageFilters) => ({
    data: mockUsageLogs(filters),
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
  }),
  useUsageFacets: () => ({
    data: mockUsageFacets(),
    isLoading: false,
  }),
  useUsageClipMedia: () => ({ data: undefined, isLoading: false }),
}))

describe('UsageLogs', () => {
  it('opens a call with its attempt trail', async () => {
    const screen = await render(withQueryClient(<UsageLogs />))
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
