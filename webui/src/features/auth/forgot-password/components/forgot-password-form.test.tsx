import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, type RenderResult } from 'vitest-browser-react'
import { userEvent, type Locator } from 'vitest/browser'
import { ForgotPasswordForm } from './forgot-password-form'

const forgotPassword = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  forgotPassword,
}))

describe('ForgotPasswordForm', () => {
  let screen: RenderResult
  let emailInput: Locator
  let continueButton: Locator
  const onSent = vi.fn()

  beforeEach(async () => {
    vi.clearAllMocks()
    forgotPassword.mockResolvedValue({ data: undefined })

    screen = await render(
      withQueryClient(<ForgotPasswordForm onSent={onSent} />)
    )
    emailInput = screen.getByRole('textbox', { name: /^Email$/i })
    continueButton = screen.getByRole('button', { name: /^Continue$/i })
  })

  it('shows validation when submitting empty form', async () => {
    await userEvent.click(continueButton)
    await expect
      .element(screen.getByText(/^Please enter your email\.$/i))
      .toBeInTheDocument()
    expect(forgotPassword).not.toHaveBeenCalled()
  })

  it('requests a reset link and reports the address', async () => {
    await userEvent.fill(emailInput, 'a@b.com')
    await userEvent.click(continueButton)

    await vi.waitFor(() => expect(onSent).toHaveBeenCalledWith('a@b.com'))
    expect(forgotPassword).toHaveBeenCalledWith(
      expect.objectContaining({ body: { email: 'a@b.com' } })
    )
  })
})
