import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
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
import { PasswordInput } from '@/components/password-input'
import {
  useCheckAccountConnectivity,
  useFetchAccountModels,
  useUpdateAccount,
} from '../api'
import type { AccountModel, SunoAccount } from '../data/types'
import { normalizeV0BaseUrl } from '../lib/credentials'
import {
  type ModelMappingEntry,
  entriesFromModelMapping,
  validateModelMappingEntries,
} from '../lib/models'
import {
  type AccountSettings,
  DIRECT,
  NO_GROUP,
  settingsInput,
} from '../lib/settings'
import { AccountModelsPicker } from './account-models-picker'
import { AccountSettingsFields } from './account-settings-fields'
import { Field } from './credential-fields'

const ACCOUNT_TIERS = ['free', 'pro', 'premier', 'platinum', 'paid'] as const

type AccountEditDialogProps = {
  /** The account to edit; null closes the dialog. */
  account: SunoAccount | null
  onClose: () => void
}

/**
 * Edits an account: its label and note, priority, group, weight, proxy, and model whitelist / mapping rules.
 * Tokens are replaced from the menu (re-import / re-authorize).
 */
export function AccountEditDialog({
  account,
  onClose,
}: AccountEditDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={account !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>
            {account
              ? t('Edit {{name}}', { name: account.name })
              : t('Edit account')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Change the account’s name, note, priority, group, weight and proxy.'
            )}
          </DialogDescription>
        </DialogHeader>
        {/* Keyed so each account opens with its own values. */}
        {account && (
          <EditForm key={account.id} account={account} onDone={onClose} />
        )}
      </DialogContent>
    </Dialog>
  )
}

function EditForm({
  account,
  onDone,
}: {
  account: SunoAccount
  onDone: () => void
}) {
  const { t } = useTranslation()
  const update = useUpdateAccount()
  const fetchModels = useFetchAccountModels()
  const checkConn = useCheckAccountConnectivity()
  const isV0 = account.authType === 'v0'
  const [name, setName] = useState(account.name)
  const [note, setNote] = useState(account.note)
  const [baseUrl, setBaseUrl] = useState(account.baseUrl)
  const [apiKey, setApiKey] = useState('')
  const initialTier = (ACCOUNT_TIERS as readonly string[]).includes(
    account.tier
  )
    ? account.tier
    : 'free'
  const [tier, setTier] = useState(initialTier)
  const [priority, setPriority] = useState(String(account.priority))
  const [settings, setSettings] = useState<AccountSettings>({
    groupId: account.group?.id ?? NO_GROUP,
    weight: String(account.weight),
    maxConcurrency: String(account.maxConcurrency),
    proxyId: account.proxy?.id ?? DIRECT,
  })
  const [models, setModels] = useState<AccountModel[]>(account.models)
  const [mappingEntries, setMappingEntries] = useState<ModelMappingEntry[]>(
    () => entriesFromModelMapping(account.modelMapping)
  )
  const [fetchedOptions, setFetchedOptions] = useState<AccountModel[]>(
    account.models
  )
  const [fetchedSummary, setFetchedSummary] = useState<string | null>(null)

  const priorityNum = Number(priority)
  const input = settingsInput(settings)
  const { mapping: modelMapping, error: mappingError } =
    validateModelMappingEntries(mappingEntries)
  const parsedBaseUrl = normalizeV0BaseUrl(baseUrl)
  const trimmedBaseUrl = parsedBaseUrl?.normalized ?? baseUrl.trim()
  const trimmedApiKey = apiKey.trim()
  const baseUrlChanged = isV0 && trimmedBaseUrl !== account.baseUrl
  const baseUrlInvalid = isV0 && parsedBaseUrl === null
  const apiKeyRequiredMissing = baseUrlChanged && trimmedApiKey === ''
  const apiKeyInvalid = isV0 && trimmedApiKey !== '' && /\s/.test(trimmedApiKey)
  const valid =
    name.trim() !== '' &&
    !baseUrlInvalid &&
    !apiKeyRequiredMissing &&
    !apiKeyInvalid &&
    Number.isInteger(priorityNum) &&
    priorityNum >= 0 &&
    input !== null &&
    mappingError === null

  const handleFetchLatest = () => {
    if (isV0) {
      checkConn.mutate(account.id, {
        onSuccess: (res) => {
          if (res.ok) {
            setFetchedSummary(
              t('Upstream reachable ({{ms}} ms)', {
                ms: Number(res.latencyMs || 0),
              })
            )
          }
        },
      })
      return
    }
    fetchModels.mutate(account.id, {
      onSuccess: (res) => {
        // Reset selected data and override with all newly fetched models.
        setFetchedOptions(res.models)
        setModels(res.models)
        if (res.models.length === 0) {
          const msg = t('No upstream models returned for this account.')
          setFetchedSummary(msg)
          toast.info(msg)
          return
        }
        const msg = res.tier
          ? t('Fetched {{count}} models ({{tier}})', {
              count: res.models.length,
              tier: res.tier,
            })
          : t('Fetched {{count}} models', { count: res.models.length })
        setFetchedSummary(msg)
        toast.success(msg)
      },
    })
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid || !input) return
        update.mutate(
          {
            id: account.id,
            patch: {
              name: name.trim(),
              note: note.trim(),
              tier: !isV0 && tier !== initialTier ? tier : undefined,
              ...(isV0
                ? {
                    baseUrl:
                      trimmedBaseUrl !== account.baseUrl
                        ? trimmedBaseUrl
                        : undefined,
                    apiKey: trimmedApiKey !== '' ? trimmedApiKey : undefined,
                  }
                : {}),
              priority: priorityNum,
              ...input,
              models,
              modelMapping,
            },
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <Field
          id='edit-name'
          label={t('Name (for display)')}
          required
          hint={t('How the account shows in the list.')}
        >
          <Input
            id='edit-name'
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        <Field id='edit-note' label={t('Note')} hint={t('Empty clears it.')}>
          <Input
            id='edit-note'
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </Field>
        {isV0 ? (
          <>
            <Field
              id='edit-base-url'
              label={t('Base URL')}
              required
              hint={t(
                'Normalized http:// or https:// base URL of this /v0 upstream.'
              )}
            >
              <Input
                id='edit-base-url'
                type='url'
                className='font-mono text-xs'
                value={baseUrl}
                onChange={(e) => setBaseUrl(e.target.value)}
                aria-invalid={baseUrlInvalid}
                spellCheck={false}
              />
              {baseUrlInvalid && (
                <p className='text-xs text-destructive'>
                  {t('Enter a valid http:// or https:// base URL.')}
                </p>
              )}
              {parsedBaseUrl?.strippedV0 && (
                <p className='text-xs text-muted-foreground'>
                  {t('Trailing /v0 will be stripped automatically ({{url}}).', {
                    url: parsedBaseUrl.normalized,
                  })}
                </p>
              )}
            </Field>
            <Field
              id='edit-api-key'
              label={t('API Key')}
              required={baseUrlChanged}
              hint={
                baseUrlChanged
                  ? t(
                      'Changing the Base URL requires entering a new API key to prevent sending the previous key to a different host.'
                    )
                  : t(
                      'Leave empty to keep the existing key. Entering a new key verifies connectivity before saving.'
                    )
              }
            >
              <PasswordInput
                id='edit-api-key'
                className='font-mono text-xs'
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                placeholder={
                  baseUrlChanged
                    ? t('Enter a new API key')
                    : t('Leave empty to keep')
                }
                aria-invalid={apiKeyRequiredMissing || apiKeyInvalid}
                autoComplete='new-password'
                spellCheck={false}
              />
              {apiKeyRequiredMissing && (
                <p className='text-xs text-destructive'>
                  {t('Enter a new API key when changing the Base URL.')}
                </p>
              )}
            </Field>
          </>
        ) : (
          <Field
            label={t('Plan tier')}
            hint={t(
              'Used for paid-feature scheduling. Refreshing billing updates it from Suno.'
            )}
          >
            <Select
              value={tier}
              onValueChange={(v) => setTier(v as typeof tier)}
            >
              <SelectTrigger
                className='w-full font-mono text-xs'
                aria-label={t('Plan tier')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {ACCOUNT_TIERS.map((v) => (
                  <SelectItem key={v} value={v} className='font-mono text-xs'>
                    {v}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
        <Field
          id='edit-priority'
          label={t('Priority')}
          hint={t(
            'Lower numbers go first; the weight shares work among accounts of the same priority.'
          )}
        >
          <Input
            id='edit-priority'
            type='number'
            min={0}
            value={priority}
            onChange={(e) => setPriority(e.target.value)}
          />
        </Field>
        <AccountSettingsFields
          value={settings}
          onChange={setSettings}
          idPrefix='edit'
        />
        <AccountModelsPicker
          models={models}
          onModelsChange={setModels}
          mappingEntries={mappingEntries}
          onMappingEntriesChange={setMappingEntries}
          extraOptions={fetchedOptions}
          onFetchLatest={handleFetchLatest}
          canFetchLatest={account.status !== 'disabled'}
          fetchingLatest={isV0 ? checkConn.isPending : fetchModels.isPending}
          fetchActionLabel={isV0 ? t('Test connectivity') : undefined}
          fetchingActionLabel={isV0 ? t('Testing connectivity…') : undefined}
          fetchedSummary={fetchedSummary}
          idPrefix='edit'
        />
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!valid || update.isPending}>
          {t('Save')}
        </Button>
      </DialogFooter>
    </form>
  )
}
