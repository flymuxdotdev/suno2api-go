import { msg } from '@/i18n/msg'
import { Clock, Crown, Globe, KeyRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import type { AccountAuthType, AccountTier, SunoAccount } from '../data/types'
import { accountState, STATE_STYLES, type AccountState } from '../lib/state'

const TIER: Record<
  AccountTier,
  { label: string; className: string; crown: boolean }
> = {
  platinum: {
    label: 'PLATINUM',
    className:
      'border-transparent bg-linear-to-r from-slate-400 to-zinc-600 text-white shadow-sm shadow-zinc-500/30',
    crown: true,
  },
  premier: {
    label: 'PREMIER',
    className:
      'border-transparent bg-linear-to-r from-amber-400 to-orange-500 text-white shadow-sm shadow-orange-500/30',
    crown: true,
  },
  pro: {
    label: 'PRO',
    className:
      'border-transparent bg-linear-to-r from-sky-400 to-blue-500 text-white shadow-sm shadow-blue-500/30',
    crown: true,
  },
  paid: {
    label: msg('Paid'),
    className:
      'border-transparent bg-linear-to-r from-violet-400 to-purple-500 text-white shadow-sm shadow-purple-500/30',
    crown: true,
  },
  free: {
    label: msg('Free'),
    className: 'bg-muted text-muted-foreground',
    crown: false,
  },
}

/** The plan as a pill; paid plans wear a crown. */
export function TierBadge({ tier }: { tier: AccountTier }) {
  const { t } = useTranslation()
  const { label, className, crown } = TIER[tier]
  return (
    <Badge
      variant='outline'
      className={cn(
        'gap-1 rounded-full px-2 py-0 font-semibold tracking-wide',
        className
      )}
    >
      {crown && <Crown className='size-3' strokeWidth={2.5} />}
      {t(label)}
    </Badge>
  )
}

/** Account type badge for cards and table rows. */
export function AuthTypeBadge({ type }: { type: AccountAuthType }) {
  const { t } = useTranslation()
  if (type === 'v0') {
    return (
      <Badge
        variant='outline'
        className='gap-1 border-primary/30 bg-primary/8 px-1.5 py-0 font-medium text-primary'
        title={t('API Key Account (/v0 protocol)')}
      >
        <KeyRound className='size-3' />
        {t('API Key Account')}
      </Badge>
    )
  }
  return (
    <Badge
      variant='outline'
      className='gap-1 px-1.5 py-0 font-medium text-muted-foreground'
      title={t('OAuth: the suno.com web session')}
    >
      <Globe className='size-3' />
      {t('OAuth Account')}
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

/**
 * Live generation concurrency badge: active / max (or ∞ when unlimited),
 * coloured muted (idle), amber (active), or red (at capacity), plus an amber
 * +N pill when assigned/affinity tasks are queued on this account.
 */
export function ConcurrencyBadge({
  account,
}: {
  account: Pick<SunoAccount, 'activeTasks' | 'maxConcurrency' | 'waitingTasks'>
}) {
  const { t } = useTranslation()
  const { activeTasks, maxConcurrency, waitingTasks } = account
  const saturated = maxConcurrency > 0 && activeTasks >= maxConcurrency
  const busy = activeTasks > 0
  const tone = saturated
    ? 'border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400'
    : busy
      ? 'border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400'
      : 'bg-muted text-muted-foreground'

  return (
    <span className='inline-flex items-center gap-1'>
      <Badge
        variant='outline'
        className={cn('px-1.5 py-0 font-mono text-[11px] tabular-nums', tone)}
        title={
          maxConcurrency > 0
            ? t('{{active}} of {{max}} active generation slots in use', {
                active: activeTasks,
                max: maxConcurrency,
              })
            : t('{{active}} active generation tasks (unlimited concurrency)', {
                active: activeTasks,
              })
        }
      >
        {activeTasks} / {maxConcurrency > 0 ? maxConcurrency : '∞'}
      </Badge>
      {waitingTasks > 0 && (
        <Badge
          variant='outline'
          className='border-amber-500/30 bg-amber-500/10 px-1.5 py-0 font-mono text-[11px] text-amber-600 tabular-nums dark:text-amber-400'
          title={t(
            '{{count}} assigned tasks waiting for a slot on this account',
            { count: waitingTasks }
          )}
        >
          +{waitingTasks}
        </Badge>
      )}
    </span>
  )
}
