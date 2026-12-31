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
  Activity,
  Globe,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Trash2,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { copyText } from '@/lib/clipboard'
import { useRelativeTime } from '@/lib/format'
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
import {
  useDeleteProxies,
  useProxies,
  useSetProxiesStatus,
  useTestProxies,
} from './api'
import { getProxyColumns } from './components/proxies-columns'
import { ProxyAccountsDialog } from './components/proxy-accounts-dialog'
import { ProxyFormDialog } from './components/proxy-form-dialog'
import { proxyAddress } from './data/seeds'
import type { Proxy, ProxyProtocol } from './data/types'

type StatusFilter = 'all' | 'active' | 'failing' | 'disabled' | 'expired'

/**
 * The outbound proxies, as sub2api's IP management: one central list that
 * accounts point at, with each proxy's exit IP, latency, whether Suno
 * answers through it, how many accounts share it, and when it expires.
 */
export function Proxies() {
  const { t } = useTranslation()
  const can = useCan()
  const canCreate = can('proxy:create')
  const canUpdate = can('proxy:update')
  const canDelete = can('proxy:delete')
  const canBulk = canUpdate || canDelete
  const { data, isPending, isFetching, refetch } = useProxies()
  const test = useTestProxies()
  const remove = useDeleteProxies()
  const setStatus = useSetProxiesStatus()
  const relative = useRelativeTime()

  const [q, setQ] = useState('')
  const [protocol, setProtocol] = useState<ProxyProtocol | 'all'>('all')
  const [status, setStatusFilter] = useState<StatusFilter>('all')
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [form, setForm] = useState<'create' | Proxy | null>(null)
  const [accountsOf, setAccountsOf] = useState<Proxy | null>(null)
  const [toDelete, setToDelete] = useState<Proxy[] | null>(null)
  const [testingIds, setTestingIds] = useState<Set<string>>(new Set())

  const proxies = useMemo(() => data ?? [], [data])
  const proxyById = useMemo(
    () => new Map(proxies.map((p) => [p.id, p])),
    [proxies]
  )
  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return proxies.filter((p) => {
      if (protocol !== 'all' && p.protocol !== protocol) return false
      const failing = p.status === 'active' && p.check !== null && !p.check.ok
      if (status === 'failing' && !failing) return false
      if (status === 'active' && (p.status !== 'active' || failing))
        return false
      if (
        (status === 'disabled' || status === 'expired') &&
        p.status !== status
      )
        return false
      if (!needle) return true
      const upstream = p.upstreamProxyId
        ? proxyById.get(p.upstreamProxyId)
        : undefined
      return [
        p.name,
        p.note,
        proxyAddress(p),
        upstream?.name,
        p.check?.exitIp,
        p.check?.city,
      ]
        .filter(Boolean)
        .some((s) => s!.toLowerCase().includes(needle))
    })
  }, [proxies, proxyById, q, protocol, status])

  useEffect(() => {
    setPagination((p) => ({ ...p, pageIndex: 0 }))
  }, [q, protocol, status])

  const runTest = (ids: string[]) => {
    setTestingIds((s) => new Set([...s, ...ids]))
    test.mutate(ids, {
      onSettled: () =>
        setTestingIds((s) => {
          const next = new Set(s)
          for (const id of ids) next.delete(id)
          return next
        }),
    })
  }

  const columns = useMemo(
    () =>
      getProxyColumns({
        t,
        relative,
        proxyById,
        canUpdate,
        canDelete,
        testing: (id) => testingIds.has(id),
        onTest: (p) => runTest([p.id]),
        onEdit: setForm,
        onCopy: (p) => {
          const url = p.username
            ? `${p.protocol}://${p.username}@${p.host}:${p.port}`
            : proxyAddress(p)
          void copyText(url, t('Proxy URL copied'))
        },
        onDelete: (p) => setToDelete([p]),
        onShowAccounts: setAccountsOf,
      }),
    // runTest only reads state setters and a stable mutate.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [t, relative, proxyById, canUpdate, canDelete, testingIds]
  )

  // eslint-disable-next-line react-hooks/incompatible-library
  const table = useReactTable({
    data: rows,
    columns,
    getRowId: (p) => p.id,
    state: { rowSelection, pagination },
    onRowSelectionChange: setRowSelection,
    onPaginationChange: setPagination,
    autoResetPageIndex: false,
    getCoreRowModel: getCoreRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
  })

  const selected = proxies.filter((p) => rowSelection[p.id])
  const filtered = q.trim() !== '' || protocol !== 'all' || status !== 'all'
  const testable = proxies.filter((p) => p.status === 'active')

  return (
    <>
      <AppHeader />
      <SectionPage
        fixed
        title={t('Proxies')}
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
            {canUpdate && (
              <Button
                variant='outline'
                size='sm'
                disabled={test.isPending || testable.length === 0}
                onClick={() => runTest(testable.map((p) => p.id))}
                title={t('Check every enabled proxy')}
              >
                <Activity className={cn(test.isPending && 'animate-pulse')} />
                {t('Test all')}
              </Button>
            )}
            {canCreate && (
              <Button size='sm' onClick={() => setForm('create')}>
                <Plus />
                {t('Add proxy')}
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
              placeholder={t('Search name, address, exit IP or city')}
              aria-label={t('Search proxies')}
            />
            <Select
              value={protocol}
              onValueChange={(v) => setProtocol(v as typeof protocol)}
            >
              <SelectTrigger
                size='sm'
                className='h-8 w-32'
                aria-label={t('Protocol')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='all'>{t('All protocols')}</SelectItem>
                <SelectItem value='http'>HTTP</SelectItem>
                <SelectItem value='https'>HTTPS</SelectItem>
                <SelectItem value='socks5'>SOCKS5</SelectItem>
                <SelectItem value='socks5h'>SOCKS5H</SelectItem>
              </SelectContent>
            </Select>
            <Select
              value={status}
              onValueChange={(v) => setStatusFilter(v as StatusFilter)}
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
                <SelectItem value='active'>{t('Enabled')}</SelectItem>
                <SelectItem value='failing'>{t('Failing')}</SelectItem>
                <SelectItem value='disabled'>{t('Disabled')}</SelectItem>
                <SelectItem value='expired'>{t('Expired')}</SelectItem>
              </SelectContent>
            </Select>
            {filtered && (
              <Button
                variant='ghost'
                size='sm'
                className='h-8'
                onClick={() => {
                  setQ('')
                  setProtocol('all')
                  setStatusFilter('all')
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
                      className={cn(
                        row.original.status !== 'active' && 'opacity-60'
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
                  ))
                ) : (
                  <TableRow>
                    <TableCell
                      colSpan={columns.length}
                      className='h-40 text-center text-muted-foreground'
                    >
                      {isPending ? (
                        t('Loading...')
                      ) : proxies.length === 0 ? (
                        <span className='inline-flex flex-col items-center gap-2'>
                          <Globe className='size-6' />
                          {t(
                            'No proxies yet. Add one so accounts do not share the server’s IP.'
                          )}
                        </span>
                      ) : (
                        t('No proxies match the filters.')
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
                    disabled={test.isPending}
                    onClick={() => runTest(selected.map((p) => p.id))}
                  >
                    <Activity />
                    {t('Test')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={setStatus.isPending}
                    onClick={() =>
                      setStatus.mutate({
                        ids: selected.map((p) => p.id),
                        status: 'active',
                      })
                    }
                  >
                    <Power />
                    {t('Enable')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    disabled={setStatus.isPending}
                    onClick={() =>
                      setStatus.mutate({
                        ids: selected.map((p) => p.id),
                        status: 'disabled',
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
                  disabled={remove.isPending}
                  onClick={() => setToDelete(selected)}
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

      <ProxyFormDialog
        target={form}
        proxies={proxies}
        onClose={() => setForm(null)}
      />
      <ProxyAccountsDialog
        proxy={accountsOf}
        onClose={() => setAccountsOf(null)}
      />
      <ConfirmDialog
        open={toDelete !== null}
        onOpenChange={(open) => !open && setToDelete(null)}
        destructive
        title={t('Delete proxies?')}
        desc={
          toDelete?.length === 1
            ? t('{{name}} will be deleted. This cannot be undone.', {
                name: toDelete[0].name,
              })
            : t(
                '{{count}} proxies will be deleted; ones still used by accounts or other proxies are skipped. This cannot be undone.',
                { count: toDelete?.length ?? 0 }
              )
        }
        confirmText={t('Delete')}
        isLoading={remove.isPending}
        handleConfirm={() =>
          toDelete &&
          remove.mutate(
            toDelete.map((p) => p.id),
            {
              onSuccess: () => {
                setToDelete(null)
                setRowSelection({})
              },
            }
          )
        }
      />
    </>
  )
}
