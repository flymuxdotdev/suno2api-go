import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { AuthSettingsForm } from './auth-settings-form'

const sdk = vi.hoisted(() => ({ updateAuthSettings: vi.fn() }))

// Keep the module's other exports: the generated query helpers import them.
vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

const SETTINGS = {
  registrationEnabled: true,
  emailVerificationRequired: true,
  publicBaseUrl: 'http://localhost:5173',
  sessionTtlSeconds: 604800,
  emailVerifyTtlSeconds: 86400,
  passwordResetTtlSeconds: 3600,
  enableDocs: false,
}

describe('AuthSettingsForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.updateAuthSettings.mockResolvedValue({ data: SETTINGS })
  })

  it('saves the toggled switches', async () => {
    const screen = await render(
      withQueryClient(<AuthSettingsForm settings={SETTINGS} readOnly={false} />)
    )

    const save = screen.getByRole('button', { name: 'Save changes' })
    await expect.element(save).toBeDisabled()

    await userEvent.click(
      screen.getByRole('switch', { name: /Allow registration/ })
    )
    await expect.element(save).toBeEnabled()
    await userEvent.click(save)

    await vi.waitFor(() =>
      expect(sdk.updateAuthSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateAuthSettings.mock.calls[0][0].body).toEqual({
      ...SETTINGS,
      registrationEnabled: false,
    })
  })

  it('is read-only without setting:update', async () => {
    const screen = await render(
      withQueryClient(<AuthSettingsForm settings={SETTINGS} readOnly />)
    )

    await expect
      .element(screen.getByRole('switch', { name: /Allow registration/ }))
      .toBeDisabled()
    await expect
      .element(
        screen.getByRole('switch', { name: /Require email verification/ })
      )
      .toBeDisabled()
    await expect
      .element(screen.getByRole('button', { name: 'Save changes' }))
      .not.toBeInTheDocument()
    await expect
      .element(
        screen.getByText('You can view these settings but not change them.')
      )
      .toBeVisible()
  })
})
