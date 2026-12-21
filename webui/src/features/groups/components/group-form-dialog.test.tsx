import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import type { GroupWithCounts } from '../data/types'
import { GroupFormDialog } from './group-form-dialog'

const mutateCreate = vi.fn()
const mutateUpdate = vi.fn()

vi.mock('../api', () => ({
  useCreateGroup: () => ({ mutate: mutateCreate, isPending: false }),
  useUpdateGroup: () => ({ mutate: mutateUpdate, isPending: false }),
}))

describe('GroupFormDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('offers real v6 models and preserves unknown existing models on save', async () => {
    const editing: GroupWithCounts = {
      id: 'g_1',
      name: 'Alpha',
      description: 'Test group',
      dispatch: 'inherit',
      priorityOrder: 'inherit',
      models: ['v6', 'custom-future-v7'],
      allowedTiers: [],
      createdAt: '2026-11-01T00:00:00Z',
      accountCount: 1,
      keyCount: 1,
      waitingTasks: 0,
    }

    const screen = await render(
      withQueryClient(
        <GroupFormDialog target={editing} names={['Alpha']} onClose={vi.fn()} />
      )
    )

    await expect
      .element(screen.getByText('v6', { exact: true }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('v6-mini', { exact: true }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('v6-wild', { exact: true }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('custom-future-v7', { exact: true }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('suno-v5.5-turbo'))
      .not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    expect(mutateUpdate).toHaveBeenCalledWith(
      {
        id: 'g_1',
        input: {
          name: 'Alpha',
          description: 'Test group',
          dispatch: 'inherit',
          priorityOrder: 'inherit',
          models: ['v6', 'custom-future-v7'],
          allowedTiers: [],
        },
      },
      expect.any(Object)
    )
  })
})
