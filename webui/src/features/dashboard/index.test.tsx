import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import type { Permission } from '@/lib/permissions'
import { Dashboard } from '.'

const perms = vi.hoisted(() => ({ current: new Set<Permission>() }))
const getSunoDashboardStats = vi.hoisted(() => vi.fn())

vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))
vi.mock('@/lib/session', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/session')>()),
  useCan: () => (p: Permission) => perms.current.has(p),
}))
vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  getSunoDashboardStats,
}))

describe('Dashboard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    perms.current = new Set()
  })

  it('skips fetching and renders a friendly notice when usage:read is missing', async () => {
    const screen = await render(withQueryClient(<Dashboard />))

    await expect
      .element(screen.getByText('Welcome to Suno2API'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Refresh' }))
      .not.toBeInTheDocument()
    expect(getSunoDashboardStats).not.toHaveBeenCalled()
  })

  it('shows an error state with retry when dashboard stats fail', async () => {
    perms.current = new Set(['usage:read'])
    getSunoDashboardStats.mockRejectedValue(new Error('network down'))
    const screen = await render(withQueryClient(<Dashboard />))

    await expect
      .element(screen.getByText('Could not load dashboard statistics.'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Retry' }))
      .toBeInTheDocument()
  })
})
