import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { getMeQueryKey } from '@/client/@tanstack/react-query.gen'
import { verifyEmail } from '@/client/sdk.gen'
import { CircleCheck, CircleX, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { apiErrorMessage, hasErrorCode } from '@/lib/api-error'
import { cn } from '@/lib/utils'
import { buttonVariants } from '@/components/ui/button'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'

/** Target of the link in the verification email: /verify-email?token=… */
export function VerifyEmail() {
  const { t } = useTranslation()
  const { token } = useSearch({ from: '/(auth)/verify-email' })
  const queryClient = useQueryClient()

  const [result, setResult] = useState<
    { ok: true } | { ok: false; error: unknown } | null
  >(null)

  // Tokens are single-use: fire once, even under StrictMode's double effect.
  // A plain SDK call rather than useMutation, whose observer would detach
  // during StrictMode's simulated remount and never see the response.
  const started = useRef(false)
  useEffect(() => {
    if (!token || started.current) return
    started.current = true
    verifyEmail({ body: { token }, throwOnError: true })
      .then(() => {
        setResult({ ok: true })
        void queryClient.invalidateQueries({ queryKey: getMeQueryKey() })
      })
      .catch((error: unknown) => setResult({ ok: false, error }))
  }, [token, queryClient])

  const error = result && !result.ok ? result.error : null
  const invalid = !token || hasErrorCode(error, 'invalid_token')

  let icon = <Loader2 className='animate-spin text-muted-foreground' />
  let title = t('Verifying your email…')
  let description = ''
  if (result?.ok) {
    icon = <CircleCheck className='size-8 text-success' />
    title = t('Email verified')
    description = t('Your email address is confirmed. You can now sign in.')
  } else if (invalid) {
    icon = <CircleX className='size-8 text-destructive' />
    title = t('Link invalid or expired')
    description = t(
      'This verification link is invalid or has expired. Sign in to request a new one.'
    )
  } else if (error) {
    icon = <CircleX className='size-8 text-destructive' />
    title = t('Verification failed')
    description = apiErrorMessage(error)
  }

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <div className='flex size-8 items-center justify-center'>{icon}</div>
        <AuthHeader title={title} description={description} />
        {(invalid || result) && (
          <Link
            to='/sign-in'
            className={cn(buttonVariants(), 'h-10 w-full rounded-control')}
          >
            {t('Go to sign in')}
          </Link>
        )}
      </div>
    </AuthLayout>
  )
}
