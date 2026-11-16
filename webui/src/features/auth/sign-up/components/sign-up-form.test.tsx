import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, type RenderResult } from 'vitest-browser-react'
import { type Locator, userEvent } from 'vitest/browser'
import { SignUpForm } from './sign-up-form'

const register = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  register,
}))

describe('SignUpForm', () => {
  let screen: RenderResult
  let emailInput: Locator
  let passwordInput: Locator
  let confirmPasswordInput: Locator
  let submitButton: Locator
  const onRegistered = vi.fn()

  beforeEach(async () => {
    vi.clearAllMocks()
    register.mockResolvedValue({ data: { status: 'verification_sent' } })

    screen = await render(
      withQueryClient(<SignUpForm onRegistered={onRegistered} />)
    )
    emailInput = screen.getByRole('textbox', { name: /^Email$/i })
    passwordInput = screen.getByLabelText(/^Password$/i)
    confirmPasswordInput = screen.getByLabelText(/^Confirm Password$/i)
    submitButton = screen.getByRole('button', { name: /^Create Account$/i })
  })

  it('validates required fields, length and matching passwords', async () => {
    await userEvent.click(submitButton)
    await expect
      .element(screen.getByText('Please enter your email.'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('Please enter your password.'))
      .toBeInTheDocument()

    await userEvent.fill(passwordInput, 'short')
    await userEvent.fill(confirmPasswordInput, 'other')
    await userEvent.click(submitButton)
    await expect
      .element(screen.getByText('Password must be at least 8 characters long.'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText("Passwords don't match."))
      .toBeInTheDocument()
    expect(register).not.toHaveBeenCalled()
  })

  it('registers and reports the outcome', async () => {
    await userEvent.fill(emailInput, 'new@example.com')
    await userEvent.fill(passwordInput, 'longenough')
    await userEvent.fill(confirmPasswordInput, 'longenough')
    await userEvent.click(submitButton)

    await vi.waitFor(() =>
      expect(onRegistered).toHaveBeenCalledWith(
        'verification_sent',
        'new@example.com'
      )
    )
    // An empty display name is left out of the request.
    expect(register).toHaveBeenCalledWith(
      expect.objectContaining({
        body: { email: 'new@example.com', password: 'longenough' },
      })
    )
  })

  it('shows email_taken on the email field', async () => {
    register.mockRejectedValue(apiError(409, { code: 'email_taken' }))

    await userEvent.fill(emailInput, 'taken@example.com')
    await userEvent.fill(passwordInput, 'longenough')
    await userEvent.fill(confirmPasswordInput, 'longenough')
    await userEvent.click(submitButton)

    await expect
      .element(emailInput)
      .toHaveAccessibleDescription('This email address is already registered.')
    expect(onRegistered).not.toHaveBeenCalled()
  })

  it('shows a failure of the whole form as a toast', async () => {
    register.mockRejectedValue(apiError(403, { code: 'registration_closed' }))

    await userEvent.fill(emailInput, 'new@example.com')
    await userEvent.fill(passwordInput, 'longenough')
    await userEvent.fill(confirmPasswordInput, 'longenough')
    await userEvent.click(submitButton)

    await expect
      .element(
        screen
          .getByRole('region', { name: /Notifications/ })
          .getByText('Registration is currently closed.')
      )
      .toBeVisible()
    expect(onRegistered).not.toHaveBeenCalled()
  })
})
