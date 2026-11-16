import type { Permission, Role } from '@/client/types.gen'
import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { RoleSheet } from './role-sheet'

const sdk = vi.hoisted(() => ({
  listPermissions: vi.fn(),
  createRole: vi.fn(),
  updateRole: vi.fn(),
}))

// Keep the module's other exports: the generated query helpers import them.
vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

const PERMISSIONS: Permission[] = [
  { code: 'user:read', group: 'user', description: 'View users' },
  { code: 'user:create', group: 'user', description: 'Create users' },
  { code: 'role:read', group: 'role', description: 'View roles' },
  { code: 'setting:read', group: 'setting', description: 'View settings' },
  { code: 'report:export', group: 'report', description: 'Export reports' },
]

const role = (overrides: Partial<Role>): Role => ({
  id: 'r1',
  code: 'support',
  name: 'Support',
  description: '',
  isBuiltin: false,
  isSuper: false,
  permissions: [],
  userCount: 0,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  ...overrides,
})

describe('RoleSheet', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.listPermissions.mockResolvedValue({
      data: { permissions: PERMISSIONS },
    })
    sdk.createRole.mockResolvedValue({ data: role({}) })
    sdk.updateRole.mockResolvedValue({ data: role({}) })
  })

  it('groups permissions and creates a role with the checked ones', async () => {
    const onOpenChange = vi.fn()
    const screen = await render(
      withQueryClient(
        <RoleSheet open onOpenChange={onOpenChange} mode='create' />
      )
    )

    // Known groups and codes are translated; unknown ones fall back.
    await expect.element(screen.getByText('User management')).toBeVisible()
    await expect.element(screen.getByText('Role management')).toBeVisible()
    await expect
      .element(screen.getByText('report', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('checkbox', { name: /Export reports/ }))
      .toBeVisible()

    await userEvent.fill(screen.getByRole('textbox', { name: 'Code' }), 'ops')
    await userEvent.fill(
      screen.getByRole('textbox', { name: 'Role name' }),
      'Operations'
    )
    // Select all in "User management", then one more.
    await userEvent.click(
      screen.getByRole('checkbox', { name: 'Select all in User management' })
    )
    await userEvent.click(
      screen.getByRole('checkbox', { name: /View system settings/ })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Create role' }))

    await vi.waitFor(() => expect(sdk.createRole).toHaveBeenCalledOnce())
    expect(sdk.createRole.mock.calls[0][0].body).toEqual({
      code: 'ops',
      name: 'Operations',
      description: '',
      permissions: ['user:read', 'user:create', 'setting:read'],
    })
    await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  })

  it('rejects an invalid code before calling the API', async () => {
    const screen = await render(
      withQueryClient(<RoleSheet open onOpenChange={vi.fn()} mode='create' />)
    )

    await userEvent.fill(screen.getByRole('textbox', { name: 'Code' }), 'Ops!')
    await userEvent.fill(
      screen.getByRole('textbox', { name: 'Role name' }),
      'Ops'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Create role' }))

    await expect
      .element(screen.getByText(/lowercase letters, digits or underscores/))
      .toBeVisible()
    expect(sdk.createRole).not.toHaveBeenCalled()
  })

  it('shows role_code_taken on the code field', async () => {
    sdk.createRole.mockRejectedValue(
      apiError(409, { code: 'role_code_taken', message: 'taken' })
    )
    const screen = await render(
      withQueryClient(<RoleSheet open onOpenChange={vi.fn()} mode='create' />)
    )

    await userEvent.fill(screen.getByRole('textbox', { name: 'Code' }), 'ops')
    await userEvent.fill(
      screen.getByRole('textbox', { name: 'Role name' }),
      'Ops'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Create role' }))

    await expect
      .element(screen.getByText('A role with this code already exists.'))
      .toBeVisible()
  })

  it('updates name, description and permissions but not the code', async () => {
    const screen = await render(
      withQueryClient(
        <RoleSheet
          open
          onOpenChange={vi.fn()}
          mode='edit'
          role={role({ permissions: ['user:read'] })}
        />
      )
    )

    await expect
      .element(screen.getByRole('textbox', { name: 'Code' }))
      .toBeDisabled()
    await expect
      .element(screen.getByRole('checkbox', { name: /^View users/ }))
      .toBeChecked()
    await userEvent.click(
      screen.getByRole('checkbox', { name: /View roles and permissions/ })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() => expect(sdk.updateRole).toHaveBeenCalledOnce())
    expect(sdk.updateRole.mock.calls[0][0]).toMatchObject({
      path: { id: 'r1' },
      body: {
        name: 'Support',
        description: '',
        permissions: ['user:read', 'role:read'],
      },
    })
  })

  it('counts the selected permissions overall and per group', async () => {
    const screen = await render(
      withQueryClient(
        <RoleSheet
          open
          onOpenChange={vi.fn()}
          mode='edit'
          role={role({ permissions: ['user:read'] })}
        />
      )
    )

    await expect.element(screen.getByText('Selected 1 / 5')).toBeVisible()
    const users = screen.getByRole('group', { name: 'User management' })
    await expect.element(users.getByText('1/2')).toBeVisible()

    await userEvent.click(
      screen.getByRole('checkbox', { name: /^Create users/ })
    )
    await expect.element(screen.getByText('Selected 2 / 5')).toBeVisible()
    await expect.element(users.getByText('2/2')).toBeVisible()
    await expect
      .element(
        screen.getByRole('checkbox', { name: 'Select all in User management' })
      )
      .toBeChecked()
  })

  it('shows the super role read-only with every permission checked', async () => {
    const screen = await render(
      withQueryClient(
        <RoleSheet
          open
          onOpenChange={vi.fn()}
          mode='edit'
          role={role({
            code: 'superadmin',
            name: 'Super admin',
            isBuiltin: true,
            isSuper: true,
          })}
        />
      )
    )

    const viewUsers = screen.getByRole('checkbox', { name: /^View users/ })
    await expect.element(viewUsers).toBeChecked()
    await expect.element(viewUsers).toBeDisabled()
    await expect
      .element(screen.getByRole('textbox', { name: 'Role name' }))
      .toBeDisabled()
    await expect
      .element(screen.getByRole('button', { name: 'Save changes' }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Close' }).first())
      .toBeVisible()
  })
})
