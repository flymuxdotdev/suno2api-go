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
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { useAccountGroups, useUpdateAccount } from '../api'
import type { SunoAccount } from '../data/types'

const NONE = '__none__'

type AccountEditDialogProps = {
  /** The account to edit; null closes the dialog. */
  account: SunoAccount | null
  onClose: () => void
}

/** Edits an account's label, note, scheduling and group. */
export function AccountEditDialog({
  account,
  onClose,
}: AccountEditDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={account !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{t('Edit account')}</DialogTitle>
          <DialogDescription>
            {t(
              'Credentials and proxy are changed by re-importing and on the proxies page.'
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
  const groups = useAccountGroups()
  const update = useUpdateAccount()
  const [name, setName] = useState(account.name)
  const [note, setNote] = useState(account.note)
  const [priority, setPriority] = useState(String(account.priority))
  const [weight, setWeight] = useState(String(account.weight))
  const [groupId, setGroupId] = useState(account.group?.id ?? NONE)

  const priorityNum = Number(priority)
  const weightNum = Number(weight)
  const valid =
    name.trim() !== '' &&
    Number.isInteger(priorityNum) &&
    priorityNum >= 0 &&
    Number.isInteger(weightNum) &&
    weightNum >= 1

  return (
    <form
      className='space-y-4'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid) return
        update.mutate(
          {
            id: account.id,
            patch: {
              name: name.trim(),
              note: note.trim(),
              priority: priorityNum,
              weight: weightNum,
              group: groups.find((g) => g.id === groupId) ?? null,
            },
          },
          { onSuccess: onDone }
        )
      }}
    >
      <div className='space-y-1.5'>
        <Label htmlFor='account-name'>{t('Name')}</Label>
        <Input
          id='account-name'
          value={name}
          onChange={(e) => setName(e.target.value)}
          required
        />
      </div>
      <div className='space-y-1.5'>
        <Label htmlFor='account-note'>{t('Note')}</Label>
        <Textarea
          id='account-note'
          rows={2}
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
      </div>
      <div className='grid grid-cols-2 gap-3'>
        <div className='space-y-1.5'>
          <Label htmlFor='account-priority'>{t('Priority')}</Label>
          <Input
            id='account-priority'
            type='number'
            min={0}
            value={priority}
            onChange={(e) => setPriority(e.target.value)}
          />
          <p className='text-xs text-muted-foreground'>
            {t('Higher goes first.')}
          </p>
        </div>
        <div className='space-y-1.5'>
          <Label htmlFor='account-weight'>{t('Weight')}</Label>
          <Input
            id='account-weight'
            type='number'
            min={1}
            value={weight}
            onChange={(e) => setWeight(e.target.value)}
          />
          <p className='text-xs text-muted-foreground'>
            {t('Share of work within one priority.')}
          </p>
        </div>
      </div>
      <div className='space-y-1.5'>
        <Label>{t('Group')}</Label>
        <Select value={groupId} onValueChange={setGroupId}>
          <SelectTrigger className='w-full' aria-label={t('Group')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={NONE}>{t('Ungrouped')}</SelectItem>
            {groups.map((g) => (
              <SelectItem key={g.id} value={g.id}>
                {g.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <DialogFooter>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!valid || update.isPending}>
          {t('Save changes')}
        </Button>
      </DialogFooter>
    </form>
  )
}
