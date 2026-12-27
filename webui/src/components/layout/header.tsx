import { cn } from '@/lib/utils'
import { useLayout } from '@/context/layout-provider'
import { Separator } from '@/components/ui/separator'
import { SidebarTrigger, useSidebar } from '@/components/ui/sidebar'

type HeaderProps = React.HTMLAttributes<HTMLElement> & {
  fixed?: boolean
  ref?: React.Ref<HTMLElement>
}

/**
 * 54px top bar inside the main workspace pane. Shows a sidebar trigger only on
 * mobile or when the desktop sidebar is hidden (offcanvas collapsed); otherwise
 * the PanelLeft button lives in the sidebar header.
 */
export function Header({ className, fixed, children, ...props }: HeaderProps) {
  const { isMobile, state } = useSidebar()
  const { collapsible } = useLayout()
  const showTrigger =
    isMobile || (state === 'collapsed' && collapsible === 'offcanvas')

  return (
    <header
      className={cn(
        'z-30 h-[54px] shrink-0 border-b border-border bg-pane',
        fixed && 'header-fixed peer/header sticky top-0 w-[inherit]',
        className
      )}
      {...props}
    >
      <div className='flex h-full items-center gap-1.5 px-3 sm:gap-2 sm:px-5'>
        {showTrigger && (
          <>
            <SidebarTrigger
              variant='ghost'
              className='size-8 rounded-control text-muted-foreground hover:bg-surface-hover hover:text-foreground'
            />
            <Separator orientation='vertical' className='mx-0.5 h-4' />
          </>
        )}
        {children}
      </div>
    </header>
  )
}
