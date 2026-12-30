import { useMemo, useState } from 'react'
import {
  ArrowLeftRight,
  ArrowRight,
  Check,
  CheckCircle2,
  ChevronDown,
  Copy,
  Info,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import type { AccountModel } from '../data/types'
import {
  type ModelMappingEntry,
  type ModelMappingValidationError,
  PRESET_ACCOUNT_MODELS,
  PRESET_MODEL_MAPPINGS,
  createMappingEntry,
  mergeAccountModels,
  modelKey,
  resolveDisplayMV,
  validateModelMappingEntries,
} from '../lib/models'

type Mode = 'whitelist' | 'mapping'

type AccountModelsPickerProps = {
  /** Selected (allowed) models in the whitelist. Empty means no whitelist restriction. */
  models: AccountModel[]
  onModelsChange: (models: AccountModel[]) => void
  /** Editable model mapping rows (from -> to). */
  mappingEntries: ModelMappingEntry[]
  onMappingEntriesChange: (entries: ModelMappingEntry[]) => void
  /** Extra discovered model options to display alongside presets in the dropdown. */
  extraOptions?: AccountModel[]
  /** Optional handler for the "Fetch latest models" button. */
  onFetchLatest?: () => void
  /** Disables the "Fetch latest models" button (e.g. missing credentials). */
  canFetchLatest?: boolean
  /** Shows a spinner on the "Fetch latest models" button. */
  fetchingLatest?: boolean
  /** Overrides the action button label (e.g. "Test connectivity" for /v0 upstreams). */
  fetchActionLabel?: string
  /** Overrides the busy label while the action is running. */
  fetchingActionLabel?: string
  /** Optional status hint shown after fetching upstream models. */
  fetchedSummary?: string | null
  idPrefix: string
}

/**
 * sub2api-inspired dual-mode account model selector:
 * - Whitelist tab: searchable multi-select dropdown with removable tags, copy
 *   ID buttons, and colored quick actions (fill presets, fetch latest models
 *   to reset & override selection, clear all).
 * - Mapping tab: request model -> actual upstream model rewrite rules (with
 *   exact model names and same-name custom models like ABC -> ABC).
 */
export function AccountModelsPicker({
  models,
  onModelsChange,
  mappingEntries,
  onMappingEntriesChange,
  extraOptions = [],
  onFetchLatest,
  canFetchLatest = true,
  fetchingLatest = false,
  fetchActionLabel,
  fetchingActionLabel,
  fetchedSummary,
  idPrefix,
}: AccountModelsPickerProps) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<Mode>(() =>
    models.length === 0 && mappingEntries.length > 0 ? 'mapping' : 'whitelist'
  )
  const [open, setOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [customName, setCustomName] = useState('')
  const [customMV, setCustomMV] = useState('')
  const [copiedKey, setCopiedKey] = useState<string | null>(null)

  const choices = useMemo(
    () => mergeAccountModels(PRESET_ACCOUNT_MODELS, extraOptions, models),
    [extraOptions, models]
  )
  const selectedKeys = useMemo(() => new Set(models.map(modelKey)), [models])

  const filteredChoices = useMemo(() => {
    const q = searchQuery.trim().toLowerCase()
    if (!q) return choices
    return choices.filter(
      (m) =>
        m.label.toLowerCase().includes(q) ||
        m.name.toLowerCase().includes(q) ||
        m.mv.toLowerCase().includes(q)
    )
  }, [choices, searchQuery])

  const { mapping: validMapping, error: mappingError } = useMemo(
    () => validateModelMappingEntries(mappingEntries),
    [mappingEntries]
  )
  const activeMappingCount = Object.keys(validMapping).length

  const toggleModel = (model: AccountModel) => {
    const key = modelKey(model)
    if (selectedKeys.has(key)) {
      onModelsChange(models.filter((m) => modelKey(m) !== key))
    } else {
      const nextKeys = new Set(selectedKeys)
      nextKeys.add(key)
      onModelsChange(choices.filter((c) => nextKeys.has(modelKey(c))))
    }
  }

  const removeModel = (model: AccountModel) => {
    const key = modelKey(model)
    onModelsChange(models.filter((m) => modelKey(m) !== key))
  }

  const fillPresets = () => {
    onModelsChange(mergeAccountModels(models, PRESET_ACCOUNT_MODELS))
  }

  const clearAllModels = () => {
    onModelsChange([])
  }

  const addCustomModel = () => {
    const name = customName.trim()
    if (!name) return
    const mv = customMV.trim() || resolveDisplayMV(name)
    const entry: AccountModel = {
      name,
      mv,
      label: name,
      description: '',
      isDefault: false,
    }
    const key = modelKey(entry)
    if (selectedKeys.has(key)) {
      toast.info(
        t('Model {{model}} is already in the whitelist', { model: name })
      )
      return
    }
    onModelsChange(mergeAccountModels(models, [entry]))
    setCustomName('')
    setCustomMV('')
  }

  const copyModelId = async (model: AccountModel) => {
    const id = model.mv || model.name
    const key = modelKey(model)
    try {
      await navigator.clipboard.writeText(id)
      setCopiedKey(key)
      window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur))
      }, 1500)
    } catch {
      toast.error(t('Could not copy to clipboard'))
    }
  }

  const addEmptyMapping = () => {
    onMappingEntriesChange([...mappingEntries, createMappingEntry()])
  }

  const addPresetMapping = (from: string, to: string) => {
    const exists = mappingEntries.some(
      (e) => e.from.trim().toLowerCase() === from.trim().toLowerCase()
    )
    if (exists) {
      toast.info(t('Mapping for {{model}} already exists', { model: from }))
      return
    }
    onMappingEntriesChange([...mappingEntries, createMappingEntry(from, to)])
  }

  const updateMappingEntry = (
    id: string,
    field: 'from' | 'to',
    next: string
  ) => {
    onMappingEntriesChange(
      mappingEntries.map((entry) =>
        entry.id === id ? { ...entry, [field]: next } : entry
      )
    )
  }

  const removeMappingEntry = (id: string) => {
    onMappingEntriesChange(mappingEntries.filter((entry) => entry.id !== id))
  }

  const mappingErrorMessage = formatMappingError(t, mappingError)

  return (
    <div className='space-y-3'>
      <Label>{t('Model restrictions')}</Label>

      {/* Mode toggle bar (Whitelist vs. Mapping) */}
      <div className='grid grid-cols-2 gap-2'>
        <button
          type='button'
          data-testid={`${idPrefix}-mode-whitelist`}
          onClick={() => setMode('whitelist')}
          className={cn(
            'flex items-center justify-center gap-1.5 rounded-lg px-3 py-2 text-xs font-medium transition-colors',
            mode === 'whitelist'
              ? 'bg-primary/12 text-primary'
              : 'bg-muted text-muted-foreground hover:bg-muted/80 hover:text-foreground'
          )}
        >
          <CheckCircle2 className='size-3.5 shrink-0' />
          <span>{t('Model whitelist')}</span>
          {models.length > 0 && (
            <Badge
              variant='secondary'
              className='h-4 rounded-full px-1.5 text-[10px] font-medium'
            >
              {models.length}
            </Badge>
          )}
        </button>

        <button
          type='button'
          data-testid={`${idPrefix}-mode-mapping`}
          onClick={() => setMode('mapping')}
          className={cn(
            'flex items-center justify-center gap-1.5 rounded-lg px-3 py-2 text-xs font-medium transition-colors',
            mode === 'mapping'
              ? 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-300'
              : 'bg-muted text-muted-foreground hover:bg-muted/80 hover:text-foreground'
          )}
        >
          <ArrowLeftRight className='size-3.5 shrink-0' />
          <span>{t('Model mapping')}</span>
          {mappingEntries.length > 0 && (
            <Badge
              variant='secondary'
              className={cn(
                'h-4 rounded-full px-1.5 text-[10px] font-medium',
                mappingError && 'bg-destructive/15 text-destructive'
              )}
            >
              {mappingEntries.length}
            </Badge>
          )}
        </button>
      </div>

      {mode === 'whitelist' ? (
        <div className='space-y-3'>
          {/* Searchable Multi-Select Dropdown */}
          <Popover
            open={open}
            onOpenChange={(next) => {
              setOpen(next)
              if (!next) setSearchQuery('')
            }}
            modal
          >
            <PopoverTrigger asChild>
              <div
                role='combobox'
                tabIndex={0}
                aria-expanded={open}
                aria-label={t('Allowed models')}
                data-testid={`${idPrefix}-models-select`}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    setOpen((prev) => !prev)
                  }
                }}
                className={cn(
                  'cursor-pointer rounded-lg border bg-background px-3 py-2 transition-colors hover:border-foreground/30 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                  open && 'border-primary/60 ring-1 ring-primary/20'
                )}
              >
                {models.length > 0 ? (
                  <div className='grid grid-cols-1 gap-1.5 sm:grid-cols-2'>
                    {models.map((model) => {
                      const key = modelKey(model)
                      const title =
                        model.mv && model.mv !== model.label
                          ? `${model.label || model.name} (${model.mv})`
                          : model.label || model.name
                      return (
                        <span
                          key={key}
                          title={title}
                          data-testid={`${idPrefix}-selected-model-${key}`}
                          className='inline-flex min-w-0 items-center justify-between gap-1.5 rounded-md bg-muted px-2 py-1 text-xs text-foreground'
                        >
                          <span className='flex min-w-0 items-center gap-1.5 truncate'>
                            <span className='truncate font-medium'>
                              {model.label || model.name}
                            </span>
                            {model.mv && model.mv !== model.label && (
                              <span className='truncate font-mono text-[10px] text-muted-foreground'>
                                {model.mv}
                              </span>
                            )}
                          </span>
                          <button
                            type='button'
                            aria-label={t('Remove {{name}}', {
                              name: model.label || model.name,
                            })}
                            onPointerDown={(e) => e.stopPropagation()}
                            onClick={(e) => {
                              e.stopPropagation()
                              removeModel(model)
                            }}
                            className='shrink-0 rounded-full p-0.5 text-muted-foreground transition-colors hover:bg-background hover:text-foreground'
                          >
                            <X className='size-3' />
                          </button>
                        </span>
                      )
                    })}
                  </div>
                ) : (
                  <p className='py-1 text-xs text-muted-foreground'>
                    {activeMappingCount > 0
                      ? t(
                          'Whitelist is empty. Only models configured in Model mapping are allowed.'
                        )
                      : t(
                          'Select allowed models. Leave empty to support preset models only.'
                        )}
                  </p>
                )}

                <div className='mt-2 flex items-center justify-between border-t pt-2'>
                  <span className='text-xs text-muted-foreground'>
                    {t('{{count}} models', { count: models.length })}
                  </span>
                  <ChevronDown
                    className={cn(
                      'size-4 text-muted-foreground transition-transform',
                      open && 'rotate-180'
                    )}
                  />
                </div>
              </div>
            </PopoverTrigger>

            <PopoverContent
              align='start'
              className='w-(--radix-popover-trigger-width) p-0'
            >
              <div className='border-b p-2'>
                <div className='relative'>
                  <Search className='pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground' />
                  <Input
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    placeholder={t('Search models…')}
                    className='h-8 pl-8 text-xs'
                  />
                </div>
              </div>

              <div className='max-h-56 overflow-y-auto p-1'>
                {filteredChoices.length === 0 ? (
                  <p className='py-4 text-center text-xs text-muted-foreground'>
                    {t('No matching models')}
                  </p>
                ) : (
                  filteredChoices.map((model) => {
                    const key = modelKey(model)
                    const checked = selectedKeys.has(key)
                    const copied = copiedKey === key
                    const copyTarget = model.mv || model.name
                    return (
                      <div
                        key={key}
                        className='group flex items-center rounded-sm hover:bg-accent'
                      >
                        <button
                          type='button'
                          data-testid={`${idPrefix}-option-${key}`}
                          onClick={() => toggleModel(model)}
                          className='flex min-w-0 flex-1 items-center gap-2 px-2.5 py-2 text-left text-xs'
                        >
                          <span
                            aria-hidden='true'
                            className={cn(
                              'flex size-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors',
                              checked
                                ? 'border-primary bg-primary text-primary-foreground'
                                : 'border-input bg-background'
                            )}
                          >
                            {checked && <Check className='size-3' />}
                          </span>
                          <span className='truncate font-medium text-foreground'>
                            {model.label || model.name}
                          </span>
                          {model.isDefault && (
                            <Badge
                              variant='outline'
                              className='h-4 px-1 py-0 text-[10px] font-normal'
                            >
                              {t('Default')}
                            </Badge>
                          )}
                          {model.mv && model.mv !== model.label && (
                            <span className='ml-auto truncate font-mono text-[11px] text-muted-foreground'>
                              {model.mv}
                            </span>
                          )}
                        </button>
                        <button
                          type='button'
                          title={t('Copy {{value}}', { value: copyTarget })}
                          aria-label={t('Copy {{value}}', {
                            value: copyTarget,
                          })}
                          onClick={(e) => {
                            e.stopPropagation()
                            void copyModelId(model)
                          }}
                          className='mr-1 rounded p-1.5 text-muted-foreground opacity-60 transition-colors group-hover:opacity-100 hover:bg-background hover:text-foreground focus-visible:opacity-100'
                        >
                          {copied ? (
                            <Check className='size-3.5 text-emerald-600 dark:text-emerald-400' />
                          ) : (
                            <Copy className='size-3.5' />
                          )}
                        </button>
                      </div>
                    )
                  })
                )}
              </div>
            </PopoverContent>
          </Popover>

          {/* Custom model manual entry */}
          <div className='flex items-center gap-2'>
            <Input
              value={customName}
              onChange={(e) => setCustomName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  addCustomModel()
                }
              }}
              placeholder={t('Custom model name (e.g. v6.2)')}
              data-testid={`${idPrefix}-custom-model-name`}
              className='h-8 flex-1 font-mono text-xs'
            />
            <Input
              value={customMV}
              onChange={(e) => setCustomMV(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  addCustomModel()
                }
              }}
              placeholder={t('MV (optional, e.g. chirp-xxx)')}
              data-testid={`${idPrefix}-custom-model-mv`}
              className='h-8 flex-1 font-mono text-xs'
            />
            <button
              type='button'
              data-testid={`${idPrefix}-add-custom-model`}
              disabled={customName.trim() === ''}
              onClick={addCustomModel}
              className='inline-flex h-8 shrink-0 items-center gap-1 rounded-md border border-input bg-background px-2.5 text-xs font-medium transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50'
            >
              <Plus className='size-3.5' />
              {t('Add')}
            </button>
          </div>

          {/* Quick Actions Row (Blue / Emerald / Red, matching sub2api) */}
          <div className='flex flex-wrap gap-2'>
            <button
              type='button'
              onClick={fillPresets}
              className='inline-flex items-center gap-1.5 rounded-lg border border-blue-200 px-3 py-1.5 text-xs font-medium text-blue-600 transition-colors hover:bg-blue-50 dark:border-blue-800 dark:text-blue-400 dark:hover:bg-blue-950/40'
            >
              {t('Fill preset models')}
            </button>

            {onFetchLatest && (
              <button
                type='button'
                data-testid={`${idPrefix}-fetch-latest-models`}
                disabled={!canFetchLatest || fetchingLatest}
                onClick={onFetchLatest}
                className='inline-flex items-center gap-1.5 rounded-lg border border-emerald-200 px-3 py-1.5 text-xs font-medium text-emerald-600 transition-colors hover:bg-emerald-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-emerald-800 dark:text-emerald-400 dark:hover:bg-emerald-950/40'
              >
                <RefreshCw
                  className={cn('size-3.5', fetchingLatest && 'animate-spin')}
                />
                {fetchingLatest
                  ? (fetchingActionLabel ?? t('Fetching models…'))
                  : (fetchActionLabel ?? t('Fetch latest models'))}
              </button>
            )}

            <button
              type='button'
              disabled={models.length === 0}
              onClick={clearAllModels}
              className='inline-flex items-center gap-1.5 rounded-lg border border-red-200 px-3 py-1.5 text-xs font-medium text-red-600 transition-colors hover:bg-red-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-red-800 dark:text-red-400 dark:hover:bg-red-950/40'
            >
              {t('Clear all models')}
            </button>
          </div>

          {fetchedSummary && (
            <p className='text-xs text-emerald-600 dark:text-emerald-400'>
              {fetchedSummary}
            </p>
          )}

          <p className='text-xs text-muted-foreground'>
            {t('Selected {{count}} models', { count: models.length })}
            {models.length === 0 && activeMappingCount === 0 && (
              <span> {t('(supports preset models only)')}</span>
            )}
          </p>
        </div>
      ) : (
        <div className='space-y-3'>
          {/* Info banner */}
          <div className='flex items-start gap-2 rounded-lg bg-purple-50 p-3 text-xs text-purple-700 dark:bg-purple-950/30 dark:text-purple-300'>
            <Info className='mt-0.5 size-3.5 shrink-0' />
            <p>
              {t(
                'Map requested models to actual upstream Suno models by exact name; use the same name on both sides (e.g. ABC → ABC) to allow a custom model.'
              )}
            </p>
          </div>

          {/* Dynamic mapping rows */}
          {mappingEntries.length > 0 && (
            <div className='space-y-2'>
              {mappingEntries.map((entry) => {
                const isInvalid = mappingError?.entryId === entry.id
                return (
                  <div key={entry.id} className='flex items-center gap-2'>
                    <Input
                      value={entry.from}
                      onChange={(e) =>
                        updateMappingEntry(entry.id, 'from', e.target.value)
                      }
                      placeholder={t('Request model (e.g. v6 or ABC)')}
                      aria-invalid={isInvalid}
                      className='h-8 flex-1 font-mono text-xs'
                    />
                    <ArrowRight className='size-4 shrink-0 text-muted-foreground' />
                    <Input
                      value={entry.to}
                      onChange={(e) =>
                        updateMappingEntry(entry.id, 'to', e.target.value)
                      }
                      placeholder={t('Actual model (e.g. chirp-goose or ABC)')}
                      aria-invalid={isInvalid}
                      className='h-8 flex-1 font-mono text-xs'
                    />
                    <button
                      type='button'
                      aria-label={t('Remove mapping')}
                      onClick={() => removeMappingEntry(entry.id)}
                      className='shrink-0 rounded-md p-1.5 text-destructive/80 transition-colors hover:bg-destructive/10 hover:text-destructive'
                    >
                      <Trash2 className='size-4' />
                    </button>
                  </div>
                )
              })}
            </div>
          )}

          {mappingErrorMessage && (
            <p className='text-xs text-destructive'>{mappingErrorMessage}</p>
          )}

          <button
            type='button'
            data-testid={`${idPrefix}-add-mapping`}
            onClick={addEmptyMapping}
            className='flex w-full items-center justify-center gap-1.5 rounded-lg border-2 border-dashed border-border px-3 py-2 text-xs font-medium text-muted-foreground transition-colors hover:border-foreground/30 hover:text-foreground'
          >
            <Plus className='size-3.5' />
            {t('Add mapping')}
          </button>

          {/* Preset mapping pills */}
          <div className='flex flex-wrap gap-1.5'>
            {PRESET_MODEL_MAPPINGS.map((preset) => (
              <button
                key={preset.label}
                type='button'
                onClick={() => addPresetMapping(preset.from, preset.to)}
                className={cn(
                  'rounded-md px-2.5 py-1 font-mono text-[11px] font-medium transition-colors',
                  preset.color
                )}
              >
                {preset.label}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

function formatMappingError(
  t: (key: string, opts?: Record<string, unknown>) => string,
  error: ModelMappingValidationError | null
): string | null {
  if (!error) return null
  switch (error.code) {
    case 'incomplete':
      return t('Each mapping row must fill in both request and actual models.')
    case 'wildcard':
      return t('Model names must match exactly; "*" is not supported.')
    case 'duplicate':
      return t('Duplicate request model: {{model}}.', { model: error.value })
  }
}
