import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getAuthConfigQueryKey,
  registerMutation,
} from '@/client/@tanstack/react-query.gen'
import i18n from '@/i18n/config'
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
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
import { passwordSchema } from '../../password'

// Messages are resolved lazily so they follow the current language.
const formSchema = z
  .object({
    email: z.email({
      error: (iss) =>
        iss.input === ''
          ? i18n.t('Please enter your email.')
          : i18n.t('Please enter a valid email address.'),
    }),
    displayName: z
      .string()
      .trim()
      .max(64, {
        error: () =>
          i18n.t('Display name must not be longer than 64 characters.'),
      }),
    password: passwordSchema(),
    confirmPassword: z
      .string()
      .min(1, { error: () => i18n.t('Please confirm your password.') }),
  })
  .refine((data) => data.password === data.confirmPassword, {
    error: () => i18n.t("Passwords don't match."),
    path: ['confirmPassword'],
  })

type SignUpValues = z.infer<typeof formSchema>

type SignUpFormProps = React.HTMLAttributes<HTMLFormElement> & {
  /** Called with the outcome: signed in, or a verification email was sent. */
  onRegistered: (status: 'ok' | 'verification_sent', email: string) => void
}

export function SignUpForm({
  className,
  onRegistered,
  ...props
}: SignUpFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const form = useForm<SignUpValues>({
    resolver: zodResolver(formSchema),
    defaultValues: {
      email: '',
      displayName: '',
      password: '',
      confirmPassword: '',
    },
  })

  const register = useMutation({
    ...registerMutation(),
    onError: (error) => {
      if (hasErrorCode(error, 'registration_closed')) {
        // Someone just turned registration off: show the closed state.
        void queryClient.invalidateQueries({
          queryKey: getAuthConfigQueryKey(),
        })
      }
      if (hasErrorCode(error, 'email_taken')) {
        form.setError('email', { message: apiErrorMessage(error) })
        return
      }
      handleServerError(error)
    },
  })

  async function onSubmit({ email, displayName, password }: SignUpValues) {
    const result = await register
      .mutateAsync({
        body: { email, password, ...(displayName ? { displayName } : {}) },
      })
      .catch(() => null)
    if (result) onRegistered(result.status, email)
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
          title={t('Create an account')}
          description={t(
            'Redeem and manage your AI subscriptions in one place.'
          )}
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
          name='displayName'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Display name (optional)')}</FormLabel>
              <FormControl>
                <Input
                  autoComplete='nickname'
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
              <FormLabel>{t('Password')}</FormLabel>
              <FormControl>
                <PasswordInput
                  placeholder='********'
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
                  placeholder='********'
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
          {t('Create Account')}
        </Button>
      </form>
    </Form>
  )
}
