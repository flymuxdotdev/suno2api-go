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
  voiceInstancesPerGroup: 2,
  voiceIdleAfterSeconds: 604800,
  voiceDormantAfterSeconds: 2592000,
  voiceSlotReleaseThresholdPercent: 90,
  voiceDormantSweepIntervalSeconds: 0,
  voiceWaitTimeoutSeconds: 900,
  fileIdleRetentionSeconds: 0,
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
  it('shows voice times in days and hours and saves them in seconds', async () => {
    const screen = await render(
      withQueryClient(
        <SunoTuningSettingsForm settings={SETTINGS} readOnly={false} />
      )
    )

    const idle = screen.getByLabelText('Voice idle after (days)')
    const dormant = screen.getByLabelText('Voice dormant after (days)')
    const sweep = screen.getByLabelText('Dormant voice sweep interval (h)')
    await expect.element(idle).toHaveValue('7')
    await expect.element(dormant).toHaveValue('30')
    await expect.element(sweep).toHaveValue('0')

    await userEvent.clear(idle)
    await userEvent.type(idle, '3')
    await userEvent.clear(dormant)
    await userEvent.type(dormant, '10.5')
    await userEvent.clear(sweep)
    await userEvent.type(sweep, '6')
    const copies = screen.getByLabelText('Voice copies per group')
    await userEvent.clear(copies)
    await userEvent.type(copies, '4')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() =>
      expect(sdk.updateSunoTuningSettings).toHaveBeenCalledOnce()
    )
    const body = sdk.updateSunoTuningSettings.mock.calls[0][0].body
    expect(body.voiceIdleAfterSeconds).toBe(3 * 86400)
    expect(body.voiceDormantAfterSeconds).toBe(10.5 * 86400)
    expect(body.voiceDormantSweepIntervalSeconds).toBe(6 * 3600)
    expect(body.voiceInstancesPerGroup).toBe(4)
    expect(body.voiceSlotReleaseThresholdPercent).toBe(90)
    expect(body.voiceWaitTimeoutSeconds).toBe(900)
    expect(body.fileIdleRetentionSeconds).toBe(0)
  })

  it('sends the file idle cleanup in seconds, from days', async () => {
    const screen = await render(
      withQueryClient(
        <SunoTuningSettingsForm settings={SETTINGS} readOnly={false} />
      )
    )
    const files = screen.getByLabelText('Delete idle files after (days)')
    await expect.element(files).toHaveValue('0')
    await userEvent.clear(files)
    await userEvent.type(files, '30')
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() =>
      expect(sdk.updateSunoTuningSettings).toHaveBeenCalledOnce()
    )
    const body = sdk.updateSunoTuningSettings.mock.calls[0][0].body
    expect(body.fileIdleRetentionSeconds).toBe(30 * 86400)
  })
})
