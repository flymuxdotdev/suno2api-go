import { useState } from 'react'
import {
  AlertCircle,
  CheckCircle2,
  ExternalLink,
  Loader2,
  Play,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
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
  useAccountTestClip,
  useTestAccountGenerate,
  type AccountTestGenerateResult,
} from '../api'
import type { SunoAccount } from '../data/types'

const DEFAULT_PROMPT = 'calm lo-fi piano beat for studying'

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
  const [submission, setSubmission] =
    useState<AccountTestGenerateResult | null>(null)

  const submit = useTestAccountGenerate()
  const clipQuery = useAccountTestClip(
    account.id,
    submission?.clipId ?? null,
    open
  )

  const clip = clipQuery.data
  const currentStatus = clip?.status ?? submission?.status ?? null
  const isPolling =
    currentStatus === 'submitted' ||
    currentStatus === 'queued' ||
    currentStatus === 'streaming'

  function handleOpenChange(next: boolean) {
    if (!next) {
      onClose()
    }
  }

  function handleRun() {
    setSubmission(null)
    submit.mutate(
      {
        id: account.id,
        model: model || undefined,
        description,
        title: title || undefined,
        style: style || undefined,
        lyrics: lyrics || undefined,
        instrumental,
      },
      {
        onSuccess: (res) => {
          setSubmission(res)
        },
      }
    )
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
              <Select value={model} onValueChange={setModel}>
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
              />
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='test-style'>{t('Style (optional)')}</Label>
              <Input
                id='test-style'
                value={style}
                onChange={(e) => setStyle(e.target.value)}
                placeholder={t('e.g. lo-fi, acoustic')}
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
              />
            </div>
          )}

          {submission && (
            <div className='space-y-3 rounded-md border bg-muted/40 p-3 text-sm'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex items-center gap-2'>
                  {isPolling && (
                    <Loader2 className='size-4 animate-spin text-muted-foreground' />
                  )}
                  {currentStatus === 'complete' && (
                    <CheckCircle2 className='size-4 text-emerald-600' />
                  )}
                  {currentStatus === 'error' && (
                    <AlertCircle className='size-4 text-destructive' />
                  )}
                  <Badge variant='outline'>{currentStatus}</Badge>
                  {clip?.model && (
                    <Badge variant='secondary'>{clip.model}</Badge>
                  )}
                </div>
                <span className='font-mono text-xs text-muted-foreground'>
                  {submission.latencyMs} ms
                </span>
              </div>

              <div className='space-y-1 text-xs text-muted-foreground'>
                <div className='truncate font-mono'>
                  {t('Clip ID')}: {submission.clipId}
                </div>
                {clip?.title && (
                  <div>
                    {t('Title')}: {clip.title}
                  </div>
                )}
                {clip?.error && (
                  <div className='text-destructive'>{clip.error}</div>
                )}
              </div>

              {clip?.coverImageUrl && (
                <img
                  src={clip.coverImageUrl}
                  alt={clip.title || submission.clipId}
                  className='h-24 w-24 rounded-md object-cover'
                />
              )}

              {clip?.songUrl && (
                <a
                  href={clip.songUrl}
                  target='_blank'
                  rel='noreferrer'
                  className='inline-flex items-center gap-1.5 text-xs font-medium text-primary underline-offset-4 hover:underline'
                >
                  <ExternalLink className='size-3.5' />
                  {t('Open on Suno')}
                </a>
              )}
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant='outline' onClick={onClose}>
            {t('Close')}
          </Button>
          <Button
            disabled={
              submit.isPending ||
              (!description.trim() && !style.trim() && !lyrics.trim())
            }
            onClick={handleRun}
          >
            {submit.isPending ? (
              <Loader2 className='mr-1.5 size-4 animate-spin' />
            ) : (
              <Play className='mr-1.5 size-4' />
            )}
            {t('Run test')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
