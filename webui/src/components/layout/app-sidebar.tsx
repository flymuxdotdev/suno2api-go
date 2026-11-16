import { Link } from '@tanstack/react-router'
import { ChevronLeft } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useMe } from '@/lib/session'
import { useLayout } from '@/context/layout-provider'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from '@/components/ui/sidebar'
import { AppTitle } from './app-title'
import { useSidebarNav } from './nav-filter'
import { NavFooter } from './nav-footer'
import { NavGroup } from './nav-group'
import { NavUser } from './nav-user'
import { type SidebarView } from './types'

/**
 * The console sidebar. Under a drill-in view (system settings) the root
 * navigation gives way to the view's groups, headed by a link back.
 */
export function AppSidebar() {
  const { collapsible, variant } = useLayout()
  const { view, navGroups } = useSidebarNav()
  const { data: me } = useMe()
  return (
    <Sidebar collapsible={collapsible} variant={variant}>
      {view ? (
        <SidebarHeader className='border-b'>
          <SidebarBackLink view={view} />
        </SidebarHeader>
      ) : (
        <SidebarHeader>
          <AppTitle />
        </SidebarHeader>
      )}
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

function SidebarBackLink({ view }: { view: SidebarView }) {
  const { t } = useTranslation()
  const { setOpenMobile } = useSidebar()
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <SidebarMenuButton
          asChild
          tooltip={t(view.backLabel)}
          className='font-medium text-muted-foreground hover:text-foreground'
        >
          <Link to={view.backUrl} onClick={() => setOpenMobile(false)}>
            <ChevronLeft />
            <span>{t(view.backLabel)}</span>
          </Link>
        </SidebarMenuButton>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
