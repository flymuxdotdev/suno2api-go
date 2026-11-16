import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import { authLinkClassName } from '../lib/auth-styles'
import { ForgotPasswordForm } from './components/forgot-password-form'

export function ForgotPassword() {
  const { t } = useTranslation()
  const [sentTo, setSentTo] = useState<string | null>(null)

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <AuthHeader
          title={sentTo ? t('Check your inbox') : t('Forgot Password')}
          description={
            sentTo
              ? t(
                  'If an account exists for {{email}}, we sent it a link to reset the password. The link expires soon.',
                  { email: sentTo }
                )
              : t(
                  'Enter your registered email and we will send you a link to reset your password.'
                )
          }
        />
        {!sentTo && <ForgotPasswordForm onSent={setSentTo} />}
        <p className='text-center text-sm text-muted-foreground'>
          <Link to='/sign-in' className={authLinkClassName}>
            {t('Back to sign in')}
          </Link>
        </p>
      </div>
    </AuthLayout>
  )
}
