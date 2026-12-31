// The i18n sync, as a pure function: the CLI (scripts/i18n-sync.mjs) runs it
// on the files and writes the result; src/i18n/locales.test.ts runs it in
// memory and fails when the committed files differ, so every locale change
// is visible and reviewed as a diff.
//
// Model (the same as Flymux's console): one file per language,
// locales/<lang>.json = {"translation": {"<English key>": "<text>"}}.
//
// - The keys come from the code: every literal t('…'), i18n.t('…'),
//   msg('…') and i18nKey='…'. The base language (en) gets each new key with
//   the key itself as its text; keys the code no longer uses move to
//   _extras/<lang>.extras.json instead of being deleted, and come back from
//   there if the code uses them again.
// - Every other language gets the base keys in the base order. A missing
//   key is filled with the English text, so the UI shows English until it is
//   translated, and is listed in _reports/<lang>.untranslated.json with every
//   other value still equal to the English one.
// - _reports/_sync-report.json counts keys, extra keys and untranslated
//   values per language. Running the sync twice changes nothing.
// - Keys are sorted (code-unit order) so diffs stay small and stable.
// - Plurals: a key is plural when en.json spells it per category
//   ("{{count}} roles_one", "_other"; add those by hand for a new plural).
//   Every language then stores it once per plural category of its own
//   (Intl.PluralRules); one with a single category (zh) keeps the bare key.

const BASE = 'en'

// Values that are the same in every language: product names, codes, units.
// Matching ones are not reported as untranslated.
const SAME_IN_EVERY_LANGUAGE = [
  /^Suno2API$/,
  /^SiliconFlow$/, // brand
  /^[A-Z0-9][A-Z0-9 ._/-]*$/, // TOTP, 2FA, ID, API
  /^[a-z]+:[a-z]+$/, // permission codes
  /^https?:\/\//,
  /^\S+@\S+\.\S+$/,
  /^[\W\d_]*$/, // no letters
]

const KEY_PATTERNS = [
  /\b(?:t|msg)\(\s*(['"])((?:\\.|(?!\1)[^\\])*)\1/g,
  /\bi18nKey=(['"])((?:\\.|(?!\1)[^\\])*)\1/g,
]

const PLURAL_SUFFIX = /_(zero|one|two|few|many|other)$/

/** Keys used in code: Map(key → first file using it). */
function usedKeys(sources) {
  const keys = new Map()
  for (const file of Object.keys(sources).sort()) {
    for (const pattern of KEY_PATTERNS) {
      for (const match of sources[file].matchAll(pattern)) {
        const key = match[2].replace(/\\(.)/g, '$1')
        if (!keys.has(key)) keys.set(key, file)
      }
    }
  }
  return keys
}

export const baseKey = (key) => key.replace(PLURAL_SUFFIX, '')
/** The stored keys for one used key in one language. */
function formsOf(key, lang, plurals) {
  if (!plurals.has(key)) return [key]
  const categories = new Intl.PluralRules(lang).resolvedOptions().pluralCategories
  if (categories.length === 1) return [key]
  return categories.map((c) => `${key}_${c}`)
}

const sortKeys = (dict) =>
  Object.fromEntries(Object.keys(dict).sort().map((k) => [k, dict[k]]))

function isSameEverywhere(value) {
  const s = value.trim()
  return SAME_IN_EVERY_LANGUAGE.some((re) => re.test(s))
}

/**
 * sources: { path: code }; locales and extras: { lang: { key: text } }.
 * Returns { locales, extras, reports } in their committed shape.
 */
export function sync({ sources, locales, extras = {} }) {
  if (!locales[BASE]) throw new Error(`no ${BASE} locale`)
  const used = usedKeys(sources)
  const langs = Object.keys(locales).sort((a, b) =>
    a === BASE ? -1 : b === BASE ? 1 : a.localeCompare(b)
  )
  const out = { locales: {}, extras: {}, reports: { untranslated: {} } }
  const summary = { base: `${BASE}.json`, locales: {} }

  // The base: the code's keys, texts kept, new ones defaulting to the key.
  const base = {}
  const baseOld = { ...extras[BASE], ...locales[BASE] }
  const plurals = new Set(
    Object.keys(baseOld)
      .filter((k) => PLURAL_SUFFIX.test(k))
      .map(baseKey)
  )
  for (const key of used.keys()) {
    for (const form of formsOf(key, BASE, plurals)) {
      base[form] = form in baseOld ? baseOld[form] : key
    }
  }

  for (const lang of langs) {
    const current = locales[lang]
    const stash = extras[lang] ?? {}
    const dict = {}
    const extra = {}
    const untranslated = {}

    for (const key of used.keys()) {
      for (const form of formsOf(key, lang, plurals)) {
        // A form as the base stores it, for the English text to fall back to.
        const english = base[form] ?? base[`${key}_other`] ?? base[key] ?? key
        let text = current[form] ?? stash[form]
        // A single-form language may still have the plural spelled _other.
        if (text === undefined && form === key) text = current[`${key}_other`]
        if (text === undefined || text.trim() === '') text = english
        dict[form] = text
        if (lang !== BASE && text === english && !isSameEverywhere(english)) {
          untranslated[form] = text
        }
      }
    }
    // Whatever the code no longer uses is kept aside, not deleted.
    const kept = new Set(Object.keys(dict))
    for (const [key, text] of Object.entries({ ...stash, ...current })) {
      const replacedSpelling = lang !== BASE && key === `${baseKey(key)}_other` && kept.has(baseKey(key))
      if (!kept.has(key) && !replacedSpelling) extra[key] = text
    }

    out.locales[lang] = sortKeys(dict)
    if (Object.keys(extra).length) out.extras[lang] = sortKeys(extra)
    if (Object.keys(untranslated).length) out.reports.untranslated[lang] = sortKeys(untranslated)
    summary.locales[lang] = {
      file: `${lang}.json`,
      keys: Object.keys(dict).length,
      extrasCount: Object.keys(extra).length,
      untranslatedCount: Object.keys(untranslated).length,
    }
  }
  out.reports.summary = summary
  return out
}

/** The committed text of a JSON file. */
export const stringify = (value) => `${JSON.stringify(value, null, 2)}\n`

/** The committed text of a locale file. */
export const localeFile = (dict) => stringify({ translation: dict })
