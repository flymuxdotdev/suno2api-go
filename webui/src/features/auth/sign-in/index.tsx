import { useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { getAuthConfigOptions } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { safeRedirect } from '@/lib/session'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import { authLinkClassName } from '../lib/auth-styles'
import { SsoButton, SsoError } from './components/sso'
import { UserAuthForm } from './components/user-auth-form'

/**
 * Sign-in, as Casdoor lays it out: the password form, then "or" and the
 * single sign-on button. With single sign-on only, just the button; the
 * password form stays reachable at ?password=1 for super administrators.
 */
export function SignIn() {
  const { t } = useTranslation()
  const { redirect, sso_error, password } = useSearch({
    from: '/(auth)/sign-in',
  })
  const { data: config } = useQuery(getAuthConfigOptions())

  const sso = config?.ssoEnabled === true
  // Until the config is in, show the form: it is the common case.
  const showPassword = config?.passwordLoginEnabled !== false || password === 1

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <AuthHeader title={t('Welcome back')} className='mb-3' />
        {sso_error && <SsoError code={sso_error} />}

        {showPassword && <UserAuthForm redirectTo={redirect} />}
        {sso && showPassword && (
          <div className='flex items-center gap-3 text-xs text-muted-foreground uppercase'>
            <span className='h-px flex-1 bg-border' />
            {t('or')}
            <span className='h-px flex-1 bg-border' />
          </div>
        )}
        {sso && (
          <SsoButton
            label={config.ssoButtonLabel}
            redirect={safeRedirect(redirect)}
            primary={!showPassword}
          />
        )}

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
