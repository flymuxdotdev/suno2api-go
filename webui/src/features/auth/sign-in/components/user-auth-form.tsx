import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { loginMutation } from '@/client/@tanstack/react-query.gen'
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
import { PasswordInput } from '@/components/password-input'
import { AuthHeader } from '../../components/auth-header'
import {
  authInputClassName,
  authPrimaryButtonClassName,
} from '../../lib/auth-styles'
import { useCompleteSignIn } from '../../use-complete-sign-in'
import { useResendVerification } from '../../use-resend-verification'

// Messages are resolved lazily so they follow the current language.
const formSchema = z.object({
  email: z.email({
    error: (iss) =>
      iss.input === ''
        ? i18n.t('Please enter your email.')
        : i18n.t('Please enter a valid email address.'),
  }),
  password: z
    .string()
    .min(1, { error: () => i18n.t('Please enter your password.') }),
})

type SignInValues = z.infer<typeof formSchema>

const NOT_VERIFIED_TOAST = 'sign-in-email-not-verified'

interface UserAuthFormProps extends React.HTMLAttributes<HTMLFormElement> {
  redirectTo?: string
}

export function UserAuthForm({
  className,
  redirectTo,
  ...props
}: UserAuthFormProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const completeSignIn = useCompleteSignIn()
  const resend = useResendVerification()

  const form = useForm<SignInValues>({
    resolver: zodResolver(formSchema),
    defaultValues: { email: '', password: '' },
  })

  const login = useMutation({
    ...loginMutation(),
    meta: { skipSessionCheck: true },
    onError: (error, { body }) => {
      if (!hasErrorCode(error, 'email_not_verified')) {
        // Wrong email or password stays one generic message (no account
        // enumeration).
        handleServerError(error)
        return
      }
      // Kept until closed, so the resend action does not slip away.
      toast.error(apiErrorMessage(error), {
        id: NOT_VERIFIED_TOAST,
        duration: Infinity,
        closeButton: true,
        action: {
          label: t('Resend verification email'),
          onClick: () => resend.mutate({ body: { email: body.email } }),
        },
      })
    },
  })

  async function onSubmit(body: SignInValues) {
    const result = await login.mutateAsync({ body }).catch(() => null)
    if (!result) return
    // Dismissing waits a frame, so only after a success: a quick second
    // failure would lose its toast. A repeat failure updates it in place.
    toast.dismiss(NOT_VERIFIED_TOAST)
    if (result.status === 'totp_required') {
      await navigate({ to: '/otp', search: { redirect: redirectTo } })
      return
    }
    await completeSignIn(redirectTo)
  }

  const isLoading = form.formState.isSubmitting
  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid gap-5', className)}
        {...props}
      >
        <AuthHeader
          title={t('Welcome back')}
          description={t('Sign in to manage your AI subscriptions.')}
          className='mb-3'
        />

        <FormField
          control={form.control}
          name='email'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Email')}</FormLabel>
              <FormControl>
                <Input
                  placeholder='name@example.com'
                  autoComplete='email'
                  className={authInputClassName}
                  {...field}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='password'
          render={({ field }) => (
            <FormItem>
              <div className='flex items-center justify-between gap-3'>
                <FormLabel>{t('Password')}</FormLabel>
                <Link
                  to='/forgot-password'
                  className='text-[13px] font-medium text-primary underline-offset-4 hover:underline'
                >
                  {t('Forgot password?')}
                </Link>
              </div>
              <FormControl>
                <PasswordInput
                  placeholder='********'
                  autoComplete='current-password'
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
          {t('Sign in')}
        </Button>
      </form>
    </Form>
  )
}
