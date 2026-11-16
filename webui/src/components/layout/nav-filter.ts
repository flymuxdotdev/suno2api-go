import { useMemo } from 'react'
import { useLocation } from '@tanstack/react-router'
import { type Permission } from '@/lib/permissions'
import { useCan } from '@/lib/session'
import { sidebarViewAt } from './breadcrumb-trail'
import { sidebarData } from './data/sidebar-data'
import { type NavGroup, type NavItem, type SidebarView } from './types'

type Can = (permission: Permission) => boolean

const allowed = (item: { permission?: Permission }, can: Can) =>
  !item.permission || can(item.permission)

/**
 * Drops nav items the user lacks the permission for, collapsibles left with
 * no visible sub-items, and groups left empty.
 */
export function filterNavGroups(groups: NavGroup[], can: Can): NavGroup[] {
  return groups
    .map((group) => ({
      ...group,
      items: group.items.flatMap((item): NavItem[] => {
        if (!allowed(item, can)) return []
        if (!item.items) return [item]
        const items = item.items.filter((sub) => allowed(sub, can))
        return items.length ? [{ ...item, items }] : []
      }),
    }))
    .filter((group) => group.items.length > 0)
}

/** The sidebar's nav groups, filtered for the signed-in user. */
export function useNavGroups(): NavGroup[] {
  const can = useCan()
  return useMemo(() => filterNavGroups(sidebarData.navGroups, can), [can])
}

/**
 * What the sidebar shows at the current path: a drill-in view's nav groups
 * when the path is under one, the root navigation otherwise.
 */
export function useSidebarNav(): {
  view: SidebarView | undefined
  navGroups: NavGroup[]
} {
  const can = useCan()
  const pathname = useLocation({ select: (location) => location.pathname })
  const view = sidebarViewAt(sidebarData.views, pathname)
  return useMemo(
    () => ({
      view,
      navGroups: filterNavGroups(view?.navGroups ?? sidebarData.navGroups, can),
    }),
    [view, can]
  )
}
