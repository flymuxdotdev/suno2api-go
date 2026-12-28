import { Link } from '@tanstack/react-router'
import { ChevronsUpDown, LogOut, Settings, UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { displayNameOf, useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import useDialogState from '@/hooks/use-dialog-state'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useSidebar } from '@/components/ui/sidebar'
import { SignOutDialog } from '@/components/sign-out-dialog'

type NavUserProps = {
  user: {
    displayName: string
    email: string
  }
  role?: string
}

function AvatarOrb() {
  return (
    <span
      data-slot='avatar-orb'
      aria-hidden='true'
      className='size-8 shrink-0 rounded-full bg-(image:--avatar) shadow-[inset_0_1px_3px_var(--foreground)]'
    />
  )
}

/**
 * Upper tier of the sidebar footer: a 14px rounded account card with the
 * --avatar radial orb, user name/role, and a quiet ChevronsUpDown menu.
 */
export function NavUser({ user, role }: NavUserProps) {
  const { t } = useTranslation()
  const { isMobile, state, setOpenMobile } = useSidebar()
  const can = useCan()
  const [open, setOpen] = useDialogState()
  const name = displayNameOf(user)
  const subtitle = role || user.email
  const isRail = !isMobile && state === 'collapsed'
  const closeMobile = () => setOpenMobile(false)

  return (
    <>
      <div
        className={cn(
          'flex items-center',
          isRail
            ? 'justify-center'
            : 'rounded-xl border border-border bg-canvas p-2'
        )}
      >
        <DropdownMenu modal={false}>
          <DropdownMenuTrigger asChild>
            <button
              type='button'
              aria-label={`${name} · ${t('Account menu')}`}
              title={t('Account menu')}
              className={cn(
                'flex items-center transition-colors hover:bg-surface focus-visible:border-focus-border focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none data-[state=open]:bg-surface',
                isRail
                  ? 'size-10 shrink-0 justify-center rounded-full border border-border bg-canvas p-0'
                  : 'min-w-0 flex-1 gap-2.5 rounded-control p-1 text-start'
              )}
            >
              <AvatarOrb />
              {!isRail && (
                <>
                  <div className='grid min-w-0 flex-1 leading-tight'>
                    <span className='truncate text-xs font-semibold text-foreground'>
                      {name}
                    </span>
                    <span className='truncate text-[11px] font-normal text-muted-foreground'>
                      {subtitle}
                    </span>
                  </div>
                  <ChevronsUpDown
                    className='me-1 size-3.5 shrink-0 text-muted-foreground/70'
                    aria-hidden='true'
                  />
                </>
              )}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            className='max-w-72 min-w-52'
            side={isMobile ? 'top' : 'right'}
            align={isMobile ? 'start' : 'end'}
            sideOffset={12}
          >
            <DropdownMenuLabel className='p-0 font-normal'>
              <div className='flex items-center gap-2.5 px-2 py-1.5 text-start text-sm'>
                <AvatarOrb />
                <div className='grid min-w-0 flex-1 leading-tight'>
                  <span className='truncate font-medium text-foreground'>
                    {name}
                  </span>
                  <span className='truncate text-xs text-muted-foreground'>
                    {user.email}
                  </span>
                </div>
              </div>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuItem asChild>
                <Link to='/profile' onClick={closeMobile}>
                  <UserRound className='size-4' aria-hidden='true' />
                  {t('Profile')}
                </Link>
              </DropdownMenuItem>
              {can('setting:read') && (
                <DropdownMenuItem asChild>
                  <Link to='/system-settings' onClick={closeMobile}>
                    <Settings className='size-4' aria-hidden='true' />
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
              <LogOut className='size-4' aria-hidden='true' />
              {t('Sign out')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <SignOutDialog open={!!open} onOpenChange={setOpen} />
    </>
  )
}
