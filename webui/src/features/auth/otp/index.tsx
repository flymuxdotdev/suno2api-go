import { Link, useSearch } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import { authLinkClassName } from '../lib/auth-styles'
import { OtpForm } from './components/otp-form'

export function Otp() {
  const { t } = useTranslation()
  const { redirect } = useSearch({ from: '/(auth)/otp' })
  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <AuthHeader
          title={t('Two-factor Authentication')}
          description={t('Enter the 6-digit code from your authenticator app.')}
        />
        <OtpForm redirectTo={redirect} />
        <p className='text-center text-sm text-muted-foreground'>
          <Link
            to='/sign-in'
            search={{ redirect }}
            className={authLinkClassName}
          >
            {t('Back to sign in')}
          </Link>
        </p>
      </div>
    </AuthLayout>
  )
}
