import { QueryClient } from '@tanstack/react-query'
import { type Me } from '@/client/types.gen'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import { meQueryOptions } from '@/lib/session'
import {
  Sidebar,
  SidebarFooter,
  SidebarProvider,
} from '@/components/ui/sidebar'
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

  it('renders a centered circular avatar trigger without overflow in icon rail', async () => {
    await page.viewport(1280, 800)
    const client = new QueryClient()
    const data = me([])
    client.setQueryData(meQueryOptions().queryKey, data)

    const screen = await render(
      withQueryClient(
        <SidebarProvider defaultOpen={false}>
          <Sidebar collapsible='icon'>
            <SidebarFooter className='px-3.5 pt-1 pb-3 group-data-[collapsible=icon]:px-2'>
              <NavUser user={data.user} role='Administrator' />
            </SidebarFooter>
          </Sidebar>
        </SidebarProvider>,
        client
      )
    )

    const inner = document.querySelector<HTMLElement>(
      '[data-slot="sidebar-inner"]'
    )!
    const innerRect = inner.getBoundingClientRect()
    expect(inner.scrollWidth).toBeLessThanOrEqual(inner.clientWidth)

    const trigger = screen.getByRole('button', { name: /Ada/ })
    const triggerEl = trigger.element() as HTMLElement
    const triggerRect = triggerEl.getBoundingClientRect()

    // Transparent 40x40 trigger centered horizontally inside the 64px rail
    expect(triggerRect.width).toBeCloseTo(40, 1)
    expect(triggerRect.height).toBeCloseTo(40, 1)
    expect(
      Math.abs(
        triggerRect.left +
          triggerRect.width / 2 -
          (innerRect.left + innerRect.width / 2)
      )
    ).toBeLessThanOrEqual(1)

    // Orb is centered inside trigger and never overflows the rail
    const orb = triggerEl.querySelector<HTMLElement>(
      '[data-slot="avatar-orb"]'
    )!
    const orbRect = orb.getBoundingClientRect()
    expect(orbRect.width).toBeCloseTo(32, 1)
    expect(orbRect.height).toBeCloseTo(32, 1)
    expect(orbRect.left).toBeGreaterThanOrEqual(innerRect.left)
    expect(orbRect.right).toBeLessThanOrEqual(innerRect.right)
    expect(triggerEl.textContent?.trim()).toBe('')
    expect(triggerEl.querySelector('svg')).toBeNull()

    // Clicking still opens the account dropdown menu
    await userEvent.click(trigger)
    await expect
      .element(screen.getByRole('menuitem', { name: /^Profile$/i }))
      .toBeVisible()
  })
})
