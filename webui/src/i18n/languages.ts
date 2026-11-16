import { type Locale } from 'date-fns'
import { enUS, zhCN } from 'date-fns/locale'

export const LANGUAGES = [
  { code: 'zh', label: '简体中文', htmlLang: 'zh-CN', dateLocale: zhCN },
  { code: 'en', label: 'English', htmlLang: 'en', dateLocale: enUS },
] as const

type LanguageCode = (typeof LANGUAGES)[number]['code']

export const DEFAULT_LANGUAGE: LanguageCode = 'zh'

const language = (code: string | undefined) =>
  LANGUAGES.find((l) => l.code === code) ??
  LANGUAGES.find((l) => l.code === DEFAULT_LANGUAGE)!

/** BCP 47 tag for <html lang>, which affects fonts, hyphenation and a11y. */
export function htmlLang(code: string): string {
  return LANGUAGES.find((l) => l.code === code)?.htmlLang ?? code
}

/**
 * The date-fns locale for a UI language code (`i18n.resolvedLanguage`).
 * Language codes are not locales: always map through here rather than
 * comparing codes at the call site.
 */
export function dateLocale(code: string | undefined): Locale {
  return language(code).dateLocale
}
