import { LANGUAGES } from './languages'

// One file per language: locales/<lang>.json = {"translation": {...}}, keys
// the English source strings. `pnpm i18n:sync` maintains them.
const localeFiles = import.meta.glob<{
  translation: Record<string, string>
}>('./locales/*.json', { eager: true, import: 'default' })

export const resources = Object.fromEntries(
  LANGUAGES.map(({ code }) => [
    code,
    { translation: localeFiles[`./locales/${code}.json`]?.translation ?? {} },
  ])
)
