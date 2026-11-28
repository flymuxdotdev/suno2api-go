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
import type { AccountModel } from '../data/types'
import { parseBatch } from '../lib/batch'
import {
  type ModelMappingEntry,
  validateModelMappingEntries,
} from '../lib/models'
import { DEFAULT_SETTINGS, settingsInput } from '../lib/settings'
import { AccountModelsPicker } from './account-models-picker'
import { AccountSettingsFields } from './account-settings-fields'
import { Field } from './credential-fields'

type BatchImportDialogProps = {
  open: boolean
  onClose: () => void
}

const EXAMPLE = `{"refreshToken":"eyJ…","sessionId":"sess_…"}
{"__client":"eyJ…"}`

/**
 * Imports many OAuth web-session accounts at once: one JSON object per line
 * (or a JSON array). They all get the same group, weight, proxy, and model rules.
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
            {t('Paste OAuth session exports, one per line or as a JSON array.')}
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
  const [models, setModels] = useState<AccountModel[]>([])
  const [mappingEntries, setMappingEntries] = useState<ModelMappingEntry[]>([])
  const parsed = parseBatch(text)
  const input = settingsInput(settings)
  const { mapping: modelMapping, error: mappingError } =
    validateModelMappingEntries(mappingEntries)

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!input || parsed.accounts.length === 0 || mappingError) return
        batch.mutate(
          { accounts: parsed.accounts, ...input, models, modelMapping },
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
        <AccountModelsPicker
          models={models}
          onModelsChange={setModels}
          mappingEntries={mappingEntries}
          onMappingEntriesChange={setMappingEntries}
          idPrefix='batch'
        />
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={
            !input ||
            parsed.accounts.length === 0 ||
            Boolean(mappingError) ||
            batch.isPending
          }
        >
          {t('Import {{count}} accounts', { count: parsed.accounts.length })}
        </Button>
      </DialogFooter>
    </form>
  )
}
