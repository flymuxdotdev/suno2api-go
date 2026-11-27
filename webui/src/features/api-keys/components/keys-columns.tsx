import type { ColumnDef } from '@tanstack/react-table'
import type { TFunction } from 'i18next'
import {
  MoreHorizontal,
  Pencil,
  Power,
  PowerOff,
  RefreshCw,
  RotateCcw,
  Trash2,
} from 'lucide-react'
import { TONES } from '@/lib/tones'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import type { ApiKey } from '../data/types'

/** What a row's buttons ask the page to do. */
type KeyRowHandlers = {
  onEdit: (key: ApiKey) => void
  onToggle: (key: ApiKey) => void
  /** Asks first: rotate, reset stats or delete. */
  onConfirm: (kind: 'rotate' | 'resetStats' | 'delete', key: ApiKey) => void
}

type ColumnOptions = KeyRowHandlers & {
  t: TFunction
  number: (n: number) => string
  compact: (n: number) => string
  relative: (iso: string) => string
  canUpdate: boolean
  canDelete: boolean
}

/** The keys table, as kiro2api's client keys list. */
export function getKeyColumns({
  t,
  number,
  compact,
  relative,
  canUpdate,
  canDelete,
  onEdit,
  onToggle,
  onConfirm,
}: ColumnOptions): ColumnDef<ApiKey>[] {
  const selectColumn: ColumnDef<ApiKey>[] =
    canUpdate || canDelete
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

  const actionsColumn: ColumnDef<ApiKey>[] =
    canUpdate || canDelete
      ? [
          {
            id: 'actions',
            header: () => <span className='sr-only'>{t('Actions')}</span>,
            cell: ({ row: { original: k } }) => (
              <div className='flex justify-end'>
                <DropdownMenu modal={false}>
                  <DropdownMenuTrigger asChild>
                    <Button
                      size='icon'
                      variant='ghost'
                      className='size-7'
                      aria-label={t('Actions for {{name}}', { name: k.name })}
                    >
                      <MoreHorizontal className='size-4' />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align='end' className='w-52'>
                    {canUpdate && (
                      <>
                        <DropdownMenuItem onSelect={() => onEdit(k)}>
                          <Pencil />
                          {t('Edit')}
                        </DropdownMenuItem>
                        <DropdownMenuItem onSelect={() => onToggle(k)}>
                          {k.disabled ? <Power /> : <PowerOff />}
                          {k.disabled ? t('Enable') : t('Disable')}
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onSelect={() => onConfirm('rotate', k)}
                        >
                          <RefreshCw />
                          {t('Regenerate key')}
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onSelect={() => onConfirm('resetStats', k)}
                        >
                          <RotateCcw />
                          {t('Reset stats')}
                        </DropdownMenuItem>
                      </>
                    )}
                    {canUpdate && canDelete && <DropdownMenuSeparator />}
                    {canDelete && (
                      <DropdownMenuItem
                        variant='destructive'
                        onSelect={() => onConfirm('delete', k)}
                      >
                        <Trash2 />
                        {t('Delete')}
                      </DropdownMenuItem>
                    )}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            ),
            meta: { className: 'w-12' },
          },
        ]
      : []

  return [
    ...selectColumn,
    {
      id: 'name',
      header: t('Name'),
      cell: ({ row: { original: k } }) => (
        <div className='max-w-60 min-w-36'>
          <div className='truncate font-medium'>{k.name}</div>
          {k.description && (
            <div className='truncate text-xs text-muted-foreground'>
              {k.description}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'key',
      header: t('Key'),
      cell: ({ row: { original: k } }) => (
        <span className='font-mono text-xs text-muted-foreground'>
          {k.maskedKey}
        </span>
      ),
    },
    {
      id: 'group',
      header: t('Group'),
      cell: ({ row: { original: k } }) =>
        k.group ? (
          <Badge variant='outline'>{k.group.name}</Badge>
        ) : (
          <span className='text-xs text-muted-foreground'>
            {t('All accounts')}
          </span>
        ),
    },
    {
      id: 'status',
      header: t('Status'),
      cell: ({ row: { original: k } }) => (
        <Badge
          variant='outline'
          className={k.disabled ? TONES.muted : TONES.success}
        >
          {k.disabled ? t('Disabled') : t('Enabled')}
        </Badge>
      ),
    },
    {
      id: 'calls',
      header: t('Calls'),
      cell: ({ row: { original: k } }) => (
        <span
          className='tabular-nums'
          title={t('{{total}} requests, {{ok}} accepted', {
            total: number(k.totalCalls),
            ok: number(k.successfulCalls),
          })}
        >
          {compact(k.totalCalls)}
          <span className='text-xs text-muted-foreground'>
            {' · '}
            {compact(k.successfulCalls)} {t('ok')}
          </span>
        </span>
      ),
      meta: { className: 'text-end' },
    },
    {
      id: 'songs',
      header: t('Songs'),
      cell: ({ row: { original: k } }) => (
        <span className='tabular-nums'>{compact(k.songs)}</span>
      ),
      meta: { className: 'text-end' },
    },
    {
      id: 'lastUsed',
      header: t('Last used'),
      cell: ({ row: { original: k } }) => (
        <span className='text-sm whitespace-nowrap text-muted-foreground'>
          {k.lastUsedAt ? relative(k.lastUsedAt) : '—'}
        </span>
      ),
    },
    ...actionsColumn,
  ]
}
