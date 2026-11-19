import { msg } from '@/i18n/msg'
import { Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import type { AccountTier, SunoAccount } from '../data/types'
import { accountState, STATE_STYLES, type AccountState } from '../lib/state'

const TIER: Record<AccountTier, { label: string; className: string }> = {
  premier: {
    label: 'Premier',
    className:
      'border-transparent bg-gradient-to-r from-fuchsia-500 to-violet-500 text-white',
  },
  pro: {
    label: 'Pro',
    className:
      'border-transparent bg-gradient-to-r from-sky-500 to-blue-500 text-white',
  },
  free: {
    label: msg('Free'),
    className: 'bg-muted text-muted-foreground',
  },
}

export function TierBadge({ tier }: { tier: AccountTier }) {
  const { t } = useTranslation()
  return (
    <Badge
      variant='outline'
      className={cn('px-1.5 py-0', TIER[tier].className)}
    >
      {t(TIER[tier].label)}
    </Badge>
  )
}

function formatCountdown(ms: number) {
  const s = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

/** The state badge; a cooldown counts down to when the account is back. */
export function StateBadge({
  account,
  now,
}: {
  account: SunoAccount
  now: number
}) {
  const { t } = useTranslation()
  const state = accountState(account, now)
  const style = STATE_STYLES[state]
  const detail =
    state === 'cooldown' && account.cooldownUntil
      ? formatCountdown(Date.parse(account.cooldownUntil) - now)
      : state === 'depleted' && account.billing?.isPastDue
        ? t('Past due')
        : null
  return (
    <Badge
      variant='outline'
      className={cn('gap-1 px-1.5 py-0 tabular-nums', style.chip)}
      title={account.statusMessage ?? account.cooldownReason ?? undefined}
    >
      {state === 'cooldown' && <Clock className='size-3' />}
      {t(style.label)}
      {detail && <span className='opacity-80'>· {detail}</span>}
    </Badge>
  )
}

/** Share of the monthly limit used: green, amber over 60%, red over 80%. */
export function UsageBar({
  used,
  limit,
  className,
}: {
  used: number
  limit: number
  className?: string
}) {
  const ratio = limit > 0 ? Math.min(1, used / limit) : 0
  return (
    <div
      className={cn('h-1.5 overflow-hidden rounded-full bg-muted', className)}
      role='meter'
      aria-valuemin={0}
      aria-valuemax={limit}
      aria-valuenow={used}
    >
      <div
        className={cn(
          'h-full rounded-full',
          ratio > 0.8
            ? 'bg-red-500'
            : ratio > 0.6
              ? 'bg-amber-500'
              : 'bg-emerald-500'
        )}
        style={{ width: `${ratio * 100}%` }}
      />
    </div>
  )
}

/**
 * The last 20 ten-minute buckets (about 3h20m) as blocks, coloured by
 * success rate; empty buckets are faint.
 */
export function HealthStrip({ health }: { health: (number | null)[] }) {
  const { t } = useTranslation()
  const used = health.filter((h): h is number => h !== null)
  const rate = used.length
    ? used.reduce((n, h) => n + h, 0) / used.length
    : null
  return (
    <div className='flex items-center gap-2'>
      <div
        className='flex flex-1 gap-0.5'
        aria-label={t('Recent health')}
        role='img'
      >
        {health.map((h, i) => (
          <span
            key={i}
            className={cn(
              'h-3 flex-1 rounded-[2px]',
              h === null
                ? 'bg-muted'
                : h >= 0.85
                  ? 'bg-emerald-500/80'
                  : h >= 0.7
                    ? 'bg-amber-500/80'
                    : 'bg-red-500/80'
            )}
          />
        ))}
      </div>
      <span className='w-10 text-end text-xs text-muted-foreground tabular-nums'>
        {rate === null ? '—' : `${Math.round(rate * 100)}%`}
      </span>
    </div>
  )
}

/** The dot colour for a state (status strip, table rows). */
export function StateDot({ state }: { state: AccountState }) {
  return (
    <span
      className={cn(
        'inline-block size-2 rounded-full',
        STATE_STYLES[state].dot
      )}
    />
  )
}
