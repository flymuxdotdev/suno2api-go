import { Globe, Layers } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { avatarColor, avatarInitial } from '@/lib/avatar'
import { cn } from '@/lib/utils'
import { Checkbox } from '@/components/ui/checkbox'
import type { SunoAccount } from '../data/types'
import { useAccountNumbers, useRelativeTime } from '../lib/hooks'
import { STATE_STYLES, accountState, maskName } from '../lib/state'
import { AccountMenu, SuggestedAction } from './account-actions'
import { HealthStrip, StateBadge, TierBadge, UsageBar } from './account-bits'
import { CreditsBlock } from './account-credits'
import { AccountSwitch } from './account-switch'

type AccountCardProps = {
  account: SunoAccount
  now: number
  selected: boolean
  onSelectedChange: (selected: boolean) => void
  privacy: boolean
}

/** One account in the card grid (the default view), as kiro2api lays it out. */
export function AccountCard({
  account,
  now,
  selected,
  onSelectedChange,
  privacy,
}: AccountCardProps) {
  const { t } = useTranslation()
  const relative = useRelativeTime()
  const fmt = useAccountNumbers()
  const state = accountState(account, now)
  const name = privacy ? maskName(account.name) : account.name

  return (
    <div
      className={cn(
        'flex flex-col rounded-xl border bg-card transition-colors hover:border-primary/30',
        STATE_STYLES[state].card,
        selected && 'border-primary/60 ring-1 ring-primary/40'
      )}
    >
      {/* Header: select, name, enable switch; then plan, state, group. */}
      <div className='space-y-2 px-4 pt-3.5'>
        <div className='flex items-center gap-2.5'>
          <Checkbox
            checked={selected}
            onCheckedChange={(v) => onSelectedChange(v === true)}
            aria-label={t('Select {{name}}', { name })}
          />
          <span
            className='flex size-7 shrink-0 items-center justify-center rounded-full text-xs font-semibold'
            style={avatarColor(account.name)}
          >
            {avatarInitial(account.name)}
          </span>
          <div className='min-w-0 flex-1'>
            <div className='truncate text-sm font-semibold'>{name}</div>
            {account.note && !privacy && (
              <div className='truncate text-xs text-muted-foreground'>
                {account.note}
              </div>
            )}
          </div>
          <AccountSwitch account={account} />
        </div>
        <div className='flex flex-wrap items-center gap-1.5'>
          <TierBadge tier={account.tier} />
          <StateBadge account={account} now={now} />
          {account.group && (
            <span className='inline-flex items-center gap-1 text-xs text-muted-foreground'>
              <Layers className='size-3' />
              {account.group.name}
            </span>
          )}
        </div>
        {account.statusMessage && (
          <p className='text-xs text-red-600 dark:text-red-400'>
            {account.statusMessage}
          </p>
        )}
      </div>

      {/* Numbers, activity, proxy and health. */}
      <div className='space-y-3 px-4 py-3'>
        <div className='grid grid-cols-4 gap-2 text-center'>
          {[
            [t('Priority'), account.priority],
            [t('Weight'), `×${account.weight}`],
            [t('Succeeded'), fmt.compact(account.successCount)],
            [t('Failed'), fmt.compact(account.failureCount)],
          ].map(([label, value], i) => (
            <div key={i} className='rounded-md bg-muted/50 px-1 py-1.5'>
              <div className='text-[11px] text-muted-foreground'>{label}</div>
              <div
                className={cn(
                  'text-sm font-semibold tabular-nums',
                  i === 3 &&
                    account.failureCount > 50 &&
                    'text-red-600 dark:text-red-400'
                )}
              >
                {value}
              </div>
            </div>
          ))}
        </div>
        <div className='flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground'>
          <span>
            {t('Today')}{' '}
            <b className='font-medium text-foreground tabular-nums'>
              {account.todayTasks}
            </b>
          </span>
          <span>
            RPM{' '}
            <b className='font-medium text-foreground tabular-nums'>
              {account.rpm}
            </b>
          </span>
          {account.lastUsedAt && (
            <span>
              {t('Last used')} {relative(account.lastUsedAt)}
            </span>
          )}
        </div>
        <div className='flex items-center gap-1.5 text-xs text-muted-foreground'>
          <Globe className='size-3.5 shrink-0' />
          <span className='truncate'>
            {account.proxy
              ? privacy
                ? t('Address hidden')
                : `${account.proxy.name} · ${account.proxy.display}`
              : t('Direct')}
          </span>
        </div>
        <HealthStrip health={account.health} />
      </div>

      {/* Credits, pinned to the bottom so cards line up. */}
      <div className='mt-auto border-t px-4 py-3'>
        <CreditsBlock account={account} />
        {account.billing && (
          <UsageBar
            className='mt-2'
            used={account.billing.monthlyUsage}
            limit={account.billing.monthlyLimit}
          />
        )}
      </div>

      <div className='flex items-center gap-1 border-t px-3 py-2'>
        <span className='text-xs text-muted-foreground'>
          {t('Added {{when}}', { when: relative(account.createdAt) })}
        </span>
        <span className='flex-1' />
        <SuggestedAction account={account} now={now} />
        <AccountMenu account={account} now={now} />
      </div>
    </div>
  )
}
