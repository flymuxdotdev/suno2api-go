import i18n from 'i18next'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'
import { DEFAULT_LANGUAGE, LANGUAGES, htmlLang } from './languages'
import { resources } from './resources'

// Keys are the English source strings ("natural language keys"), so both
// separators are disabled: a key such as "Please enter your email." must not
// be split into a nested path on '.' or into a namespace on ':'.
i18n
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    resources,
    fallbackLng: DEFAULT_LANGUAGE,
    supportedLngs: LANGUAGES.map((l) => l.code),
    load: 'currentOnly',
    nsSeparator: false,
    keySeparator: false,
    interpolation: {
      // React already escapes rendered strings.
      escapeValue: false,
    },
    detection: {
      // Only an explicit choice (persisted by the language switcher) wins;
      // the browser language is deliberately ignored so the default is zh.
      order: ['localStorage'],
      lookupLocalStorage: 'i18nextLng',
      caches: ['localStorage'],
    },
  })

function syncHtmlLang(lng: string | undefined) {
  if (typeof document !== 'undefined' && lng) {
    document.documentElement.lang = htmlLang(lng)
  }
}

syncHtmlLang(i18n.resolvedLanguage)
i18n.on('languageChanged', syncHtmlLang)

export default i18n
