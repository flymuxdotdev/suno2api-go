import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import mark from '@/assets/brand/suno2api-mark.png'
import { cn } from '@/lib/utils'
import { formatAppVersion } from '@/lib/version'
import { LanguageSwitcher } from '@/components/language-switcher'
import { ThemeSwitch } from '@/components/theme-switch'

type AuthLayoutProps = {
  children: React.ReactNode
}

const waveformBars = [
  'h-3',
  'h-6',
  'h-4',
  'h-9',
  'h-6',
  'h-11',
  'h-7',
  'h-5',
  'h-8',
  'h-4',
  'h-6',
  'h-3',
] as const

function BrandMark() {
  return (
    <div
      data-slot='admin-logo'
      className='inline-flex h-8 shrink-0 items-center gap-2 font-logo text-[15px] leading-none font-extrabold tracking-[-0.02em] text-foreground sm:text-[16px]'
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
    </div>
  )
}

function BrandLink() {
  return (
    <Link
      to='/'
      className='inline-flex shrink-0 items-center rounded-control transition-opacity hover:opacity-80 focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'
      aria-label='Suno2API'
    >
      <BrandMark />
    </Link>
  )
}

function AuthBrandShowcase() {
  const { t } = useTranslation()
  const versionLabel = formatAppVersion(__APP_VERSION__)

  return (
    <aside
      aria-label={t('Gateway Console')}
      className='relative hidden flex-col justify-between overflow-hidden border-e border-border bg-surface/65 bg-(image:--auth-panel-glow) p-10 lg:flex'
    >
      <div className='flex items-center justify-between gap-3'>
        <BrandLink />
        <span className='rounded-control border border-border bg-pane/70 px-2.5 py-1 text-[11px] font-medium text-muted-foreground'>
          {t('Gateway Console')}
        </span>
      </div>

      <div className='my-auto space-y-6 py-10'>
        <div
          aria-hidden='true'
          className='inline-flex items-end gap-1.5 rounded-[14px] border border-border bg-pane/75 px-4 py-3.5 shadow-pane'
        >
          {waveformBars.map((height, index) => (
            <span
              key={index}
              className={cn(
                'w-1 rounded-full transition-colors',
                height,
                index >= 3 && index <= 6 ? 'bg-primary' : 'bg-foreground/20'
              )}
            />
          ))}
        </div>

        <div className='space-y-2.5'>
          <h2 className='font-display text-2xl leading-snug font-semibold tracking-tight text-foreground'>
            {t('Suno2API Gateway Console')}
          </h2>
          <p className='max-w-[34ch] text-sm leading-relaxed text-muted-foreground'>
            {t(
              'Manage upstream Suno accounts, client API keys, proxy routing, and usage analytics in one place.'
            )}
          </p>
        </div>
      </div>

      <div className='flex items-center justify-between border-t border-border/80 pt-4 text-xs text-muted-foreground'>
        <span>© {new Date().getFullYear()} Suno2API</span>
        {versionLabel && (
          <span className='font-medium tabular-nums'>{versionLabel}</span>
        )}
      </div>
    </aside>
  )
}

/**
 * Dual-column floating auth island on desktop (lg+) with a warm-glow brand
 * showcase on the left and the auth form on the right; collapses cleanly to a
 * centered single-column floating card on smaller screens.
 */
export function AuthLayout({ children }: AuthLayoutProps) {
  const { t } = useTranslation()

  return (
    <div className='relative flex min-h-dvh flex-col bg-canvas bg-(image:--auth-glow)'>
      <div className='fixed top-4 right-4 z-20 flex items-center gap-1 rounded-control border border-border bg-pane/85 p-1 shadow-pane backdrop-blur-md sm:top-6 sm:right-6'>
        <LanguageSwitcher />
        <ThemeSwitch side='bottom' align='end' />
      </div>

      <main className='flex flex-1 items-center justify-center px-4 py-16 sm:px-6 sm:py-12'>
        <div className='grid w-full max-w-[440px] overflow-hidden rounded-pane border border-border bg-pane shadow-floating lg:max-w-[900px] lg:grid-cols-[minmax(0,1.02fr)_minmax(0,1fr)]'>
          <AuthBrandShowcase />
          <div className='flex min-w-0 flex-col justify-center p-6 sm:p-10'>
            <div className='mb-6 flex items-center justify-between gap-2 lg:hidden'>
              <BrandMark />
              <span className='text-xs text-muted-foreground'>
                {t('Gateway Console')}
              </span>
            </div>
            {children}
          </div>
        </div>
      </main>
    </div>
  )
}
