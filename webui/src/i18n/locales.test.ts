import { describe, expect, it } from 'vitest'
import { localeFiles, resources } from './resources'

// Keys are the English source strings. This test keeps the locale files and
// the code in sync: it scans the sources for literal `t('…')`, `i18n.t('…')`,
// `msg('…')` and `i18nKey='…'` and checks them against both locales.

const sources = import.meta.glob<string>(
  [
    '/src/**/*.{ts,tsx}',
    '!/src/**/*.test.{ts,tsx}',
    '!/src/components/ui/**',
    '!/src/routeTree.gen.ts',
  ],
  { query: '?raw', import: 'default', eager: true }
)

const LOCALES: Record<string, Record<string, string>> = Object.fromEntries(
  Object.entries(resources).map(([lng, { translation }]) => [lng, translation])
)

const PLURAL_SUFFIX = /_(zero|one|two|few|many|other)$/
const KEY_PATTERNS = [
  /\b(?:t|msg)\(\s*(['"])((?:\\.|(?!\1)[^\\])*)\1/g,
  /\bi18nKey=(['"])((?:\\.|(?!\1)[^\\])*)\1/g,
]

function usedKeys(): Map<string, string> {
  const keys = new Map<string, string>()
  for (const [file, code] of Object.entries(sources)) {
    for (const pattern of KEY_PATTERNS) {
      for (const match of code.matchAll(pattern)) {
        const key = match[2].replace(/\\(.)/g, '$1')
        if (!keys.has(key)) keys.set(key, file)
      }
    }
  }
  return keys
}

const baseKey = (key: string) => key.replace(PLURAL_SUFFIX, '')
const hasKey = (dict: Record<string, string>, key: string) =>
  key in dict || `${key}_other` in dict
const placeholders = (value: string) =>
  [...value.matchAll(/\{\{\s*(\w+)\s*\}\}/g)].map((m) => m[1]).sort()

describe('locales', () => {
  const used = usedKeys()

  it('finds translation keys in the sources', () => {
    expect(used.size).toBeGreaterThan(50)
  })

  it.each(Object.keys(LOCALES))('%s has every key used in code', (lng) => {
    const missing = [...used]
      .filter(([key]) => !hasKey(LOCALES[lng], key))
      .map(([key, file]) => `${key}  (${file})`)
    expect(missing).toEqual([])
  })

  it.each(Object.keys(LOCALES))('%s has no unused keys', (lng) => {
    const unused = Object.keys(LOCALES[lng]).filter(
      (key) => !used.has(baseKey(key))
    )
    expect(unused).toEqual([])
  })

  it('defines each key in only one area file per language', () => {
    const seen = new Map<string, string>()
    const duplicates: string[] = []
    for (const [path, messages] of Object.entries(localeFiles)) {
      const lng = path.split('/')[2]
      for (const key of Object.keys(messages)) {
        const other = seen.get(`${lng}:${key}`)
        if (other) duplicates.push(`${key}  (${other}, ${path})`)
        else seen.set(`${lng}:${key}`, path)
      }
    }
    expect(duplicates).toEqual([])
  })

  it('zh and en split keys into the same area files', () => {
    const areaOf = (lng: string) =>
      Object.entries(localeFiles)
        .filter(([path]) => path.split('/')[2] === lng)
        .flatMap(([path, messages]) =>
          Object.keys(messages).map(
            (key) => `${path.split('/')[3]}: ${baseKey(key)}`
          )
        )
    expect(new Set(areaOf('zh'))).toEqual(new Set(areaOf('en')))
  })

  it('zh and en define the same keys', () => {
    const enKeys = new Set(Object.keys(LOCALES.en).map(baseKey))
    const zhKeys = new Set(Object.keys(LOCALES.zh).map(baseKey))
    expect([...zhKeys].filter((k) => !enKeys.has(k))).toEqual([])
    expect([...enKeys].filter((k) => !zhKeys.has(k))).toEqual([])
  })

  // `pnpm i18n` writes keys in code-unit order; a hand edit that breaks it
  // fails here (fix with `pnpm i18n sort`).
  it('keeps every locale file sorted by key', () => {
    const unsorted = Object.entries(localeFiles)
      .filter(([, messages]) => {
        const keys = Object.keys(messages)
        return keys.some((key, i) => i > 0 && keys[i - 1] > key)
      })
      .map(([path]) => path)
    expect(unsorted).toEqual([])
  })

  it('translations keep the interpolation placeholders of their key', () => {
    const mismatched = Object.entries(LOCALES).flatMap(([lng, dict]) =>
      Object.entries(dict)
        .filter(
          ([key, value]) =>
            value.trim() === '' ||
            placeholders(value).join() !== placeholders(baseKey(key)).join()
        )
        .map(([key]) => `${lng}: ${key}`)
    )
    expect(mismatched).toEqual([])
  })
})
