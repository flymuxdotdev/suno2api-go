import { clearCookies } from '@/test-utils/cookies'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page } from 'vitest/browser'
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
      ...rest
    }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
      children?: React.ReactNode
      to: string
    }) => (
      <a href={to} className={className} onClick={onClick} {...rest}>
        {children}
      </a>
    ),
  }
})

async function renderFooter({
  defaultOpen = true,
  version,
}: {
  defaultOpen?: boolean
  version?: string
} = {}) {
  return await render(
    <ThemeProvider>
      <LayoutProvider>
        <SidebarProvider defaultOpen={defaultOpen}>
          <NavFooter version={version} />
        </SidebarProvider>
      </LayoutProvider>
    </ThemeProvider>
  )
}

describe('NavFooter', () => {
  beforeEach(async () => {
    clearCookies()
    router.pathname = '/'
    await page.viewport(1280, 800)
  })

  it('shows home, docs, the theme switch and the version without a bottom collapse button', async () => {
    const screen = await renderFooter()

    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toHaveAttribute('href', '/')
    const docs = screen.getByRole('link', { name: /^Docs$/i })
    await expect.element(docs).toHaveAttribute('href', '/swagger')
    await expect.element(docs).toHaveAttribute('target', '_blank')
    await expect
      .element(screen.getByRole('button', { name: /^Toggle theme$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /^Collapse sidebar$/i }))
      .not.toBeInTheDocument()
    expect(__APP_VERSION__).toMatch(/^\d+\.\d+\.\d+/)
    await expect
      .element(screen.getByText(`v${__APP_VERSION__}`, { exact: true }))
      .toBeInTheDocument()
  })

  it('normalizes version labels without duplicating the v prefix', async () => {
    for (const [input, expected] of [
      ['0.1.0', 'v0.1.0'],
      ['v0.1.0-rc.1', 'v0.1.0-rc.1'],
      ['vv0.1.0-rc.1', 'v0.1.0-rc.1'],
      ['dev', 'dev'],
    ]) {
      const screen = await renderFooter({ version: input })
      await expect
        .element(screen.getByText(expected, { exact: true }))
        .toBeInTheDocument()
      await screen.unmount()
    }
  })

  it('marks home as current on the home page', async () => {
    const screen = await renderFooter()
    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toHaveClass('bg-foreground/5')
  })

  it('does not mark home as current elsewhere', async () => {
    router.pathname = '/users'
    const screen = await renderFooter()
    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .not.toHaveClass('bg-foreground/5')
  })

  it('stacks utilities and hides version label when collapsed to icon rail', async () => {
    const screen = await renderFooter({ defaultOpen: false })

    await expect
      .element(screen.getByRole('link', { name: /^Home$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('button', { name: /^Toggle theme$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText(`v${__APP_VERSION__}`, { exact: true }))
      .not.toBeInTheDocument()
  })
})
