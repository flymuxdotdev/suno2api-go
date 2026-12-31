import i18n, { LANGUAGE_STORAGE_KEY, initI18n } from '@/i18n/config'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { LanguageSwitcher } from './language-switcher'

describe('LanguageSwitcher', () => {
  beforeEach(async () => {
    localStorage.clear()
    await i18n.changeLanguage('en')
  })

  afterEach(async () => {
    vi.restoreAllMocks()
    localStorage.clear()
    await i18n.changeLanguage('en')
  })

  it('persists explicit selection to localStorage and overrides browser language', async () => {
    vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['en-US'])
    vi.spyOn(navigator, 'language', 'get').mockReturnValue('en-US')

    const { getByRole } = await render(<LanguageSwitcher />)

    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull()

    await userEvent.click(getByRole('button', { name: 'Change language' }))
    await userEvent.click(getByRole('menuitem', { name: '简体中文' }))

    await vi.waitFor(() => expect(i18n.resolvedLanguage).toBe('zh'))
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe('zh')
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('zh')

    vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['zh-CN'])
    vi.spyOn(navigator, 'language', 'get').mockReturnValue('zh-CN')

    await userEvent.click(getByRole('button', { name: '切换语言' }))
    await userEvent.click(getByRole('menuitem', { name: 'English' }))

    await vi.waitFor(() => expect(i18n.resolvedLanguage).toBe('en'))
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe('en')
    expect(initI18n(i18n.createInstance()).resolvedLanguage).toBe('en')
  })
})
