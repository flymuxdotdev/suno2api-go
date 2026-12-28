import '@/styles/index.css'
import { clearCookies } from '@/test-utils/cookies'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page, userEvent } from 'vitest/browser'
import {
  Sidebar,
  SidebarContent,
  SidebarProvider,
} from '@/components/ui/sidebar'
import {
  AccountsIcon,
  OverviewIcon,
  SettingsIcon,
} from '@/components/nav-icons'
import { NavGroup } from './nav-group'
import { type NavGroup as NavGroupProps } from './types'

const router = vi.hoisted(() => ({ href: '/' }))

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useLocation: ({
      select,
    }: {
      select: (location: { href: string }) => unknown
    }) => select({ href: router.href }),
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

const groups: NavGroupProps[] = [
  {
    title: 'Overview',
    items: [
      {
        title: 'Dashboard',
        url: '/',
        icon: OverviewIcon,
        badge: '3',
      },
    ],
  },
  {
    title: 'Resources',
    items: [
      {
        title: 'Accounts',
        url: '/accounts',
        icon: AccountsIcon,
      },
      {
        title: 'System Settings',
        icon: SettingsIcon,
        badge: '1',
        items: [
          {
            title: 'General',
            url: '/system-settings',
          },
        ],
      },
    ],
  },
]

async function renderNav(defaultOpen: boolean) {
  return await render(
    <SidebarProvider defaultOpen={defaultOpen}>
      <Sidebar collapsible='icon' variant='inset'>
        <SidebarContent>
          {groups.map((group, i) => (
            <NavGroup key={group.title} {...group} showDivider={i > 0} />
          ))}
        </SidebarContent>
      </Sidebar>
    </SidebarProvider>
  )
}

describe('NavGroup', () => {
  beforeEach(async () => {
    clearCookies()
    router.href = '/'
    await page.viewport(1280, 800)
  })

  it('centers square icon buttons and hides text and badges in icon rail', async () => {
    const screen = await renderNav(false)

    const inner = document.querySelector<HTMLElement>(
      '[data-slot="sidebar-inner"]'
    )
    expect(inner).not.toBeNull()
    const innerRect = inner!.getBoundingClientRect()
    expect(innerRect.width).toBeCloseTo(72, 1)
    expect(inner!.scrollWidth).toBeLessThanOrEqual(inner!.clientWidth)

    const dashboardLink = screen.getByRole('link', { name: 'Dashboard' })
    const linkEl = dashboardLink.element() as HTMLElement
    const linkRect = linkEl.getBoundingClientRect()

    // Square size-9 (36x36) centered horizontally in the 72px rail
    expect(linkRect.width).toBeCloseTo(36, 1)
    expect(linkRect.height).toBeCloseTo(36, 1)
    const linkCenter = linkRect.left + linkRect.width / 2
    const innerCenter = innerRect.left + innerRect.width / 2
    expect(Math.abs(linkCenter - innerCenter)).toBeLessThanOrEqual(1)

    // Icon is centered inside the button
    const svg = linkEl.querySelector('svg')!
    const svgRect = svg.getBoundingClientRect()
    const svgCenter = svgRect.left + svgRect.width / 2
    expect(Math.abs(svgCenter - linkCenter)).toBeLessThanOrEqual(1)

    // Label text is visually hidden (sr-only) and badge is not rendered
    const labelSpan = linkEl.querySelector('span')!
    expect(labelSpan.getBoundingClientRect().width).toBeLessThanOrEqual(1)
    expect(linkEl.querySelector('[data-slot="badge"]')).toBeNull()

    // Collapsible item hides label/badge in collapsed rail trigger
    const settingsBtn = screen.getByRole('button', { name: 'System Settings' })
    const settingsEl = settingsBtn.element() as HTMLElement
    expect(settingsEl.getBoundingClientRect().width).toBeCloseTo(36, 1)
    expect(settingsEl.querySelector('[data-slot="badge"]')).toBeNull()

    // Hovering a rail link reveals its tooltip
    await userEvent.hover(dashboardLink)
    await expect
      .element(page.getByRole('tooltip', { name: 'Dashboard' }))
      .toBeVisible()
  })

  it('shows group titles, labels, and badges when expanded', async () => {
    const screen = await renderNav(true)

    await expect.element(screen.getByText('Overview')).toBeVisible()
    await expect.element(screen.getByText('Dashboard')).toBeVisible()
    await expect.element(screen.getByText('3')).toBeVisible()
  })
})
