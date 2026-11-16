import { type NavGroup, type SidebarView } from './types'

type Crumb = { title: string; url?: string }

const matches = (pathname: string, url: string | undefined) =>
  url !== undefined &&
  (pathname === url || (url !== '/' && pathname.startsWith(`${url}/`)))

/**
 * Where `pathname` sits in the sidebar: the group then the item, or the
 * collapsible then its sub-item. Titles are i18n keys. Empty when no sidebar
 * entry covers the path.
 */
export function breadcrumbTrail(
  navGroups: NavGroup[],
  pathname: string
): Crumb[] {
  const path = pathname.replace(/(?<=.)\/+$/, '')
  for (const group of navGroups) {
    for (const item of group.items) {
      if (item.items) {
        const sub = item.items.find((s) => matches(path, s.url))
        if (sub) {
          return [{ title: item.title }, { title: sub.title, url: sub.url }]
        }
      } else if (matches(path, item.url)) {
        return [{ title: group.title }, { title: item.title, url: item.url }]
      }
    }
  }
  return []
}

/** The drill-in view whose pages `pathname` is on, if any. */
export function sidebarViewAt(
  views: SidebarView[],
  pathname: string
): SidebarView | undefined {
  const path = pathname.replace(/(?<=.)\/+$/, '')
  return views.find((view) => matches(path, view.url))
}
