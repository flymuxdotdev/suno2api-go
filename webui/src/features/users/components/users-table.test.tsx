import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { makeUser } from './test-fixtures'
import { UsersPrimaryButtons } from './users-primary-buttons'
import { UsersProvider } from './users-provider'
import { UsersTable } from './users-table'

const sdk = vi.hoisted(() => ({
  listUsers: vi.fn(),
  listRoles: vi.fn(),
}))
const granted = vi.hoisted(() => ({ codes: new Set<string>() }))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('@/lib/session', () => ({
  useCan: () => (permission: string) => granted.codes.has(permission),
}))

const users = [
  makeUser({ id: 'u1', email: 'alice@example.com', totpEnabled: true }),
  makeUser({
    id: 'u2',
    email: 'bob@example.com',
    displayName: '',
    status: 'disabled',
    roles: [{ id: 'r1', code: 'superadmin', name: 'Super', isSuper: true }],
  }),
]

function renderUsers(search = {}) {
  const navigate = vi.fn()
  const screen = render(
    withQueryClient(
      <UsersProvider>
        <UsersPrimaryButtons />
        <UsersTable search={search} navigate={navigate} />
      </UsersProvider>
    )
  )
  return { screen, navigate }
}

describe('UsersTable', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.listUsers.mockResolvedValue({
      data: { items: users, total: 45, page: 1, pageSize: 20 },
    })
    sdk.listRoles.mockResolvedValue({ data: { roles: [] } })
  })

  it('renders the page from the server and its paging', async () => {
    granted.codes = new Set(['user:read'])
    const { screen, navigate } = renderUsers({ q: 'example', status: 'active' })
    const { getByText } = await screen

    await expect.element(getByText('alice@example.com')).toBeInTheDocument()
    await expect.element(getByText('bob@example.com')).toBeInTheDocument()
    await expect.element(getByText('Total: 45')).toBeInTheDocument()
    // 45 users at 20 a page: pages 1 to 3, on the first.
    await expect
      .element((await screen).getByRole('button', { name: 'Go to page 1' }))
      .toHaveAttribute('aria-current', 'page')
    await expect
      .element((await screen).getByRole('button', { name: 'Go to page 3' }))
      .toBeInTheDocument()
    expect(sdk.listUsers).toHaveBeenCalledWith(
      expect.objectContaining({
        query: expect.objectContaining({
          page: 1,
          pageSize: 20,
          q: 'example',
          status: 'active',
        }),
      })
    )

    await userEvent.click(
      (await screen).getByRole('button', { name: 'Go to next page' })
    )
    const update = navigate.mock.calls[0][0].search
    expect(update({ q: 'example' })).toEqual({
      q: 'example',
      page: 2,
      pageSize: undefined,
    })
  })

  it('hides add and row actions for read-only users', async () => {
    granted.codes = new Set(['user:read'])
    const { screen } = renderUsers()
    const { getByText, getByRole } = await screen

    await expect.element(getByText('alice@example.com')).toBeInTheDocument()
    await expect
      .element(getByRole('button', { name: 'Add User' }))
      .not.toBeInTheDocument()
    await expect
      .element(getByRole('button', { name: /Actions for/ }).first())
      .not.toBeInTheDocument()
  })

  it('offers the actions that fit each row with user:create/update', async () => {
    granted.codes = new Set(['user:read', 'user:create', 'user:update'])
    const { screen } = renderUsers()
    const { getByRole } = await screen

    await expect
      .element(getByRole('button', { name: 'Add User' }))
      .toBeInTheDocument()

    await userEvent.click(
      getByRole('button', { name: 'Actions for alice@example.com' })
    )
    await expect
      .element(getByRole('menuitem', { name: /Disable/ }))
      .toBeInTheDocument()
    await expect
      .element(getByRole('menuitem', { name: /Reset 2FA/ }))
      .toBeInTheDocument()
    await userEvent.keyboard('{Escape}')

    await userEvent.click(
      getByRole('button', { name: 'Actions for bob@example.com' })
    )
    await expect
      .element(getByRole('menuitem', { name: /Enable/ }))
      .toBeInTheDocument()
    await expect
      .element(getByRole('menuitem', { name: /Reset 2FA/ }))
      .not.toBeInTheDocument()
  })

  it('shows the role filter only with role:read', async () => {
    granted.codes = new Set(['user:read'])
    const first = renderUsers()
    await expect
      .element((await first.screen).getByLabelText('Filter by status'))
      .toBeInTheDocument()
    await expect
      .element((await first.screen).getByLabelText('Filter by role'))
      .not.toBeInTheDocument()
    expect(sdk.listRoles).not.toHaveBeenCalled()
  })
})
