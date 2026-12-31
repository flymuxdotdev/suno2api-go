import { useMemo, useState } from 'react'
import { FileUp, Loader2 } from 'lucide-react'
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
import { Textarea } from '@/components/ui/textarea'
import { useGroupOptions } from '@/features/groups/api'
import { useAceProxies, useBatchImportAceAccounts } from '../api'
import { ACE_DEFAULT_MODELS, type AceAccountModel } from '../types'
import {
  type AceModelMappingRow,
  parseAceBatchInput,
  rowsToMapping,
} from '../utils'
import { AceModelMappingEditor } from './ace-model-mapping-editor'

const NO_GROUP = '__none__'
const DIRECT = '__direct__'

const EXAMPLE = `{"refreshToken":"<ace_rt>","accessToken":"<ace_at>"}
{"ace_rt":"<ace_rt>"}
<raw_ace_rt_token>`

export function AceBatchImportDialog({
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
          <DialogTitle className='flex items-center gap-2'>
            <FileUp className='size-5' />
            {t('Batch import ACE accounts')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Paste exported ACE session JSON (one per line or JSON array) or raw ace_rt tokens.'
            )}
          </DialogDescription>
        </DialogHeader>
        {open && <BatchForm onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function BatchForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const groups = useGroupOptions()
  const proxies = useAceProxies()
  const batch = useBatchImportAceAccounts()

  const [text, setText] = useState('')
  const [groupId, setGroupId] = useState(NO_GROUP)
  const [proxyId, setProxyId] = useState(DIRECT)
  const [weight, setWeight] = useState('1')
  const [models, setModels] = useState<AceAccountModel[]>([])
  const [mappingRows, setMappingRows] = useState<AceModelMappingRow[]>([])

  const parsed = useMemo(() => parseAceBatchInput(text), [text])
  const { mapping: modelMapping, error: mappingError } = useMemo(
    () => rowsToMapping(mappingRows),
    [mappingRows]
  )

  const toggleModel = (model: AceAccountModel) => {
    setModels((prev) =>
      prev.some((m) => m.id === model.id)
        ? prev.filter((m) => m.id !== model.id)
        : [...prev, model]
    )
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (parsed.accounts.length === 0 || mappingError) return
        batch.mutate(
          {
            accounts: parsed.accounts,
            groupId: groupId === NO_GROUP ? undefined : groupId,
            proxyId: proxyId === DIRECT ? undefined : proxyId,
            weight: Math.max(1, Number.parseInt(weight, 10) || 1),
            models,
            modelMapping,
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 pb-4'>
        <div className='space-y-1.5'>
          <Label htmlFor='ace-batch-text'>{t('ACE sessions')}</Label>
          <Textarea
            id='ace-batch-text'
            rows={7}
            className='font-mono text-xs break-all'
            placeholder={EXAMPLE}
            value={text}
            onChange={(e) => setText(e.target.value)}
            autoComplete='off'
            spellCheck={false}
          />
          {text.trim() && (
            <p className='text-xs'>
              <span className='text-muted-foreground'>
                {t('{{count}} accounts found', {
                  count: parsed.accounts.length,
                })}
              </span>
              {parsed.invalid > 0 && (
                <span className='text-destructive'>
                  {' · '}
                  {t('{{count}} entries not recognised', {
                    count: parsed.invalid,
                  })}
                </span>
              )}
            </p>
          )}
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
            <Label htmlFor='ace-batch-weight'>{t('Weight (load factor)')}</Label>
            <Input
              id='ace-batch-weight'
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

        <div className='space-y-2'>
          <Label>{t('Allowed models')}</Label>
          <div className='flex flex-wrap gap-1.5'>
            {ACE_DEFAULT_MODELS.map((m) => {
              const active = models.some((x) => x.id === m.id)
              return (
                <button
                  key={m.id}
                  type='button'
                  onClick={() => toggleModel(m)}
                >
                  <Badge variant={active ? 'default' : 'outline'}>
                    {m.name}
                    {m.free ? ` (${t('Free')})` : ''}
                  </Badge>
                </button>
              )
            })}
          </div>
        </div>

        <AceModelMappingEditor
          rows={mappingRows}
          onChange={setMappingRows}
          idPrefix='ace-batch'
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
            parsed.accounts.length === 0 ||
            Boolean(mappingError) ||
            batch.isPending
          }
        >
          {batch.isPending && <Loader2 className='size-4 animate-spin' />}
          {t('Import {{count}} accounts', { count: parsed.accounts.length })}
        </Button>
      </DialogFooter>
    </form>
  )
}
