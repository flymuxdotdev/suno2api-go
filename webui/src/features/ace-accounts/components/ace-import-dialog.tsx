import { useState } from 'react'
import { Loader2, RefreshCw } from 'lucide-react'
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
import { Textarea } from '@/components/ui/textarea'
import { useGroupOptions } from '@/features/groups/api'
import {
  useAceProxies,
  useImportAceAccount,
  useProbeAceAccountModels,
  useReimportAceAccountToken,
} from '../api'
import {
  ACE_DEFAULT_MODELS,
  type AceAccount,
  type AceAccountModel,
} from '../types'
import {
  type AceModelMappingRow,
  parseAceBatchInput,
  rowsToMapping,
} from '../utils'
import { AceModelMappingEditor } from './ace-model-mapping-editor'

const NO_GROUP = '__none__'
const DIRECT = '__direct__'

export function AceImportDialog({
  open,
  onClose,
}: {
  open: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>{t('Add ACE account')}</DialogTitle>
          <DialogDescription>
            {t(
              'Import an ACE Music web session using the HttpOnly ace_rt cookie. Sessions auto-rotate every 30 days.'
            )}
          </DialogDescription>
        </DialogHeader>
        {open && <ImportForm onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function ImportForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const groups = useGroupOptions()
  const proxies = useAceProxies()
  const importAccount = useImportAceAccount()
  const probe = useProbeAceAccountModels()

  const [refreshToken, setRefreshToken] = useState('')
  const [accessToken, setAccessToken] = useState('')
  const [groupId, setGroupId] = useState(NO_GROUP)
  const [proxyId, setProxyId] = useState(DIRECT)
  const [weight, setWeight] = useState('1')
  const [note, setNote] = useState('')
  const [models, setModels] = useState<AceAccountModel[]>([])
  const [mappingRows, setMappingRows] = useState<AceModelMappingRow[]>([])
  const [availableModels, setAvailableModels] =
    useState<AceAccountModel[]>(ACE_DEFAULT_MODELS)

  const trimmedRT = refreshToken.trim()
  const weightNum = Math.max(1, Number.parseInt(weight, 10) || 1)
  const { mapping: modelMapping, error: mappingError } =
    rowsToMapping(mappingRows)

  const handleRefreshTokenChange = (value: string) => {
    const trimmed = value.trim()
    if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
      const parsed = parseAceBatchInput(trimmed)
      if (parsed.accounts.length === 1) {
        setRefreshToken(parsed.accounts[0].refreshToken)
        if (parsed.accounts[0].accessToken) {
          setAccessToken(parsed.accounts[0].accessToken)
        }
        return
      }
    }
    setRefreshToken(value)
  }

  const toggleModel = (model: AceAccountModel) => {
    setModels((prev) =>
      prev.some((m) => m.id === model.id)
        ? prev.filter((m) => m.id !== model.id)
        : [...prev, model]
    )
  }

  const handleProbe = () => {
    if (!trimmedRT) return
    probe.mutate(
      {
        refreshToken: trimmedRT,
        accessToken: accessToken.trim() || undefined,
        proxyId: proxyId === DIRECT ? undefined : proxyId,
      },
      {
        onSuccess: (res) => {
          if (res.models.length > 0) {
            setAvailableModels(res.models)
            setModels(res.models)
          }
          toast.success(
            t('Fetched {{count}} models ({{tier}})', {
              count: res.models.length,
              tier: res.tier,
            })
          )
        },
      }
    )
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!trimmedRT || mappingError) return
        importAccount.mutate(
          {
            refreshToken: trimmedRT,
            accessToken: accessToken.trim() || undefined,
            groupId: groupId === NO_GROUP ? undefined : groupId,
            proxyId: proxyId === DIRECT ? undefined : proxyId,
            weight: weightNum,
            note: note.trim(),
            models,
            modelMapping,
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 pb-4'>
        <div className='space-y-1.5'>
          <Label htmlFor='ace-import-rt'>{t('Refresh Token (ace_rt)')}</Label>
          <Textarea
            id='ace-import-rt'
            rows={2}
            className='font-mono text-xs'
            placeholder={t(
              'Paste ace_rt cookie or exported JSON from ACE Cookie Exporter'
            )}
            value={refreshToken}
            onChange={(e) => handleRefreshTokenChange(e.target.value)}
            required
          />
          <p className='text-xs text-muted-foreground'>
            {t(
              'Found in DevTools -> Application -> Cookies -> https://acemusic.ai -> ace_rt.'
            )}
          </p>
        </div>

        <div className='space-y-1.5'>
          <Label htmlFor='ace-import-at'>
            {t('Access Token (ace_at, optional)')}
          </Label>
          <Input
            id='ace-import-at'
            className='font-mono text-xs'
            placeholder={t('Optional. Automatically refreshed from ace_rt.')}
            value={accessToken}
            onChange={(e) => setAccessToken(e.target.value)}
          />
        </div>

        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-1.5'>
            <Label>{t('Account group')}</Label>
            <Select value={groupId} onValueChange={setGroupId}>
              <SelectTrigger className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={NO_GROUP}>{t('Ungrouped')}</SelectItem>
                {groups.map((g) => (
                  <SelectItem key={g.id} value={g.id}>
                    {g.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className='space-y-1.5'>
            <Label htmlFor='ace-import-weight'>
              {t('Weight (load factor)')}
            </Label>
            <Input
              id='ace-import-weight'
              type='number'
              min={1}
              value={weight}
              onChange={(e) => setWeight(e.target.value)}
            />
          </div>
        </div>

        <div className='space-y-1.5'>
          <Label>{t('Proxy')}</Label>
          <Select value={proxyId} onValueChange={setProxyId}>
            <SelectTrigger className='w-full font-mono text-xs'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={DIRECT}>{t('Direct')}</SelectItem>
              {proxies.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  {p.name} ({p.display})
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className='space-y-1.5'>
          <Label htmlFor='ace-import-note'>{t('Note')}</Label>
          <Input
            id='ace-import-note'
            placeholder={t('Optional label or reminder')}
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </div>

        <div className='space-y-2'>
          <div className='flex items-center justify-between'>
            <Label>{t('Allowed models')}</Label>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={!trimmedRT || probe.isPending}
              onClick={handleProbe}
            >
              {probe.isPending ? (
                <Loader2 className='size-3.5 animate-spin' />
              ) : (
                <RefreshCw className='size-3.5' />
              )}
              {t('Probe models')}
            </Button>
          </div>
          <div className='flex flex-wrap gap-1.5'>
            {availableModels.map((m) => {
              const active = models.some((x) => x.id === m.id)
              return (
                <button key={m.id} type='button' onClick={() => toggleModel(m)}>
                  <Badge variant={active ? 'default' : 'outline'}>
                    {m.name}
                    {m.free ? ` (${t('Free')})` : ''}
                  </Badge>
                </button>
              )
            })}
          </div>
          <p className='text-xs text-muted-foreground'>
            {t('Leave empty to allow all models supported by the account.')}
          </p>
        </div>

        <AceModelMappingEditor
          rows={mappingRows}
          onChange={setMappingRows}
          idPrefix='ace-import'
        />
        {mappingError && (
          <p className='text-xs text-destructive'>{mappingError}</p>
        )}
      </div>

      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={
            !trimmedRT || Boolean(mappingError) || importAccount.isPending
          }
        >
          {importAccount.isPending && (
            <Loader2 className='size-4 animate-spin' />
          )}
          {t('Add account')}
        </Button>
      </DialogFooter>
    </form>
  )
}

export function AceReimportDialog({
  account,
  onClose,
}: {
  account: AceAccount | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  const reimport = useReimportAceAccountToken()
  const [refreshToken, setRefreshToken] = useState('')
  const [accessToken, setAccessToken] = useState('')

  const handleOpenChange = (open: boolean) => {
    if (!open) {
      setRefreshToken('')
      setAccessToken('')
      onClose()
    }
  }

  return (
    <Dialog open={Boolean(account)} onOpenChange={handleOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{t('Re-import ACE session')}</DialogTitle>
          <DialogDescription>
            {account
              ? t('Replace the ace_rt cookie for {{name}}.', {
                  name: account.name,
                })
              : ''}
          </DialogDescription>
        </DialogHeader>
        <form
          className='space-y-4'
          onSubmit={(e) => {
            e.preventDefault()
            if (!account || !refreshToken.trim()) return
            reimport.mutate(
              {
                id: account.id,
                refreshToken: refreshToken.trim(),
                accessToken: accessToken.trim() || undefined,
              },
              {
                onSuccess: () => handleOpenChange(false),
              }
            )
          }}
        >
          <div className='space-y-1.5'>
            <Label htmlFor='ace-reimport-rt'>
              {t('Refresh Token (ace_rt)')}
            </Label>
            <Textarea
              id='ace-reimport-rt'
              rows={2}
              className='font-mono text-xs'
              value={refreshToken}
              onChange={(e) => setRefreshToken(e.target.value)}
              required
            />
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor='ace-reimport-at'>
              {t('Access Token (ace_at, optional)')}
            </Label>
            <Input
              id='ace-reimport-at'
              className='font-mono text-xs'
              value={accessToken}
              onChange={(e) => setAccessToken(e.target.value)}
            />
          </div>
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              onClick={() => handleOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              disabled={!refreshToken.trim() || reimport.isPending}
            >
              {reimport.isPending && (
                <Loader2 className='size-4 animate-spin' />
              )}
              {t('Save changes')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
