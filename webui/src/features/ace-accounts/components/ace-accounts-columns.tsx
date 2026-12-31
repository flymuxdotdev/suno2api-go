import type { ColumnDef } from '@tanstack/react-table'
import type { TFunction } from 'i18next'
import { Pencil, Play } from 'lucide-react'
import { avatarColor, avatarInitial } from '@/lib/avatar'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { type AceAccount, maskAceName } from '../types'
import {
  AceAccountMenu,
  AceAccountSwitch,
  AceSuggestedAction,
} from './ace-account-actions'
import {
  AceAuthBadge,
  AceStateBadge,
  AceTierBadge,
} from './ace-account-bits'
import { AceCreditsCell } from './ace-account-credits'

type AceColumnOptions = {
  t: TFunction
  now: number
  privacy: boolean
  canSelect: boolean
  canUpdate: boolean
  number: (n: number) => string
  relative: (iso: string) => string
  onEdit: (account: AceAccount) => void
  onReimport: (account: AceAccount) => void
  onTest: (account: AceAccount) => void
}

export function getAceAccountColumns({
  t,
  now,
  privacy,
  canSelect,
  canUpdate,
  number,
  relative,
  onEdit,
  onReimport,
  onTest,
}: AceColumnOptions): ColumnDef<AceAccount>[] {
  const selectColumn: ColumnDef<AceAccount>[] = canSelect
    ? [
        {
          id: 'select',
          header: ({ table }) => (
            <Checkbox
              checked={
                table.getIsAllPageRowsSelected() ||
                (table.getIsSomePageRowsSelected() && 'indeterminate')
              }
              onCheckedChange={(v) =>
                table.toggleAllPageRowsSelected(v === true)
              }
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
      ]
    : []

  return [
    ...selectColumn,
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
              {privacy ? maskAceName(a.name) : a.name}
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
          <AceStateBadge account={a} now={now} />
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
      cell: ({ row: { original: a } }) => <AceTierBadge tier={a.tier} />,
    },
    {
      id: 'authType',
      header: t('Type'),
      cell: () => <AceAuthBadge />,
    },
    {
      id: 'credits',
      header: t('Song credits'),
      cell: ({ row: { original: a } }) => (
        <AceCreditsCell account={a} t={t} number={number} />
      ),
    },
    {
      id: 'group',
      header: t('Group'),
      cell: ({ row: { original: a } }) => (
        <span className='text-sm'>
          {a.group ? (privacy ? t('Group hidden') : a.group.name) : '—'}
        </span>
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
          <AceSuggestedAction account={a} now={now} compact />
          <AceAccountSwitch account={a} />
          {canUpdate && (
            <Button
              size='icon'
              variant='outline'
              className='size-7 rounded-full'
              onClick={() => onTest(a)}
              title={t('Test ACE generation')}
              aria-label={t('Test ACE generation')}
            >
              <Play className='size-3.5' />
            </Button>
          )}
          {canUpdate && (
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
          )}
          <AceAccountMenu
            account={a}
            onReimport={() => onReimport(a)}
            onTest={() => onTest(a)}
          />
        </div>
      ),
      meta: { className: 'w-48' },
    },
  ]
}
