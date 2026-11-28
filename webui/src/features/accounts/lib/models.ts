import type { AccountModel } from '../data/types'

/**
 * Default Suno Studio models shown in the account model picker before an
 * operator fetches live models from Suno.
 */
export const PRESET_ACCOUNT_MODELS: AccountModel[] = [
  {
    name: 'v6',
    mv: 'chirp-hawk',
    label: 'v6',
    description: '',
    isDefault: true,
  },
  {
    name: 'v6-mini',
    mv: 'chirp-goose',
    label: 'v6-mini',
    description: '',
    isDefault: false,
  },
  {
    name: 'v6-wild',
    mv: 'chirp-hawk-wild',
    label: 'v6-wild',
    description: '',
    isDefault: false,
  },
]

export type ModelMappingEntry = {
  id: string
  from: string
  to: string
}

export type PresetModelMapping = {
  label: string
  from: string
  to: string
  color: string
}

export const PRESET_MODEL_MAPPINGS: PresetModelMapping[] = [
  {
    label: 'v6 → v6-mini',
    from: 'v6',
    to: 'v6-mini',
    color:
      'bg-amber-100 text-amber-700 hover:bg-amber-200 dark:bg-amber-900/30 dark:text-amber-300 dark:hover:bg-amber-900/50',
  },
  {
    label: 'v6 → chirp-hawk',
    from: 'v6',
    to: 'chirp-hawk',
    color:
      'bg-blue-100 text-blue-700 hover:bg-blue-200 dark:bg-blue-900/30 dark:text-blue-300 dark:hover:bg-blue-900/50',
  },
  {
    label: 'v6-mini → chirp-goose',
    from: 'v6-mini',
    to: 'chirp-goose',
    color:
      'bg-emerald-100 text-emerald-700 hover:bg-emerald-200 dark:bg-emerald-900/30 dark:text-emerald-300 dark:hover:bg-emerald-900/50',
  },
  {
    label: 'v6-wild → chirp-hawk-wild',
    from: 'v6-wild',
    to: 'chirp-hawk-wild',
    color:
      'bg-purple-100 text-purple-700 hover:bg-purple-200 dark:bg-purple-900/30 dark:text-purple-300 dark:hover:bg-purple-900/50',
  },
  {
    label: 'v6* → chirp-goose',
    from: 'v6*',
    to: 'chirp-goose',
    color:
      'bg-rose-100 text-rose-700 hover:bg-rose-200 dark:bg-rose-900/30 dark:text-rose-300 dark:hover:bg-rose-900/50',
  },
]

let nextMappingEntryId = 1

export function createMappingEntry(from = '', to = ''): ModelMappingEntry {
  return {
    id: `mm-${nextMappingEntryId++}`,
    from,
    to,
  }
}

export function entriesFromModelMapping(
  mapping?: Record<string, string> | null
): ModelMappingEntry[] {
  if (!mapping) return []
  return Object.entries(mapping).map(([from, to]) =>
    createMappingEntry(from, to)
  )
}

/** Wildcard '*' is allowed at most once and only at the end of a source pattern. */
export function isValidWildcardPattern(pattern: string): boolean {
  const idx = pattern.indexOf('*')
  if (idx === -1) return true
  return idx === pattern.length - 1 && pattern.lastIndexOf('*') === idx
}

export type ModelMappingValidationError =
  | { code: 'incomplete'; entryId: string }
  | { code: 'wildcard_position'; entryId: string; value: string }
  | { code: 'target_wildcard'; entryId: string; value: string }
  | { code: 'duplicate'; entryId: string; value: string }

/**
 * Validates and builds the `modelMapping` record from editable rows. Completely
 * empty rows are ignored; partial or malformed rows return a typed error.
 */
export function validateModelMappingEntries(entries: ModelMappingEntry[]): {
  mapping: Record<string, string>
  error: ModelMappingValidationError | null
} {
  const mapping: Record<string, string> = {}
  const seenLower = new Set<string>()

  for (const entry of entries) {
    const from = entry.from.trim()
    const to = entry.to.trim()
    if (!from && !to) continue
    if (!from || !to) {
      return {
        mapping: {},
        error: { code: 'incomplete', entryId: entry.id },
      }
    }
    if (!isValidWildcardPattern(from)) {
      return {
        mapping: {},
        error: {
          code: 'wildcard_position',
          entryId: entry.id,
          value: from,
        },
      }
    }
    if (to.includes('*')) {
      return {
        mapping: {},
        error: {
          code: 'target_wildcard',
          entryId: entry.id,
          value: to,
        },
      }
    }
    const lower = from.toLowerCase()
    if (seenLower.has(lower)) {
      return {
        mapping: {},
        error: { code: 'duplicate', entryId: entry.id, value: from },
      }
    }
    seenLower.add(lower)
    mapping[from] = to
  }

  return { mapping, error: null }
}

export function modelKey(model: Pick<AccountModel, 'mv' | 'name'>): string {
  return (model.mv || model.name).trim().toLowerCase()
}

export type EffectiveAccountModel = AccountModel & {
  /** Non-empty when this model is routed through an account model_mapping rule. */
  mappedTo?: string
}

/** Normalizes known /v0/ aliases to their Studio MV while preserving custom IDs. */
export function resolveDisplayMV(target: string): string {
  const trimmed = target.trim()
  switch (trimmed.toLowerCase()) {
    case 'auto':
    case 'v6':
      return 'chirp-hawk'
    case 'v6-mini':
      return 'chirp-goose'
    case 'v6-wild':
      return 'chirp-hawk-wild'
    default:
      return trimmed
  }
}

/**
 * Computes the effective list of models an account can serve by combining its
 * whitelist (`models`) and `modelMapping` rules.
 *
 * - Both empty -> unrestricted (`isUnrestricted: true`, displays presets).
 * - Otherwise -> every whitelisted model plus every mapped request model
 *   (annotated with `mappedTo` so operators can inspect and live-test mapped
 *   models like `v6 -> v6-mini` or custom `ABC -> ABC`).
 */
export function effectiveAccountModels(
  models: AccountModel[],
  modelMapping: Record<string, string> = {}
): { items: EffectiveAccountModel[]; isUnrestricted: boolean } {
  const mappingEntries = Object.entries(modelMapping)
    .map(([from, to]) => [from.trim(), to.trim()] as const)
    .filter(([from, to]) => from !== '' && to !== '')

  if (models.length === 0 && mappingEntries.length === 0) {
    return { items: PRESET_ACCOUNT_MODELS, isUnrestricted: true }
  }

  const items: EffectiveAccountModel[] = []
  const byName = new Map<string, number>()

  for (const model of models) {
    const name = (model.name || model.mv).trim()
    if (!name) continue
    const idx = items.length
    byName.set(name.toLowerCase(), idx)
    items.push({ ...model, name })
  }

  for (const [from, to] of mappingEntries) {
    const lowerFrom = from.toLowerCase()
    const resolvedMV = resolveDisplayMV(to)
    const existingIdx = byName.get(lowerFrom)
    if (existingIdx !== undefined) {
      items[existingIdx] = {
        ...items[existingIdx],
        mv: resolvedMV || items[existingIdx].mv,
        mappedTo: to,
      }
      continue
    }
    byName.set(lowerFrom, items.length)
    items.push({
      name: from,
      mv: resolvedMV,
      label: from,
      description: '',
      isDefault: false,
      mappedTo: to,
    })
  }

  return { items, isUnrestricted: false }
}

/**
 * Merges model lists without duplicates, preserving first-seen order while
 * enriching metadata (label/description/isDefault) when later entries have it.
 */
export function mergeAccountModels(...lists: AccountModel[][]): AccountModel[] {
  const index = new Map<string, number>()
  const out: AccountModel[] = []
  for (const list of lists) {
    for (const raw of list) {
      const key = modelKey(raw)
      if (!key) continue
      const existing = index.get(key)
      if (existing === undefined) {
        index.set(key, out.length)
        out.push({
          name: raw.name.trim() || raw.mv.trim(),
          mv: raw.mv.trim() || raw.name.trim(),
          label: raw.label.trim() || raw.name.trim() || raw.mv.trim(),
          description: raw.description.trim(),
          isDefault: raw.isDefault,
        })
      } else {
        const cur = out[existing]
        out[existing] = {
          ...cur,
          name: raw.name.trim() || cur.name,
          label: raw.label.trim() || cur.label,
          description: raw.description.trim() || cur.description,
          isDefault: cur.isDefault || raw.isDefault,
        }
      }
    }
  }
  return out
}
