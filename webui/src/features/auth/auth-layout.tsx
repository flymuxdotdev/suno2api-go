import { Link } from '@tanstack/react-router'
import mark from '@/assets/brand/suno2api-mark.png'
import { LanguageSwitcher } from '@/components/language-switcher'

type AuthLayoutProps = {
  children: React.ReactNode
}

/**
 * Single-column auth frame: a 14px pane card centred over the Analog Warmth /
 * Crisp Studio canvas with subtle ambient glow.
 */
export function AuthLayout({ children }: AuthLayoutProps) {
  return (
    <div className='relative flex min-h-svh flex-col bg-canvas bg-(image:--auth-glow)'>
      <div className='relative flex min-w-0 flex-1 flex-col px-6 py-6 md:px-10 md:py-8'>
        <header className='flex items-center justify-between gap-4'>
          <Link
            to='/'
            className='inline-flex h-9 shrink-0 items-center gap-2 rounded-control font-logo text-[16px] leading-none font-extrabold tracking-[-0.02em] text-foreground transition-opacity hover:opacity-80 focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'
            aria-label='Suno2API'
          >
            <img
              src={mark}
              alt=''
              aria-hidden='true'
              width={128}
              height={128}
              className='size-6 shrink-0 rounded-[7px]'
            />
            <span>Suno2API</span>
          </Link>
          <LanguageSwitcher />
        </header>
        <main className='flex flex-1 items-center justify-center py-12'>
          <div className='flex w-full max-w-[448px] flex-col rounded-[14px] border border-border bg-pane px-6 py-8 shadow-floating sm:px-10 sm:py-10'>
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
