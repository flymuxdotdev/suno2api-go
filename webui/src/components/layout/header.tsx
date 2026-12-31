import { cn } from '@/lib/utils'
import { useLayout } from '@/context/layout-provider'
import { Separator } from '@/components/ui/separator'
import { SidebarTrigger, useSidebar } from '@/components/ui/sidebar'

type HeaderProps = React.HTMLAttributes<HTMLElement> & {
  ref?: React.Ref<HTMLElement>
}

/**
 * Fixed 58px top bar inside the main workspace pane. Shows a sidebar trigger
 * only on mobile or when the desktop sidebar is hidden (offcanvas collapsed);
 * otherwise the PanelLeft button lives in the sidebar header.
 */
export function Header({ className, children, ...props }: HeaderProps) {
  const { isMobile, state } = useSidebar()
  const { collapsible } = useLayout()
  const showTrigger =
    isMobile || (state === 'collapsed' && collapsible === 'offcanvas')

  return (
    <header
      className={cn(
        'sticky top-0 z-30 flex h-[58px] shrink-0 items-center border-b border-border bg-pane',
        className
      )}
      {...props}
    >
      <div className='flex h-full w-full min-w-0 items-center gap-1 px-3 sm:gap-2 sm:px-6'>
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
