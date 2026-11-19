import type { ReactNode } from 'react'
import { Construction } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'

type PlaceholderPageProps = {
  /** i18n key; the page title, matching its sidebar item. */
  title: string
  /** i18n key; what the page will hold. */
  description: string
  icon: ReactNode
}

/**
 * A menu entry's page before its feature exists: the title and a short note
 * on what will go here. Replace it with the feature's page when it lands.
 */
export function PlaceholderPage({
  title,
  description,
  icon,
}: PlaceholderPageProps) {
  const { t } = useTranslation()
  return (
    <>
      <AppHeader />
      <SectionPage title={t(title)}>
        <div className='flex min-h-80 flex-col items-center justify-center gap-3 rounded-xl border border-dashed px-6 py-12 text-center'>
          <span className='flex size-12 items-center justify-center rounded-xl bg-primary/10 text-primary [&>svg]:size-6'>
            {icon}
          </span>
          <p className='max-w-md text-sm text-muted-foreground'>
            {t(description)}
          </p>
          <span className='inline-flex items-center gap-1.5 text-xs text-muted-foreground'>
            <Construction className='size-3.5' />
            {t('Coming soon')}
          </span>
        </div>
      </SectionPage>
    </>
  )
}
