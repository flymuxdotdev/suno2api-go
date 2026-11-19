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
import { useImportAccount } from '../api'
import type { AccountAuthType } from '../data/types'
import {
  type CredentialDraft,
  EMPTY_DRAFT,
  draftToCredentials,
} from '../lib/credentials'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'
import { CredentialFields, Field } from './credential-fields'

// Adding by hand takes tokens for either type; authorizing MCP on Suno is
// its own entry (MCP login).
const MANUAL_DRAFT: CredentialDraft = { ...EMPTY_DRAFT, mcpMode: 'manual' }

type ImportAccountDialogProps = {
  open: boolean
  onClose: () => void
}

/**
 * Adds a Suno account by hand, as kiro2api's "add credential" dialog: its
 * type (OAuth web session or MCP grant; an account is one or the other),
 * that type's tokens, then the group, weight and proxy. Authorizing MCP on
 * Suno is the separate MCP login. The name, plan, credits and models are
 * read from Suno after import.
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
  const importAccount = useImportAccount()

  const [type, setType] = useState<AccountAuthType>('oauth')
  const [draft, setDraft] = useState(MANUAL_DRAFT)
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)

  const credentials = draftToCredentials(type, draft)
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
                  setDraft(MANUAL_DRAFT)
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
