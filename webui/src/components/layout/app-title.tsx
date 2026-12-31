import { Link } from '@tanstack/react-router'
import { PanelLeft } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import mark from '@/assets/brand/suno2api-mark.png'
import { cn } from '@/lib/utils'
import { useLayout } from '@/context/layout-provider'
import { useSidebar } from '@/components/ui/sidebar'

/**
 * Minimal sidebar header: Suno2API brand mark + Unbounded 800 wordmark on the
 * left (mark only when collapsed to the icon rail) and the single PanelLeft
 * collapse trigger on the right.
 */
export function AppTitle() {
  const { t } = useTranslation()
  const { state, isMobile, toggleSidebar, setOpenMobile } = useSidebar()
  const { collapsible } = useLayout()
  const isRail = !isMobile && state === 'collapsed' && collapsible === 'icon'
  const canCollapse = isMobile || collapsible !== 'none'
  const toggleLabel = isRail ? t('Expand sidebar') : t('Collapse sidebar')

  return (
    <div
      className={cn(
        'flex items-center justify-between px-2.5',
        isRail && 'flex-col gap-2.5 px-0'
      )}
    >
      <Link
        to='/'
        aria-label='Suno2API'
        onClick={() => setOpenMobile(false)}
        className='inline-flex min-w-0 items-center text-foreground'
      >
        <div
          data-slot='admin-logo'
          className='inline-flex items-center gap-2 font-logo text-[15px] leading-none font-extrabold tracking-[-0.02em] whitespace-nowrap sm:text-[16px]'
        >
          <img
            src={mark}
            alt=''
            aria-hidden='true'
            width={128}
            height={128}
            className='size-6 shrink-0 rounded-[7px]'
          />
          <span className={cn(isRail && 'hidden')}>Suno2API</span>
        </div>
      </Link>
      {canCollapse && (
        <button
          type='button'
          aria-controls='admin-navigation'
          aria-expanded={!isRail}
          aria-label={toggleLabel}
          title={toggleLabel}
          onClick={toggleSidebar}
          className='inline-flex size-6 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:border-focus-border focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'
        >
          <PanelLeft className='size-4' aria-hidden='true' />
        </button>
      )}
    </div>
  )
}
