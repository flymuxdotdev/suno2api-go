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
import { useGroupOptions } from '@/features/groups/api'
import {
  useAceProxies,
  useFetchAceAccountModels,
  useUpdateAceAccount,
} from '../api'
import {
  ACE_DEFAULT_MODELS,
  type AceAccount,
  type AceAccountModel,
} from '../types'
import {
  type AceModelMappingRow,
  mappingToRows,
  rowsToMapping,
} from '../utils'
import { AceModelMappingEditor } from './ace-model-mapping-editor'

const NO_GROUP = '__none__'
const DIRECT = '__direct__'

export function AceEditDialog({
  account,
  onClose,
}: {
  account: AceAccount | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Dialog open={Boolean(account)} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>{t('Edit ACE account')}</DialogTitle>
          <DialogDescription>
            {account?.name ?? ''}
          </DialogDescription>
        </DialogHeader>
        {account && <EditForm account={account} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function EditForm({
  account,
  onDone,
}: {
  account: AceAccount
  onDone: () => void
}) {
  const { t } = useTranslation()
  const groups = useGroupOptions()
  const proxies = useAceProxies()
  const update = useUpdateAceAccount()
  const fetchModels = useFetchAceAccountModels()

  const [name, setName] = useState(account.name)
  const [note, setNote] = useState(account.note)
  const [priority, setPriority] = useState(String(account.priority))
  const [weight, setWeight] = useState(String(account.weight))
  const [groupId, setGroupId] = useState(account.group?.id ?? NO_GROUP)
  const [proxyId, setProxyId] = useState(account.proxy?.id ?? DIRECT)
  const [models, setModels] = useState<AceAccountModel[]>(account.models)
  const [mappingRows, setMappingRows] = useState<AceModelMappingRow[]>(() =>
    mappingToRows(account.modelMapping)
  )
  const { mapping: modelMapping, error: mappingError } =
    rowsToMapping(mappingRows)
  const [availableModels, setAvailableModels] = useState<AceAccountModel[]>(() => {
    const merged = [...ACE_DEFAULT_MODELS]
    for (const m of account.models) {
      if (!merged.some((x) => x.id === m.id)) merged.push(m)
    }
    return merged
  })

  const toggleModel = (model: AceAccountModel) => {
    setModels((prev) =>
      prev.some((m) => m.id === model.id)
        ? prev.filter((m) => m.id !== model.id)
        : [...prev, model]
    )
  }

  const handleFetchModels = () => {
    fetchModels.mutate(account.id, {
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
    })
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!name.trim() || mappingError) return
        update.mutate(
          {
            id: account.id,
            name: name.trim(),
            note: note.trim(),
            priority: Number.parseInt(priority, 10) || 0,
            weight: Math.max(1, Number.parseInt(weight, 10) || 1),
            groupId: groupId === NO_GROUP ? undefined : groupId,
            proxyId: proxyId === DIRECT ? undefined : proxyId,
            models,
            modelMapping,
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 pb-4'>
        <div className='space-y-1.5'>
          <Label htmlFor='ace-edit-name'>{t('Display name')}</Label>
          <Input
            id='ace-edit-name'
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
          />
        </div>

        <div className='space-y-1.5'>
          <Label htmlFor='ace-edit-note'>{t('Note')}</Label>
          <Input
            id='ace-edit-note'
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </div>

        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-1.5'>
            <Label htmlFor='ace-edit-priority'>{t('Priority')}</Label>
            <Input
              id='ace-edit-priority'
              type='number'
              value={priority}
              onChange={(e) => setPriority(e.target.value)}
            />
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor='ace-edit-weight'>{t('Weight (load factor)')}</Label>
            <Input
              id='ace-edit-weight'
              type='number'
              min={1}
              value={weight}
              onChange={(e) => setWeight(e.target.value)}
            />
          </div>
        </div>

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
          <div className='flex items-center justify-between'>
            <Label>{t('Allowed models')}</Label>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={fetchModels.isPending}
              onClick={handleFetchModels}
            >
              {fetchModels.isPending ? (
                <Loader2 className='size-3.5 animate-spin' />
              ) : (
                <RefreshCw className='size-3.5' />
              )}
              {t('Fetch models')}
            </Button>
          </div>
          <div className='flex flex-wrap gap-1.5'>
            {availableModels.map((m) => {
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
          idPrefix='ace-edit'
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
          disabled={!name.trim() || Boolean(mappingError) || update.isPending}
        >
          {update.isPending && <Loader2 className='size-4 animate-spin' />}
          {t('Save changes')}
        </Button>
      </DialogFooter>
    </form>
  )
}
