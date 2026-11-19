import { useState } from 'react'
import { FileUp } from 'lucide-react'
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
import { Textarea } from '@/components/ui/textarea'
import { useBatchImport } from '../api'
import { parseBatch } from '../lib/batch'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'
import { Field } from './credential-fields'

type BatchImportDialogProps = {
  open: boolean
  onClose: () => void
}

const EXAMPLE = `{"refreshToken":"eyJ…","sessionId":"sess_…"}
{"client_id":"client_…","refresh_token":"…"}`

/**
 * Imports many accounts at once: one JSON object per line (or a JSON
 * array), each an OAuth export or an MCP token file. They all get the same
 * group, weight and proxy.
 */
export function BatchImportDialog({ open, onClose }: BatchImportDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle className='flex items-center gap-2'>
            <FileUp className='size-5' />
            {t('Batch import')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Paste OAuth exports and MCP token files, one per line or as a JSON array.'
            )}
          </DialogDescription>
        </DialogHeader>
        {open && <BatchForm onDone={onClose} />}
      </DialogContent>
    </Dialog>
  )
}

function BatchForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const batch = useBatchImport()
  const [text, setText] = useState('')
  const [settings, setSettings] = useState(DEFAULT_SETTINGS)
  const parsed = parseBatch(text)
  const input = settingsInput(settings)
  const oauth = parsed.accounts.filter((a) => a.type === 'oauth').length
  const mcp = parsed.accounts.length - oauth

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!input || parsed.accounts.length === 0) return
        batch.mutate(
          { accounts: parsed.accounts, ...input },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <Field id='batch-text' label={t('Accounts')} required>
          <Textarea
            id='batch-text'
            rows={8}
            className='font-mono text-xs break-all'
            placeholder={EXAMPLE}
            value={text}
            onChange={(e) => setText(e.target.value)}
            autoComplete='off'
            spellCheck={false}
          />
          {text.trim() && (
            <p className='text-xs'>
              <span className='text-muted-foreground'>
                {t('{{count}} accounts found', {
                  count: parsed.accounts.length,
                })}
                {parsed.accounts.length > 0 && ` (OAuth ${oauth} · MCP ${mcp})`}
              </span>
              {parsed.invalid > 0 && (
                <span className='text-destructive'>
                  {' · '}
                  {t('{{count}} entries not recognised', {
                    count: parsed.invalid,
                  })}
                </span>
              )}
            </p>
          )}
        </Field>
        <AccountSettingsFields
          value={settings}
          onChange={setSettings}
          idPrefix='batch'
        />
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={!input || parsed.accounts.length === 0 || batch.isPending}
        >
          {t('Import {{count}} accounts', { count: parsed.accounts.length })}
        </Button>
      </DialogFooter>
    </form>
  )
}
