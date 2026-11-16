import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { forgotPasswordMutation } from '@/client/@tanstack/react-query.gen'
import i18n from '@/i18n/config'
import { ArrowRight, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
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
  authInputClassName,
  authPrimaryButtonClassName,
} from '../../lib/auth-styles'

// Messages are resolved lazily so they follow the current language.
const formSchema = z.object({
  email: z.email({
    error: (iss) =>
      iss.input === ''
        ? i18n.t('Please enter your email.')
        : i18n.t('Please enter a valid email address.'),
  }),
})

type ForgotPasswordFormProps = React.HTMLAttributes<HTMLFormElement> & {
  /** The backend always answers 204, whether or not the account exists. */
  onSent: (email: string) => void
}

export function ForgotPasswordForm({
  className,
  onSent,
  ...props
}: ForgotPasswordFormProps) {
  const { t } = useTranslation()
  const forgot = useMutation(forgotPasswordMutation())

  const form = useForm<z.infer<typeof formSchema>>({
    resolver: zodResolver(formSchema),
    defaultValues: { email: '' },
  })

  async function onSubmit({ email }: z.infer<typeof formSchema>) {
    const ok = await forgot
      .mutateAsync({ body: { email } })
      .then(() => true)
      .catch(() => false)
    if (ok) onSent(email)
  }

  const isLoading = form.formState.isSubmitting

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid gap-5', className)}
        {...props}
      >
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
        <Button
          type='submit'
          className={cn(authPrimaryButtonClassName, 'mt-1')}
          disabled={isLoading}
        >
          {t('Continue')}
          {isLoading ? <Loader2 className='animate-spin' /> : <ArrowRight />}
        </Button>
      </form>
    </Form>
  )
}
