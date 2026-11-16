import { useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { getAuthConfigOptions } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { AuthLayout } from '../auth-layout'
import { authLinkClassName } from '../lib/auth-styles'
import { UserAuthForm } from './components/user-auth-form'

export function SignIn() {
  const { t } = useTranslation()
  const { redirect } = useSearch({ from: '/(auth)/sign-in' })
  const { data: config } = useQuery(getAuthConfigOptions())

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <UserAuthForm redirectTo={redirect} />

        {config?.registrationEnabled && (
          <p className='text-center text-sm text-muted-foreground'>
            {t("Don't have an account?")}{' '}
            <Link to='/sign-up' className={authLinkClassName}>
              {t('Sign Up')}
            </Link>
          </p>
        )}
      </div>
    </AuthLayout>
  )
}
