import type { VoiceSettings } from '@/client/types.gen'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { VoiceSettingsForm } from './voice-settings-form'

const sdk = vi.hoisted(() => ({
  updateVoiceSettings: vi.fn(),
  testVoiceSettings: vi.fn(),
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

const PROVIDERS: VoiceSettings['providers'] = [
  {
    id: 'openai_compatible',
    models: [],
    languages: ['*'],
    customModel: true,
    optionalApiKey: true,
    requiresBaseUrl: true,
  },
  {
    id: 'siliconflow',
    models: ['IndexTeam/IndexTTS-2', 'FunAudioLLM/CosyVoice2-0.5B'],
    languages: ['en', 'zh'],
    customModel: false,
    optionalApiKey: false,
    requiresBaseUrl: false,
  },
  {
    id: 'volcengine',
    models: [],
    languages: ['de', 'en', 'es', 'fr', 'ja', 'ko', 'pt', 'zh'],
    customModel: false,
    optionalApiKey: false,
    requiresBaseUrl: false,
  },
]

const BASE_SETTINGS: VoiceSettings = {
  enabled: false,
  provider: 'volcengine',
  baseUrl: '',
  apiKeySet: false,
  timeoutSeconds: 60,
  aacSupported: true,
  model: '',
  providers: PROVIDERS,
}

describe('VoiceSettingsForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.updateVoiceSettings.mockResolvedValue({ data: BASE_SETTINGS })
    sdk.testVoiceSettings.mockResolvedValue({
      data: {
        ok: true,
        provider: 'openai_compatible',
        latencyMs: 18,
        error: '',
      },
    })
  })

  it('requires API key to test cloud providers when none is saved', async () => {
    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={BASE_SETTINGS} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByRole('button', { name: 'Test connection' }))
      .toBeDisabled()

    await userEvent.type(screen.getByLabelText('API key'), 'volc-secret')
    await expect
      .element(screen.getByRole('button', { name: 'Test connection' }))
      .toBeEnabled()
  })

  it('supports openai_compatible with free-form model, HTTP localhost URL, and optional API key', async () => {
    const selfHosted: VoiceSettings = {
      ...BASE_SETTINGS,
      enabled: true,
      provider: 'openai_compatible',
      baseUrl: 'http://127.0.0.1:8080/v1',
      model: 'my-local-tts',
      apiKeySet: false,
    }
    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={selfHosted} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByLabelText('API key (optional)'))
      .toBeVisible()
    await expect
      .element(screen.getByRole('button', { name: 'Test connection' }))
      .toBeEnabled()

    // Test connection works without API key.
    await userEvent.click(
      screen.getByRole('button', { name: 'Test connection' })
    )
    await vi.waitFor(() => expect(sdk.testVoiceSettings).toHaveBeenCalledOnce())
    expect(sdk.testVoiceSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'openai_compatible',
      baseUrl: 'http://127.0.0.1:8080/v1',
      model: 'my-local-tts',
      apiKey: '',
    })

    // Edit custom model and save.
    const modelInput = screen.getByLabelText('Cloning model')
    await userEvent.clear(modelInput)
    await userEvent.type(modelInput, 'IndexTeam/IndexTTS-2')

    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateVoiceSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateVoiceSettings.mock.calls[0][0].body).toMatchObject({
      enabled: true,
      provider: 'openai_compatible',
      baseUrl: 'http://127.0.0.1:8080/v1',
      model: 'IndexTeam/IndexTTS-2',
      apiKey: '',
    })
  })

  it('disables Test connection for openai_compatible when baseUrl is empty', async () => {
    const selfHostedEmpty: VoiceSettings = {
      ...BASE_SETTINGS,
      provider: 'openai_compatible',
      baseUrl: '',
      model: '',
    }
    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={selfHostedEmpty} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByRole('button', { name: 'Test connection' }))
      .toBeDisabled()

    await userEvent.type(
      screen.getByLabelText('API endpoint'),
      'http://192.168.1.10:9880/v1'
    )
    await expect
      .element(screen.getByRole('button', { name: 'Test connection' }))
      .toBeEnabled()
  })

  it('clears typed apiKey and invalidates previous test result when switching provider or editing fields', async () => {
    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={BASE_SETTINGS} readOnly={false} />
      )
    )

    // Type an API key for Volcengine and run a connection test.
    const apiKeyInput = screen.getByLabelText('API key')
    await userEvent.type(apiKeyInput, 'volc-secret-do-not-leak')
    await userEvent.click(
      screen.getByRole('button', { name: 'Test connection' })
    )
    await expect.element(screen.getByText('Connected (18 ms)')).toBeVisible()

    // Editing a key field immediately invalidates the stale test banner.
    await userEvent.type(
      screen.getByLabelText('API endpoint'),
      'https://custom.example.com'
    )
    await expect
      .element(screen.getByText('Connected (18 ms)'))
      .not.toBeInTheDocument()

    // Switch provider to OpenAI-compatible: typed API key must be cleared.
    await userEvent.click(screen.getByLabelText('Cloning provider'))
    await userEvent.click(
      screen.getByRole('option', { name: 'OpenAI-compatible (Self-hosted)' })
    )

    await expect
      .element(screen.getByLabelText('API key (optional)'))
      .toHaveValue('')
    await expect.element(screen.getByLabelText('API endpoint')).toHaveValue('')

    // Saving openai_compatible after typing endpoint must NOT leak the old Volcengine key.
    await userEvent.type(
      screen.getByLabelText('API endpoint'),
      'http://127.0.0.1:8080/v1'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateVoiceSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateVoiceSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'openai_compatible',
      baseUrl: 'http://127.0.0.1:8080/v1',
      apiKey: '',
    })
  })

  it('requires baseUrl when saving enabled openai_compatible settings', async () => {
    const selfHostedDisabled: VoiceSettings = {
      ...BASE_SETTINGS,
      enabled: false,
      provider: 'openai_compatible',
      baseUrl: '',
    }
    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={selfHostedDisabled} readOnly={false} />
      )
    )

    await userEvent.click(
      screen.getByRole('switch', { name: 'Enable automatic voice rebuilding' })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await expect
      .element(screen.getByText('API endpoint is required.'))
      .toBeVisible()
    expect(sdk.updateVoiceSettings).not.toHaveBeenCalled()
  })

  it('does not attach a delayed test result from provider A after switching to provider B', async () => {
    let resolveDelayed!: (value: {
      data: { ok: boolean; provider: string; latencyMs: number; error: string }
    }) => void
    sdk.testVoiceSettings.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDelayed = resolve
        })
    )

    const screen = await render(
      withQueryClient(
        <VoiceSettingsForm settings={BASE_SETTINGS} readOnly={false} />
      )
    )

    await userEvent.type(screen.getByLabelText('API key'), 'volc-key-a')
    await userEvent.click(
      screen.getByRole('button', { name: 'Test connection' })
    )
    await vi.waitFor(() => expect(sdk.testVoiceSettings).toHaveBeenCalledOnce())

    // Switch to provider B while provider A's test request is still in flight.
    await userEvent.click(screen.getByLabelText('Cloning provider'))
    await userEvent.click(
      screen.getByRole('option', { name: 'OpenAI-compatible (Self-hosted)' })
    )
    await userEvent.type(
      screen.getByLabelText('API endpoint'),
      'http://127.0.0.1:8080/v1'
    )

    // Now resolve provider A's delayed success response.
    resolveDelayed({
      data: { ok: true, provider: 'volcengine', latencyMs: 25, error: '' },
    })
    await Promise.resolve()

    await expect
      .element(screen.getByText('Connected (25 ms)'))
      .not.toBeInTheDocument()
  })
})
