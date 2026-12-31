import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { getAuthConfigOptions } from '@/client/@tanstack/react-query.gen'
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import { authLinkClassName } from '../lib/auth-styles'
import { ResendVerificationButton } from '../resend-verification'
import { useCompleteSignIn } from '../use-complete-sign-in'
import { SignUpForm } from './components/sign-up-form'

export function SignUp() {
  const { t } = useTranslation()
  const config = useQuery(getAuthConfigOptions())
  const completeSignIn = useCompleteSignIn()
  const [sentTo, setSentTo] = useState<string | null>(null)

  let content: React.ReactNode
  if (config.isPending) {
    content = (
      <div className='flex justify-center py-6'>
        <Loader2 className='animate-spin text-muted-foreground' />
      </div>
    )
  } else if (sentTo) {
    content = (
      <>
        <AuthHeader
          title={t('Check your inbox')}
          description={t(
            'We sent a verification link to {{email}}. Open it to activate your account, then sign in.',
            { email: sentTo }
          )}
          className='mb-6'
        />
        <ResendVerificationButton email={sentTo} />
        <p className='mt-6 text-center text-sm text-muted-foreground'>
          {t('Already have an account?')}{' '}
          <Link to='/sign-in' className={authLinkClassName}>
            {t('Sign In')}
          </Link>
        </p>
      </>
    )
  } else if (!config.data?.registrationEnabled) {
    content = (
      <AuthHeader
        title={t('Registration is closed')}
        description={t(
          'New accounts cannot be created at the moment. Ask an administrator for an account.'
        )}
        className='mb-6'
      />
    )
  } else {
    content = (
      <div className='flex w-full flex-col gap-5'>
        <SignUpForm
          onRegistered={(status, email) => {
            if (status === 'verification_sent') setSentTo(email)
            else void completeSignIn()
          }}
        />
        <p className='text-center text-sm text-muted-foreground'>
          {t('Already have an account?')}{' '}
          <Link to='/sign-in' className={authLinkClassName}>
            {t('Sign In')}
          </Link>
        </p>
      </div>
    )
  }

  return <AuthLayout>{content}</AuthLayout>
}
