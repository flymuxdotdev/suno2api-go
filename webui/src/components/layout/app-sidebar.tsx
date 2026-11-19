import { useMe } from '@/lib/session'
import { useLayout } from '@/context/layout-provider'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarRail,
} from '@/components/ui/sidebar'
import { AppTitle } from './app-title'
import { useNavGroups } from './nav-filter'
import { NavFooter } from './nav-footer'
import { NavGroup } from './nav-group'
import { NavUser } from './nav-user'

/**
 * The console sidebar: one flat navigation in titled groups (as kiro2api
 * lays it out). Settings get menu items here, not a sidebar of their own.
 */
export function AppSidebar() {
  const { collapsible, variant } = useLayout()
  const navGroups = useNavGroups()
  const { data: me } = useMe()
  return (
    <Sidebar collapsible={collapsible} variant={variant}>
      <SidebarHeader>
        <AppTitle />
      </SidebarHeader>
      <SidebarContent>
        {navGroups.map((props) => (
          <NavGroup key={props.title} {...props} />
        ))}
      </SidebarContent>
      <SidebarFooter>
        {me && <NavUser user={me.user} />}
        <NavFooter />
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
