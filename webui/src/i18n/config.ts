import i18n, { type i18n as I18nInstance, type InitOptions } from 'i18next'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'
import { DEFAULT_LANGUAGE, LANGUAGES, htmlLang } from './languages'
import { resources } from './resources'

export const LANGUAGE_STORAGE_KEY = 'i18nextLng'

// Keys are the English source strings ("natural language keys"), so both
// separators are disabled: a key such as "Please enter your email." must not
// be split into a nested path on '.' or into a namespace on ':'.
function createI18nOptions(): InitOptions {
  return {
    resources,
    fallbackLng: DEFAULT_LANGUAGE,
    supportedLngs: LANGUAGES.map((l) => l.code),
    load: 'languageOnly',
    nsSeparator: false,
    keySeparator: false,
    interpolation: {
      // React already escapes rendered strings.
      escapeValue: false,
    },
    detection: {
      // Prefer an explicit choice persisted by LanguageSwitcher; otherwise
      // follow the browser language (zh* -> zh, en* -> en) and fall back to en.
      // Auto-detected languages are never cached so users who have not
      // explicitly switched continue following browser language changes.
      order: ['localStorage', 'navigator'],
      lookupLocalStorage: LANGUAGE_STORAGE_KEY,
      caches: [],
      convertDetectedLanguage: (lng) => lng.split(/[-_]/)[0].toLowerCase(),
    },
  }
}

function syncHtmlLang(lng: string | undefined) {
  if (typeof document !== 'undefined' && lng) {
    document.documentElement.lang = htmlLang(lng)
  }
}

export function initI18n(instance: I18nInstance): I18nInstance {
  void instance.use(LanguageDetector).init(createI18nOptions())
  syncHtmlLang(instance.resolvedLanguage)
  instance.on('languageChanged', () => syncHtmlLang(instance.resolvedLanguage))
  return instance
}

i18n.use(initReactI18next)
initI18n(i18n)

export default i18n
