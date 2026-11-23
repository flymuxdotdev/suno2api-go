import type { ColumnDef } from '@tanstack/react-table'
import type { TFunction } from 'i18next'
import { Pencil, RefreshCw } from 'lucide-react'
import { avatarColor, avatarInitial } from '@/lib/avatar'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useRefreshBilling } from '../api'
import type { SunoAccount } from '../data/types'
import { maskName } from '../lib/state'
import { AccountMenu, SuggestedAction } from './account-actions'
import { AuthTypeBadge, StateBadge, TierBadge, UsageBar } from './account-bits'
import { AccountSwitch } from './account-switch'

type ColumnOptions = {
  t: TFunction
  now: number
  privacy: boolean
  number: (n: number) => string
  relative: (iso: string) => string
  onEdit: (account: SunoAccount) => void
}

/** The table view's columns; the card view shows the same fields. */
export function getAccountColumns({
  t,
  now,
  privacy,
  number,
  relative,
  onEdit,
}: ColumnOptions): ColumnDef<SunoAccount>[] {
  return [
    {
      id: 'select',
      header: ({ table }) => (
        <Checkbox
          checked={
            table.getIsAllPageRowsSelected() ||
            (table.getIsSomePageRowsSelected() && 'indeterminate')
          }
          onCheckedChange={(v) => table.toggleAllPageRowsSelected(v === true)}
          aria-label={t('Select page')}
        />
      ),
      cell: ({ row }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(v) => row.toggleSelected(v === true)}
          aria-label={t('Select {{name}}', { name: row.original.name })}
        />
      ),
      meta: { className: 'w-10' },
    },
    {
      id: 'account',
      header: t('Account'),
      cell: ({ row: { original: a } }) => (
        <div className='flex min-w-40 items-center gap-2.5'>
          <span
            className='flex size-7 shrink-0 items-center justify-center rounded-full text-xs font-semibold'
            style={avatarColor(a.name)}
          >
            {avatarInitial(a.name)}
          </span>
          <div className='min-w-0'>
            <div className='truncate font-medium'>
              {privacy ? maskName(a.name) : a.name}
            </div>
            {a.note && !privacy && (
              <div className='truncate text-xs text-muted-foreground'>
                {a.note}
              </div>
            )}
          </div>
        </div>
      ),
    },
    {
      id: 'state',
      header: t('Status'),
      cell: ({ row: { original: a } }) => (
        <div className='space-y-1'>
          <StateBadge account={a} now={now} />
          {a.statusMessage && (
            <div
              className='max-w-48 truncate text-xs text-red-600 dark:text-red-400'
              title={a.statusMessage}
            >
              {a.statusMessage}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'tier',
      header: t('Plan'),
      cell: ({ row: { original: a } }) => <TierBadge tier={a.tier} />,
    },
    {
      id: 'authType',
      header: t('Type'),
      cell: ({ row: { original: a } }) => <AuthTypeBadge type={a.authType} />,
    },
    {
      id: 'credits',
      header: t('Song credits'),
      cell: ({ row: { original: a } }) => (
        <CreditsCell account={a} t={t} number={number} />
      ),
    },
    {
      id: 'visualDownloads',
      header: t('Visual / downloads'),
      cell: ({ row: { original: a } }) =>
        a.billing ? (
          <span className='text-sm whitespace-nowrap tabular-nums'>
            {number(a.billing.visualCredits)}
            <span className='text-muted-foreground'> / </span>
            {number(a.billing.downloadsRemaining)}
          </span>
        ) : (
          '—'
        ),
      meta: { className: 'text-end' },
    },
    {
      id: 'group',
      header: t('Group'),
      cell: ({ row: { original: a } }) => (
        <span className='text-sm'>{a.group?.name ?? '—'}</span>
      ),
    },
    {
      id: 'proxy',
      header: t('Proxy'),
      cell: ({ row: { original: a } }) => (
        <span className='font-mono text-xs text-muted-foreground'>
          {a.proxy
            ? privacy
              ? t('Address hidden')
              : a.proxy.display
            : t('Direct')}
        </span>
      ),
    },
    {
      id: 'priority',
      header: t('Priority'),
      cell: ({ row: { original: a } }) => (
        <span className='tabular-nums'>
          {a.priority}
          <span className='text-muted-foreground'> · ×{a.weight}</span>
        </span>
      ),
      meta: { className: 'text-end' },
    },
    {
      id: 'today',
      header: t('Today'),
      cell: ({ row: { original: a } }) => (
        <span className='tabular-nums'>
          {a.todayTasks}
          <span className='text-xs text-muted-foreground'> · {a.rpm} RPM</span>
        </span>
      ),
      meta: { className: 'text-end' },
    },
    {
      id: 'counts',
      header: t('Successes / failures'),
      cell: ({ row: { original: a } }) => (
        <span className='text-sm whitespace-nowrap tabular-nums'>
          {number(a.successCount)}
          <span className='text-muted-foreground'> / </span>
          <span className={a.failureCount > 0 ? 'text-destructive' : ''}>
            {number(a.failureCount)}
          </span>
          {a.refreshFailureCount > 0 && (
            <span
              className='ms-1 text-xs text-destructive'
              title={t('Refresh failures')}
            >
              ↻{a.refreshFailureCount}
            </span>
          )}
        </span>
      ),
      meta: { className: 'text-end' },
    },
    {
      id: 'lastUsed',
      header: t('Last used'),
      cell: ({ row: { original: a } }) => (
        <span className='text-sm whitespace-nowrap text-muted-foreground'>
          {a.lastUsedAt ? relative(a.lastUsedAt) : '—'}
        </span>
      ),
    },
    {
      id: 'actions',
      header: () => <span className='sr-only'>{t('Actions')}</span>,
      cell: ({ row: { original: a } }) => (
        <div className='flex items-center justify-end gap-1.5'>
          <SuggestedAction account={a} now={now} compact />
          <AccountSwitch account={a} />
          <Button
            size='icon'
            variant='outline'
            className='size-7 rounded-full'
            onClick={() => onEdit(a)}
            disabled={privacy}
            aria-label={t('Edit account')}
          >
            <Pencil className='size-3.5' />
          </Button>
          <AccountMenu account={a} />
        </div>
      ),
      meta: { className: 'w-44' },
    },
  ]
}

function CreditsCell({
  account,
  t,
  number,
}: {
  account: SunoAccount
  t: TFunction
  number: (n: number) => string
}) {
  const refresh = useRefreshBilling()
  const disabled = account.status === 'disabled'

  if (!account.billing) {
    return (
      <Button
        type='button'
        variant='outline'
        size='sm'
        className='h-7 gap-1 px-2 text-xs'
        disabled={refresh.isPending || disabled}
        onClick={() => refresh.mutate(account.id)}
        title={account.billingError ?? t('Refresh usage')}
      >
        <RefreshCw
          className={cn('size-3', refresh.isPending && 'animate-spin')}
        />
        {refresh.isPending ? t('Loading usage…') : t('Refresh usage')}
      </Button>
    )
  }

  return (
    <div className='flex items-center gap-1.5'>
      <div className='w-28 space-y-1'>
        <div className='flex justify-between text-xs tabular-nums'>
          <span className='font-medium'>{number(account.billing.credits)}</span>
          <span className='text-muted-foreground'>
            {number(account.billing.monthlyUsage)}/
            {number(account.billing.monthlyLimit)}
          </span>
        </div>
        <UsageBar
          used={account.billing.monthlyUsage}
          limit={account.billing.monthlyLimit}
        />
      </div>
      <Button
        type='button'
        variant='ghost'
        size='icon'
        className='size-6 shrink-0 text-muted-foreground hover:text-foreground'
        disabled={refresh.isPending || disabled}
        onClick={() => refresh.mutate(account.id)}
        title={disabled ? t('Disabled') : t('Refresh usage')}
        aria-label={t('Refresh usage')}
      >
        <RefreshCw
          className={cn('size-3', refresh.isPending && 'animate-spin')}
        />
      </Button>
    </div>
  )
}
