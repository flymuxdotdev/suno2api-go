import { LanguageSwitcher } from '@/components/language-switcher'
import { Search } from '@/components/search'
import { AppBreadcrumbs } from './app-breadcrumbs'
import { Header } from './header'

/**
 * Minimal top workspace bar: breadcrumbs on the left; ⌘K search trigger and
 * language switcher on the right. The account menu and theme toggle live in
 * the sidebar footer.
 */
export function AppHeader({ fixed }: { fixed?: boolean }) {
  return (
    <Header fixed={fixed}>
      <div className='flex min-w-0 flex-1 items-center'>
        <AppBreadcrumbs />
      </div>
      <div className='flex shrink-0 items-center gap-1 sm:gap-1.5'>
        {/* Just the icon on phones. */}
        <Search className='w-8 flex-none rounded-control border-transparent bg-transparent text-xs text-muted-foreground hover:bg-surface-hover hover:text-foreground sm:w-44 sm:border-border sm:bg-surface lg:w-52 [&>span]:hidden sm:[&>span]:inline' />
        <LanguageSwitcher />
      </div>
    </Header>
  )
}
