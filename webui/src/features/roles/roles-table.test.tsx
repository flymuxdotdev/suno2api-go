import type { RoleOut } from '@/client/types.gen'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { type Permission } from '@/lib/permissions'
import { RolesTable } from './roles-table'

const granted = vi.hoisted(() => ({ codes: [] as string[] }))

vi.mock('@/lib/session', () => ({
  useCan: () => (permission: Permission) => granted.codes.includes(permission),
}))

const base = {
  description: '',
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
}

const ROLES: RoleOut[] = [
  {
    ...base,
    id: 'super',
    code: 'superadmin',
    name: 'Super admin',
    isBuiltin: true,
    isSuper: true,
    permissions: [],
    userCount: 1,
  },
  {
    ...base,
    id: 'user',
    code: 'user',
    name: 'User',
    isBuiltin: true,
    isSuper: false,
    permissions: [],
    userCount: 3,
  },
  {
    ...base,
    id: 'ops',
    code: 'ops',
    name: 'Operations',
    isBuiltin: false,
    isSuper: false,
    permissions: ['user:read', 'role:read'],
    userCount: 0,
  },
]

describe('RolesTable', () => {
  beforeEach(() => {
    granted.codes = ['role:read', 'role:update', 'role:delete']
  })

  it('shows badges and permission counts', async () => {
    const screen = await render(
      <RolesTable roles={ROLES} isLoading={false} onAction={vi.fn()} />
    )

    await expect.element(screen.getByText('All permissions')).toBeVisible()
    await expect.element(screen.getByText('2 permissions')).toBeVisible()
    await expect.element(screen.getByText('0 permissions')).toBeVisible()
    await expect
      .element(screen.getByText('Super', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByText('Built-in', { exact: true }).first())
      .toBeVisible()
  })

  it('never offers delete for built-in roles, nor edit for the super role', async () => {
    const onAction = vi.fn()
    const screen = await render(
      <RolesTable roles={ROLES} isLoading={false} onAction={onAction} />
    )

    await userEvent.click(
      screen.getByRole('button', { name: 'Actions for Super admin' })
    )
    await expect
      .element(screen.getByRole('menuitem', { name: 'View details' }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('menuitem', { name: 'Edit' }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('menuitem', { name: 'Delete' }))
      .not.toBeInTheDocument()
    await userEvent.keyboard('{Escape}')

    await userEvent.click(
      screen.getByRole('button', { name: 'Actions for User' })
    )
    await expect
      .element(screen.getByRole('menuitem', { name: 'Edit' }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('menuitem', { name: 'Delete' }))
      .not.toBeInTheDocument()
    await userEvent.keyboard('{Escape}')

    await userEvent.click(
      screen.getByRole('button', { name: 'Actions for Operations' })
    )
    await userEvent.click(screen.getByRole('menuitem', { name: 'Delete' }))
    expect(onAction).toHaveBeenCalledWith('delete', ROLES[2])
  })

  it('offers only View without role:update and role:delete', async () => {
    granted.codes = ['role:read']
    const onAction = vi.fn()
    const screen = await render(
      <RolesTable roles={ROLES} isLoading={false} onAction={onAction} />
    )

    await userEvent.click(
      screen.getByRole('button', { name: 'Actions for Operations' })
    )
    await expect
      .element(screen.getByRole('menuitem', { name: 'Delete' }))
      .not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('menuitem', { name: 'View details' })
    )
    expect(onAction).toHaveBeenCalledWith('view', ROLES[2])
  })

  it('pages the roles 20 at a time', async () => {
    const many: RoleOut[] = Array.from({ length: 25 }, (_, i) => ({
      ...base,
      id: `r${i + 1}`,
      code: `role_${i + 1}`,
      name: `Role ${i + 1}`,
      isBuiltin: false,
      isSuper: false,
      permissions: [],
      userCount: 0,
    }))
    const screen = await render(
      <RolesTable roles={many} isLoading={false} onAction={vi.fn()} />
    )

    await expect.element(screen.getByText('Total: 25')).toBeInTheDocument()
    await expect
      .element(screen.getByText('Role 20', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByText('Role 21', { exact: true }))
      .not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Go to page 2' }))
    await expect
      .element(screen.getByText('Role 25', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByText('Role 1', { exact: true }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: 'Go to next page' }))
      .toBeDisabled()
  })
})
