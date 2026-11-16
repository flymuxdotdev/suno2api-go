import { clearCookies } from '@/test-utils/cookies'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { setCookie } from '@/lib/cookies'
import { LayoutProvider } from '@/context/layout-provider'
import { ThemeProvider } from '@/context/theme-provider'
import { SidebarProvider } from '@/components/ui/sidebar'
import { NavFooter } from './nav-footer'

const router = vi.hoisted(() => ({ pathname: '/' }))

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useRouterState: ({
      select,
    }: {
      select: (s: { location: { pathname: string } }) => unknown
    }) => select({ location: { pathname: router.pathname } }),
    Link: ({
      children,
      to,
      className,
      onClick,
    }: {
      children?: React.ReactNode
      to: string
      className?: string
      onClick?: () => void
    }) => (
      <a href={to} className={className} onClick={onClick}>
        {children}
      </a>
    ),
  }
})

async function renderFooter() {
  return await render(
    <ThemeProvider>
      <LayoutProvider>
        <SidebarProvider defaultOpen>
          <NavFooter />
        </SidebarProvider>
      </LayoutProvider>
    </ThemeProvider>
  )
}

describe('NavFooter', () => {
  beforeEach(async () => {
    clearCookies()
    router.pathname = '/'
    // Desktop width: the collapsed state only exists outside the mobile drawer.
    await page.viewport(1280, 800)
  })

  it('shows home, docs, the theme switch and collapse', async () => {
    const screen = await renderFooter()

    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toHaveAttribute('href', '/')
    const docs = screen.getByRole('link', { name: /^Docs$/i })
    await expect.element(docs).toHaveAttribute('href', '/api/docs')
    await expect.element(docs).toHaveAttribute('target', '_blank')
    await expect
      .element(screen.getByRole('button', { name: /^Toggle theme$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .toBeInTheDocument()
  })

  it('marks home as current on the home page', async () => {
    const screen = await renderFooter()
    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toHaveClass('bg-muted')
  })

  it('does not mark home as current elsewhere', async () => {
    router.pathname = '/users'
    const screen = await renderFooter()
    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .not.toHaveClass('bg-muted')
  })

  it('collapses to a single expand button and back', async () => {
    const screen = await renderFooter()

    await userEvent.click(
      screen.getByRole('button', { name: /^Collapse sidebar$/i })
    )
    const expand = screen.getByRole('button', { name: /^Expand sidebar$/i })
    await expect.element(expand).toBeInTheDocument()
    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .not.toBeInTheDocument()

    await userEvent.click(expand)
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .toBeInTheDocument()
  })

  it('hides collapse when the layout pins the sidebar open', async () => {
    setCookie('layout_collapsible', 'none')
    const screen = await renderFooter()

    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .not.toBeInTheDocument()
  })
})
