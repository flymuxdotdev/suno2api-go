import type { OidcSettings } from '@/client/types.gen'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { OidcSettingsForm } from './oidc-settings-form'

const sdk = vi.hoisted(() => ({
  updateOidcSettings: vi.fn(),
  testOidcSettings: vi.fn(),
  listRoles: vi.fn(),
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('@/lib/session', () => ({ useCan: () => () => false }))

const SAVED: OidcSettings = {
  enabled: true,
  buttonLabel: 'Casdoor',
  issuer: 'https://sso.example.com',
  clientId: 'console',
  clientSecretSet: true,
  scopes: [],
  autoCreateUsers: false,
  defaultRoleId: '',
  allowedEmailDomains: ['example.com'],
  passwordLoginDisabled: false,
  allowUnverifiedEmail: false,
  redirectUrl: 'https://console.example.com/auth/oidc/callback',
}

describe('OidcSettingsForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.updateOidcSettings.mockResolvedValue({ data: SAVED })
  })

  it('keeps the stored secret unless a new one is typed', async () => {
    const screen = await render(
      withQueryClient(<OidcSettingsForm settings={SAVED} readOnly={false} />)
    )
    await expect
      .element(screen.getByLabelText('Redirect URI', { exact: true }))
      .toHaveValue(SAVED.redirectUrl)
    await expect
      .element(screen.getByLabelText('Client secret'))
      .toHaveAttribute('placeholder', 'Saved. Leave empty to keep it.')

    const domains = screen.getByLabelText('Allowed email domains')
    await userEvent.clear(domains)
    await userEvent.type(domains, 'example.com,  example.org')
    await userEvent.type(screen.getByLabelText('Scopes'), 'profile email')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() =>
      expect(sdk.updateOidcSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateOidcSettings.mock.calls[0][0].body).toMatchObject({
      clientSecret: '',
      defaultRoleId: '',
      scopes: ['profile', 'email'],
      allowedEmailDomains: ['example.com', 'example.org'],
      allowUnverifiedEmail: false,
    })
  })

  it('unlocks Require verified email only when auto-create is on', async () => {
    const screen = await render(
      withQueryClient(<OidcSettingsForm settings={SAVED} readOnly={false} />)
    )
    const verifySwitch = screen.getByRole('switch', {
      name: /Require verified email/,
    })
    await expect.element(verifySwitch).toBeChecked()
    await expect.element(verifySwitch).toBeDisabled()

    await userEvent.click(
      screen.getByRole('switch', { name: /Create accounts on first sign-in/ })
    )
    await expect.element(verifySwitch).toBeEnabled()
    await userEvent.click(verifySwitch)
    await expect.element(verifySwitch).not.toBeChecked()
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() =>
      expect(sdk.updateOidcSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateOidcSettings.mock.calls[0][0].body).toMatchObject({
      autoCreateUsers: true,
      allowUnverifiedEmail: true,
    })
  })

  it('offers single-sign-on-only only while single sign-on is on', async () => {
    const screen = await render(
      withQueryClient(
        <OidcSettingsForm
          settings={{ ...SAVED, enabled: false }}
          readOnly={false}
        />
      )
    )
    const only = screen.getByRole('switch', { name: /Single sign-on only/ })
    await expect.element(only).toBeDisabled()
    await userEvent.click(
      screen.getByRole('switch', { name: /Enable single sign-on/ })
    )
    await expect.element(only).toBeEnabled()
  })
})
