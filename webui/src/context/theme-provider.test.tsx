import { clearCookies } from '@/test-utils/cookies'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { setCookie } from '@/lib/cookies'
import { ThemeProvider, useTheme } from './theme-provider'

function ThemeHarness() {
  const { theme, resolvedTheme, setTheme } = useTheme()
  return (
    <div>
      <span data-testid='theme'>{theme}</span>
      <span data-testid='resolved'>{resolvedTheme}</span>
      <button type='button' onClick={() => setTheme('dark')}>
        Dark
      </button>
      <button type='button' onClick={() => setTheme('light')}>
        Light
      </button>
      <button type='button' onClick={() => setTheme('system')}>
        System
      </button>
    </div>
  )
}

describe('ThemeProvider', () => {
  let meta: HTMLMetaElement

  beforeEach(() => {
    clearCookies()
    document.documentElement.classList.remove('light', 'dark')
    meta =
      document.querySelector<HTMLMetaElement>("meta[name='theme-color']") ??
      document.createElement('meta')
    meta.setAttribute('name', 'theme-color')
    if (!meta.parentElement) document.head.appendChild(meta)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    clearCookies()
    document.documentElement.classList.remove('light', 'dark')
  })

  it('syncs meta[name="theme-color"] with the Analog Warmth and Crisp Studio canvas tokens', async () => {
    const screen = await render(
      <ThemeProvider defaultTheme='light'>
        <ThemeHarness />
      </ThemeProvider>
    )

    expect(meta.getAttribute('content')).toBe('#eceef2')
    expect(document.documentElement.classList.contains('light')).toBe(true)

    await userEvent.click(screen.getByRole('button', { name: 'Dark' }))
    expect(meta.getAttribute('content')).toBe('#090908')
    expect(document.documentElement.classList.contains('dark')).toBe(true)

    await userEvent.click(screen.getByRole('button', { name: 'Light' }))
    expect(meta.getAttribute('content')).toBe('#eceef2')
    expect(document.documentElement.classList.contains('light')).toBe(true)
  })

  it('falls back to defaultTheme when the stored theme cookie is invalid', async () => {
    setCookie('vite-ui-theme', 'invalid theme value')

    const screen = await render(
      <ThemeProvider defaultTheme='light'>
        <ThemeHarness />
      </ThemeProvider>
    )

    await expect.element(screen.getByTestId('theme')).toHaveTextContent('light')
    await expect
      .element(screen.getByTestId('resolved'))
      .toHaveTextContent('light')
    expect(document.documentElement.classList.contains('light')).toBe(true)
    expect(meta.getAttribute('content')).toBe('#eceef2')
  })

  it('reacts to OS prefers-color-scheme changes when theme is system', async () => {
    const listeners = new Set<(event: MediaQueryListEvent) => void>()
    const mql = {
      matches: false,
      media: '(prefers-color-scheme: dark)',
      onchange: null,
      addEventListener: (_: string, cb: (e: MediaQueryListEvent) => void) => {
        listeners.add(cb)
      },
      removeEventListener: (
        _: string,
        cb: (e: MediaQueryListEvent) => void
      ) => {
        listeners.delete(cb)
      },
      dispatchEvent: () => true,
      addListener: () => {},
      removeListener: () => {},
    }
    vi.spyOn(window, 'matchMedia').mockReturnValue(
      mql as unknown as MediaQueryList
    )

    const screen = await render(
      <ThemeProvider defaultTheme='system'>
        <ThemeHarness />
      </ThemeProvider>
    )

    await expect
      .element(screen.getByTestId('resolved'))
      .toHaveTextContent('light')
    expect(meta.getAttribute('content')).toBe('#eceef2')

    mql.matches = true
    for (const cb of listeners) {
      cb({ matches: true } as MediaQueryListEvent)
    }

    await expect
      .element(screen.getByTestId('resolved'))
      .toHaveTextContent('dark')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(meta.getAttribute('content')).toBe('#090908')
  })
})
