import { describe, expect, it } from 'vitest'
// The sync itself, so the test and `pnpm i18n:sync` cannot disagree.
import {
  baseKey,
  localeFile,
  stringify,
  sync,
} from '../../scripts/i18n-sync-core.mjs'
import { LANGUAGES } from './languages'

// The same sources scripts/i18n-sync.mjs reads.
const sources = import.meta.glob<string>(
  [
    '/src/**/*.{ts,tsx}',
    '!/src/**/*.test.{ts,tsx}',
    '!/src/components/ui/**',
    '!/src/routeTree.gen.ts',
  ],
  { query: '?raw', import: 'default', eager: true }
)
const committed = import.meta.glob<string>(
  [
    '/src/i18n/locales/*.json',
    '/src/i18n/locales/_extras/*.json',
    '/src/i18n/locales/_reports/*.json',
  ],
  { query: '?raw', import: 'default', eager: true }
)

const read = (path: string) =>
  committed[path] === undefined ? undefined : JSON.parse(committed[path])
const langs = LANGUAGES.map((l) => l.code)
const locales = Object.fromEntries(
  langs.map((lang) => [
    lang,
    read(`/src/i18n/locales/${lang}.json`).translation,
  ])
)
const extras = Object.fromEntries(
  langs.map((lang) => [
    lang,
    read(`/src/i18n/locales/_extras/${lang}.extras.json`) ?? {},
  ])
)
const result = sync({ sources, locales, extras })

// What the committed files would be after `pnpm i18n:sync`.
function expectedFiles() {
  const files: Record<string, string> = {}
  for (const lang of langs) {
    files[`/src/i18n/locales/${lang}.json`] = localeFile(result.locales[lang])
    if (result.extras[lang]) {
      files[`/src/i18n/locales/_extras/${lang}.extras.json`] = stringify(
        result.extras[lang]
      )
    }
    if (result.reports.untranslated[lang]) {
      files[`/src/i18n/locales/_reports/${lang}.untranslated.json`] = stringify(
        result.reports.untranslated[lang]
      )
    }
  }
  files['/src/i18n/locales/_reports/_sync-report.json'] = stringify(
    result.reports.summary
  )
  return files
}

const placeholders = (value: string) =>
  [...value.matchAll(/\{\{\s*(\w+)\s*\}\}/g)].map((m) => m[1]).sort()

describe('locales', () => {
  it('finds translation keys in the sources', () => {
    expect(Object.keys(result.locales.en).length).toBeGreaterThan(50)
  })

  // Every locale change goes through the sync, so it shows in review as a
  // diff of these files. Fix a failure with `pnpm i18n:sync` and commit.
  it('committed locale files, extras and reports match `pnpm i18n:sync`', () => {
    expect(committed).toEqual(expectedFiles())
  })

  it('translations keep the interpolation placeholders of their key', () => {
    const mismatched = langs.flatMap((lang) =>
      Object.entries(locales[lang] as Record<string, string>)
        .filter(
          ([key, value]) =>
            placeholders(value).join() !== placeholders(baseKey(key)).join()
        )
        .map(([key]) => `${lang}: ${key}`)
    )
    expect(mismatched).toEqual([])
  })
})
