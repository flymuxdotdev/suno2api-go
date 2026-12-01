import { useState, type ReactNode } from 'react'
import {
  AlertCircle,
  ChevronDown,
  ChevronRight,
  Copy,
  Loader2,
  Music,
  Play,
  Square,
} from 'lucide-react'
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
import { useUsageClipMedia } from '../api'
import type { UsageClip, UsageLog, UsageRequestParams } from '../data/types'
import {
  ERROR_LABELS,
  STATUS_LABELS,
  STATUS_TONES,
  formatUsageModel,
  useFormatDuration,
  outcomeTone,
} from '../lib/labels'

type UsageDetailSheetProps = {
  /** The call to show; null closes the sheet. */
  log: UsageLog | null
  onClose: () => void
}

/**
 * One call in full: who called what, what came back, and its attempt
 * trail, every account tried and why it gave up.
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
  const modelInfo = formatUsageModel(log.model, log.requestedModel)
  const [playingClipId, setPlayingClipId] = useState<string | null>(null)

  return (
    <>
      <SheetHeader className='border-b px-5 py-4'>
        <SheetTitle className='flex flex-wrap items-center gap-2'>
          {t(OPERATION_LABELS[log.operation] ?? log.operation)}
          {modelInfo.text && (
            <span className='font-mono text-sm font-normal text-muted-foreground'>
              {modelInfo.text}
            </span>
          )}
          <Badge variant='outline' className={STATUS_TONES[log.status]}>
            {t(STATUS_LABELS[log.status] ?? log.status)}
          </Badge>
        </SheetTitle>
        <SheetDescription>{formatDateTime(log.at)}</SheetDescription>
      </SheetHeader>

      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4'>
        {(log.errorType || log.errorMessage) && (
          <div className='flex gap-2 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-sm'>
            <AlertCircle className='mt-0.5 size-4 shrink-0 text-red-600 dark:text-red-400' />
            <div className='min-w-0 space-y-0.5'>
              <p className='font-medium text-red-700 dark:text-red-300'>
                {log.errorType
                  ? t(ERROR_LABELS[log.errorType] ?? log.errorType)
                  : t('Failed')}
              </p>
              {log.errorMessage && (
                <p className='font-mono text-xs break-words text-muted-foreground'>
                  {log.errorMessage}
                </p>
              )}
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
          {modelInfo.text && (
            <Field label={t('Model')}>
              {modelInfo.mapped ? (
                <span className='inline-flex flex-wrap items-center gap-1.5 font-mono text-xs'>
                  <span className='text-muted-foreground'>
                    {modelInfo.requested}
                  </span>
                  <span className='text-muted-foreground/70'>→</span>
                  <span className='font-medium text-foreground'>
                    {modelInfo.target}
                  </span>
                </span>
              ) : (
                <span className='font-mono text-xs'>{modelInfo.text}</span>
              )}
            </Field>
          )}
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

        {log.requestParams && (
          <RequestParamsSection
            params={log.requestParams}
            defaultOpen={log.status === 'failed'}
          />
        )}

        {log.clips.length > 0 && (
          <section className='space-y-2'>
            <h3 className='text-sm font-semibold'>{t('Songs')}</h3>
            <ul className='divide-y rounded-lg border'>
              {log.clips.map((c) => (
                <ClipRow
                  key={c.id}
                  clip={c}
                  playing={playingClipId === c.id}
                  onTogglePlay={() =>
                    setPlayingClipId((cur) => (cur === c.id ? null : c.id))
                  }
                />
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
                        : t(ERROR_LABELS[a.outcome] ?? a.outcome)}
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

function RequestParamsSection({
  params,
  defaultOpen,
}: {
  params: UsageRequestParams
  defaultOpen: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(defaultOpen)
  const pct = (v: number) => `${Math.round(v * 100)}%`

  const tags: string[] = []
  if (params.instrumental !== null) {
    tags.push(params.instrumental ? t('Instrumental') : t('With vocals'))
  }
  if (params.vocalGender) {
    tags.push(
      params.vocalGender === 'male'
        ? t('Male')
        : params.vocalGender === 'female'
          ? t('Female')
          : params.vocalGender
    )
  }
  if (params.weirdness !== null) {
    tags.push(`${t('Weirdness')} ${pct(params.weirdness)}`)
  }
  if (params.styleInfluence !== null) {
    tags.push(`${t('Style influence')} ${pct(params.styleInfluence)}`)
  }
  if (params.audioInfluence !== null) {
    tags.push(`${t('Audio influence')} ${pct(params.audioInfluence)}`)
  }
  if (params.variety !== null) {
    tags.push(`${t('Variety')} ${params.variety}`)
  }
  if (params.duration !== null) {
    tags.push(`${params.duration}s`)
  }
  if (params.maxMode) {
    tags.push('Max Mode')
  }

  return (
    <section className='rounded-lg border'>
      <button
        type='button'
        className='flex w-full items-center gap-2 px-3 py-2 text-start text-sm font-semibold hover:bg-muted/40'
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
      >
        {open ? (
          <ChevronDown className='size-4 shrink-0 text-muted-foreground' />
        ) : (
          <ChevronRight className='size-4 shrink-0 text-muted-foreground' />
        )}
        <span>{t('Request parameters')}</span>
        {tags.length > 0 && (
          <span className='ms-auto flex flex-wrap justify-end gap-1'>
            {tags.slice(0, 3).map((tag) => (
              <Badge
                key={tag}
                variant='secondary'
                className='px-1.5 py-0 text-[10px] font-normal'
              >
                {tag}
              </Badge>
            ))}
          </span>
        )}
      </button>

      {open && (
        <div className='space-y-3 border-t px-3 py-2.5 text-xs'>
          {tags.length > 0 && (
            <div className='flex flex-wrap gap-1.5'>
              {tags.map((tag) => (
                <Badge key={tag} variant='outline' className='font-normal'>
                  {tag}
                </Badge>
              ))}
            </div>
          )}

          {params.title && (
            <ParamBlock label={t('Title')} value={params.title} />
          )}
          {params.style && (
            <ParamBlock label={t('Style')} value={params.style} />
          )}
          {params.negativeStyle && (
            <ParamBlock
              label={t('Negative style')}
              value={params.negativeStyle}
            />
          )}
          {params.voiceId && (
            <ParamBlock label={t('Voice ID')} value={params.voiceId} mono />
          )}
          {params.description && (
            <ParamBlock
              label={t('Description')}
              value={params.description}
              multiline
            />
          )}
          {params.lyrics && (
            <ParamBlock label={t('Lyrics')} value={params.lyrics} multiline />
          )}
        </div>
      )}
    </section>
  )
}

function ParamBlock({
  label,
  value,
  multiline,
  mono,
}: {
  label: string
  value: string
  multiline?: boolean
  mono?: boolean
}) {
  return (
    <div className='space-y-1'>
      <p className='text-[11px] font-medium text-muted-foreground'>{label}</p>
      {multiline ? (
        <pre className='max-h-40 overflow-y-auto rounded-md bg-muted/60 px-2.5 py-1.5 font-sans text-xs break-words whitespace-pre-wrap'>
          {value}
        </pre>
      ) : (
        <p
          className={cn(
            'rounded-md bg-muted/60 px-2.5 py-1 break-words',
            mono && 'font-mono text-[11px]'
          )}
        >
          {value}
        </p>
      )}
    </div>
  )
}

function ClipRow({
  clip,
  playing,
  onTogglePlay,
}: {
  clip: UsageClip
  playing: boolean
  onTogglePlay: () => void
}) {
  const { t } = useTranslation()
  const media = useUsageClipMedia(playing ? clip.id : null)
  const isComplete = clip.status === 'complete'
  const isGenerating =
    clip.status === 'streaming' ||
    clip.status === 'submitted' ||
    clip.status === 'queued'
  const isFailed = !isComplete && !isGenerating

  return (
    <li className='space-y-2 px-3 py-2.5 text-sm'>
      <div className='flex items-center gap-3'>
        <Music className='size-4 shrink-0 text-muted-foreground' />
        <div className='min-w-0 flex-1'>
          <p className='truncate font-medium'>{clip.title || t('Untitled')}</p>
          <p className='truncate font-mono text-[11px] text-muted-foreground'>
            {clip.id}
          </p>
        </div>
        <span
          className={cn(
            'text-xs tabular-nums',
            isFailed
              ? 'font-medium text-red-600 dark:text-red-400'
              : 'text-muted-foreground'
          )}
        >
          {isComplete && clip.durationSec !== null
            ? `${Math.floor(clip.durationSec / 60)}:${String(clip.durationSec % 60).padStart(2, '0')}`
            : isComplete
              ? t('Succeeded')
              : isGenerating
                ? t('Generating')
                : t('Failed')}
        </span>
        {isComplete && (
          <Button
            type='button'
            variant={playing ? 'secondary' : 'ghost'}
            size='icon'
            className='size-7 shrink-0'
            aria-label={playing ? t('Close player') : t('Play song')}
            title={playing ? t('Close player') : t('Play song')}
            onClick={onTogglePlay}
          >
            {playing ? (
              <Square className='size-3.5' />
            ) : (
              <Play className='size-3.5' />
            )}
          </Button>
        )}
      </div>

      {(clip.errorStage || clip.errorMessage) && (
        <div className='rounded-md border border-red-500/25 bg-red-500/5 px-2.5 py-1.5 text-xs'>
          {clip.errorStage && (
            <p className='font-mono text-[11px] font-medium text-red-700 dark:text-red-300'>
              {clip.errorStage}
            </p>
          )}
          {clip.errorMessage && (
            <pre className='mt-0.5 max-h-32 overflow-auto font-mono text-[11px] break-all whitespace-pre-wrap text-muted-foreground'>
              {clip.errorMessage}
            </pre>
          )}
        </div>
      )}

      {playing && (
        <div className='rounded-md border bg-muted/40 p-2'>
          {media.isPending ? (
            <div className='flex items-center gap-2 text-xs text-muted-foreground'>
              <Loader2 className='size-3.5 animate-spin' />
              {t('Loading audio...')}
            </div>
          ) : media.isError ? (
            <p className='text-xs text-muted-foreground'>
              {t('Audio is not available in object storage.')}
            </p>
          ) : media.data?.audioUrl ? (
            <div className='flex items-center gap-2.5'>
              {media.data.coverUrl && (
                <img
                  src={media.data.coverUrl}
                  alt={clip.title || t('Untitled')}
                  className='size-9 shrink-0 rounded object-cover'
                />
              )}
              <audio
                controls
                autoPlay
                preload='none'
                src={media.data.audioUrl}
                className='h-8 min-w-0 flex-1'
              />
            </div>
          ) : (
            <p className='text-xs text-muted-foreground'>
              {media.data?.errorMessage ||
                t('Audio is not available in object storage.')}
            </p>
          )}
        </div>
      )}
    </li>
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
