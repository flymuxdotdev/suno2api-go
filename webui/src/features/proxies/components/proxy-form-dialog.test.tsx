import { QueryClient } from '@tanstack/react-query'
import { PROXY_SPONSOR_INQUIRY } from '@/config/sponsors'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { ProxyFormDialog } from './proxy-form-dialog'

describe('ProxyFormDialog sponsor slot', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
  })

  it('renders a minimal partner inquiry link without Sponsored badge when PROXY_SPONSORS is empty', async () => {
    await page.viewport(1280, 800)
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const screen = await render(
      withQueryClient(
        <ProxyFormDialog target='create' proxies={[]} onClose={vi.fn()} />,
        qc
      )
    )

    // Empty state must NOT show a Sponsored badge or rel="sponsored".
    await expect.element(screen.getByText('Sponsored')).not.toBeInTheDocument()
    const partnerLink = screen.getByRole('link', {
      name: /Proxy provider\? Partner with us/i,
    })
    await expect
      .element(partnerLink)
      .toHaveAttribute('href', PROXY_SPONSOR_INQUIRY.url)
    await expect
      .element(partnerLink)
      .toHaveAttribute('rel', 'noopener noreferrer')

    // Quick add tab renders the partner link below #proxy-lines without overflow in dark theme.
    await userEvent.click(screen.getByRole('tab', { name: /Quick add/i }))
    await expect.element(screen.getByLabelText(/Proxy list/i)).toBeVisible()
    await expect.element(screen.getByText('Sponsored')).not.toBeInTheDocument()

    document.documentElement.classList.add('dark')
    const dialog = document.querySelector('[role="dialog"]') as HTMLElement
    expect(dialog.scrollWidth).toBeLessThanOrEqual(dialog.clientWidth + 2)
  })
})
