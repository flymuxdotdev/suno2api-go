import { Link } from '@tanstack/react-router'
import logo from '@/assets/brand/suno2api-logo.webp'
import { LanguageSwitcher } from '@/components/language-switcher'

type AuthLayoutProps = {
  children: React.ReactNode
}

/**
 * Single-column auth frame: the form sits in a card centred over a grid in
 * the primary colour that fades out from behind it.
 */
export function AuthLayout({ children }: AuthLayoutProps) {
  return (
    <div className='relative flex min-h-svh flex-col bg-background'>
      {/* fixed to the viewport so a long sign-up form scrolls over the grid
          instead of stretching it */}
      <div
        aria-hidden
        className='pointer-events-none fixed inset-0 bg-[linear-gradient(color-mix(in_oklab,var(--primary)_9%,transparent)_1px,transparent_1px),linear-gradient(90deg,color-mix(in_oklab,var(--primary)_9%,transparent)_1px,transparent_1px)] [mask-image:radial-gradient(ellipse_80%_60%_at_50%_30%,black_30%,transparent_100%)] bg-[size:48px_48px] opacity-70'
      />
      <div className='relative flex min-w-0 flex-1 flex-col px-6 py-6 md:px-10 md:py-8'>
        <header className='flex items-center justify-between gap-4'>
          <Link
            to='/'
            className='flex h-9 max-w-28 min-w-0 shrink-0 items-center overflow-hidden transition-opacity hover:opacity-80'
            aria-label='Suno2API'
          >
            <img
              src={logo}
              alt='Suno2API'
              width={989}
              height={200}
              className='h-5 w-auto max-w-full object-contain'
            />
          </Link>
          <LanguageSwitcher />
        </header>
        <main className='flex flex-1 items-center justify-center py-12'>
          {/* the card keeps the grid from running through the fields; a phone
              has no room for it, so there the form sits on the page */}
          <div className='flex w-full max-w-[448px] flex-col sm:rounded-3xl sm:border sm:bg-card sm:px-10 sm:py-10 sm:shadow-[0_24px_64px_-32px_rgba(15,23,42,0.28)] dark:sm:shadow-[0_24px_64px_-32px_rgba(0,0,0,0.7)]'>
            {children}
          </div>
        </main>
        <footer className='text-center text-[13px] text-muted-foreground'>
          © {new Date().getFullYear()} Suno2API
        </footer>
      </div>
    </div>
  )
}
