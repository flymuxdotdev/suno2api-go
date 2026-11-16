import { type ColumnDef } from '@tanstack/react-table'
import { type AdminUserOut } from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import { type TFunction } from 'i18next'
import { ShieldCheck } from 'lucide-react'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { DataTableColumnHeader } from '@/components/data-table'
import { LongText } from '@/components/long-text'
import { statusBadgeClass, statuses } from '../data/data'
import { DataTableRowActions } from './data-table-row-actions'

type ColumnsOptions = {
  t: TFunction
  formatDateTime: (value: string) => string
  /** Row actions are only offered with `user:update`. */
  canUpdate: boolean
}

// Built per render language: call through `useMemo(() => ..., [deps])`.
// Sorting and filtering happen on the server, so no column sorts locally.
export function getUsersColumns({
  t,
  formatDateTime,
  canUpdate,
}: ColumnsOptions): ColumnDef<AdminUserOut>[] {
  const columns: ColumnDef<AdminUserOut>[] = [
    {
      accessorKey: 'email',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Email')} />
      ),
      cell: ({ row }) => (
        <div className='flex items-center gap-2 ps-1'>
          <LongText className='max-w-56'>{row.original.email}</LongText>
          {!row.original.emailVerified && (
            <Badge variant='outline' className='text-muted-foreground'>
              {t('Unverified')}
            </Badge>
          )}
        </div>
      ),
      meta: { title: msg('Email') },
      enableHiding: false,
    },
    {
      accessorKey: 'displayName',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Display Name')} />
      ),
      cell: ({ row }) => (
        <LongText className='max-w-40'>
          {row.original.displayName || '—'}
        </LongText>
      ),
      meta: { title: msg('Display Name') },
    },
    {
      accessorKey: 'status',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Status')} />
      ),
      cell: ({ row }) => {
        const { status } = row.original
        const label = statuses.find((s) => s.value === status)?.label
        return (
          <Badge variant='outline' className={cn(statusBadgeClass[status])}>
            {label ? t(label) : status}
          </Badge>
        )
      },
      meta: { title: msg('Status') },
      enableHiding: false,
    },
    {
      id: 'roles',
      accessorFn: (user) => user.roles.map((r) => r.name).join(', '),
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Roles')} />
      ),
      cell: ({ row }) =>
        row.original.roles.length ? (
          <div className='flex flex-wrap gap-1'>
            {row.original.roles.map((role) => (
              <Badge
                key={role.id}
                variant={role.isSuper ? 'default' : 'secondary'}
                title={role.code}
              >
                {role.isSuper && <ShieldCheck />}
                {role.name}
              </Badge>
            ))}
          </div>
        ) : (
          <span className='text-muted-foreground'>—</span>
        ),
      meta: { title: msg('Roles') },
    },
    {
      accessorKey: 'totpEnabled',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('2FA')} />
      ),
      cell: ({ row }) =>
        row.original.totpEnabled ? (
          <Badge variant='outline'>{t('On')}</Badge>
        ) : (
          <span className='text-muted-foreground'>{t('Off')}</span>
        ),
      meta: { title: msg('2FA') },
    },
    {
      accessorKey: 'lastLoginAt',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Last Sign-in')} />
      ),
      cell: ({ row }) => (
        <div className='text-nowrap'>
          {row.original.lastLoginAt ? (
            formatDateTime(row.original.lastLoginAt)
          ) : (
            <span className='text-muted-foreground'>{t('Never')}</span>
          )}
        </div>
      ),
      meta: { title: msg('Last Sign-in') },
    },
    {
      accessorKey: 'createdAt',
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Created')} />
      ),
      cell: ({ row }) => (
        <div className='text-nowrap'>
          {formatDateTime(row.original.createdAt)}
        </div>
      ),
      meta: { title: msg('Created') },
    },
  ]

  if (canUpdate) {
    columns.push({
      id: 'actions',
      cell: DataTableRowActions,
      enableHiding: false,
    })
  }

  return columns
}
