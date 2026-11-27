import { useEffect, useMemo, useState } from 'react'
import {
  type PaginationState,
  type RowSelectionState,
  flexRender,
  getCoreRowModel,
  getPaginationRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { msg } from '@/i18n/msg'
import {
  KeyRound,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Trash2,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers, useRelativeTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { BulkActionBar } from '@/components/bulk-action-bar'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTablePagination } from '@/components/data-table'
import { AppHeader } from '@/components/layout/app-header'
import { PageFooter, SectionPage } from '@/components/layout/section-page'
import { SearchInput } from '@/components/search-input'
import { useGroupOptions } from '@/features/groups/api'
import { useApiKeys, useKeyAction, useRotateKey } from './api'
import { KeyFormDialog } from './components/key-form-dialog'
import { KeyRevealDialog } from './components/key-reveal-dialog'
import { getKeyColumns } from './components/keys-columns'
import type { ApiKey, IssuedKey } from './data/types'

type Sort = 'lastUsed' | 'calls' | 'songs' | 'name' | 'created'

const SORTS: { value: Sort; label: string }[] = [
  { value: 'lastUsed', label: msg('Last used') },
  { value: 'calls', label: msg('Most calls') },
  { value: 'songs', label: msg('Most songs') },
  { value: 'name', label: msg('Name') },
  { value: 'created', label: msg('Newest') },
]

const time = (iso: string | null) => (iso ? Date.parse(iso) : 0)
const COMPARE: Record<Sort, (a: ApiKey, b: ApiKey) => number> = {
  lastUsed: (a, b) => time(b.lastUsedAt) - time(a.lastUsedAt),
  calls: (a, b) => b.totalCalls - a.totalCalls,
  songs: (a, b) => b.songs - a.songs,
  name: (a, b) => a.name.localeCompare(b.name),
  created: (a, b) => time(b.createdAt) - time(a.createdAt),
}

type Confirm = { kind: 'rotate' | 'resetStats' | 'delete'; keys: ApiKey[] }

/**
 * Client API keys: one key per downstream user or project, each counted
 * and disabled on its own so a leak only means replacing that key. The
 * gateway charges no client; a key's counters are statistics that limit
 * nothing.
 */
export function ApiKeys() {
  const { t } = useTranslation()
  const can = useCan()
  const canCreate = can('api_key:create')
  const canUpdate = can('api_key:update')
  const canDelete = can('api_key:delete')
  const canBulk = canUpdate || canDelete
  const { data, isPending, isFetching, refetch } = useApiKeys()
  const groups = useGroupOptions()
  const action = useKeyAction()
  const rotate = useRotateKey()
  const { number, compact } = useNumbers()
  const relative = useRelativeTime()

  const [q, setQ] = useState('')
  const [status, setStatus] = useState<'all' | 'enabled' | 'disabled'>('all')
  const [group, setGroup] = useState('all')
  const [sort, setSort] = useState<Sort>('lastUsed')
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [form, setForm] = useState<'create' | ApiKey | null>(null)
  const [issued, setIssued] = useState<IssuedKey | null>(null)
  const [confirm, setConfirm] = useState<Confirm | null>(null)

  const keys = useMemo(() => data ?? [], [data])
  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return keys
      .filter((k) => {
        if (status === 'enabled' && k.disabled) return false
        if (status === 'disabled' && !k.disabled) return false
        if (group === 'none' && k.group) return false
        if (group !== 'all' && group !== 'none' && k.group?.id !== group)
          return false
        if (!needle) return true
        return [k.name, k.description, k.group?.name, k.maskedKey, k.id]
          .filter(Boolean)
          .some((s) => s!.toLowerCase().includes(needle))
      })
      .sort(COMPARE[sort])
  }, [keys, q, status, group, sort])

  useEffect(() => {
    setPagination((p) => ({ ...p, pageIndex: 0 }))
  }, [q, status, group, sort])

  const columns = useMemo(
    () =>
      getKeyColumns({
        t,
        number,
        compact,
        relative,
        canUpdate,
        canDelete,
        onEdit: setForm,
        onToggle: (k) =>
          action.mutate({
            action: k.disabled ? 'enable' : 'disable',
            ids: [k.id],
          }),
        onConfirm: (kind, k) => setConfirm({ kind, keys: [k] }),
      }),
    // `action.mutate` is stable.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [t, number, compact, relative, canUpdate, canDelete]
  )

  // eslint-disable-next-line react-hooks/incompatible-library
  const table = useReactTable({
    data: rows,
    columns,
    getRowId: (k) => k.id,
    state: { rowSelection, pagination },
    onRowSelectionChange: setRowSelection,
    onPaginationChange: setPagination,
    autoResetPageIndex: false,
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
  })

  const selected = keys.filter((k) => rowSelection[k.id])
  const filtered = q.trim() !== '' || status !== 'all' || group !== 'all'

  const runConfirm = () => {
    if (!confirm) return
    const ids = confirm.keys.map((k) => k.id)
    if (confirm.kind === 'rotate') {
      rotate.mutate(ids[0], {
        onSuccess: (next) => {
          setConfirm(null)
          setIssued(next)
        },
      })
      return
    }
    action.mutate(
      { action: confirm.kind, ids },
      {
        onSuccess: () => {
          setConfirm(null)
          if (confirm.kind === 'delete') setRowSelection({})
        },
      }
    )
  }

  const single = confirm?.keys.length === 1 ? confirm.keys[0] : null
  const confirmText: Record<Confirm['kind'], { title: string; desc: string }> =
    {
      rotate: {
        title: t('Generate a new key?'),
        desc: t(
          'The current key for {{name}} stops working at once. Clients must switch to the new one.',
          { name: single?.name }
        ),
      },
      resetStats: {
        title: t('Reset stats?'),
        desc: t('Call and song counters for {{name}} will go back to 0.', {
          name: single?.name,
        }),
      },
      delete: {
        title: t('Delete keys?'),
        desc: single
          ? t('{{name}} stops working at once. This cannot be undone.', {
              name: single.name,
            })
          : t('{{count}} keys stop working at once. This cannot be undone.', {
              count: confirm?.keys.length ?? 0,
            }),
      },
    }

  return (
    <>
      <AppHeader />
      <SectionPage
        fixed
        title={t('API Keys')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => void refetch()}
              disabled={isFetching}
            >
              <RefreshCw className={cn(isFetching && 'animate-spin')} />
              {t('Refresh')}
            </Button>
            {canCreate && (
              <Button size='sm' onClick={() => setForm('create')}>
                <Plus />
                {t('New API key')}
              </Button>
            )}
          </>
        }
      >
        <div className='flex min-h-0 flex-1 flex-col gap-3'>
          <div className='flex flex-wrap items-center gap-2'>
            <SearchInput
              value={q}
              onChange={setQ}
              placeholder={t('Search name, description, group or key')}
              aria-label={t('Search keys')}
            />
            <Select
              value={status}
              onValueChange={(v) => setStatus(v as typeof status)}
            >
              <SelectTrigger
                size='sm'
                className='h-8 w-32'
                aria-label={t('Status')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('All statuses')}</SelectItem>
                <SelectItem value='enabled'>{t('Enabled')}</SelectItem>
                <SelectItem value='disabled'>{t('Disabled')}</SelectItem>
              </SelectContent>
            </Select>
            <Select value={group} onValueChange={setGroup}>
              <SelectTrigger
                size='sm'
                className='h-8 w-36'
                aria-label={t('Group')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('All groups')}</SelectItem>
                <SelectItem value='none'>{t('All accounts')}</SelectItem>
                {groups.map((g) => (
                  <SelectItem key={g.id} value={g.id}>
                    {g.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={sort} onValueChange={(v) => setSort(v as Sort)}>
              <SelectTrigger
                size='sm'
                className='h-8 w-36'
                aria-label={t('Sort by')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SORTS.map((s) => (
                  <SelectItem key={s.value} value={s.value}>
                    {t(s.label)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {filtered && (
              <Button
                variant='ghost'
                size='sm'
                className='h-8'
                onClick={() => {
                  setQ('')
                  setStatus('all')
                  setGroup('all')
                }}
              >
                {t('Reset')}
                <X />
              </Button>
            )}
          </div>

          <div className='min-h-40 flex-1 overflow-hidden rounded-lg border'>
            <Table
              containerClassName={cn(
                'h-full overflow-auto',
                selected.length > 0 && 'pb-16'
              )}
            >
              <TableHeader className='sticky top-0 z-10'>
                {table.getHeaderGroups().map((hg) => (
                  <TableRow key={hg.id}>
                    {hg.headers.map((header) => (
                      <TableHead
                        key={header.id}
                        className={cn(
                          'bg-table-header',
                          header.column.columnDef.meta?.className
                        )}
                      >
                        {flexRender(
                          header.column.columnDef.header,
                          header.getContext()
                        )}
                      </TableHead>
                    ))}
                  </TableRow>
                ))}
              </TableHeader>
              <TableBody>
                {table.getRowModel().rows.length ? (
                  table.getRowModel().rows.map((row) => (
                    <TableRow
                      key={row.id}
                      data-state={row.getIsSelected() && 'selected'}
                      className={cn(row.original.disabled && 'opacity-60')}
                    >
                      {row.getVisibleCells().map((cell) => (
                        <TableCell
                          key={cell.id}
                          className={cell.column.columnDef.meta?.className}
                        >
                          {flexRender(
                            cell.column.columnDef.cell,
                            cell.getContext()
                          )}
                        </TableCell>
                      ))}
                    </TableRow>
                  ))
                ) : (
                  <TableRow>
                    <TableCell
                      colSpan={columns.length}
                      className='h-40 text-center text-muted-foreground'
                    >
                      {isPending ? (
                        t('Loading...')
                      ) : keys.length === 0 ? (
                        <span className='inline-flex flex-col items-center gap-2'>
                          <KeyRound className='size-6' />
                          {t('No keys yet. Create one for each client.')}
                        </span>
                      ) : (
                        t('No keys match the filters.')
                      )}
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>

          {canBulk && (
            <BulkActionBar
              count={selected.length}
              onClear={() => setRowSelection({})}
            >
              {canUpdate && (
                <>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={action.isPending}
                    onClick={() =>
                      action.mutate({
                        action: 'enable',
                        ids: selected.map((k) => k.id),
                      })
                    }
                  >
                    <Power />
                    {t('Enable')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={action.isPending}
                    onClick={() =>
                      action.mutate({
                        action: 'disable',
                        ids: selected.map((k) => k.id),
                      })
                    }
                  >
                    <PowerOff />
                    {t('Disable')}
                  </Button>
                </>
              )}
              {canDelete && (
                <Button
                  variant='ghost'
                  size='sm'
                  className='text-destructive hover:text-destructive'
                  disabled={action.isPending}
                  onClick={() => setConfirm({ kind: 'delete', keys: selected })}
                >
                  <Trash2 />
                  {t('Delete')}
                </Button>
              )}
            </BulkActionBar>
          )}
        </div>
        <PageFooter>
          <DataTablePagination table={table} rowCount={rows.length} />
        </PageFooter>
      </SectionPage>

      <KeyFormDialog
        target={form}
        onClose={() => setForm(null)}
        onCreated={setIssued}
      />
      <KeyRevealDialog issued={issued} onClose={() => setIssued(null)} />
      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(open) => !open && setConfirm(null)}
        destructive={confirm?.kind !== 'resetStats'}
        title={confirm ? confirmText[confirm.kind].title : ''}
        desc={confirm ? confirmText[confirm.kind].desc : ''}
        confirmText={
          confirm?.kind === 'rotate'
            ? t('Regenerate')
            : confirm?.kind === 'resetStats'
              ? t('Reset')
              : t('Delete')
        }
        isLoading={action.isPending || rotate.isPending}
        handleConfirm={runConfirm}
      />
    </>
  )
}
