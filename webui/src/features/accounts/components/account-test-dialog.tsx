import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import {
  AlertCircle,
  CheckCircle2,
  ExternalLink,
  Loader2,
  Play,
  Square,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  streamAccountTestGenerate,
  type AccountTestStreamEvent,
} from '../api'
import type { SunoAccount } from '../data/types'

const DEFAULT_PROMPT = 'calm lo-fi piano beat for studying'

function formatElapsed(ms: number) {
  if (ms < 1000) return `${ms} ms`
  return `${(ms / 1000).toFixed(1)} s`
}

export function AccountTestDialog({
  account,
  open,
  onClose,
}: {
  account: SunoAccount
  open: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const defaultModel =
    account.models.find((m) => m.isDefault)?.name ??
    account.models[0]?.name ??
    ''

  const [model, setModel] = useState(defaultModel)
  const [description, setDescription] = useState(DEFAULT_PROMPT)
  const [title, setTitle] = useState('')
  const [style, setStyle] = useState('')
  const [lyrics, setLyrics] = useState('')
  const [instrumental, setInstrumental] = useState(true)

  const [running, setRunning] = useState(false)
  const [events, setEvents] = useState<AccountTestStreamEvent[]>([])
  const abortRef = useRef<AbortController | null>(null)

  const latest = events.length > 0 ? events[events.length - 1] : null
  const clipId = latest?.clipId || events.find((e) => e.clipId)?.clipId || ''
  const coverImageUrl =
    latest?.coverImageUrl ||
    events.find((e) => e.coverImageUrl)?.coverImageUrl ||
    ''
  const songUrl =
    latest?.songUrl || events.find((e) => e.songUrl)?.songUrl || ''
  const clipTitle = latest?.title || events.find((e) => e.title)?.title || ''
  const clipModel = latest?.model || events.find((e) => e.model)?.model || ''

  function stopStream() {
    abortRef.current?.abort()
    abortRef.current = null
    setRunning(false)
  }

  useEffect(() => {
    if (!open) {
      stopStream()
    }
    return () => {
      abortRef.current?.abort()
      abortRef.current = null
    }
  }, [open])

  function handleOpenChange(next: boolean) {
    if (!next) {
      stopStream()
      onClose()
    }
  }

  async function handleRun() {
    stopStream()
    setEvents([])
    setRunning(true)
    const ac = new AbortController()
    abortRef.current = ac

    try {
      await streamAccountTestGenerate(
        {
          id: account.id,
          model: model || undefined,
          description,
          title: title || undefined,
          style: style || undefined,
          lyrics: lyrics || undefined,
          instrumental,
        },
        (ev) => {
          setEvents((prev) => [...prev, ev])
        },
        ac.signal
      )
    } catch (err) {
      if (!ac.signal.aborted) {
        const msg = err instanceof Error ? err.message : String(err)
        toast.error(msg)
        setEvents((prev) => [
          ...prev,
          {
            stage: 'error',
            message: msg,
            elapsedMs: prev[prev.length - 1]?.elapsedMs ?? 0,
            requestId: '',
            clipId: '',
            status: 'error',
            title: '',
            model: '',
            style: '',
            lyrics: '',
            songUrl: '',
            coverImageUrl: '',
            duration: null,
            error: msg,
          },
        ])
      }
    } finally {
      if (abortRef.current === ac) {
        abortRef.current = null
      }
      setRunning(false)
      void qc.invalidateQueries({ queryKey: ['suno-usage-logs'] })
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
          <DialogTitle>
            {t('Live test — {{name}}', { name: account.name })}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Send a real generation request directly through this account to verify its token, proxy, and model access. This spends Suno credits.'
            )}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          {account.models.length > 0 && (
            <div className='space-y-1.5'>
              <Label htmlFor='test-model'>{t('Model')}</Label>
              <Select value={model} onValueChange={setModel} disabled={running}>
                <SelectTrigger id='test-model'>
                  <SelectValue placeholder={t('Default model')} />
                </SelectTrigger>
                <SelectContent>
                  {account.models.map((m) => (
                    <SelectItem key={m.name} value={m.name}>
                      {m.label || m.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          <div className='space-y-1.5'>
            <Label htmlFor='test-description'>{t('Description')}</Label>
            <Textarea
              id='test-description'
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t('Describe the music to generate…')}
              disabled={running}
            />
          </div>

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
              <Label htmlFor='test-style'>{t('Style (optional)')}</Label>
              <Input
                id='test-style'
                value={style}
                onChange={(e) => setStyle(e.target.value)}
                placeholder={t('e.g. lo-fi, acoustic')}
                disabled={running}
              />
            </div>
          </div>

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

          {!instrumental && (
            <div className='space-y-1.5'>
              <Label htmlFor='test-lyrics'>{t('Lyrics (optional)')}</Label>
              <Textarea
                id='test-lyrics'
                rows={3}
                value={lyrics}
                onChange={(e) => setLyrics(e.target.value)}
                placeholder={t('Custom lyrics…')}
                disabled={running}
              />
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
                    <CheckCircle2 className='size-4 text-emerald-600' />
                  )}
                  {!running && latest.stage === 'error' && (
                    <AlertCircle className='size-4 text-destructive' />
                  )}
                  <Badge variant='outline'>{stageLabel(latest.stage)}</Badge>
                  {clipModel && (
                    <Badge variant='secondary'>{clipModel}</Badge>
                  )}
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

              {(clipId || clipTitle) && (
                <div className='space-y-1 border-t pt-2 text-xs text-muted-foreground'>
                  {clipId && (
                    <div className='truncate font-mono'>
                      {t('Clip ID')}: {clipId}
                    </div>
                  )}
                  {clipTitle && (
                    <div>
                      {t('Title')}: {clipTitle}
                    </div>
                  )}
                </div>
              )}

              {coverImageUrl && (
                <img
                  src={coverImageUrl}
                  alt={clipTitle || clipId}
                  className='h-24 w-24 rounded-md object-cover'
                />
              )}

              {songUrl && (
                <div className='space-y-2'>
                  <audio controls src={songUrl} className='h-8 w-full' />
                  <a
                    href={songUrl}
                    target='_blank'
                    rel='noreferrer'
                    className='inline-flex items-center gap-1.5 text-xs font-medium text-primary underline-offset-4 hover:underline'
                  >
                    <ExternalLink className='size-3.5' />
                    {t('Open on Suno')}
                  </a>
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
            <Button
              disabled={
                !description.trim() && !style.trim() && !lyrics.trim()
              }
              onClick={() => void handleRun()}
            >
              <Play className='mr-1.5 size-4' />
              {t('Run test')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
