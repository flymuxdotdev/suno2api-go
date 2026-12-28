import { useState } from 'react'
import { msg } from '@/i18n/msg'
import { ArrowLeftRight, Clock, RefreshCw, ScrollText, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers, useRelativeTime } from '@/lib/format'
import { OPERATION_LABELS, SUNO_OPERATIONS } from '@/lib/suno'
import { cn } from '@/lib/utils'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { Badge } from '@/components/ui/badge'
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
import { Pagination } from '@/components/data-table/pagination'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { SearchInput } from '@/components/search-input'
import { useUsageFacets, useUsageLogs } from './api'
import { AttemptChain } from './components/attempt-chain'
import { UsageDetailSheet } from './components/usage-detail-sheet'
import type { UsageFilters, UsageLog, UsageRange } from './data/types'
import {
  ERROR_LABELS,
  STATUS_LABELS,
  STATUS_TONES,
  formatUsageModel,
  useFormatDuration,
} from './lib/labels'

const DEFAULT_FILTERS: UsageFilters = {
  range: '24h',
  q: '',
  status: 'all',
  operation: 'all',
  model: 'all',
  keyId: 'all',
  accountId: 'all',
  failoverOnly: false,
}

const RANGES: { value: UsageRange; label: string }[] = [
  { value: '1h', label: msg('Last hour') },
  { value: '24h', label: msg('Last 24 hours') },
  { value: '7d', label: msg('Last 7 days') },
  { value: '30d', label: msg('Last 30 days') },
]

/**
 * Every call to the gateway: one row per call with the accounts it went
 * through. A row opens the call in full.
 */
export function UsageLogs() {
  const { t } = useTranslation()
  const [filters, setFilters] = useState(DEFAULT_FILTERS)
  const [page, setPage] = useState({ index: 0, size: 20 })
  const [open, setOpen] = useState<UsageLog | null>(null)

  // The search box runs a scan on the server: query once typing pauses.
  const q = useDebouncedValue(filters.q)
  const logs = useUsageLogs({ ...filters, q }, page)
  const facets = useUsageFacets()
  const visible = logs.data?.logs ?? []
  const total = logs.data?.total ?? 0

  const set = <K extends keyof UsageFilters>(
    key: K,
    value: UsageFilters[K]
  ) => {
    setFilters((f) => ({ ...f, [key]: value }))
    setPage((p) => ({ ...p, index: 0 }))
  }
  const filtered =
    JSON.stringify({ ...filters, range: DEFAULT_FILTERS.range }) !==
    JSON.stringify(DEFAULT_FILTERS)

  return (
    <>
      <AppHeader />
      <SectionPage fixed title={t('Usage Logs')}>
        <div className='flex min-h-0 flex-1 flex-col gap-3'>
          <div className='flex flex-wrap items-center gap-2'>
            <Select
              value={filters.range}
              onValueChange={(v) => set('range', v as UsageRange)}
            >
              <SelectTrigger
                size='sm'
                className='h-8 w-36'
                aria-label={t('Time range')}
              >
                <Clock className='size-4 text-muted-foreground' />
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {RANGES.map((r) => (
                  <SelectItem key={r.value} value={r.value}>
                    {t(r.label)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <SearchInput
              value={filters.q}
              onChange={(q) => set('q', q)}
              placeholder={t('Search request ID, task, song ID, IP or error')}
              aria-label={t('Search usage logs')}
            />
            <FilterSelect
              label={t('Status')}
              value={filters.status}
              onChange={(v) => set('status', v as UsageFilters['status'])}
              all={t('All statuses')}
              options={(['success', 'failed', 'running'] as const).map((s) => ({
                value: s,
                label: t(STATUS_LABELS[s]),
              }))}
            />
            <FilterSelect
              label={t('Operation')}
              value={filters.operation}
              onChange={(v) => set('operation', v as UsageFilters['operation'])}
              all={t('All operations')}
              options={SUNO_OPERATIONS.map((o) => ({
                value: o,
                label: t(OPERATION_LABELS[o] ?? o),
              }))}
            />
            <FilterSelect
              label={t('Model')}
              value={filters.model}
              onChange={(v) => set('model', v)}
              all={t('All models')}
              options={(facets.data?.models ?? []).map((m) => ({
                value: m,
                label: m,
              }))}
            />
            <FilterSelect
              label={t('API key')}
              value={filters.keyId}
              onChange={(v) => set('keyId', v)}
              all={t('All keys')}
              options={(facets.data?.keys ?? []).map((k) => ({
                value: k.id,
                label: k.name,
              }))}
            />
            <FilterSelect
              label={t('Account')}
              value={filters.accountId}
              onChange={(v) => set('accountId', v)}
              all={t('All accounts')}
              options={(facets.data?.accounts ?? []).map((a) => ({
                value: a.id,
                label: a.name,
              }))}
            />
            <Button
              variant='outline'
              size='sm'
              aria-pressed={filters.failoverOnly}
              onClick={() => set('failoverOnly', !filters.failoverOnly)}
              className={cn(
                'h-8',
                filters.failoverOnly &&
                  'border-primary bg-primary/10 text-primary hover:bg-primary/15 hover:text-primary'
              )}
            >
              <ArrowLeftRight />
              {t('Failover only')}
            </Button>
            {filtered && (
              <Button
                variant='ghost'
                size='sm'
                className='h-8'
                onClick={() => {
                  setFilters((f) => ({ ...DEFAULT_FILTERS, range: f.range }))
                  setPage((p) => ({ ...p, index: 0 }))
                }}
              >
                <X />
                {t('Clear filters')}
              </Button>
            )}
            <Button
              variant='outline'
              size='icon'
              className='size-8'
              aria-label={t('Refresh')}
              title={t('Refresh')}
              onClick={() => void logs.refetch()}
              disabled={logs.isFetching}
            >
              <RefreshCw className={cn(logs.isFetching && 'animate-spin')} />
            </Button>
          </div>

          <div className='min-h-40 flex-1 overflow-auto rounded-lg border'>
            <Table>
              <TableHeader className='sticky top-0 z-10'>
                <TableRow>
                  <TableHead className='bg-table-header'>{t('Time')}</TableHead>
                  <TableHead className='bg-table-header'>
                    {t('API key')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Operation')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Status')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Accounts tried')}
                  </TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Songs')}
                  </TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Credits')}
                  </TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Duration')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Client IP')}
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {visible.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={9}
                      className='h-40 text-center text-muted-foreground'
                    >
                      {logs.isPending ? (
                        t('Loading...')
                      ) : (
                        <span className='inline-flex flex-col items-center gap-2'>
                          <ScrollText className='size-6' />
                          {filtered
                            ? t('No calls match the filters.')
                            : t('No calls in this time range.')}
                        </span>
                      )}
                    </TableCell>
                  </TableRow>
                ) : (
                  visible.map((l) => (
                    <LogRow key={l.id} log={l} onOpen={() => setOpen(l)} />
                  ))
                )}
              </TableBody>
            </Table>
          </div>
          <Pagination
            pageIndex={page.index}
            pageSize={page.size}
            rowCount={total}
            onPageChange={(index) => setPage((p) => ({ ...p, index }))}
            onPageSizeChange={(size) => setPage({ index: 0, size })}
          />
        </div>
      </SectionPage>

      <UsageDetailSheet log={open} onClose={() => setOpen(null)} />
    </>
  )
}

function LogRow({ log, onOpen }: { log: UsageLog; onOpen: () => void }) {
  const { t } = useTranslation()
  const formatDuration = useFormatDuration()
  const relative = useRelativeTime()
  const fmt = useNumbers()
  const modelInfo = formatUsageModel(log.model, log.requestedModel)
  const songs = log.clips.filter((c) => c.status === 'complete').length
  const failedClips = log.clips.filter(
    (c) => c.status === 'error' || c.status === 'unknown'
  ).length

  return (
    <TableRow
      className='cursor-pointer'
      onClick={onOpen}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onOpen()
        }
      }}
      tabIndex={0}
      aria-label={t('Open call {{id}}', { id: log.id })}
    >
      <TableCell
        className='text-sm whitespace-nowrap text-muted-foreground'
        title={log.at}
      >
        {relative(log.at)}
      </TableCell>
      <TableCell className='max-w-40 truncate font-medium'>
        {log.keyName}
      </TableCell>
      <TableCell>
        <div className='flex flex-col'>
          <span className='text-sm'>
            {t(OPERATION_LABELS[log.operation] ?? log.operation)}
          </span>
          {modelInfo.text && (
            <span
              className='font-mono text-[11px] text-muted-foreground'
              title={
                modelInfo.mapped
                  ? t('Requested {{from}}, routed to {{to}}', {
                      from: modelInfo.requested,
                      to: modelInfo.target,
                    })
                  : undefined
              }
            >
              {modelInfo.mapped ? (
                <>
                  <span>{modelInfo.requested}</span>
                  <span className='mx-1 text-muted-foreground/70'>→</span>
                  <span className='text-foreground/80'>{modelInfo.target}</span>
                </>
              ) : (
                modelInfo.text
              )}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <div className='flex flex-col items-start gap-0.5'>
          <Badge variant='outline' className={STATUS_TONES[log.status]}>
            {t(STATUS_LABELS[log.status] ?? log.status)}
          </Badge>
          {log.errorType && (
            <span
              className='text-[11px] text-muted-foreground'
              title={log.errorMessage ?? undefined}
            >
              {t(ERROR_LABELS[log.errorType] ?? log.errorType)}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <AttemptChain log={log} />
      </TableCell>
      <TableCell
        className={cn(
          'text-end tabular-nums',
          failedClips > 0 && 'text-amber-600 dark:text-amber-400'
        )}
        title={
          failedClips > 0
            ? t('{{failed}} of {{total}} clips failed', {
                failed: failedClips,
                total: log.clips.length,
              })
            : undefined
        }
      >
        {log.clips.length === 0
          ? '—'
          : failedClips > 0
            ? `${songs}/${log.clips.length}`
            : songs}
      </TableCell>
      <TableCell className='text-end tabular-nums'>
        {log.credits === 0 ? '—' : fmt.number(log.credits)}
      </TableCell>
      <TableCell className='text-end text-sm whitespace-nowrap tabular-nums'>
        {formatDuration(log.durationMs)}
      </TableCell>
      <TableCell className='font-mono text-xs text-muted-foreground'>
        {log.clientIp}
      </TableCell>
    </TableRow>
  )
}

function FilterSelect({
  label,
  value,
  onChange,
  all,
  options,
}: {
  label: string
  value: string
  onChange: (value: string) => void
  all: string
  options: { value: string; label: string }[]
}) {
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger size='sm' className='h-8 w-32' aria-label={label}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value='all'>{all}</SelectItem>
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
