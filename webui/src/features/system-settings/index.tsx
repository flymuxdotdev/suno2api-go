import { useQuery } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { getSystemSettingsOptions } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { findSettingsSection } from './sections'

const route = getRouteApi('/_authenticated/system-settings/$category/$section')

/** One settings section's page; the route has checked that it exists. */
export function SystemSettings() {
  const { t } = useTranslation()
  const { category, section } = route.useParams()
  const can = useCan()
  const settings = useQuery(getSystemSettingsOptions())
  const found = findSettingsSection(category, section)
  if (!found) return null

  const data = settings.data
  return (
    <>
      <AppHeader fixed />

      <SectionPage title={t(found.section.title)}>
        {data ? (
          // Keyed so moving between sections starts a fresh form.
          <div key={`${category}/${section}`}>
            {found.section.render({
              settings: {
                auth: {
                  registrationEnabled: data.auth.registrationEnabled ?? true,
                  emailVerificationRequired:
                    data.auth.emailVerificationRequired ?? true,
                },
              },
              readOnly: !can('setting:update'),
            })}
          </div>
        ) : (
          <p className='text-sm text-muted-foreground'>
            {settings.isError ? t('Something went wrong!') : t('Loading...')}
          </p>
        )}
      </SectionPage>
    </>
  )
}
