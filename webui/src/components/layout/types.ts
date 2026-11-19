import { type LinkProps } from '@tanstack/react-router'
import { type Permission } from '@/lib/permissions'

type BaseNavItem = {
  /** i18n key */
  title: string
  badge?: string
  icon?: React.ElementType
  /** Hidden unless the signed-in user has this permission. */
  permission?: Permission
}

type NavLink = BaseNavItem & {
  url: LinkProps['to'] | (string & {})
  items?: never
}

type NavCollapsible = BaseNavItem & {
  items: (BaseNavItem & { url: LinkProps['to'] | (string & {}) })[]
  url?: never
}

type NavItem = NavCollapsible | NavLink

type NavGroup = {
  /** i18n key; a group without one shows no heading. */
  title?: string
  items: NavItem[]
}

type SidebarData = {
  navGroups: NavGroup[]
}

export type { SidebarData, NavGroup, NavItem, NavCollapsible, NavLink }
