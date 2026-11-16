import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useMutation } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { loginTotpMutation } from '@/client/@tanstack/react-query.gen'
import i18n from '@/i18n/config'
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, hasErrorCode } from '@/lib/api-error'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSlot,
  InputOTPSeparator,
} from '@/components/ui/input-otp'
import { useCompleteSignIn } from '../../use-complete-sign-in'

// Only one of the two inputs is mounted at a time, so either may be undefined.
type OtpValues = { code?: string; recoveryCode?: string }

type OtpFormProps = React.HTMLAttributes<HTMLFormElement> & {
  redirectTo?: string
}

export function OtpForm({ className, redirectTo, ...props }: OtpFormProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const completeSignIn = useCompleteSignIn()
  const [useRecovery, setUseRecovery] = useState(false)

  const form = useForm<OtpValues>({
    defaultValues: { code: '', recoveryCode: '' },
  })

  const verify = useMutation({
    ...loginTotpMutation(),
    meta: { skipSessionCheck: true },
    onError: async (err) => {
      if (hasErrorCode(err, 'login_expired')) {
        // The pending sign-in cookie is gone: start over.
        toast.error(apiErrorMessage(err))
        await navigate({ to: '/sign-in', search: { redirect: redirectTo } })
        return
      }
      if (hasErrorCode(err, 'totp_invalid')) {
        form.setError(useRecovery ? 'recoveryCode' : 'code', {
          message: apiErrorMessage(err),
        })
        return
      }
      handleServerError(err)
    },
  })

  // eslint-disable-next-line react-hooks/incompatible-library
  const code = form.watch('code') ?? ''
  const recoveryCode = (form.watch('recoveryCode') ?? '').trim()
  const ready = useRecovery ? recoveryCode !== '' : code.length === 6

  async function onSubmit() {
    if (!ready) {
      form.setError(useRecovery ? 'recoveryCode' : 'code', {
        message: useRecovery
          ? i18n.t('Please enter a recovery code.')
          : i18n.t('Please enter the 6-digit code.'),
      })
      return
    }
    const body = useRecovery ? { recoveryCode } : { code }
    const ok = await verify
      .mutateAsync({ body })
      .then(() => true)
      .catch(() => false)
    if (ok) await completeSignIn(redirectTo)
  }

  function toggleMode() {
    setUseRecovery((v) => !v)
    form.reset()
  }

  const isLoading = form.formState.isSubmitting

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid gap-2', className)}
        {...props}
      >
        {useRecovery ? (
          <FormField
            control={form.control}
            name='recoveryCode'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Recovery code')}</FormLabel>
                <FormControl>
                  <Input
                    autoComplete='one-time-code'
                    autoFocus
                    className='font-mono'
                    {...field}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        ) : (
          <FormField
            control={form.control}
            name='code'
            render={({ field }) => (
              <FormItem>
                <FormLabel className='sr-only'>
                  {t('One-Time Password')}
                </FormLabel>
                <FormControl>
                  <InputOTP
                    maxLength={6}
                    autoFocus
                    {...field}
                    containerClassName='justify-between sm:[&>[data-slot="input-otp-group"]>div]:w-12'
                  >
                    <InputOTPGroup>
                      <InputOTPSlot index={0} />
                      <InputOTPSlot index={1} />
                    </InputOTPGroup>
                    <InputOTPSeparator />
                    <InputOTPGroup>
                      <InputOTPSlot index={2} />
                      <InputOTPSlot index={3} />
                    </InputOTPGroup>
                    <InputOTPSeparator />
                    <InputOTPGroup>
                      <InputOTPSlot index={4} />
                      <InputOTPSlot index={5} />
                    </InputOTPGroup>
                  </InputOTP>
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        )}
        <Button className='mt-2' disabled={!ready || isLoading}>
          {isLoading && <Loader2 className='animate-spin' />}
          {t('Verify')}
        </Button>
        <Button
          type='button'
          variant='link'
          className='h-auto p-0 text-muted-foreground'
          onClick={toggleMode}
        >
          {useRecovery
            ? t('Use an authenticator code instead')
            : t('Use a recovery code instead')}
        </Button>
      </form>
    </Form>
  )
}
