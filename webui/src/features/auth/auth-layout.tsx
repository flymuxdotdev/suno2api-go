import { Link } from '@tanstack/react-router'
import logo from '@/assets/brand/substudio-logo.webp'
import { LanguageSwitcher } from '@/components/language-switcher'
import { AuthShowcase } from './components/auth-showcase'

type AuthLayoutProps = {
  children: React.ReactNode
}

/**
 * Two-column auth frame: the form column on the left and, from the lg
 * breakpoint, a brand panel that stays in view while the form scrolls.
 */
export function AuthLayout({ children }: AuthLayoutProps) {
  return (
    <div className='grid min-h-svh bg-background lg:grid-cols-2'>
      <div className='flex min-w-0 flex-col px-6 py-6 md:px-10 md:py-8'>
        <header className='flex items-center justify-between gap-4'>
          <Link
            to='/'
            className='flex h-9 max-w-28 min-w-0 shrink-0 items-center overflow-hidden transition-opacity hover:opacity-80'
            aria-label='SubStudio'
          >
            <img
              src={logo}
              alt='SubStudio'
              width={942}
              height={144}
              className='h-5 w-auto max-w-full object-contain'
            />
          </Link>
          <LanguageSwitcher />
        </header>
        <main className='flex flex-1 items-center justify-center py-12'>
          <div className='flex w-full max-w-[400px] flex-col'>{children}</div>
        </main>
        <footer className='text-center text-[13px] text-muted-foreground lg:text-left'>
          © {new Date().getFullYear()} SubStudio
        </footer>
      </div>
      <aside className='sticky top-0 hidden h-svh p-3 lg:block'>
        <AuthShowcase />
      </aside>
    </div>
  )
}
