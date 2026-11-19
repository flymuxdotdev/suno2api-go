import { useState } from 'react'
import { Plug } from 'lucide-react'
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
import { EMPTY_DRAFT, draftToCredentials } from '../lib/credentials'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'
import { McpAuthorizeSteps } from './credential-fields'

type McpLoginDialogProps = {
  open: boolean
  onClose: () => void
}

/**
 * Adds an MCP account by authorizing it on Suno, as kiro2api's login
 * entries: copy the link, approve, paste the callback back; then the group,
 * weight and proxy. Adding tokens by hand is the "Add account" dialog.
 */
export function McpLoginDialog({ open, onClose }: McpLoginDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle className='flex items-center gap-2'>
            <Plug className='size-5' />
            {t('MCP login')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Authorize a Suno account for the official API. It needs MCP access from Suno.'
            )}
          </DialogDescription>
        </DialogHeader>
        {open && <LoginForm onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function LoginForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const importAccount = useImportAccount()
  const [draft, setDraft] = useState(EMPTY_DRAFT)
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)
  const credentials = draftToCredentials('mcp', draft)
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
        <McpAuthorizeSteps value={draft} onChange={setDraft} idPrefix='login' />
        <AccountSettingsFields
          value={settings}
          onChange={setSettings}
          idPrefix='login'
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
