import i18n from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { LANGUAGE_STORAGE_KEY, initI18n } from './config'

function mockNavigatorLanguages(languages: readonly string[]) {
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(languages)
  vi.spyOn(navigator, 'language', 'get').mockReturnValue(languages[0] ?? '')
}

describe('i18n language detection', () => {
  const initialHtmlLang = document.documentElement.lang

  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    document.documentElement.lang = initialHtmlLang
  })

  it.each([
    { browser: ['zh-CN', 'en-US'], expected: 'zh', htmlLang: 'zh-CN' },
    { browser: ['zh-TW'], expected: 'zh', htmlLang: 'zh-CN' },
    { browser: ['zh-Hans-CN'], expected: 'zh', htmlLang: 'zh-CN' },
    { browser: ['en-US', 'en'], expected: 'en', htmlLang: 'en' },
    { browser: ['en-GB'], expected: 'en', htmlLang: 'en' },
    { browser: ['ja-JP', 'ja'], expected: 'en', htmlLang: 'en' },
    { browser: ['fr-FR', 'fr'], expected: 'en', htmlLang: 'en' },
  ])(
    'resolves $browser without cached preference to $expected without writing localStorage',
    ({ browser, expected, htmlLang }) => {
      mockNavigatorLanguages(browser)

      const instance = initI18n(i18n.createInstance())

      expect(instance.resolvedLanguage).toBe(expected)
      expect(document.documentElement.lang).toBe(htmlLang)
      expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull()
    }
  )

  it('follows subsequent browser language changes when no preference is stored', () => {
    mockNavigatorLanguages(['en-US'])
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('en')
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull()

    mockNavigatorLanguages(['zh-CN'])
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('zh')
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull()
  })

  it('does not write to localStorage on programmatic changeLanguage calls', async () => {
    mockNavigatorLanguages(['en-US'])
    const instance = initI18n(i18n.createInstance())

    await instance.changeLanguage('zh')

    expect(instance.resolvedLanguage).toBe('zh')
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull()
  })

  it('prefers persisted localStorage choice over the browser language', () => {
    mockNavigatorLanguages(['en-US'])
    localStorage.setItem(LANGUAGE_STORAGE_KEY, 'zh')
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('zh')

    mockNavigatorLanguages(['zh-CN'])
    localStorage.setItem(LANGUAGE_STORAGE_KEY, 'en')
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('en')
  })
})
