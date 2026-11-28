import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { getMeQueryKey } from '@/client/@tanstack/react-query.gen'
import {
  AlertCircle,
  CheckCircle2,
  ChevronDown,
  ExternalLink,
  Loader2,
  Play,
  SlidersHorizontal,
  Square,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, getApiError, isUnauthorized } from '@/lib/api-error'
import { isHttpUrl } from '@/lib/url'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { streamAccountTestGenerate, type AccountTestStreamEvent } from '../api'
import type { SunoAccount } from '../data/types'
import type { EffectiveAccountModel } from '../lib/models'

const DEFAULT_PROMPT = 'calm lo-fi piano beat for studying'

type TestMode = 'simple' | 'custom'
type VocalGender = '' | 'm' | 'f'

function formatElapsed(ms: number) {
  if (ms < 1000) return `${ms} ms`
  return `${(ms / 1000).toFixed(1)} s`
}

export function AccountTestDialog({
  account,
  model,
  open,
  onClose,
}: {
  account: SunoAccount
  model: EffectiveAccountModel | null
  open: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const qc = useQueryClient()

  const [mode, setMode] = useState<TestMode>('simple')
  const [description, setDescription] = useState(DEFAULT_PROMPT)
  const [title, setTitle] = useState('')
  const [style, setStyle] = useState('')
  const [negativeStyle, setNegativeStyle] = useState('')
  const [lyrics, setLyrics] = useState('')
  const [instrumental, setInstrumental] = useState(true)
  const [showAdvanced, setShowAdvanced] = useState(false)
  const [vocalGender, setVocalGender] = useState<VocalGender>('')
  const [weirdness, setWeirdness] = useState<number | null>(null)
  const [styleWeight, setStyleWeight] = useState<number | null>(null)

  const [running, setRunning] = useState(false)
  const [events, setEvents] = useState<AccountTestStreamEvent[]>([])
  const abortRef = useRef<AbortController | null>(null)

  const latest = events.length > 0 ? events[events.length - 1] : null
  const latestClips =
    [...events].reverse().find((e) => e.clips.length > 0)?.clips ?? []

  const canRun =
    mode === 'simple'
      ? description.trim() !== ''
      : style.trim() !== '' || (!instrumental && lyrics.trim() !== '')

  const hasAdvancedValues =
    (!instrumental && vocalGender !== '') ||
    weirdness !== null ||
    styleWeight !== null

  function stopStream() {
    abortRef.current?.abort()
    abortRef.current = null
    setRunning(false)
  }

  // Closing the dialog, or another model, ends the stream in flight.
  useEffect(() => {
    return () => {
      abortRef.current?.abort()
      abortRef.current = null
    }
  }, [open, model?.name, model?.mv])

  function handleOpenChange(next: boolean) {
    if (!next) {
      stopStream()
      setEvents([])
      onClose()
    }
  }

  async function handleRun() {
    if (!canRun) return
    stopStream()
    setEvents([])
    setRunning(true)
    const ac = new AbortController()
    abortRef.current = ac

    const payload =
      mode === 'simple'
        ? {
            id: account.id,
            model: model?.name || undefined,
            description: description.trim(),
            instrumental,
          }
        : {
            id: account.id,
            model: model?.name || undefined,
            title: title.trim() || undefined,
            style: style.trim() || undefined,
            negativeStyle: negativeStyle.trim() || undefined,
            lyrics: instrumental ? undefined : lyrics.trim() || undefined,
            instrumental,
            vocalGender:
              !instrumental && vocalGender !== '' ? vocalGender : undefined,
            weirdness: weirdness ?? undefined,
            styleWeight: styleWeight ?? undefined,
          }

    try {
      await streamAccountTestGenerate(
        payload,
        (ev) => {
          setEvents((prev) => [...prev, ev])
        },
        ac.signal
      )
    } catch (err) {
      if (isUnauthorized(err)) {
        // Refetching `me` fails the same way, and the query cache then
        // sends the user to sign-in (src/main.tsx).
        void qc.invalidateQueries({ queryKey: getMeQueryKey() })
      } else if (!ac.signal.aborted) {
        const msg = getApiError(err)
          ? apiErrorMessage(err)
          : err instanceof Error
            ? err.message
            : String(err)
        toast.error(msg)
        setEvents((prev) => [
          ...prev,
          {
            stage: 'error',
            message: msg,
            elapsedMs: prev[prev.length - 1]?.elapsedMs ?? 0,
            requestId: '',
            clips: [],
            error: msg,
          },
        ])
      }
    } finally {
      if (abortRef.current === ac) {
        abortRef.current = null
      }
      setRunning(false)
      void qc.invalidateQueries({ queryKey: ['usage-logs'] })
    }
  }

  function stageLabel(stage: string) {
    switch (stage) {
      case 'auth':
        return t('Session & proxy')
      case 'captcha':
        return t('CAPTCHA')
      case 'submitting':
        return t('Submitting')
      case 'polling':
        return t('Generating')
      case 'complete':
        return t('Complete')
      case 'error':
        return t('Failed')
      default:
        return stage
    }
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle className='flex flex-wrap items-center gap-2'>
            <span>{t('Live test — {{name}}', { name: account.name })}</span>
            {model && (
              <Badge variant='secondary' className='font-mono text-xs'>
                {model.label || model.name}
                {model.mappedTo ? ` → ${model.mappedTo}` : ''}
              </Badge>
            )}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Send a real generation request directly through this account to verify its token, proxy, and model access. This spends Suno credits.'
            )}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          {/* Mode segmented switch */}
          <div className='grid grid-cols-2 rounded-lg bg-muted p-1'>
            <button
              type='button'
              disabled={running}
              onClick={() => setMode('simple')}
              className={cn(
                'rounded-md px-3 py-1.5 text-xs font-medium transition-colors',
                mode === 'simple'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              {t('Simple mode')}
            </button>
            <button
              type='button'
              disabled={running}
              onClick={() => setMode('custom')}
              className={cn(
                'rounded-md px-3 py-1.5 text-xs font-medium transition-colors',
                mode === 'custom'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              {t('Custom mode')}
            </button>
          </div>

          {mode === 'simple' ? (
            <div className='space-y-1.5'>
              <Label htmlFor='test-description'>{t('Description')}</Label>
              <Textarea
                id='test-description'
                rows={3}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder={t('Describe the music to generate…')}
                disabled={running}
                className='field-sizing-fixed max-h-36 overflow-y-auto'
              />
            </div>
          ) : (
            <div className='space-y-3'>
              <div className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
                <div className='space-y-1.5'>
                  <Label htmlFor='test-title'>{t('Title (optional)')}</Label>
                  <Input
                    id='test-title'
                    value={title}
                    onChange={(e) => setTitle(e.target.value)}
                    placeholder={t('Test track')}
                    disabled={running}
                  />
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='test-style'>{t('Style')}</Label>
                  <Input
                    id='test-style'
                    value={style}
                    onChange={(e) => setStyle(e.target.value)}
                    placeholder={t('e.g. lo-fi, acoustic')}
                    disabled={running}
                  />
                </div>
              </div>

              <div className='space-y-1.5'>
                <Label htmlFor='test-negative-style'>
                  {t('Negative style (optional)')}
                </Label>
                <Input
                  id='test-negative-style'
                  value={negativeStyle}
                  onChange={(e) => setNegativeStyle(e.target.value)}
                  placeholder={t('e.g. heavy metal, distorted')}
                  disabled={running}
                />
              </div>

              {!instrumental && (
                <div className='space-y-1.5'>
                  <Label htmlFor='test-lyrics'>{t('Lyrics')}</Label>
                  <Textarea
                    id='test-lyrics'
                    rows={5}
                    value={lyrics}
                    onChange={(e) => setLyrics(e.target.value)}
                    placeholder={t('Custom lyrics…')}
                    disabled={running}
                    className='field-sizing-fixed max-h-44 overflow-y-auto'
                  />
                </div>
              )}
            </div>
          )}

          <div className='flex items-center justify-between rounded-md border px-3 py-2'>
            <Label htmlFor='test-instrumental' className='cursor-pointer'>
              {t('Instrumental only')}
            </Label>
            <Switch
              id='test-instrumental'
              checked={instrumental}
              onCheckedChange={setInstrumental}
              disabled={running}
            />
          </div>

          {mode === 'custom' && (
            <div className='rounded-md border'>
              <button
                type='button'
                onClick={() => setShowAdvanced((v) => !v)}
                className='flex w-full items-center justify-between px-3 py-2 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground'
              >
                <span className='inline-flex items-center gap-1.5'>
                  <SlidersHorizontal className='size-3.5' />
                  {t('Advanced options')}
                  {hasAdvancedValues && (
                    <Badge
                      variant='secondary'
                      className='h-4 px-1.5 text-[10px]'
                    >
                      {t('Customized')}
                    </Badge>
                  )}
                </span>
                <ChevronDown
                  className={cn(
                    'size-4 transition-transform',
                    showAdvanced && 'rotate-180'
                  )}
                />
              </button>

              {showAdvanced && (
                <div className='space-y-3 border-t px-3 py-3 text-xs'>
                  {!instrumental && (
                    <div className='space-y-1.5'>
                      <Label className='text-xs'>{t('Vocal gender')}</Label>
                      <div className='grid grid-cols-3 gap-1.5'>
                        {(
                          [
                            ['', t('Auto')],
                            ['m', t('Male')],
                            ['f', t('Female')],
                          ] as const
                        ).map(([val, label]) => (
                          <Button
                            key={val || 'auto'}
                            type='button'
                            size='sm'
                            variant={
                              vocalGender === val ? 'default' : 'outline'
                            }
                            className='h-7 text-xs'
                            disabled={running}
                            onClick={() => setVocalGender(val)}
                          >
                            {label}
                          </Button>
                        ))}
                      </div>
                    </div>
                  )}

                  <SliderField
                    id='test-weirdness'
                    label={t('Weirdness')}
                    value={weirdness}
                    disabled={running}
                    onChange={setWeirdness}
                    autoLabel={t('Auto')}
                    resetLabel={t('Reset')}
                  />

                  <SliderField
                    id='test-style-weight'
                    label={t('Style influence')}
                    value={styleWeight}
                    disabled={running}
                    onChange={setStyleWeight}
                    autoLabel={t('Auto')}
                    resetLabel={t('Reset')}
                  />
                </div>
              )}
            </div>
          )}

          {latest && (
            <div className='space-y-3 rounded-md border bg-muted/40 p-3 text-sm'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex items-center gap-2'>
                  {running && (
                    <Loader2 className='size-4 animate-spin text-muted-foreground' />
                  )}
                  {!running && latest.stage === 'complete' && (
                    <CheckCircle2 className='size-4 text-emerald-600 dark:text-emerald-400' />
                  )}
                  {!running && latest.stage === 'error' && (
                    <AlertCircle className='size-4 text-destructive' />
                  )}
                  <Badge variant='outline'>{stageLabel(latest.stage)}</Badge>
                </div>
                <span className='font-mono text-xs text-muted-foreground'>
                  {formatElapsed(latest.elapsedMs)}
                </span>
              </div>

              <div className='space-y-1 border-t pt-2 text-xs'>
                {events.slice(-6).map((ev, idx) => (
                  <div
                    key={`${ev.stage}-${ev.elapsedMs}-${idx}`}
                    className='flex items-baseline justify-between gap-2 text-muted-foreground'
                  >
                    <span
                      className={
                        ev.stage === 'error'
                          ? 'text-destructive'
                          : ev.stage === 'complete'
                            ? 'font-medium text-emerald-600 dark:text-emerald-400'
                            : ''
                      }
                    >
                      [{stageLabel(ev.stage)}] {ev.error || ev.message}
                    </span>
                    <span className='shrink-0 font-mono text-[11px]'>
                      {formatElapsed(ev.elapsedMs)}
                    </span>
                  </div>
                ))}
              </div>

              {latestClips.length > 0 && (
                <div className='space-y-2 border-t pt-2'>
                  {latestClips.map((c, idx) => (
                    <div
                      key={c.id || idx}
                      className='space-y-2 rounded-md border bg-background p-2.5 text-xs'
                    >
                      <div className='flex items-start gap-2.5'>
                        {c.coverImageUrl && (
                          <img
                            src={c.coverImageUrl}
                            alt={c.title || c.id}
                            className='size-14 shrink-0 rounded object-cover'
                          />
                        )}
                        <div className='min-w-0 flex-1 space-y-1'>
                          <div className='flex flex-wrap items-center gap-1.5'>
                            <Badge variant='outline' className='text-[11px]'>
                              {c.status || 'submitted'}
                            </Badge>
                            {c.model && (
                              <Badge
                                variant='secondary'
                                className='text-[11px]'
                              >
                                {c.model}
                              </Badge>
                            )}
                            {c.duration != null && (
                              <span className='font-mono text-[11px] text-muted-foreground'>
                                {Math.round(c.duration)}s
                              </span>
                            )}
                          </div>
                          {c.title && (
                            <div className='truncate font-medium'>
                              {c.title}
                            </div>
                          )}
                          <div className='truncate font-mono text-[11px] text-muted-foreground'>
                            {c.id}
                          </div>
                          {c.error && (
                            <div className='text-destructive'>{c.error}</div>
                          )}
                        </div>
                      </div>
                      {c.audioUrl && (
                        <audio
                          controls
                          src={c.audioUrl}
                          className='h-8 w-full'
                        />
                      )}
                      {c.songUrl && isHttpUrl(c.songUrl) && (
                        <a
                          href={c.songUrl}
                          target='_blank'
                          rel='noreferrer'
                          className='inline-flex items-center gap-1.5 text-xs font-medium text-primary underline-offset-4 hover:underline'
                        >
                          <ExternalLink className='size-3.5' />
                          {t('Open on Suno')}
                        </a>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant='outline' onClick={() => handleOpenChange(false)}>
            {t('Close')}
          </Button>
          {running ? (
            <Button variant='destructive' onClick={stopStream}>
              <Square className='mr-1.5 size-3.5' />
              {t('Stop test')}
            </Button>
          ) : (
            <Button disabled={!canRun} onClick={() => void handleRun()}>
              <Play className='mr-1.5 size-4' />
              {t('Run test')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function SliderField({
  id,
  label,
  value,
  disabled,
  onChange,
  autoLabel,
  resetLabel,
}: {
  id: string
  label: string
  value: number | null
  disabled: boolean
  onChange: (next: number | null) => void
  autoLabel: string
  resetLabel: string
}) {
  return (
    <div className='space-y-1'>
      <div className='flex items-center justify-between gap-2'>
        <Label htmlFor={id} className='text-xs'>
          {label}
        </Label>
        <div className='flex items-center gap-2 font-mono text-[11px] text-muted-foreground'>
          <span>
            {value === null ? autoLabel : `${Math.round(value * 100)}%`}
          </span>
          {value !== null && (
            <button
              type='button'
              disabled={disabled}
              onClick={() => onChange(null)}
              className='font-sans text-[11px] text-primary hover:underline disabled:opacity-50'
            >
              {resetLabel}
            </button>
          )}
        </div>
      </div>
      <input
        id={id}
        type='range'
        min={0}
        max={1}
        step={0.05}
        value={value ?? 0.5}
        disabled={disabled}
        onChange={(e) => onChange(Number(e.target.value))}
        className='h-1.5 w-full cursor-pointer accent-primary disabled:cursor-not-allowed disabled:opacity-50'
      />
    </div>
  )
}
