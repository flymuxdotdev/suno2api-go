import { useEffect, useRef, useState } from 'react'
import { Link, useSearch } from '@tanstack/react-router'
import { finishOidc } from '@/client/sdk.gen'
import { CircleX, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { apiErrorMessage } from '@/lib/api-error'
import { buttonVariants } from '@/components/ui/button'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import { useCompleteSignIn } from '../use-complete-sign-in'

/** Target of the OIDC provider redirect: /auth/oidc/callback?code=...&state=... */
export function OidcCallback() {
  const { t } = useTranslation()
  const { code, state, error } = useSearch({
    from: '/(auth)/auth/oidc/callback',
  })
  const completeSignIn = useCompleteSignIn()
  const [failedError, setFailedError] = useState<unknown>(null)

  // State and authorization code are single-use: fire once even under StrictMode.
  const started = useRef(false)
  useEffect(() => {
    if (started.current) return
    started.current = true
    finishOidc({
      body: {
        code: code ?? '',
        state: state ?? '',
        error: error ?? '',
      },
      throwOnError: true,
    })
      .then(({ data }) => completeSignIn(data.redirect))
      .catch((err: unknown) => setFailedError(err))
  }, [code, state, error, completeSignIn])

  const icon = failedError ? (
    <CircleX className='size-8 text-destructive' />
  ) : (
    <Loader2 className='animate-spin text-muted-foreground' />
  )
  const title = failedError ? t('Sign-in failed') : t('Completing sign-in…')
  const description = failedError ? apiErrorMessage(failedError) : ''

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <div className='flex size-8 items-center justify-center'>{icon}</div>
        <AuthHeader title={title} description={description} />
        {Boolean(failedError) && (
          <Link to='/sign-in' className={buttonVariants()}>
            {t('Go to sign in')}
          </Link>
        )}
      </div>
    </AuthLayout>
  )
}
