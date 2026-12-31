import { Link, useRouterState } from '@tanstack/react-router'
import { BookOpen, House } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { formatAppVersion } from '@/lib/version'
import { useSidebar } from '@/components/ui/sidebar'
import { ThemeSwitch } from '@/components/theme-switch'
import { SystemUpdateBadge } from './system-update-badge'

// Interactive API reference served by the backend (authenticated Swagger UI).
const DOCS_URL: string = '/swagger'

const toolButtonClass =
  'inline-flex size-7 items-center justify-center rounded-lg text-muted-foreground/85 transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:border-focus-border focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'

/**
 * Lower tier of the sidebar footer: centered monochrome utility row with
 * home, docs (when configured), target-state theme toggle, and version/update
 * indicator.
 */
export function NavFooter({
  version = __APP_VERSION__,
  checkUpdates = false,
}: {
  version?: string
  checkUpdates?: boolean
} = {}) {
  const { t } = useTranslation()
  const { state, isMobile, setOpenMobile } = useSidebar()
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const isRail = !isMobile && state === 'collapsed'
  const versionLabel = formatAppVersion(version)

  return (
    <div
      className={cn(
        'flex items-center justify-center gap-1.5 pt-1 text-muted-foreground',
        isRail && 'flex-col gap-2 pt-2.5'
      )}
    >
      <Link
        to='/'
        aria-label={t('Home')}
        title={t('Home')}
        onClick={() => setOpenMobile(false)}
        className={cn(
          toolButtonClass,
          pathname === '/' && 'bg-foreground/5 text-foreground'
        )}
      >
        <House strokeWidth={1.9} className='size-4' aria-hidden='true' />
      </Link>
      {DOCS_URL && (
        <a
          href={DOCS_URL}
          target='_blank'
          rel='noopener noreferrer'
          aria-label={t('Docs')}
          title={t('Docs')}
          className={toolButtonClass}
        >
          <BookOpen strokeWidth={1.9} className='size-4' aria-hidden='true' />
        </a>
      )}
      <span
        aria-hidden='true'
        className={cn(
          'shrink-0 bg-foreground/15',
          isRail ? 'h-px w-4' : 'h-3.5 w-px'
        )}
      />
      <ThemeSwitch
        side={isRail ? 'right' : 'top'}
        align='center'
        className='size-7 rounded-lg text-muted-foreground/85 hover:bg-foreground/5 hover:text-foreground'
      />
      {!isRail && (checkUpdates || versionLabel) && (
        <>
          <span
            aria-hidden='true'
            className='h-3.5 w-px shrink-0 bg-foreground/15'
          />
          {checkUpdates ? (
            <SystemUpdateBadge version={version} />
          ) : (
            <span className='shrink-0 text-[11px] font-medium whitespace-nowrap text-muted-foreground tabular-nums'>
              {versionLabel}
            </span>
          )}
        </>
      )}
    </div>
  )
}
