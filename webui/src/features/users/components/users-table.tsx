import { useCallback, useEffect, useMemo, useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import {
  type VisibilityState,
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { listUsersOptions } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { useFormatDateTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { type NavigateFn, useTableUrlState } from '@/hooks/use-table-url-state'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  DataTablePagination,
  DataTableViewOptions,
} from '@/components/data-table'
import { PageFooter } from '@/components/layout/section-page'
import { DEFAULT_PAGE_SIZE } from '../data/data'
import { getUsersColumns } from './users-columns'
import { type UsersFilters, UsersToolbar } from './users-toolbar'

type UsersSearch = UsersFilters & {
  page?: number
  pageSize?: number
}

type UsersTableProps = {
  search: UsersSearch
  navigate: NavigateFn
}

/**
 * The users list. Paging and filters live in the URL and are applied by the
 * server (GET /api/admin/users); the table only renders the current page.
 */
export function UsersTable({ search, navigate }: UsersTableProps) {
  const { t } = useTranslation()
  const can = useCan()
  const formatDateTime = useFormatDateTime()
  const canUpdate = can('user:update')
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>({})

  const { pagination, onPaginationChange, ensurePageInRange } =
    useTableUrlState({
      search,
      navigate,
      pagination: { defaultPage: 1, defaultPageSize: DEFAULT_PAGE_SIZE },
      globalFilter: { enabled: false },
    })

  const { data, isPending } = useQuery({
    ...listUsersOptions({
      query: {
        page: pagination.pageIndex + 1,
        pageSize: pagination.pageSize,
        q: search.q,
        status: search.status,
        roleId: search.roleId,
      },
    }),
    placeholderData: keepPreviousData,
  })

  const columns = useMemo(
    () => getUsersColumns({ t, formatDateTime, canUpdate }),
    [t, formatDateTime, canUpdate]
  )

  const total = data?.total ?? 0
  const pageCount = Math.max(1, Math.ceil(total / pagination.pageSize))

  // eslint-disable-next-line react-hooks/incompatible-library
  const table = useReactTable({
    data: data?.items ?? [],
    columns,
    getRowId: (user) => user.id,
    state: { pagination, columnVisibility },
    manualPagination: true,
    manualFiltering: true,
    manualSorting: true,
    pageCount,
    onPaginationChange,
    onColumnVisibilityChange: setColumnVisibility,
    getCoreRowModel: getCoreRowModel(),
  })

  // e.g. after the last user of the last page left the filter.
  useEffect(() => {
    if (data) ensurePageInRange(pageCount)
  }, [data, pageCount, ensurePageInRange])

  const onFiltersChange = useCallback(
    (patch: UsersFilters) =>
      navigate({
        search: (prev) => ({ ...prev, ...patch, page: undefined }),
        replace: true,
      }),
    [navigate]
  )

  const rows = table.getRowModel().rows

  return (
    // Fills the page body: the table scrolls inside its frame under a sticky
    // header, and the pagination goes to the page footer.
    <div className='flex min-h-0 flex-1 flex-col gap-3'>
      <div className='flex shrink-0 items-start justify-between gap-2'>
        <UsersToolbar
          filters={{
            q: search.q,
            status: search.status,
            roleId: search.roleId,
          }}
          onChange={onFiltersChange}
        />
        <DataTableViewOptions table={table} />
      </div>
      <div className='min-h-40 flex-1 overflow-hidden rounded-lg border'>
        <Table containerClassName='h-full overflow-auto'>
          <TableHeader className='sticky top-0 z-10'>
            {table.getHeaderGroups().map((headerGroup) => (
              <TableRow key={headerGroup.id} className='group/row'>
                {headerGroup.headers.map((header) => (
                  <TableHead
                    key={header.id}
                    colSpan={header.colSpan}
                    className={cn(
                      // Opaque for sticky columns; matches the header band.
                      'bg-table-header',
                      header.column.columnDef.meta?.className,
                      header.column.columnDef.meta?.thClassName
                    )}
                  >
                    {header.isPlaceholder
                      ? null
                      : flexRender(
                          header.column.columnDef.header,
                          header.getContext()
                        )}
                  </TableHead>
                ))}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {rows.length ? (
              rows.map((row) => (
                <TableRow key={row.id} className='group/row'>
                  {row.getVisibleCells().map((cell) => (
                    <TableCell
                      key={cell.id}
                      className={cn(
                        'bg-background group-hover/row:bg-muted',
                        cell.column.columnDef.meta?.className,
                        cell.column.columnDef.meta?.tdClassName
                      )}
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
                  className='h-24 text-center text-muted-foreground'
                >
                  {isPending ? t('Loading...') : t('No users found.')}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      <PageFooter>
        <DataTablePagination table={table} rowCount={total} />
      </PageFooter>
    </div>
  )
}
