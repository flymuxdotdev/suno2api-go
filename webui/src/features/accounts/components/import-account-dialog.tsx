import { useState } from 'react'
import { Globe, Plug } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Combobox } from '@/components/combobox'
import { useAccountGroups, useImportAccount, useProxies } from '../api'
import type { AccountAuthType } from '../data/types'
import { EMPTY_DRAFT, draftToCredentials } from '../lib/credentials'
import { CredentialFields, Field } from './credential-fields'

const NONE = '__none__'
const DIRECT = '__direct__'

type ImportAccountDialogProps = {
  open: boolean
  onClose: () => void
}

/**
 * Adds a Suno account, as kiro2api's "add credential" dialog. First its
 * type (OAuth web session or MCP grant; an account is one or the other),
 * then that type's credentials, then the group, weight and proxy. The name,
 * plan, credits and models are read from Suno after import.
 */
export function ImportAccountDialog({
  open,
  onClose,
}: ImportAccountDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>{t('Add account')}</DialogTitle>
          <DialogDescription>
            {t(
              'Import a Suno account by OAuth or MCP, and set its group, weight and proxy.'
            )}
          </DialogDescription>
        </DialogHeader>
        {/* Remounted on each open so the form starts empty. */}
        {open && <ImportForm onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function ImportForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const groups = useAccountGroups()
  const proxies = useProxies()
  const importAccount = useImportAccount()

  const [type, setType] = useState<AccountAuthType>('oauth')
  const [draft, setDraft] = useState(EMPTY_DRAFT)
  const [groupId, setGroupId] = useState(NONE)
  const [weight, setWeight] = useState('1')
  const [proxyId, setProxyId] = useState(DIRECT)

  const weightNum = Number(weight)
  const credentials = draftToCredentials(type, draft)
  const valid =
    credentials !== null && Number.isInteger(weightNum) && weightNum >= 1

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid || !credentials) return
        importAccount.mutate(
          {
            credentials,
            groupId: groupId === NONE ? null : groupId,
            weight: weightNum,
            proxyId: proxyId === DIRECT ? null : proxyId,
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <Field label={t('Account type')} required>
          <div
            role='radiogroup'
            aria-label={t('Account type')}
            className='grid grid-cols-2 gap-2'
          >
            {(
              [
                ['oauth', Globe, 'OAuth', t('Web session from suno.com')],
                ['mcp', Plug, 'MCP', t('Official API, needs MCP access')],
              ] as const
            ).map(([value, Icon, label, hint]) => (
              <button
                key={value}
                type='button'
                role='radio'
                aria-checked={type === value}
                onClick={() => {
                  setType(value)
                  setDraft(EMPTY_DRAFT)
                }}
                className={cn(
                  'flex items-start gap-2.5 rounded-lg border p-3 text-start transition-colors hover:bg-accent',
                  type === value &&
                    'border-primary bg-primary/5 ring-1 ring-primary/30'
                )}
              >
                <Icon className='mt-0.5 size-4 shrink-0 text-primary' />
                <span className='min-w-0'>
                  <span className='block text-sm font-semibold'>{label}</span>
                  <span className='block text-xs text-muted-foreground'>
                    {hint}
                  </span>
                </span>
              </button>
            ))}
          </div>
        </Field>

        <CredentialFields
          type={type}
          value={draft}
          onChange={setDraft}
          idPrefix='import'
        />

        <Field
          label={t('Account group')}
          hint={t(
            'Optional. API keys bound to a group are only scheduled onto accounts in that group.'
          )}
        >
          <Select value={groupId} onValueChange={setGroupId}>
            <SelectTrigger className='w-full' aria-label={t('Account group')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>{t('Ungrouped')}</SelectItem>
              {groups.map((g) => (
                <SelectItem key={g.id} value={g.id}>
                  {g.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>

        <Field
          id='import-weight'
          label={t('Weight (load factor)')}
          hint={t(
            'Share of work among accounts of the same priority: 2 takes twice what 1 does.'
          )}
        >
          <Input
            id='import-weight'
            type='number'
            min={1}
            value={weight}
            onChange={(e) => setWeight(e.target.value)}
          />
        </Field>

        <Field
          label={t('Proxy')}
          hint={t(
            'Picked from the managed proxies (Proxies page). Direct uses the server’s own IP.'
          )}
        >
          <Combobox
            className='w-full font-mono text-xs'
            aria-label={t('Proxy')}
            placeholder={t('Choose a proxy')}
            searchPlaceholder={t('Search address or name')}
            noMatchText={t('No proxy matches.')}
            value={proxyId}
            onChange={(value) => setProxyId(value || DIRECT)}
            options={[
              { value: DIRECT, label: t('Direct') },
              ...proxies.map((p) => ({
                value: p.id,
                label: p.display,
                keywords: [p.name],
              })),
            ]}
          />
        </Field>
      </div>

      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!valid || importAccount.isPending}>
          {t('Add')}
        </Button>
      </DialogFooter>
    </form>
  )
}
