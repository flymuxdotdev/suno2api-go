import { describe, expect, it } from 'vitest'
import type { AccountModel } from '../data/types'
import {
  PRESET_ACCOUNT_MODELS,
  createMappingEntry,
  effectiveAccountModels,
  entriesFromModelMapping,
  isValidWildcardPattern,
  mergeAccountModels,
  modelKey,
  validateModelMappingEntries,
} from './models'

describe('accounts/lib/models', () => {
  it('derives stable lowercase keys preferring mv over name', () => {
    expect(modelKey({ name: 'v6', mv: 'Chirp-Wild' })).toBe('chirp-wild')
    expect(modelKey({ name: 'custom-v7', mv: '' })).toBe('custom-v7')
  })

  it('merges preset, fetched, and selected models without duplicates while enriching metadata', () => {
    const fetched: AccountModel[] = [
      {
        name: 'v6',
        mv: 'chirp-hawk',
        label: 'Suno v6',
        description: 'Latest flagship',
        isDefault: true,
      },
      {
        name: 'v7-beta',
        mv: 'chirp-eagle',
        label: 'v7 beta',
        description: 'Preview',
        isDefault: false,
      },
    ]

    const merged = mergeAccountModels(PRESET_ACCOUNT_MODELS, fetched)
    const v6 = merged.find((m) => m.mv === 'chirp-hawk')
    const v7 = merged.find((m) => m.mv === 'chirp-eagle')

    expect(v6).toEqual(fetched[0])
    expect(v7).toEqual(fetched[1])
    expect(merged.filter((m) => m.mv === 'chirp-hawk')).toHaveLength(1)
  })

  it('validates wildcard patterns (at most one trailing *)', () => {
    expect(isValidWildcardPattern('v6')).toBe(true)
    expect(isValidWildcardPattern('v6*')).toBe(true)
    expect(isValidWildcardPattern('*')).toBe(true)
    expect(isValidWildcardPattern('v6*mini')).toBe(false)
    expect(isValidWildcardPattern('*v6')).toBe(false)
    expect(isValidWildcardPattern('v6**')).toBe(false)
  })

  it('validates and builds model mappings including ABC -> ABC and rejects invalid rows', () => {
    const valid = validateModelMappingEntries([
      createMappingEntry(' ABC ', ' ABC '),
      createMappingEntry('v6*', 'chirp-goose'),
      createMappingEntry('   ', '   '),
    ])
    expect(valid.error).toBeNull()
    expect(valid.mapping).toEqual({
      ABC: 'ABC',
      'v6*': 'chirp-goose',
    })

    const roundtrip = entriesFromModelMapping(valid.mapping)
    expect(roundtrip.map((e) => [e.from, e.to])).toEqual([
      ['ABC', 'ABC'],
      ['v6*', 'chirp-goose'],
    ])

    expect(
      validateModelMappingEntries([createMappingEntry('v6', '')]).error?.code
    ).toBe('incomplete')
    expect(
      validateModelMappingEntries([
        createMappingEntry('v6*mini', 'chirp-goose'),
      ]).error?.code
    ).toBe('wildcard_position')
    expect(
      validateModelMappingEntries([createMappingEntry('v6', 'chirp-*')]).error
        ?.code
    ).toBe('target_wildcard')
    expect(
      validateModelMappingEntries([
        createMappingEntry('V6', 'chirp-hawk'),
        createMappingEntry('v6', 'chirp-goose'),
      ]).error?.code
    ).toBe('duplicate')
  })

  it('computes effective available models combining whitelist and modelMapping', () => {
    const freeMini: AccountModel = {
      name: 'v6-mini',
      mv: 'chirp-goose',
      label: 'v6-mini',
      description: '',
      isDefault: true,
    }

    // Free account with v6-mini whitelist + v6 -> v6-mini mapping exposes both.
    const combined = effectiveAccountModels([freeMini], { v6: 'v6-mini' })
    expect(combined.isUnrestricted).toBe(false)
    expect(combined.items).toEqual([
      freeMini,
      {
        name: 'v6',
        mv: 'chirp-goose',
        label: 'v6',
        description: '',
        isDefault: false,
        mappedTo: 'v6-mini',
      },
    ])

    // Mapping-only account is NOT unrestricted and exposes only mapped models.
    const mappedOnly = effectiveAccountModels([], { ABC: 'ABC' })
    expect(mappedOnly.isUnrestricted).toBe(false)
    expect(mappedOnly.items).toEqual([
      {
        name: 'ABC',
        mv: 'ABC',
        label: 'ABC',
        description: '',
        isDefault: false,
        mappedTo: 'ABC',
      },
    ])

    // Empty whitelist + empty mapping -> unrestricted presets.
    const unrestricted = effectiveAccountModels([], {})
    expect(unrestricted.isUnrestricted).toBe(true)
    expect(unrestricted.items).toEqual(PRESET_ACCOUNT_MODELS)
  })
})
