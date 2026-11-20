import { useQuery } from '@tanstack/react-query'
import { getSystemSettingsOptions } from '@/client/@tanstack/react-query.gen'
import { KeyRound, Shield } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { TitledCard } from '@/components/titled-card'
import { AuthSettingsForm } from './auth-settings-form'
import { OidcSettingsForm } from './oidc-settings-form'

/**
 * The system settings: one page, as in kiro2api. Related fields go in groups
 * on this page; a settings area big enough to need a page of its own gets a
 * menu item in the sidebar group it belongs to, not a nested settings nav.
 */
export function SystemSettings() {
  const { t } = useTranslation()
  const can = useCan()
  const settings = useQuery(getSystemSettingsOptions())
  const data = settings.data

  return (
    <>
      <AppHeader fixed />

      <SectionPage title={t('System Settings')}>
        {data ? (
          <div className='flex flex-col gap-4 sm:gap-6'>
            <TitledCard
              icon={<Shield />}
              title={t('Registration and sign-in')}
              description={t('Who can create an account and how they sign in.')}
            >
              <AuthSettingsForm
                settings={{
                  registrationEnabled: data.auth.registrationEnabled ?? true,
                  emailVerificationRequired:
                    data.auth.emailVerificationRequired ?? true,
                }}
                readOnly={!can('setting:update')}
              />
            </TitledCard>
            <TitledCard
              icon={<KeyRound />}
              title={t('Single sign-on (OIDC)')}
              description={t(
                'Let people sign in with your identity provider, such as Casdoor or Keycloak.'
              )}
            >
              <OidcSettingsForm
                settings={data.oidc}
                readOnly={!can('setting:update')}
              />
            </TitledCard>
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
