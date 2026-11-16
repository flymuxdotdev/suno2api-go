import { Link } from '@tanstack/react-router'
import logo from '@/assets/brand/substudio-logo.webp'
import mark from '@/assets/brand/substudio-mark.png'
import { Badge } from '@/components/ui/badge'
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'

/**
 * Brand row at the top of the sidebar: the wordmark and the app version, or
 * just the mark when collapsed to icons.
 */
export function AppTitle() {
  const { setOpenMobile } = useSidebar()
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <SidebarMenuButton
          size='lg'
          asChild
          className='h-10 group-data-[collapsible=icon]:justify-center hover:bg-transparent active:bg-transparent'
        >
          <Link
            to='/'
            aria-label='SubStudio'
            onClick={() => setOpenMobile(false)}
          >
            <img
              src={logo}
              alt=''
              aria-hidden='true'
              width={942}
              height={144}
              // 14px: the letters fill almost the whole height (no
              // descenders), so this matches the letter size and stroke
              // weight of flymux's 18px logo.
              className='h-3.5 w-auto group-data-[collapsible=icon]:hidden'
            />
            <img
              src={mark}
              alt=''
              aria-hidden='true'
              width={96}
              height={96}
              className='hidden size-6 shrink-0 group-data-[collapsible=icon]:block'
            />
            <Badge
              variant='secondary'
              className='h-5 rounded-full px-1.5 py-0 font-normal group-data-[collapsible=icon]:hidden'
            >
              v{__APP_VERSION__}
            </Badge>
          </Link>
        </SidebarMenuButton>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
