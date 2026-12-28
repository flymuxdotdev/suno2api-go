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

/**
 * The console sidebar: floating pane island with brand header, solid-icon
 * navigation groups, and a two-tier account/utility footer.
 */
export function AppSidebar() {
  const { t } = useTranslation()
  const { collapsible, variant } = useLayout()
  const navGroups = useNavGroups()
  const { data: me } = useMe()
  const roleLabel = me
    ? me.isSuper
      ? t('Administrator')
      : me.roles[0]?.name
    : undefined

  return (
    <Sidebar
      collapsible={collapsible}
      variant={variant}
      className={
        variant === 'sidebar'
          ? undefined
          : 'md:p-2.5 [&_[data-slot=sidebar-inner]]:rounded-pane [&_[data-slot=sidebar-inner]]:border [&_[data-slot=sidebar-inner]]:border-border [&_[data-slot=sidebar-inner]]:bg-pane [&_[data-slot=sidebar-inner]]:shadow-pane'
      }
    >
      <SidebarHeader className='shrink-0 px-2.5 pt-6 pb-4'>
        <AppTitle />
      </SidebarHeader>
      <SidebarContent className='no-scrollbar gap-0 py-1'>
        <nav
          id='admin-navigation'
          aria-label={t('Administration')}
          className='pb-2'
        >
          {navGroups.map((props, i) => (
            <NavGroup key={props.title ?? i} {...props} showDivider={i > 0} />
          ))}
        </nav>
      </SidebarContent>
      <SidebarFooter className='shrink-0 gap-0 px-2.5 pt-2 pb-4'>
        {me && <NavUser user={me.user} role={roleLabel} />}
        <NavFooter checkUpdates={Boolean(me)} />
      </SidebarFooter>
    </Sidebar>
  )
}
