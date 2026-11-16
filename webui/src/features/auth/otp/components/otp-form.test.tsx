import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, type RenderResult } from 'vitest-browser-react'
import { type Locator, userEvent } from 'vitest/browser'
import { OtpForm } from './otp-form'

const navigate = vi.fn()
const completeSignIn = vi.fn()
const loginTotp = vi.hoisted(() => vi.fn())

vi.mock('@tanstack/react-router', async (orig) => {
  const actual = await orig<typeof import('@tanstack/react-router')>()
  return { ...actual, useNavigate: () => navigate }
})

vi.mock('../../use-complete-sign-in', () => ({
  useCompleteSignIn: () => completeSignIn,
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  loginTotp,
}))

describe('OtpForm', () => {
  let screen: RenderResult
  let otpInput: Locator
  let verifyButton: Locator

  beforeEach(async () => {
    vi.clearAllMocks()
    loginTotp.mockResolvedValue({ data: { status: 'ok' } })

    screen = await render(withQueryClient(<OtpForm redirectTo='/users' />))
    otpInput = screen.getByLabelText(/^One-Time Password$/i)
    verifyButton = screen.getByRole('button', { name: /^Verify$/i })
  })

  it('disables Verify until 6 digits are entered', async () => {
    await expect.element(verifyButton).toBeDisabled()

    await userEvent.fill(otpInput, '12345')
    await expect.element(verifyButton).toBeDisabled()

    await userEvent.fill(otpInput, '123456')
    await expect.element(verifyButton).toBeEnabled()
  })

  it('submits the code and completes the sign-in', async () => {
    await userEvent.fill(otpInput, '123456')
    await userEvent.click(verifyButton)

    await vi.waitFor(() =>
      expect(completeSignIn).toHaveBeenCalledWith('/users')
    )
    expect(loginTotp).toHaveBeenCalledWith(
      expect.objectContaining({ body: { code: '123456' } })
    )
  })

  it('can submit a recovery code instead', async () => {
    await userEvent.click(
      screen.getByRole('button', { name: /Use a recovery code instead/i })
    )
    await userEvent.fill(
      screen.getByRole('textbox', { name: /^Recovery code$/i }),
      ' abcd-efgh '
    )
    await userEvent.click(screen.getByRole('button', { name: /^Verify$/i }))

    await vi.waitFor(() =>
      expect(loginTotp).toHaveBeenCalledWith(
        expect.objectContaining({ body: { recoveryCode: 'abcd-efgh' } })
      )
    )
  })

  it('shows a wrong code under the code input', async () => {
    loginTotp.mockRejectedValue(apiError(401, { code: 'totp_invalid' }))

    await userEvent.fill(otpInput, '123456')
    await userEvent.click(verifyButton)

    await expect
      .element(otpInput)
      .toHaveAccessibleDescription('The authentication code is incorrect.')
    expect(completeSignIn).not.toHaveBeenCalled()
  })

  it('shows other failures as a toast', async () => {
    loginTotp.mockRejectedValue(apiError(429, { code: 'rate_limited' }))

    await userEvent.fill(otpInput, '123456')
    await userEvent.click(verifyButton)

    await expect
      .element(
        screen
          .getByRole('region', { name: /Notifications/ })
          .getByText('Too many attempts. Please wait a moment and try again.')
      )
      .toBeVisible()
    await expect.element(otpInput).not.toHaveAccessibleDescription()
  })

  it('starts over when the pending sign-in expired', async () => {
    loginTotp.mockRejectedValue(apiError(401, { code: 'login_expired' }))

    await userEvent.fill(otpInput, '123456')
    await userEvent.click(verifyButton)

    await vi.waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: '/sign-in',
        search: { redirect: '/users' },
      })
    )
  })
})
