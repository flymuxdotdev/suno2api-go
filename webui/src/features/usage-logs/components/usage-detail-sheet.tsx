import type { ReactNode } from 'react'
import { AlertCircle, Copy, Music } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { copyText } from '@/lib/clipboard'
import { useFormatDateTime } from '@/lib/format'
import { OPERATION_LABELS } from '@/lib/suno'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import type { UsageLog } from '../data/types'
import {
  ERROR_LABELS,
  STATUS_LABELS,
  STATUS_TONES,
  useFormatDuration,
  outcomeTone,
} from '../lib/labels'

type UsageDetailSheetProps = {
  /** The call to show; null closes the sheet. */
  log: UsageLog | null
  onClose: () => void
}

/**
 * One call in full: who called what, what came back, and kiro2api's
 * attempt trail, every account tried and why it gave up.
 */
export function UsageDetailSheet({ log, onClose }: UsageDetailSheetProps) {
  return (
    <Sheet open={log !== null} onOpenChange={(o) => !o && onClose()}>
      <SheetContent className='flex w-full flex-col gap-0 p-0 sm:max-w-xl'>
        {log && <Detail log={log} />}
      </SheetContent>
    </Sheet>
  )
}

function Detail({ log }: { log: UsageLog }) {
  const { t } = useTranslation()
  const formatDuration = useFormatDuration()
  const formatDateTime = useFormatDateTime()
  const retries = log.attempts.length - 1

  return (
    <>
      <SheetHeader className='border-b px-5 py-4'>
        <SheetTitle className='flex flex-wrap items-center gap-2'>
          {t(OPERATION_LABELS[log.operation])}
          <span className='font-mono text-sm font-normal text-muted-foreground'>
            {log.model}
          </span>
          <Badge variant='outline' className={STATUS_TONES[log.status]}>
            {t(STATUS_LABELS[log.status])}
          </Badge>
        </SheetTitle>
        <SheetDescription>{formatDateTime(log.at)}</SheetDescription>
      </SheetHeader>

      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4'>
        {log.errorType && (
          <div className='flex gap-2 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-sm'>
            <AlertCircle className='mt-0.5 size-4 shrink-0 text-red-600 dark:text-red-400' />
            <div className='min-w-0 space-y-0.5'>
              <p className='font-medium text-red-700 dark:text-red-300'>
                {t(ERROR_LABELS[log.errorType])}
              </p>
              <p className='font-mono text-xs break-words text-muted-foreground'>
                {log.errorMessage}
              </p>
            </div>
          </div>
        )}

        <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm'>
          <Field label={t('Request ID')}>
            <Copyable value={log.id} />
          </Field>
          {log.taskId && (
            <Field label={t('Task ID')}>
              <Copyable value={log.taskId} />
            </Field>
          )}
          <Field label={t('API key')}>{log.keyName}</Field>
          <Field label={t('Endpoint')}>
            <span className='font-mono text-xs'>{log.endpoint}</span>
          </Field>
          <Field label={t('Duration')}>
            {formatDuration(log.durationMs)}
            {log.status === 'running' && ` (${t('so far')})`}
          </Field>
          <Field label={t('Credits')}>{log.credits}</Field>
          <Field label={t('Client IP')}>
            <span className='font-mono text-xs'>{log.clientIp}</span>
          </Field>
          <Field label='User-Agent'>
            <span className='font-mono text-xs break-all'>{log.userAgent}</span>
          </Field>
        </dl>

        {log.clips.length > 0 && (
          <section className='space-y-2'>
            <h3 className='text-sm font-semibold'>{t('Songs')}</h3>
            <ul className='divide-y rounded-lg border'>
              {log.clips.map((c) => (
                <li
                  key={c.id}
                  className='flex items-center gap-3 px-3 py-2 text-sm'
                >
                  <Music className='size-4 shrink-0 text-muted-foreground' />
                  <div className='min-w-0 flex-1'>
                    <p className='truncate font-medium'>{c.title}</p>
                    <p className='truncate font-mono text-[11px] text-muted-foreground'>
                      {c.id}
                    </p>
                  </div>
                  <span className='text-xs text-muted-foreground tabular-nums'>
                    {c.status === 'complete' && c.durationSec !== null
                      ? `${Math.floor(c.durationSec / 60)}:${String(c.durationSec % 60).padStart(2, '0')}`
                      : c.status === 'streaming'
                        ? t('Generating')
                        : t('Failed')}
                  </span>
                </li>
              ))}
            </ul>
          </section>
        )}

        <section className='space-y-2'>
          <h3 className='text-sm font-semibold'>
            {log.attempts.length === 0
              ? t('No account was tried')
              : retries > 0
                ? t(
                    'Attempts ({{count}}, {{retries}} moved to another account)',
                    {
                      count: log.attempts.length,
                      retries,
                    }
                  )
                : t('Attempts ({{count}})', { count: log.attempts.length })}
          </h3>
          {log.attempts.length > 0 && (
            <ol className='space-y-2'>
              {log.attempts.map((a) => (
                <li key={a.n} className='space-y-1.5 rounded-lg border p-3'>
                  <div className='flex flex-wrap items-center gap-2 text-sm'>
                    <span className='font-mono text-xs text-muted-foreground'>
                      #{a.n}
                    </span>
                    <Badge variant='outline' className={outcomeTone(a.outcome)}>
                      {a.outcome === 'success'
                        ? t('Succeeded')
                        : t(ERROR_LABELS[a.outcome])}
                    </Badge>
                    <span className='font-medium'>{a.accountName}</span>
                    <span className='ms-auto text-xs text-muted-foreground tabular-nums'>
                      {a.httpStatus === null ? '—' : `HTTP ${a.httpStatus}`} ·{' '}
                      {formatDuration(a.durationMs)}
                    </span>
                  </div>
                  {a.error && (
                    <pre className='overflow-x-auto rounded bg-muted px-2 py-1 font-mono text-[11px] whitespace-pre-wrap text-muted-foreground'>
                      {a.error}
                    </pre>
                  )}
                </li>
              ))}
            </ol>
          )}
        </section>
      </div>
    </>
  )
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className='text-muted-foreground'>{label}</dt>
      <dd className='min-w-0'>{children}</dd>
    </>
  )
}

function Copyable({ value }: { value: string }) {
  const { t } = useTranslation()
  return (
    <span className='inline-flex max-w-full items-center gap-1'>
      <span className={cn('truncate font-mono text-xs')}>{value}</span>
      <Button
        type='button'
        variant='ghost'
        size='icon'
        className='size-6 shrink-0'
        aria-label={t('Copy {{value}}', { value })}
        onClick={() => void copyText(value)}
      >
        <Copy className='size-3.5' />
      </Button>
    </span>
  )
}
