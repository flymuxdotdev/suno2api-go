import { Link, useRouterState } from '@tanstack/react-router'
import { BookOpen, ChevronsLeft, ChevronsRight, Home } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { useLayout } from '@/context/layout-provider'
import { Button } from '@/components/ui/button'
import { Separator } from '@/components/ui/separator'
import { useSidebar } from '@/components/ui/sidebar'
import { ThemeSwitch } from '@/components/theme-switch'

// Interactive API reference served by the backend (authenticated Swagger UI).
const DOCS_URL = '/swagger'

const iconButton = 'scale-95 rounded-full'

/**
 * Tool row under the account menu: home, docs, light/dark and collapse.
 * When the sidebar is collapsed to icons only the expand button remains.
 */
export function NavFooter() {
  const { t } = useTranslation()
  const { state, isMobile, toggleSidebar, setOpenMobile } = useSidebar()
  const { collapsible } = useLayout()
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  // collapsible='none' pins the sidebar open on desktop; the mobile drawer
  // can always be closed.
  const canCollapse = isMobile || collapsible !== 'none'

  if (state === 'collapsed' && !isMobile) {
    return (
      <div className='flex flex-col items-center gap-1 border-t pt-2'>
        <Button
          variant='ghost'
          size='icon'
          className='rounded-full'
          onClick={toggleSidebar}
          aria-label={t('Expand sidebar')}
          title={t('Expand sidebar')}
        >
          <ChevronsRight className='size-[1.2rem]' />
        </Button>
      </div>
    )
  }

  return (
    <div className='flex items-center gap-1 border-t px-1 pt-2'>
      <Button
        asChild
        variant='ghost'
        size='icon'
        className={cn(iconButton, pathname === '/' && 'bg-muted')}
        title={t('Home')}
      >
        <Link to='/' onClick={() => setOpenMobile(false)}>
          <Home className='size-[1.2rem]' />
          <span className='sr-only'>{t('Home')}</span>
        </Link>
      </Button>
      <Button
        asChild
        variant='ghost'
        size='icon'
        className={iconButton}
        title={t('Docs')}
      >
        <a href={DOCS_URL} target='_blank' rel='noopener noreferrer'>
          <BookOpen className='size-[1.2rem]' />
          <span className='sr-only'>{t('Docs')}</span>
        </a>
      </Button>
      <div className='flex-1' />
      <Separator orientation='vertical' className='h-4' />
      <ThemeSwitch />
      {canCollapse && (
        <Button
          variant='ghost'
          size='icon'
          className={iconButton}
          onClick={toggleSidebar}
          aria-label={t('Collapse sidebar')}
          title={t('Collapse sidebar')}
        >
          <ChevronsLeft className='size-[1.2rem]' />
        </Button>
      )}
    </div>
  )
}
