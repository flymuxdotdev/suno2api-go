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
import { useImportAccount, useProbeAccountModels } from '../api'
import type { AccountModel } from '../data/types'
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
import { CredentialFields } from './credential-fields'

type ImportAccountDialogProps = {
  open: boolean
  onClose: () => void
}

/**
 * Adds a Suno OAuth web-session account (Clerk __client cookie and optional
 * session ID), then sets its group, weight, proxy, and model rules.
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
              'Import a Suno OAuth web session, and set its group, weight and proxy.'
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
  const importAccount = useImportAccount()
  const probeModels = useProbeAccountModels()

  const [draft, setDraft] = useState<CredentialDraft>(EMPTY_DRAFT)
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)
  const [models, setModels] = useState<AccountModel[]>([])
  const [mappingEntries, setMappingEntries] = useState<ModelMappingEntry[]>([])
  const [fetchedOptions, setFetchedOptions] = useState<AccountModel[]>([])
  const [fetchedSummary, setFetchedSummary] = useState<string | null>(null)

  const credentials = draftToCredentials('oauth', draft)
  const input = settingsInput(settings)
  const { mapping: modelMapping, error: mappingError } =
    validateModelMappingEntries(mappingEntries)

  const handleFetchLatest = () => {
    if (!credentials || !input) return
    probeModels.mutate(
      { credentials, proxyId: input.proxyId },
      {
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
          const msg = t('Fetched {{count}} models ({{tier}})', {
            count: res.models.length,
            tier: res.tier,
          })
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
        if (!credentials || !input || mappingError) return
        importAccount.mutate(
          { credentials, ...input, models, modelMapping },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <CredentialFields
          type='oauth'
          value={draft}
          onChange={setDraft}
          idPrefix='import'
        />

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
