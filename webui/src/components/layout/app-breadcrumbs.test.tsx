import { Settings, UserRound } from 'lucide-react'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { AppBreadcrumbs } from './app-breadcrumbs'
import { breadcrumbTrail } from './breadcrumb-trail'
import { sidebarData } from './data/sidebar-data'
import { type NavGroup } from './types'

const location = vi.hoisted(() => ({ pathname: '/profile' }))

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useLocation: ({
      select,
    }: {
      select: (l: { pathname: string }) => unknown
    }) => select(location),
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

const groups = sidebarData.navGroups

describe('breadcrumbTrail', () => {
  it('names just the item when its group has no title', () => {
    const untitled: NavGroup[] = [{ items: [{ title: 'Dashboard', url: '/' }] }]
    expect(breadcrumbTrail(untitled, '/')).toEqual([
      { title: 'Dashboard', url: '/' },
    ])
    expect(breadcrumbTrail(untitled, '/usage-logs')).toEqual([])
  })

  it('names the group first when it has a title', () => {
    const titled: NavGroup[] = [
      { title: 'Other', items: [{ title: 'Profile', url: '/profile' }] },
    ]
    expect(breadcrumbTrail(titled, '/profile')).toEqual([
      { title: 'Other' },
      { title: 'Profile', url: '/profile' },
    ])
  })

  it('covers pages below an item and ignores a trailing slash', () => {
    expect(breadcrumbTrail(groups, '/users/123')).toEqual([
      { title: 'Administration' },
      { title: 'User Management', url: '/users' },
    ])
    expect(breadcrumbTrail(groups, '/roles/')).toEqual([
      { title: 'Administration' },
      { title: 'Role Management', url: '/roles' },
    ])
  })

  it('does not treat every path as under the dashboard', () => {
    expect(breadcrumbTrail(groups, '/nowhere')).toEqual([])
    // A prefix of a word is not a sub-path.
    expect(breadcrumbTrail(groups, '/users-archive')).toEqual([])
  })

  it('uses the collapsible and its sub-item for nested entries', () => {
    const nested: NavGroup[] = [
      {
        title: 'Other',
        items: [
          {
            title: 'Settings',
            icon: Settings,
            items: [{ title: 'Account', url: '/profile', icon: UserRound }],
          },
        ],
      },
    ]
    expect(breadcrumbTrail(nested, '/profile')).toEqual([
      { title: 'Settings' },
      { title: 'Account', url: '/profile' },
    ])
  })
})

describe('AppBreadcrumbs', () => {
  it('names the group, then the page marked current', async () => {
    location.pathname = '/system-settings'
    const screen = await render(<AppBreadcrumbs />)

    const nav = screen.getByRole('navigation', { name: 'breadcrumb' })
    await expect.element(nav.getByText('Administration')).toBeInTheDocument()
    await expect
      .element(nav.getByText('System Settings'))
      .toHaveAttribute('aria-current', 'page')
    expect(nav.getByRole('listitem').all()).toHaveLength(2)
  })

  it('renders nothing for a path outside the sidebar', async () => {
    location.pathname = '/nowhere'
    const screen = await render(<AppBreadcrumbs />)
    expect(screen.container.querySelector('nav')).toBeNull()
  })
})
