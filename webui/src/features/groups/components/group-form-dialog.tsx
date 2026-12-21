import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { LabeledField } from '@/components/labeled-field'
import { useCreateGroup, useUpdateGroup } from '../api'
import { SUNO_MODELS, SUNO_TIERS } from '../data/store'
import type {
  GroupDispatch,
  GroupInput,
  GroupPriorityOrder,
  GroupWithCounts,
} from '../data/types'

type GroupFormDialogProps = {
  /** 'create' for a new group, or the group to edit; null closes it. */
  target: 'create' | GroupWithCounts | null
  /** Every group's name, to refuse duplicates. */
  names: string[]
  onClose: () => void
}

/**
 * Creates or edits a group: its name and note, how it picks among its
 * accounts, and (for Suno) which models its keys may use.
 */
export function GroupFormDialog({
  target,
  names,
  onClose,
}: GroupFormDialogProps) {
  const { t } = useTranslation()
  const editing = target !== null && target !== 'create' ? target : null
  return (
    <Dialog open={target !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>
            {editing
              ? t('Edit group {{name}}', { name: editing.name })
              : t('New group')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Accounts join groups and API keys bind to them; a renamed group stays linked everywhere.'
            )}
          </DialogDescription>
        </DialogHeader>
        {target !== null && (
          <GroupForm
            key={editing?.id ?? 'create'}
            editing={editing}
            names={names}
            onDone={onClose}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}

function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  label: string
}) {
  return (
    <div
      role='radiogroup'
      aria-label={label}
      className={cn('grid gap-2', options.length === 3 && 'grid-cols-3')}
    >
      {options.map((o) => (
        <Button
          key={o.value}
          type='button'
          size='sm'
          role='radio'
          aria-checked={value === o.value}
          variant={value === o.value ? 'default' : 'outline'}
          className='text-xs'
          onClick={() => onChange(o.value)}
        >
          {o.label}
        </Button>
      ))}
    </div>
  )
}

function GroupForm({
  editing,
  names,
  onDone,
}: {
  editing: GroupWithCounts | null
  names: string[]
  onDone: () => void
}) {
  const { t } = useTranslation()
  const create = useCreateGroup()
  const update = useUpdateGroup()
  const [name, setName] = useState(editing?.name ?? '')
  const [description, setDescription] = useState(editing?.description ?? '')
  const [dispatch, setDispatch] = useState<GroupDispatch>(
    editing?.dispatch ?? 'inherit'
  )
  const [order, setOrder] = useState<GroupPriorityOrder>(
    editing?.priorityOrder ?? 'inherit'
  )
  const [models, setModels] = useState<string[]>(() =>
    Array.from(new Set(editing?.models ?? []))
  )
  const [allowedTiers, setAllowedTiers] = useState<string[]>(() =>
    Array.from(new Set(editing?.allowedTiers ?? []))
  )
  const modelChoices = [
    ...SUNO_MODELS,
    ...Array.from(
      new Set((editing?.models ?? []).filter((m) => !SUNO_MODELS.includes(m)))
    ),
  ]

  const trimmed = name.trim()
  const taken = names.some(
    (n) => n.toLowerCase() === trimmed.toLowerCase() && n !== editing?.name
  )
  const valid = trimmed !== '' && !taken

  const input = (): GroupInput => ({
    name: trimmed,
    description: description.trim(),
    dispatch,
    priorityOrder: dispatch === 'balanced' ? 'inherit' : order,
    models: [
      ...SUNO_MODELS.filter((m) => models.includes(m)),
      ...models.filter((m) => !SUNO_MODELS.includes(m)),
    ],
    allowedTiers: SUNO_TIERS.filter((tier) => allowedTiers.includes(tier)),
  })

  const dispatchHint: Record<GroupDispatch, string> = {
    inherit: t('Uses the global dispatch policy.'),
    priority: t(
      'Uses up the first accounts by priority before moving to the next.'
    ),
    balanced: t(
      'Shares the work by weight, so credits drain evenly across accounts.'
    ),
  }

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid) return
        if (editing)
          update.mutate(
            { id: editing.id, input: input() },
            { onSuccess: onDone }
          )
        else create.mutate(input(), { onSuccess: onDone })
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <LabeledField
          id='group-name'
          label={t('Group name')}
          required
          hint={
            taken ? (
              <span className='text-destructive'>
                {t('A group with this name exists.')}
              </span>
            ) : undefined
          }
        >
          <Input
            id='group-name'
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('e.g. Customer A, Production, Backup pool')}
            aria-invalid={taken}
          />
        </LabeledField>
        <LabeledField id='group-description' label={t('Note')}>
          <Textarea
            id='group-description'
            rows={2}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder={t('What the group is for')}
          />
        </LabeledField>
        <LabeledField
          label={t('Dispatch policy')}
          hint={dispatchHint[dispatch]}
        >
          <Segmented
            label={t('Dispatch policy')}
            value={dispatch}
            onChange={setDispatch}
            options={[
              { value: 'inherit', label: t('Global') },
              { value: 'priority', label: t('By priority') },
              { value: 'balanced', label: t('Balanced') },
            ]}
          />
        </LabeledField>
        {dispatch !== 'balanced' && (
          <LabeledField label={t('Priority order')}>
            <Segmented
              label={t('Priority order')}
              value={order}
              onChange={setOrder}
              options={[
                { value: 'inherit', label: t('Global') },
                { value: 'high', label: t('Lower number first') },
                { value: 'low', label: t('Higher number first') },
              ]}
            />
          </LabeledField>
        )}
        <LabeledField
          label={t('Models')}
          hint={t('Models the group’s keys may use. None ticked: every model.')}
        >
          <div className='grid grid-cols-2 gap-2 rounded-lg border p-3'>
            {modelChoices.map((m) => (
              <label
                key={m}
                className='flex cursor-pointer items-center gap-2 font-mono text-xs'
              >
                <Checkbox
                  checked={models.includes(m)}
                  onCheckedChange={(on) =>
                    setModels((list) =>
                      on
                        ? list.includes(m)
                          ? list
                          : [...list, m]
                        : list.filter((x) => x !== m)
                    )
                  }
                />
                {m}
              </label>
            ))}
          </div>
        </LabeledField>
        <LabeledField
          label={t('Allowed plan tiers')}
          hint={t(
            'Account plan tiers allowed in this group. None ticked: unrestricted.'
          )}
        >
          <div className='grid grid-cols-3 gap-2 rounded-lg border p-3'>
            {SUNO_TIERS.map((tier) => (
              <label
                key={tier}
                className='flex cursor-pointer items-center gap-2 font-mono text-xs'
              >
                <Checkbox
                  checked={allowedTiers.includes(tier)}
                  onCheckedChange={(on) =>
                    setAllowedTiers((list) =>
                      on
                        ? list.includes(tier)
                          ? list
                          : [...list, tier]
                        : list.filter((x) => x !== tier)
                    )
                  }
                />
                {tier}
              </label>
            ))}
          </div>
        </LabeledField>
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={!valid || create.isPending || update.isPending}
        >
          {editing ? t('Save') : t('Create')}
        </Button>
      </DialogFooter>
    </form>
  )
}
