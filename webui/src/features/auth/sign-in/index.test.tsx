import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { SignIn } from '.'

const search = vi.hoisted(() => ({
  value: {} as { redirect?: string; sso_error?: string; password?: number },
}))
const sdk = vi.hoisted(() => ({ getAuthConfig: vi.fn() }))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useSearch: () => search.value,
  useNavigate: () => vi.fn(),
  Link: ({ children, to }: { children?: React.ReactNode; to: string }) => (
    <a href={to}>{children}</a>
  ),
}))

vi.mock('../use-complete-sign-in', () => ({ useCompleteSignIn: () => vi.fn() }))

const config = (over: object) => ({
  data: {
    registrationEnabled: false,
    emailVerificationRequired: true,
    ssoEnabled: true,
    ssoButtonLabel: 'Casdoor',
    passwordLoginEnabled: true,
    ...over,
  },
})

describe('SignIn', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    search.value = {}
  })

  it('offers the password form and the provider', async () => {
    search.value = { redirect: '/users?page=2' }
    sdk.getAuthConfig.mockResolvedValue(config({}))
    const screen = await render(withQueryClient(<SignIn />))

    const sso = screen.getByRole('link', { name: 'Sign in with Casdoor' })
    await expect
      .element(sso)
      .toHaveAttribute(
        'href',
        '/api/auth/oidc/start?redirect=%2Fusers%3Fpage%3D2'
      )
    await expect.element(screen.getByLabelText('Password')).toBeInTheDocument()
  })

  it('shows only the provider when single sign-on is the only way', async () => {
    sdk.getAuthConfig.mockResolvedValue(config({ passwordLoginEnabled: false }))
    const screen = await render(withQueryClient(<SignIn />))

    await expect
      .element(screen.getByRole('link', { name: 'Sign in with Casdoor' }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByLabelText('Password'))
      .not.toBeInTheDocument()
  })

  it('keeps the emergency password form at ?password=1', async () => {
    search.value = { password: 1 }
    sdk.getAuthConfig.mockResolvedValue(config({ passwordLoginEnabled: false }))
    const screen = await render(withQueryClient(<SignIn />))
    await expect.element(screen.getByLabelText('Password')).toBeInTheDocument()
  })

  it('explains a failed single sign-on', async () => {
    search.value = { sso_error: 'sso_no_account' }
    sdk.getAuthConfig.mockResolvedValue(config({}))
    const screen = await render(withQueryClient(<SignIn />))
    await expect
      .element(screen.getByRole('alert'))
      .toHaveTextContent(/no account for your email address/)
  })
})
