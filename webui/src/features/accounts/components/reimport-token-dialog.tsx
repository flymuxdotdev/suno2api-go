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
import { useReimportToken } from '../api'
import type { SunoAccount } from '../data/types'
import {
  type CredentialDraft,
  EMPTY_DRAFT,
  draftToCredentials,
} from '../lib/credentials'
import { CredentialFields } from './credential-fields'

type ReimportTokenDialogProps = {
  account: SunoAccount
  open: boolean
  onClose: () => void
}

/**
 * Replaces an account's web OAuth credentials, e.g. after the refresh token was
 * revoked.
 */
export function ReimportTokenDialog({
  account,
  open,
  onClose,
}: ReimportTokenDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('Re-import token')}</DialogTitle>
          <DialogDescription>
            {t(
              'New credentials for {{name}}. They are checked with Suno before they replace the old ones.',
              { name: account.name }
            )}
          </DialogDescription>
        </DialogHeader>
        {open && <ReimportForm account={account} onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function ReimportForm({
  account,
  onDone,
}: {
  account: SunoAccount
  onDone: () => void
}) {
  const { t } = useTranslation()
  const reimport = useReimportToken()
  const [draft, setDraft] = useState<CredentialDraft>(EMPTY_DRAFT)
  const credentials = draftToCredentials(account.authType, draft)

  return (
    <form
      className='space-y-4'
      onSubmit={(e) => {
        e.preventDefault()
        if (!credentials) return
        reimport.mutate({ id: account.id, credentials }, { onSuccess: onDone })
      }}
    >
      <CredentialFields
        type={account.authType}
        value={draft}
        onChange={setDraft}
        idPrefix='reimport'
      />
      <DialogFooter>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!credentials || reimport.isPending}>
          {t('Re-import')}
        </Button>
      </DialogFooter>
    </form>
  )
}
