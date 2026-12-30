import { QueryClient } from '@tanstack/react-query'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { OFFICIAL_CLOUD_FALLBACK } from '@/config/sponsors'
import { ImportAccountDialog } from './import-account-dialog'

vi.mock('@/features/groups/api', () => ({
  useGroupOptions: () => [],
}))

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  useProxies: () => [],
}))

describe('ImportAccountDialog (v0 API Key upstream)', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
  })

  it('switches to API Key upstream, keeps key when baseUrl was empty, clears key when switching hosts, keeps priority 0, and shows Test connectivity', async () => {
    await page.viewport(1280, 800)
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const screen = await render(
      withQueryClient(<ImportAccountDialog open onClose={vi.fn()} />, qc)
    )

    const v0Tab = screen.getByRole('tab', { name: /API Key upstream/i })
    await userEvent.click(v0Tab)

    const getKeyLink = screen.getByRole('link', { name: /Get API Key/i })
    await expect
      .element(getKeyLink)
      .toHaveAttribute('href', OFFICIAL_CLOUD_FALLBACK.registerUrl)
    await expect
      .element(getKeyLink)
      .toHaveAttribute('rel', 'noopener noreferrer')

    // Button for /v0 should say "Test connectivity" rather than "Fetch latest models".
    await expect
      .element(screen.getByRole('button', { name: /Test connectivity/i }))
      .toBeVisible()

    const baseUrlInput = screen.getByLabelText(/Base URL/i)
    const apiKeyInput = screen.getByLabelText(/API Key/i)
    const prefillBtn = screen.getByRole('button', {
      name: /Prefill HUM Music Cloud/i,
    })

    // 1. User pastes key first (while baseUrl is empty) then clicks HUM preset -> key is preserved!
    await userEvent.fill(apiKeyInput, 'hum_my_key_first')
    await userEvent.click(prefillBtn)
    await expect
      .element(baseUrlInput)
      .toHaveValue(OFFICIAL_CLOUD_FALLBACK.baseUrl)
    await expect.element(apiKeyInput).toHaveValue('hum_my_key_first')
    await expect.element(screen.getByLabelText(/Priority/i)).toHaveValue(0)

    // 2. User switches to a custom baseUrl with a custom key, then clicks HUM preset -> custom key is cleared!
    await userEvent.clear(baseUrlInput)
    await userEvent.fill(baseUrlInput, 'https://custom.example.com')
    await userEvent.clear(apiKeyInput)
    await userEvent.fill(apiKeyInput, 'sk-custom-secret')
    await userEvent.click(prefillBtn)
    await expect
      .element(baseUrlInput)
      .toHaveValue(OFFICIAL_CLOUD_FALLBACK.baseUrl)
    await expect.element(apiKeyInput).toHaveValue('')
    await expect.element(screen.getByLabelText(/Priority/i)).toHaveValue(0)

    // Verify no horizontal overflow in light and dark themes.
    for (const dark of [false, true]) {
      document.documentElement.classList.toggle('dark', dark)
      const dialog = document.querySelector('[role="dialog"]') as HTMLElement
      expect(dialog).not.toBeNull()
      expect(dialog.scrollWidth).toBeLessThanOrEqual(dialog.clientWidth + 2)
    }
  })
})
