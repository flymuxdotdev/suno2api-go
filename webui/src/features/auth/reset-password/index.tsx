import { useState } from 'react'
import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { resetPasswordMutation } from '@/client/@tanstack/react-query.gen'
import i18n from '@/i18n/config'
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { hasErrorCode } from '@/lib/api-error'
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
import { PasswordInput } from '@/components/password-input'
import { AuthLayout } from '../auth-layout'
import { AuthHeader } from '../components/auth-header'
import {
  authInputClassName,
  authLinkClassName,
  authPrimaryButtonClassName,
} from '../lib/auth-styles'
import { passwordSchema } from '../password'

// Messages are resolved lazily so they follow the current language.
const formSchema = z
  .object({
    password: passwordSchema(),
    confirmPassword: z
      .string()
      .min(1, { error: () => i18n.t('Please confirm your password.') }),
  })
  .refine((data) => data.password === data.confirmPassword, {
    error: () => i18n.t("Passwords don't match."),
    path: ['confirmPassword'],
  })

type State = 'form' | 'done' | 'invalid'

export function ResetPassword() {
  const { t } = useTranslation()
  const { token } = useSearch({ from: '/(auth)/reset-password' })
  const [state, setState] = useState<State>(token ? 'form' : 'invalid')

  const form = useForm<z.infer<typeof formSchema>>({
    resolver: zodResolver(formSchema),
    defaultValues: { password: '', confirmPassword: '' },
  })

  const reset = useMutation({
    ...resetPasswordMutation(),
    onError: (error) => {
      if (hasErrorCode(error, 'invalid_token')) setState('invalid')
      else handleServerError(error)
    },
  })

  async function onSubmit({ password }: z.infer<typeof formSchema>) {
    const ok = await reset
      .mutateAsync({ body: { token: token ?? '', password } })
      .then(() => true)
      .catch(() => false)
    if (ok) setState('done')
  }

  const isLoading = form.formState.isSubmitting

  return (
    <AuthLayout>
      <div className='flex w-full flex-col gap-6'>
        <AuthHeader
          title={
            state === 'done'
              ? t('Password updated')
              : state === 'invalid'
                ? t('Link invalid or expired')
                : t('Set a new password')
          }
          description={
            state === 'done'
              ? t('Your password has been changed. Sign in with the new one.')
              : state === 'invalid'
                ? t(
                    'This password reset link is invalid or has expired. Request a new one.'
                  )
                : t('Choose a new password for your account.')
          }
        />
        {state === 'form' && (
          <Form {...form}>
            <form onSubmit={form.handleSubmit(onSubmit)} className='grid gap-5'>
              <FormField
                control={form.control}
                name='password'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('New password')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        autoComplete='new-password'
                        inputClassName={cn(authInputClassName, 'pe-10')}
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='confirmPassword'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Confirm Password')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        autoComplete='new-password'
                        inputClassName={cn(authInputClassName, 'pe-10')}
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <Button
                type='submit'
                className={cn(authPrimaryButtonClassName, 'mt-1')}
                disabled={isLoading}
              >
                {isLoading && <Loader2 className='animate-spin' />}
                {t('Update password')}
              </Button>
            </form>
          </Form>
        )}
        <p className='text-center text-sm text-muted-foreground'>
          {state === 'invalid' ? (
            <Link to='/forgot-password' className={authLinkClassName}>
              {t('Request a new link')}
            </Link>
          ) : (
            <Link to='/sign-in' className={authLinkClassName}>
              {t('Back to sign in')}
            </Link>
          )}
        </p>
      </div>
    </AuthLayout>
  )
}
