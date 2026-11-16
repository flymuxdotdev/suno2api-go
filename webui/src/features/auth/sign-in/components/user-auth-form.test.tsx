import { apiError } from '@/test-utils/api'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, type RenderResult } from 'vitest-browser-react'
import { type Locator, userEvent } from 'vitest/browser'
import { UserAuthForm } from './user-auth-form'

const navigate = vi.fn()
const completeSignIn = vi.fn()
const sdk = vi.hoisted(() => ({
  login: vi.fn(),
  resendVerification: vi.fn(),
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('../../use-complete-sign-in', () => ({
  useCompleteSignIn: () => completeSignIn,
}))

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useNavigate: () => navigate,
    Link: ({
      children,
      to,
      className,
    }: {
      children?: React.ReactNode
      to: string
      className?: string
    }) => (
      <a href={to} className={className}>
        {children}
      </a>
    ),
  }
})

describe('UserAuthForm', () => {
  let screen: RenderResult
  let emailInput: Locator
  let passwordInput: Locator
  let signInButton: Locator

  async function renderForm(redirectTo?: string) {
    screen = await render(
      withQueryClient(<UserAuthForm redirectTo={redirectTo} />)
    )
    emailInput = screen.getByRole('textbox', { name: /^Email$/i })
    passwordInput = screen.getByLabelText(/^Password$/i)
    signInButton = screen.getByRole('button', { name: /^Sign in$/i })
  }

  async function submit(email = 'a@b.com', password = 'secret123') {
    await userEvent.fill(emailInput, email)
    await userEvent.fill(passwordInput, password)
    await userEvent.click(signInButton)
  }

  beforeEach(() => {
    vi.clearAllMocks()
    sdk.login.mockResolvedValue({ data: { status: 'ok' } })
    sdk.resendVerification.mockResolvedValue({ data: undefined })
  })

  it('renders fields and the forgot password link', async () => {
    await renderForm()
    await expect.element(emailInput).toBeInTheDocument()
    await expect.element(passwordInput).toBeInTheDocument()
    await expect
      .element(screen.getByText(/^Forgot password\?$/i))
      .toBeInTheDocument()
  })

  it('shows validation messages when submitting empty form', async () => {
    await renderForm()
    await userEvent.click(signInButton)

    await expect
      .element(screen.getByText('Please enter your email.'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('Please enter your password.'))
      .toBeInTheDocument()
    expect(sdk.login).not.toHaveBeenCalled()
  })

  it('signs in and completes with the redirect target', async () => {
    await renderForm('/profile')
    await submit()

    await vi.waitFor(() =>
      expect(completeSignIn).toHaveBeenCalledWith('/profile')
    )
    expect(sdk.login).toHaveBeenCalledWith(
      expect.objectContaining({
        body: { email: 'a@b.com', password: 'secret123' },
      })
    )
  })

  it('goes to the 2FA step when a code is required', async () => {
    sdk.login.mockResolvedValue({ data: { status: 'totp_required' } })
    await renderForm('/users')
    await submit()

    await vi.waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: '/otp',
        search: { redirect: '/users' },
      })
    )
    expect(completeSignIn).not.toHaveBeenCalled()
  })

  it('shows wrong credentials as a toast', async () => {
    sdk.login.mockRejectedValue(apiError(401, { code: 'invalid_credentials' }))
    await renderForm()
    await submit()

    await expect
      .element(
        screen
          .getByRole('region', { name: /Notifications/ })
          .getByText('Incorrect email or password.')
      )
      .toBeVisible()
  })

  it('offers to resend the verification email', async () => {
    sdk.login.mockRejectedValue(apiError(403, { code: 'email_not_verified' }))
    await renderForm()
    await submit('new@b.com')

    const resend = screen.getByRole('button', {
      name: /Resend verification email/i,
    })
    // The toast slides in; click once it has arrived.
    await expect.element(resend).toBeInViewport({ ratio: 1 })
    await userEvent.click(resend)
    await vi.waitFor(() =>
      expect(sdk.resendVerification).toHaveBeenCalledWith(
        expect.objectContaining({ body: { email: 'new@b.com' } })
      )
    )
  })
})
