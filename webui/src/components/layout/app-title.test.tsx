import '@/styles/index.css'
import { clearCookies } from '@/test-utils/cookies'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { setCookie } from '@/lib/cookies'
import { LayoutProvider } from '@/context/layout-provider'
import { SidebarProvider } from '@/components/ui/sidebar'
import { AppTitle } from './app-title'

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    Link: ({
      children,
      to,
      ...rest
    }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
      children?: React.ReactNode
      to: string
    }) => (
      <a href={to} {...rest}>
        {children}
      </a>
    ),
  }
})

async function renderTitle() {
  return await render(
    <LayoutProvider>
      <SidebarProvider defaultOpen>
        <AppTitle />
      </SidebarProvider>
    </LayoutProvider>
  )
}

describe('AppTitle', () => {
  beforeEach(async () => {
    clearCookies()
    await page.viewport(1280, 800)
  })

  it('links home with the Suno2API brand mark, Unbounded wordmark, and PanelLeft collapse trigger', async () => {
    const screen = await renderTitle()
    const link = screen.getByRole('link', { name: 'Suno2API' })
    await expect.element(link).toHaveAttribute('href', '/')

    const mark = link.element().querySelector('img')
    expect(mark).not.toBeNull()
    expect(mark?.getAttribute('src')).toContain('suno2api-mark')
    await expect.element(mark!).toBeVisible()
    await expect.element(link.getByText('Suno2API')).toBeVisible()

    const collapse = screen.getByRole('button', { name: /^Collapse sidebar$/i })
    await expect.element(collapse).toBeInTheDocument()
  })

  it('toggles between collapse and expand states and hides the wordmark in icon rail', async () => {
    const screen = await renderTitle()
    const link = screen.getByRole('link', { name: 'Suno2API' })
    const mark = link.element().querySelector('img')!
    const wordmark = link.getByText('Suno2API')

    await userEvent.click(
      screen.getByRole('button', { name: /^Collapse sidebar$/i })
    )
    const expand = screen.getByRole('button', { name: /^Expand sidebar$/i })
    await expect.element(expand).toBeInTheDocument()
    await expect.element(mark).toBeVisible()
    await expect.element(wordmark).not.toBeVisible()

    await userEvent.click(expand)
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .toBeInTheDocument()
    await expect.element(mark).toBeVisible()
    await expect.element(wordmark).toBeVisible()
  })

  it('hides collapse when the layout pins the sidebar open', async () => {
    setCookie('layout_collapsible', 'none')
    const screen = await renderTitle()

    await expect
      .element(screen.getByRole('link', { name: 'Suno2API' }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .not.toBeInTheDocument()
  })
})
