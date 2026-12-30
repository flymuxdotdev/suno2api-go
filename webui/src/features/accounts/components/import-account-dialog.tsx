import { useState } from 'react'
import { Check, Cloud, ExternalLink, Globe, KeyRound, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { OFFICIAL_CLOUD_FALLBACK } from '@/config/sponsors'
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
import { useImportAccount, useProbeAccountModels } from '../api'
import type { AccountAuthType, AccountModel } from '../data/types'
import {
  type CredentialDraft,
  EMPTY_DRAFT,
  draftToCredentials,
  normalizeV0BaseUrl,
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
  presetHumCloud?: boolean
  onClose: () => void
}

/**
 * Adds either a Suno OAuth web-session account (Clerk __client cookie) or a
 * /v0 API Key upstream (such as HUM Music Cloud or any custom /v0 gateway),
 * along with its group, priority, weight, concurrency, proxy, and model rules.
 */
export function ImportAccountDialog({
  open,
  initialAuthType = 'oauth',
  presetHumCloud = false,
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
              'Connect a Suno OAuth web session or a /v0 API Key upstream, and configure its routing settings.'
            )}
          </DialogDescription>
        </DialogHeader>
        {/* Remounted on each open so the form starts cleanly with the requested mode. */}
        {open && (
          <ImportForm
            key={`${initialAuthType}-${presetHumCloud ? 'hum' : 'blank'}`}
            initialAuthType={initialAuthType}
            presetHumCloud={presetHumCloud}
            onDone={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function ImportForm({
  initialAuthType,
  presetHumCloud,
  onDone,
}: {
  initialAuthType: AccountAuthType
  presetHumCloud: boolean
  onDone: () => void
}) {
  const { t } = useTranslation()
  const importAccount = useImportAccount()
  const probeModels = useProbeAccountModels()

  const [authType, setAuthType] = useState<AccountAuthType>(initialAuthType)
  const [name, setName] = useState(
    presetHumCloud && initialAuthType === 'v0'
      ? OFFICIAL_CLOUD_FALLBACK.name
      : ''
  )
  const [priority, setPriority] = useState('0')
  const [draft, setDraft] = useState<CredentialDraft>(() => ({
    ...EMPTY_DRAFT,
    baseUrl:
      presetHumCloud && initialAuthType === 'v0'
        ? OFFICIAL_CLOUD_FALLBACK.baseUrl
        : '',
  }))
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

  const humPrefilled =
    normalizeV0BaseUrl(draft.baseUrl)?.normalized ===
    OFFICIAL_CLOUD_FALLBACK.baseUrl

  const applyHumCloudPreset = () => {
    setDraft((prev) => {
      const prevNormalized =
        normalizeV0BaseUrl(prev.baseUrl)?.normalized ?? prev.baseUrl.trim()
      const switchingFromOtherHost =
        prevNormalized !== '' &&
        prevNormalized !== OFFICIAL_CLOUD_FALLBACK.baseUrl
      return {
        ...prev,
        baseUrl: OFFICIAL_CLOUD_FALLBACK.baseUrl,
        apiKey: switchingFromOtherHost ? '' : prev.apiKey,
      }
    })
    setName((prev) => (prev.trim() === '' ? OFFICIAL_CLOUD_FALLBACK.name : prev))
  }

  const handleFetchLatest = () => {
    if (!credentials || !input) return
    probeModels.mutate(
      { credentials, proxyId: input.proxyId },
      {
        onSuccess: (res) => {
          if (authType === 'v0') {
            // Only verify connectivity for /v0 upstreams — never overwrite the
            // model whitelist with hardcoded models.
            const msg = t('Connectivity verified.')
            setFetchedSummary(msg)
            toast.success(msg)
            return
          }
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
      <div className='px-6 pb-4'>
        <div
          role='tablist'
          aria-label={t('Account type')}
          className='inline-flex rounded-lg border bg-muted/50 p-0.5 text-xs'
        >
          {(
            [
              ['oauth', Globe, t('OAuth account')],
              ['v0', KeyRound, t('API Key upstream')],
            ] as const
          ).map(([value, Icon, label]) => (
            <button
              key={value}
              type='button'
              role='tab'
              aria-selected={authType === value}
              onClick={() => {
                setAuthType(value)
                setFetchedSummary(null)
              }}
              className={cn(
                'inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 font-medium text-muted-foreground transition-colors hover:text-foreground',
                authType === value &&
                  'border bg-card text-foreground shadow-xs'
              )}
            >
              <Icon className='size-3.5' />
              {label}
            </button>
          ))}
        </div>
      </div>

      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        {authType === 'v0' && (
          <div className='rounded-xl border border-primary/25 bg-primary/[0.04] p-3.5'>
            <div className='flex flex-wrap items-start justify-between gap-2'>
              <div className='flex min-w-0 items-start gap-2.5'>
                <span className='mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/12 text-primary'>
                  <Cloud className='size-4' />
                </span>
                <div className='min-w-0 space-y-0.5'>
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <span className='text-sm font-semibold text-foreground'>
                      {OFFICIAL_CLOUD_FALLBACK.name}
                    </span>
                    <Badge
                      variant='secondary'
                      className='gap-1 bg-primary/12 px-1.5 py-0 text-[10px] font-medium text-primary'
                    >
                      <Sparkles className='size-2.5' />
                      {t('Official Managed Cloud')}
                    </Badge>
                  </div>
                  <p className='text-xs text-muted-foreground'>
                    {t(
                      'Managed /v0 upstream compatible with Suno2API. Adjust priority in your account group as needed.'
                    )}
                  </p>
                </div>
              </div>
            </div>
            <div className='mt-3 flex flex-wrap items-center gap-2'>
              <Button
                type='button'
                size='sm'
                variant={humPrefilled ? 'secondary' : 'default'}
                className='h-7 gap-1.5 px-2.5 text-xs'
                onClick={applyHumCloudPreset}
              >
                {humPrefilled && <Check className='size-3.5' />}
                {humPrefilled
                  ? t('Prefilled api.humdock.com')
                  : t('Prefill HUM Music Cloud')}
              </Button>
              <Button
                type='button'
                size='sm'
                variant='outline'
                className='h-7 gap-1 px-2.5 text-xs'
                asChild
              >
                <a
                  href={OFFICIAL_CLOUD_FALLBACK.registerUrl}
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  {t('Get API Key')}
                  <ExternalLink className='size-3' />
                </a>
              </Button>
            </div>
          </div>
        )}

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
              placeholder={OFFICIAL_CLOUD_FALLBACK.name}
            />
          </Field>
        )}

        <CredentialFields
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
          fetchActionLabel={
            authType === 'v0' ? t('Test connectivity') : undefined
          }
          fetchingActionLabel={
            authType === 'v0' ? t('Testing connectivity…') : undefined
          }
          fetchedSummary={fetchedSummary}
          idPrefix='import'
        />
      </div>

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
