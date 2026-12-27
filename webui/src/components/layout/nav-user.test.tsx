import { QueryClient } from '@tanstack/react-query'
import { type Me } from '@/client/types.gen'
import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { meQueryOptions } from '@/lib/session'
import { SidebarProvider } from '@/components/ui/sidebar'
import { NavUser } from './nav-user'

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useNavigate: () => vi.fn(),
    // Forwards the rest so Radix's asChild props (role="menuitem", handlers)
    // reach the anchor, as they do with the real Link.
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

function me(permissions: string[]): Me {
  return {
    user: {
      id: '00000000-0000-7000-8000-000000000001',
      email: 'ada@example.com',
      displayName: 'Ada',
      status: 'active',
      emailVerified: true,
      lastLoginAt: null,
      createdAt: '2026-11-05T00:00:00Z',
    },
    roles: [],
    isSuper: false,
    permissions,
  }
}

async function renderNavUser(permissions: string[], role?: string) {
  await page.viewport(1280, 800)
  const client = new QueryClient()
  client.setQueryData(meQueryOptions().queryKey, me(permissions))
  const data = me(permissions)
  return await render(
    withQueryClient(
      <SidebarProvider defaultOpen>
        <NavUser user={data.user} role={role} />
      </SidebarProvider>,
      client
    )
  )
}

describe('NavUser', () => {
  it('shows the radial orb avatar, the name and the email or role', async () => {
    const screen = await renderNavUser([])
    const trigger = screen.getByRole('button', { name: /Ada/ })
    await expect.element(trigger).toHaveTextContent('ada@example.com')
    const orb = trigger.element().querySelector('[data-slot="avatar-orb"]')
    expect(orb).not.toBeNull()
    expect(orb?.className).toContain('bg-(image:--avatar)')
  })

  it('shows the role label when provided', async () => {
    const screen = await renderNavUser([], 'Administrator')
    const trigger = screen.getByRole('button', { name: /Ada/ })
    await expect.element(trigger).toHaveTextContent('Administrator')
  })

  it('lists profile and sign out', async () => {
    const screen = await renderNavUser([])
    await userEvent.click(screen.getByRole('button', { name: /Ada/ }))

    await expect
      .element(screen.getByRole('menuitem', { name: /^Profile$/i }))
      .toHaveAttribute('href', '/profile')
    await expect
      .element(screen.getByRole('menuitem', { name: /^Security & Access$/i }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('menuitem', { name: /^Sign out$/i }))
      .toBeInTheDocument()
    await expect
      .element(screen.getByRole('menuitem', { name: /^System Settings$/i }))
      .not.toBeInTheDocument()
  })

  it('offers system settings to users who can read them', async () => {
    const screen = await renderNavUser(['setting:read'])
    await userEvent.click(screen.getByRole('button', { name: /Ada/ }))

    await expect
      .element(screen.getByRole('menuitem', { name: /^System Settings$/i }))
      .toHaveAttribute('href', '/system-settings')
  })
})
