import { useState } from 'react'
import { useSortable } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { GripVertical, Pencil, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers, useRelativeTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useAccountAction } from '../api'
import type { SunoAccount } from '../data/types'
import {
  STATE_STYLES,
  accountState,
  maskName,
  type AccountAction,
} from '../lib/state'
import { AccountMenu, SuggestedAction } from './account-actions'
import {
  AuthTypeBadge,
  ConcurrencyBadge,
  HealthStrip,
  StateBadge,
  TierBadge,
  UsageBar,
} from './account-bits'
import { CreditsBlock } from './account-credits'
import { AccountSwitch } from './account-switch'
import { CreditDetailsDialog } from './credit-details-dialog'

type AccountCardProps = {
  account: SunoAccount
  now: number
  selected: boolean
  onSelectedChange: (selected: boolean) => void
  privacy: boolean
  /** Dragging is on only in the manual order. */
  draggable: boolean
  onEdit: () => void
}

/**
 * One account in the card grid (the default view): select and name over the plan, group and date; the
 * numbers; today's activity and the proxy; credits pinned to the bottom;
 * then drag, refresh token, refresh credits, the suggested action, edit and
 * the menu.
 */
export function AccountCard({
  account,
  now,
  selected,
  onSelectedChange,
  privacy,
  draggable,
  onEdit,
}: AccountCardProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const canSelect = canUpdate || can('account:delete')
  const run = useAccountAction()
  const relative = useRelativeTime()
  const fmt = useNumbers()
  const state = accountState(account, now)
  const name = privacy ? maskName(account.name) : account.name
  const reason = account.statusMessage ?? account.cooldownReason
  const [showCredits, setShowCredits] = useState(false)

  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: account.id, disabled: !draggable })

  const go = (action: AccountAction) =>
    run.mutate({ action, ids: [account.id] })

  return (
    <div
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        'flex h-full min-w-0 flex-col rounded-2xl border bg-card transition-[border-color,box-shadow]',
        isDragging
          ? 'relative z-10 opacity-80 shadow-md'
          : 'hover:border-primary/30 hover:shadow-md',
        STATE_STYLES[state].card,
        selected && 'border-primary/60 ring-1 ring-primary/30'
      )}
    >
      {/* Header */}
      <div className='space-y-1.5 px-4 pt-3 pb-2'>
        <div className='flex min-w-0 items-start justify-between gap-3'>
          <div className='flex min-w-0 flex-1 items-start gap-2'>
            {canSelect && (
              <label
                className='-ms-1 flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-full transition-colors hover:bg-accent'
                title={selected ? t('Deselect account') : t('Select account')}
              >
                <Checkbox
                  className='size-3.5 rounded-full border-primary/50 [&_svg]:size-2.5'
                  checked={selected}
                  onCheckedChange={(v) => onSelectedChange(v === true)}
                  aria-label={t('Select {{name}}', { name })}
                />
              </label>
            )}
            <div className='min-w-0 flex-1'>
              <div
                className='truncate text-sm leading-6 font-semibold'
                title={name}
              >
                {name}
              </div>
              {account.note && !privacy && (
                <div className='truncate text-xs text-muted-foreground'>
                  {account.note}
                </div>
              )}
            </div>
          </div>
          <span className='mt-0.5 shrink-0'>
            <AccountSwitch account={account} />
          </span>
        </div>

        <div className='flex min-w-0 flex-wrap items-center gap-1'>
          {account.authType !== 'v0' && <TierBadge tier={account.tier} />}
          <AuthTypeBadge type={account.authType} />
          {account.group && (
            <Badge
              variant='secondary'
              className='max-w-32 px-1.5 py-0'
              title={
                privacy
                  ? t('Group hidden')
                  : t('Group: {{name}}', { name: account.group.name })
              }
            >
              <span className='truncate'>
                {privacy ? t('Group hidden') : account.group.name}
              </span>
            </Badge>
          )}
          <span
            className='ms-auto text-[10px] text-muted-foreground tabular-nums'
            title={new Date(account.createdAt).toLocaleString()}
          >
            {t('Added {{when}}', { when: relative(account.createdAt) })}
          </span>
        </div>

        {state !== 'available' && (
          <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
            <StateBadge account={account} now={now} />
            {reason && (
              <span className='min-w-0 truncate text-xs text-muted-foreground'>
                {reason}
              </span>
            )}
          </div>
        )}
      </div>

      {/* Body */}
      <div className='flex flex-1 flex-col gap-2 px-4 pb-3'>
        <div className='flex items-start justify-between gap-2 py-1'>
          <Stat label={t('Priority')} value={String(account.priority)} />
          <Stat label={t('Weight')} value={`×${account.weight}`} />
          <Stat
            label={t('Failures')}
            value={fmt.number(account.failureCount)}
            danger={account.failureCount > 0}
          />
          {account.authType !== 'v0' && (
            <Stat
              label={t('Refresh failures')}
              value={fmt.number(account.refreshFailureCount)}
              danger={account.refreshFailureCount > 0}
            />
          )}
          <div className='flex min-w-0 flex-col items-end gap-1'>
            <span
              className='max-w-full truncate text-[11px] text-muted-foreground'
              title={t('Successes')}
            >
              {t('Successes')}
            </span>
            {canUpdate ? (
              <button
                type='button'
                onClick={() => go('resetSuccess')}
                disabled={run.isPending}
                className='inline-flex min-h-5 max-w-full items-center gap-1 rounded text-xs font-medium tabular-nums transition-colors hover:text-primary'
                title={t('{{count}} successes · click to reset', {
                  count: account.successCount,
                })}
              >
                <span className='truncate'>
                  {fmt.number(account.successCount)}
                </span>
                <RotateCcw className='size-3 shrink-0 text-muted-foreground' />
              </button>
            ) : (
              <span className='inline-flex min-h-5 items-center text-xs font-medium tabular-nums'>
                {fmt.number(account.successCount)}
              </span>
            )}
          </div>
        </div>

        <div className='flex flex-col gap-1 text-[11px]'>
          {/* Three items, evenly spaced across the card. */}
          <div className='flex items-center justify-between gap-2 whitespace-nowrap text-muted-foreground'>
            <span title={t('Tasks since local midnight, failed ones included')}>
              {t('Today')}{' '}
              <span className='text-foreground/80 tabular-nums'>
                {fmt.compact(account.todayTasks)}
              </span>
            </span>
            <span title={t('Tasks finished in the last 60 seconds')}>
              {t('Live')}{' '}
              <span className='text-foreground/80 tabular-nums'>
                {account.rpm} RPM
              </span>
            </span>
            <span title={t('Last call through this account')}>
              {t('Last used')}{' '}
              <span className='text-foreground/80 tabular-nums'>
                {account.lastUsedAt ? relative(account.lastUsedAt) : '—'}
              </span>
            </span>
          </div>
          <div className='flex min-w-0 items-center justify-between gap-3'>
            <span className='shrink-0 text-muted-foreground'>
              {t('Concurrency')}
            </span>
            <ConcurrencyBadge account={account} />
          </div>
          {/* Proxies are managed centrally: just the address here. */}
          <div className='flex min-w-0 items-center justify-between gap-3'>
            <span className='shrink-0 text-muted-foreground'>{t('Proxy')}</span>
            <span
              className='truncate text-end font-mono text-foreground/80'
              title={
                account.proxy && !privacy ? account.proxy.display : undefined
              }
            >
              {account.proxy
                ? privacy
                  ? t('Address hidden')
                  : account.proxy.display
                : t('Direct')}
            </span>
          </div>
          <div className='pt-1'>
            <HealthStrip health={account.health} />
          </div>
        </div>

        <div className='mt-auto flex flex-col gap-2 border-t border-border/40 pt-2.5'>
          <CreditsBlock
            account={account}
            privacy={privacy}
            onOpenDetails={() => setShowCredits(true)}
          />
          {account.authType !== 'v0' && account.billing && (
            <UsageBar
              used={account.billing.monthlyUsage}
              limit={account.billing.monthlyLimit}
            />
          )}
        </div>
      </div>

      {/* Footer */}
      <div className='mx-4 flex min-h-11 flex-wrap items-center gap-1 border-t border-border/40 py-1.5'>
        {draggable && (
          <Button
            ref={setActivatorNodeRef}
            size='icon'
            variant='ghost'
            className='size-8 shrink-0 cursor-grab touch-none active:cursor-grabbing'
            title={t('Drag to reorder')}
            aria-label={t('Drag to reorder')}
            {...attributes}
            {...listeners}
          >
            <GripVertical />
          </Button>
        )}
        <span className='min-w-0 flex-1' />
        <SuggestedAction account={account} now={now} />
        {canUpdate && (
          <Button
            size='icon'
            variant='outline'
            className='size-8 shrink-0 rounded-full'
            onClick={onEdit}
            disabled={privacy}
            title={privacy ? t('Turn privacy off to edit') : t('Edit')}
            aria-label={t('Edit account')}
          >
            <Pencil />
          </Button>
        )}
        <AccountMenu account={account} />
      </div>
      <CreditDetailsDialog
        account={account}
        open={showCredits}
        onClose={() => setShowCredits(false)}
      />
    </div>
  )
}

function Stat({
  label,
  value,
  danger,
}: {
  label: string
  value: string
  danger?: boolean
}) {
  return (
    <div className='flex min-w-0 flex-col items-start gap-1'>
      <span
        className='max-w-full truncate text-[11px] text-muted-foreground'
        title={label}
      >
        {label}
      </span>
      <span
        className={cn(
          'inline-flex min-h-5 max-w-full items-center truncate text-xs font-medium tabular-nums',
          danger && 'text-destructive'
        )}
      >
        {value}
      </span>
    </div>
  )
}
