import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  updateSunoModelMappingSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type { SunoModelMappingSettings } from '@/client/types.gen'
import { ArrowRight, Plus, RotateCcw, Save, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  createMappingEntry,
  entriesFromModelMapping,
  validateModelMappingEntries,
  type ModelMappingEntry,
  type ModelMappingValidationError,
} from '@/features/accounts/lib/models'

type Props = {
  settings?: SunoModelMappingSettings
  readOnly: boolean
}

function sameMapping(
  a: Record<string, string>,
  b: Record<string, string>
): boolean {
  const keysA = Object.keys(a)
  const keysB = Object.keys(b)
  if (keysA.length !== keysB.length) return false
  return keysA.every((k) => a[k] === b[k])
}

export function SunoModelMappingSettingsForm({ settings, readOnly }: Props) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const savedMapping = useMemo(
    () => settings?.modelMapping ?? {},
    [settings?.modelMapping]
  )
  const [prevSavedMapping, setPrevSavedMapping] = useState(savedMapping)
  const [entries, setEntries] = useState<ModelMappingEntry[]>(() =>
    entriesFromModelMapping(savedMapping)
  )
  if (prevSavedMapping !== savedMapping) {
    setPrevSavedMapping(savedMapping)
    setEntries(entriesFromModelMapping(savedMapping))
  }

  const { mapping, error } = useMemo(
    () => validateModelMappingEntries(entries),
    [entries]
  )
  const isDirty = useMemo(() => {
    if (error) return true
    return !sameMapping(mapping, savedMapping)
  }, [error, mapping, savedMapping])

  const save = useMutation({
    ...updateSunoModelMappingSettingsMutation(),
    onSuccess: (updated) => {
      const next = updated.modelMapping ?? {}
      setEntries(entriesFromModelMapping(next))
      qc.setQueryData(getSystemSettingsQueryKey(), (prev: unknown) =>
        prev && typeof prev === 'object'
          ? { ...prev, sunoModelMapping: { modelMapping: next } }
          : prev
      )
      toast.success(t('Global model mapping saved.'))
    },
  })

  function errorMessage(err: ModelMappingValidationError): string {
    switch (err.code) {
      case 'incomplete':
        return t('Each mapping rule needs both a source and a target model.')
      case 'wildcard_position':
        return t('Wildcard "*" is only allowed at the end of a source pattern.')
      case 'target_wildcard':
        return t('Target model cannot contain "*".')
      case 'duplicate':
        return t('Duplicate source model "{{value}}".', { value: err.value })
    }
  }

  function handleAdd() {
    setEntries((prev) => [...prev, createMappingEntry()])
  }

  function handleChange(id: string, field: 'from' | 'to', value: string) {
    setEntries((prev) =>
      prev.map((entry) =>
        entry.id === id ? { ...entry, [field]: value } : entry
      )
    )
  }

  function handleRemove(id: string) {
    setEntries((prev) => prev.filter((entry) => entry.id !== id))
  }

  function handleReset() {
    setEntries(entriesFromModelMapping(savedMapping))
  }

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    if (readOnly || error || !isDirty) return
    save.mutate({ body: { modelMapping: mapping } })
  }

  return (
    <form onSubmit={handleSubmit} className='space-y-4'>
      {readOnly && (
        <p className='text-sm text-muted-foreground'>
          {t('You can view these settings but not change them.')}
        </p>
      )}
      <p className='text-xs text-muted-foreground'>
        {t(
          'Pure rewrite only: unmatched models pass through unchanged, and account-level mappings still apply afterwards. Use trailing "*" for prefix matching (for example, chirp-v3* -> v6-mini).'
        )}
      </p>

      <fieldset disabled={readOnly || save.isPending} className='space-y-2.5'>
        {entries.length === 0 ? (
          <p className='rounded-lg border border-dashed px-3 py-4 text-center text-xs text-muted-foreground'>
            {t(
              'No global model mapping rules configured. Requests use their requested model directly.'
            )}
          </p>
        ) : (
          <div className='space-y-2'>
            {entries.map((entry, idx) => (
              <div
                key={entry.id}
                className='flex flex-col gap-2 sm:flex-row sm:items-center'
              >
                <Input
                  aria-label={t('Source model {{index}}', { index: idx + 1 })}
                  placeholder='chirp-v3-0'
                  value={entry.from}
                  onChange={(e) =>
                    handleChange(entry.id, 'from', e.target.value)
                  }
                  className='font-mono text-xs sm:flex-1'
                />
                <ArrowRight className='hidden size-4 shrink-0 text-muted-foreground sm:block' />
                <Input
                  aria-label={t('Target model {{index}}', { index: idx + 1 })}
                  placeholder='v6-mini'
                  value={entry.to}
                  onChange={(e) => handleChange(entry.id, 'to', e.target.value)}
                  className='font-mono text-xs sm:flex-1'
                />
                {!readOnly && (
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    aria-label={t('Remove rule')}
                    onClick={() => handleRemove(entry.id)}
                  >
                    <Trash2 className='size-4' />
                  </Button>
                )}
              </div>
            ))}
          </div>
        )}

        {error && (
          <p role='alert' className='text-xs text-destructive'>
            {errorMessage(error)}
          </p>
        )}

        {!readOnly && (
          <div>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={handleAdd}
            >
              <Plus />
              {t('Add mapping rule')}
            </Button>
          </div>
        )}
      </fieldset>

      {!readOnly && (
        <div className='flex flex-wrap items-center justify-end gap-2 border-t pt-4'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={!isDirty || save.isPending}
            onClick={handleReset}
          >
            <RotateCcw />
            {t('Reset')}
          </Button>
          <Button
            type='submit'
            size='sm'
            disabled={!isDirty || Boolean(error) || save.isPending}
          >
            <Save />
            {t('Save changes')}
          </Button>
        </div>
      )}
    </form>
  )
}
