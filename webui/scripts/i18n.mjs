#!/usr/bin/env node
// Writes the locale files: src/i18n/locales/{zh,en}/<area>.json. Edit them
// only through this script, so both languages change together and every file
// stays sorted (locales.test.ts checks the order).
//
//   pnpm i18n set <area> [file]   keys from the file, or stdin:
//                                 {"English key": {"zh": "中文", "en": "..."}}
//                                 ("en" defaults to the key itself; plural
//                                 keys "X_one" / "X_other" need "en", and zh
//                                 takes only "X" or "X_other")
//   pnpm i18n remove <key>...     from whichever area holds it, both languages,
//                                 with its _one / _other plural forms
//   pnpm i18n sort                rewrite every file in canonical order
//   pnpm i18n new <area>          create an empty area in both languages
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const LOCALES = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '../src/i18n/locales'
)
const LANGS = ['zh', 'en']
const PLURAL_SUFFIX = /_(zero|one|two|few|many|other)$/

const fail = (message) => {
  console.error(`i18n: ${message}`)
  process.exit(1)
}

const file = (lng, area) => path.join(LOCALES, lng, `${area}.json`)
const read = (lng, area) => JSON.parse(fs.readFileSync(file(lng, area), 'utf8'))
// Code-unit order: the same in Node and in the browser test, unlike
// localeCompare.
const byKey = ([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)
const write = (lng, area, dict) =>
  fs.writeFileSync(
    file(lng, area),
    JSON.stringify(Object.fromEntries(Object.entries(dict).sort(byKey)), null, 2) +
      '\n'
  )
const areas = () =>
  fs
    .readdirSync(path.join(LOCALES, 'en'))
    .filter((name) => name.endsWith('.json'))
    .map((name) => name.slice(0, -'.json'.length))
const placeholders = (text) =>
  [...text.matchAll(/\{\{\s*(\w+)\s*\}\}/g)].map((m) => m[1]).sort().join()

function set(area, source) {
  if (!areas().includes(area)) {
    fail(`unknown area "${area}"; areas: ${areas().join(', ')}`)
  }
  const entries = Object.entries(JSON.parse(source))
  if (entries.length === 0) fail('no keys given')

  // Check everything before writing anything, so a bad entry changes no file.
  for (const [key] of entries) {
    const other = areas().find((a) => a !== area && key in read('en', a))
    if (other) fail(`"${key}" already lives in ${other}.json; set it there`)
  }
  const updated = Object.fromEntries(
    LANGS.map((lng) => {
      const dict = read(lng, area)
      for (const [key, values] of entries) {
        const form = PLURAL_SUFFIX.exec(key)?.[1]
        // Chinese has one plural form: zh takes the bare key or `_other`.
        if (lng === 'zh' && form && form !== 'other') continue
        // A plural form needs its English spelled out; a plain key is its own.
        const value = values[lng] ?? (lng === 'en' && !form ? key : undefined)
        if (typeof value !== 'string' || value.trim() === '') {
          fail(`"${key}" needs a ${lng} translation`)
        }
        if (placeholders(value) !== placeholders(key.replace(PLURAL_SUFFIX, ''))) {
          fail(`${lng} "${value}" must keep the {{placeholders}} of "${key}"`)
        }
        dict[key] = value
      }
      return [lng, dict]
    })
  )
  for (const lng of LANGS) write(lng, area, updated[lng])
  console.log(`i18n: ${area}.json: set ${entries.length} key(s) in zh and en`)
}

function remove(keys) {
  if (keys.length === 0) fail('no keys given')
  const forms = (key) => [key, `${key}_one`, `${key}_other`]
  const found = new Set()
  for (const area of areas()) {
    for (const lng of LANGS) {
      const dict = read(lng, area)
      const before = Object.keys(dict).length
      for (const key of keys) {
        for (const form of forms(key)) {
          if (form in dict) {
            delete dict[form]
            found.add(key)
          }
        }
      }
      if (Object.keys(dict).length !== before) write(lng, area, dict)
    }
  }
  const missing = keys.filter((key) => !found.has(key))
  console.log(`i18n: removed ${found.size} key(s)`)
  if (missing.length) fail(`not found: ${missing.join(', ')}`)
}

function create(area) {
  if (!/^[a-z][a-z-]*$/.test(area ?? '')) {
    fail('usage: pnpm i18n new <area>  (lowercase letters and dashes)')
  }
  if (areas().includes(area)) fail(`area "${area}" already exists`)
  for (const lng of LANGS) write(lng, area, {})
  console.log(`i18n: created ${area}.json in zh and en`)
}

function sort() {
  for (const area of areas()) {
    for (const lng of LANGS) write(lng, area, read(lng, area))
  }
  console.log('i18n: sorted every locale file')
}

const [command, ...args] = process.argv.slice(2)
if (command === 'set') {
  const [area, source] = args
  if (!area) fail('usage: pnpm i18n set <area> [file]')
  set(area, fs.readFileSync(source ?? 0, 'utf8'))
} else if (command === 'remove') {
  remove(args)
} else if (command === 'sort') {
  sort()
} else if (command === 'new') {
  create(args[0])
} else {
  fail('usage: pnpm i18n set <area> [file] | remove <key>... | sort | new <area>')
}
