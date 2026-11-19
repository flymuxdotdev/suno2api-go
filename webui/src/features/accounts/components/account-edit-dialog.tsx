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
import { Input } from '@/components/ui/input'
import { useUpdateAccount } from '../api'
import type { SunoAccount } from '../data/types'
import {
  type AccountSettings,
  DIRECT,
  NO_GROUP,
  settingsInput,
} from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'
import { Field } from './credential-fields'

type AccountEditDialogProps = {
  /** The account to edit; null closes the dialog. */
  account: SunoAccount | null
  onClose: () => void
}

/**
 * Edits an account, as kiro2api's "edit credential" dialog: its label and
 * note, priority, then the group, weight and proxy the add flows ask for.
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
  const [name, setName] = useState(account.name)
  const [note, setNote] = useState(account.note)
  const [priority, setPriority] = useState(String(account.priority))
  const [settings, setSettings] = useState<AccountSettings>({
    groupId: account.group?.id ?? NO_GROUP,
    weight: String(account.weight),
    proxyId: account.proxy?.id ?? DIRECT,
  })

  const priorityNum = Number(priority)
  const input = settingsInput(settings)
  const valid =
    name.trim() !== '' &&
    Number.isInteger(priorityNum) &&
    priorityNum >= 0 &&
    input !== null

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
              priority: priorityNum,
              ...input,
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
        <Field
          id='edit-priority'
          label={t('Priority')}
          hint={t(
            'Higher goes first; the weight shares work among accounts of the same priority.'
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
