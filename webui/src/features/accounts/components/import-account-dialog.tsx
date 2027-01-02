import { useState } from 'react'
import * as Tabs from '@radix-ui/react-tabs'
import { Globe, KeyRound } from 'lucide-react'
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
import { useImportAccount, useProbeAccountModels } from '../api'
import type { AccountAuthType, AccountModel } from '../data/types'
import {
  type CredentialDraft,
  EMPTY_DRAFT,
  draftToCredentials,
} from '../lib/credentials'
import {
  type ModelMappingEntry,
  validateModelMappingEntries,
} from '../lib/models'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountModelsPicker } from './account-models-picker'
import { AccountSettingsFields } from './account-settings-fields'
import { CredentialFields, Field } from './credential-fields'

type ImportAccountDialogProps = {
  open: boolean
  initialAuthType?: AccountAuthType
  onClose: () => void
}

/**
 * Adds an OAuth or API Key account with its routing settings and model rules.
 */
export function ImportAccountDialog({
  open,
  initialAuthType = 'oauth',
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
              'Add a Suno OAuth account or an API Key account and configure its routing settings.'
            )}
          </DialogDescription>
        </DialogHeader>
        {/* Remounted on each open so the form starts cleanly with the requested mode. */}
        {open && (
          <ImportForm
            key={initialAuthType}
            initialAuthType={initialAuthType}
            onDone={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function ImportForm({
  initialAuthType,
  onDone,
}: {
  initialAuthType: AccountAuthType
  onDone: () => void
}) {
  const { t } = useTranslation()
  const importAccount = useImportAccount()
  const probeModels = useProbeAccountModels()

  const [authType, setAuthType] = useState<AccountAuthType>(initialAuthType)
  const [name, setName] = useState('')
  const [priority, setPriority] = useState('0')
  const [draft, setDraft] = useState<CredentialDraft>(EMPTY_DRAFT)
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)
  const [models, setModels] = useState<AccountModel[]>([])
  const [mappingEntries, setMappingEntries] = useState<ModelMappingEntry[]>([])
  const [fetchedOptions, setFetchedOptions] = useState<AccountModel[]>([])
  const [fetchedSummary, setFetchedSummary] = useState<string | null>(null)

  const credentials = draftToCredentials(authType, draft)
  const input = settingsInput(settings)
  const priorityNum = Number(priority)
  const priorityValid =
    authType === 'oauth' ||
    (priority.trim() !== '' &&
      Number.isInteger(priorityNum) &&
      priorityNum >= 0)
  const { mapping: modelMapping, error: mappingError } =
    validateModelMappingEntries(mappingEntries)

  const handleFetchLatest = () => {
    if (!credentials || !input) return
    probeModels.mutate(
      { credentials, proxyId: input.proxyId },
      {
        onSuccess: (res) => {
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
      }
    )
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!credentials || !input || !priorityValid || mappingError) return
        importAccount.mutate(
          {
            credentials,
            ...(authType === 'v0' && name.trim() ? { name: name.trim() } : {}),
            ...(authType === 'v0' ? { priority: priorityNum } : {}),
            ...input,
            models,
            modelMapping,
          },
          { onSuccess: onDone }
        )
      }}
    >
      <Tabs.Root
        value={authType}
        onValueChange={(value) => {
          setAuthType(value as AccountAuthType)
          setFetchedSummary(null)
        }}
        className='flex min-h-0 flex-1 flex-col'
      >
        <Tabs.List
          aria-label={t('Account type')}
          className='mx-6 mb-4 grid grid-cols-2 gap-2'
        >
          {(
            [
              [
                'oauth',
                Globe,
                t('OAuth Account'),
                t('Suno web Cookie session'),
              ],
              ['v0', KeyRound, t('API Key Account'), t('Suno2API compatible')],
            ] as const
          ).map(([value, Icon, title, subtitle]) => (
            <Tabs.Trigger
              key={value}
              value={value}
              className='group flex h-14 min-w-0 items-center gap-2.5 rounded-control border border-border px-3 text-left whitespace-nowrap transition-colors outline-none hover:bg-surface focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:ring-offset-2 focus-visible:ring-offset-pane data-[state=active]:border-focus-border data-[state=active]:bg-primary/5 max-[500px]:justify-center max-[500px]:px-1 max-[500px]:text-center'
            >
              <Icon
                aria-hidden
                className='size-4 shrink-0 text-muted-foreground group-data-[state=active]:text-primary max-[500px]:hidden'
              />
              <span className='flex flex-col gap-0.5'>
                <span className='text-sm leading-4 font-medium text-foreground'>
                  {title}
                </span>
                <span className='text-xs leading-4 font-normal text-muted-foreground max-[400px]:text-[11px] max-[400px]:tracking-tight'>
                  {subtitle}
                </span>
              </span>
            </Tabs.Trigger>
          ))}
        </Tabs.List>

        <Tabs.Content
          value={authType}
          tabIndex={-1}
          className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'
        >
          {authType === 'v0' && (
            <Field
              id='import-name'
              label={t('Name (for display)')}
              hint={t('Optional. Defaults to the upstream hostname if empty.')}
            >
              <Input
                id='import-name'
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('My Suno2API upstream')}
              />
            </Field>
          )}

          <CredentialFields
            showUpstreamDocsLink
            type={authType}
            value={draft}
            onChange={setDraft}
            idPrefix='import'
          />

          {authType === 'v0' && (
            <Field
              id='import-priority'
              label={t('Priority')}
              hint={t(
                'Lower numbers go first in priority (high-first) group dispatch. Default is 0.'
              )}
            >
              <Input
                id='import-priority'
                type='number'
                min={0}
                value={priority}
                onChange={(e) => setPriority(e.target.value)}
              />
            </Field>
          )}

          <AccountSettingsFields
            value={settings}
            onChange={setSettings}
            idPrefix='import'
          />

          <AccountModelsPicker
            models={models}
            onModelsChange={setModels}
            mappingEntries={mappingEntries}
            onMappingEntriesChange={setMappingEntries}
            extraOptions={fetchedOptions}
            onFetchLatest={handleFetchLatest}
            canFetchLatest={Boolean(credentials && input)}
            fetchingLatest={probeModels.isPending}
            fetchedSummary={fetchedSummary}
            idPrefix='import'
          />
        </Tabs.Content>
      </Tabs.Root>

      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={
            !credentials ||
            !input ||
            !priorityValid ||
            Boolean(mappingError) ||
            importAccount.isPending
          }
        >
          {t('Add')}
        </Button>
      </DialogFooter>
    </form>
  )
}
