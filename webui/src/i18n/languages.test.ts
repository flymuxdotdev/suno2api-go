import { enUS, zhCN } from 'date-fns/locale'
import { describe, expect, it } from 'vitest'
import { dateLocale, htmlLang } from './languages'

describe('languages', () => {
  it('maps each UI language to its date-fns locale', () => {
    expect(dateLocale('zh')).toBe(zhCN)
    expect(dateLocale('en')).toBe(enUS)
  })

  it('falls back to the default language for an unknown or missing code', () => {
    expect(dateLocale('fr')).toBe(zhCN)
    expect(dateLocale(undefined)).toBe(zhCN)
  })

  it('gives <html lang> a BCP 47 tag', () => {
    expect(htmlLang('zh')).toBe('zh-CN')
    expect(htmlLang('en')).toBe('en')
  })
})
