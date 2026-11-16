import { ConfigDrawer } from '@/components/config-drawer'
import { LanguageSwitcher } from '@/components/language-switcher'
import { Search } from '@/components/search'
import { AppBreadcrumbs } from './app-breadcrumbs'
import { Header } from './header'

/**
 * The standard page header: breadcrumbs on the left; search, language and
 * theme settings on the right. The account menu and the light/dark switch
 * live in the sidebar footer.
 */
export function AppHeader({ fixed }: { fixed?: boolean }) {
  return (
    <Header fixed={fixed}>
      <div className='ms-1 flex min-w-0 flex-1 items-center'>
        <AppBreadcrumbs />
      </div>
      <div className='flex shrink-0 items-center gap-1 sm:gap-2'>
        {/* Just the icon on phones. */}
        <Search className='w-8 flex-none [&>span]:hidden sm:[&>span]:inline' />
        <LanguageSwitcher />
        <ConfigDrawer />
      </div>
    </Header>
  )
}
