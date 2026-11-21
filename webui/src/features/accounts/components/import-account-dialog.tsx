import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { useImportAccount } from '../api'
import {
  type CredentialDraft,
  EMPTY_DRAFT,
  draftToCredentials,
} from '../lib/credentials'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'
import { CredentialFields } from './credential-fields'

type ImportAccountDialogProps = {
  open: boolean
  onClose: () => void
}

/**
 * Adds a Suno OAuth web-session account (Clerk __client cookie and optional
 * session ID), then sets its group, weight and proxy. The name, plan, credits
 * and models are read from Suno after import.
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

  const [draft, setDraft] = useState<CredentialDraft>(EMPTY_DRAFT)
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)

  const credentials = draftToCredentials('oauth', draft)
  const input = settingsInput(settings)

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!credentials || !input) return
        importAccount.mutate({ credentials, ...input }, { onSuccess: onDone })
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <CredentialFields
          type='oauth'
          value={draft}
          onChange={setDraft}
          idPrefix='import'
          mcpModeSwitch={false}
        />

        <AccountSettingsFields
          value={settings}
          onChange={setSettings}
          idPrefix='import'
        />
      </div>

      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={!credentials || !input || importAccount.isPending}
        >
          {t('Add')}
        </Button>
      </DialogFooter>
    </form>
  )
}
