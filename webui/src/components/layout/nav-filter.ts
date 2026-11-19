import { useMemo } from 'react'
import { type Permission } from '@/lib/permissions'
import { useCan } from '@/lib/session'
import { sidebarData } from './data/sidebar-data'
import { type NavGroup, type NavItem } from './types'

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
