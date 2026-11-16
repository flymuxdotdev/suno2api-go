import { Link } from '@tanstack/react-router'
import { EllipsisVertical, LogOut, Settings, UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { avatarColor, avatarInitial } from '@/lib/avatar'
import { displayNameOf, useCan } from '@/lib/session'
import useDialogState from '@/hooks/use-dialog-state'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { SignOutDialog } from '@/components/sign-out-dialog'

type NavUserProps = {
  user: {
    displayName: string
    email: string
  }
}

function UserAvatar({ name }: { name: string }) {
  return (
    <Avatar className='size-8 rounded-full'>
      <AvatarFallback
        className='rounded-full text-xs font-semibold'
        style={avatarColor(name)}
      >
        {avatarInitial(name)}
      </AvatarFallback>
    </Avatar>
  )
}

/** The account row at the bottom of the sidebar; the only account menu in the app. */
export function NavUser({ user }: NavUserProps) {
  const { t } = useTranslation()
  const { isMobile, setOpenMobile } = useSidebar()
  const can = useCan()
  const [open, setOpen] = useDialogState()
  const name = displayNameOf(user)
  const closeMobile = () => setOpenMobile(false)

  const identity = (
    <>
      <UserAvatar name={name} />
      <div className='grid flex-1 text-start text-sm leading-tight'>
        <span className='truncate font-medium'>{name}</span>
        <span className='truncate text-xs text-muted-foreground'>
          {user.email}
        </span>
      </div>
    </>
  )

  return (
    <>
      <SidebarMenu>
        <SidebarMenuItem>
          <DropdownMenu modal={false}>
            <DropdownMenuTrigger asChild>
              <SidebarMenuButton
                size='lg'
                title={t('Account menu')}
                className='data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground'
              >
                {identity}
                <EllipsisVertical className='ms-auto size-4' />
              </SidebarMenuButton>
            </DropdownMenuTrigger>
            <DropdownMenuContent
              className='w-(--radix-dropdown-menu-trigger-width) min-w-56 rounded-lg'
              side={isMobile ? 'bottom' : 'right'}
              align='end'
              sideOffset={4}
            >
              <DropdownMenuLabel className='p-0 font-normal'>
                <div className='flex items-center gap-2 px-1 py-1.5 text-start text-sm'>
                  {identity}
                </div>
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem asChild>
                  <Link to='/profile' onClick={closeMobile}>
                    <UserRound />
                    {t('Profile')}
                  </Link>
                </DropdownMenuItem>
                {can('setting:read') && (
                  <DropdownMenuItem asChild>
                    <Link to='/system-settings' onClick={closeMobile}>
                      <Settings />
                      {t('System Settings')}
                    </Link>
                  </DropdownMenuItem>
                )}
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                variant='destructive'
                onClick={() => setOpen(true)}
              >
                <LogOut />
                {t('Sign out')}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </SidebarMenuItem>
      </SidebarMenu>

      <SignOutDialog open={!!open} onOpenChange={setOpen} />
    </>
  )
}
