import { Outlet } from '@tanstack/react-router'
import { getCookie } from '@/lib/cookies'
import { cn } from '@/lib/utils'
import { LayoutProvider } from '@/context/layout-provider'
import { SearchProvider } from '@/context/search-provider'
import { SidebarInset, SidebarProvider } from '@/components/ui/sidebar'
import { AppSidebar } from '@/components/layout/app-sidebar'
import { SkipToMain } from '@/components/skip-to-main'

type AuthenticatedLayoutProps = {
  children?: React.ReactNode
}

export function AuthenticatedLayout({ children }: AuthenticatedLayoutProps) {
  const defaultOpen = getCookie('sidebar_state') !== 'false'
  return (
    <SearchProvider>
      <LayoutProvider>
        <SidebarProvider
          defaultOpen={defaultOpen}
          className='bg-canvas has-data-[variant=inset]:bg-canvas'
        >
          <SkipToMain />
          <AppSidebar />
          <SidebarInset
            className={cn(
              // Set content container, so we can use container queries
              '@container/content min-w-0 overflow-hidden bg-pane',

              // Dual floating island: 20px pane radius + 1px hairline border on --canvas
              'md:peer-data-[variant=inset]:m-2.5 md:peer-data-[variant=inset]:ms-0 md:peer-data-[variant=inset]:rounded-pane md:peer-data-[variant=inset]:border md:peer-data-[variant=inset]:border-border md:peer-data-[variant=inset]:shadow-pane md:peer-data-[variant=inset]:peer-data-[collapsible=offcanvas]:ms-2.5 md:peer-data-[variant=inset]:peer-data-[state=collapsed]:ms-0',
              'md:peer-data-[variant=floating]:m-2.5 md:peer-data-[variant=floating]:ms-0 md:peer-data-[variant=floating]:rounded-pane md:peer-data-[variant=floating]:border md:peer-data-[variant=floating]:border-border md:peer-data-[variant=floating]:shadow-pane md:peer-data-[variant=floating]:peer-data-[collapsible=offcanvas]:ms-2.5',

              // Constrain height to the viewport (minus island vertical margins) so the
              // top HeaderBar stays fixed and only the content area below it scrolls.
              'h-svh md:peer-data-[variant=floating]:h-[calc(100svh-1.25rem)] md:peer-data-[variant=inset]:h-[calc(100svh-1.25rem)]'
            )}
          >
            {children ?? <Outlet />}
          </SidebarInset>
        </SidebarProvider>
      </LayoutProvider>
    </SearchProvider>
  )
}
