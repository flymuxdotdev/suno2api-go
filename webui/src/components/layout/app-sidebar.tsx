import { useTranslation } from 'react-i18next'
import { useMe } from '@/lib/session'
import { useLayout } from '@/context/layout-provider'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
} from '@/components/ui/sidebar'
import { AppTitle } from './app-title'
import { useNavGroups } from './nav-filter'
import { NavFooter } from './nav-footer'
import { NavGroup } from './nav-group'
import { NavUser } from './nav-user'
import { SidebarCloudCta } from './sidebar-cloud-cta'

/**
 * The console sidebar: canvas-flush navigation rail with brand header,
 * solid-icon navigation groups, and a two-tier account/utility footer.
 */
export function AppSidebar() {
  const { t } = useTranslation()
  const { collapsible } = useLayout()
  const navGroups = useNavGroups()
  const { data: me } = useMe()
  const roleLabel = me
    ? me.isSuper
      ? t('Administrator')
      : me.roles[0]?.name
    : undefined

  return (
    <Sidebar collapsible={collapsible}>
      <SidebarHeader className='h-[78px] shrink-0 justify-center px-3.5 py-0'>
        <AppTitle />
      </SidebarHeader>
      <SidebarContent className='no-scrollbar gap-0'>
        <nav
          id='admin-navigation'
          aria-label={t('Administration')}
          className='pb-1'
        >
          {navGroups.map((props, i) => (
            <NavGroup key={props.title ?? i} {...props} showDivider={i > 0} />
          ))}
        </nav>
      </SidebarContent>
      <SidebarFooter className='shrink-0 gap-0 px-3.5 pt-1 pb-3 group-data-[collapsible=icon]:px-2'>
        <SidebarCloudCta enabled={Boolean(me)} />
        {me && <NavUser user={me.user} role={roleLabel} />}
        <NavFooter checkUpdates={Boolean(me)} />
      </SidebarFooter>
    </Sidebar>
  )
}
