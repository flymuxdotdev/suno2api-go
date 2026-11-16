import { UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useMe } from '@/lib/session'
import { AppHeader } from '@/components/layout/app-header'
import { Main } from '@/components/layout/main'
import { TitledCard } from '@/components/titled-card'
import { PasswordCard } from '../security/change-password'
import { TwoFactorCard } from '../security/two-factor'
import { ProfileForm } from './profile-form'
import { ProfileHeader } from './profile-header'

export function Profile() {
  const { t } = useTranslation()
  // `me` is loaded by the _authenticated route guard.
  const { data: me } = useMe()

  return (
    <>
      <AppHeader />
      <Main className='flex flex-col gap-4 sm:gap-6'>
        {me && (
          <>
            <ProfileHeader me={me} />
            {/* Wide screens: the account on the left, sign-in security on
                the right. */}
            <div className='grid gap-4 sm:gap-6 lg:grid-cols-2 lg:items-start'>
              <TitledCard
                icon={<UserRound />}
                title={t('Basic information')}
                description={t('How you appear in the app.')}
              >
                <ProfileForm me={me} />
              </TitledCard>
              <div className='flex flex-col gap-4 sm:gap-6'>
                <PasswordCard />
                <TwoFactorCard />
              </div>
            </div>
          </>
        )}
      </Main>
    </>
  )
}
