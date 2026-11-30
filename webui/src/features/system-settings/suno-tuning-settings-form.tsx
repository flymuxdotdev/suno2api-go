import { useForm } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  updateSunoTuningSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type { SunoTuningSettings } from '@/client/types.gen'
import { RotateCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { SettingsForm, SettingsGroup, TextField } from './settings-form'

type TuningValues = {
  [K in keyof SunoTuningSettings]: string
}

const DEFAULT_TUNING: SunoTuningSettings = {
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

function toValues(s: SunoTuningSettings): TuningValues {
  return {
    failoverAttempts: String(s.failoverAttempts),
    cooldownRateLimitedSeconds: String(s.cooldownRateLimitedSeconds),
    cooldownOutOfCreditsSeconds: String(s.cooldownOutOfCreditsSeconds),
    cooldownUpstreamErrorSeconds: String(s.cooldownUpstreamErrorSeconds),
    cooldownTokenRefreshSeconds: String(s.cooldownTokenRefreshSeconds),
    cooldownProxyInvalidSeconds: String(s.cooldownProxyInvalidSeconds),
    tokenRefusalThreshold: String(s.tokenRefusalThreshold),
    tokenRefusalWindowSeconds: String(s.tokenRefusalWindowSeconds),
    refreshLockTtlSeconds: String(s.refreshLockTtlSeconds),
    refreshLockWaitSeconds: String(s.refreshLockWaitSeconds),
    clipSubmitTimeoutSeconds: String(s.clipSubmitTimeoutSeconds),
    clipSubmitRetryIntervalSeconds: String(s.clipSubmitRetryIntervalSeconds),
    clipPollTimeoutSeconds: String(s.clipPollTimeoutSeconds),
    clipIngestTimeoutSeconds: String(s.clipIngestTimeoutSeconds),
    clipSubmitAttemptTimeoutSeconds: String(s.clipSubmitAttemptTimeoutSeconds),
    clipPollAttemptTimeoutSeconds: String(s.clipPollAttemptTimeoutSeconds),
    clipIngestAttemptTimeoutSeconds: String(s.clipIngestAttemptTimeoutSeconds),
    clipStaleAfterSeconds: String(s.clipStaleAfterSeconds),
    maintenanceClipSweepIntervalSeconds: String(
      s.maintenanceClipSweepIntervalSeconds
    ),
  }
}

// The backend's MaxSunoSubmitAttemptTimeout: a stopping worker waits this
// long for a submission, which would otherwise be submitted (and charged)
// again elsewhere.
const MAX_SUBMIT_ATTEMPT_SECONDS = 180

function parseIntOr(v: string, fallback: number): number {
  const n = Number.parseInt(v, 10)
  return Number.isFinite(n) ? n : fallback
}

function toBody(v: TuningValues): SunoTuningSettings {
  return {
    failoverAttempts: parseIntOr(
      v.failoverAttempts,
      DEFAULT_TUNING.failoverAttempts
    ),
    cooldownRateLimitedSeconds: parseIntOr(
      v.cooldownRateLimitedSeconds,
      DEFAULT_TUNING.cooldownRateLimitedSeconds
    ),
    cooldownOutOfCreditsSeconds: parseIntOr(
      v.cooldownOutOfCreditsSeconds,
      DEFAULT_TUNING.cooldownOutOfCreditsSeconds
    ),
    cooldownUpstreamErrorSeconds: parseIntOr(
      v.cooldownUpstreamErrorSeconds,
      DEFAULT_TUNING.cooldownUpstreamErrorSeconds
    ),
    cooldownTokenRefreshSeconds: parseIntOr(
      v.cooldownTokenRefreshSeconds,
      DEFAULT_TUNING.cooldownTokenRefreshSeconds
    ),
    cooldownProxyInvalidSeconds: parseIntOr(
      v.cooldownProxyInvalidSeconds,
      DEFAULT_TUNING.cooldownProxyInvalidSeconds
    ),
    tokenRefusalThreshold: parseIntOr(
      v.tokenRefusalThreshold,
      DEFAULT_TUNING.tokenRefusalThreshold
    ),
    tokenRefusalWindowSeconds: parseIntOr(
      v.tokenRefusalWindowSeconds,
      DEFAULT_TUNING.tokenRefusalWindowSeconds
    ),
    refreshLockTtlSeconds: parseIntOr(
      v.refreshLockTtlSeconds,
      DEFAULT_TUNING.refreshLockTtlSeconds
    ),
    refreshLockWaitSeconds: parseIntOr(
      v.refreshLockWaitSeconds,
      DEFAULT_TUNING.refreshLockWaitSeconds
    ),
    clipSubmitTimeoutSeconds: parseIntOr(
      v.clipSubmitTimeoutSeconds,
      DEFAULT_TUNING.clipSubmitTimeoutSeconds
    ),
    clipSubmitRetryIntervalSeconds: parseIntOr(
      v.clipSubmitRetryIntervalSeconds,
      DEFAULT_TUNING.clipSubmitRetryIntervalSeconds
    ),
    clipPollTimeoutSeconds: parseIntOr(
      v.clipPollTimeoutSeconds,
      DEFAULT_TUNING.clipPollTimeoutSeconds
    ),
    clipIngestTimeoutSeconds: parseIntOr(
      v.clipIngestTimeoutSeconds,
      DEFAULT_TUNING.clipIngestTimeoutSeconds
    ),
    clipSubmitAttemptTimeoutSeconds: parseIntOr(
      v.clipSubmitAttemptTimeoutSeconds,
      DEFAULT_TUNING.clipSubmitAttemptTimeoutSeconds
    ),
    clipPollAttemptTimeoutSeconds: parseIntOr(
      v.clipPollAttemptTimeoutSeconds,
      DEFAULT_TUNING.clipPollAttemptTimeoutSeconds
    ),
    clipIngestAttemptTimeoutSeconds: parseIntOr(
      v.clipIngestAttemptTimeoutSeconds,
      DEFAULT_TUNING.clipIngestAttemptTimeoutSeconds
    ),
    clipStaleAfterSeconds: parseIntOr(
      v.clipStaleAfterSeconds,
      DEFAULT_TUNING.clipStaleAfterSeconds
    ),
    maintenanceClipSweepIntervalSeconds: parseIntOr(
      v.maintenanceClipSweepIntervalSeconds,
      DEFAULT_TUNING.maintenanceClipSweepIntervalSeconds
    ),
  }
}

type SunoTuningSettingsFormProps = {
  settings: SunoTuningSettings
  readOnly: boolean
}

export function SunoTuningSettingsForm({
  settings,
  readOnly,
}: SunoTuningSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<TuningValues>({ values: toValues(settings) })

  const save = useMutation({
    ...updateSunoTuningSettingsMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: getSystemSettingsQueryKey(),
      })
      toast.success(t('Settings saved'))
    },
  })

  function fillDefaults() {
    const defaults = toValues(DEFAULT_TUNING)
    for (const [k, val] of Object.entries(defaults)) {
      form.setValue(k as keyof TuningValues, val, { shouldDirty: true })
    }
  }

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => {
        const body = toBody(values)
        if (body.clipSubmitAttemptTimeoutSeconds > MAX_SUBMIT_ATTEMPT_SECONDS) {
          form.setError('clipSubmitAttemptTimeoutSeconds', {
            message: t('At most {{max}} seconds.', {
              max: MAX_SUBMIT_ATTEMPT_SECONDS,
            }),
          })
          return
        }
        save.mutate({ body })
      }}
      readOnly={readOnly}
      saving={save.isPending}
      extraActions={
        <Button
          type='button'
          variant='ghost'
          size='sm'
          disabled={save.isPending}
          onClick={fillDefaults}
        >
          <RotateCw />
          {t('Restore defaults')}
        </Button>
      }
    >
      <SettingsGroup title={t('Failover & account cooldowns')}>
        <TextField
          control={form.control}
          name='failoverAttempts'
          label={t('Failover attempts')}
          placeholder='3'
          mono
          hint={t('Upstream accounts tried in turn per request (at least 1).')}
        />
        <TextField
          control={form.control}
          name='cooldownRateLimitedSeconds'
          label={t('Rate-limited cooldown (s)')}
          placeholder='120'
          mono
          hint={t('On upstream HTTP 429 (1–86400 s).')}
        />
        <TextField
          control={form.control}
          name='cooldownOutOfCreditsSeconds'
          label={t('Out-of-credits cooldown (s)')}
          placeholder='900'
          mono
          hint={t(
            'Fallback when credits run out or are past due (1–86400 s). Monthly subscriptions with 0 credits cool down until the next billing cycle.'
          )}
        />
        <TextField
          control={form.control}
          name='cooldownUpstreamErrorSeconds'
          label={t('Upstream error cooldown (s)')}
          placeholder='60'
          mono
          hint={t('On upstream 5xx or network error (1–86400 s).')}
        />
        <TextField
          control={form.control}
          name='cooldownTokenRefreshSeconds'
          label={t('Token refresh cooldown (s)')}
          placeholder='120'
          mono
          hint={t('When session refresh temporarily fails (1–86400 s).')}
        />
        <TextField
          control={form.control}
          name='cooldownProxyInvalidSeconds'
          label={t('Invalid proxy cooldown (s)')}
          placeholder='600'
          mono
          hint={t('When the bound proxy is unusable (1–86400 s).')}
        />
      </SettingsGroup>

      <SettingsGroup title={t('Token refusal & session refresh lock')}>
        <TextField
          control={form.control}
          name='tokenRefusalThreshold'
          label={t('Token refusal threshold')}
          placeholder='3'
          mono
          hint={t('Refusals within window before marking an account error.')}
        />
        <TextField
          control={form.control}
          name='tokenRefusalWindowSeconds'
          label={t('Token refusal window (s)')}
          placeholder='86400'
          mono
          hint={t('Sliding window for counting token refusals (>= 1 s).')}
        />
        <TextField
          control={form.control}
          name='refreshLockTtlSeconds'
          label={t('Refresh lock TTL (s)')}
          placeholder='45'
          mono
          hint={t('Distributed lock duration per account (>= 30 s).')}
        />
        <TextField
          control={form.control}
          name='refreshLockWaitSeconds'
          label={t('Refresh lock wait (s)')}
          placeholder='15'
          mono
          hint={t('Max wait for another replica to finish refreshing (< TTL).')}
        />
      </SettingsGroup>

      <SettingsGroup title={t('Clip pipeline timeouts')}>
        <TextField
          control={form.control}
          name='clipSubmitTimeoutSeconds'
          label={t('Submit total timeout (s)')}
          placeholder='300'
          mono
          hint={t('Total budget for a queued submission to reach Suno.')}
        />
        <TextField
          control={form.control}
          name='clipSubmitRetryIntervalSeconds'
          label={t('Submit retry interval (s)')}
          placeholder='15'
          mono
          hint={t('Wait between queued submit retries (<= submit timeout).')}
        />
        <TextField
          control={form.control}
          name='clipPollTimeoutSeconds'
          label={t('Poll total timeout (s)')}
          placeholder='600'
          mono
          hint={t('Total budget to poll Suno until clips complete.')}
        />
        <TextField
          control={form.control}
          name='clipIngestTimeoutSeconds'
          label={t('Media ingest total timeout (s)')}
          placeholder='900'
          mono
          hint={t('Total budget to fetch and upload audio & cover art.')}
        />
        <TextField
          control={form.control}
          name='clipSubmitAttemptTimeoutSeconds'
          label={t('Submit attempt timeout (s)')}
          placeholder='180'
          mono
          hint={t(
            'Single submit worker attempt budget (<= submit timeout, at most 180 s).'
          )}
        />
        <TextField
          control={form.control}
          name='clipPollAttemptTimeoutSeconds'
          label={t('Poll attempt timeout (s)')}
          placeholder='30'
          mono
          hint={t('Single poll worker attempt budget (<= poll timeout).')}
        />
        <TextField
          control={form.control}
          name='clipIngestAttemptTimeoutSeconds'
          label={t('Ingest attempt timeout (s)')}
          placeholder='180'
          mono
          hint={t('Single media ingest attempt budget (<= ingest timeout).')}
        />
        <TextField
          control={form.control}
          name='clipStaleAfterSeconds'
          label={t('Stale clip recovery after (s)')}
          placeholder='300'
          mono
          hint={t('Must exceed every single-attempt timeout above.')}
        />
      </SettingsGroup>

      <SettingsGroup title={t('Background maintenance')}>
        <TextField
          control={form.control}
          name='maintenanceClipSweepIntervalSeconds'
          label={t('Stale clip sweep interval (s)')}
          placeholder='60'
          mono
          hint={t('How often stalled clips & tasks are recovered (>= 60 s).')}
        />
      </SettingsGroup>
    </SettingsForm>
  )
}
