import { Link } from '@tanstack/react-router'
import logo from '@/assets/brand/suno2api-logo.webp'
import mark from '@/assets/brand/suno2api-mark.png'
import { formatAppVersion } from '@/lib/version'
import { Badge } from '@/components/ui/badge'
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { SystemUpdateBadge } from './system-update-badge'

/**
 * Brand row at the top of the sidebar: the wordmark and the app version, or
 * just the mark when collapsed to icons.
 */
export function AppTitle({
  version = __APP_VERSION__,
  checkUpdates = false,
}: {
  version?: string
  checkUpdates?: boolean
}) {
  const { setOpenMobile } = useSidebar()
  const versionLabel = formatAppVersion(version)
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <div className='flex h-10 items-center gap-1.5 group-data-[collapsible=icon]:justify-center'>
          <SidebarMenuButton
            size='lg'
            asChild
            className='h-10 w-auto flex-1 group-data-[collapsible=icon]:flex-none group-data-[collapsible=icon]:justify-center hover:bg-transparent active:bg-transparent'
          >
            <Link
              to='/'
              aria-label='Suno2API'
              onClick={() => setOpenMobile(false)}
            >
              <img
                src={logo}
                alt=''
                aria-hidden='true'
                width={989}
                height={200}
                // 16px: the rounded letters fill the whole height, so this
                // reads like ~18px text next to the version badge.
                className='h-4 w-auto group-data-[collapsible=icon]:hidden'
              />
              <img
                src={mark}
                alt=''
                aria-hidden='true'
                width={128}
                height={128}
                className='hidden size-6 shrink-0 group-data-[collapsible=icon]:block'
              />
              {!checkUpdates && versionLabel && (
                <Badge
                  variant='secondary'
                  className='h-5 rounded-full px-1.5 py-0 font-normal group-data-[collapsible=icon]:hidden'
                >
                  {versionLabel}
                </Badge>
              )}
            </Link>
          </SidebarMenuButton>
          {checkUpdates && <SystemUpdateBadge version={version} />}
        </div>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
