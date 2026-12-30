import { Link } from '@tanstack/react-router'
import { ArrowRight, Cloud, ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { OFFICIAL_CLOUD_FALLBACK } from '@/config/sponsors'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { useSidebar } from '@/components/ui/sidebar'
import { useAccountPool } from '@/features/accounts/api'

/**
 * Dynamic Quick Start / Cloud Fallback prompt placed above NavUser in the
 * sidebar footer. Reuses the shared useAccountPool query and renders nothing
 * while loading, lacking permissions, or once a v0 upstream is configured.
 */
export function SidebarCloudCta({ enabled }: { enabled: boolean }) {
  const { t } = useTranslation()
  const can = useCan()
  const canUse = enabled && can('account:read') && can('account:create')
  const { data, isPending } = useAccountPool({ enabled: canUse })
  const { state, isMobile, setOpenMobile } = useSidebar()
  const isRail = !isMobile && state === 'collapsed'

  if (!canUse || isPending || !data) return null

  const accounts = data.accounts
  const hasActiveV0 = accounts.some(
    (a) => a.authType === 'v0' && a.status !== 'disabled'
  )
  if (hasActiveV0) return null

  const isEmpty = accounts.length === 0
  const label = isEmpty
    ? t('Quick start · Managed Cloud')
    : t('Add Cloud Upstream')
  const subtitle = isEmpty
    ? t('Connect {{provider}} with a /v0 API key.', {
        provider: OFFICIAL_CLOUD_FALLBACK.name,
      })
    : t('Add a /v0 API key upstream to your account pool.')

  if (isRail) {
    return (
      <div className='mb-2 flex justify-center'>
        <Link
          to='/accounts'
          search={{ add: 'v0', preset: 'hum-cloud' }}
          onClick={() => setOpenMobile(false)}
          aria-label={label}
          title={label}
          className='flex size-10 shrink-0 items-center justify-center rounded-xl border border-primary/25 bg-primary/10 text-primary transition-colors hover:bg-primary/15 focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'
        >
          <Cloud className='size-4 fill-current' aria-hidden='true' />
        </Link>
      </div>
    )
  }

  return (
    <div
      className={cn(
        'mb-2 rounded-xl border transition-colors',
        isEmpty
          ? 'border-primary/25 bg-primary/[0.06] p-2.5'
          : 'border-border/80 bg-muted/45 px-2.5 py-2'
      )}
    >
      <Link
        to='/accounts'
        search={{ add: 'v0', preset: 'hum-cloud' }}
        onClick={() => setOpenMobile(false)}
        className='group flex items-start gap-2 rounded-lg focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none'
      >
        <span
          className={cn(
            'mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-lg',
            isEmpty
              ? 'bg-primary/15 text-primary'
              : 'bg-foreground/[0.07] text-foreground/80'
          )}
        >
          <Cloud className='size-3.5 fill-current' aria-hidden='true' />
        </span>
        <span className='min-w-0 flex-1'>
          <span className='flex items-center justify-between gap-1 text-xs leading-tight font-semibold text-foreground'>
            <span className='truncate'>{label}</span>
            <ArrowRight
              className='size-3 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5 group-hover:text-foreground'
              aria-hidden='true'
            />
          </span>
          <span className='mt-0.5 block text-[11px] leading-snug text-muted-foreground'>
            {subtitle}
          </span>
        </span>
      </Link>
      <div className='mt-1.5 flex items-center justify-between gap-2 pl-8 text-[11px]'>
        <span className='truncate text-muted-foreground/90'>
          {OFFICIAL_CLOUD_FALLBACK.name}
        </span>
        <a
          href={OFFICIAL_CLOUD_FALLBACK.registerUrl}
          target='_blank'
          rel='noopener noreferrer'
          className='inline-flex shrink-0 items-center gap-0.5 font-medium text-primary hover:underline'
        >
          {t('Get Key')}
          <ExternalLink className='size-2.5' aria-hidden='true' />
        </a>
      </div>
    </div>
  )
}
