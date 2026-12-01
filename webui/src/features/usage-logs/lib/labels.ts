import { useCallback } from 'react'
import { msg } from '@/i18n/msg'
import { useTranslation } from 'react-i18next'
import { TONES } from '@/lib/tones'
import type { UsageErrorType, UsageStatus } from '../data/types'

export const STATUS_LABELS: Record<UsageStatus, string> = {
  success: msg('Succeeded'),
  failed: msg('Failed'),
  running: msg('Running'),
}

export const STATUS_TONES: Record<UsageStatus, string> = {
  success: TONES.success,
  failed: TONES.danger,
  running: 'border-sky-500/30 bg-sky-500/10 text-sky-600 dark:text-sky-400',
}

/** What each of Suno's failure modes is called in the console. */
export const ERROR_LABELS: Record<UsageErrorType, string> = {
  rate_limited: msg('Account rate limited'),
  captcha: msg('Captcha required'),
  out_of_credits: msg('Out of credits'),
  auth_failed: msg('Sign-in expired'),
  upstream_error: msg('Suno error'),
  network: msg('Network error'),
  bad_request: msg('Bad request'),
  content_rejected: msg('Content rejected'),
  generation_failed: msg('Generation failed'),
  no_account: msg('No account available'),
}

/** Faults of the account move the call on: amber. The rest end it: red. */
export function outcomeTone(outcome: 'success' | UsageErrorType) {
  if (outcome === 'success') return TONES.success
  return ACCOUNT_FAULTS.has(outcome) ? TONES.warning : TONES.danger
}

export function outcomeDot(outcome: 'success' | UsageErrorType) {
  if (outcome === 'success') return 'bg-emerald-500'
  return ACCOUNT_FAULTS.has(outcome) ? 'bg-amber-500' : 'bg-red-500'
}

const ACCOUNT_FAULTS = new Set<UsageErrorType>([
  'rate_limited',
  'captcha',
  'out_of_credits',
  'auth_failed',
  'upstream_error',
  'network',
])

/** Formats the model display for a usage log, highlighting rewrites as `from → to`. */
export function formatUsageModel(
  model: string,
  requestedModel?: string
): { text: string; mapped: boolean; requested: string; target: string } {
  const requested = (requestedModel ?? '').trim()
  const target = (model ?? '').trim()
  if (requested && target && requested.toLowerCase() !== target.toLowerCase()) {
    return {
      text: `${requested} → ${target}`,
      mapped: true,
      requested,
      target,
    }
  }
  return {
    text: target || requested,
    mapped: false,
    requested,
    target,
  }
}

/** 850 ms, 12.4 s, 2 min 5 s, in the UI language. */
export function useFormatDuration() {
  const { t } = useTranslation()
  return useCallback(
    (ms: number) => {
      if (ms < 1000) return t('{{ms}} ms', { ms })
      const s = ms / 1000
      if (s < 60) return t('{{s}} s', { s: s.toFixed(1) })
      return t('{{m}} min {{s}} s', {
        m: Math.floor(s / 60),
        s: Math.round(s % 60),
      })
    },
    [t]
  )
}
