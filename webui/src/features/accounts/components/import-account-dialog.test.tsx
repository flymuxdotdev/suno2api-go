import { QueryClient } from '@tanstack/react-query'
import i18n from '@/i18n/config'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { ImportAccountDialog } from './import-account-dialog'

vi.mock('@/features/groups/api', () => ({
  useGroupOptions: () => [],
}))

const importAccount = vi.hoisted(() => vi.fn())
const probeSunoAccountModels = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (original) => ({
  ...(await original<typeof import('@/client/sdk.gen')>()),
  probeSunoAccountModels,
}))

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  useProxies: () => [],
  useImportAccount: () => ({ mutate: importAccount }),
}))

describe('ImportAccountDialog (v0 API Key account)', () => {
  afterEach(async () => {
    await i18n.changeLanguage('en')
    document.documentElement.classList.remove('dark')
  })

  it.each([
    [
      'en',
      'OAuth Account Suno web Cookie session',
      'API Key Account Suno2API compatible',
    ],
    [
      'zh',
      'OAuth 账号 Suno 网页 Cookie 会话',
      'API Key 账号 Suno2API 兼容协议',
    ],
  ])(
    'keeps %s tabs aligned and keyboard accessible in both themes',
    async (lang, oauthLabel, keyLabel) => {
      await i18n.changeLanguage(lang)
      const screen = await render(
        withQueryClient(<ImportAccountDialog open onClose={vi.fn()} />)
      )
      const oauth = screen.getByRole('tab', { name: oauthLabel })
      const apiKeyTab = screen.getByRole('tab', { name: keyLabel })
      await oauth.click()
      await userEvent.keyboard('{ArrowRight}')
      await expect.element(apiKeyTab).toHaveFocus()
      await expect.element(apiKeyTab).toHaveAttribute('aria-selected', 'true')
      await expect
        .element(screen.getByRole('tabpanel', { name: keyLabel }))
        .toBeVisible()
      await document.fonts.ready
      for (const width of [1280, 500, 390, 360]) {
        await page.viewport(width, 800)
        for (const dark of [false, true]) {
          document.documentElement.classList.toggle('dark', dark)
          const left = oauth.element().getBoundingClientRect()
          const right = apiKeyTab.element().getBoundingClientRect()
          const field = document
            .getElementById('import-base-url')!
            .getBoundingClientRect()
          const whitelist = screen
            .getByTestId('import-mode-whitelist')
            .element()
            .getBoundingClientRect()
          const mapping = screen
            .getByTestId('import-mode-mapping')
            .element()
            .getBoundingClientRect()
          expect(left.left).toBeCloseTo(whitelist.left, 1)
          expect(right.right).toBeCloseTo(mapping.right, 1)
          expect(left.width).toBeCloseTo(right.width, 1)
          expect(left.left).toBeCloseTo(field.left, 1)
          expect(right.right).toBeCloseTo(field.right, 1)
          for (const tab of [oauth.element(), apiKeyTab.element()]) {
            expect(tab.clientHeight).toBeGreaterThanOrEqual(52)
            expect(tab.clientHeight).toBeLessThanOrEqual(58)
            expect(tab.scrollWidth).toBeLessThanOrEqual(tab.clientWidth)
            expect(tab.scrollHeight).toBeLessThanOrEqual(tab.clientHeight)
          }
        }
      }
      await userEvent.keyboard('{ArrowLeft}')
      await expect.element(oauth).toHaveAttribute('aria-selected', 'true')
    }
  )

  it('opens a blank compatible upstream form and validates the key', async () => {
    await page.viewport(1280, 800)
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const screen = await render(
      withQueryClient(<ImportAccountDialog open onClose={vi.fn()} />, qc)
    )

    const v0Tab = screen.getByRole('tab', {
      name: 'API Key Account Suno2API compatible',
    })
    await userEvent.click(v0Tab)

    expect(document.querySelector('[role="dialog"]')?.textContent).not.toMatch(
      /prefill|managed cloud/i
    )
    const link = screen.getByRole('link', {
      name: 'Need a compatible upstream?',
    })
    await expect
      .element(link)
      .toHaveAttribute(
        'href',
        'https://suno2api.com/docs/account-pool-and-fallback'
      )
    await expect.element(link).toHaveAttribute('rel', 'noopener noreferrer')
    await expect.element(link).toHaveAttribute('target', '_blank')
    expect(link.element().previousElementSibling).toBe(
      document.querySelector('label[for="import-base-url"]')
    )
    const name = screen.getByLabelText(/Name \(for display\)/)
    const url = screen.getByLabelText(/Base URL/)
    const key = screen.getByLabelText(/^API Key\s*\*?$/)
    for (const field of [name, url, key])
      await expect.element(field).toHaveValue('')
    await expect
      .element(name)
      .toHaveAttribute('placeholder', 'My Suno2API upstream')
    await expect
      .element(url)
      .toHaveAttribute('placeholder', 'https://your-suno2api-host.com')
    await expect.element(screen.getByLabelText(/Priority/i)).toHaveValue(0)
    await userEvent.fill(url, 'https://upstream.example.com')
    const submit = document.querySelector<HTMLButtonElement>(
      'button[type=submit]'
    )!
    const probe = screen.getByRole('button', { name: 'Fetch latest models' })
    await userEvent.fill(key, 'key with spaces')
    await expect.element(key).toHaveAttribute('aria-invalid', 'true')
    await expect
      .element(
        screen.getByText('API keys cannot contain spaces or line breaks.')
      )
      .toBeVisible()
    await expect.element(submit).toBeDisabled()
    await expect.element(probe).toBeDisabled()
    await userEvent.fill(key, '  valid-key  ')
    await expect.element(key).toHaveAttribute('aria-invalid', 'false')
    await expect.element(submit).toBeEnabled()
    await expect.element(probe).toBeEnabled()
    const models = [
      {
        name: 'custom',
        mv: 'custom-mv',
        label: 'Custom',
        description: '',
        isDefault: false,
      },
    ]
    probeSunoAccountModels.mockResolvedValueOnce({ data: { models } })
    await probe.click()
    await expect
      .element(screen.getByTestId('import-selected-model-custom-mv'))
      .toBeVisible()
    expect(probeSunoAccountModels.mock.calls[0][0].body.credentials).toEqual({
      authType: 'v0',
      v0BaseUrl: 'https://upstream.example.com',
      v0ApiKey: 'valid-key',
    })
    await expect
      .element(screen.getByRole('dialog'))
      .toHaveTextContent('Fetched 1 model')
    await userEvent.click(submit)
    expect(importAccount.mock.calls[0][0].models).toEqual(models)
    expect(importAccount).toHaveBeenCalledOnce()
    expect(importAccount.mock.calls[0][0].credentials).toEqual({
      type: 'v0',
      baseUrl: 'https://upstream.example.com',
      apiKey: 'valid-key',
    })

    // Verify no horizontal overflow in light and dark themes.
    for (const dark of [false, true]) {
      document.documentElement.classList.toggle('dark', dark)
      const dialog = document.querySelector('[role="dialog"]') as HTMLElement
      expect(dialog).not.toBeNull()
      expect(dialog.scrollWidth).toBeLessThanOrEqual(dialog.clientWidth + 2)
    }
  })

  it('links to the Chinese upstream guide in Chinese', async () => {
    await i18n.changeLanguage('zh')
    const screen = await render(
      withQueryClient(
        <ImportAccountDialog open initialAuthType='v0' onClose={vi.fn()} />
      )
    )
    await expect
      .element(screen.getByRole('link', { name: '还没有可用的兼容上游？' }))
      .toHaveAttribute(
        'href',
        'https://suno2api.com/zh/docs/account-pool-and-fallback'
      )
  })
})
