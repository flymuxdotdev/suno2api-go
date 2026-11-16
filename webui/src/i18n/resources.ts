import { LANGUAGES } from './languages'

// Each language is split by area: locales/<lng>/<area>.json, a flat map from
// key (the English source string) to translation. A key lives in exactly one
// area file; shared strings go in common.json.
export const localeFiles = import.meta.glob<Record<string, string>>(
  './locales/*/*.json',
  { eager: true, import: 'default' }
)

function bundle(lng: string): Record<string, string> {
  const prefix = `./locales/${lng}/`
  return Object.assign(
    {},
    ...Object.entries(localeFiles)
      .filter(([path]) => path.startsWith(prefix))
      .map(([, messages]) => messages)
  )
}

export const resources = Object.fromEntries(
  LANGUAGES.map(({ code }) => [code, { translation: bundle(code) }])
)
