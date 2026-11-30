import { useEffect, useMemo, useState } from 'react'
import {
  type PaginationState,
  type RowSelectionState,
  flexRender,
  getCoreRowModel,
  getPaginationRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  DndContext,
  type DragEndEvent,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
} from '@dnd-kit/core'
import {
  SortableContext,
  arrayMove,
  rectSortingStrategy,
  sortableKeyboardCoordinates,
} from '@dnd-kit/sortable'
import {
  CheckSquare,
  ChevronDown,
  FileDown,
  FileUp,
  Plus,
  RefreshCw,
  Server,
  Square,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useNumbers, useRelativeTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { DataTablePagination } from '@/components/data-table'
import { AppHeader } from '@/components/layout/app-header'
import { PageFooter, SectionPage } from '@/components/layout/section-page'
import { useAccounts, useReorderAccounts } from './api'
import { AccountCard } from './components/account-card'
import { AccountEditDialog } from './components/account-edit-dialog'
import { getAccountColumns } from './components/accounts-columns'
import {
  type AccountFilters,
  type AccountView,
  AccountsToolbar,
} from './components/accounts-toolbar'
import { BatchImportDialog } from './components/batch-import-dialog'
import { BulkBar } from './components/bulk-bar'
import { ImportAccountDialog } from './components/import-account-dialog'
import { StatusStrip } from './components/status-strip'
import type { SunoAccount } from './data/types'
import { downloadAccounts } from './lib/export'
import { useNow } from './lib/hooks'
import {
  STATES,
  STATE_STYLES,
  type AccountState,
  accountState,
} from './lib/state'

const VIEW_KEY = 'accounts.view'
const PRIVACY_KEY = 'accounts.privacy'

// Per-browser conveniences; the page works without storage.
function stored<T extends string>(key: string, fallback: T, allowed: T[]): T {
  try {
    const value = localStorage.getItem(key) as T | null
    return value && allowed.includes(value) ? value : fallback
  } catch {
    return fallback
  }
}
function store(key: string, value: string) {
  try {
    localStorage.setItem(key, value)
  } catch {
    // Private mode or blocked storage: keep the choice for this visit only.
  }
}

const DEFAULT_FILTERS: AccountFilters = {
  q: '',
  group: 'all',
  tier: 'all',
  sort: 'manual',
}

function compare(sort: AccountFilters['sort']) {
  const credits = (a: SunoAccount) => a.billing?.credits ?? -1
  const time = (iso: string | null) => (iso ? Date.parse(iso) : 0)
  return (a: SunoAccount, b: SunoAccount) => {
    switch (sort) {
      case 'manual':
        return a.position - b.position
      case 'priority':
        // Lower numbers are scheduled first, as the gateway does.
        return a.priority - b.priority || b.weight - a.weight
      case 'credits':
        return credits(b) - credits(a)
      case 'lastUsed':
        return time(b.lastUsedAt) - time(a.lastUsedAt)
      case 'failures':
        return b.failureCount - a.failureCount
      case 'name':
        return a.name.localeCompare(b.name)
      case 'created':
        return time(b.createdAt) - time(a.createdAt)
    }
  }
}

/**
 * The upstream Suno account pool, as kiro2api's credentials page: a status
 * strip that filters by state, a toolbar, then cards (the default) or a
 * table, with batch actions for the selection.
 */
export function Accounts() {
  const { t } = useTranslation()
  const can = useCan()
  const canCreate = can('account:create')
  const canUpdate = can('account:update')
  const canDelete = can('account:delete')
  const canBulk = canUpdate || canDelete
  const { data, isPending, isFetching, refetch } = useAccounts()
  const now = useNow()
  const relative = useRelativeTime()
  const { number } = useNumbers()

  const [view, setView] = useState<AccountView>(() =>
    stored(VIEW_KEY, 'card', ['card', 'table'])
  )
  const [privacy, setPrivacy] = useState(
    () => stored(PRIVACY_KEY, 'off', ['on', 'off']) === 'on'
  )
  const [stateFilter, setStateFilter] = useState<AccountState | 'all'>('all')
  const [filters, setFilters] = useState(DEFAULT_FILTERS)
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [editing, setEditing] = useState<SunoAccount | null>(null)
  const [importing, setImporting] = useState(false)
  const [batchImporting, setBatchImporting] = useState(false)
  const reorder = useReorderAccounts()
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    })
  )
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })

  const accounts = useMemo(() => data ?? [], [data])
  const groups = useMemo(() => {
    const byId = new Map<string, { id: string; name: string }>()
    for (const a of accounts) if (a.group) byId.set(a.group.id, a.group)
    return [...byId.values()].sort((a, b) => a.name.localeCompare(b.name))
  }, [accounts])

  const counts = useMemo(() => {
    const result = Object.fromEntries(STATES.map((s) => [s, 0])) as Record<
      AccountState,
      number
    >
    for (const a of accounts) result[accountState(a, now)]++
    return result
  }, [accounts, now])

  const rows = useMemo(() => {
    const q = filters.q.trim().toLowerCase()
    return accounts
      .filter((a) => {
        if (stateFilter !== 'all' && accountState(a, now) !== stateFilter)
          return false
        if (filters.tier !== 'all' && a.tier !== filters.tier) return false
        if (filters.group === 'none' && a.group) return false
        if (
          filters.group !== 'all' &&
          filters.group !== 'none' &&
          a.group?.id !== filters.group
        )
          return false
        if (!q) return true
        return [a.name, a.note, a.proxy?.name, a.proxy?.display]
          .filter(Boolean)
          .some((field) => field!.toLowerCase().includes(q))
      })
      .sort(compare(filters.sort))
  }, [accounts, filters, stateFilter, now])

  // Back to the first page whenever the filters change.
  useEffect(() => {
    setPagination((p) => ({ ...p, pageIndex: 0 }))
  }, [filters, stateFilter])

  const columns = useMemo(
    () =>
      getAccountColumns({
        t,
        now,
        privacy,
        canSelect: canBulk,
        canUpdate,
        number,
        relative,
        onEdit: setEditing,
      }),
    [t, now, privacy, canBulk, canUpdate, number, relative]
  )

  // eslint-disable-next-line react-hooks/incompatible-library
  const table = useReactTable({
    data: rows,
    columns,
    getRowId: (a) => a.id,
    state: { rowSelection, pagination },
    onRowSelectionChange: setRowSelection,
    onPaginationChange: setPagination,
    autoResetPageIndex: false,
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
  })

  // Selected accounts that still exist (a delete may remove some).
  const selectedIds = Object.keys(rowSelection).filter(
    (id) => rowSelection[id] && accounts.some((a) => a.id === id)
  )
  const pageRows = table.getRowModel().rows
  // Cards can be dragged only in the manual order (kiro2api does the same).
  const draggable = filters.sort === 'manual' && canUpdate

  const onDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return
    const ids = pageRows.map((row) => row.id)
    const from = ids.indexOf(String(active.id))
    const to = ids.indexOf(String(over.id))
    if (from < 0 || to < 0) return
    reorder.mutate(arrayMove(ids, from, to))
  }

  const switchView = (next: AccountView) => {
    setView(next)
    store(VIEW_KEY, next)
  }
  const switchPrivacy = (on: boolean) => {
    setPrivacy(on)
    store(PRIVACY_KEY, on ? 'on' : 'off')
  }

  const allPageSelected =
    pageRows.length > 0 && table.getIsAllPageRowsSelected()

  return (
    <>
      <AppHeader />
      <SectionPage
        fixed
        title={t('Accounts')}
        actions={
          <>
            {canBulk && (
              <Button
                variant={allPageSelected ? 'secondary' : 'outline'}
                size='sm'
                aria-pressed={allPageSelected}
                onClick={() =>
                  table.toggleAllPageRowsSelected(!allPageSelected)
                }
                disabled={pageRows.length === 0}
              >
                {allPageSelected ? <CheckSquare /> : <Square />}
                {t('Select page')}
              </Button>
            )}
            <Button
              variant='outline'
              size='sm'
              onClick={() => void refetch()}
              disabled={isFetching}
            >
              <RefreshCw className={cn(isFetching && 'animate-spin')} />
              {t('Refresh')}
            </Button>
            {canCreate ? (
              <DropdownMenu modal={false}>
                <DropdownMenuTrigger asChild>
                  <Button variant='outline' size='sm'>
                    {t('Import / export')}
                    <ChevronDown />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align='end' className='w-48'>
                  <DropdownMenuLabel className='text-xs text-muted-foreground'>
                    {t('Import / export')}
                  </DropdownMenuLabel>
                  <DropdownMenuGroup>
                    <DropdownMenuItem onSelect={() => setBatchImporting(true)}>
                      <FileUp />
                      {t('Batch import')}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      disabled={accounts.length === 0}
                      onSelect={() => {
                        const count = downloadAccounts(accounts)
                        toast.success(
                          t('Exported {{count}} accounts', { count })
                        )
                      }}
                    >
                      <FileDown />
                      {t('Export account list')}
                    </DropdownMenuItem>
                  </DropdownMenuGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            ) : (
              <Button
                variant='outline'
                size='sm'
                disabled={accounts.length === 0}
                onClick={() => {
                  const count = downloadAccounts(accounts)
                  toast.success(t('Exported {{count}} accounts', { count }))
                }}
              >
                <FileDown />
                {t('Export account list')}
              </Button>
            )}
            {canCreate && (
              <Button size='sm' onClick={() => setImporting(true)}>
                <Plus />
                {t('Add account')}
              </Button>
            )}
          </>
        }
      >
        <div className='flex min-h-0 flex-1 flex-col gap-3'>
          <AccountsToolbar
            filters={filters}
            onChange={(patch) => setFilters((f) => ({ ...f, ...patch }))}
            groups={groups}
            privacy={privacy}
            onPrivacyChange={switchPrivacy}
            view={view}
            onViewChange={switchView}
            filtered={
              stateFilter !== 'all' ||
              filters.q !== '' ||
              filters.group !== 'all' ||
              filters.tier !== 'all'
            }
            onReset={() => {
              setStateFilter('all')
              setFilters((f) => ({ ...DEFAULT_FILTERS, sort: f.sort }))
            }}
          />
          <StatusStrip
            counts={counts}
            total={accounts.length}
            value={stateFilter}
            onChange={setStateFilter}
          />
          {canBulk && (
            <div className='flex items-center gap-2 text-xs text-muted-foreground'>
              <button
                type='button'
                className='hover:text-foreground'
                onClick={() => table.toggleAllPageRowsSelected(true)}
              >
                {t('Select page')}
              </button>
              <span>·</span>
              <button
                type='button'
                className='hover:text-foreground'
                onClick={() =>
                  setRowSelection(
                    Object.fromEntries(rows.map((a) => [a.id, true]))
                  )
                }
              >
                {t('Select all {{count}} matching', { count: rows.length })}
              </button>
            </div>
          )}

          {isPending ? (
            <div className='min-h-0 flex-1 overflow-y-auto'>
              <div className='grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] gap-4'>
                {Array.from({ length: 6 }, (_, i) => (
                  <Skeleton key={i} className='h-80 rounded-xl' />
                ))}
              </div>
            </div>
          ) : rows.length === 0 ? (
            <div className='flex min-h-40 flex-1 flex-col items-center justify-center gap-3 rounded-xl border border-dashed py-16 text-center'>
              <span className='flex size-12 items-center justify-center rounded-xl bg-primary/10 text-primary'>
                <Server className='size-6' />
              </span>
              <p className='text-sm text-muted-foreground'>
                {accounts.length === 0
                  ? t('No accounts yet. Import one to get started.')
                  : stateFilter !== 'all'
                    ? t('No {{state}} accounts match.', {
                        state: t(STATE_STYLES[stateFilter].label),
                      })
                    : t('No accounts match the filters.')}
              </p>
              {accounts.length > 0 && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => {
                    setStateFilter('all')
                    setFilters(DEFAULT_FILTERS)
                  }}
                >
                  {t('Show all accounts')}
                </Button>
              )}
            </div>
          ) : view === 'card' ? (
            <div className='-mx-1 min-h-0 flex-1 overflow-y-auto px-1 py-1'>
              <DndContext
                sensors={sensors}
                collisionDetection={closestCenter}
                onDragEnd={onDragEnd}
              >
                <SortableContext
                  items={pageRows.map((row) => row.id)}
                  strategy={rectSortingStrategy}
                >
                  <div
                    className={cn(
                      'grid grid-cols-[repeat(auto-fill,minmax(min(100%,320px),1fr))] items-stretch gap-4',
                      selectedIds.length > 0 && 'pb-16'
                    )}
                  >
                    {pageRows.map((row) => (
                      <AccountCard
                        key={row.id}
                        account={row.original}
                        now={now}
                        privacy={privacy}
                        draggable={draggable}
                        selected={row.getIsSelected()}
                        onSelectedChange={row.toggleSelected}
                        onEdit={() => setEditing(row.original)}
                      />
                    ))}
                  </div>
                </SortableContext>
              </DndContext>
            </div>
          ) : (
            <div className='min-h-40 flex-1 overflow-hidden rounded-lg border'>
              <Table
                containerClassName={cn(
                  'h-full overflow-auto',
                  selectedIds.length > 0 && 'pb-16'
                )}
              >
                <TableHeader className='sticky top-0 z-10'>
                  {table.getHeaderGroups().map((group) => (
                    <TableRow key={group.id}>
                      {group.headers.map((header) => (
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
                  {pageRows.map((row) => (
                    <TableRow
                      key={row.id}
                      data-state={row.getIsSelected() && 'selected'}
                      className={cn(
                        'border-s-[3px]',
                        STATE_STYLES[accountState(row.original, now)].rail
                      )}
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
                  ))}
                </TableBody>
              </Table>
            </div>
          )}

          <BulkBar ids={selectedIds} onClear={() => setRowSelection({})} />
        </div>
        <PageFooter>
          <DataTablePagination table={table} rowCount={rows.length} />
        </PageFooter>
      </SectionPage>
      {canCreate && (
        <>
          <ImportAccountDialog
            open={importing}
            onClose={() => setImporting(false)}
          />
          <BatchImportDialog
            open={batchImporting}
            onClose={() => setBatchImporting(false)}
          />
        </>
      )}
      {canUpdate && (
        <AccountEditDialog account={editing} onClose={() => setEditing(null)} />
      )}
    </>
  )
}
