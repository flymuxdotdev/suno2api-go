import { useEffect, useRef, useState } from 'react'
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
import { apiErrorMessage } from '@/lib/api-error'
import { isHttpUrl } from '@/lib/url'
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
import { streamAceAccountTestGenerate } from '../api'
import {
  ACE_DEFAULT_MODELS,
  type AceAccount,
  type AceTestStreamEvent,
} from '../types'

function formatElapsed(ms: number) {
  if (ms < 1000) return `${ms} ms`
  return `${(ms / 1000).toFixed(1)} s`
}

export function AceTestDialog({
  account,
  onClose,
}: {
  account: AceAccount | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  const modelOptions =
    account && account.models.length > 0 ? account.models : ACE_DEFAULT_MODELS

  const [mode, setMode] = useState<'simple' | 'custom'>('custom')
  const [model, setModel] = useState('ace-step-1.5-xl')
  const [description, setDescription] = useState(
    'calm lo-fi piano beat for studying'
  )
  const [style, setStyle] = useState('minimal ambient piano, warm, 90 bpm')
  const [title, setTitle] = useState('ACE Test Track')
  const [lyrics, setLyrics] = useState('')
  const [instrumental, setInstrumental] = useState(true)
  const [duration, setDuration] = useState('20')

  const [running, setRunning] = useState(false)
  const [events, setEvents] = useState<AceTestStreamEvent[]>([])
  const abortRef = useRef<AbortController | null>(null)

  const latest = events.length > 0 ? events[events.length - 1] : null
  const latestClips =
    [...events].reverse().find((e) => e.clips.length > 0)?.clips ?? []

  const stopStream = () => {
    abortRef.current?.abort()
    abortRef.current = null
    setRunning(false)
  }

  useEffect(() => {
    return () => {
      abortRef.current?.abort()
    }
  }, [account?.id])

  const handleOpenChange = (open: boolean) => {
    if (!open) {
      stopStream()
      setEvents([])
      onClose()
    }
  }

  const handleRun = async () => {
    if (!account) return
    stopStream()
    setEvents([])
    setRunning(true)
    const ac = new AbortController()
    abortRef.current = ac
    const dur = Number.parseInt(duration, 10)
    try {
      await streamAceAccountTestGenerate(
        account.id,
        {
          model,
          ...(mode === 'simple'
            ? { description: description.trim() }
            : {
                title: title.trim(),
                style: style.trim(),
                lyrics: instrumental ? '' : lyrics.trim(),
                instrumental,
              }),
          ...(Number.isFinite(dur) && dur > 0 ? { duration: dur } : {}),
        },
        (ev) => setEvents((prev) => [...prev, ev]),
        ac.signal
      )
    } catch (err) {
      if (!ac.signal.aborted) {
        toast.error(apiErrorMessage(err))
      }
    } finally {
      if (abortRef.current === ac) {
        abortRef.current = null
        setRunning(false)
      }
    }
  }

  return (
    <Dialog open={Boolean(account)} onOpenChange={handleOpenChange}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-xl'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>{t('Test ACE generation')}</DialogTitle>
          <DialogDescription>
            {account
              ? t('Run a live generation against {{name}}.', {
                  name: account.name,
                })
              : ''}
          </DialogDescription>
        </DialogHeader>

        <div className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 pb-4'>
          <div className='grid gap-3 sm:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>{t('Model')}</Label>
              <Select value={model} onValueChange={setModel} disabled={running}>
                <SelectTrigger className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {modelOptions.map((m) => (
                    <SelectItem key={m.id} value={m.id}>
                      {m.name}
                      {m.free ? ` (${t('Free')})` : ''}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className='space-y-1.5'>
              <Label>{t('Mode')}</Label>
              <div className='flex gap-2'>
                <Button
                  type='button'
                  size='sm'
                  variant={mode === 'simple' ? 'default' : 'outline'}
                  className='flex-1'
                  disabled={running}
                  onClick={() => setMode('simple')}
                >
                  {t('Simple')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant={mode === 'custom' ? 'default' : 'outline'}
                  className='flex-1'
                  disabled={running}
                  onClick={() => setMode('custom')}
                >
                  {t('Custom')}
                </Button>
              </div>
            </div>
          </div>

          {mode === 'simple' ? (
            <div className='space-y-1.5'>
              <Label htmlFor='ace-test-desc'>{t('Description')}</Label>
              <Textarea
                id='ace-test-desc'
                rows={2}
                disabled={running}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
          ) : (
            <>
              <div className='grid gap-3 sm:grid-cols-2'>
                <div className='space-y-1.5'>
                  <Label htmlFor='ace-test-title'>{t('Title')}</Label>
                  <Input
                    id='ace-test-title'
                    disabled={running}
                    value={title}
                    onChange={(e) => setTitle(e.target.value)}
                  />
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='ace-test-dur'>
                    {t('Duration (seconds)')}
                  </Label>
                  <Input
                    id='ace-test-dur'
                    type='number'
                    min={10}
                    max={480}
                    disabled={running}
                    value={duration}
                    onChange={(e) => setDuration(e.target.value)}
                  />
                </div>
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='ace-test-style'>{t('Style')}</Label>
                <Input
                  id='ace-test-style'
                  disabled={running}
                  value={style}
                  onChange={(e) => setStyle(e.target.value)}
                />
              </div>
              <div className='flex items-center justify-between'>
                <Label htmlFor='ace-test-inst'>{t('Instrumental')}</Label>
                <Switch
                  id='ace-test-inst'
                  checked={instrumental}
                  disabled={running}
                  onCheckedChange={setInstrumental}
                />
              </div>
              {!instrumental && (
                <div className='space-y-1.5'>
                  <Label htmlFor='ace-test-lyrics'>{t('Lyrics')}</Label>
                  <Textarea
                    id='ace-test-lyrics'
                    rows={3}
                    disabled={running}
                    value={lyrics}
                    onChange={(e) => setLyrics(e.target.value)}
                  />
                </div>
              )}
            </>
          )}

          {events.length > 0 && (
            <div className='space-y-2 rounded-lg border bg-muted/30 p-3'>
              <div className='flex items-center justify-between text-xs'>
                <span className='flex items-center gap-1.5 font-medium'>
                  {running ? (
                    <Loader2 className='size-3.5 animate-spin text-primary' />
                  ) : latest?.stage === 'complete' ? (
                    <CheckCircle2 className='size-3.5 text-emerald-500' />
                  ) : (
                    <AlertCircle className='size-3.5 text-destructive' />
                  )}
                  {latest?.message || latest?.stage}
                </span>
                {latest && (
                  <span className='text-muted-foreground tabular-nums'>
                    {formatElapsed(latest.elapsedMs)}
                  </span>
                )}
              </div>
              {latest?.error && (
                <p className='text-xs text-destructive'>{latest.error}</p>
              )}
              {latestClips.length > 0 && (
                <div className='space-y-2 pt-1'>
                  {latestClips.map((c) => (
                    <div
                      key={c.id}
                      className='space-y-1.5 rounded-md border bg-background p-2.5 text-xs'
                    >
                      <div className='flex items-center justify-between gap-2'>
                        <span className='truncate font-medium'>
                          {c.title || c.id}
                        </span>
                        <div className='flex items-center gap-1.5'>
                          <Badge variant='secondary'>{c.status}</Badge>
                          {c.songUrl && isHttpUrl(c.songUrl) && (
                            <a
                              href={c.songUrl}
                              target='_blank'
                              rel='noreferrer'
                              className='text-muted-foreground hover:text-foreground'
                            >
                              <ExternalLink className='size-3.5' />
                            </a>
                          )}
                        </div>
                      </div>
                      {c.audioUrl && isHttpUrl(c.audioUrl) && (
                        <audio
                          controls
                          src={c.audioUrl}
                          className='h-8 w-full'
                        />
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>

        <DialogFooter className='border-t px-6 py-4'>
          <Button
            type='button'
            variant='outline'
            onClick={() => handleOpenChange(false)}
          >
            {t('Close')}
          </Button>
          {running ? (
            <Button type='button' variant='destructive' onClick={stopStream}>
              <Square className='size-3.5' />
              {t('Stop')}
            </Button>
          ) : (
            <Button type='button' onClick={handleRun}>
              <Play className='size-3.5' />
              {t('Run test')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
