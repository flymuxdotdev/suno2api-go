import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { makeRole, makeUser } from './test-fixtures'
import { UsersActionDialog } from './users-action-dialog'

const sdk = vi.hoisted(() => ({
  createUser: vi.fn(),
  updateUser: vi.fn(),
  listRoles: vi.fn(),
}))
const granted = vi.hoisted(() => ({ codes: new Set<string>() }))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('@/lib/session', () => ({
  useCan: () => (permission: string) => granted.codes.has(permission),
  useMe: () => ({ data: { user: { id: 'me' }, isSuper: false } }),
}))

const editor = makeRole()

function renderDialog(props: Partial<Parameters<typeof UsersActionDialog>[0]>) {
  const onOpenChange = vi.fn()
  const screen = render(
    withQueryClient(
      <UsersActionDialog open onOpenChange={onOpenChange} {...props} />
    )
  )
  return { screen, onOpenChange }
}

describe('UsersActionDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    granted.codes = new Set(['user:create', 'user:update', 'role:read'])
    sdk.listRoles.mockResolvedValue({ data: { roles: [editor] } })
    sdk.createUser.mockImplementation(async ({ body }) => ({
      data: makeUser({ email: body.email }),
    }))
    sdk.updateUser.mockResolvedValue({ data: makeUser() })
  })

  describe('create', () => {
    it('requires email and password', async () => {
      const { screen } = renderDialog({})
      const { getByRole, getByText } = await screen

      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await expect.element(getByText('Email is required.')).toBeInTheDocument()
      await expect
        .element(getByText('Password is required.'))
        .toBeInTheDocument()
      expect(sdk.createUser).not.toHaveBeenCalled()
    })

    it('rejects passwords shorter than 8 characters', async () => {
      const { screen } = renderDialog({})
      const { getByRole, getByLabelText, getByText } = await screen

      await userEvent.fill(
        getByRole('textbox', { name: 'Email' }),
        'bob@example.com'
      )
      await userEvent.fill(getByLabelText('Password'), 'short')
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await expect
        .element(getByText('Password must be between 8 and 128 characters.'))
        .toBeInTheDocument()
      expect(sdk.createUser).not.toHaveBeenCalled()
    })

    it('posts the new user with the selected roles', async () => {
      const { screen, onOpenChange } = renderDialog({})
      const { getByRole, getByLabelText } = await screen

      await userEvent.fill(
        getByRole('textbox', { name: 'Email' }),
        'bob@example.com'
      )
      await userEvent.fill(
        getByRole('textbox', { name: 'Display Name' }),
        'Bob'
      )
      await userEvent.fill(getByLabelText('Password'), 'S3cretpass')
      await userEvent.click(getByRole('combobox', { name: 'Roles' }))
      await userEvent.click(getByRole('option', { name: /Editors/ }))
      // The list stays open for picking more; Escape closes just the list.
      await userEvent.keyboard('{Escape}')
      await expect
        .element(getByRole('combobox', { name: 'Roles' }))
        .toHaveTextContent('Editors')
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await vi.waitFor(() => expect(sdk.createUser).toHaveBeenCalledOnce())
      expect(sdk.createUser).toHaveBeenCalledWith(
        expect.objectContaining({
          body: {
            email: 'bob@example.com',
            password: 'S3cretpass',
            displayName: 'Bob',
            status: 'active',
            roleIds: [editor.id],
          },
        })
      )
      await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
    })

    it('hides the role picker and sends no roles without role:read', async () => {
      granted.codes = new Set(['user:create'])
      const { screen } = renderDialog({})
      const { getByRole, getByLabelText, getByText } = await screen

      await expect.element(getByText('Display Name')).toBeInTheDocument()
      await expect.element(getByText('Roles')).not.toBeInTheDocument()

      await userEvent.fill(
        getByRole('textbox', { name: 'Email' }),
        'bob@example.com'
      )
      await userEvent.fill(getByLabelText('Password'), 'S3cretpass')
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await vi.waitFor(() => expect(sdk.createUser).toHaveBeenCalledOnce())
      expect(sdk.createUser.mock.calls[0][0].body.roleIds).toBeUndefined()
      expect(sdk.listRoles).not.toHaveBeenCalled()
    })

    it('shows email_taken on the email field', async () => {
      sdk.createUser.mockRejectedValue(
        apiError(409, { code: 'email_taken', message: 'taken' })
      )
      const { screen } = renderDialog({})
      const { getByRole, getByLabelText, getByText } = await screen

      await userEvent.fill(
        getByRole('textbox', { name: 'Email' }),
        'bob@example.com'
      )
      await userEvent.fill(getByLabelText('Password'), 'S3cretpass')
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await expect
        .element(getByText('This email address is already registered.'))
        .toBeInTheDocument()
    })
  })

  describe('edit', () => {
    const user = makeUser({
      id: 'user-42',
      displayName: 'Alice',
      roles: [
        { id: editor.id, code: 'editor', name: 'Editors', isSuper: false },
      ],
    })

    it('keeps the email read-only and omits an empty password', async () => {
      const { screen } = renderDialog({ currentRow: user })
      const { getByRole } = await screen

      await expect
        .element(getByRole('textbox', { name: 'Email' }))
        .toBeDisabled()
      // The user's role shows in the field once the roles load.
      await expect
        .element(getByRole('combobox', { name: 'Roles' }))
        .toHaveTextContent('Editors')

      await userEvent.fill(
        getByRole('textbox', { name: 'Display Name' }),
        'Alice Liddell'
      )
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await vi.waitFor(() => expect(sdk.updateUser).toHaveBeenCalledOnce())
      expect(sdk.updateUser).toHaveBeenCalledWith(
        expect.objectContaining({
          path: { id: 'user-42' },
          body: {
            displayName: 'Alice Liddell',
            status: 'active',
            roleIds: [editor.id],
          },
        })
      )
    })

    it('sends a new password when one is entered', async () => {
      const { screen } = renderDialog({ currentRow: user })
      const { getByRole, getByLabelText } = await screen

      // The user's role shows in the field once the roles load.
      await expect
        .element(getByRole('combobox', { name: 'Roles' }))
        .toHaveTextContent('Editors')
      await userEvent.fill(getByLabelText('New Password'), 'An0therpass')
      await userEvent.click(getByRole('button', { name: /Save changes/i }))

      await vi.waitFor(() => expect(sdk.updateUser).toHaveBeenCalledOnce())
      expect(sdk.updateUser.mock.calls[0][0].body).toEqual({
        displayName: 'Alice',
        status: 'active',
        roleIds: [editor.id],
        password: 'An0therpass',
      })
    })
  })
})
