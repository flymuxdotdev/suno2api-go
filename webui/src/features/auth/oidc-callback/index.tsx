import { useEffect, useRef, useState } from 'react'
import { Link, useSearch } from '@tanstack/react-router'
import { finishOidc } from '@/client/sdk.gen'
import { CircleX, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { apiErrorMessage } from '@/lib/api-error'
import { cn } from '@/lib/utils'
import { buttonVariants } from '@/components/ui/button'
import { AuthLayout } from '../auth-layout'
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

  return (
    <AuthLayout>
      {failedError ? (
        <div className='flex w-full flex-col gap-5'>
          <div className='flex items-center gap-2.5'>
            <CircleX className='size-5 shrink-0 text-destructive' />
            <h1 className='font-display text-lg font-semibold tracking-tight text-foreground'>
              {t('Sign-in failed')}
            </h1>
          </div>
          <p className='text-sm leading-6 text-muted-foreground'>
            {apiErrorMessage(failedError)}
          </p>
          <Link
            to='/sign-in'
            className={cn(buttonVariants(), 'h-10 w-full rounded-control')}
          >
            {t('Go to sign in')}
          </Link>
        </div>
      ) : (
        <div className='flex w-full flex-col items-center justify-center gap-3 py-6 text-center'>
          <Loader2 className='size-6 animate-spin text-muted-foreground' />
          <h1 className='text-base font-medium text-foreground'>
            {t('Completing sign-in…')}
          </h1>
        </div>
      )}
    </AuthLayout>
  )
}
