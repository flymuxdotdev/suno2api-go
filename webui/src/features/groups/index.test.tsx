import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import type { Permission } from '@/lib/permissions'
import { Groups } from '.'
import type { GroupWithCounts } from './data/types'

const perms = vi.hoisted(() => ({ current: new Set<Permission>() }))

vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))
vi.mock('@/lib/session', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/session')>()),
  useCan: () => (p: Permission) => perms.current.has(p),
}))

const sampleGroups: GroupWithCounts[] = [
  {
    id: 'g_1',
    name: 'Default',
    description: 'General pool',
    dispatch: 'inherit',
    priorityOrder: 'inherit',
    models: ['v6'],
    allowedTiers: [],
    createdAt: '2026-11-01T00:00:00Z',
    accountCount: 2,
    keyCount: 1,
    waitingTasks: 3,
  },
]

vi.mock('./api', () => ({
  useGroupPool: () => ({
    data: { groups: sampleGroups, ungroupedWaitingTasks: 2 },
    isPending: false,
    isFetching: false,
    refetch: vi.fn(),
  }),
  useGroups: () => ({
    data: sampleGroups,
    isPending: false,
    isFetching: false,
    refetch: vi.fn(),
  }),
  useDeleteGroups: () => ({ mutate: vi.fn(), isPending: false }),
  useCreateGroup: () => ({ mutate: vi.fn(), isPending: false }),
  useUpdateGroup: () => ({ mutate: vi.fn(), isPending: false }),
}))

describe('Groups', () => {
  beforeEach(() => {
    perms.current = new Set()
  })

  it('hides write and delete controls for read-only users and omits sample badge', async () => {
    perms.current = new Set(['group:read'])
    const screen = await render(withQueryClient(<Groups />))

    await expect.element(screen.getByText('Default')).toBeInTheDocument()
    await expect
      .element(screen.getByText('Ungrouped queue: 2'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('3', { exact: true }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('Sample data'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'New group' }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('checkbox', { name: 'Select all' }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Actions for Default' }))
      .not.toBeInTheDocument()
  })

  it('shows create and row controls when permitted', async () => {
    perms.current = new Set(['group:read', 'group:create', 'group:delete'])
    const screen = await render(withQueryClient(<Groups />))

    await expect
      .element(screen.getByRole('button', { name: 'New group' }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('checkbox', { name: 'Select all' }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Actions for Default' }))
      .toBeInTheDocument()
  })
})
