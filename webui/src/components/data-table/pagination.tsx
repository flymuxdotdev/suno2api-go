import { type Table } from '@tanstack/react-table'
import {
  ChevronLeft,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn, getPageNumbers } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

// The API caps page_size at 100.
const PAGE_SIZES = [10, 20, 30, 40, 50, 100]

type PaginationProps = {
  /** Zero-based. */
  pageIndex: number
  pageSize: number
  /** Rows across all pages. */
  rowCount: number
  onPageChange: (pageIndex: number) => void
  onPageSizeChange: (pageSize: number) => void
  className?: string
}

const NAV_BUTTON =
  'size-8 p-0 text-muted-foreground hover:text-foreground disabled:text-muted-foreground/50'

/**
 * The list footer, as in flymux: total, page size and page buttons in one
 * right-aligned row. Narrow footers drop the first/last buttons and the
 * page-size label.
 */
export function Pagination({
  pageIndex,
  pageSize,
  rowCount,
  onPageChange,
  onPageSizeChange,
  className,
}: PaginationProps) {
  const { t } = useTranslation()
  const pageCount = Math.max(1, Math.ceil(rowCount / pageSize))
  const current = Math.min(pageIndex, pageCount - 1) + 1
  const canPrevious = current > 1
  const canNext = current < pageCount

  return (
    <nav
      aria-label={t('Pagination')}
      className={cn(
        '@container/pagination flex min-w-0 items-center justify-end',
        className
      )}
    >
      <div className='flex min-w-0 flex-wrap items-center justify-end gap-x-3 gap-y-2'>
        <p className='shrink-0 text-sm whitespace-nowrap text-muted-foreground tabular-nums'>
          {t('Total: {{count}}', { count: rowCount })}
        </p>
        <div className='flex shrink-0 items-center gap-2'>
          <span className='hidden text-sm whitespace-nowrap text-muted-foreground @2xl/pagination:inline'>
            {t('Rows per page')}
          </span>
          <Select
            value={`${pageSize}`}
            onValueChange={(value) => onPageSizeChange(Number(value))}
          >
            <SelectTrigger
              aria-label={t('Rows per page')}
              className='w-[70px] tabular-nums'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent side='top'>
              {PAGE_SIZES.map((size) => (
                <SelectItem key={size} value={`${size}`}>
                  {size}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className='flex shrink-0 items-center gap-1'>
          <Button
            variant='outline'
            aria-label={t('Go to first page')}
            className={cn(NAV_BUTTON, '@max-lg/pagination:hidden')}
            disabled={!canPrevious}
            onClick={() => onPageChange(0)}
          >
            <ChevronsLeft />
          </Button>
          <Button
            variant='outline'
            aria-label={t('Go to previous page')}
            className={NAV_BUTTON}
            disabled={!canPrevious}
            onClick={() => onPageChange(current - 2)}
          >
            <ChevronLeft />
          </Button>
          {getPageNumbers(current, pageCount).map((page, index) =>
            typeof page === 'number' ? (
              <Button
                key={page}
                variant={page === current ? 'default' : 'outline'}
                aria-label={t('Go to page {{page}}', { page })}
                aria-current={page === current ? 'page' : undefined}
                className={cn(
                  'h-8 min-w-8 px-2 tabular-nums',
                  page === current
                    ? 'font-semibold'
                    : 'text-muted-foreground hover:text-foreground'
                )}
                onClick={() => onPageChange(page - 1)}
              >
                {page}
              </Button>
            ) : (
              <span
                key={`gap-${index}`}
                aria-hidden='true'
                className='px-1 text-sm text-muted-foreground/60'
              >
                …
              </span>
            )
          )}
          <Button
            variant='outline'
            aria-label={t('Go to next page')}
            className={NAV_BUTTON}
            disabled={!canNext}
            onClick={() => onPageChange(current)}
          >
            <ChevronRight />
          </Button>
          <Button
            variant='outline'
            aria-label={t('Go to last page')}
            className={cn(NAV_BUTTON, '@max-lg/pagination:hidden')}
            disabled={!canNext}
            onClick={() => onPageChange(pageCount - 1)}
          >
            <ChevronsRight />
          </Button>
        </div>
      </div>
    </nav>
  )
}

type DataTablePaginationProps<TData> = {
  table: Table<TData>
  /** Rows across all pages; defaults to the table's own count. */
  rowCount?: number
  className?: string
}

/** <Pagination> driven by a TanStack table. */
export function DataTablePagination<TData>({
  table,
  rowCount,
  className,
}: DataTablePaginationProps<TData>) {
  const { pageIndex, pageSize } = table.getState().pagination
  return (
    <Pagination
      pageIndex={pageIndex}
      pageSize={pageSize}
      rowCount={rowCount ?? table.getRowCount()}
      onPageChange={table.setPageIndex}
      onPageSizeChange={table.setPageSize}
      className={className}
    />
  )
}
