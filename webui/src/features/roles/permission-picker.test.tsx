import { useState } from 'react'
import type { PermissionOut } from '@/client/types.gen'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { groupPermissions } from './permission-labels'
import { PermissionPicker } from './permission-picker'

const PERMISSIONS: PermissionOut[] = [
  { code: 'user:read', group: 'user', description: 'View users' },
  { code: 'user:create', group: 'user', description: 'Create users' },
  { code: 'role:read', group: 'role', description: 'View roles' },
  { code: 'role:delete', group: 'role', description: 'Delete roles' },
]

function Picker({ initial = [] as string[] }) {
  const [value, setValue] = useState(initial)
  return (
    <PermissionPicker
      groups={groupPermissions(PERMISSIONS)}
      value={value}
      onChange={setValue}
    />
  )
}

describe('PermissionPicker', () => {
  it('folds and unfolds a group, and all groups at once', async () => {
    const screen = await render(<Picker />)
    const users = screen.getByRole('button', { name: /User management/ })

    await expect.element(users).toHaveAttribute('aria-expanded', 'true')
    await userEvent.click(users)
    await expect.element(users).toHaveAttribute('aria-expanded', 'false')
    await expect
      .element(screen.getByRole('checkbox', { name: /^View users/ }))
      .not.toBeInTheDocument()
    // Folded rows still count, and the group box still works.
    await userEvent.click(
      screen.getByRole('checkbox', { name: 'Select all in User management' })
    )
    await expect.element(users).toHaveTextContent('2/2')

    await userEvent.click(screen.getByRole('button', { name: 'Collapse all' }))
    await expect
      .element(screen.getByRole('button', { name: /Role management/ }))
      .toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(screen.getByRole('button', { name: 'Expand all' }))
    await expect.element(users).toHaveAttribute('aria-expanded', 'true')
  })

  it('filters by name or code across groups', async () => {
    const screen = await render(<Picker />)
    const filter = screen.getByRole('searchbox', { name: 'Filter permissions' })

    await userEvent.fill(filter, 'delete')
    await expect
      .element(screen.getByRole('checkbox', { name: /Delete roles/ }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('checkbox', { name: /View roles/ }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /User management/ }))
      .not.toBeInTheDocument()

    await userEvent.fill(filter, 'user:cr')
    await expect
      .element(screen.getByRole('checkbox', { name: /Create users/ }))
      .toBeVisible()

    await userEvent.fill(filter, 'nothing-like-this')
    await expect
      .element(screen.getByText('No permissions match.'))
      .toBeVisible()
  })

  it('does not submit the surrounding form on Enter in the filter', async () => {
    const onSubmit = vi.fn((e: React.FormEvent) => e.preventDefault())
    const screen = await render(
      <form onSubmit={onSubmit}>
        <Picker />
      </form>
    )

    await userEvent.type(
      screen.getByRole('searchbox', { name: 'Filter permissions' }),
      'users{Enter}'
    )
    expect(onSubmit).not.toHaveBeenCalled()
  })
})
