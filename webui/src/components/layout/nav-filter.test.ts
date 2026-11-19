import { describe, expect, it } from 'vitest'
import { type Permission } from '@/lib/permissions'
import { can } from '@/lib/session'
import { sidebarData } from './data/sidebar-data'
import { filterNavGroups } from './nav-filter'
import { type NavGroup } from './types'

const groups: NavGroup[] = [
  {
    title: 'General',
    items: [{ title: 'Dashboard', url: '/' }],
  },
  {
    title: 'Administration',
    items: [
      { title: 'Users', url: '/users', permission: 'user:read' },
      { title: 'Roles', url: '/roles', permission: 'role:read' },
    ],
  },
  {
    title: 'Other',
    items: [
      {
        title: 'Admin tools',
        items: [
          {
            title: 'Settings',
            url: '/system-settings',
            permission: 'setting:read',
          },
        ],
      },
      {
        title: 'Locked group',
        permission: 'role:delete',
        items: [{ title: 'Open child', url: '/open' }],
      },
    ],
  },
]

const titles = (result: NavGroup[]) =>
  result.map((g) => [
    g.title,
    g.items.map((i) =>
      i.items ? `${i.title}: ${i.items.map((s) => s.title).join(',')}` : i.title
    ),
  ])

const granted =
  (...codes: Permission[]) =>
  (permission: Permission) =>
    codes.includes(permission)

describe('filterNavGroups', () => {
  it('keeps everything when every permission is granted', () => {
    expect(titles(filterNavGroups(groups, () => true))).toEqual([
      ['General', ['Dashboard']],
      ['Administration', ['Users', 'Roles']],
      ['Other', ['Admin tools: Settings', 'Locked group: Open child']],
    ])
  })

  it('drops items, emptied collapsibles and emptied groups', () => {
    expect(titles(filterNavGroups(groups, granted('role:read')))).toEqual([
      ['General', ['Dashboard']],
      ['Administration', ['Roles']],
    ])
  })

  it('hides a collapsible whose own permission is missing', () => {
    const result = titles(filterNavGroups(groups, granted('setting:read')))
    expect(result[result.length - 1]).toEqual([
      'Other',
      ['Admin tools: Settings'],
    ])
  })

  it('shows a plain user only the ungated sidebar items', () => {
    const me = {
      user: {
        id: '1',
        email: 'user@example.com',
        displayName: '',
        status: 'active' as const,
        emailVerified: true,
        totpEnabled: false,
        lastLoginAt: null,
        createdAt: '2026-01-01T00:00:00Z',
      },
      roles: [],
      isSuper: false,
      permissions: [],
    }
    const urls = (groups: ReturnType<typeof filterNavGroups>) =>
      groups.flatMap((g) => g.items.map((i) => i.url))
    expect(
      urls(filterNavGroups(sidebarData.navGroups, (p) => can(me, p)))
    ).toEqual(['/'])
    expect(
      urls(
        filterNavGroups(sidebarData.navGroups, (p) =>
          can({ ...me, isSuper: true }, p)
        )
      )
    ).toHaveLength(11)
  })
})
