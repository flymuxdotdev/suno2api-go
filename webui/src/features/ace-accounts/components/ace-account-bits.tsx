import { msg } from '@/i18n/msg'
import { Clock, Crown, Globe } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import {
  ACE_STATE_STYLES,
  type AceAccount,
  type AceAccountState,
  type AceAccountTier,
  aceAccountState,
  normalizeAceTier,
} from '../types'

const TIER: Record<
  AceAccountTier,
  { label: string; className: string; crown: boolean }
> = {
  artist: {
    label: 'ARTIST',
    className:
      'border-transparent bg-linear-to-r from-slate-400 to-zinc-600 text-white shadow-sm shadow-zinc-500/30',
    crown: true,
  },
  creator: {
    label: 'CREATOR',
    className:
      'border-transparent bg-linear-to-r from-amber-400 to-orange-500 text-white shadow-sm shadow-orange-500/30',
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

export function AceTierBadge({ tier }: { tier: string }) {
  const { t } = useTranslation()
  const key = normalizeAceTier(tier)
  const { label, className, crown } = TIER[key]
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

export function AceAuthBadge() {
  const { t } = useTranslation()
  return (
    <Badge
      variant='outline'
      className='gap-1 px-1.5 py-0 font-medium text-muted-foreground'
      title={t('ACE Music web session (ace_rt auto-rotating cookie)')}
    >
      <Globe className='size-3' />
      ace_rt
    </Badge>
  )
}

function formatCountdown(ms: number) {
  const s = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

export function AceStateBadge({
  account,
  now,
}: {
  account: AceAccount
  now: number
}) {
  const { t } = useTranslation()
  const state = aceAccountState(account, now)
  const style = ACE_STATE_STYLES[state]
  const detail =
    state === 'cooldown' && account.cooldownUntil
      ? formatCountdown(Date.parse(account.cooldownUntil) - now)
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

export function AceUsageBar({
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

export function AceStateDot({ state }: { state: AceAccountState }) {
  return (
    <span
      className={cn(
        'inline-block size-2 rounded-full',
        ACE_STATE_STYLES[state].dot
      )}
    />
  )
}
