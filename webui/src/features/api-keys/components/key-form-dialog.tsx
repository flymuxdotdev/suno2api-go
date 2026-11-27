import { useState, type ReactNode } from 'react'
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
import { useGroupOptions } from '@/features/groups/api'
import { useCreateKey, useUpdateKey } from '../api'
import type { ApiKey, ApiKeyInput, IssuedKey } from '../data/types'

const ALL = '__all__'

type KeyFormDialogProps = {
  /** 'create' for a new key, or the key to edit; null closes the dialog. */
  target: 'create' | ApiKey | null
  onClose: () => void
  /** After create: the new key, to show once. */
  onCreated: (issued: IssuedKey) => void
}

function Field({
  id,
  label,
  required,
  hint,
  children,
}: {
  id?: string
  label: string
  required?: boolean
  hint?: string
  children: ReactNode
}) {
  return (
    <div className='space-y-2'>
      <Label htmlFor={id} className='text-sm font-semibold'>
        {label}
        {required && <span className='text-destructive'>*</span>}
      </Label>
      {children}
      {hint && <p className='text-xs text-muted-foreground'>{hint}</p>}
    </div>
  )
}

/**
 * Creates or edits a client key, as kiro2api's: a name and note, the
 * account group it may use, and what its limit counts (Suno credits, or
 * successful calls) with the limit itself.
 */
export function KeyFormDialog({
  target,
  onClose,
  onCreated,
}: KeyFormDialogProps) {
  const { t } = useTranslation()
  const editing = target !== null && target !== 'create' ? target : null
  return (
    <Dialog open={target !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>
            {editing
              ? t('Edit key {{name}}', { name: editing.name })
              : t('New API key')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Each key counts and can be disabled on its own; if one leaks, only that one needs replacing.'
            )}
          </DialogDescription>
        </DialogHeader>
        {target !== null && (
          <KeyForm
            key={editing?.id ?? 'create'}
            editing={editing}
            onDone={onClose}
            onCreated={onCreated}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function KeyForm({
  editing,
  onDone,
  onCreated,
}: {
  editing: ApiKey | null
  onDone: () => void
  onCreated: (issued: IssuedKey) => void
}) {
  const { t } = useTranslation()
  const groups = useGroupOptions()
  const create = useCreateKey()
  const update = useUpdateKey()
  const pending = create.isPending || update.isPending

  const [name, setName] = useState(editing?.name ?? '')
  const [description, setDescription] = useState(editing?.description ?? '')
  const [groupId, setGroupId] = useState(editing?.group?.id ?? ALL)
  const valid = name.trim() !== ''

  const input = (): ApiKeyInput => ({
    name: name.trim(),
    description: description.trim(),
    groupId: groupId === ALL ? null : groupId,
  })

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid) return
        if (editing) {
          update.mutate(
            { id: editing.id, input: input() },
            { onSuccess: onDone }
          )
        } else {
          create.mutate(input(), {
            onSuccess: (issued) => {
              onDone()
              onCreated(issued)
            },
          })
        }
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <Field id='key-name' label={t('Name')} required>
          <Input
            id='key-name'
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('e.g. Studio web, Team A')}
            autoFocus={!editing}
          />
        </Field>
        <Field id='key-description' label={t('Description')}>
          <Textarea
            id='key-description'
            rows={2}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder={t('Optional, e.g. the project or the owner')}
          />
        </Field>
        <Field
          label={t('Account group')}
          hint={t(
            'A key bound to a group only uses that group’s accounts; unbound, it may use any account.'
          )}
        >
          <Select value={groupId} onValueChange={setGroupId}>
            <SelectTrigger className='w-full' aria-label={t('Account group')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>{t('All accounts')}</SelectItem>
              {groups.map((g) => (
                <SelectItem key={g.id} value={g.id}>
                  {g.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!valid || pending}>
          {editing ? t('Save') : t('Create')}
        </Button>
      </DialogFooter>
    </form>
  )
}
