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
  /** i18n key */
  title: string
  items: NavItem[]
}

/**
 * A sidebar that replaces the root navigation on the pages under `url`, with
 * a link back (the "drill-in" view of flymux's system settings).
 */
type SidebarView = {
  /** i18n key; the first breadcrumb on the view's pages */
  title: string
  /** The view shows on this path and every path below it. */
  url: string
  /** i18n key of the link back to the root navigation */
  backLabel: string
  backUrl: string
  navGroups: NavGroup[]
}

type SidebarData = {
  navGroups: NavGroup[]
  views: SidebarView[]
}

export type {
  SidebarData,
  SidebarView,
  NavGroup,
  NavItem,
  NavCollapsible,
  NavLink,
}
