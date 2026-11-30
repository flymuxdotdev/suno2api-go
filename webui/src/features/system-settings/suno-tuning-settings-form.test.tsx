import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { SunoTuningSettingsForm } from './suno-tuning-settings-form'

const sdk = vi.hoisted(() => ({ updateSunoTuningSettings: vi.fn() }))

// Keep the module's other exports: the generated query helpers import them.
vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

const SETTINGS = {
  failoverAttempts: 3,
  cooldownRateLimitedSeconds: 120,
  cooldownOutOfCreditsSeconds: 900,
  cooldownUpstreamErrorSeconds: 60,
  cooldownTokenRefreshSeconds: 120,
  cooldownProxyInvalidSeconds: 600,
  tokenRefusalThreshold: 3,
  tokenRefusalWindowSeconds: 86400,
  refreshLockTtlSeconds: 45,
  refreshLockWaitSeconds: 15,
  clipSubmitTimeoutSeconds: 300,
  clipSubmitRetryIntervalSeconds: 15,
  clipPollTimeoutSeconds: 600,
  clipIngestTimeoutSeconds: 900,
  clipSubmitAttemptTimeoutSeconds: 180,
  clipPollAttemptTimeoutSeconds: 30,
  clipIngestAttemptTimeoutSeconds: 180,
  clipStaleAfterSeconds: 300,
  maintenanceClipSweepIntervalSeconds: 60,
}

describe('SunoTuningSettingsForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.updateSunoTuningSettings.mockResolvedValue({ data: SETTINGS })
  })

  it('refuses a submit attempt longer than a stopping worker waits', async () => {
    const screen = await render(
      withQueryClient(
        <SunoTuningSettingsForm settings={SETTINGS} readOnly={false} />
      )
    )

    const field = screen.getByLabelText('Submit attempt timeout (s)')
    await userEvent.clear(field)
    await userEvent.type(field, '240')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await expect.element(screen.getByText('At most 180 seconds.')).toBeVisible()
    expect(sdk.updateSunoTuningSettings).not.toHaveBeenCalled()

    await userEvent.clear(field)
    await userEvent.type(field, '170')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateSunoTuningSettings).toHaveBeenCalledOnce()
    )
    expect(
      sdk.updateSunoTuningSettings.mock.calls[0][0].body
        .clipSubmitAttemptTimeoutSeconds
    ).toBe(170)
  })
})
