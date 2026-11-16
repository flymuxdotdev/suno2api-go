import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { PasswordCard } from './change-password'

const changePassword = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  changePassword,
}))

async function openAndSubmit() {
  const screen = await render(withQueryClient(<PasswordCard />))
  await userEvent.click(screen.getByRole('button', { name: 'Change password' }))
  const dialog = screen.getByRole('dialog')
  await userEvent.fill(dialog.getByLabelText('Current password'), 'old-pass')
  await userEvent.fill(dialog.getByLabelText('New password'), 'new-pass-123')
  await userEvent.fill(
    dialog.getByLabelText('Confirm Password'),
    'new-pass-123'
  )
  await userEvent.click(dialog.getByRole('button', { name: 'Change password' }))
  return { screen, dialog }
}

describe('PasswordCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('opens the form in a dialog and clears it on cancel', async () => {
    const screen = await render(withQueryClient(<PasswordCard />))

    await userEvent.click(
      screen.getByRole('button', { name: 'Change password' })
    )
    const dialog = screen.getByRole('dialog')
    await expect.element(dialog).toBeInTheDocument()

    const current = dialog.getByLabelText('Current password')
    await userEvent.fill(current, 'typed-secret')
    await userEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await expect.element(dialog).not.toBeInTheDocument()

    // Reopening starts from an empty form.
    await userEvent.click(
      screen.getByRole('button', { name: 'Change password' })
    )
    await expect
      .element(screen.getByRole('dialog').getByLabelText('Current password'))
      .toHaveValue('')
  })

  it('checks that the new passwords match before submitting', async () => {
    const screen = await render(withQueryClient(<PasswordCard />))
    await userEvent.click(
      screen.getByRole('button', { name: 'Change password' })
    )
    const dialog = screen.getByRole('dialog')

    await userEvent.fill(dialog.getByLabelText('Current password'), 'old-pass')
    await userEvent.fill(dialog.getByLabelText('New password'), 'new-pass-123')
    await userEvent.fill(
      dialog.getByLabelText('Confirm Password'),
      'new-pass-456'
    )
    await userEvent.click(
      dialog.getByRole('button', { name: 'Change password' })
    )

    await expect
      .element(dialog.getByText("Passwords don't match."))
      .toBeInTheDocument()
  })

  it('shows a wrong current password under that field', async () => {
    changePassword.mockRejectedValue(
      apiError(400, { code: 'invalid_password' })
    )
    const { dialog } = await openAndSubmit()

    await expect
      .element(dialog.getByLabelText('Current password'))
      .toHaveAccessibleDescription('The password is incorrect.')
  })

  it('shows other failures as a toast and keeps the dialog open', async () => {
    changePassword.mockRejectedValue(apiError(429, { code: 'rate_limited' }))
    const { screen, dialog } = await openAndSubmit()

    await expect
      .element(
        screen
          .getByRole('region', { name: /Notifications/ })
          .getByText('Too many attempts. Please wait a moment and try again.')
      )
      .toBeVisible()
    await expect.element(dialog).toBeInTheDocument()
    await expect
      .element(dialog.getByLabelText('Current password'))
      .not.toHaveAccessibleDescription()
  })
})
