#!/usr/bin/env node
// `pnpm i18n:sync`: brings src/i18n/locales in line with the code. See
// i18n-sync-core.mjs for what it does; this file only reads and writes.
// Commit everything it changes, reports included.

import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { localeFile, stringify, sync } from './i18n-sync-core.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const src = path.join(root, 'src')
const localesDir = path.join(src, 'i18n', 'locales')
const extrasDir = path.join(localesDir, '_extras')
const reportsDir = path.join(localesDir, '_reports')

// The same files src/i18n/locales.test.ts scans (import.meta.glob there).
function isSource(rel) {
  return (
    /\.(ts|tsx)$/.test(rel) &&
    !/\.test\.(ts|tsx)$/.test(rel) &&
    !rel.startsWith('components/ui/') &&
    rel !== 'routeTree.gen.ts'
  )
}

async function readSources() {
  const sources = {}
  for (const entry of await fs.readdir(src, { recursive: true })) {
    const rel = entry.split(path.sep).join('/')
    if (isSource(rel)) {
      sources[`/src/${rel}`] = await fs.readFile(path.join(src, entry), 'utf8')
    }
  }
  return sources
}

async function readJSON(file) {
  try {
    return JSON.parse(await fs.readFile(file, 'utf8'))
  } catch (err) {
    if (err.code === 'ENOENT') return undefined
    throw err
  }
}

async function writeIfChanged(file, text) {
  const old = await fs.readFile(file, 'utf8').catch(() => undefined)
  if (old === text) return false
  await fs.mkdir(path.dirname(file), { recursive: true })
  await fs.writeFile(file, text)
  return true
}

async function removeIfPresent(file) {
  try {
    await fs.rm(file)
    return true
  } catch (err) {
    if (err.code === 'ENOENT') return false
    throw err
  }
}

const langs = (await fs.readdir(localesDir))
  .filter((f) => f.endsWith('.json'))
  .map((f) => f.slice(0, -'.json'.length))

const locales = {}
const extras = {}
for (const lang of langs) {
  locales[lang] = (await readJSON(path.join(localesDir, `${lang}.json`))).translation ?? {}
  extras[lang] = (await readJSON(path.join(extrasDir, `${lang}.extras.json`))) ?? {}
}

const result = sync({ sources: await readSources(), locales, extras })

const changed = []
const note = (did, file) => did && changed.push(path.relative(root, file))
for (const lang of langs) {
  const file = path.join(localesDir, `${lang}.json`)
  note(await writeIfChanged(file, localeFile(result.locales[lang])), file)

  const extrasFile = path.join(extrasDir, `${lang}.extras.json`)
  note(
    result.extras[lang]
      ? await writeIfChanged(extrasFile, stringify(result.extras[lang]))
      : await removeIfPresent(extrasFile),
    extrasFile
  )

  const reportFile = path.join(reportsDir, `${lang}.untranslated.json`)
  note(
    result.reports.untranslated[lang]
      ? await writeIfChanged(reportFile, stringify(result.reports.untranslated[lang]))
      : await removeIfPresent(reportFile),
    reportFile
  )
}
const summaryFile = path.join(reportsDir, '_sync-report.json')
note(await writeIfChanged(summaryFile, stringify(result.reports.summary)), summaryFile)

for (const [lang, s] of Object.entries(result.reports.summary.locales)) {
  console.log(`${lang}: ${s.keys} keys, ${s.untranslatedCount} untranslated, ${s.extrasCount} kept in _extras`)
}
console.log(changed.length ? `updated:\n  ${changed.join('\n  ')}` : 'already in sync')
